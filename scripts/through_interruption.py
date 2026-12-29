"""Offline acceptance of the interrupted cpu50 fixture, excluded from throughput and soak."""
import argparse
import csv
import gzip
import json
from hashlib import sha256
from pathlib import Path
from uuid import UUID

import cap_ambiguity
import cap_recompute
import through_audit

read = through_audit.read
require = through_audit.require
stamp = cap_recompute.stamp


def object_id(attempt, digest):
    """store.go uses google/uuid.NewHash(SHA256, attempt, raw media digest, 8)."""
    value = bytearray(sha256(UUID(attempt).bytes + digest).digest()[:16])
    value[6] = (value[6] & 0x0f) | 0x80
    value[8] = (value[8] & 0x3f) | 0x80
    return str(UUID(bytes=bytes(value)))


def http_evidence(folder):
    require(read(folder / 'interruption.json')['stage'] == 'r1', 'different interruption stage')
    driver = cap_recompute.loader('capramp')
    for stage in ('prime', 'r1'):
        path = folder / stage / 'http'
        require(driver.check(path)['passed'], 'HTTP totals or offered clock mismatch')
        summary = read(path / 'summary.json')
        require(summary['interrupted'] == (stage == 'r1'), 'unexpected stage completion')
    require(summary['elapsed_s'] < summary['duration_s'] and summary['create']['unprocessed'] > 0,
            'expected a partial stage')

    # The aggregate error histogram alone cannot distinguish a lost 202 from
    # a request which never committed. Recover every zero-based sequence.
    uncertain = {}
    with (folder / 'r1/http/events.csv').open(newline='') as f:
        for event in csv.DictReader(f):
            if event['op'] != 'create' or event['code'] == '202':
                continue
            seq = int(event['seq'])
            require(event['code'] == '0' and int(event['start_us']) >= 0 and
                    seq == int(event['tenant']) and seq not in uncertain, 'invalid ambiguous request')
            uncertain[seq] = event['error']
    require(uncertain == {i: 'timeout' if i < 38 else 'transport' for i in range(20, 47)},
            'unexpected uncertainty sequence')
    matched = cap_ambiguity.verify(folder)
    require(matched == read(folder / 'ambiguity.json'), 'ambiguous commit evidence mismatch')
    require((matched['received'], matched['ambiguous'], matched['committed'], matched['uncommitted'])
            == (21, 27, 1, 26), 'unexpected HTTP accounting')
    require(matched['confirmed'] == [dict(tenant='T30', client='cpu50-r1-29', status='failed')]
            and matched['ambiguous_paid_mu'] == 0 and matched['ambiguous_released_mu'] == 7_500_000,
            'lost response did not reconcile')
    return dict(**matched, timeout_seq=sorted(i for i in uncertain if uncertain[i] == 'timeout'),
                transport_seq=sorted(i for i in uncertain if uncertain[i] == 'transport'),
                unprocessed_creates=summary['create']['unprocessed'])


def recovery_times(folder):
    before = read(folder / 'before-restart.json')
    stats = before['stats']
    require((stats['orders'], stats['outstanding'], stats['queued'], stats['inflight'], stats['sent'])
            == (22, 22, 2, 20, 21), 'unexpected pre-restart state')
    resumed = [json.loads(line) for line in (folder / 'resume.jsonl').read_text().splitlines()]
    previous = before['at']
    for sample in resumed:
        require(sample['at'] > previous and sample['orders'] == 22 and sample['sent'] == 21
                and not sample['delivered'], 'unexpected recovery or new dispatch')
        previous = sample['at']
    require(resumed and resumed[-1]['unsuccessful'] == 22 and not any(
        resumed[-1][k] for k in ('outstanding', 'queued', 'inflight', 'transferring', 'outbox')),
        'recovery did not drain')
    return before['at'], previous


