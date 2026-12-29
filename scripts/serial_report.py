"""Offline audit for serial real-clock tests and an independent policy replay."""
from collections import Counter
from datetime import datetime, timedelta
from pathlib import Path
import argparse
import json
import re

from serial_windows import trace
from real_report import POLICIES, SITES, read, read_lab, stats, switch_stats

ROOT = Path(__file__).resolve().parents[1]
VERSIONS = ('before','after')
LABS = dict(before='old',after='new')


def span(data):
    stamp=datetime.fromisoformat(data['start']).astimezone().replace(tzinfo=None)
    return stamp,stamp+timedelta(seconds=data['seconds'])


def redis_audit(lab, row, capture):
    files=lab/'metrics'
    info=read(files/'redis.json')
    # Legacy versions expose socket lines. New versions also count failed
    # snapshot attempts, even if the second observation recovers.
    if capture:
        signals=Counter()
        first,last=span(row)
        for worker in (1,2):
            for line in (lab/'.run'/f'worker{worker}.log').read_text().splitlines():
                if not re.search('timeout|deadline exceeded|redis snapshot|pool exhausted|redis.sock|refused',line,re.I):
                    continue
                match=re.match(r'\S+ (\d{4}/\d\d/\d\d \d\d:\d\d:\d\d) ',line)
                if not match:
                    continue
                ts=datetime.strptime(match[1],'%Y/%m/%d %H:%M:%S')
                if not (first-timedelta(seconds=1) < ts <= last):
                    continue
                if 'redis snapshot timeout attempt=' in line:
                    signals['read_timeouts']+=1
                elif 'redis snapshot recovered' in line:
                    signals['recovered']+=1
                elif 'redis.sock: i/o timeout' in line:
                    signals['socket']+=1
                elif 'pool timeout' in line or 'pool exhausted' in line:
                    signals['pool']+=1
                elif 'deadline exceeded' in line:
                    signals['other_deadlines']+=1
                elif 'redis.sock' in line:
                    signals['other_redis']+=1
        (files/'signals.json').write_text(json.dumps(signals)+'\n')
    events=read(files/'signals.json')
    assert events.get('socket',0)==row['timeouts']
    calls=info['evalsha']+info['eval']
    return dict(scripts=calls, scripts_s=round(calls/row['seconds'],3),
                script_per_poll=round(calls/row['polls'],3), rejected=info['rejected_connections'],
                connections=info['total_connections_received'], signals=events)


def compare_cost(a,b):
    # Align by the deterministic input index, irrespective of random IDs.
    assert len(a)==len(b)==144
    counts=Counter()
    change=Counter()
    cohorts=Counter()
    model=Counter()
    cases=[]
    usage=[]
    for orders in [a,b]:
        done=[o for o in orders if o['status']=='succeeded' and o['winner']==SITES[1]]
        usage.append(dict(total=len(done),direct=sum(len(o['attempts'])==1 for o in done),
                     refused=sum(len(o['attempts'])==2 for o in done),
                     ordinary=sum(not o['injected'] for o in done),
                     same_site_only=sum(o['attempts'][-1]['choices']==1 for o in done)))
    for x,y in zip(a,b):
        assert all(x[k]==y[k] for k in ('i','model','wave','wall_s','tenant','injected','charged_mu','status','duration'))
        if x['status']!='succeeded':
            continue
        delta=x['purchase_mu']-y['purchase_mu']
        key='same' if x['winner']==y['winner'] else ('cost_pokoo' if x['winner']==SITES[1] else 'balanced_pokoo')
        counts[key]+=1
        change[key]+=delta
        cohorts[str(x['wave'])]+=delta
        model[x['model']]+=delta
        if key!='same' or delta:
            cases.append(dict(i=x['i'],model=x['model'],wave=x['wave'],injected=x['injected'],delta=delta,
                              cost=x['winner'],balanced=y['winner'],cost_wait=round(x['wait_s'],3),balanced_wait=round(y['wait_s'],3)))
    total=sum(change.values())
    assert sum(cohorts.values())==sum(model.values())==total
    return dict(n=counts,mu=change,difference_mu=total,cohorts=cohorts,models=model,choices=usage,cases=cases)


