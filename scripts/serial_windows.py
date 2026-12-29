"""Reconstruct approximate failover-time pressure using anonymous DB events."""
import argparse
from bisect import bisect_right
from datetime import datetime
import json
import os
from pathlib import Path
import subprocess

from real_report import POLICIES, SITES, read

# Test fixture aliases. No credentials, upstream IDs, URLs or prompts.
KEYS = {SITES[0]: ['K-01', 'K-01-02'], SITES[1]: ['K-02']}


def export(stage, policy):
    folder = stage / '.run' / ('mz' + str(POLICIES.index(policy)+1)) / 'metrics'
    if not (stage / '.run/b').is_symlink() or stage.name not in ('old','new','opt'):
        raise RuntimeError('requires --bench-pg benchmark databases')
    start = datetime.fromisoformat(read(folder/'scenario.json')['start']).isoformat()
    env = {k:v for k,v in os.environ.items() if k in ('PATH','HOME','LANG')}
    env.update(PGHOST=str((stage/'.run/b/.run/pgsocket').resolve()), PGPORT='58431',
               PGUSER='relay', PGDATABASE='relay_serial_'+stage.name+'_last_'+policy,
               PGOPTIONS='-c default_transaction_read_only=on -c statement_timeout=5000')
    raw = subprocess.check_output(['psql','-XqAt','-v','ON_ERROR_STOP=1','-c',f"""
        with marks as (select '{start}'::timestamptz as t)
        select json_build_array(ac.alias,extract(epoch from a.sent_at-t),
            extract(epoch from a.finished_at-t),coalesce(
            (select json_agg(extract(epoch from e.at-t) order by e.at)
               from app_channel_events e where e.attempt_id=a.id and e.stage='poll'),'[]'::json), coalesce(d.tries,0))
        from attempts a join accounts ac on a.account_id=ac.id left join app_delivery d on d.attempt_id=a.id cross join marks order by a.sent_at
    """], env=env, text=True)
    rows = [json.loads(line) for line in raw.splitlines()]
    trace(rows,read(folder/'orders.json'))
    (folder/'events.json').write_text(json.dumps(rows)+'\n')


def trace(rows,orders):
    # NOT a Redis quota log. Receipt timestamps follow permit grants and
    # PostgreSQL may schedule writes later than the upstream HTTP requests.
    ids = [k for group in KEYS.values() for k in group]
    assert set(r[0] for r in rows) == set(ids)
    attempts = sorted((x['sent'],x['finished'],x['polls'],x['site'],x['state']) for o in orders for x in o['attempts'])
    assert len(attempts)==len(rows)
    for (key,a,b,polls,tries), (sent,finished,n,site,state) in zip(rows,attempts):
        assert (tries>0)==(state=='succeeded')
        assert key in KEYS[site] and abs(a-sent)<.00001 and abs(b-finished)<.00001 and len(polls)==n
    polls = {k:sorted(t for key,_,_,ts,_ in rows if key==k for t in ts) for k in ids}
    result=[]
    for o in orders:
        if o['status']!='succeeded' or len(o['attempts'])!=2:
            continue
        first,next_attempt=o['attempts']
        t=first['finished']
        readings=[]
        site=next_attempt['site']
        for key in KEYS[site]:
            times=polls[key]
            lo,hi=bisect_right(times,t-60),bisect_right(times,t)
            active=sum(1 for k,a,b,_,_ in rows if k==key and a<=t<b)
            readings.append(dict(key=key,active=active,credit=60-hi+lo,
                                 refill=round(times[lo]+60-t,3) if lo<hi else None))
        result.append(dict(i=o['i'],site=site,seconds=round(next_attempt['sent']-t,6),keys=readings,
                           chosen_active=next_attempt['active'], reserve=next_attempt['reserve_used']))
    return sorted(result,key=lambda x:-x['seconds'])


if __name__=='__main__':
    if not __debug__:
        raise RuntimeError('assertions required')
    ap=argparse.ArgumentParser(description=__doc__)
    ap.add_argument('--root',type=Path,required=True)
    args=ap.parse_args()
    for version in ('old','new','opt'):
        if version=='opt' and not (args.root/version/'cost.json').exists():
            continue
        for policy in (('cost',) if version=='opt' else POLICIES):
            export(args.root/version,policy)
