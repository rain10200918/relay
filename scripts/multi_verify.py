"""Reconcile each API task, permit, selected quote, local upstream receipt and wallet."""
import asyncio
import collections
from decimal import Decimal
import hashlib
import json
import os
import re
import subprocess
import sys
import time
from pathlib import Path

import aiohttp
import multi_cluster as m
import multi_db
from policy_verify import verify_choices

if not __debug__:
    raise RuntimeError('use Python without -O')
root=Path(__file__).resolve().parents[1]
metrics=m.BASE/'metrics'
def load(key):
    return json.loads((metrics/(key+'.json')).read_text())

def save(key,data):
    (metrics/(key+'.json')).write_text(json.dumps(data,indent=1,ensure_ascii=False)+'\n')

def sha(x):
    return hashlib.sha256(x).hexdigest()

def cli_audit():
    env={k:v for k,v in os.environ.items() if k in ('PATH','HOME','TMPDIR','LANG')}
    env.update(PGHOST=str(m.PG_ROOT/'pgsocket'),PGPORT='58431',PGDATABASE=m.DBNAME,PGUSER='relay')
    return json.loads(subprocess.check_output(['psql','-XqAt','-v','ON_ERROR_STOP=1','-f',
                        root/'scripts/bench_audit.sql'],env=env))

def get_rows(conn,scenario):
    with conn.cursor() as c:
        c.execute("""with base as (select %s::timestamptz b)
        select a.id::text,n.name,t.id::text,t.idem_key,t.status,(t.params->>'duration')::int,
          ch.code,v.upstream_model,a.submit_ref::text,a.upstream_id,a.estimate_mu,f.net_mu,h.captured_mu,
          extract(epoch from t.created_at-b)::float,extract(epoch from a.sent_at-b)::float,
          extract(epoch from a.finished_at-b)::float,extract(epoch from t.terminal_at-b)::float,
          a.state,pr.wire_digest,d.tries,mf.sha256,mf.bytes
        from tasks t cross join base join tenants n on n.id=t.tenant_id
        join attempts a on a.task_id=t.id join accounts ac on ac.id=a.account_id
        join channels ch on ch.id=ac.channel_id join route_versions v on v.id=a.version_id
        join provider_requests pr on pr.attempt_id=a.id join funding_holds f on f.attempt_id=a.id
        join holds h on h.task_id=t.id left join app_delivery d on d.attempt_id=a.id
        left join media_files mf on mf.task_id=t.id and mf.purpose='output' and mf.state='ready'
        order by a.sent_at""",(scenario['start'],))
        return c.fetchall()

def worker_log():
    result={}
    rx=re.compile(r'route attempt=([0-9a-f-]+) site=(\S+) model=(\S+) cost=([0-9]+) candidates=(.+)$')
    for file in (m.STATE/'worker1.log',m.STATE/'worker2.log'):
        for line in file.read_text().splitlines():
            if 'route attempt=' not in line:continue
            key,site,model,cost,data=rx.search(line).groups()
            choices=json.loads(data)
            assert key not in result and choices, ('missing or duplicate decision',key)
            first=choices[0]
            assert (first['site'],first['model'],first['cost'])==(site,model,int(cost)), ('logged winner',key)
            result[key]=(file.stem,choices)
    return result

