"""Serial real-media comparison. Run with the dedicated stack and CAP_NEXT=1 only."""
from cap_cases import *
import hashlib,signal,csv
WORK=BASE/'next/work'
def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()

def require_stack():
    guard()
    assert os.getenv('CAP_NEXT')=='1' and RESULT==BASE/'next/results' and BIN==BASE/'next/bin'
    assert sys.flags.optimize==0
    owned('pg')
    owned('mq')
    cid=(WORK/'seaweed.cid').read_text().strip()
    assert re.fullmatch('[a-f0-9]{64}',cid)
    assert subprocess.check_output(['docker','inspect','-f','{{.Id}} {{index .Config.Labels "relay.next"}}','relay31-next-weed'],text=True).strip()==cid+' self-hosted'
    assert digest(WORK/'720p.mp4')==read(WORK/'media.json')['sha256']==read(WORK/'probe.json')['sha256']
    return cid

def s3(action,tag,keys=None):
    assert re.fullmatch('[a-z][a-z0-9-]{1,29}',tag)
    env=dict(os.environ,SNAP_STORAGE_FILE=str(WORK/'s3.json'),SSL_CERT_FILE=str(WORK/'s3-config/server.crt'),S3_REGION='us-east-1')
    return subprocess.check_output([BIN/'caps3',action,'relay-next-'+tag],env=env,text=True,
        input=json.dumps(keys) if keys else None,timeout=190,cwd=ROOT).splitlines()

def saved(tag):
    assert re.fullmatch('[a-z][a-z0-9-]{1,29}',tag)
    c=psycopg2.connect(host='127.0.0.1',port=58439,user='relay',dbname='cp_save_'+archive_id(tag).replace('-','_'),
        password=(BASE/'pgpass').read_text().strip(),connect_timeout=5,
        options='-c search_path=relay,public,pg_catalog -c default_transaction_read_only=on -c statement_timeout=180000')
    c.autocommit=True
    return c

class Rolling:
    """Independent HEAD after the real delivery worker's PUT, GET, digest and settlement.
    Only ephemeral copies, never inputs, are eligible for disk reclamation."""
    def __init__(self,tag):
        self.tag=tag
        self.folder=RESULT/tag
        self.cid=require_stack()
        self.seen=set()
        self.last_scan=None
        self.total=0
        self.keep=None
        self.stop=threading.Event()
        self.error=None
        self.proc=None
        self.media=read(WORK/'probe.json')
        self.thread=threading.Thread(target=self.run,daemon=True)
        self.log=self.folder/'objects.csv'
        if self.log.exists():
            with self.log.open() as f:
                for row in csv.DictReader(f):
                    self.seen.add(row['object'])
                    if row['op']=='retain':self.keep=row['object']

    def collect(self,c,finish=False):
        endpoint='https://127.0.0.1:58443'
        b=read(WORK/'local-bucket.json')['Bucket']
        assert one(c,"select count(*) n from storage_nodes where endpoint=%s and bucket=%s",(endpoint,b))['n']==1
        # Never skip the delivery interval missed during a delayed storage probe.
        scan_at=one(c,"select now() AS t")["t"]
        params=[b,endpoint]
        where=''
        if not finish:
            where="and t.terminal_at <= %s - interval '15 seconds'"
            params.append(scan_at)
            if self.last_scan is not None:
                where+=" and t.terminal_at >= %s - interval '180 seconds'"
                params.append(self.last_scan)
        rows=query(c,"""select f.object_key as object,f.bytes,f.sha256,f.duration_ms,t.idem_key as client
            from tasks t join media_files f on f.task_id=t.id and f.tenant_id=t.tenant_id join storage_nodes n on n.id=f.node_id
            where f.purpose='output' and f.state='ready' and t.status='succeeded' and n.bucket=%s and n.endpoint=%s
            and exists (select 1 from wallet_entries w where w.task_id=t.id and w.kind='capture') """+where+" order by t.terminal_at,t.id",tuple(params))
        new=[r for r in rows if r['object'] not in self.seen]
        for r in new:
            assert r['client'].startswith(self.tag+'-') and r['sha256']==self.media['sha256'] and r['bytes']==self.media['bytes'] and r['duration_ms']==15000
        if new:
            with self.log.open('a',newline='') as f:
                out=csv.DictWriter(f,fieldnames=[*new[0],'op','at'])
                if not f.tell():out.writeheader()
                if not self.keep:
                    first=new.pop(0)
                    self.keep=first['object']
                    out.writerow(dict(first,op='retain',at=time.time()))
                    self.seen.add(self.keep)
                for i in range(0,len(new),200):
                    part=new[i:i+200]
                    ids=[r['object'] for r in part]
                    assert len(ids)==len(set(ids)) and self.keep not in ids
                    # caps3 prints one UUID only after the checked HEAD and DELETE.
                    # Save *only* confirmed deletions if a later object fails.
                    def ack(keys):
                        assert ids[:len(keys)]==keys
                        out.writerows(dict(r,op='head-reap',at=time.time()) for r in part[:len(keys)])
                        self.seen.update(keys)
                        f.flush()
                    try:
                        confirmed=s3('reap',self.tag,ids)
                    except (subprocess.CalledProcessError,subprocess.TimeoutExpired) as e:
                        data=e.output or ''
                        if isinstance(data,bytes):data=data.decode('ascii')
                        ack([x.strip() for x in data.splitlines(True) if x.endswith('\n')])
                        raise
                    ack(confirmed)
                    assert ids==confirmed
        self.last_scan=scan_at
        if finish:
            left=[json.loads(x) for x in s3('list',self.tag)]
            expect=one(c,"select count(*) n from tasks where status='succeeded'")['n']
            assert expect==len(self.seen)==len(rows) and {x['object'] for x in rows}==self.seen
            put(self.folder/'s3.json',dict(delivered=expect,verified_bytes=expect*self.media['bytes'],reaped=max(expect-1,0),
                objects_left=left,**self.media))
            assert left==([dict(id=self.keep,size=self.media['bytes'])] if expect else []),('object inventory',len(left))
    def run(self):
        try:
            with contextlib.closing(db()) as c,(self.folder/'storage.jsonl').open('a',buffering=1) as fp:
                query(c,'set statement_timeout=30000')
                last_probe=time.monotonic()
                while not self.stop.wait(15):
                    guard()
                    for step in range(3):
                        try:
                            self.collect(c)
                            break
                        except psycopg2.errors.QueryCanceled:
                            if step==2:raise
                            note('storage probe timed out, retrying')
                            time.sleep(1)
                    try:
                        size=int(subprocess.check_output(['docker','exec',self.cid,'du','-sk','/data'],timeout=25).split()[0])
                        last_probe=time.monotonic()
                    except (subprocess.TimeoutExpired,subprocess.CalledProcessError):
                        guard()
                        print(json.dumps(dict(at=time.time(),seen=len(self.seen),probe_timeout=True,free_mib=shutil.disk_usage(BASE).free>>20)),file=fp)
                        if time.monotonic()-last_probe>120:raise
                        continue
                    print(json.dumps(dict(at=time.time(),seen=len(self.seen),data_kib=size,free_mib=shutil.disk_usage(BASE).free>>20)),file=fp)
                    if size>7800*1024: raise RuntimeError("volume reclaim lag")
        except BaseException as e:
            self.error=e
            note('storage guard stopped',type(e).__name__)
            if self.proc and self.proc.poll() is None:self.proc.send_signal(signal.SIGINT)
    def proc_start(self,start,p,path):
        self.proc=p
        if self.error:p.send_signal(signal.SIGINT)
    def __enter__(self):
        assert not s3('list',self.tag)
        self.thread.start()
        return self
    def __exit__(self,*exc):
        self.stop.set()
        self.thread.join(210)
        assert not self.thread.is_alive()
        if self.error:raise self.error
        if exc[0] is None:
            with contextlib.closing(db()) as c:
                query(c,'set statement_timeout=120000')
                self.collect(c,True)
                info=rclient().info('persistence')
                assert info.get('aof_enabled') and not info.get('aof_rewrites')

