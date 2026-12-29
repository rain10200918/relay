"""Load and crash experiments only on the isolated 8910 lab."""
import concurrent.futures as cf
import datetime
import json
import os
import subprocess
import sys
import threading
import time
import urllib.request as http
from pathlib import Path

import psycopg2
from bench_cluster import STATE, BASE, URL, command

if not __debug__:
    raise RuntimeError('Use python3 without -O to keep safety checks active.')
RESULTS = BASE / 'metrics'
RESULTS.mkdir(exist_ok=True)
LABEL = datetime.datetime.now().strftime('b%y%m%d%H%M%S')
ENV = {k:v for k,v in os.environ.items() if k in ['PATH','HOME','LANG','TMPDIR']}
ENV.update(dict(l.split('=',1) for l in (BASE/'.env').read_text().splitlines()
                if l.startswith(('RELAY_ADMIN_KEY=','RELAY_API_KEY='))))
ENV.update(PGHOST=str(STATE/'pgsocket'), PGPORT='58431', PGDATABASE='postgres', PGUSER='relay')
opener=http.build_opener(http.ProxyHandler({}),http.HTTPRedirectHandler())

def connect():
    db = psycopg2.connect(host=ENV['PGHOST'], port=58431, dbname='postgres', user='relay',
                          application_name='bench-observer', options='-c search_path=relay,public,pg_catalog -c statement_timeout=20000')
    db.autocommit=True
    return db

def rows(sql,args=None):
    with db.cursor() as cursor:
        cursor.execute(sql,args)
        return cursor.fetchall() if cursor.description else []

def value(sql,args=None):
    return rows(sql,args)[0][0]

def wait_for(condition, timeout=60, interval=.1):
    start=time.monotonic()
    while time.monotonic()-start<timeout:
        if condition(): return round(time.monotonic()-start,3)
        time.sleep(interval)
    raise TimeoutError(f'condition not met in {timeout}s')

def start_window():
    return value('select clock_timestamp()::text')

def save(name, data):
    (RESULTS/(LABEL+'-'+name+'.json')).write_text(json.dumps(data,ensure_ascii=False,indent=2)+'\n')

def load(name, mode='submit', n=1, c=1, repeat=1, model='seedance-2.6', seconds=5, prompt='本地压测',prefix=None):
    args=[STATE/'bin/load','-url',URL,'-mode',mode,'-n',str(n),'-c',str(c),'-repeat',str(repeat),
          '-prefix',prefix or LABEL+'-'+name,'-model',model,'-seconds',str(seconds),'-prompt',prompt]
    data=json.loads(subprocess.check_output(args,env=ENV))
    save(name,data)
    print(name, data['status'],round(data['ok_rps'],2),'ok/s, p95',round(data['p95_ms'],2),
          'ms, unique', data.get('unique_ids'),data.get('errors'),flush=True)
    return data

def check(r):
    assert r['ok']==r['n'] and not r.get('id_conflicts') and not r.get('missing_keys'),r
    return r

def audit(name,since='-infinity'):
    a=json.loads(subprocess.check_output(['psql','-XqAt','-v','ON_ERROR_STOP=1','-v','since='+since,
                    '-f',Path(__file__).with_name('bench_audit.sql')],env=ENV))
    save(name+'-audit',a)
    print(name,a['window']['status'],'duration',a['window']['close_span_s'],'s',flush=True)
    return a

def proxy_stats():
    return json.load(opener.open('http://127.0.0.1:8915/healthz',timeout=3))

def ensure():
    assert all(s['ready'] for s in command('status').values())
    assert json.load(opener.open(URL+'/healthz',timeout=3))['mode']=='mock'
    assert value("select count(*) from tenants")==1
    assert Path(value("show data_directory")).resolve()==(STATE/'pg').resolve()

def idle(minimum=0):
    assert value('select outstanding from tenants')==0
    assert value('select available_mu from wallets')>=minimum*1000000, 'Not enough simulated balance for this run'
    assert value("select count(*) from holds where state='open'")==0

