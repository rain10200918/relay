"""Compare the two six-hour soak exports offline. Usage: python3 cap_pair.py <results>."""
import argparse
import csv
import gzip
import hashlib
import json
import statistics
from collections import Counter, defaultdict
from datetime import datetime
from pathlib import Path

SEED = 311
COUNT = 2160
FIELDS = ('due_us', 'tenant', 'model', 'seconds', 'wall', 'fault')
TARIFF = {'SEEDANCE_26_SECONDS': 525000, 'SEEDANCE_26_V3': 550000, 'KOKO-seedance-2.6': 6000000}


def check(ok, context):
    if not ok:
        raise ValueError(context)


def expected(i):
    # Independent reconstruction of capramp.fixture with the cap_cases seed.
    mask = (1 << 64) - 1
    x = (SEED + i + 0x9e3779b97f4a7c15) & mask
    x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9 & mask
    x = (x ^ (x >> 27)) * 0x94d049bb133111eb & mask
    x ^= x >> 31
    wall = 300 + (x >> 20) % 301 if x % 10 == 0 else 50 + (x >> 20) % 136
    fault = {3: '429', 9: 'stc-reject', 15: 'pok-reject', 22: 'fail', 28: 'both'}.get(i % 37, 'off')
    n = (i + 1) * 15 // 100
    tenant = 0 if n > i * 15 // 100 else 1 + (i - n) % 99
    return (str(i * 10000000), str(tenant), 'seedance-2.6', '15',
            str({0: 30, 1: 600}.get(i, wall)), 'timeout' if i == 0 else fault)


def seconds(end, start):
    return (datetime.fromisoformat(end) - datetime.fromisoformat(start)).total_seconds()


def dist(values):
    if not values:
        return {'n': 0}
    q = statistics.quantiles(values, n=100, method='inclusive') if len(values) > 1 else values * 99
    return dict(n=len(values), mean=round(statistics.mean(values), 6), p50=round(q[49], 6),
                p95=round(q[94], 6), p99=round(q[98], 6), minimum=min(values), maximum=max(values))


def read(folder):
    planned, sent, absent = set(), {}, []
    with (folder / 'live/http/events.csv').open(newline='') as f:
        for e in csv.DictReader(f):
            if e['op'] != 'create':
                continue
            i = int(e['seq'])
            check(i not in planned and int(e['due_us']) == i * 10000000, ('schedule', i))
            planned.add(i)
            if e['code'] != '202':
                check(e['code'] == '0' and int(e['start_us']) < 0, ('unaccounted HTTP attempt', i))
                absent.append(dict(seq=i, reason=e['error'], planned=dict(zip(FIELDS, expected(i)))))
                continue
            sent[i] = tuple(e[k] for k in FIELDS)
            check(sent[i] == expected(i), (folder.name, 'fixture', i, sent[i], expected(i)))
    check(planned == set(range(COUNT)), 'missing scheduled positions')
    groups = defaultdict(list)
    with gzip.open(folder / 'orders.csv.gz', 'rt', newline='') as f:
        for r in csv.DictReader(f):
            i = int(r['client'].rsplit('-', 1)[1])
            check(r['client'] == f'{folder.name}-live-{i}', ('unexpected order key', i))
            groups[i].append(r)
    check(groups.keys() == sent.keys(), ('orders vs accepted HTTP', sorted(groups.keys() ^ sent.keys())))
    rows, remote = {}, set()
    for i, attempts in groups.items():
        attempts.sort(key=lambda r: int(r['attempt_no']))
        top, last = attempts[0], attempts[-1]
        _, tenant, _, length, wall, fault = sent[i]
        ok = top['status'] == 'succeeded'
        check(top['status'] in ('succeeded', 'failed') and len(attempts) in (1, 2), ('status', i))
        total, polls, route = 0, 0, []
        for j, a in enumerate(attempts, 1):
            check(a['tenant'] == f'T{int(tenant)+1:02}' and a['seconds'] == length, ('identity', i))
            check(a['status'] == top['status'] and int(a['attempt_no']) == j, ('attempt', i))
            check(tuple(int(a[k]) for k in ('held_mu', 'charged_mu', 'debited_mu', 'released_mu',
                  'freezes', 'captures', 'releases')) ==
                  (7500000, 7500000*ok, 7500000*ok, 7500000*(not ok), 1, int(ok), int(not ok)), ('ledger', i))
            station = a['station'].split('-')[0]
            route.append(station)
            check(station in ('STC', 'POK') and
                  (station == 'POK') == a['upstream_model'].startswith('KOKO-'), ('adapter', i))
            reject = fault in ('both', station.lower() + '-reject')
            state = 'rejected' if reject else ('failed' if fault == 'fail' else 'succeeded')
            check(a['state'] == state and bool(a['upstream_id']) != reject, ('fault evidence', i))
            amount = TARIFF[a['upstream_model']] if state == 'succeeded' else 0
            check(all(int(a[k]) == amount for k in ('purchase_mu', 'invoice_mu', 'purchase_journal_mu')),
                  ('purchase', i, j))
            total += amount
            polls += int(a['polls'] or 0)
            if not reject:
                check(j == len(attempts) and a['upstream_id'] not in remote, ('repeat generation', i))
                remote.add(a['upstream_id'])
                scenario = fault if fault in ('429', 'fail', 'timeout') else 'default'
                check(a['scenario'] == scenario and seconds(a['finished_at'], a['sent_at']) >= int(wall),
                      ('scenario or early completion', i))
        check(ok == (last['state'] == 'succeeded'), ('outcome', i))
        switch = None
        if len(attempts) == 2:
            switch = seconds(last['sent_at'], top['finished_at'])
            check(switch >= 0 and top['state'] == 'rejected' and last['station'] != top['station'],
                  ('unsafe retry', i))
        rows[i] = dict(ok=ok, fault=fault, wall=int(wall), route='->'.join(route), purchase=total,
                       created=datetime.fromisoformat(top['created_at']),
                       terminal=datetime.fromisoformat(top['terminal_at']),
                       switch=switch, polls=polls, charged=int(top['charged_mu']),
                       released=int(top['released_mu']),
                       delivery=seconds(top['terminal_at'], top['created_at']) if ok else None)
    return sent, rows, absent


