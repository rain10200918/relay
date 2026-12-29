"""Offline six-hour audit, after through_recompute has verified CSV sequences and money.

The offer clock owns planned/missed counts. Releases and their eventual HTTP
results belong to the actual start window. A release after 6 h contributes
only to totals and its planned window's post_window_sent, never to in-window
throughput. Crossing an internal boundary is reported separately.
"""
import csv
import gzip
import json
import math
import re
import shlex
from collections import Counter
from datetime import datetime
from itertools import groupby
from pathlib import Path


SPAN, STEP = 21600, 900
US = 1_000_000
OPS = ('create', 'query')
FIELDS = ('planned scheduled sent_for_plan missed sent http_2xx ok timeouts late_100ms '
          'cross_in cross_out post_window_sent post_window_replies max_lag_ms').split()


def _open(path):
    if path.is_file():
        return path.open('rt', encoding='utf8', newline='')
    return gzip.open(str(path) + '.gz', 'rt', encoding='utf8', newline='')


def _read(path):
    with _open(path) as f:
        return json.load(f)


def _plan(end, rate):
    # Same half-open boundary as capramp, including fractional rates.
    n = math.ceil(end * rate)
    if n and (n - 1) * 1e9 / rate >= end * 1e9:
        return n - 1
    return n + int(n * 1e9 / rate < end * 1e9)