def chaos():
    idle(84)
    since=start_window()
    startup=command('status')
    first_deadlocks=value("select deadlocks from pg_stat_database where datname=current_database()")
    info={}
    try:
        command('stop','transfer2')
        check(load('confirm',n=32,c=32,repeat=4,seconds=16,prompt='[202] 故障恢复'))
        wait_for(lambda:value("select count(*) from attempts a join tasks t on t.id=a.task_id where t.created_at>=%s and a.upstream_id is not null",(since,))==8)
        command('crash','worker1')
        print('worker1 killed after eight durable receipts',flush=True)
        command('crash','api2')
        command('crash','admin2')
        time.sleep(.5)
        check(load('survivor','balance',300,30))
        check(load('survivor-admin','overview',10,3))
        check(load('confirm-replay',n=32,c=32,repeat=4,seconds=16,prompt='[202] 故障恢复',prefix=LABEL+'-confirm'))
        sql="""select array_agg(d.attempt_id::text) from app_delivery d
               where d.tries=1 and d.done_at is null and d.retry_at>clock_timestamp()+interval '6 seconds'"""
        wait_for(lambda:value(sql) is not None,timeout=90,interval=.01)
        command('crash','transfer1')
        claimed=value(sql)
        assert claimed, 'missed the transfer claim'
        info['killed_leases']=len(claimed)
        info['frozen_during_crash_mu']=value("""select sum(h.amount_mu)::bigint from holds h join attempts a using(task_id)
           where a.id=any(%s::uuid[]) and h.state='open'""",(claimed,))
        assert info['frozen_during_crash_mu']==len(claimed)*8000000,info
        print('transfer1 killed with in-flight leases',info,flush=True)
        command('start','transfer2')
        for name in ('api2','admin2'):command('start',name)
        time.sleep(.5)
        for case in ('429','refund','fail','reject'):
            check(load('case'+case,n=8,c=8,repeat=4,model='happywan',prompt='['+case+'] 恢复演练'))
        wait_for(lambda:value("select outstanding from tenants")==0,timeout=200,interval=.5)
        info['retried']=rows("""select d.tries,round(extract(epoch from d.done_at-a.finished_at),3)::float8,t.status
               from app_delivery d join attempts a on a.id=d.attempt_id join tasks t on t.id=a.task_id
               where a.id=any(%s::uuid[])""",(claimed,))
        assert all(r[0]==2 and r[2]=='succeeded' for r in info['retried'])
        assert startup['transfer2']['pid']!=command('status')['transfer2']['pid']
        info['deadlocks_delta']=value("select deadlocks from pg_stat_database where datname=current_database()")-first_deadlocks
        print(info,flush=True)
        save('recovery',info)
        a=audit('recovery',since)
        assert a['window']['status']=={'succeeded':10,'failed':6},a['window']
    finally:
        for name in ('admin2','api2','transfer2','transfer1','worker1'):
            command('start',name)

def reads():
    save('lb-before',proxy_stats())
    for mode,n,cs in [('balance',30000,[32,128,256]),('models',12000,[32,128,256]),
                      ('quote',8000,[32,128,256]),('overview',320,[8,32])]:
        for c in cs:
            check(load('read-'+mode+str(c),mode,n,c))
    save('lb-after',proxy_stats())

def cancel(task):
    req=http.Request(URL+'/v1/tasks/'+task+'/cancel',data=b'{}',
                     headers={'Authorization':'Bearer '+ENV['RELAY_API_KEY'],'Content-Type':'application/json'})
    with opener.open(req,timeout=40) as r:
        row=json.load(r)
    assert row['status']=='canceled' and row['charged_mu']==0 and row['held_mu']==0,task

def sample_lock(stop,summary):
    sample=connect()
    try:
        with sample.cursor() as cur:
            while not stop.wait(.015):
                cur.execute("""select count(*),count(*) filter(where wait_event_type='Lock'),
                  count(*) filter(where wait_event_type='Lock' and (query like 'select %from tenants%' or query like 'select admit_local(%'))
                  from pg_stat_activity where application_name like 'bench-api%' and state='active'""")
                active,locks,tenant=cur.fetchone()
                summary['samples']+=1
                summary['active']+=active
                summary['lock']+=locks
                summary['tenant']+=tenant
                summary['peak']=max(summary['peak'],locks)
    finally:
        sample.close()

