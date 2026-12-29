"""Local capacity telemetry. Writes only timing, counts and numeric resource samples."""
import json,os,re,shutil,subprocess,time,threading
from pathlib import Path
from collections import Counter
import redis
import psycopg2

BASE=Path(__file__).resolve().parents[1]/'.run/cp'
STATE=BASE/'.run'
RESULT=(BASE/'next/results' if os.getenv('CAP_NEXT')=='1' else BASE/'results')
def db():
    c=psycopg2.connect(host='127.0.0.1',port=58439,user='relay',dbname='relay_cap',
        password=(BASE/'pgpass').read_text().strip(),application_name='cap-monitor',sslmode='disable',
        connect_timeout=3,options='-c search_path=relay,public,pg_catalog -c statement_timeout=8000')
    c.autocommit=True
    return c

def rclient():
    return redis.Redis(unix_socket_path=str(STATE/'redis/redis.sock'),socket_timeout=.6,socket_connect_timeout=.4)

def query(c,statement,args=()):
    with c.cursor() as cur:
        cur.execute(statement,args)
        if cur.description is None:return []
        names=[v.name for v in cur.description]
        return [dict(zip(names,r)) for r in cur.fetchall()]
def one(c,statement,args=()):
    return query(c,statement,args)[0]

def put(f,obj):
    f.parent.mkdir(exist_ok=True,parents=True)
    temp=f.with_suffix(f.suffix+'.part')
    temp.write_text(json.dumps(obj,ensure_ascii=False,default=str,indent=1)+'\n')
    temp.replace(f)
def read(f):
    return json.loads(f.read_text())

def metrics(c):
    return one(c,"""select
        (select count(*) from pg_stat_activity where datname=current_database()) db_sessions,
        (select count(*) from pg_stat_activity where datname=current_database() and state='active') db_active,
        (select count(*) from pg_stat_activity where datname=current_database() and wait_event_type='Lock') locks,
        (select deadlocks from pg_stat_database where datname=current_database()) deadlocks,
        (select count(*) from tasks) orders,
        (select count(*) from tasks where terminal_at is null) outstanding,
        (select count(*) from tasks where status='succeeded') delivered,
        (select count(*) from tasks where status in ('canceled','failed')) unsuccessful,
        (select count(*) from dispatch_queue) queued,
        (select count(*) from attempts where state in ('unknown','accepted','submitting','running')) inflight,
        (select count(*) from attempts where sent_at is not null) sent,
        (select count(*) from attempts where next_poll_at<=now() and state in ('accepted','unknown','running')) due,
        (select count(*) from app_delivery where done_at is null) transferring,
        (select count(*) from outbox where event_type='task.accepted' and published_at is null) outbox""")

def sqlstats(c):
    records=query(c,"""select queryid::text id, calls,total_exec_time as total_ms,max_exec_time as max_ms,
       mean_exec_time as mean_ms,rows,shared_blks_read reads,temp_blks_written temps,
       left(regexp_replace(query,'[[:space:]]+', ' ', 'g'),180) as shape
       from pg_stat_statements where dbid=(select oid from pg_database where datname=current_database())
       and calls>0 order by total_exec_time desc limit 65""")
    for r in records:
        s=re.sub("'[^']*'|[0-9a-fA-F-]{24,}",'?',r['shape'])
        r['shape']=s if re.match(r'(?i)^(select |with |update |insert |delete |perform |return )',s) else 'other'
    return records

def cpu():
    rows={}
    raw=subprocess.check_output(['ps','-axo','pid=,%cpu=,rss=,command='],text=True,timeout=4)
    for line in raw.splitlines():
        v=line.split(None,3)
        if len(v)!=4:continue
        cmd=v[3].split()[0]
        if str(BASE) not in cmd and not (cmd=='redis-server' and str(STATE/'redis') in v[3]):continue
        if 'cp/bin' not in cmd and 'cp/next/bin' not in cmd and '/.run/bin/' not in cmd and 'redis-server' not in cmd:continue
        role=Path(cmd).name
        if role not in ('redis-server','api','admin','worker','transfer','capramp','balancer','starcreate'):continue
        item=rows.setdefault(role,dict(n=0,cpu=0,rss_kb=0))
        item['n']+=1
        item['cpu']=round(item['cpu']+float(v[1]),2)
        item['rss_kb']+=int(v[2])
    return rows

