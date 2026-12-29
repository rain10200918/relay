"""Audit a stopped long run without inventing a missing or successful response."""
from pathlib import Path
from cap_recompute import loader,bill,read
import through_audit,through_permits,cap_ambiguity
import json

def verify(folder):
    folder=Path(folder)
    assert read(folder/'interruption.json')['stage']=='full'
    stage=folder/'full'
    http=loader('capramp')
    for name in ('prime','full'):
        result=http.check(folder/name/'http')
        assert result['passed'],result['mismatches']
    d=read(stage/'http/summary.json')
    assert d['interrupted'] and d['prefix']==folder.name+'-full' and d['duration_s']==21600
    samples=[json.loads(x) for x in (stage/'resources.jsonl').read_text().splitlines() if x.strip()]
    usable=[s for s in samples if 'outstanding' in s]
    h=[json.loads(x) for x in (folder/'host.jsonl').read_text().splitlines() if x.strip()]
    times=[r['at']-r['monotonic'] for r in h if 'monotonic' in r]
    out=dict(interrupted=True,excluded_from_capacity=True,elapsed_s=d['elapsed_s'],
             clock_span_s=max(times)-min(times),resource_gap_s=max(x['at']-y['at'] for y,x in zip(samples,samples[1:])),
             last={k:usable[-1][k] for k in ('orders','outstanding','delivered','unsuccessful','transferring','inflight')},
             create=d['create'],query=d['query'],closed=False)
    if all((folder/n).is_file() for n in ['audit.json','orders.csv.gz','supplier.json','ambiguity.json','limits.json']):
        out['ledger']=bill(folder,loader('fleetreplay').TARIFF)
        out['supplier']=through_audit.verify(folder)['providers']
        out['ambiguity']=cap_ambiguity.verify(folder)
        out['permits']=through_permits.verify(folder)
        out['closed']=True
        assert out['ledger']['orders']==out['ambiguity']['received']+out['ambiguity']['committed']
        if (folder/'s3.json').is_file():
            inv=read(folder/'s3.json')
            out['objects_left']=len(inv['objects_left'])
    return out
if __name__=='__main__':
    import sys
    v=verify(sys.argv[1])
    print(v['closed'],v['elapsed_s'],v['clock_span_s'],v['last'],v['create']['errors'],v['query']['errors'])

