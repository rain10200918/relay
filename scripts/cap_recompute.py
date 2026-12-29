"""Recompute every exported phase offline. No Go toolchain, PostgreSQL or service required."""
import argparse,csv,gzip,json,statistics,sys,importlib.util
from collections import Counter
from datetime import datetime
from pathlib import Path
from cap_limits import verify
import cap_pair,cap_steps,cap_ambiguity
ROOT=Path(__file__).resolve().parents[1]

def read(p):
    return json.loads(p.read_text())
def loader(name):
    spec=importlib.util.spec_from_file_location(name,ROOT/'backend/testkit'/name/'recompute.py')
    mod=importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod
def stamp(s):
    return datetime.fromisoformat(s).timestamp()
def bill(folder,tariffs):
    stats=read(folder/'audit.json')
    receipts=read(folder/'receipts.json')
    remote=set()
    clients=set()
    generated=set()
    totals=Counter()
    timing={name:[] for name in ['queue_s','delivery_s','transfer_s']}
    stations=Counter()
    inflight=[]
    ordinary=Counter()
    with gzip.open(folder/'orders.csv.gz','rt',newline='') as f:
        for row in csv.DictReader(f):
            client=(row['tenant'],row['client'])
            cents=lambda field:int(row[field] or 0)
            success=row['status']=='succeeded'
            if client not in clients:
                clients.add(client)
                assert row['terminal_at'] and row['status'] in ('succeeded','failed','canceled')
                price=cents('seconds')*500000
                paid=price if success else 0
                assert price>0 and price==cents('held_mu')
                assert paid==cents('charged_mu')==cents('debited_mu')
                assert price-paid==cents('released_mu')
                assert cents('freezes')==1 and cents('captures')==int(success) and cents('releases')==int(not success)
                totals.update(orders=1,authorized_mu=price,charged_mu=paid,released_mu=price-paid)
                totals['delivered' if success else row['status']]+=1
                ordinary[row['tenant']]+=1
            if not row['attempt_no']:continue
            totals['attempts']+=1
            totals['rejected']+=row['state']=='rejected'
            if row['sent_at']:
                _,_,fixed,per_s=tariffs[row['upstream_model']]
                expected=(fixed+per_s*cents('seconds')) if row['state']=='succeeded' else 0
                assert row['invoice_mu']!='' and cents('purchase_mu')==expected==cents('invoice_mu')==cents('purchase_journal_mu'),row['client']
                totals['purchase_mu']+=expected
            if row['upstream_id']:
                assert row['upstream_id'] not in remote and client not in generated
                remote.add(row['upstream_id'])
                generated.add(client)
                totals['polls']+=cents('polls')
                stations[row['station']]+=1
                start,end=stamp(row['sent_at']),stamp(row['finished_at'])
                inflight.extend([(start,1),(end,-1)])
                if success:
                    assert row['state']=='succeeded' and cents('tries')>0
                    created=stamp(row['created_at'])
                    delivered=stamp(row['terminal_at'])
                    timing['queue_s'].append(start-created)
                    timing['delivery_s'].append(delivered-created)
                    timing['transfer_s'].append(delivered-end)
    for name in ('orders','authorized_mu','charged_mu','released_mu','attempts','purchase_mu','delivered','canceled','failed','rejected'):
        assert stats[name]==totals[name],(folder,name,stats[name],totals[name])
    assert len(remote)==receipts['remote']==receipts['attached'] and totals['polls']==receipts['polls']
    assert stats['supplier_spend_mu']==totals['purchase_mu']
    assert not any(receipts[x] for x in ['missing','orphan','duplicates'])
    if folder.name=='overload':
        confirmation=cap_ambiguity.verify(folder)
        assert confirmation==read(folder/'ambiguity.json')
        assert not any(x['open'] for x in stats['exception_cases'])
        for receipt,n in [('recovered.json',19),('recovered2.json',5)]:
            file=read(folder/receipt)
            assert sum(p['verified'] for p in file['dry'])==sum(p['attached'] for p in file['applied'])==n
            assert all(not p['rejected'] for p in file['dry']+file['applied'])
    elif (folder/'run.json').is_file() and stats.get('ambiguous_requests'):
        assert cap_ambiguity.verify(folder)==read(folder/'ambiguity.json')
    else:assert not stats['unobserved_commit']
    assert not any(stats[x] for x in ['duplicate_capture','duplicate_generation','bad_buy','bad_order','accepted_lost','drift_mu','customer_held_mu','supplier_held_mu','occupied','unresolved','open_transfers','pending'])
    assert len(timing['delivery_s'])==totals['delivered']
    for field,values in timing.items():
        if not values:continue
        if len(values)>1:
            q=statistics.quantiles(values,n=100,method='inclusive')
            assert all(abs(q[i-1]-v)<1e-5 for i,v in zip((50,95,99),stats['duration'][field])),field
    live=peak=0
    for _,delta in sorted(inflight):
        live+=delta
        peak=max(live,peak)
    assert live==0
    if totals['attempts']:
        windows=verify(folder)
        assert not windows['violations'] and windows==read(folder/'limits.json')
        assert windows['rows']>=totals['polls']
    return dict(**totals,tenants=len(ordinary),top_tenant=max(ordinary.values(),default=0),
                stations=dict(stations),peak_sent_to_finished=peak)