def summary(items):
    n = sum(r['ok'] for r in items)
    cost = sum(r['purchase'] for r in items)
    retries = [r for r in items if r['switch'] is not None]
    return dict(orders=len(items), delivered=n, failed=len(items)-n,
                charged_mu=sum(r['charged'] for r in items), released_mu=sum(r['released'] for r in items),
                purchase_mu=cost, unit_mu=round(cost/n, 6) if n else None,
                routes=Counter(r['route'] for r in items), retries=len(retries),
                retry_successes=sum(r['ok'] for r in retries),
                switch_to_resubmit_s=dist([r['switch'] for r in retries]),
                switch_to_successful_submit_s=dist([r['switch'] for r in retries if r['ok']]),
                delivery_s=dist([r['delivery'] for r in items if r['ok']]),
                polls=sum(r['polls'] for r in items))


def run_summary(rows):
    span = (max(r['terminal'] for r in rows.values()) - min(r['created'] for r in rows.values())).total_seconds()
    totals = summary(list(rows.values()))
    return dict(**totals, first_db_create_to_last_terminal_s=span,
                delivered_per_db_minute=round(totals['delivered'] * 60 / span, 6))


def pair(a, b, keys):
    left, right = (summary([data[k] for k in keys]) for data in (a, b))
    shared = [k for k in keys if a[k]['ok'] and b[k]['ok']]
    return dict(before=left, after=right, delivered_delta=right['delivered']-left['delivered'],
                purchase_delta_mu=right['purchase_mu']-left['purchase_mu'],
                shared_successes=len(shared),
                shared_delivery_before_s=dist([a[k]['delivery'] for k in shared]),
                shared_delivery_after_s=dist([b[k]['delivery'] for k in shared]),
                shared_purchase_delta_mu=sum(b[k]['purchase']-a[k]['purchase'] for k in shared),
                shared_delivery_delta_s=dist([b[k]['delivery']-a[k]['delivery'] for k in shared]),
                recovered_seq=[k for k in keys if not a[k]['ok'] and b[k]['ok']],
                regressed_seq=[k for k in keys if a[k]['ok'] and not b[k]['ok']])


def compute(root):
    x, a, skipped_a = read(root/'soak')
    y, b, skipped_b = read(root/'soak-final')
    common = sorted(x.keys() & y.keys())
    check(all(x[i] == y[i] for i in common), 'different paired fixtures')
    digest = hashlib.sha256(json.dumps([(i, x[i]) for i in common], separators=(',', ':')).encode()).hexdigest()
    return dict(seed=SEED, scheduled_per_run=COUNT, matched_inputs=len(common), matched_sha256=digest,
                matched_fields=FIELDS, wall_s=dist([a[i]['wall'] for i in common]),
                accepted_without_order=0, order_without_acceptance=0, input_mismatches=0,
                skipped_before=skipped_a, skipped_after=skipped_b,
                before_only=sorted(a.keys()-b.keys()), after_only=sorted(b.keys()-a.keys()),
                all_before=run_summary(a), all_after=run_summary(b),
                paired=pair(a, b, common),
                by_fault={f: pair(a, b, [i for i in common if a[i]['fault'] == f])
                          for f in sorted({a[i]['fault'] for i in common})},
                notes=['before=soak, after=soak-final. Deltas are after minus before. Money in micro-yuan.',
                       'Input wall time and fault tags reconstructed by seq. Infrastructure disruptions may differ.',
                       'Only requests accepted in both runs are paired. No pairing on target, cache index or response time.',
                       'Delivery is DB creation to success. Switch is first rejection to second send, including double rejection unless filtered.',
                       'POK-only refusal is not exercised by a first STC success. No inference on upstream retry permissions from CSV alone.'])


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('results', type=Path)
    print(json.dumps(compute(parser.parse_args().results), ensure_ascii=False, indent=2))

