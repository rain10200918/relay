"""Wall-clock audit across DB, provider records, API content and dispatch evidence."""
import asyncio
import collections
from decimal import Decimal
import hashlib
import json
import math
import statistics

from keys_run import workload
import multi_cluster as m
import multi_verify as audit
from multi_report import pct

if not m.ADAPTIVE or not __debug__:
    raise RuntimeError("use dual or octa, without Python -O")


def verify_choice(candidates, stations, seconds, bounded, blended=False):
    costs = []
    etas = []
    for q in candidates:
        site = stations[q['site']]
        rate = Decimal(str(site['second'])) * seconds
        assert q['model'] in ('SEEDANCE_26_SECONDS', 'SEEDANCE_26_V3')
        if q['model']=='SEEDANCE_26_V3':
            rate = Decimal(str(site['fixed']))
        assert q['cost']==int(rate*10000)
        z=q['metrics']
        assert z['policy']==m.STRATEGY and z['keys']==2 and z['limit']==site['limit']
        h=z['forecast']
        a,b,c=h['P50'],h['P90'],h['P95']
        cold=h['Samples']<20 or not 0<a<=b<=c
        if cold:a,b,c=12,72,180
        service=math.ceil((6*a+3*b+c)/10)
        probes=max(3,math.ceil(service/13)) if bounded else 3
        base=min(z['limit'], math.ceil(max(45,service)/probes))
        credit=0 if z['wait_ms']>1000 else min(60,z['remaining']*2)
        head=12 if cold else (max(10,min(a,15)) if bounded else max(1,9*a//10))
        buf=1 if z['wait_ms']>head*1000 else min(4,base)
        due=min(z.get('due',0),z['active'])
        target=max(1,buf+math.ceil((base-buf)*credit/60)-due)
        wait=z['wait_ms'] or (z['refill_ms'] if due>=z['remaining'] else 0)
        if blended and 0<h['Samples']<20 and 0<h['P50']<=h['P90']<=h['P95']<=86400:
            measured=(6*h['P50']+3*h['P90']+h['P95']+9)//10
            samples=min(4,h['Samples'])
            service=(service+samples*measured+samples)//(samples+1)
        eta=1000*service+math.ceil(500*service*z['active']/target)+1000*due+wait
        assert 0<=z['active']<target==z['target'] and eta==z['eta_ms'],(z,target,eta)
        costs.append(q['cost'])
        etas.append(eta)
    ranking=[]
    for q,c,e in zip(candidates,costs,etas):
        z=q['metrics']
        score={'balanced':c*10000//min(costs)+e*10000//min(etas),'speed':e,'cost':c}[m.STRATEGY]
        assert score==z['score']
        ranking.append((score,c,e,q['model'],q['site'],z['active'],z['alias']))
    assert sorted(ranking)==ranking


def main(partial=False):
    lab=m.config()
    sites={s['code']:s for s in lab['stations']}
    keys={}
    for s in sites.values():
        keys['K-'+s['code'][4:]]=(s['code'],s['key'],'shared')
        for x in s['extra']:
            keys[x['alias']]=(s['code'],x['key'],x['wallet'])
    db=m.connect()
    scenario=audit.load('scenario')
    count=scenario['orders']
    def sql(q):
        with db.cursor() as c:
            c.execute(q)
            return c.fetchall()
    assert sql('select count(*) from tasks')[0][0]==count
    assert sql('select deadlocks from pg_stat_database where datname=current_database()')[0][0]==0
    bindings={}
    for aid,alias,mode,pool,shared,account_ok,done in sql("""
        select a.id::text,ac.alias,cr.wallet_mode,pa.pool_id,sc.shared_pool,
              ac.id=cr.account_id and pa.pool_id=f.pool_id,
              extract(epoch from a.finished_at)*1000
        from attempts a join accounts ac on ac.id=a.account_id
        join purchase_accounts pa on pa.account_id=ac.id
        join funding_holds f on f.attempt_id=a.id
        join provider_bindings b on b.version_id=a.version_id
        join provider_credentials cr on cr.id=b.credential_id
        join provider_scopes sc on sc.id=cr.scope_id"""):
        assert account_ok and keys[alias][2]==mode and (pool==shared)==(mode=='shared')
        bindings[aid]=alias,pool,done
    rows=audit.get_rows(db,scenario)
    routes=audit.worker_log()
    sums=collections.Counter()
    seen=set()
    results=[]
    downloads=[]
    clip=(audit.root/'backend/testdata/mock.mp4').read_bytes()
    for row in rows:
        aid,tenant,task,idem,status,sec,site,model,rid,upstream,cap,paid,charged,created,sent,finished,closed,stage,wire,tries,digest,n=row
        if partial and closed is None:continue
        serial=int(idem.split('-')[-1])
        wall,flag,duration=workload(serial)
        assert tenant==f'T{serial%8+1:02}' and sec==duration
        alias,pool,done=bindings[aid]
        station,key,_=keys[alias]
        assert station==site
        worker,choices=routes[aid]
        verify_choice(choices,sites,sec,scenario.get("cadence")=="bounded",scenario.get("eta")=="blended")
        best=choices[0]
        assert (site,model,alias,cap)==(best['site'],best['model'],best['metrics']['alias'],best['cost'])
        keyhash=hashlib.sha256(key.encode()).digest()
        assert upstream=='local_'+audit.sha(keyhash+rid.encode())[:32] and upstream not in seen
        seen.add(upstream)
        receipt=json.loads((m.folder(sites[site])/'receipts'/(upstream+'.json')).read_text(),parse_float=Decimal)['Record']
        assert receipt['AccountHash']==keyhash.hex() and receipt['ID']==upstream
        assert receipt['WireHash']==wire and receipt['Model']==model and Decimal(receipt['Beans'])*10000==cap
        assert receipt['SeenAt']>=receipt['ReadyAt'] and receipt['Scenario']==flag.strip('[]')
        ok=flag!='[fail]'
        assert status==stage==('succeeded' if ok else 'failed')
        assert paid==(cap if ok else 0) and charged==(sec*500000 if ok else 0)
        assert (ok and digest==audit.sha(clip) and n==len(clip) and tries>=1) or (not ok and digest is None)
        sums[pool]+=paid
        downloads.append((*row[:6],alias,*row[7:]))
        results.append(dict(serial=serial,alias=alias,tenant=tenant,site=site,wall=wall,seconds=sec,
            status=status,worker=worker,purchase_mu=paid,charged_mu=charged,polls=receipt['Polls'],
            wait=round(sent-created,3),delivery=round(closed-created,3),closed=round(closed,3),
            detection=round((float(done)-receipt['ReadyAt'])/1000,3),
            transfer=round(closed-finished,3),target=best['metrics']['target'],
            history=best['metrics']['forecast']['Samples'],candidates=len(choices)))
    if partial:
        print('matched completed orders',len(results))
        return
    assert len(routes)==len(bindings)==len(rows)==count==len(seen)
    assert seen=={p.stem for s in sites.values() for p in (m.folder(s)/'receipts').glob('local_*.json')}
    assert set(keys)=={x['alias'] for x in results}
    balances=sql('select id,spent_mu,held_mu from funding_pools')
    assert all(sums[pid]==amount and held==0 for pid,amount,held in balances)
    assert sum(x['polls'] for x in results)==sql("select count(*) from app_channel_events where stage='poll'")[0][0]
    cooldowns=sql("""with events as (select attempt_id,code,lead(at) over (partition by attempt_id order by at,event_id)-at gap
        from app_channel_events where stage='poll') select extract(epoch from gap)::float from events where code like 'limited/%'""")
    assert len(cooldowns)==len(sites) and min(x[0] for x in cooldowns)>=2
    ledger=audit.cli_audit()
    for part in ('customer','procurement','dispatch'):
        for k,v in ledger['global'][part].items():
            if k in ('open_cases','pending_jobs'):assert v=={},(part,k,v)
            elif k not in ('available_mu','spent_mu','slots'):assert v==0,(part,k,v)
    assert ledger['global']['procurement']['spent_mu']==sum(sums.values())
    assert ledger['global']['customer']['available_mu']+sum(x['charged_mu'] for x in results)==80_000_000_000
    assert all(b['occupied']==0 and b['peak']<=b['max_active'] for b in ledger['global']['dispatch']['slots'].values())
    good=[x for x in results if x['status']=='succeeded']
    assert len(good)==count-len(sites)
    assert audit.load('http')['counts']['submit:202']==2*count
    checks=asyncio.run(audit.readback(downloads,lab))
    elapsed=max(x['closed'] for x in results)
    stats=dict(orders=count,delivered=len(good),failed=count-len(good),accounts=len(sites),keys=len(keys),
        seconds=elapsed,per_minute=round(len(good)*60/elapsed,3),
        polls=sum(x['polls'] for x in results),poll_mean=round(statistics.mean(x['polls'] for x in results),3),
        purchase_mu=sum(sums.values()),charged_mu=sum(x['charged_mu'] for x in results),
        downloads=checks,deadlocks=0,drift_mu=0,pools=len(balances),limited=len(cooldowns),
        min_retry_s=round(min(x[0] for x in cooldowns),3),peak_scope=max(b['peak'] for k,b in ledger['global']['dispatch']['slots'].items() if 'scope' in k),
        targets=sorted(set(x['target'] for x in results)),by_key=collections.Counter(x['alias'] for x in results),
        workers=collections.Counter(x['worker'] for x in results))
    for label in ('wait','delivery','detection','transfer'):
        stats[label]=[pct([x[label] for x in good],p) for p in (.5,.95)]
    audit.save('orders',results)
    audit.save('ledger',ledger)
    audit.save('verified',stats)
    print('PASS',stats)

if __name__=='__main__':
    import sys
    main('--partial' in sys.argv)