def inventory(folder, supplier, media):
    s3 = read(folder / 's3.json')
    size = int(media['format']['size'])
    digest = bytes.fromhex(media['sha256'])
    require(len(digest) == 32 and size == supplier['bytes'] and media['sha256'] == supplier['sha256'],
            'media and supplier evidence differ')
    require(s3['delivered'] == s3['verified_bytes'] == s3['reaped'] == 0,
            'unpublished objects counted as delivery')
    before, drained = recovery_times(folder)
    expected, attempts, charged = {}, set(), set()
    with gzip.open(folder / 'orders.csv.gz', 'rt', newline='') as f:
        for row in csv.DictReader(f):
            # db/04_billing.sql installs a one-hour task deadline. The fixture
            # exports created_at and completion times, not an S3 write timestamp.
            deadline = stamp(row['created_at']) + 3600
            require(deadline < before < stamp(row['terminal_at']) <= drained, 'wrong expiry chronology')
            require(row['status'] == 'failed' and int(row['held_mu']) == int(row['released_mu']) == 7_500_000
                    and int(row['captures']) == int(row['charged_mu']) == 0 and int(row['releases']) == 1,
                    'customer hold was not released in full')
            if row['attempt']:
                require(row['attempt'] not in attempts, 'duplicate attempt')
                attempts.add(row['attempt'])
            if row['state'] != 'succeeded':
                require(not row['upstream_id'] and not int(row['tries'] or 0) and
                        not int(row['purchase_mu'] or 0), 'unaccepted attempt has transfer or spend')
                continue
            require(row['upstream_id'] and int(row['purchase_mu']) > 0 and row['tries'] in ('0', '1')
                    and stamp(row['sent_at']) < deadline < before < stamp(row['finished_at']) <= stamp(row['terminal_at']),
                    'invalid accepted attempt')
            charged.add(row['client'])
            if row['tries'] == '1':
                expected[object_id(row['attempt'], digest)] = row['client']
    require((len(attempts), len(charged), len(expected)) == (21, 20, 10), 'dispatch counts mismatch')
    # This checks the saved LIST IDs and lengths. It cannot assert a new GET
    # or content hash verification of the ten expired, undelivered copies.
    objects = s3['objects_left']
    require(len(objects) == len(expected) and {obj['id'] for obj in objects} == expected.keys()
            and all(obj['size'] == size for obj in objects), 'unexpected, missing, duplicate or wrong-size copy')
    return dict(matched=len(expected), bytes=len(expected) * size, delivered=0,
                clients=sorted(expected.values(), key=lambda name: int(name.rsplit('-', 1)[1])))


def verify(folder):
    if not __debug__:
        raise RuntimeError('run without -O so the shared verifiers enforce their assertions')
    folder = Path(folder)
    require(folder.name == 'cpu50', 'expected the cpu50 interruption export')
    run = read(folder / 'run.json')
    ambiguity = http_evidence(folder)
    ledger = cap_recompute.bill(folder, cap_recompute.loader('fleetreplay').TARIFF)
    require(ledger['orders'] == ledger['failed'] == 22 and ledger['charged_mu'] == 0
            and ledger['authorized_mu'] == ledger['released_mu'] == 165_000_000,
            'customer ledger mismatch')
    supplier = through_audit.verify(folder)
    require(supplier['generated'] == 20 and ledger['attempts'] == 21 and ledger['rejected'] == 1
            and ledger['purchase_mu'] == supplier['purchase_mu'] == 15_975_000, 'supplier spend mismatch')
    pools = supplier['pools']
    counts = read(folder / 'audit.json')['counts']
    require(len(pools) == counts['accounts'] == run['accounts'] == 50 and counts['credentials'] == run['keys'] == 99,
            'incomplete account inventory')
    used = sum(p['spent_mu'] > 0 for p in pools.values())
    require(used == counts['used_accounts'] == 11, 'unexpected funded pool count')
    storage = inventory(folder, supplier, run['media'])
    return dict(interrupted=True, excluded_from_capacity=True, **ledger, delivered=0,
                generated=supplier['generated'], providers=supplier['providers'], pools=len(pools),
                spent_pools=used, ambiguity=ambiguity, s3=storage)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('folder', type=Path)
    print(json.dumps(verify(parser.parse_args().folder), indent=2))