def healthy_burst(orders,rows):
    # Only advisory. A timestamp from a persisted event follows the
    # limiter grant and cannot reconstruct the exact Redis/SQL snapshot.
    stats={site:dict(orders=0,near_burst=0) for site in SITES}
    for o in orders:
        if o['status']!='succeeded' or o['injected']:
            continue
        a=o['attempts'][0]
        t=a['created']+a['queue_ms']/1000
        nearby={key for key,x,y,ts,_ in rows if x<t<y and any(t<u<=t+.2 for u in ts)}
        s=stats[o['winner']]
        s['orders']+=1
        s['near_burst']+=int({'K-01','K-01-02'}<=nearby)
    return stats


def stage(root, label, capture, refined=None):
    policies={}
    samples={}
    reference=None
    orders={}
    times=[]
    for i,k in enumerate(POLICIES,1):
        path=refined if k=='cost' and refined else root
        lab=path/'.run'/f'mz{i}'
        raw=read(lab/'metrics/verified.json')
        # Both binaries use the same last_* lab definitions.
        sig,v,s=read_lab(lab,k,'after',capture)
        orders[k]=sorted(read(lab/'metrics/orders.json'),key=lambda x:x['i'])
        if reference is None:
            reference=sig
        assert sig==reference
        timing=read(path/(k+'.json'))
        assert timing['strategy']==k and timing['snapshot']==(path/'snapshot').read_text().strip()
        t=[datetime.fromisoformat(timing[f]) for f in ('boot','traffic','verified','stopped')]
        begin=datetime.fromisoformat(v['start'])
        assert t[0]<t[1]<=begin<begin+timedelta(seconds=v['seconds'])<=t[2]<=t[3]
        times.append(timing)
        v['redis']=redis_audit(lab,v,capture)
        events=lab/'metrics/events.json'
        if events.is_file():
            rows=read(events)
            v['trace']=trace(rows,orders[k])
            if label=='after' and k=='cost':
                v['synchronized_polls']=healthy_burst(orders[k],rows)
            v['transfer_retries']=sum(max(0,x[4]-1) for x in rows)
            v['pok_downloads']=sum(x[4] for x in rows if x[0]=='K-02')
            assert v['pok_downloads']==raw['candidates'].get('pok_downloads',v['site'][SITES[1]])
            assert v['transfer_retries']==raw['candidates'].get('transfer_retries',0)
            assert {row['i'] for row in v['trace']}==set(s)
        v['candidates']=raw['candidates']
        v['uplift']=stats(o['accepted_wait_s'] for o in orders[k] if o['status']=='succeeded')
        v['slowest']=sorted([dict(i=n,source=site,seconds=round(elapsed,4)) for n,(site,elapsed) in s.items()],
                             key=lambda r:-r['seconds'])[:4]
        if label=='after':
            assert raw['candidates']['v2_decisions']==sum(len(o['attempts']) for o in orders[k])
        policies[k]=v
        samples[k]=s
    audit=compare_cost(orders['cost'],orders['balanced'])
    assert audit['difference_mu']==policies['cost']['purchase_mu']-policies['balanced']['purchase_mu']
    return reference, policies, samples, times, audit


def replay(root):
    # Both snapshots also contain a legacy v25 comparator. Use only each
    # binary's own live scheduler (the "after" member of its output).
    raw=[read(root/label/'independent.json') for label in LABS.values()]
    result={k:{} for k in POLICIES}
    digests=[]
    for part in raw:
        assert part['mode']=='virtual_time_policy_replay' and part['tenants']==8
        assert [g['seed'] for g in part['rounds']]==list(range(111,117))
        assert all(g['orders_per_policy']==720 and g['last_arrival_s']==3440 for g in part['rounds'])
        digests.append([g['workload_sha256'] for g in part['rounds']])
    assert digests[0]==digests[1] and len(set(digests[0]))==6
    extra=root/'opt'/'independent.json'
    if extra.exists():
        final=read(extra)
        assert len(final['rounds'])==6
        for current,updated in zip(raw[-1]['rounds'],final['rounds']):
            assert current['workload_sha256']==updated['workload_sha256']
            assert current['seed']==updated['seed']
            for i,(first,second) in enumerate(zip(current['strategies'],updated['strategies'])):
                if first['policy']=='cost':
                    assert second['policy']=='cost'
                    current['strategies'][i]=second
                else:
                    assert first==second, 'unexpected changes outside cost policy'
    for name in POLICIES:
        for version,part in zip(VERSIONS,raw):
            rows=[entry['after'] for g in part['rounds'] for entry in g['strategies'] if entry['policy']==name]
            assert len(rows)==6
            for row in rows:
                assert row['reconciled'] and row['delivered']+row['failed']==720
                assert row['duplicate_posts_ignored']==row['duplicate_receipts_ignored']==720
                assert all(x<=bound for x,bound in zip(row['poll_peak_account_min_key_min_key_sec'],(120,60,10)))
            total={k:sum(r[k] for r in rows) for k in ('elapsed_ms','delivered','failed','purchase_mu','charged_mu','released_mu','expired')}
            total['throughput']=round(60000*total['delivered']/total['elapsed_ms'],4)
            total['n']=sum(r['switch']['n'] for r in rows)
            total['switch']=round(sum(r['switch']['n']*r['switch']['mean_s'] for r in rows)/total['n'],4)
            total['switch_max']=round(max(r['switch']['max_s'] for r in rows),4)
            result[name][version]=total
        a,b=result[name].values()
        assert a['charged_mu']+a['released_mu']==b['charged_mu']+b['released_mu']
    return result