def counters():
    return {name:(n,ms) for name,n,ms in rows("""select stage,sum(calls)::bigint,sum(total_exec_time) from (
       select case when query like 'select %from tenants%for no key update%' then 'tenant_lock'
                   when query like 'select admit_local(%' then 'admit_including_lock'
                   when query like 'select submit_order(%' then 'submit'
                   when query like 'select enqueue_fair(%' then 'enqueue'
                   when query like 'select jsonb_build_object%t.id=%uuid%' then 'lookup'
                   when lower(query)='commit' then 'commit' end stage,calls,total_exec_time
       from pg_stat_statements where dbid=(select oid from pg_database where datname=current_database())) s
       where stage is not null group by stage""")}

def burst(name,n,c,img=False,over=False):
    idle()
    before=value('select available_mu from wallets')
    prefix=LABEL+'-'+name
    measured=dict(samples=0,active=0,lock=0,tenant=0,peak=0)
    start=counters()
    stop=threading.Event()
    watcher=threading.Thread(target=sample_lock,args=(stop,measured),daemon=True)
    watcher.start()
    try:
        result=load(name,n=n,c=c,model='gpt-image-2.6' if img else 'seedance-2.6')
    finally:
        stop.set()
        watcher.join()
        summary={}
        for k,(calls,total) in counters().items():
            cnt=calls-start.get(k,(0,0))[0]
            if cnt:
                summary[k]=[cnt,round((total-start.get(k,(0,0))[1])/cnt,3)]
        tasks=[v[0] for v in rows("select id::text from tasks where starts_with(idem_key,%s) and status='queued'",(prefix+'-',))]
        held=value('select held_mu from wallets')
        save(name+'-sample',dict(measured,stages_calls_meanms=summary,held_mu=held,queued=len(tasks)))
        with cf.ThreadPoolExecutor(max_workers=12) as clients:
            list(clients.map(cancel,tasks))
        idle()
        assert value('select available_mu from wallets')==before
    expect=100 if over else n
    assert len(tasks)==result['unique_ids']==result['ok']==expect,result
    assert held==expect*(200000 if img else 2500000)
    if over:
        assert result['status']=={'202':100,'429':n-100},result
        assert result['errors']=={'http_429:backlog_full':n-100},result
    else:
        check(result)

def admission():
    idle(250)
    since=start_window()
    assert value("select max_outstanding from tenants")==100
    command('stop','worker1')
    command('stop','worker2')
    try:
        burst('backpressure',512,128,over=True)
        for iteration in range(2):
            for c in (8,32,100):
                burst('video'+str(c)+'r'+str(iteration),100,c)
        rows("update tenants set max_outstanding=1000 where outstanding=0")
        for replicas,c in [(2,32),(1,32),(2,128),(2,32)]:
            if replicas==1:
                command('stop','api2')
                time.sleep(.6)
            elif not command('status')['api2']['ready']:
                command('start','api2')
                time.sleep(.6)
            check(load('warm-'+str(replicas)+'-'+str(c)+'-'+str(value('select count(*) from tasks')),'balance',200,16))
            burst('img'+str(replicas)+'c'+str(c)+'-'+str(value('select count(*) from tasks')),1000,c,img=True)
    finally:
        rows("update tenants set max_outstanding=100")
        command('start','api2')
        command('start','worker1')
        command('start','worker2')
    drain=wait_for(lambda:value("select count(*) from outbox where event_type='task.accepted' and published_at is null")==0,timeout=240,interval=.5)
    queue=value('select count(*) from dispatch_queue')
    print('publish backlog drained in',drain,'s; remaining queue rows',queue,flush=True)
    save('drain',dict(after_worker_start_s=drain,remaining_queue=queue))
    audit('admission',since)

def normal():
    idle(160)
    since=start_window()
    check(load('normal64',n=512,c=128,repeat=8))
    wait_for(lambda:value('select outstanding from tenants')==0,timeout=300,interval=.5)
    result=audit('normal',since)
    assert result['window']['status']=={'succeeded':64}

