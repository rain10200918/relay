"""Validate serial/clock calibration outputs offline with Python >=3.10."""
import argparse
import hashlib
import json
import math
from pathlib import Path
from statistics import mean
from zipfile import ZipFile

POLICIES = ("cost", "speed", "balanced")
VERSIONS = ("before", "after")
SOURCE = "9de14b6499f515650e47f60bf9fc3f1a30b5efd12df1c59442c24d09085a69a9"
# Independent tariff arithmetic in micro-yuan.
TARIFF = {
    "SEEDANCE_26_V3": (0,0,550_000,0),
    "SEEDANCE_26_SECONDS": (0,0,0,35_000),
    "SEEDANCE_25_PER_SECOND": (0,1,0,39_600),
    "WAN_HAPPYWAN_45_PRIME": (0,2,400_000,0),
    "WAN_HAPPYWAN_SECONDS": (0,2,0,20_000),
    "KOKO-seedance-2.6": (1,0,6_000_000,0),
    "KOKO-seedance-2.5-full": (1,1,5_300_000,0),
    "KOKO-happywan-FLQZ-720p": (1,2,5_500_000,0)
}


def source_check(path):
    assert hashlib.sha256(path.read_bytes()).hexdigest()==SOURCE
    with ZipFile(path) as archive:
        for base in ('flow','policy','capacity','inflight','adaptive','plan'):
            name=base+'.go'
            expected=archive.read('relay/backend/internal/domain/scheduling/'+name).decode()
            if base=='plan':
                expected='package scheduling\n\n'+expected[expected.index('// Source binds'):expected.index('// Route is')]
            expected=expected.replace('package scheduling','// Frozen serial-release scheduling code, testkit only.\npackage serial',1)
            assert expected.rstrip()==(Path(__file__).parent/'internal/serial'/name).read_text().rstrip(),name


