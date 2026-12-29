"""Offline full-load verification. Standard library only, Python 3.10+."""
from pathlib import Path
import csv,gzip,json,hashlib,statistics as st,sys,argparse
from collections import Counter,defaultdict
from cap_recompute import read,stamp,bill,loader
from cap_steps import distribution as dist,peak
from cap_pair import expected
from through_stats import stats,_runtime
import through_halt, through_permits, through_audit, through_interruption, through_continuity

def readlines(path):
    if not path.exists():return []
    with path.open() as f:return [json.loads(line) for line in f if line.strip()]

def validate_s3(folder,orders):
    info=read(folder/'s3.json')
    sample=read(folder/'supplier.json')
    success={key for key,rows in orders.items() if rows[-1]['status']=='succeeded'}
    keys=set()
    copies=set()
    with (folder/'objects.csv').open(newline='') as f:
        for row in csv.DictReader(f):
            client=row['client']
            assert client in success and row['object'] not in keys
            success.remove(client)
            keys.add(row['object'])
            if folder.name.startswith(('soak','v50','v100','r50','r100','h50','h100')):
                digest=bytes.fromhex(row['sha256'])
                assert row['object']==through_interruption.object_id(orders[client][-1]['attempt'],digest)
            assert row['sha256']==info['sha256']==sample['sha256']
            assert int(row['bytes'])==info['bytes']==sample['bytes'] and int(row['duration_ms'])==15000
            assert float(row['at'])>=stamp(orders[client][-1]['terminal_at'])-.1
            if row['op']=='retain':copies.add(row['object'])
            else:assert row['op']=='head-reap'
    assert len(copies)==1 and not success
    retained=[dict(id=next(iter(copies)),size=info['bytes'])]
    extra=[o for o in info['objects_left'] if o not in retained]
    if (folder/'rejected.json').is_file():
        rejection=read(folder/'rejected.json')
        assert rejection['unreferenced']==extra and extra and all(o['id'] not in keys for o in extra)
        assert retained[0] in info['objects_left']
    else:
        assert info['objects_left']==retained
    assert info['verified_bytes']==len(keys)*info['bytes'] and len(keys)==info['delivered']==info['reaped']+1
    log=readlines(folder/'storage.jsonl')
    return dict(objects=len(keys),bytes=info['verified_bytes'],retained=len(copies),unreferenced=len(extra),
                disk_peak_mib=max((r['data_kib']/1024 for r in log if 'data_kib' in r),default=None),
                free_min_mib=min((r['free_mib'] for r in log),default=None))

def driver(folder,name,summary):
    http=folder/name/'http'
    check=loader('capramp').check(http)
    assert check['passed'],check['mismatches']
    assert summary['timing_version']==2 and not summary['interrupted'] and summary['seed']==311
    fpath=http/'events.csv'
    create={}
    recovered={r['client'] for r in read(folder/'ambiguity.json')['confirmed']} if (folder/'ambiguity.json').exists() else set()
    count=0
    workload=[]
    with (fpath.open(newline='') if fpath.exists() else gzip.open(http/'events.csv.gz','rt',newline='')) as f:
        for r in csv.DictReader(f):
            if r['op']!='create':continue
            i=int(r['seq'])
            wall=summary['wall'] if summary['wall']!=-1 else int(expected(i)[4])
            offset=i%(211 if summary['faults']=='sparse' else 37)
            fault='off' if summary['faults']=='off' else {3:'429',9:'stc-reject',15:'pok-reject',22:'fail',28:'both'}.get(offset,'off')
            tenant=i%summary['tenants']
            assert abs(int(r['due_us'])-int(i*1e6/summary['create']['target_qps']))<=1
            workload.append((i,r['due_us'],tenant,'seedance-2.6',15,wall,fault))
            if int(r['start_us'])<0:continue
            assert (int(r['tenant']),r['model'],int(r['seconds']),int(r['wall']),r['fault'])==workload[-1][2:]
            matched=summary['prefix']+'-'+str(i) in recovered
            count+=int(matched)
            if r['code']=='202' or matched:
                create[summary['prefix']+'-'+str(i)]=(tenant,fault,wall)
    assert sorted(r[0] for r in workload)==list(range(summary['create']['planned']))
    assert len(create)==summary['create']['ok']+count
    return create,hashlib.sha256(json.dumps(sorted(workload)).encode()).hexdigest()