def verify_rows(rows,lab,partial=False):
    prices={s['code']:s for s in lab['stations']}
    routes=worker_log()
    all_upstream=set()
    for s in prices.values():
        for p in (m.folder(s)/'receipts').glob('local_*.json'):
            all_upstream.add((s['code'],p.stem))
    clip=(root/'backend/testdata/mock.mp4').read_bytes()
    orders=[]
    seen=set()
    for row in rows:
        attempt,tenant,task,idem,status,seconds,site,model,rid,upstream,cap,paid,charged,created,sent,finished,closed,stage,wire,tries,digest,n=row
        if partial and not closed:continue
        worker,choices=routes[attempt]
        first=choices[0]
        assert (first['site'],first['model'],first['cost'])==(site,model,cap), ('committed winner',attempt)
        try:
            verify_choices(choices,m.POLICY,prices,seconds)
        except (AssertionError,KeyError,TypeError) as e:
            raise AssertionError(f'invalid dispatch attempt={attempt} worker={worker}: {e}') from e
        s=prices[site]
        assert (site,upstream) not in seen
        seen.add((site,upstream))
        account=hashlib.sha256(s['key'].encode()).digest()
        assert upstream=='local_'+sha(account+rid.encode())[:32], 'upstream task identity mismatch'
        receipt=json.loads((m.folder(s)/'receipts'/(upstream+'.json')).read_text(),parse_float=Decimal)['Record']
        assert receipt['ID']==upstream and receipt['AccountHash']==account.hex() and receipt['WireHash']==wire
        assert receipt['Model']==model and Decimal(receipt['Beans'])*10000==cap
        assert receipt['Polls']==(3 if receipt['Scenario']=='429' else 2)
        ok=receipt['Scenario']!='fail'
        assert status==stage==('succeeded' if ok else 'failed')
        assert paid==(cap if ok else 0) and charged==(seconds*500000 if ok else 0)
        assert (ok and digest==sha(clip) and n==len(clip) and tries>=1) or (not ok and digest is None)
        orders.append(dict(tenant=tenant,serial=int(idem.split('-')[-1]),status=status,seconds=seconds,site=site,
                           model=model,cap_mu=cap,purchase_mu=paid,charged_mu=charged,created_s=created,sent_s=sent,
                           finished_s=finished,closed_s=closed,tries=tries,worker=worker,scenario=receipt['Scenario'],
                           candidates=choices))
    if not partial:
        assert len(routes)==len(seen)==len(rows) and seen==all_upstream
        assert len({(o['tenant'],o['serial']) for o in orders})==len(rows)
    return orders

async def readback(rows,lab):
    # One completed download per customer and channel combination that was used.
    targets={(r[1],r[6]):r[2] for r in rows if r[4]=='succeeded'}
    clip=(root/'backend/testdata/mock.mp4').read_bytes()
    tenants={t['name']:t['key'] for t in lab['tenants']}
    limit=asyncio.Semaphore(4)
    async with aiohttp.ClientSession(trust_env=False,timeout=aiohttp.ClientTimeout(total=40)) as session:
        async def verify(tenant,task):
            async with limit:
                path=m.URL+'/v1/videos/'+task+'/content'
                other=next(t for t in tenants if t!=tenant)
                async with session.get(path,headers={'Authorization':'Bearer '+tenants[other]},allow_redirects=False) as r:
                    assert r.status==404
                async with session.get(path,headers={'Authorization':'Bearer '+tenants[tenant]},allow_redirects=False) as r:
                    assert r.status==302
                    target=r.headers['Location']
                    assert target.startswith(m.URL+'/objects/')
                async with session.get(target,allow_redirects=False) as r:
                    assert r.status==200 and await r.read()==clip
        await asyncio.gather(*(verify(t,task) for (t,site),task in targets.items()))
    return len(targets)


