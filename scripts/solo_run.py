"""Two equal, single-provider phases on a fresh local solo_* or prev_* simulator database."""
import argparse
import asyncio
from collections import Counter
from decimal import Decimal
import json
import os
import time

import aiohttp
import multi_cluster as cluster
import multi_verify as audit
from unified_compare import redis_errors
from unified_run import MU_SEC, POK, STC, VIDEOS, body, describe, redis_counts, redis_delta, sql
from unified_verify import UNITS, get, purchase, source_check

COUNT, WINDOW = 56, 50
SITES = (STC, POK)
PROFILES = {p+s for p in ('solo_', 'prev_') for s in ('cost', 'speed', 'balanced')}


def item(i):
    tag = {5: '[fail]', 41: '[fail]', 10: '[429]', 46: '[429]'}.get(i, '')
    return VIDEOS[i%3], (15,20,25,30)[(i+i//8)%4], tag


def idem(site, i):
    return f'solo-{site}-{i//8:02d}'


async def traffic(db, lab, session, site):
    async def submit(i):
        model, seconds, tag = item(i)
        data = body(i)
        data.update(model=model, duration=seconds, max_charge_mu=seconds*MU_SEC,
                    prompt=tag+' 本地单站压测，远景日出。')
        headers = {'Authorization':'Bearer '+lab['tenants'][i%8]['key'], 'Idempotency-Key':idem(site,i)}
        async def post():
            # A local proxy can transiently report no healthy replicas.
            # Replay only the same tenant/idempotency key, count every 503.
            for attempt in range(4):
                async with session.post(cluster.URL+'/v1/videos', json=data, headers=headers,
                                        allow_redirects=False) as r:
                    if r.status == 202:
                        return (await r.json())['id']
                    assert r.status == 503 and attempt < 3, (site, i, r.status)
                    transient['503'] += 1
                await asyncio.sleep(.4 * (2**attempt))
            raise RuntimeError('submission failed')
        a, b = await asyncio.gather(post(), post())
        assert a == b and a and a not in seen
        seen.add(a)

    transient = Counter()
    seen = set()
    before = redis_counts()
    start = sql(db, 'select clock_timestamp()::text')[0][0]
    t0 = time.monotonic()
    for wave in range(6):
        await asyncio.sleep(max(0, t0+10*wave-time.monotonic()))
        first, stop = (0,16) if wave == 0 else (8+8*wave, 16+8*wave)
        await asyncio.gather(*(submit(i) for i in range(first,stop)))
        print(site,'submitted',len(seen),flush=True)
    assert len(seen)==COUNT
    while time.monotonic()-t0 < WINDOW+420:
        if sql(db,'select count(*) from tasks where created_at >= %s and terminal_at is not null',(start,)) == [(COUNT,)]:
            return dict(start=start, redis_delta=redis_delta(before), replayed_503=transient["503"])
        await asyncio.sleep(1)
    raise TimeoutError(site)


async def verify(db, lab, session, phases):
    # Reconcile each task to its quote, debit, refund and consumed dispatch permit.
    rows = audit.get_rows(db, phases[STC])
    sources = source_check(db)
    routes = audit.worker_log()
    assert len(rows)==len(sources)==len(routes)==COUNT*len(phases)
    tenants = {t['name']:i for i,t in enumerate(lab['tenants'])}
    star,pok=lab['stations']
    receipts = cluster.folder(star)/'receipts'
    mock = await get(session,pok['port'],pok['key'],'/mock-stats')
    tickets = {r['id']:r for r in mock['tasks']}
    assert len(tickets)==len(mock['tasks'])==mock['submits']==COUNT
    due = Counter()
    results = {}
    for site, phase in phases.items():
        staged = audit.get_rows(db,phase)
        staged = [r for r in staged if r[3].startswith('solo-'+site+'-')]
        assert len(staged)==COUNT and len({r[2] for r in staged})==COUNT
        actual = {r[9] for r in staged}
        expected = set(tickets) if site==POK else {f.stem for f in receipts.glob('local_*.json')}
        assert len(actual)==COUNT and actual==expected
        waits, deliveries, closes, orders = [], [], [], set()
        keys, upstreams, workers = Counter(), Counter(), Counter()
        sale = cost = release = polls = 0
        for row in staged:
            (aid,name,task,key,state,seconds,channel,up,rid,remote,cap,net,charged,
             created,sent,finished,closed,stage,wire,tries,digest,size) = row
            i = int(key.rsplit('-',1)[1])*8+tenants[name]
            model,duration,tag = item(i)
            assert key==idem(site,i) and seconds==duration and channel==site
            assert 0<=created<=sent<=finished<=closed and remote
            orders.add(i)
            alias,product,seq,hold,currency,native,quoted,debit,refund,booked,retry,n_poll,n_submit = sources[aid]
            assert seq==n_submit==1 and not retry and n_poll>=1
            assert product==model and hold==seconds*MU_SEC
            assert cap==quoted==purchase(site,up,model,duration)==native*UNITS[site]
            assert currency==('HAPPY_BEANS' if site==STC else 'KOKO_POINTS')
            success = tag!='[fail]'
            assert state==stage==('succeeded' if success else 'failed')
            assert charged==(hold if success else 0) and net==booked==(cap if success else 0)
            assert debit==(native if success or site==POK else 0)
            assert refund==(native if not success and site==POK else 0)
            if site==STC:
                receipt=json.loads((receipts/(remote+'.json')).read_text(),parse_float=Decimal)['Record']
                assert receipt['WireHash']==wire and receipt['Model']==up and receipt['Polls']==n_poll
                assert receipt['Beans']==native
            else:
                ticket=tickets[remote]
                assert ticket['model']==up and ticket['points']==native and ticket['polls']==n_poll
                assert ticket['state']==('completed' if success else 'failed')
            worker,choices = routes[aid]
            assert all(c['site']==site and c['metrics']['policy']==cluster.STRATEGY for c in choices)
            assert choices[0]['cost']==cap and choices[0]['model']==up
            keys[alias]+=1
            upstreams[up]+=1
            workers[worker]+=1
            polls+=n_poll
            waits.append(sent-created)
            closes.append(closed)
            if success:
                assert tries>=1 and digest and size>0
                deliveries.append(closed-created)
            due[name]+=charged
            sale+=charged
            cost+=net
            release+=hold-charged
        assert orders==set(range(COUNT))
        elapsed = max(closes)
        gaps = sql(db, """with e as (
           select e.code, lead(e.at) over(partition by e.attempt_id order by e.at,e.event_id)-e.at as gap
           from app_channel_events e join attempts a on a.id=e.attempt_id
           join tasks t on t.id=a.task_id where e.stage='poll' and t.idem_key like %s)
           select extract(epoch from gap)::float from e where code='limited/RATE_LIMITED'""",
           ('solo-'+site+'-%',))
        assert len(gaps)==2 and all(g[0]>=2 for g in gaps)
        downloads = await audit.readback(staged,lab)
        assert downloads==8
        results[site]=dict(**phase,orders=COUNT,http_posts=2*COUNT+phase.get("replayed_503", 0),delivered=len(deliveries),
            failed=COUNT-len(deliveries),seconds=round(elapsed,3),
            delivered_per_minute=round(len(deliveries)*60/elapsed,3),
            delivered_in_window=sum(r[16]<WINDOW and r[4]=='succeeded' for r in staged),
            wait_s=describe(waits),delivery_s=describe(deliveries),purchase_mu=cost,
            charged_mu=sale,released_mu=release,authorized_mu=sale+release,drift_mu=0,
            cross_provider=0,duplicate_captures=0,limited=len(gaps),min_retry_s=round(min(g[0] for g in gaps),3),
            polls=polls,keys=keys,workers=workers,upstream_models=upstreams,download_checks=downloads,
            worker_redis_timeout_lines=redis_errors(audit.metrics,phase['start'],elapsed))
    for t in lab['tenants']:
        bal=await get(session,cluster.BASE_PORT,t['key'],'/v1/balance')
        assert bal['available_mu']==10_000_000_000-due[t['name']] and not bal['held_mu']
    pok_balance = await get(session,pok['port'],pok['key'],'/v1/balance')
    assert pok_balance['balance_points']*UNITS[POK]==100_000*UNITS[POK]-results[POK]['purchase_mu']
    ledger = audit.cli_audit()['global']
    assert ledger['orders']==len(rows)
    for group in ('customer','dispatch','procurement'):
        for key,value in ledger[group].items():
            if key not in ('slots','open_cases','available_mu','spent_mu'):
                assert not value, (group,key,value)
    assert ledger['dispatch']['open_cases']==({'poll_refunded':2} if POK in phases else {})
    assert all(not x['occupied'] and x['peak']<=x['max_active'] for x in ledger['dispatch']['slots'].values())
    assert ledger['procurement']['spent_mu']==sum(r['purchase_mu'] for r in results.values())
    assert ledger['customer']['available_mu']==80_000_000_000-sum(due.values())
    assert sql(db,'select deadlocks from pg_stat_database where datname=current_database()')==[(0,)]
    result=dict(profile=cluster.POLICY,strategy=cluster.STRATEGY,tenants=8,submission_window_s=WINDOW,
                initial=16,per_wave=8,every_s=10,sites=results,open_cases=ledger['dispatch']['open_cases'],
                deadlocks=0,drift_mu=0)
    audit.save('solo',result)
    print('PASS',json.dumps(result),flush=True)


async def main(verify_only):
    if not __debug__ or cluster.POLICY not in PROFILES or not cluster.MIXED_BENCH:
        raise RuntimeError('requires an isolated local solo_* or prev_* profile with assertions')
    lab=cluster.config()
    assert cluster.URL.startswith('http://127.0.0.1:') and len(lab['tenants'])==8
    assert [s['code'] for s in lab['stations']]==list(SITES)
    audit.metrics.mkdir(mode=0o700,exist_ok=True)
    db=cluster.connect()
    try:
        assert sql(db,'select current_database(),inet_server_addr()')==[('relay_'+cluster.POLICY,None)]
        async with aiohttp.ClientSession(trust_env=False,timeout=aiohttp.ClientTimeout(total=45)) as session:
            assert (await get(session,cluster.BASE_PORT,lab['tenants'][0]['key'],'/healthz'))['mode']=='mock'
            assert all(x['ready'] for x in cluster.command('status').values())
            if verify_only:
                phases=audit.load('solo-phases')
            else:
                assert sql(db,'select count(*) from tasks')==[(0,)]
                original=dict(sql(db,'select code,enabled from channels'))
                assert original=={STC:True,POK:True}
                phases={}
                try:
                    for site in SITES:
                        with db.cursor() as cur:
                            cur.execute('update channels set enabled=(code=%s) where code in (%s,%s)',(site,STC,POK))
                            assert cur.rowcount==2
                        phases[site]=await traffic(db,lab,session,site)
                        audit.save('solo-phases',phases)
                finally:
                    with db.cursor() as cur:
                        cur.execute('update channels set enabled=true where code in (%s,%s)',SITES)
                    assert dict(sql(db,'select code,enabled from channels'))==original
            assert set(phases)==set(SITES)
            await verify(db,lab,session,phases)
    finally:
        db.close()


if __name__=='__main__':
    os.umask(0o077)
    parser=argparse.ArgumentParser()
    parser.add_argument('--verify-only',action='store_true')
    asyncio.run(main(parser.parse_args().verify_only))