def children(samples,begin,end):
    group=defaultdict(list)
    for row in samples:
        if begin<=row['at']<end:group[row['pid']].append(row)
    return sum((s[-1]['children_s']-s[0]['children_s'])/(s[-1]['at']-s[0]['at'])
               for s in group.values() if len(s)>1) if group else None

def cohort(rows):
    ok=[r for r in rows if r['success']]
    spend=sum(r['cost'] for r in rows)
    fail=[r['switch'] for r in ok if r['switch'] is not None]
    return dict(orders=len(rows),success=len(ok),purchase_mu=spend,unit=spend/len(ok)/1e6 if ok else None,
        first_send=dist([r['first'] for r in ok if r['first'] is not None]),
        queue=dist([r['queue'] for r in ok]),delivery=dist([r['delivery'] for r in ok]),
        transfer=dist([r['transfer'] for r in ok]),extra=dist([r['delivery']-r['wall'] for r in ok]),
        switches=dist(fail),polls=st.mean(r['polls'] for r in ok) if ok else 0,
        pok=sum(r['pok'] for r in ok),faults=dict(Counter(r['fault'] for r in rows if r['fault']!='off')),
        wrong=sum((r['fault'] not in ('both','fail'))!=r['success'] for r in rows),
        bypass=sum(r['bypass'] for r in rows),rejected_source=sum(r['injected'] for r in rows),
        unsafe=sum(r['unsafe'] for r in rows),both_rejected=sum(r['both'] for r in rows),
        missed_switch=sum(r['injected'] and not (r['success'] and r['switch'] is not None) for r in rows))

def combine(met):
    def add(k):return sum(m[k] or 0 for m in met)
    def top(k):return max((m[k] for m in met if m[k] is not None),default=None)
    def avg(x,n):return x/n if n else None
    a=add('acquires')
    return dict(route_calls=add('route_calls'),route_ms=avg(add('route_total_ms'),add('route_calls')),
        route_coverage=sum(m['route_calls'] is not None for m in met),stages=len(met),
        acquires=a,pool_waits=add('pool_waits'),wait_pct=avg(100*add('pool_waits'),a),pool_avg_ms=avg(add('pool_ms'),a),
        combined_avg_ms=avg(add('pool_ms')+add('gate_ms'),a),gate_ms=add('gate_ms'),gc=add('gc'),gc_pause_ms=add('gc_pause_ms'),
        **{k:top(k) for k in ('cpu_peak','rss_peak_mib','outbox_peak','transfer_peak','mq_peak','lock_peak','session_peak')})

