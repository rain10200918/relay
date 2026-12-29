"""End-to-end delivery with one opt-in event Key and one polling-only Key."""
import asyncio
import collections
import json
import os
import sys
import time

import aiohttp
import multi_cluster as cluster
import multi_run as run
import multi_verify as audit

if not __debug__ or not cluster.POLICY.startswith('events'):
    raise RuntimeError('requires the isolated events lab')
BATCH=12
phases=('online','disconnected','reconnected')


async def send(session,phase):
    async def post(i):
        user=run.tenants[i%len(run.tenants)]
        body=dict(model='seedance-2.6',prompt='[wall=38] 仅本地事件测试',resolution='720p',
                  duration=5,aspect_ratio='16:9',route_class='standard',references=[])
        async def submit():
            for k in range(5):
                before=run.counters['submit:503']
                try:
                    return await run.request(session,user['key'],'/v1/videos','submit',202,body,f'{phase}-{i}')
                except RuntimeError:
                    if run.counters['submit:503']==before or k==4:raise
                    await asyncio.sleep(0.5*(k+1))
        a,b=await asyncio.gather(submit(),submit())
        assert a['id']==b['id']
        return a['id']
    ids=await asyncio.gather(*(post(i) for i in range(BATCH)))
    assert len(set(ids))==BATCH
    run.owned.update({key:(phase,i) for i,key in enumerate(ids)})
    return ids


async def drain(session,phase,ids):
    deadline=run.now()+110
    while True:
        rows=run.sql("select status,count(*) from tasks where idem_key like %s group by status", (phase+'-%',))
        if dict(rows).get('succeeded',0)==BATCH:break
        if run.now()>deadline:raise TimeoutError((phase,rows))
        await asyncio.sleep(1)
    for i,task in enumerate(ids):
        row=await run.request(session,run.tenants[i%8]['key'],'/v1/tasks/'+task,'task')
        assert row['held_mu']==0 and row['charged_mu']==2500000 and row['outputs']
    run.mark('completed',phase=phase)


async def drive():
    run.start=time.monotonic()
    if '--resume-first' in sys.argv:
        assert [x['event'] for x in audit.load('events')]==['start']
        assert not run.sql("select 1 from tasks where idem_key not like 'online-%'")
        run.events.extend(audit.load('events'))
        run.start-=run.sql('select extract(epoch from clock_timestamp()-%s::timestamptz)::float',(audit.load('scenario')['start'],))[0][0]
    else:
        assert run.sql('select count(*) from tasks')[0][0]==0
        run.metrics.mkdir(mode=0o700,exist_ok=False)
        run.save('scenario',dict(start=run.sql("select clock_timestamp()::text")[0][0],orders=3*BATCH))
    marker=cluster.folder(run.sites[0])/'events-off'
    async with aiohttp.ClientSession(trust_env=False,timeout=aiohttp.ClientTimeout(total=45)) as session:
        run.mark('retry_same_ids' if '--resume-first' in sys.argv else 'start')
        await drain(session,phases[0],await send(session,phases[0]))
        ids=await send(session,phases[1])
        # Streams rotate within 30 seconds. Existing orders must survive
        # rejected handshakes without a second POST or a lost watchdog.
        marker.touch(exist_ok=False)
        try:
            run.mark('interrupt_streams')
            await drain(session,phases[1],ids)
        finally:
            marker.unlink(missing_ok=True)
            run.mark('restore_streams')
        await asyncio.sleep(18)
        await drain(session,phases[2],await send(session,phases[2]))
        run.save('http',run.summary())


async def verify():
    data=audit.cli_audit()
    count=BATCH*len(phases)
    ledger=data['global']
    for k in ('customer','dispatch','procurement'):
        assert not any(v for label,v in ledger[k].items() if label not in ('available_mu','spent_mu','slots'))
    assert all(s['occupied']==0 and s['peak']<=s['max_active'] for s in ledger['dispatch']['slots'].values())
    assert ledger['orders']==count and ledger['procurement']['spent_mu']==count*175000
    assert ledger['customer']['available_mu']==80_000_000_000-count*2500000
    assert audit.load('http')['counts']['submit:202']==2*count
    rows=run.sql("""select split_part(t.idem_key,'-',1),ac.alias,a.upstream_id,
        j.ready_notified_at is not null,extract(epoch from t.terminal_at)*1000,
        (select count(*) from app_channel_events where attempt_id=a.id and stage='poll')
        from tasks t join attempts a on a.task_id=t.id join accounts ac on ac.id=a.account_id
        join jobs j on j.attempt_id=a.id and j.kind='verify'
        where t.status='succeeded' and j.done_at is not null""")
    stats=collections.defaultdict(list)
    assert len(rows)==len({x[2] for x in rows})==count
    assert len(list((cluster.folder(run.sites[0])/'receipts').glob('local_*.json')))==count
    for phase,alias,up,notified,closed,polls in rows:
        receipt=json.loads((cluster.folder(run.sites[0])/'receipts'/(up+'.json')).read_text())['Record']
        assert receipt['Polls']==polls>0 and receipt['SeenAt']>=receipt['ReadyAt']
        assert not notified or (alias=='K-01' and phase!='disconnected')
        stats[(phase,alias)].append((int(notified),polls,(float(closed)-receipt['ReadyAt'])/1000))
    result=[]
    for phase in phases:
        for alias in ('K-01','K-01-02'):
            sample=stats[phase,alias]
            assert sample
            n,p,l=map(sum,zip(*sample))
            if alias=='K-01' and phase!='disconnected':assert n>0
            item=dict(phase=phase,alias=alias,tasks=len(sample),hints=n,polls=p,
                      mean_polls=round(p/len(sample),2),mean_after_ready=round(l/len(sample),3))
            print(item)
            result.append(item)
    downloads=await audit.readback(audit.get_rows(run.db,audit.load('scenario')),run.lab)
    audit.save('ledger',data)
    audit.save('verified',dict(orders=count,downloads=downloads,drift_mu=0,phases=result))


if __name__=='__main__':
    os.umask(0o077)
    if '--verify' not in sys.argv: asyncio.run(drive())
    asyncio.run(verify())