def _events(http, rates, windows, summary, checks, warnings):
    for w in windows:
        for op, rate in rates.items():
            w[op] = dict.fromkeys(FIELDS, 0)
            w[op]['planned'] = _plan(w['start'] + STEP, rate) - _plan(w['start'], rate)
    outside = {op: dict.fromkeys(FIELDS, 0) for op in OPS}
    checks['valid_release_times'] = True
    with _open(http / 'events.csv') as f:
        for row in csv.DictReader(f):
            op = row['op']
            due, start = int(row['due_us']), int(row['start_us'])
            if op not in OPS or not 0 <= due < SPAN * US:
                checks['valid_release_times'] = False
                continue
            offer = windows[due // (STEP * US)][op]
            offer['scheduled'] += 1
            if start < 0:
                continue
            offer['sent_for_plan'] += 1
            if start >= SPAN * US:
                offer['post_window_sent'] += 1
                actual = outside[op]
            else:
                actual = windows[start // (STEP * US)][op]
                if actual is not offer:
                    offer['cross_out'] += 1
                    actual['cross_in'] += 1
            lag, end = start - due, int(row['end_us'])
            if lag < 0 or lag > summary['max_lag_us'] or end < start:
                checks['valid_release_times'] = False
            actual['sent'] += 1
            actual['http_2xx'] += 200 <= int(row['code']) < 300
            actual['ok'] += not row['error']
            actual['timeouts'] += row['error'] == 'timeout'
            actual['late_100ms'] += lag > 100000
            actual['max_lag_ms'] = max(actual['max_lag_ms'], lag / 1000)
            actual['post_window_replies'] += start < SPAN * US < end
    totals = {}
    for op in OPS:
        parts = [w[op] for w in windows]
        for x in parts:
            x['missed'] = x['planned'] - x['sent_for_plan']
        t = totals[op] = {k: (max if k == 'max_lag_ms' else sum)(x[k] for x in parts + [outside[op]])
                          for k in FIELDS}
        t['in_window_sent'] = t['sent'] - t['post_window_sent']
        t['in_window_http_2xx'] = t['http_2xx'] - outside[op]['http_2xx']
        t['in_window_ok'] = t['ok'] - outside[op]['ok']
        checks[op + '_summary_matches'] = all(t[k] == summary[op][k] for k in
            ('planned', 'scheduled', 'sent', 'missed', 'ok', 'late_100ms', 'post_window_sent'))
        checks[op + '_all_windows_active'] = all(x['sent'] > 0 for x in parts)
        checks[op + '_no_missed'] = all(x['planned'] == x['scheduled'] == x['sent_for_plan'] for x in parts)
        checks[op + '_all_2xx'] = t['sent'] == t['http_2xx'] > 0
        checks[op + '_valid_replies'] = t['ok'] == t['sent'] > 0
        checks[op + '_no_timeouts'] = not t['timeouts']
        checks[op + '_no_post_window_sent'] = not t['post_window_sent']
        if t['late_100ms']:
            warnings.append(op + '_late_100ms')
        if t['cross_out']:
            warnings.append(op + '_internal_boundary')
    return totals


def _samples(name, path, start, windows, checks, warnings):
    # Host samples nominally every 15 s, service snapshots every 6 s.
    # Surface gaps above three periods, including both ends of each window.
    gap_limit = 45 if name == 'host' else 18
    for w in windows:
        w[name] = dict(count=0, usable=0, max_gap_s=0, last=w['start'])
    previous, max_gap, issues = 0, 0, Counter()
    low = high = None
    clocks = 0
    with _open(path) as f:
        for line in f:
            if not line.strip():
                continue
            row = json.loads(line)
            at = row['at'] - start
            if not 0 <= at < SPAN:
                continue
            if at < previous:
                issues['backwards'] += 1
            max_gap = max(max_gap, at - previous)
            previous = at
            p = windows[int(at // STEP)][name]
            p['count'] += 1
            p['max_gap_s'] = max(p['max_gap_s'], at - p['last'])
            p['last'] = at
            if name == 'host':
                if 'monotonic' in row:
                    offset = row['at'] - row['monotonic']
                    low = min(low, offset) if clocks else offset
                    high = max(high, offset) if clocks else offset
                    clocks += 1
                p['usable'] += not row.get('skipped') and 'load' in row and 'swap_mib' in row
            else:
                p['usable'] += ('outstanding' in row and 'redis_ms' in row and
                                all(row.get('ps', {}).get(role, {}).get('n') == n
                                    for role, n in [('api', 2), ('worker', 1), ('transfer', 1), ('admin', 1)]))
            issues.update(k for k, v in row.items() if v is True and
                          (k == 'skipped' or k.endswith(('_error', '_no_cgroup', '_unavailable'))))
    parts = [w[name] for w in windows]
    for w, p in zip(windows, parts):
        p['max_gap_s'] = round(max(p['max_gap_s'], w['start'] + STEP - p.pop('last')), 6)
    # Also detect a single long hole straddling a window boundary.
    max_gap = round(max(max_gap, SPAN - previous), 6)
    checks[name + '_coverage'] = all(p['usable'] for p in parts) and max_gap <= gap_limit
    checks[name + '_ordered'] = not issues['backwards']
    if issues or any(p['usable'] < p['count'] for p in parts):
        warnings.append(name + '_partial_samples')
    drift = high - low if clocks >= 2 else None
    if name == 'host':
        checks['host_monotonic_recorded'] = clocks == sum(p['count'] for p in parts) and clocks >= 2
        checks['host_clock_stable'] = drift is not None and drift <= 2
    return dict(count=sum(p['count'] for p in parts), usable=sum(p['usable'] for p in parts),
                max_gap_s=max_gap, gap_limit_s=gap_limit, issues=dict(issues),
                monotonic_samples=clocks, clock_offset_range_s=drift)


def _failover(folder, prefix, checks):
    # The extract is ordered by task then attempt number. Ignore the prime.
    result = dict(orders=0, switches=0, stc_to_pok=0, pok_to_stc=0, bypassed=0,
                  both_rejected=0, unsafe_retries=0, missed_switches=0, wrong_outcomes=0)
    tenants, stations, keys = set(), set(), set()
    with _open(folder / 'orders.csv') as f:
        for client, group in groupby(csv.DictReader(f), key=lambda r: r['client']):
            if not client.startswith(prefix + '-'):
                continue
            rows = [r for r in group if r['sent_at']]
            if not rows:
                result['wrong_outcomes'] += 1
                continue
            first, last = rows[0], rows[-1]
            tenants.add(first['tenant'])
            for r in rows:
                stations.add(r['station'])
                keys.add((r['station'], r['credential']))
            pos = int(client.rsplit('-', 1)[1]) % 211
            result['orders'] += 1
            ok = last['status'] == 'succeeded'
            result['wrong_outcomes'] += ok != (pos not in (22, 28))
            source, target = first['station'][:3], last['station'][:3]
            safe = (first['state'] == 'rejected' and not first['upstream_id']
                    and int(first['purchase_mu'] or 0) == 0)
            if len(rows) > 2 or len(rows) == 2 and not safe:
                result['unsafe_retries'] += 1
            if pos == 28:
                result['both_rejected'] += safe and last['state'] == 'rejected' and len(rows) == 2
            elif pos in (9, 15):
                expected = 'STC' if pos == 9 else 'POK'
                if source != expected:
                    result['bypassed'] += 1
                elif safe and ok and len(rows) == 2 and {source, target} == {'STC', 'POK'}:
                    result['switches'] += 1
                    result['stc_to_pok' if pos == 9 else 'pok_to_stc'] += 1
                else:
                    result['missed_switches'] += 1
    checks['cross_provider_switches'] = result['switches'] > 0
    checks['no_missed_switches'] = result['missed_switches'] == 0
    checks['no_unsafe_retries'] = result['unsafe_retries'] == 0
    checks['correct_outcomes'] = result['wrong_outcomes'] == 0
    return dict(result, tenants=len(tenants), stations=len(stations), keys=len(keys))


def verify(folder: Path, reference: Path, rate: float) -> dict:
    """Check the exact long profile against the final 100-account stage."""
    folder, reference = Path(folder), Path(reference)
    stage = folder / 'full'
    checks, warnings, errors = {}, [], {}
    windows = [dict(start=i, end=i + STEP) for i in range(0, SPAN, STEP)]
    result = dict(windows=windows, checks=checks, warnings=warnings, errors=errors,
                  samples={}, totals={}, failover={}, clock={})
    section = 'manifest'
    try:
        if not math.isfinite(rate) or not 0 < rate <= 20000:
            raise ValueError('invalid create rate')
        run, base = (_read(d / 'run.json') for d in (folder, reference))
        phase, final = (_read(stage / n) for n in ('phase.json', 'final.json'))
        summary = _read(stage / 'http/summary.json')
        checks['same_binaries'] = (run['binaries'] == base['binaries']
            and set('api admin worker transfer starcreate balancer capramp capmq caps3'.split()) <= run['binaries'].keys()
            and all(re.fullmatch('[0-9a-f]{64}', v) for v in run['binaries'].values()))
        checks['same_media'] = run['media']['sha256'] == base['media']['sha256']
        checks['same_topology'] = (run['boot'] == base['boot'] ==
            '--accounts 99 --mixed --tenants 1000 --workers 1 --transfer 1 --admin 1 --api 2 --wall --tenant-limit 128'
            and run['accounts'] == base['accounts'] == 100 and run['keys'] == base['keys'] == 199)
        args = shlex.split(phase['args'])
        checks['profile'] = (run['steps'] == [['full', rate, SPAN, -1, 'sparse']]
            and run['seed'] == base['seed'] == 311 and phase['apis'] == 2 and args[0] == '-create'
            and float(args[1]) == rate and args[2:] == shlex.split(
                '-duration 21600s -wall -1 -query 25 -active -limit 6000 -faults sparse -max-lag 10s -workers 384 -query-burst 3'))
        params = dict(active_only_preferred=True, api_count=2, workers=384, query_burst=3, order_limit=6000,
                      wall=-1, seed=311, heavy_pct=0, seconds=15, tenants=1000, model='seedance-2.6',
                      faults='sparse', timing_version=2, max_lag_us=10000000, pacing='bounded',
                      prefix=folder.name + '-full', known_before=1, max_creates=0)
        rates = dict(create=rate, query=25)
        checks['actual_parameters'] = (all(summary[k] == v for k, v in params.items())
            and all(summary[k]['target_qps'] == v for k, v in rates.items()))
        start = datetime.fromisoformat(summary['start'].replace('Z', '+00:00')).timestamp()
        wall = final['ended_at'] - phase['started_at']
        delta = wall - final['elapsed']
        result['clock'] = dict(start=start, end=start + SPAN, driver_elapsed_s=summary['elapsed_s'],
            phase_wall_s=wall, phase_monotonic_s=final['elapsed'], wall_minus_monotonic_s=delta,
            tolerance_s=2, phase_includes_drain=True)
        checks['six_hours'] = (not summary['interrupted'] and summary['duration_s'] == SPAN
            and final['elapsed'] >= summary['elapsed_s'] >= SPAN and phase['started_at'] <= start
            and final['ended_at'] >= start + SPAN - 2)
        checks['wall_clock_stable'] = abs(delta) <= 2
        checks['drained'] = final['stats']['outstanding'] == 0
        section = 'events'
        result['totals'] = _events(stage / 'http', rates, windows, summary, checks, warnings)
        section = 'failover'
        result['failover'] = _failover(folder, summary['prefix'], checks)
        checks['all_creates_accounted'] = result['failover']['orders'] == result['totals']['create']['planned']
    except (OSError, EOFError, ValueError, TypeError, KeyError, IndexError, csv.Error) as exc:
        errors[section] = str(exc)
        checks[section + '_evidence'] = False
    if result['clock']:
        for section, path in [('host', folder / 'host.jsonl'), ('resources', stage / 'resources.jsonl')]:
            try:
                result['samples'][section] = _samples(section, path, start, windows, checks, warnings)
            except (OSError, EOFError, ValueError, TypeError, KeyError) as exc:
                errors[section] = str(exc)
                checks[section + '_evidence'] = False
    result['flags'] = [name for name, valid in checks.items() if not valid]
    return result