def main(args):
    if not __debug__:raise RuntimeError('enable assertions')
    http=loader('capramp')
    fleet=loader('fleetreplay')
    r=args.data
    if args.archive:fleet.source_check(args.archive)
    for key in ('clock','serial'):
        replay=r/'replay'
        assert fleet.compute(read(replay/(key+'.json')))==read(replay/(key+'-summary.json'))
    times=[]
    for folder in sorted(r.glob('*/*/http')):
        if args.partial and not (folder.parent/'end.json').exists():continue
        assert (folder/'summary.json').exists(),folder
        result=http.check(folder)
        assert result['passed'],result['mismatches']
        meta=read(folder.parent/'phase.json')
        if not (folder.parent/'final.json').exists():
            assert (folder.parent.parent.name=='trial-s100' or
                    (folder.parent.parent.name=='overload' and folder.parent.name=='rate3'
                     and read(folder/'summary.json')['interrupted'])) and (folder.parent.parent/'drain/end.json').exists()
            end=read(folder.parent/'end.json')
            recovery='drain2' if folder.parent.parent.name=='overload' else 'drain'
            last=read(folder.parent.parent/recovery/'end.json')
            assert end['outstanding']>0 and last['outstanding']==0
            final=dict(ended_at=last['end'])
        else:final=read(folder.parent/'final.json')
        assert final['ended_at']>meta['started_at']
        times.append((meta['started_at'],final['ended_at'],str(folder)))
    times.sort()
    for first,second in zip(times,times[1:]):
        assert first[1]<=second[0],(first,second)
    runs={p.parent.name:bill(p.parent,fleet.TARIFF) for p in sorted(r.glob('*/audit.json'))}
    if not args.partial:
        assert {'soak-final','saturation','steady','reverse','faults-final','mixed-api2','base-api1','new-api1','new-api2','new-api4','control-api1','new-s01','new-s05','new-s10','new-s25','new-s50','new-s100','new-w2','new-w4','new-t2','new-t4','inflight','soak'}<=runs.keys()
        for lab in ('soak','soak-final'):
            path=r/lab/'live'
            h=read(path/'http/summary.json')
            assert h['duration_s']>=21600 and h['elapsed_s']>=21600 and not h['interrupted']
            assert not read(path/'fault_errors.json')
            events=[json.loads(s) for s in (path/'faults.jsonl').read_text().splitlines()]
            assert {'receipt_loss','worker_crash','storage','redis_down','rabbit_down','duplicate','postgres_disconnect'}<={k['event'] for k in events if k['status']=='pass'}
            assert read(r/lab/'audit.json')['throttled']>0 and runs[lab]['rejected']>0
            audit=read(r/lab/'audit.json')
            assert audit['transfer_retries']>=2 and not audit['deadlocks'] and not any(x['open'] for x in audit['exception_cases'])
            assert all(x['min_s']>=2 for x in read(r/lab/'cooldown.json'))
            assert all(x['status'] in ('begin','pass') for x in events)
            assert Counter(x['event'] for x in events if x['status']=='begin')==Counter(x['event'] for x in events if x['status']=='pass')
        stale=r/'reverse-stale'
        health=read(stale/'health.json')
        assert health['fresh']==0 and health['n']==health['closed']>0 and runs['reverse-stale']['orders']==6
        for i in range(6):
            h=read(stale/f'batch{i}/http/summary.json')
            assert h['create']['status']==({'202':2} if i<3 else {'503':2})
            if i>=3:
                assert h['create']['errors']=={'route_unavailable':2}
                assert stamp(h['start'].replace('Z','+00:00'))>health['newest_seen']+120
        if (r/'steady/recovered-rate2.json').exists():
            proof=read(r/'steady/recovered-rate2.json')
            assert proof['dry'][0]['verified']==proof['applied'][0]['attached']==1
            assert not any(x['open'] for x in read(r/'steady/audit.json')['exception_cases'])
        assert read(r/'save-retry/injection.json')==dict(db_save_calls=2,evidence=1,submit_events=1,attempts=1,exceptions=0,status='succeeded')
        assert runs['save-retry']['delivered']==runs['save-retry']['orders']==12
        retry=r/'faults-retry'
        assert runs['faults-retry']['orders'] and not read(retry/'live/fault_errors.json')
        injected=[json.loads(line) for line in (retry/'live/faults.jsonl').read_text().splitlines()]
        expected=Counter(['receipt_loss','duplicate','storage','worker_crash','redis_down','rabbit_down','postgres_disconnect'])
        assert all(ev['status'] in ('begin','pass') for ev in injected)
        for state in ('begin','pass'):
            assert Counter(ev['event'] for ev in injected if ev['status']==state)==expected
        if (r/'tests/summary.json').exists():
            tests=read(r/'tests/summary.json')
            cases=[json.loads(line) for line in (r/'tests/go.jsonl').read_text().splitlines()]
            assert Counter(ev['Action'] for ev in cases)==tests['go_race']
            assert Counter((v['Package'],v['Test']) for v in cases if v['Action']=='pass')==Counter((v['Package'],v['Test']) for v in cases if v['Action']=='run')
            assert not any(ev['Action'] in ('fail','skip') for ev in cases)
            assert tests['go_vet']=='pass' and len(set(tests['postgres16_sql_tests_passed']))==14
        assert all(v['open']==0 for v in read(retry/'audit.json')['exception_cases'])
        assert runs['reverse']['delivered']==12 and runs['reverse']['rejected']==2
        assert runs['reverse-repeat']['delivered']==runs['reverse-repeat']['rejected']==12
    pair=cap_pair.compute(r) if (r/'soak-final/audit.json').exists() else {}
    steps=cap_steps.compute(r)
    if not args.partial:
        assert pair['paired']['shared_purchase_delta_mu']==0 and not pair['paired']['regressed_seq']
        assert pair['paired']['delivered_delta']==len(pair['by_fault']['stc-reject']['recovered_seq'])
        assert steps['reverse']['pairs']==2 and steps['reverse-repeat']['pairs']==12 and len(steps['steady']['stages'])==4
        assert len(steps['lower']['stages'])==3 and len(steps['confirm']['stages'])==len(steps['safe']['stages'])==1
    print(json.dumps(dict(http_phases=len(times),runs=runs,comparison=pair,capacity=steps,checked_replays=['clock','serial'],partial=args.partial),ensure_ascii=False,indent=1))
if __name__=='__main__':
    cli=argparse.ArgumentParser(description=__doc__)
    cli.add_argument('data',type=Path)
    cli.add_argument('--archive',type=Path)
    cli.add_argument('--partial',action='store_true')
    main(cli.parse_args())
