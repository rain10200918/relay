"""Reconcile ambiguous HTTP results to committed orders without replaying a single POST."""
from pathlib import Path
import argparse,csv,gzip,json
from collections import Counter

def verify(folder):
    # Reconstruct tenant + idem_key from the scheduled fixture rather than response IDs.
    received=set()
    ambiguous=set()
    skipped=Counter()
    errors=Counter()
    capacity=(folder/'run.json').is_file()
    stages=[s.parent for s in sorted(folder.glob('*/http/summary.json'))] if capacity else [folder/f'rate{r}/http' for r in (2,3)]
    for d in stages:
        h=json.loads((d/'summary.json').read_text())
        if capacity and h['interrupted']:
            assert (folder/'interruption.json').exists() and json.loads((folder/'interruption.json').read_text())['stage']==d.parent.name
        else:
            assert h['interrupted']==(not capacity and d.parent.name=='rate3')
        prefix=(folder.name if capacity else 'steady')+'-'+d.parent.name
        assert not capacity or h['prefix']==prefix
        planned=sent=success=0
        with (d/'events.csv').open(newline='') as f:
            for row in csv.DictReader(f):
                if row['op']!='create':continue
                planned+=1
                if int(row['start_us'])<0:
                    skipped[row['error']]+=1
                    continue
                sent+=1
                key=(f"T{int(row['tenant'])+1:02d}",f"{prefix}-{row['seq']}")
                assert key not in received and key not in ambiguous
                if row['code']=='202':
                    received.add(key)
                    success+=1
                else:
                    assert row['code']=='0' or capacity and int(row['code'])>=500
                    errors[row['error']]+=1
                    ambiguous.add(key)
        assert (planned,sent,success)==tuple(h['create'][k] for k in ('scheduled','sent','ok'))
    tasks={}
    attempts=set()
    with gzip.open(folder/'orders.csv.gz','rt',newline='') as f:
        for row in csv.DictReader(f):
            key=row['tenant'],row['client']
            record=(row['status'],int(row['charged_mu']),int(row['released_mu']))
            assert tasks.setdefault(key,record)==record
            if row['upstream_id']:
                assert key not in attempts
                attempts.add(key)
    assert received<=tasks.keys()<=received|ambiguous
    committed=tasks.keys()&ambiguous
    a=json.loads((folder/'audit.json').read_text())
    assert not a['accepted_lost'] and len(tasks)==a['orders']
    assert len(ambiguous)==a['ambiguous_requests'] and len(committed)==a['unobserved_commit']
    assert all(t[0] in ('succeeded','failed','canceled') for t in tasks.values())
    return dict(received=len(received),skipped=dict(skipped),errors=dict(errors),
                ambiguous=len(ambiguous),committed=len(committed),uncommitted=len(ambiguous-committed),
                ambiguous_paid_mu=sum(tasks[k][1] for k in committed),
                ambiguous_released_mu=sum(tasks[k][2] for k in committed),
                confirmed=[dict(tenant=k[0],client=k[1],status=tasks[k][0]) for k in sorted(committed)])

if __name__=='__main__':
    if not __debug__:raise RuntimeError('enable assertions')
    parser=argparse.ArgumentParser()
    parser.add_argument('folder',type=Path)
    print(json.dumps(verify(parser.parse_args().folder),indent=1))