def main():
    conn=m.connect()
    lab=m.config()
    scenario=load('scenario')
    assert scenario.get('policy','')==m.POLICY
    assert scenario['stations']==[{k:v for k,v in s.items() if k!='key'} for s in lab['stations']]
    http=load('http')
    assert load('events')[-1]['event']=='drained'
    assert all(p['ready'] for p in m.command('status').values())
    report=multi_db.audit(conn,lab)
    save('audit',report)
    all_db=cli_audit()
    save('ledger',all_db)
    print('totals',report['totals'],'issues',report['issues'])
    assert not any(report['issues'].values())
    g=all_db['global']
    for name in ('customer','dispatch','procurement'):
        for k,v in g[name].items():
            if k not in ('available_mu','spent_mu','slots'):
                assert not v,(name,k,v)
    assert all(v['occupied']==0 and v['peak']<=v['max_active'] for v in g['dispatch']['slots'].values())
    t=report['totals']
    rows=get_rows(conn,scenario)
    assert len(rows)==t['orders']==t['sent']==http['unique']==all_db['window']['accepted_published']
    assert http['counts']['submit:202']==2*len(rows)
    assert http['counts']['foreign:404']==len(lab['tenants'])*scenario['per_tenant']
    assert t['authorized_mu']==t['captured_mu']+t['released_mu']
    assert t['failed']==8 and t['failed']+t['delivered']==len(rows)
    assert t['purchase_mu']==g['procurement']['spent_mu']
    assert t['captured_mu']+g['customer']['available_mu']==len(lab['tenants'])*10_000_000_000
    events=load('events')
    intervals=[]
    hard_stop='process_restart' if m.POLICY else 'process_up'
    for event,stop in [('new_orders_down','new_orders_up'),('process_down',hard_stop)]:
        first=next(e for e in events if e['event']==event)
        last=next(e for e in events if e['event']==stop)
        assert first['site']==last['site'] and first['t']<last['t']
        intervals.append((first['site'],first['t'],last['t']))
    orders=verify_rows(rows,lab)
    save('orders',orders)
    for site,lo,hi in intervals:
        assert not any(x['site']==site and lo<=x['sent_s']<hi for x in orders)
        assert any(x['site']!=site and lo<=x['sent_s']<hi for x in orders)
        assert any(x['site']==site and hi<=x['sent_s']<scenario['duration'] for x in orders)
    if m.POLICY:
        site,lo,hi=intervals[-1]
        ready=next(e for e in events if e['event']=='process_up')
        assert ready['site']==site and hi<=ready['t']
        assert any(x['site']==site and ready['t']<=x['sent_s']<scenario['duration'] for x in orders)
        resumed=[x for x in orders if x['site']==site and x['sent_s']<lo and x['finished_s']>=hi]
        assert resumed, 'expected at least one hard-outage receipt to resume'
    with conn.cursor() as c:
        c.execute('select deadlocks from pg_stat_database where datname=current_database()')
        deadlocks=c.fetchone()[0]
        c.execute("select count(*) from app_delivery where done_at is null")
        assert c.fetchone()[0]==deadlocks==0
        c.execute("""select ch.code,e.stage,e.code,count(*),count(distinct e.attempt_id)
        from app_channel_events e join attempts a on a.id=e.attempt_id join accounts ac on ac.id=a.account_id
        join channels ch on ch.id=ac.channel_id group by 1,2,3 order by 1,2,3""")
        counters=[dict(site=x,stage=y,code=z,n=n,orders=k) for x,y,z,n,k in c.fetchall()]
    mock={}
    for i,s in enumerate(lab['stations'],1):
        log=(m.STATE/f'mock{i}.log').read_text()
        codes=collections.Counter(re.findall(r'method=POST status=(\d+)',log))
        assert 'POST rejected' not in log and set(codes)<=set(['201','202'])
        assert sum(codes.values())==sum(x['site']==s['code'] for x in orders)
        mock[s['code']]=codes
    checked=asyncio.run(readback(rows,lab))
    assert cli_audit()['global']==g
    result=dict(deadlocks=deadlocks,api_and_db_orders=len(orders),download_checks=checked,
        receipt_matches=len(orders),mock_posts=mock,events=counters,instances=len(m.command('status')),
        choices=collections.Counter(len(set(q['site'] for q in x['candidates'])) for x in orders),
        duplicates=0,wrong_site=0,incorrect_receipts=0)
    if m.POLICY:
        result.update(policy=m.POLICY,policy_decisions=len(orders),policy_misses=0,
            candidate_checks=sum(len(x['candidates']) for x in orders),
            above_minimum_cost=sum(x['cap_mu']>min(q['cost'] for q in x['candidates']) for x in orders),
            resumed_after_outage=len(resumed))
    if m.POLICY in ('','cost'):
        result['cheapest_misses']=0
    save('verified',result)
    print('PASS delivery and receipts',len(orders),'download checks',checked)

if __name__=='__main__':
    main()

