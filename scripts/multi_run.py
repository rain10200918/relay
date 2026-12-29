"""Sustained closed-loop traffic through the real API replicas. isolated loopback labs only."""
import argparse
import asyncio
import collections
import json
import math
import os
import subprocess
import time

import aiohttp
import multi_cluster as cluster

if not __debug__:
    raise RuntimeError('run without Python -O')
if __name__=='__main__' and cluster.ADAPTIVE:
    raise SystemExit('use keys_run.py or events_run.py for multi-key profiles')
base=cluster.BASE
state=cluster.STATE
metrics=base/'metrics'
lab=cluster.config()
tenants=lab['tenants']
sites=lab['stations']
admin=cluster.env()['RELAY_ADMIN_KEY']
db=cluster.connect()
stats=collections.defaultdict(list)
events=[]
samples=[]
counters=collections.Counter()
owned={}
start=None

def sql(query,args=None):
    with db.cursor() as c:
        c.execute(query,args)
        return c.fetchall()

def now():
    return round(time.monotonic()-start,4)

def save(name,data):
    p=metrics/(name+'.json')
    tmp=p.with_suffix('.tmp')
    tmp.write_text(json.dumps(data,ensure_ascii=False,indent=1)+'\n')
    tmp.replace(p)

def mark(event,**extra):
    item=dict(t=now(),event=event,**extra)
    print(item,flush=True)
    events.append(item)
    save('events',events)

def summary():
    def describe(v):
        v=sorted(v)
        return dict(n=len(v),p50_ms=v[math.ceil(.5*len(v))-1],p95_ms=v[math.ceil(.95*len(v))-1],
                    p99_ms=v[math.ceil(.99*len(v))-1],max_ms=v[-1])
    return dict(requests={k:describe(v) for k,v in stats.items()},counts=counters,
                unique=len(owned),elapsed=now())

async def request(session, key, path, label, expected=200, data=None, idem=None, port=cluster.BASE_PORT):
    before=time.monotonic()
    hdr={'Authorization':'Bearer '+key}
    if idem: hdr['Idempotency-Key']=idem
    async with session.request('GET' if data is None else 'POST',f'http://127.0.0.1:{port}'+path,
                json=data,headers=hdr,allow_redirects=False) as r:
        body=await r.read()
        counters[f'{label}:{r.status}']+=1
        stats[label].append(round((time.monotonic()-before)*1000,3))
        if r.status!=expected:
            print('unexpected HTTP response',label,expected,r.status,body[:140] if r.status>=400 else '',flush=True)
            raise RuntimeError('unexpected response')
        if expected!=200 and expected!=202: return
        return json.loads(body)

async def checks(session):
    assert len(sites)==4 and len(tenants)==8
    assert all(s['ready'] for s in cluster.command('status').values())
    assert sql('select count(*) from tasks')[0][0]==0
    assert sql("select count(*) from provider_model_gate where state='enabled'")[0][0]==12
    for i,s in enumerate(sites):
        await request(session,sites[(i+1)%4]['key'],'/api/open/v1/models','wrong_key',401,port=s['port'])
        rows=await request(session,s['key'],'/api/open/v1/models','catalog',port=s['port'])
        assert {q['model']:q['resolutionPrices']['720p'] for q in rows if q['model'].startswith('SEEDANCE_26_') and q['model'] in ('SEEDANCE_26_V3','SEEDANCE_26_SECONDS')}=={'SEEDANCE_26_V3':s['fixed'],'SEEDANCE_26_SECONDS':s['second']}
    for t in tenants:
        b=await request(session,t['key'],'/v1/balance','balance')
        assert b['held_mu']==0 and b['available_mu']==10_000_000_000
    assert len(await request(session,admin,'/control/lab','admin',port=cluster.BASE_PORT+2))==4

async def lane(session,ti,slot,duration,depth):
    customer=tenants[ti]
    generation=0
    while now()<duration:
        serial=generation*depth+slot
        idem=f'multi-{serial:05d}'
        seconds=5 if (slot+generation+ti)%2==0 else 16
        # Every tenant deliberately uses the same idempotency keys.
        scenario=({2:'[fail]',4:'[202]'}.get(serial,''))
        if serial==12 and ti%2==0:scenario='[429]'
        body=dict(model='seedance-2.6',prompt=scenario+' 本地多站持续压测',resolution='720p',
                  duration=seconds,aspect_ratio='16:9',route_class='standard',references=[])
        async def post():
            return await request(session,customer['key'],'/v1/videos','submit',202,body,idem)
        orders=await asyncio.gather(post(),post())
        task=orders[0]['id']
        assert task and orders[1]['id']==task and task not in owned
        owned[task]=(customer['name'],idem)
        if not generation:
            other=tenants[(ti+1)%len(tenants)]
            await request(session,other['key'],'/v1/tasks/'+task,'foreign',404)
        while True:
            await asyncio.sleep(1)
            row=await request(session,customer['key'],'/v1/tasks/'+task,'task')
            assert row['id']==task
            if row['status'] in ('succeeded','failed','canceled'):
                success=scenario!='[fail]'
                assert row['status']==('succeeded' if success else 'failed'),(row['status'],scenario)
                assert row['held_mu']==0 and row['charged_mu']==(seconds*500000 if success else 0)
                assert bool(row.get('outputs'))==success
                break
            if now()>duration+240: raise TimeoutError('order did not finish within drain window')
        generation+=1