def stats(values):
    a=sorted(values)
    if not a:
        return dict(n=0,mean_s=0,p50_s=0,p95_s=0,p99_s=0,max_s=0)
    p=lambda k:a[(k*len(a)-1)//100]/1000
    return dict(n=len(a),mean_s=round(mean(a)/1000,6),p50_s=p(50),p95_s=p(95),p99_s=p(99),max_s=p(100))


def counts(data):
    paid=[x for x in data if x['success']]
    switched=[x['switch_ms'] for x in paid if x['attempts']==2]
    charged=sum(x['charge'] for x in paid)
    released=sum(x['charge'] for x in data if not x['success'])
    purchase=sum(x['purchase_mu'] for x in data)
    wait=[x['wait_ms'] for x in data if x['accepted']]
    return dict(delivered=len(paid),failed=len(data)-len(paid),charged_mu=charged,released_mu=released,
                purchase_mu=purchase,unit_mu=round(purchase/max(1,len(paid)),3),
                delivered_by_site=[sum(x['key']//2==i for x in paid) for i in (0,1)],
                switch=stats(switched),delivery=stats(x['delivery_ms'] for x in paid),acceptance_wait=stats(wait),
                long_wait=stats(x['wait_ms'] for x in paid if x["runtime_s"]>=300),
                short_wait=stats(x['wait_ms'] for x in paid if x["runtime_s"]<300),
                late=sum(x['delivery_ms']>3600000 for x in paid))


def clock_events(last_arrival_s):
    events=[]
    for t in range(0,last_arrival_s+900+3600,420):
        for site in (0,1):
            for kind,start,span in (("reject",60,40),("429",160,15)):
                begin=(t+180*site+start)*1000
                events.append(dict(site=site,start_ms=begin,end_ms=begin+span*1000,kind=kind))
    return events


def rejected(round_, order, site, timestamp):
    if not round_.get("faults"):
        return order["Refuse"][site]
    return any(e["site"]==site and e["kind"]=="reject" and e["start_ms"]<=timestamp<e["end_ms"]
               for e in round_["faults"])


def check(round_,result):
    inputs=round_['orders']
    data=sorted(result['records'],key=lambda x:x['i'])
    assert len(inputs)==len(data)==round_['orders_per_policy']
    assert result['reconciled'] and result['duplicate_posts_ignored']==result['duplicate_receipts_ignored']==len(inputs)
    peak=result['poll_peak_account_min_key_min_key_sec']
    assert len(peak)==3 and all(0<=x<=y for x,y in zip(peak,(120,60,10)))
    for i,(o,r) in enumerate(zip(inputs,data)):
        assert r['i']==i==o['Index']
        assert o['CreatedMS']==max(0,i//8-3)*40000 and o['Failed']==(i%37==11)
        assert 30<=o['RuntimeS']<=600 and o['Duration'] in (15,20,25,30)
        assert 0<=r['attempts']<=2 and 0<=r['key']<=2
        assert 0<=r['wait_ms']<=r['delivery_ms']
        assert (r['switch_ms']>0)==(r['attempts']==2)
        if r["attempts"]:
            site,model,fixed,variable=TARIFF[r["contract"]]
            assert site==r["key"]//2 and model==o["Model"]
        if r['accepted']:
            assert r['attempts'] and r['delivery_ms']>=r['wait_ms']+1000*o['RuntimeS']
            assert r['success']!=o['Failed']
            last=o["CreatedMS"]+r["wait_ms"]
            assert not rejected(round_,o,site,last)
        else:
            assert not r['success'] and not r['wait_ms']
            if r['attempts']==2:
                last=o["CreatedMS"]+r["delivery_ms"]
                assert rejected(round_,o,site,last)
            else:
                assert r["delivery_ms"]==900000
        if r["attempts"]==2:
            first=last-r['switch_ms']
            assert first>=o['CreatedMS'] and rejected(round_,o,1-site,first)
        if r['success']:
            assert r["purchase_mu"]==fixed+o['Duration']*variable
        else:
            assert r['purchase_mu']==0
        r.update(charge=o['Duration']*500000,runtime_s=o['RuntimeS'])
    assert result['accepted']==sum(r['accepted'] for r in data)
    assert result['refused_attempts']==sum(r['attempts']-int(r['accepted']) for r in data)
    assert result['expired']==sum(not r['accepted'] and r['attempts']<2 for r in data)
    rebuilt=counts(data)
    for key in ('delivered','failed','purchase_mu','charged_mu','released_mu','delivered_by_site'):
        assert rebuilt[key]==result[key],key
    for key in ('acceptance_wait','delivery','switch'):
        for label,v in rebuilt[key].items():
            assert math.isclose(v,result[key][label],abs_tol=0.000001),(key,label)
    assert max(o["CreatedMS"]+r["delivery_ms"] for o,r in zip(inputs,data))==result["elapsed_ms"]
    assert math.isclose(result['delivered_per_minute'],60000*rebuilt['delivered']/result['elapsed_ms'])
    return data


def compute(raw):
    mode=raw["mode"]
    assert mode in ("serial_calibration_clock","serial_calibration_serial") and raw['tenants']==8
    seen=set()
    full={(p,v):[] for p in POLICIES for v in VERSIONS}
    regression={}
    for g in raw["rounds"]:
        assert g["seed"] not in seen
        seen.add(g["seed"])
        assert bool(g.get("faults"))==(mode=="serial_calibration_clock")
        encoded=json.dumps(g['orders'],separators=(',',':')).encode()
        assert hashlib.sha256(encoded).hexdigest()==g['workload_sha256']
        if g.get('faults'):
            assert all(not any(o['Refuse']) and not o['Limited'] for o in g['orders'])
            assert g['last_arrival_s']*1000==g['orders'][-1]['CreatedMS']
            assert g['faults']==clock_events(g['last_arrival_s'])
        assert tuple(z['policy'] for z in g['strategies'])==POLICIES
        for p in g['strategies']:
            for v in VERSIONS:
                rows=check(g,p[v])
                full[p['policy'],v].append((rows,p[v]))
                if mode=="serial_calibration_serial" and g['seed']==115 and p['policy']=='speed' and len(rows)==720:
                    regression[v]=rows[669]
    if regression:
        assert regression['before']['switch_ms']==95040
    result=dict(mode=mode,seeds=sorted(seen),serial_source_sha256=SOURCE,regression_669=regression,strategies={})
    for p in POLICIES:
        group=result['strategies'][p]={}
        candidates={}
        for v in VERSIONS:
            parts=full[p,v]
            data=[row for rows,_ in parts for row in rows]
            z=group[v]=counts(data)
            ms=sum(item['elapsed_ms'] for _,item in parts)
            candidates[v]=data
            z.update(elapsed_ms=ms,delivered_per_minute=round(z['delivered']*60000/ms,6),
                     polls=sum(item['polls'] for _,item in parts),expired=sum(item['expired'] for _,item in parts),
                     http_429=sum(item['http_429'] for _,item in parts),
                     rejected=sum(item['refused_attempts'] for _,item in parts),
                     per_tenant=[sum(row['success'] and row['i']%8==i for row in data) for i in range(8)])
        matched=[(a['switch_ms'],b['switch_ms']) for a,b in zip(candidates['before'],candidates['after'])
                 if a['attempts']==b['attempts']==2 and a['success'] and b['success'] and a['key']//2==b['key']//2]
        group['paired']={v:stats(pair[i] for pair in matched) for i,v in enumerate(VERSIONS)}
        group['paired']['faster']=sum(a>b for a,b in matched)
    return result


if __name__=='__main__':
    if not __debug__:
        raise RuntimeError('assertions required')
    ap=argparse.ArgumentParser()
    ap.add_argument('raw',type=Path)
    ap.add_argument('--archive',type=Path,help='also compare frozen decision source with the previous release')
    args=ap.parse_args()
    if args.archive:
        source_check(args.archive)
    print(json.dumps(compute(json.loads(args.raw.read_text())),indent=2,ensure_ascii=False))
