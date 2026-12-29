"""Reconcile closed capacity runs. Run this file with a result directory for offline verification."""
import csv
import gzip
import json
import re
import sys
from collections import Counter, defaultdict, namedtuple
from decimal import Decimal
from hashlib import sha256
from pathlib import Path

MEDIA = Path(__file__).resolve().parents[1] / '.run/cp/next/work/media.json'
# Native units per video / requested second. These are the fixed lab contracts,
# independent of the amounts quoted by Relay and the simulator.
PER_VIDEO = {'SEEDANCE_26_V3': 55, 'WAN_HAPPYWAN_45_PRIME': 40,
             'KOKO-seedance-2.6': 60, 'KOKO-seedance-2.5-full': 53,
             'KOKO-happywan-FLQZ-720p': 55}
PER_SECOND = {'SEEDANCE_26_SECONDS': Decimal('3.5'), 'SEEDANCE_25_PER_SECOND': Decimal('3.96'),
              'WAN_HAPPYWAN_SECONDS': Decimal('2')}
Receipt = namedtuple('Receipt', 'upstream_id pool model amount quote_mu polls scenario state video_sha256')


def require(ok, reason):
    if not ok:
        raise ValueError(reason)


def token(value):
    # Same join key as cap_evidence.py. No request, private ID or API key is exported.
    return sha256(value.encode()).hexdigest()[:24]


def unique(items):
    out = dict(items)
    require(len(out) == len(items), 'duplicate JSON key')
    return out


def read(path):
    return json.loads(path.read_bytes(), object_pairs_hook=unique)


def snapshot(path, star):
    # Check the original Go JSON bytes, including exact decimal spelling.
    prefix = b'{"Version":1,"Record":' if star else b'{"Data":'
    limit = 8192 if star else 32 << 20
    require(path.is_file() and not path.is_symlink() and path.stat().st_size <= limit, 'invalid receipt file')
    raw = path.read_bytes()
    payload, sep, checksum = raw.partition(b',"Checksum":"')
    require(sep and payload.startswith(prefix), 'unexpected snapshot format')
    body = payload[len(prefix):]
    require(checksum == sha256(body).hexdigest().encode() + b'"}', 'bad snapshot checksum')
    return json.loads(body, object_pairs_hook=unique, parse_float=Decimal)


def receipts(state, sample, pending):
    def match(ident, model, amount, polls, scenario, outcome, star, record):
        require(ident in pending, 'orphan or duplicate upstream receipt')
        submit_ref, wire, pool, currency, native, cap = pending.pop(ident)
        if star:
            key_hash = bytes.fromhex(record['AccountHash'])
            expected = 'local_' + sha256(key_hash + submit_ref.encode()).hexdigest()[:32]
            require(len(key_hash) == 32 and expected == ident and record['WireHash'] == wire,
                    'StarCreate request binding mismatch')
        require(currency == ('HAPPY_BEANS' if star else 'KOKO_POINTS') and amount == native,
                'receipt differs from native quote')
        require(model in PER_VIDEO or model in PER_SECOND, 'unknown model')
        require(star != model.startswith('KOKO-') and scenario in ('', '429', 'fail', 'refund', '202',
                                                                  'timeout', 'running', 'noinvoice'),
                'unexpected simulator or scenario')
        require(polls > int(scenario == '429'), 'unfinished poll')
        return Receipt(token(ident), token(pool), model, amount, cap, polls, scenario or 'default', outcome, sample)

    for path in state.glob('station-*/receipts/local_*.json'):
        r = snapshot(path, True)
        require(r['ID'] == path.stem and r['Media'] == 'video' and r['Count'] == 1 and r['SampleHash'] == sample,
                'StarCreate fixture mismatch')
        ready = r.get('ReadyAt', 0)
        steps = r['Polls'] - int(r['Scenario'] == '429')
        require((ready > 0 and r.get('SeenAt', 0) >= ready) or (ready == 0 and steps >= 2),
                'unfinished StarCreate task')
        outcome = 'failed' if r['Scenario'] in ('fail', 'refund') else 'succeeded'
        yield match(r['ID'], r['Model'], r['Beans'], r['Polls'], r['Scenario'], outcome, True, r)

    for path in state.glob('station-*/pokoo-receipts/*.json'):
        data = snapshot(path, False)
        require(data['Version'] == 1 and data['VideoHash'] == sample and data['CredentialHash'] == path.name,
                'Pokoo fixture mismatch')
        require(data['Submits'] >= len(data['Tasks']), 'Pokoo submit count')
        for ident, r in data['Tasks'].items():
            require(ident == r['id'] and r['media'] == 'video' and r['references'] == 0, 'Pokoo task identity')
            times = r['poll_ms']
            require(times and len(times) == r['polls'] and times[-1] >= r.get('ready_ms', 0),
                    'unfinished Pokoo task')
            failed = r['scenario'] == 'fail'
            require(r['state'] == ('failed' if failed else 'completed'), 'Pokoo terminal state')
            yield match(ident, r['model'], r['points'], r['polls'], r['scenario'],
                        'failed' if failed else 'succeeded', False, r)
    require(not pending, 'missing upstream receipts')