async def until(t):
    await asyncio.sleep(max(0,t-now()))

async def fault():
    site=sites[1]
    d=cluster.folder(site)
    await until(50)
    (d/'unhealthy').touch(exist_ok=False)
    mark('health_down',site=site['code'])
    try:
        await until(51)
        (d/'reject').touch(exist_ok=False)
        mark('new_orders_down',site=site['code'])
        await until(111)
    finally:
        (d/'reject').unlink(missing_ok=True)
        (d/'unhealthy').unlink(missing_ok=True)
        mark('new_orders_up',site=site['code'])
    # Stop a process with active receipts. Avoid deliberately losing a POST in flight.
    await until(124)
    hard=sites[2]
    while True:
        occupied,latest,submitting=sql("""select count(*) filter(where a.state in ('accepted','running','unknown')),
            extract(epoch from now()-max(a.sent_at))::float,count(*) filter(where a.state='submitting')
            from attempts a join accounts ac on ac.id=a.account_id join channels ch on ch.id=ac.channel_id
            where ch.code=%s""",(hard['code'],))[0]
        if occupied>=2 and latest and latest>.16 and not submitting: break
        if now()>151: raise RuntimeError('could not find an active upstream for hard outage')
        await asyncio.sleep(.08)
    old=(await asyncio.to_thread(cluster.command,'crash','mock3'))['mock3']
    assert not old['ready']
    mark('process_down',site=hard['code'],inflight=occupied)
    try:
        await until(181)
    finally:
        if cluster.POLICY: mark('process_restart',site=hard['code'])
        up=(await asyncio.to_thread(cluster.command,'start','mock3'))['mock3']
        assert up['ready']
        mark('process_up',site=hard['code'])

def poll_counts(keys):
    # Sample all Redis budgets on one connection. Count only entries inside
    # the sliding minute, even if an idle key has old records.
    query="local t=redis.call('time');local m=t[1]*1000000+t[2]-60000000;local r={};for i,k in ipairs(KEYS) do r[i]=redis.call('ZCOUNT',k,'('..string.format('%.0f',m),'+inf') end;return r"
    output=subprocess.check_output(['redis-cli','-s',state/'redis/redis.sock','--raw','EVAL',query,str(len(keys)),*keys])
    return [int(x) for x in output.splitlines()]

async def observe(session,done):
    keys=[f'relay:{{{scope}}}:{key}:minute' for scope,key in sql("""select cr.scope_id::text,cr.id::text from provider_credentials cr
       join accounts a on a.id=cr.account_id join channels ch on a.channel_id=ch.id order by ch.code""")]
    tick=0
    while True:
        rows=await request(session,admin,'/control/lab','admin',port=cluster.BASE_PORT+2)
        counts=await asyncio.to_thread(poll_counts,keys)
        assert len(counts)==len(rows)==4 and max(counts)<=60
        for s,q,n in zip(sites,rows,counts):
            assert q['code']==s['code'] and 0<=q['occupied']<=q['limit']==s['limit'] and q['routes']>=2,q
            q['polls60']=n
        status=dict(sql('select status,count(*) from tasks group by status'))
        open_orders=sql('select sum(outstanding)::int from tenants')[0][0]
        samples.append(dict(t=now(),states=status,open=open_orders,sites=rows))
        if tick%10==0 or done.is_set():
            print('t',now(),'open',open_orders,status,'slots',[x['occupied'] for x in rows],'polls',counts,flush=True)
            save('series',samples)
            save('http',summary())
        if done.is_set():return
        tick+=1
        await until(tick)

async def main(duration,depth):
    global start
    assert 240<=duration<=600 and 4<=depth<=24
    metrics.mkdir(mode=0o700,exist_ok=False)
    done=asyncio.Event()
    async with aiohttp.ClientSession(connector=aiohttp.TCPConnector(limit=256),trust_env=False,
                                     timeout=aiohttp.ClientTimeout(total=35)) as session:
        await checks(session)
        t0=sql("select clock_timestamp()::text")[0][0]
        start=time.monotonic()
        save('scenario',dict(start=t0,duration=duration,policy=cluster.POLICY,first_poll_ms=cluster.FIRST_POLL_MS if cluster.POLICY else {},per_tenant=depth,tenants=[v['name'] for v in tenants],
               stations=[{k:v for k,v in s.items() if k not in ('key','extra')} for s in sites]))
        mark('start')
        async def traffic():
            await asyncio.gather(*(lane(session,i,j,duration,depth) for j in range(depth) for i in range(len(tenants))))
            done.set()
        async with asyncio.TaskGroup() as group:
            group.create_task(traffic())
            group.create_task(observe(session,done))
            group.create_task(fault())
        mark('drained')
        assert dict((id,(name,key)) for id,name,key in sql('select t.id::text,n.name,t.idem_key from tasks t join tenants n on n.id=t.tenant_id'))==owned
        assert all(x['ready'] for x in cluster.command('status').values())
        print('PASS completed and matched',len(owned),'distinct orders',flush=True)

if __name__=='__main__':
    parser=argparse.ArgumentParser()
    parser.add_argument('--duration',type=int,default=360)
    parser.add_argument('--per-tenant',type=int,default=16)
    options=parser.parse_args()
    os.umask(0o077)
    asyncio.run(main(options.duration,options.per_tenant))
