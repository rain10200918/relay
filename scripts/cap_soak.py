"""Live, serial, local-only fault and endurance protocol. Run under cap_cases.serial()."""
from cap_cases import *
import stat

def once(sql,args=()):
    with contextlib.closing(db()) as c:return one(c,sql,args)
def await_ok(fn,limit=60,delay=.5):
    until=time.monotonic()+limit
    while time.monotonic()<until:
        try:
            v=fn()
            if v:return v
        except (psycopg2.Error,redis.RedisError,OSError,subprocess.CalledProcessError):pass
        time.sleep(delay)
    raise TimeoutError(fn.__name__)
def lost(prefix):
    # A signed synthetic request may only be recovered with a matching
    # upstream receipt. Never submit the order a second time.
    def inspect(apply):
        raw=subprocess.check_output([sys.executable,'scripts/cap_receipt.py','--prefix',prefix]+(['--apply'] if apply else []))
        r=json.loads(raw)
        assert r['matched']==r['verified']==1 and not r['rejected'],r
        return r
    await_ok(lambda:once("select count(*) n from attempts where state='unknown' and upstream_id is null")['n'],25)
    dry=inspect(False)
    actual=inspect(True)
    assert actual['attached']==1
    return dict(verified=dry['verified'],attached=actual['attached'])
def restart_worker():
    worker='worker1'
    before=command('status')[worker]
    assert before['ready'] and not command('crash',worker)[worker]['ready']
    try:time.sleep(9)
    finally:after=command('start',worker)[worker]
    assert after['ready'] and before['pid']!=after['pid']
    return dict(pid_changed=True,down_s=9)
def restart_redis():
    sock=STATE/'redis/redis.sock'
    assert sock.is_socket() and not sock.is_symlink()
    before=rclient().info('server')['run_id']
    subprocess.run(['redis-cli','-s',str(sock),'shutdown'],check=True)
    try:
        assert not sock.exists()
        time.sleep(12)
    finally:subprocess.run(['bash','scripts/cap_infra.sh'],check=True,stdout=subprocess.DEVNULL)
    assert await_ok(lambda:rclient().ping())
    assert before!=rclient().info('server')['run_id']
    return dict(new_process=True,down_s=12)
def mq():
    return json.loads(subprocess.check_output([BASE/'bin/capmq'],timeout=5,stderr=subprocess.DEVNULL))
def restart_mq():
    cid=owned('mq')
    assert mq()['consumers']>0
    subprocess.run(['docker','stop','-t','10',cid],check=True,stdout=subprocess.DEVNULL)
    try:time.sleep(13)
    finally:subprocess.run(['docker','start',cid],check=True,stdout=subprocess.DEVNULL)
    return dict(consumers_after=await_ok(lambda:mq()['consumers'],80),down_s=13)
def duplicate():
    row=once("select event_id::text,aggregate_id::text task_id,1 as version from outbox where published_at is not null and event_type='task.accepted' order by published_at desc limit 1")
    assert subprocess.check_output([BASE/'bin/capmq','duplicate'],input=json.dumps(row),text=True,timeout=15).strip()=='2 confirmed'
    time.sleep(1)
    assert await_ok(lambda:mq()['ready']==0)
    return dict(confirmed=2,drained=True)
def pg_disconnect():
    owned('pg')
    # Only the lab services, only connections to the active synthetic DB.
    with contextlib.closing(db()) as c:
        rows=query(c,"""select pg_terminate_backend(pid) as ok from pg_stat_activity
           where datname=current_database() and usename=current_user and pid<>pg_backend_pid()
           and application_name ~ '^cap-(api|worker|transfer|admin)[1-4]$' """)
    assert len(rows)>0 and all(r['ok'] for r in rows)
    n=await_ok(lambda:once("""select count(*) n from pg_stat_activity where datname=current_database()
      and application_name ~ '^cap-worker[1-4]$'""")['n'])
    return dict(disconnected=len(rows),new_worker_connections=n)