def group(folder,partial=False):
    audit=read(folder/'audit.json')
    balances=bill(folder,loader('fleetreplay').TARIFF)
    assert not any(x['open'] for x in audit['exception_cases'])
    orders=defaultdict(list)
    with gzip.open(folder/'orders.csv.gz','rt',newline='') as f:
        for row in csv.DictReader(f):orders[row['client']].append(row)
    assert len(orders)==balances['orders']
    storage=None
    if not partial or (folder/'supplier.json').exists():
        supplier=through_audit.verify(folder)
        assert supplier['purchase_mu']==audit['purchase_mu']
        storage=validate_s3(folder,orders)
    cpu=readlines(folder/'children.jsonl')
    out={}
    allrows=[]
    stages=sorted((s.parent.parent for s in folder.glob('*/http/summary.json')),key=lambda s:stamp(read(s/'http/summary.json')['start']))
    last=0
    for stage in stages:
        name=stage.name
        summary=read(stage/'http/summary.json')
        create,work=driver(folder,name,summary)
        begin=stamp(summary['start'])
        seconds=summary['duration_s']
        end=begin+seconds
        assert begin>=last
        last=end
        subset=[]
        for client,(tenant,fault,wall) in create.items():
            attempts=orders.pop(client)
            first,r=attempts[0],attempts[-1]
            assert r['tenant']==f'T{tenant+1:02d}' and int(r['seconds'])==15
            c,d=stamp(r['created_at']),stamp(r['terminal_at'])
            ok=r['status']=='succeeded'
            s=stamp(r['sent_at']) if r['sent_at'] else None
            done=stamp(r['finished_at']) if r['finished_at'] else None
            pok=r['station'].startswith('POK-')
            switch=None
            if ok:
                assert r['state']=='succeeded' and c<=s<=done<=d and done-s>=wall-.1
                if len(attempts)>1 and first['station'][:3]!=r['station'][:3]:
                    assert first['state']=='rejected' and not first['upstream_id'] and int(first['purchase_mu'])==0
                    switch=s-stamp(first['finished_at'])
                    assert switch>=0
            target={'stc-reject':'STC','pok-reject':'POK'}.get(fault)
            actual=first['station'][:3]==target if target else False
            safe=len(attempts)==1 or (len(attempts)==2 and first['state']=='rejected' and not first['upstream_id']
                and int(first['purchase_mu'] or 0)==0 and s is not None and first['finished_at'] and s>=stamp(first['finished_at']))
            subset.append(dict(injected=actual,bypass=bool(target and not actual),unsafe=not safe,
                both=fault=='both' and len(attempts)==2 and first['state']==r['state']=='rejected',success=ok,created=c,term=d,send=s,wall=wall,fault=fault,pok=pok,switch=switch,
                cost=sum(int(a['purchase_mu'] or 0) for a in attempts),polls=int(r['polls'] or 0),
                first=stamp(first['sent_at'])-c if first['sent_at'] else None,
                delivery=d-c,queue=s-c if ok else None,transfer=d-done if ok else None))
        if name!='prime':allrows.extend(subset)
        def counters(op):
            return {k:summary[op][k] for k in ('planned','sent','ok','missed','late_100ms','post_window_sent','p95_ms','p99_ms',
                'planned_p95_ms','start_lag_max_ms','start_lag_p99_ms','window_ok','status','skipped','errors')}
        out[name]=dict(start=begin,end=end,duration=seconds,qps=summary['create']['target_qps'],fixture=work,
            create=counters('create'),query=counters('query'),**cohort(subset),metrics=stats(stage),
            decode_cores=children(cpu,begin,end))
        if name=='full':
            assert seconds>=21600 and summary['elapsed_s']>=21600 and min(r['wall'] for r in subset)==30 and max(r['wall'] for r in subset)==600
            data=readlines(stage/'resources.jsonl')
            runtime=read(stage/'runtime.json')
            buckets=[]
            for i in range(0,int(seconds),900):
                a=begin+i
                b=a+900
                rows=[r for r in subset if a<=r['created']<b]
                box=[r for r in data if a<=r['at']<b and 'transferring' in r]
                live={k:[r for r in v if a*1000<=r['ms']<b*1000] for k,v in runtime.items()}
                totals=_runtime(live)
                buckets.append(dict(start=i,orders=len(rows),out=sum(r['success'] and a<=r['term']<b for r in subset),
                    queue=dist([r['queue'] for r in rows if r['success']]),transfer=dist([r['transfer'] for r in rows if r['success']]),
                    backlog=box[-1]['transferring'] if box else None,outstanding=box[-1]['outstanding'] if box else None,
                    due=box[-1]['due'] if box else None,pool=totals['pool_avg_ms'],combined=totals['combined_avg_ms'],
                    decode=children(cpu,a,b),redis=dist([r['redis_ms'] for r in box if 'redis_ms' in r]),
                    rss=st.mean(sum(v['rss_kb'] for k,v in r['ps'].items() if k in ('api','admin','worker','transfer'))/1024 for r in box if r.get('ps')) if any(r.get('ps') for r in box) else None))
            out[name]['segments']=buckets
            out[name]['hot_qps']=sum(r['success'] and begin+600<=r['term']<end for r in subset)/(seconds-600)
    assert not orders
    assert sum(s['orders'] for s in out.values())==audit['orders']
    assert sum(s['purchase_mu'] for s in out.values())==audit['purchase_mu']
    assert sum(s['success'] for s in out.values())==audit['delivered']
    if (folder/'run.json').exists():
        scenario=read(folder/'run.json')
        assert set(out)=={'prime'}|{s[0] for s in scenario['steps']}
        for stage,rate,secs,wall,faults in scenario['steps']:
            x=read(folder/stage/'http/summary.json')
            assert (rate,secs,wall,faults)==(x['create']['target_qps'],x['duration_s'],x['wall'],x['faults'])
    if (folder/'receipt-apply.json').exists():
        preview=read(folder/'receipt-dry.json')
        applied=read(folder/'receipt-apply.json')
        assert preview['checked']==applied['checked'] and applied['attached']==len(preview['checked'])
        with gzip.open(folder/'orders.csv.gz','rt',newline='') as f:
            linked={(r['client'],r['station'],r['upstream_id']) for r in csv.DictReader(f) if r['upstream_id']}
        assert all((r['client'],r['station'],r['upstream_id']) in linked for r in preview['checked'])
    for p in out.values():
        a,b=p['start'],p['end']
        p.update(window=sum(r['success'] and a<=r['term']<b for r in allrows)/p['duration'],
            tail=sum(r['success'] and (a+b)/2<=r['term']<b for r in allrows)*2/p['duration'],
            backlog=sum(r['created']<b<=r['term'] for r in allrows),
            queued=sum(r['created']<b<=r['term'] and (r['send'] is None or r['send']>=b) for r in allrows),
            transferring=sum(r['success'] and r['term']-r['transfer']<b<=r['term'] for r in allrows))
    main=allrows
    begin=next(v['start'] for k,v in out.items() if k!='prime')
    end=max(r['term'] for r in main)
    total=cohort(main)
    total.update(begin=begin,end=end,all_qps=total['success']/(end-begin),
        peak_open=peak((r['created'],r['term']) for r in main),
        peak_sent=balances['peak_sent_to_finished'],tenants=balances['tenants'])
    cooldown=read(folder/'cooldown.json')
    total['cooldown_ok']=sum(r['n'] for r in cooldown)==audit['throttled'] and all(r.get('resumed',r['n'])==r['n'] and r['min_s'] is not None and r['min_s']>=2 for r in cooldown)
    total['observed_start']=read(stages[0]/'phase.json')['started_at']
    total['observed_end']=max(end,read(stages[-1]/'end.json')['end'])
    total['receipt_recovery']=read(folder/'receipt-apply.json')['attached'] if (folder/'receipt-apply.json').exists() else 0
    total['ambiguous_commits']=audit.get('unobserved_commit',0)
    hosts=readlines(folder/'host.jsonl')
    total['swap_peak_mib']=max((r['swap_mib'] for r in hosts if 'swap_mib' in r),default=None)
    permits=through_permits.verify(folder)
    issues=list(permits['flags'])
    for name,s in out.items():
        for op in ['create','query']:
            h=s[op]
            if h['missed'] or h['sent']!=h['planned']:issues.append(f'{name}_{op}_missed')
            if h['post_window_sent']:issues.append(f'{name}_{op}_post_window')
            if h['ok']!=h['sent']:issues.append(f'{name}_{op}_http')
    if total['wrong']:issues.append('unexpected_status')
    if total['unsafe']:issues.append('unsafe_retry')
    if total['missed_switch'] or not total['switches']:issues.append('missing_failover')
    if total['both_rejected']!=total['faults'].get('both',0):issues.append('double_rejection')
    if not total['cooldown_ok']:issues.append('retry_after')
    if audit['deadlocks']:issues.append('deadlocks')
    if storage and storage['unreferenced']:issues.append('unreferenced_media')
    if total['receipt_recovery']:issues.append('manual_receipt')
    if any(not (s/'final.json').exists() for s in stages):issues.append('incomplete_phase')
    met=[s['metrics'] for n,s in out.items() if n!='prime']
    total['profiling']=combine(met)
    return dict(name=folder.name,flags=issues,permit_audit=permits,overall=total,stages=out,storage=storage,limits=read(folder/'limits.json'),
                audit=audit,receipts=read(folder/'receipts.json'),cooldown=read(folder/'cooldown.json'))

