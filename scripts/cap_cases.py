"""Serial capacity experiments on the disposable localhost-only capacity stack."""
import fcntl,contextlib,sys,datetime,math,shlex
from cap_watch import *
from cap_env import command, BIN
ROOT=BASE.parents[1]

def note(*args):print(datetime.datetime.now().isoformat(timespec='seconds'),*args,flush=True)
def guard():
    if shutil.disk_usage(BASE).free < 8*1024**3: raise RuntimeError("storage reserve reached")
    if os.getenv("CAP_PG_TCP")!="1" or BASE.is_symlink() or STATE.is_symlink() or not __debug__:raise RuntimeError('private cp stack required')
@contextlib.contextmanager
def serial(wait=False):
    guard()
    with (BASE/'bench.lock').open('w') as f:
        fcntl.flock(f,fcntl.LOCK_EX | (0 if wait else fcntl.LOCK_NB))
        yield

def boot(name,args):
    guard()
    if (STATE/'manager.sock').exists():raise RuntimeError('other lab running')
    log=BASE/'logs'/(name+'.log')
    with log.open('a') as f:
        proc=subprocess.Popen([sys.executable,'-u','scripts/cap_env.py','run','--compact',*shlex.split(args)],cwd=ROOT,stdout=f,stderr=subprocess.STDOUT)
    for i in range(200):
        if proc.poll() is not None:raise RuntimeError('startup error '+str(log.name))
        if (STATE/'manager.sock').exists():
            try:
                status=command('status')
                if status and all(v['ready'] for v in status.values()):break
            except OSError:pass
        time.sleep(.5)
    else:raise RuntimeError('unready lab '+name)
    time.sleep(2)
    note('ready',name,args)
def stop():
    if (STATE/'manager.sock').exists():
        command('shutdown')
        for _ in range(300):
            if not (STATE/'manager.sock').exists():break
            time.sleep(.1)
        assert not (STATE/'manager.sock').exists()
        time.sleep(.4)
def go(case,opts,apis=1,drain=False,interval=1,seconds=240,callback=None):
    guard()
    case=Path(case)
    path=RESULT/case
    stages=[BIN/'capramp','-lab',STATE/'lab.json','-ports',','.join(str(12620+10*i) for i in range(apis)),
        '-out',path/'http','-cache',STATE/'cache.json','-prefix',str(case).replace('/','-'),'-seed','311','-workers','192',*shlex.split(opts)]
    note('start',case,opts)
    c=db()
    with Watch(path,interval) as mon:
        start=time.monotonic()
        put(path/'phase.json',dict(args=opts,apis=apis,before=metrics(c),started_at=time.time()))
        with (BASE/'logs'/(case.name+'.driver')).open('a') as f:
            p=subprocess.Popen(stages,stdout=f,stderr=f,cwd=ROOT)
            if callback:callback(start,p,path)
            if p.wait()!=0:raise RuntimeError(f'driver failed {case}')
        r=read(path/'http/summary.json')
        c.close()
        c=db()
        if drain:
            if os.getenv('CAP_NEXT')=='1':
                query(c,'set statement_timeout=30000')
            wait_done(c,seconds)
        put(path/'final.json',dict(elapsed=time.monotonic()-start,stats=metrics(c),ended_at=time.time()))
    c.close()
    for op in ['create','query','cancel']:
        a=r[op]
        if a['scheduled']:note('finish',case,op,a['ok'],round(a['ok_qps'],1),a['p95_ms'],a['p99_ms'],a['dropped'],a['status'])
    return r

def wait_done(c,max_seconds=240):
    d=time.monotonic()+max_seconds
    while time.monotonic()<d:
        r=metrics(c)
        if r['outstanding']==0 and r['outbox']==0:return
        time.sleep(.5)
    raise TimeoutError(metrics(c))

def cancel_waiting(c):
    # Use the same cancellation function as the HTTP path. Only jobs in
    # this fixture with no provider request are eligible for teardown.
    assert one(c,'select count(*) n from attempts')['n']==0
    while True:
        rows=query(c,"select request_cancel(id) as state from (select id from tasks where terminal_at is null order by created_at limit 150) a")
        if not rows:break
        assert all(row['state']=='canceled' for row in rows)
    note('queued-only orders canceled',metrics(c)['unsuccessful'])

def api(tag,n=1,full=True):
    c=db()
    for q in ([50,150,300,500] if full else [300,500]):
        if metrics(c)['outstanding']>=10000:break
        go(tag+'/create'+str(q),f'-create {q} -duration 10s -limit 10000',n)
    for q in ([500,1000,2000,3000] if full else [1000,3000]):
        go(tag+'/query'+str(q),f'-query {q} -duration 10s',n)
    put(RESULT/tag/'backlog.json',metrics(c))
    cancel_waiting(c)
    c.close()