def store_fault():
    path=STATE/'objects'
    assert path.resolve()==path and path.is_dir()
    orig=stat.S_IMODE(path.stat().st_mode)
    assert orig & stat.S_IWUSR
    path.chmod(0o500)
    try:
        job=await_ok(lambda:once("select max(attempt_id::text) id from app_delivery where last_error='transfer_failed' and done_at is null")['id'],150,.18)
    finally:path.chmod(orig)
    n=await_ok(lambda:once("select max(tries) n from app_delivery where attempt_id=%s and done_at is not null",(job,))['n'],150)
    assert n>=2
    return dict(tries=n,recovered=True)


def log_event(folder,start,name,status,elapsed=0,**data):
    doc=dict(at=time.time(),offset_s=round(time.monotonic()-start,3),event=name,status=status,
             duration_s=round(elapsed,3),**data)
    with (folder/'faults.jsonl').open('a') as file:print(json.dumps(doc),file=file)
    note(name,status,data)

def inject(tag,live):
    def run(start,p,path):
        errors=[]
        schedule=[
            (5,'receipt_loss',lambda:lost(tag+'-live')),
            (265 if live else 12,'duplicate',duplicate),
            (785 if live else 26,'storage',store_fault),
            (2625 if live else 51,'worker_crash',restart_worker),
            (4925 if live else 68,'redis_down',restart_redis),
            (7475 if live else 87,'rabbit_down',restart_mq),
            (10555 if live else 117,'postgres_disconnect',pg_disconnect)]
        if live:schedule.extend([(13965,'duplicate',duplicate),(16485,'worker_crash',restart_worker),(20455,'storage',store_fault)])
        for at,event,injector in schedule:
            while p.poll() is None:
                remaining=start+at-time.monotonic()
                if remaining<=0:break
                time.sleep(min(remaining,30))
                guard()
            if p.poll() is not None:
                log_event(path,start,event,'not_executed')
                continue
            t=time.monotonic()
            log_event(path,start,event,'begin')
            try:
                data=injector()
                log_event(path,start,event,'pass',time.monotonic()-t,**data)
            except Exception as e:
                errors.append(event)
                log_event(path,start,event,'error',time.monotonic()-t,reason=type(e).__name__)
        while p.poll() is None:
            try:p.wait(timeout=60)
            except subprocess.TimeoutExpired:
                if shutil.disk_usage(BASE).free<8*1024**3:
                    p.terminate()
                    errors.append('disk_guard')
                    break
        put(path/'fault_errors.json',errors)
    return run

def endurance(tag='soak',live=True):
    span=21600 if live else 132
    opts='-wall -1 -create 0.1 -query 5 -limit 400 -heavy 15' if live else '-wall 30 -create 0.5 -query 5 -limit 110 -heavy 15'
    path=RESULT/tag
    try:
        boot(tag,'--tenants 100 --accounts 2 --mixed --workers 2 --transfer 2 --admin 1 --api 2 --wall')
        r=go(tag+'/live',opts+f' -active -duration {span}s -faults soak -model seedance-2.6',
             2,True,10 if live else 1,1050 if live else 160,inject(tag,live))
        s=check(tag)
        assert not r['interrupted'] and r['elapsed_s']>=span
        assert not read(path/'live/fault_errors.json')
        assert not s['unobserved_commit'] and not s['deadlocks']
        assert s['transfer_retries']>0 and s['rejected']>0 and s['throttled']>0
        assert once("select count(*) n from exception_cases where closed_at is null")['n']==0
        assert mq()['ready']==0
        note('validated',tag)
    finally:stop()
    archive(tag)

if __name__=='__main__':
    if sys.argv[1:] not in (['smoke'],['soak']):raise SystemExit('pass smoke or soak')
    with serial():endurance('soak' if sys.argv[1]=='soak' else 'faults',sys.argv[1]=='soak')