def database(c):
    with c.cursor() as cur:
        cur.execute("""select count(*), count(*) filter(where closed_at is null) from exception_cases""")
        cases, opened = cur.fetchone()
        require(not opened, 'open exception cases')
        cur.execute("""select p.id::text,p.approved_mu,p.held_mu,p.spent_mu,
                         coalesce(sum(f.net_mu),0)::bigint,count(*) filter(where f.state='open')
                       from funding_pools p left join funding_holds f on p.id=f.pool_id group by p.id""")
        pools = {token(pool): dict(approved_mu=budget, held_mu=held, spent_mu=spent, net_mu=net,
                                  open_holds=n, remaining_mu=budget-held-spent)
                 for pool, budget, held, spent, net, n in cur}
        # Only the original, immutable dispatch facts are needed. Do not open
        # private station configurations or retain credentials in the extract.
        cur.execute("""select a.upstream_id,a.submit_ref::text,pr.wire_digest,f.pool_id::text,
                              q.detail->>'currency',(q.detail->>'amount')::numeric,q.cap_mu
                       from attempts a join provider_requests pr on pr.attempt_id=a.id
                       join funding_holds f on f.attempt_id=a.id and f.account_id=a.account_id
                       join native_quotes q on q.attempt_id=a.id and q.account_id=a.account_id
                       where a.upstream_id is not null and a.sent_at is not null""")
        pending = {}
        for row in cur:
            require(row[0] not in pending, 'duplicate upstream assignment')
            pending[row[0]] = row[1:]
    return pending, dict(pools=pools, exceptions=cases, open_exceptions=opened)