def poll_count():
    key=value("select 'relay:{'||id::text||'}:minute' from provider_scopes")
    return int(subprocess.check_output(['redis-cli','-s',STATE/'redis/redis.sock','ZCOUNT',
               key,'('+str(int(time.time()*1e6-60000000)),'+inf']))

def mixed():
    """Use real tenant/quota limits and record the Redis issuance window."""
    idle()
    assert value('select count(*) from dispatch_queue')==0
    assert value('select max_outstanding from tenants')==100
    assert value('select available_mu from wallets')>=504000000
    since=start_window()
    deadlocks=value("select deadlocks from pg_stat_database where datname=current_database()")
    metrics={'initial_poll_count':poll_count(),'points':[]}
    start=time.monotonic()
    with cf.ThreadPoolExecutor(max_workers=2) as clients:
        result=[clients.submit(load,'mixed'+str(s),'submit',48,48,1,'seedance-2.6',s) for s in [5,16]]
        for future in result:check(future.result())
    metrics['accept_s']=time.monotonic()-start
    while True:
        status=dict(rows('select status,count(*) from tasks where created_at>=%s group by status',(since,)))
        point=dict(seconds=round(time.monotonic()-start,3),polls60=poll_count(),status=status,
                   occupied=value('select max(occupied) from quota_buckets'))
        metrics['points'].append(point)
        if len(metrics['points'])%10==1:print(point,flush=True)
        save('mixed-series',metrics)
        if value('select outstanding from tenants')==0:break
        assert time.monotonic()-start<450
        time.sleep(1)
    metrics['deadlocks_delta']=value("select deadlocks from pg_stat_database where datname=current_database()")-deadlocks
    save('mixed-series',metrics)
    a=audit('mixed',since)
    assert a['window']['status']=={'succeeded':96} and a['window']['captured_mu']==504000000
    assert a['window']['sent_peak']['stc-key']<=8
    assert {r['upstream_model']:r['sent'] for r in a['window']['routes']}=={'SEEDANCE_26_SECONDS':48, 'SEEDANCE_26_V3':48}
    matched=rows("""select t.params->>'duration',v.upstream_model,f.net_mu,h.captured_mu,count(*)
        from tasks t join attempts a on t.id=a.task_id join route_versions v on v.id=a.version_id
        join funding_holds f on f.attempt_id=a.id join holds h on h.task_id=t.id
        where t.created_at>=%s group by 1,2,3,4 order by 1""",(since,))
    save('match',matched)
    assert matched==[('16','SEEDANCE_26_V3',550000,8000000,48),('5','SEEDANCE_26_SECONDS',175000,2500000,48)]
    assert max(s['polls60'] for s in metrics['points'])<=60

def recovery_probe():
    idle(10)
    def left():
        return value("select count(*) from dispatch_queue q join tasks t on t.id=q.task_id where t.terminal_at is not null")
    first=left()
    since=start_window()
    check(load('probe',n=4,c=4))
    series=[]
    t=time.monotonic()
    while True:
        item=[round(time.monotonic()-t,3),left(),value('select count(*) from attempts a join tasks t on t.id=a.task_id where t.created_at>=%s',(since,))]
        series.append(item)
        save('queue-probe',dict(initial=first,series=series))
        if item[2]==4:break
        assert item[0]<800
        time.sleep(5)
    wait_for(lambda:value("select outstanding from tenants")==0,timeout=120)
    audit('probe',since)

def media():
    import check as smoke
    idle(30)
    since=start_window()
    smoke.base=URL
    smoke.root=BASE
    smoke.tokens={k:v for k,v in ENV.items() if k in ('RELAY_API_KEY','RELAY_ADMIN_KEY')}
    save('media-before',proxy_stats())
    smoke.main()
    save('media-after',proxy_stats())
    audit('media',since)



if __name__=='__main__':
    modes={'probe':recovery_probe,'mixed':mixed,'media':media,'normal':normal,'reads':reads,'chaos':chaos,'admission':admission,'audit':lambda:audit('final')}
    if len(sys.argv)!=2 or sys.argv[1] not in modes:
        raise SystemExit('usage: bench_run.py normal|reads|chaos|admission|probe|mixed|media|audit')
    db=connect()
    ensure()
    modes[sys.argv[1]]()