if __name__=='__main__':
    with serial():
        if sys.argv[1]=='apistart':
            stop()
            boot('origadmin','--accounts 1 --tenants 1000 --api 1 --workers 0 --transfer 0 --admin 1')
            api('base-api1')
            stop()
        else:raise SystemExit('apistart only')

def owned(role):
    assert role in ('pg','mq')
    cid=(BASE/(role+'.cid')).read_text().strip()
    assert re.fullmatch('[a-f0-9]{64}',cid)
    assert subprocess.check_output(['docker','inspect','-f','{{.Id}} {{index .Config.Labels "relay.capacity"}}','relay31-cp-'+role],text=True).strip()==cid+' local'
    return cid
def check(name):
    from cap_audit import audit
    with contextlib.closing(db()) as c:
        query(c,'set statement_timeout=60000')
        stats=audit(c,RESULT/name)
        from cap_evidence import evidence
        evidence(c,RESULT/name)
        note('audit',name,stats['orders'],stats['delivered'],stats['purchase_mu'],stats['duration'])
        return stats
def archive_id(name):
    # The earlier tiny-file campaign owns cp_save_soak and archives/soak.
    return 'video-soak' if name=='soak' and os.getenv('CAP_NEXT')=='1' else name

def archive(name):
    guard()
    assert re.fullmatch('[a-z][a-z0-9_-]{1,32}',name)
    assert not (STATE/'manager.sock').exists()
    target=BASE/'archives'/archive_id(name)
    assert not target.exists()
    owned('pg')
    owned('mq')
    stats=check(name)
    if name=='overload' or (os.getenv('CAP_NEXT')=='1' and stats.get('ambiguous_requests')):
        from cap_ambiguity import verify
        # Preserve the raw count. Archive only if every unobserved commit maps
        # to a specific ambiguous request from this interrupted driver run.
        confirmation=verify(RESULT/name)
        assert confirmation['committed']==stats['unobserved_commit']
        put(RESULT/name/'ambiguity.json',confirmation)
    else:assert not stats.get('unobserved_commit')
    with contextlib.closing(db()) as c:
        assert one(c,"select current_database() n")['n']=='relay_cap'
        assert not metrics(c)['outstanding']
    target.parent.mkdir(exist_ok=True)
    subprocess.run(['redis-cli','-s',str(STATE/'redis/redis.sock'),'shutdown'],check=True)
    with contextlib.closing(psycopg2.connect(host='127.0.0.1',port=58439,user='relay',dbname='postgres',password=(BASE/'pgpass').read_text().strip(),connect_timeout=4)) as c:
        c.autocommit=True
        query(c,'alter database relay_cap rename to cp_save_'+archive_id(name).replace('-','_'))
        query(c,'create database relay_cap owner relay')
    STATE.rename(target)
    (BASE/'.env').rename(target/'fixture.env')
    subprocess.run(['bash','scripts/cap_infra.sh'],check=True,stdout=subprocess.DEVNULL)
    if stats['attempts']:
        from cap_limits import export
        note('windows',name,export(target,RESULT/name))
    note('preserved',name)
def scale(tag,accounts,workers=1,transfer=1,orders=120):
    args=f'--accounts {accounts} --tenants 100 --api 2 --workers {workers} --transfer {transfer} --admin 1'
    try:
        boot(tag,args)
        go(tag+'/burst',f'-duration 8s -create {orders/8} -orders {orders} -heavy 15',2,True,1,300)
        check(tag)
    finally:stop()


def stages_api(tag,n,control=False):
    try:
        boot(tag,f'--accounts 1 --tenants 1000 --api {n} --workers 0 --transfer 0 --admin 1')
        if not control:api(tag,n)
        else:
            c=db()
            go(tag+'/create150', '-create 150 -duration 60s -limit 10000',n)
            remaining=10000-metrics(c)['outstanding']
            if remaining>0:
                go(tag+'/topup',f'-create 100 -duration {math.ceil(remaining/100)}s -orders {remaining} -limit 10000',n)
            put(RESULT/tag/'backlog.json',metrics(c))
            go(tag+'/query1000','-query 1000 -duration 60s',n)
            cancel_waiting(c)
            c.close()
    finally:stop()
    archive(tag)
def series(entries):
    for tag,n,w,t,orders in entries:
        scale(tag,n,w,t,orders)
        archive(tag)