def main():
    p=argparse.ArgumentParser(description=__doc__)
    p.add_argument('results',type=Path)
    p.add_argument('--only',nargs='+')
    p.add_argument('--partial',action='store_true')
    p.add_argument('--out',type=Path)
    a=p.parse_args()
    if not __debug__:raise RuntimeError('assertions required')
    tags=a.only or read(a.results/'selection.json')['runs']
    groups={}
    for tag in tags:
        cur=group(a.results/tag,a.partial)
        groups[tag]=cur
        s=cur['overall']
        print(tag,s['orders'],s['success'],round(s['all_qps'],4),s['queue'].get('p95'),s['unit'],s['wrong'],s['missed_switch'])
    if not a.partial:
        cases=read(a.results/'selection.json')
        assert set(cases.get('rejected',[]))=={tag for tag,v in groups.items() if v['storage']['unreferenced']}
        for name in cases['rejected']:
            assert name not in sum(cases['pairs'],[]) and name!=cases['soak']
        for left,right in cases['pairs']:
            before,after=groups[left],groups[right]
            assert before['stages'].keys()==after['stages'].keys()
            assert all(before['stages'][k]['fixture']==after['stages'][k]['fixture'] for k in before['stages'])
            assert before['overall']['end']<=after['overall']['begin']
            a0,a1=[read(a.results/n/'run.json') for n in (left,right)]
            assert (a0['boot'],a0['steps'],a0['media']['sha256'])==(a1['boot'],a1['steps'],a1['media']['sha256'])
            for key in ('capramp','capmq'):
                assert a0['binaries'][key]==a1['binaries'][key]
            for label in before['stages']:
                assert read(a.results/left/label/'phase.json')['args']==read(a.results/right/label/'phase.json')['args']
            def matched(tag):
                ix={}
                with gzip.open(a.results/tag/'orders.csv.gz','rt',newline='') as f:
                    for row in csv.DictReader(f):
                        prefix,stage,seq=row['client'].rsplit('-',2)
                        if stage=='prime':continue
                        assert prefix==tag
                        cell=ix.setdefault((stage,seq),[row['status'],0])
                        cell[1]+=int(row['purchase_mu'] or 0)
                return ix
            x,y=matched(left),matched(right)
            keys=x.keys() & y.keys()
            ok=[k for k in keys if x[k][0]==y[k][0]=='succeeded']
            after['paired']=dict(baseline=left,shared_orders=len(keys),shared_success=len(ok),
                        status_differences=sum(x[k][0]!=y[k][0] for k in keys),
                        purchase_differences=sum(x[k][1]!=y[k][1] for k in keys),
                        before_mu=sum(x[k][1] for k in ok),after_mu=sum(y[k][1] for k in ok))
            if len(keys)!=sum(v['create']['planned'] for k,v in before['stages'].items() if k!='prime'):
                after['flags'].append('incomplete_pair')
            if after['paired']['status_differences']:after['flags'].append('unmatched_outcome')
        (_,small),(_,big)=cases['pairs']
        long=cases['soak']
        if long:
            current=groups[long]
            current['continuity']=through_continuity.verify(a.results/long,a.results/big,cases['qps'])
            current['flags']=sorted(set(current['flags']+current['continuity']['flags']))
            assert current['overall']['begin']>=groups[big]['overall']['observed_end']
        else:print('6h acceptance: INCOMPLETE')
        assert read(a.results/small/'run.json')['binaries']==read(a.results/big/'run.json')['binaries']
        runs=sorted((r['overall']['observed_start'],r['overall']['observed_end']) for r in groups.values())
        assert all(a[1]<=b[0] for a,b in zip(runs,runs[1:]))
        retry=read(a.results/'retry.json')
        assert retry['stable_key'] and retry['stable_modified'] and retry['calls']==3 and retry['objects']==2
        assert retry['sha256']==read(a.results/big/'run.json')['media']['sha256']
        groups['cpu50']=through_interruption.verify(a.results/'cpu50')
        for tag in cases.get('supplementary',[]):
            assert tag not in groups and tag!=long
            groups[tag]=through_halt.verify(a.results/tag)
            if long:
                assert read(a.results/tag/'full/phase.json')['started_at']+groups[tag]['elapsed_s']<groups[long]['overall']['begin']
        for name in [*sum(cases['pairs'],[]),*([long] if long else [])]:
            print(name,'acceptance',groups[name]['flags'] or 'ok')
    if a.out:a.out.write_text(json.dumps(groups,ensure_ascii=False,indent=1)+'\n')

if __name__=='__main__':main()
