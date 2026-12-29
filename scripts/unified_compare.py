"""Aggregate a completed three-policy experiment offline. Reads only redacted metrics."""
import argparse
from collections import Counter, defaultdict
from datetime import datetime
import json
from pathlib import Path
from statistics import mean

from unified_run import A, B, COUNT, DURATION, MU_SEC, POK, STC, describe, expected, item


ROOT = Path(__file__).resolve().parents[1]/'.run'
LABS = {'cost': 'mf1', 'speed': 'mf2', 'balanced': 'mf3'}
GUARD_LABS = {'cost':'mg1', 'speed':'mg2', 'balanced':'mg3'}


def redis_errors(folder, start, elapsed):
    # Count worker log lines within this run only. Time is recorded to seconds.
    origin = datetime.fromisoformat(start).astimezone().replace(tzinfo=None)
    result = Counter()
    logs = list((folder.parent/'.run').glob('worker[12].log'))
    assert len(logs) == 2, 'both worker logs required for timeout comparison'
    for log in logs:
        for line in log.read_text().splitlines():
            if '/redis/redis.sock: i/o timeout' not in line:
                continue
            _, day, t, stage, _ = line.split(maxsplit=4)
            stamp = datetime.strptime(day+' '+t, '%Y/%m/%d %H:%M:%S')
            if -1 < (stamp-origin).total_seconds() <= elapsed:
                result[stage.rstrip(':')] += 1
    return result


def failover_stats(orders):
    # The start of the delay is the first definitive decline. The second
    # provider may also decline, so report both populations separately.
    by_dir = defaultdict(list)
    reserve_by_site = Counter()
    success, all_delays, rejection_sites = [], [], Counter()
    reserve_success = 0
    for order in orders:
        path = order['attempts']
        rejection_sites.update(x['site'] for x in path if x['state']=='rejected')
        if len(path) == 1:
            assert not path[0].get('reserve_used')
            continue
        a, b = path
        assert a['retryable'] and a['state']=='rejected' and a['paid_mu']==0
        assert not a.get('reserve_used') and a['site'] != b['site']
        dt = b['sent']-a['finished']
        assert dt>=0
        all_delays.append(dt)
        if b.get('reserve_used'):
            reserve_by_site[b['site']] += 1
        if order['status'] == 'succeeded':
            by_dir[a['site']+'->'+b['site']].append(dt)
            success.append(dt)
            reserve_success += int(b.get('reserve_used', False))
    return dict(success_s=describe(success), all_s=describe(all_delays),
                by_direction={k:describe(v) for k,v in by_dir.items()},
                reserve_success=reserve_success, reserve_by_site=reserve_by_site,
                rejected_attempts_by_site=rejection_sites)


def aggregate(strategy, guard=False):
    folder = ROOT/(GUARD_LABS if guard else LABS)[strategy]/'metrics'

    def load(label):
        return json.loads((folder/(label+'.json')).read_text())

    scenario = load('scenario')
    assert scenario['strategy'] == strategy and scenario['profile'] == ('guard' if guard else 'fused')+strategy
    assert scenario['unique'] == COUNT and scenario['duration'] == DURATION
    orders = sorted(load('orders'), key=lambda x: x['i'])
    summary = load('verified')
    if guard and (folder/'redis.json').is_file():
        summary['redis_delta']=load('redis')
    http = load('http')
    ledger = load('ledger')
    assert summary['strategy'] == strategy and len(orders) == COUNT
    assert not summary['drift_mu'] and not summary['deadlocks'] and not summary['pending']
    signature, eligible, switches = [], Counter(), Counter()
    for i, x in enumerate(orders):
        assert x['i'] == i and (x['model'], x['duration'], x['injected']) == item(i)
        assert (x['status'], x['charged_mu']) == expected(i)
        signature.append((x['tenant'], x['model'], x['duration'], x['injected'], x['charged_mu']))
        if x['injected'] in (A, B):
            src = STC if x['injected'] == A else POK
            if x['attempts'][0]['site'] == src:
                eligible[src] += 1
                assert len(x['attempts']) == 2 and x['winner'] != src and x['status'] == 'succeeded'
                switches[src+'->'+x['winner']] += 1
        if x['model'] == 'seedance-2.5' and x['duration'] == 16:
            assert len(x['attempts']) == 1 and x['winner'] == STC
    assert switches == Counter(summary['switched']) and sum(eligible.values()) == sum(switches.values())
    assert summary['authorized_mu'] == sum(x['duration'] * MU_SEC for x in orders)
    assert summary['purchase_mu'] == sum(x['purchase_mu'] for x in orders)
    assert ledger['global']['procurement']['spent_mu'] == summary['purchase_mu']
    successful = [x for x in orders if x['status'] == 'succeeded']
    end = [x['attempts'][-1]['closed'] for x in successful]
    # Exact interval endpoints come from the same server-side database clock.
    edges = [(x['attempts'][0]['created'], 1) for x in orders]
    edges.extend((x['attempts'][-1]['closed'], -1) for x in orders)
    depth, peak = 0, 0
    for stamp, delta in sorted(edges):
        depth += delta
        peak = max(peak, depth)
    assert depth == 0
    detail = failover_stats(orders)
    assert detail['success_s'] == summary['switch_delay_s']
    assert detail['all_s']['n'] == sum(switches.values())+summary['double_rejections']
    assert summary['candidates'].get('reserve_used',0)==sum(detail['reserve_by_site'].values())
    summary.update(start=scenario['start'], peak_outstanding=peak, failover_stats=detail,
                   worker_redis_timeout_lines=redis_errors(folder, scenario['start'], summary['seconds']),
                   http_posts=http['counts']['submit:202'], wrong_tenant_rejected=http['counts']['foreign:404'],
                   conflicting_replays_rejected=http['counts']['conflict:409'],
                   submit_latency_ms=http['latency_ms']['submit'],
                   drain_s=round(summary['seconds']-DURATION, 3),
                   max_delivered_60s=max(sum(t-60 < n <= t for n in end) for t in end),
                   accepted_by_site=Counter(o['winner'] for o in orders if o['winner']),
                   delivered_by_site=Counter(o['winner'] for o in successful),
                   active_rejections_by_site=eligible,
                   busy_slots=ledger['window']['sent_peak'],
                   min_tenant_deliveries=min(t['delivered'] for t in summary['per_tenant'].values()),
                   max_tenant_deliveries=max(t['delivered'] for t in summary['per_tenant'].values()),
                   mean_per_tenant_wait_s=round(mean(t['wait_s']['mean'] for t in summary['per_tenant'].values()), 3),
                   wait_all_s=describe([x['wait_s'] for x in orders]))
    return signature, summary