def aggregate(root,capture):
    grouped={}
    policy={k:{} for k in POLICIES}
    switches={k:{} for k in POLICIES}
    combined={}
    totals={}
    times=[]
    sig=None
    pilot=None
    refined=root/'opt'
    for version,folder in LABS.items():
        fixture,info,sw,timing,audit=stage(root/folder,version,capture)
        sig=sig or fixture
        assert fixture==sig
        times.extend(timing)
        if version=='after' and (refined/'cost.json').is_file():
            original=info['cost']
            pilot=dict(row=original,switch=stats(t for _,t in sw['cost'].values()),prices=audit)
            assert (refined/'independent.json').is_file()
            signature,info,sw,final_times,audit=stage(root/folder,version,capture,refined)
            assert signature==sig
            times.append(final_times[0])
        grouped[version]=audit
        combined[version]={(k,n):item for k,items in sw.items() for n,item in items.items()}
        for k in POLICIES:
            policy[k][version]=info[k]
            switches[k][version]=sw[k]
        sums={n:sum(v[n] for v in info.values()) for n in (
            'orders','delivered','failed','purchase_mu','charged_mu','authorized_mu','released_mu','timeouts',
            'duplicate_acceptances','duplicate_captures','deadlocks','pending','drift_mu','supplier_held_mu',
            'customer_held_mu','limited','retry503','spare','checks','polls')}
        sums['reviews']=sum(v['open_cases'].get('poll_refunded',0) for v in info.values())
        sums['scripts']=sum(v['redis']['scripts'] for v in info.values())
        sums['scripts_s']=round(sums['scripts']/sum(v['seconds'] for v in info.values()),3)
        sums['delivered_per_minute']=round(60*sums['delivered']/sum(v['seconds'] for v in info.values()),4)
        totals[version]=sums
    for a,b in zip(times,times[1:]):
        assert datetime.fromisoformat(a['stopped']) < datetime.fromisoformat(b['boot']), 'overlapping labs'
    for k in POLICIES:
        policy[k]['switches']=switch_stats(switches[k])
    history=root/'history'
    original=compare_cost(read(history/'cost.json'),read(history/'balanced.json'))
    assert original['difference_mu']==20679000
    return dict(totals=totals,policies=policy,switches=switch_stats(combined),wall=stats(s[6] for s in sig),
                testing=replay(root),runs=times,pilot=pilot,prices=dict(history=original,**grouped))


def main():
    ap=argparse.ArgumentParser(description=__doc__)
    ap.add_argument('--root',type=Path,required=True)
    ap.add_argument('--out',type=Path,default=ROOT/'docs')
    ap.add_argument('--capture',action='store_true')
    args=ap.parse_args()
    if not __debug__:
        raise RuntimeError('assertions required')
    result=aggregate(args.root,args.capture)
    args.out.mkdir(exist_ok=True,parents=True)
    raw=json.dumps(result,ensure_ascii=False,allow_nan=False,indent=2)
    page=Path(__file__).with_name('serial_view.html').read_text()
    (args.out/'serial-summary.json').write_text(raw+'\n')
    (args.out/'serial.html').write_text(page.replace('{{DATA}}',raw.replace('<','\\u003c')))
    print('PASS',result['totals'])


if __name__=='__main__':
    main()