def cgroup(role):
    cid=(BASE/(('next/work/' if role=='seaweed' else '')+role+'.cid')).read_text().strip()
    assert re.fullmatch('[0-9a-f]{64}',cid)
    raw=subprocess.check_output(['docker','exec',cid,'cat','/sys/fs/cgroup/memory.current','/sys/fs/cgroup/cpu.stat'],timeout=4,text=True,stderr=subprocess.DEVNULL)
    return dict(bytes=int(raw.splitlines()[0]),cpu_us=int(re.search('usage_usec ([0-9]+)',raw)[1]))

def service_usage(start,end):
    result={}
    for f in STATE.glob('cap_*.jsonl'):
        role=f.stem.split('_')[1]
        points=[]
        for line in f.read_text().splitlines():
            try:r=json.loads(line)
            except Exception: continue
            if start*1000-2000<=r['ms']<=end*1000:points.append(r)
        if len(points)<1:continue
        result[f.stem]=points
    return result

def workers():
    return {f.stem:sum('route attempt=' in line for line in f.open()) for f in STATE.glob('worker*.log')}

class Watch:
    def __init__(self,folder,interval=1):
        folder.mkdir(exist_ok=False,parents=True)
        self.root=folder
        self.interval=interval
        self.stop=threading.Event()
        self.thread=threading.Thread(target=self.sample,daemon=True)
    def __enter__(self):
        c=db()
        query(c,'select pg_stat_statements_reset()')
        c.close()
        self.initial=workers()
        self.started=time.time()
        self.thread.start()
        return self
    def __exit__(self,*exc):
        self.stop.set()
        self.thread.join(timeout=23)
        end=time.time()
        c=db()
        put(self.root/'queries.json',sqlstats(c))
        put(self.root/'end.json',dict(start=self.started,end=end,workers={k:n-self.initial.get(k,0) for k,n in workers().items()},**metrics(c)))
        c.close()
        put(self.root/'runtime.json',service_usage(self.started,end))
    def sample(self):
        c=None
        redis=rclient()
        tick=0
        with (self.root/'resources.jsonl').open('w',buffering=1) as log:
            while True:
                start=time.time()
                v=dict(at=start,free_mb=shutil.disk_usage(BASE).free>>20,load=os.getloadavg()[0])
                try:
                    t=time.perf_counter()
                    redis.ping()
                    v['redis_ms']=round((time.perf_counter()-t)*1000,3)
                    v['redis_bytes']=redis.info('memory')['used_memory']
                    v['scripts']=sum(x['calls'] for k,x in redis.info('commandstats').items() if k in ('cmdstat_eval','cmdstat_evalsha'))
                except Exception:v['redis_error']=True
                try:
                    if c is None:c=db()
                    v.update(metrics(c))
                except Exception:
                    v['db_error']=True
                    if c:c.close()
                    c=None
                try:v['ps']=cpu()
                except Exception:v['ps_error']=True
                if tick%max(1,3//self.interval)==0:
                    try:v['mq']=json.loads(subprocess.check_output([str(BASE/('next/bin/capmq' if os.getenv('CAP_NEXT')=='1' else 'bin/capmq'))],timeout=3))
                    except Exception:v['mq_probe_unavailable']=True
                if tick%max(1,6//self.interval)==0:
                    for k in (('pg','mq','seaweed') if os.getenv('CAP_NEXT')=='1' else ('pg','mq')):
                        try:v[k+'_container']=cgroup(k)
                        except Exception:v[k+'_no_cgroup']=True
                print(json.dumps(v),file=log)
                tick+=1
                if self.stop.wait(max(.05,start+self.interval-time.time())):break
        if c:c.close()