def main(guard=False):
    if not __debug__:
        raise RuntimeError('use Python without -O')
    reference = None
    strategies = {}
    for strategy in LABS:
        schedule, summary = aggregate(strategy, guard)
        if reference is None:
            reference = schedule
        assert schedule == reference, 'unmatched workload across policies'
        strategies[strategy] = summary
        print(strategy, json.dumps({k: summary[k] for k in ('delivered_per_minute', 'window_per_minute',
            'delivery_s', 'wait_s', 'purchase_mu', 'charged_mu', 'switched', 'delivered_by_site',
            'peak_outstanding', 'deadlocks', 'drift_mu')}))
    totals = {k: sum(s[k] for s in strategies.values()) for k in
              ('http_posts', 'orders', 'delivered', 'failed', 'charged_mu', 'released_mu', 'purchase_mu',
               'gross_margin_mu', 'duplicate_captures', 'duplicate_acceptances', 'pending', 'deadlocks', 'drift_mu')}
    totals['worker_redis_timeout_lines'] = sum(sum(v['worker_redis_timeout_lines'].values()) for v in strategies.values())
    totals['reserve_used'] = sum(v['candidates'].get('reserve_used',0) for v in strategies.values())
    totals['reserve_success'] = sum(v['failover_stats']['reserve_success'] for v in strategies.values())
    totals['two_providers'] = sum(v['candidates']['two_providers'] for v in strategies.values())
    totals['attempts'] = sum(sum(v['sent'].values()) for v in strategies.values())
    totals['switched'] = sum((Counter(s['switched']) for s in strategies.values()), Counter())
    totals['open_cases'] = sum((Counter(s['open_cases']) for s in strategies.values()), Counter())
    totals['both_directions_covered'] = all(totals['switched'][a+'->'+b] > 0 for a, b in ((STC, POK), (POK, STC)))
    meta = dict(mode='local_simulators', tenants=8, policies=3, replicas_per_service=2,
                submit_window_s=DURATION, first_wave_orders=32, follow_up_orders=8, every_s=6,
                paired_http_posts=True, station_keys={STC: 2, POK: 1}, same_workload=True,
                models=Counter(x[1] for x in reference), injections=Counter(x[3] or 'normal' for x in reference),
                sales_unit_mu_per_s=MU_SEC, generated_media='fixed MP4 fixture',
                rate_definition='Delivered successes per 60 seconds from start through final terminal task',
                latency_definition='DB created_at through terminal_at, successful orders only')
    result = dict(experiment=meta, totals=totals, strategies=strategies)
    target = ROOT/('guard-summary.json' if guard else 'unified-summary.json')
    temp = target.with_suffix('.tmp')
    temp.write_text(json.dumps(result, indent=2, ensure_ascii=False)+'\n')
    temp.replace(target)
    print('verified matched schedules', totals, target)


if __name__ == '__main__':
    parser=argparse.ArgumentParser()
    parser.add_argument('--guard', action='store_true', help='read guard labs and write .run/guard-summary.json')
    main(parser.parse_args().guard)
