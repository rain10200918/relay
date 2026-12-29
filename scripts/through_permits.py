"""Offline polling proof for an archived, drained Relay simulator run."""
import argparse
import csv
import gzip
import json
import re
from collections import Counter
from dataclasses import dataclass
from datetime import datetime, timezone
from hashlib import sha256
from pathlib import Path

import cap_limits


EPOCH = datetime(1970, 1, 1, tzinfo=timezone.utc)
TOKEN = re.compile('[0-9a-f]{20}')
# Both isolated simulators return Retry-After: 2 on their first 429.
RETRY_US = 2_000_000


def micros(value):
    delta = datetime.fromisoformat(value) - EPOCH
    return (delta.days * 86400 + delta.seconds) * 1_000_000 + delta.microseconds


@dataclass(slots=True)
class Attempt:
    station: str
    credential: str
    sent: int
    finished: int
    polls: int
    limited: bool
    permits: int = 0
    last: int = 0


def verify(folder):
    """Check permit windows and per-attempt coverage, without credentials, services or raw AOF."""
    folder = Path(folder)
    errors, warnings = Counter(), []
    windows = cap_limits.verify(folder)
    if windows != json.loads((folder / 'limits.json').read_bytes()):
        errors['window_summary_mismatch'] += 1
    if windows['violations']:
        errors['permit_window_violations'] += windows['violations']

    attempts = {}
    with gzip.open(folder / 'orders.csv.gz', 'rt', newline='') as f:
        for row in csv.DictReader(f):
            if not row['upstream_id']:
                # A rejected or unsubmitted attempt must have neither a
                # durable poll nor a Redis permit attached to its attempt ID.
                if int(row['polls'] or 0):
                    errors['polls_without_upstream'] += 1
                continue
            if not all(row[k] for k in ('attempt', 'sent_at', 'finished_at', 'credential', 'station')):
                errors['missing_attempt_identity'] += 1
                continue
            task = sha256(row['attempt'].encode()).hexdigest()[:20]
            if task in attempts:
                errors['duplicate_attempt'] += 1
                continue
            attempts[task] = Attempt(row['station'], row['credential'], micros(row['sent_at']),
                                     micros(row['finished_at']), int(row['polls'] or 0),
                                     row['scenario'] == '429')

    # Only a pseudonymous bijection can be proved from these public exports.
    # A station owns one account in the fixture. Its two Keys may share a
    # scope, but neither a Key nor an attempt may change identity mid-run.
    stations, scopes, credentials, keys = {}, {}, {}, {}
    gap_min = retry_min = None
    with gzip.open(folder / 'permits.csv.gz', 'rt', newline='') as f:
        for row in csv.DictReader(f):
            scope, key, task = (row[k] for k in ('scope', 'key', 'task'))
            if not all(TOKEN.fullmatch(v) for v in (scope, key, task)):
                errors['invalid_permit_id'] += 1
                continue
            a = attempts.get(task)
            if a is None:
                errors['unmatched_permit'] += 1
                continue
            if (stations.setdefault(a.station, scope) != scope or
                    scopes.setdefault(scope, a.station) != a.station):
                errors['account_binding_mismatch'] += 1
            alias = (a.station, a.credential)
            if (credentials.setdefault(alias, key) != key or keys.setdefault(key, alias) != alias):
                errors['key_binding_mismatch'] += 1
            stamp = int(row['us'])
            if not a.sent <= stamp <= a.finished:
                errors['permit_outside_attempt'] += 1
            if a.permits:
                gap = stamp - a.last
                gap_min = gap if gap_min is None else min(gap_min, gap)
                if gap < 5_000_000:
                    errors['same_attempt_under_5s'] += 1
                if a.limited:
                    # A spent permit need not produce a durable observation.
                    # Check every adjacent pair, not just the first pair.
                    retry_min = gap if retry_min is None else min(retry_min, gap)
                    if gap < RETRY_US:
                        errors['retry_429_under_2s'] += 1
            a.permits += 1
            a.last = stamp

    polls = limited = extra = extra_attempts = missing = 0
    for a in attempts.values():
        polls += a.polls
        if a.polls <= 0:
            errors['missing_poll_receipt'] += 1
        if a.limited:
            limited += 1
            if min(a.polls, a.permits) < 2:
                errors['no_retry_after_429'] += 1
        # Check the positive and negative sides separately. Surplus permits
        # for one task must never cover missing permits on another.
        missing += max(0, a.polls - a.permits)
        extra += max(0, a.permits - a.polls)
        extra_attempts += a.permits > a.polls
    if missing:
        errors['polls_without_permits'] += missing
    if extra:
        warnings.append('permits_without_receipt_increment')
    receipts = json.loads((folder / 'receipts.json').read_bytes())
    audit = json.loads((folder / 'audit.json').read_bytes())
    if (polls != receipts['polls'] or len(attempts) != receipts['remote'] or
            len(attempts) != receipts['attached'] or limited != receipts['scenarios'].get('429', 0)):
        errors['receipt_totals_mismatch'] += 1
    if len(scopes) > audit['counts']['used_accounts'] or len(keys) > audit['counts']['used_keys']:
        errors['unexpected_permit_population'] += 1
    cooldown = json.loads((folder / 'cooldown.json').read_bytes())
    if (limited != audit['throttled'] or limited != sum(r['n'] for r in cooldown) or
            any(r['min_s'] is None or r['min_s'] < RETRY_US / 1e6 for r in cooldown)):
        errors['recorded_cooldown_mismatch'] += 1
    return dict(flags=sorted(errors), errors=dict(errors), warnings=warnings,
                attempts=len(attempts), scopes=len(scopes), keys=len(keys),
                permits=windows['rows'], polls=polls, missing_permits=missing,
                extra_permits=extra, extra_attempts=extra_attempts,
                min_attempt_gap_s=None if gap_min is None else gap_min / 1e6,
                limited_attempts=limited, retry_after_s=RETRY_US / 1e6,
                min_limited_permit_gap_s=None if retry_min is None else retry_min / 1e6,
                windows=windows)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('folders', type=Path, nargs='+')
    failed = False
    for path in parser.parse_args().folders:
        result = verify(path)
        print(json.dumps(dict(run=path.name, **result)))
        failed |= bool(result['flags'])
    raise SystemExit(int(failed))