def profile_driver(tag):
    # Preserve the initial overloaded diagnostic, prior to query credits.
    return tag not in ('b50','b100')

def execute(tag,accounts,steps,transfer=1):
    require_stack()
    assert re.fullmatch('[a-z][a-z0-9-]{1,26}',tag)
    folder=RESULT/tag
    assert not folder.exists() and not (STATE/'lab.json').exists()
    assert not (BASE/'archives'/archive_id(tag)).exists()
    with contextlib.closing(db()) as c:
        assert not query(c,'select 1 from pg_database where datname=%s',('cp_save_'+archive_id(tag).replace('-','_'),))
    os.environ['CAP_NEXT_PREFIX']='relay-next-'+tag
    opts=f'--accounts {accounts-1} --mixed --tenants 1000 --workers 1 --transfer {transfer} --admin 1 --api 2 --wall --tenant-limit 128'
    os.environ['CAP_LONG_LOG']='1' if steps[0][0]=='full' else '0'
    put(folder/'run.json',dict(boot=opts,accounts=accounts,keys=2*accounts-1,steps=steps,seed=311,
        media=read(WORK/'media.json'),binaries={v.name:digest(v) for v in sorted(BIN.iterdir()) if v.is_file()}))
    try:
        boot(tag,opts)
        assert rclient().config_set('auto-aof-rewrite-percentage',0)
        with Rolling(tag) as roll:
            go(tag+'/prime','-create 1 -duration 1s -wall 30 -max-lag 2s',2,False,3,callback=roll.proc_start)
            for idx,(label,rate,secs,wall,faults) in enumerate(steps):
                assert not roll.error
                ramp=f'-create {rate} -duration {secs}s -wall {wall} -query 25 -active -limit 6000 -faults {faults} -max-lag 2s'
                if profile_driver(tag):
                    ramp+=' -workers 384 -query-burst 3'
                if label=='full':
                    # Long-run sender: extra tolerance for OS-level descheduling.
                    # Always audit actual release lag, including after the window.
                    ramp=ramp.replace('-max-lag 2s','-max-lag 10s')
                r=go(tag+'/'+label,ramp,2,idx==len(steps)-1,6 if secs>3000 else 3,2400,roll.proc_start)
                assert not r['interrupted']
    finally:
        stop()
    archive(tag)

if __name__=='__main__':
    with serial():
        for entry in sys.argv[1:]:
            tag,accounts,profile=entry.split(':')
            if profile=='steps':
                steps=[('r'+str(q),q,120,60,'sparse') for q in [1,2,3,4]]
            elif profile.startswith('long'):
                steps=[('full',float(profile[4:]),21600,-1,'sparse')]
            elif profile=='verify':
                steps=[('faults',1,45,30,'mixed')]
            else:raise ValueError(profile)
            execute(tag,int(accounts),steps)

