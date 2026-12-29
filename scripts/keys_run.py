"""Real-clock lab. No production provider, no client keys in metrics."""
import asyncio
import json
import os
import time

import aiohttp
import multi_cluster as cluster
import multi_run as run

# A 48-task block per account. Wall time and billable duration are independent.
def workload(i):
    delay={0:600,1:450,2:300,3:180,4:120,5:90,6:75}.get(i%48,30+(i%8)*5)
    flag={8:'[429]',9:'[202]',10:'[fail]'}.get(i%48,'')
    return delay,flag,(5 if i%2==0 else 16)


async def main():
    assert cluster.ADAPTIVE and __debug__
    assert all(x['ready'] for x in cluster.command('status').values())
    assert run.sql('select count(*) from tasks')[0][0]==0
    n=48*len(run.sites)
    run.metrics.mkdir(mode=0o700,exist_ok=False)
    start=run.sql("select clock_timestamp()::text")[0][0]
    run.start=time.monotonic()
    run.save('scenario',dict(start=start,profile=cluster.POLICY,cadence='bounded',eta='blended',orders=n,tenants=8))
    async with aiohttp.ClientSession(connector=aiohttp.TCPConnector(limit=128),trust_env=False,
                   timeout=aiohttp.ClientTimeout(total=70)) as session:
        async def submit(i):
            wall,flag,sec=workload(i)
            user=run.tenants[i%8]
            body=dict(model='seedance-2.6',prompt=f'[wall={wall}]'+flag+' 本地多 Key 长任务',resolution='720p',
                      duration=sec,aspect_ratio='16:9',route_class='standard',references=[])
            async def post():
                return await run.request(session,user['key'],'/v1/videos','submit',202,body,f'keys-{i:05d}')
            a,b=await asyncio.gather(post(),post())
            assert a['id']==b['id']
            return a['id']
        ids=await asyncio.gather(*(submit(i) for i in range(n)))
        assert len(set(ids))==n
        run.owned.update({key:i for i,key in enumerate(ids)})
        print('paired POSTs',2*n,'unique',n,flush=True)
        while True:
            rows=await run.request(session,run.admin,'/control/lab','admin',port=cluster.BASE_PORT+2)
            assert len(rows)==2*len(run.sites)
            states=dict(run.sql('select status,count(*) from tasks group by status'))
            sample=dict(t=run.now(),states=states,sites=rows)
            run.samples.append(sample)
            run.save('series',run.samples)
            print('t',run.now(),states,'active',[x['occupied'] for x in rows],
                  'due',[x['due'] for x in rows],flush=True)
            if states.get('succeeded',0)+states.get('failed',0)==n:break
            if run.now()>1050: raise TimeoutError(states)
            await asyncio.sleep(5)
        async def verify(i,task):
            wall,flag,sec=workload(i)
            row=await run.request(session,run.tenants[i%8]['key'],'/v1/tasks/'+task,'task')
            ok=flag!='[fail]'
            assert row['status']==('succeeded' if ok else 'failed') and row['held_mu']==0
            assert row['charged_mu']==(sec*500000 if ok else 0) and bool(row.get('outputs'))==ok
        await asyncio.gather(*(verify(i,task) for i,task in enumerate(ids)))
        run.save('http',run.summary())
        print('PASS API states and charges',n)

if __name__=='__main__':
    os.umask(0o077)
    asyncio.run(main())