def compute(folder, facts):
    audit = read(folder / 'audit.json')
    proof = read(folder / 'receipts.json')
    sample, size = facts['sha256'], facts['bytes']
    require(re.fullmatch('[a-f0-9]{64}', sample) and size > 0, 'invalid media manifest')
    require(facts['open_exceptions'] == sum(r['open'] for r in audit['exception_cases']) == 0
            and facts['exceptions'] == sum(r['n'] for r in audit['exception_cases']), 'unclosed exception')
    rows = {}
    with gzip.open(folder / 'supplier.csv.gz', 'rt', newline='') as f:
        reader = csv.reader(f)
        require(tuple(next(reader)) == Receipt._fields, 'supplier CSV schema')
        for values in reader:
            item = Receipt(*values)
            require(item.upstream_id not in rows, 'duplicate receipt')
            rows[item.upstream_id] = item

    pools, providers, scenarios = Counter(), defaultdict(Counter), Counter()
    with gzip.open(folder / 'orders.csv.gz', 'rt', newline='') as f:
        for row in csv.DictReader(f):
            ident = row['upstream_id']
            if not ident:
                require(int(row['purchase_mu'] or 0) == 0, 'spend without upstream receipt')
                continue
            require(ident in rows, 'missing or repeated receipt')
            item = rows.pop(ident)
            require(item.video_sha256 == sample and item.pool in facts['pools'], 'wrong media or pool')
            require((item.model, item.polls, item.scenario, item.state) ==
                    (row['upstream_model'], row['polls'], row['scenario'], row['state']), 'receipt/order mismatch')
            pokoo = item.model.startswith('KOKO-')
            require(row['station'].startswith('POK-' if pokoo else 'STC-'), 'wrong station')
            amount = (PER_VIDEO[item.model] if item.model in PER_VIDEO
                      else PER_SECOND[item.model] * int(row['seconds']))
            gross = amount * (100_000 if pokoo else 10_000)
            require(amount == Decimal(item.amount) and gross == int(item.quote_mu), 'native tariff mismatch')
            require(item.state in ('succeeded', 'failed'), 'unfinished upstream task')
            net = int(gross) if item.state == 'succeeded' else 0
            require(net == int(row['purchase_mu']) == int(row['purchase_journal_mu']) == int(row['invoice_mu']),
                    'upstream purchase mismatch')
            pools[item.pool] += net
            scenarios[item.scenario] += 1
            providers['pokoo' if pokoo else 'starcreate'].update(
                generated=1, succeeded=int(item.state == 'succeeded'), purchase_mu=net, polls=int(item.polls))
    require(not rows and not any(proof[k] for k in ('orphan', 'missing', 'duplicates')), 'orphan receipts')
    require(scenarios == proof['scenarios'] and sum(scenarios.values()) == proof['remote'] == proof['attached']
            and sum(v['polls'] for v in providers.values()) == proof['polls'], 'simulator totals mismatch')
    for pool, p in facts['pools'].items():
        require(p['open_holds'] == p['held_mu'] == 0 and pools[pool] == p['net_mu'] == p['spent_mu']
                and p['approved_mu'] - p['spent_mu'] == p['remaining_mu'] >= 0, 'funding pool drift')
    require(sum(pools.values()) == audit['supplier_spend_mu'] == audit['purchase_mu'], 'supplier total drift')
    if (folder / 's3.json').is_file():
        s3 = read(folder / 's3.json')
        require((sample, size, audit['delivered']) == (s3['sha256'], s3['bytes'], s3['delivered'])
                and s3['verified_bytes'] == size * audit['delivered'], 'S3 media proof mismatch')
    return dict(**facts, providers=dict(providers), generated=proof['remote'], purchase_mu=sum(pools.values()))


def audit(c, folder, state):
    """Call after cap_audit.audit and cap_evidence.evidence on the drained lab or its archive."""
    folder, state = Path(folder), Path(state)
    media = read(MEDIA)
    pending, facts = database(c)
    facts.update(sha256=media['sha256'], bytes=int(media['format']['size']))
    out = folder / 'supplier.csv.gz'
    tmp = out.with_suffix('.part')
    with gzip.open(tmp, 'wt', newline='') as f:
        writer = csv.writer(f)
        writer.writerow(Receipt._fields)
        writer.writerows(receipts(state, facts['sha256'], pending))
    tmp.replace(out)
    report = compute(folder, facts)
    tmp = folder / 'supplier.json.part'
    tmp.write_text(json.dumps(report, indent=1, sort_keys=True) + '\n')
    tmp.replace(folder / 'supplier.json')
    return report


def verify(folder):
    """Recalculate the redacted ledger offline, without private fixtures or a database."""
    folder = Path(folder)
    saved = read(folder / 'supplier.json')
    facts = {k: saved[k] for k in ('sha256', 'bytes', 'exceptions', 'open_exceptions', 'pools')}
    require(compute(folder, facts) == saved, 'supplier summary mismatch')
    return saved


if __name__ == '__main__':
    for arg in sys.argv[1:]:
        print(arg, verify(arg)['providers'])
