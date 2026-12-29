"""Audit the mixed-provider run against both simulators, durable permits and ledgers."""
import asyncio
from collections import Counter, defaultdict
from decimal import Decimal
import hashlib
import json
import re

import multi_cluster as cluster
import multi_verify as audit
from unified_run import A, B, COUNT, MU_SEC, wall_seconds, POK, STC, VIDEOS, describe, expected, idem, item, sql

# Independent 720p fixtures. Integer micro-CNY per clip or per requested second.
# No calling the platform's preview/settlement functions to derive expected costs.
RATES = {
    'SEEDANCE_26_V3':          (STC, VIDEOS[0], 550_000, False),
    'SEEDANCE_26_SECONDS':     (STC, VIDEOS[0],  35_000, True),
    'SEEDANCE_25_PER_SECOND':  (STC, VIDEOS[1],  39_600, True),
    'WAN_HAPPYWAN_45_PRIME':   (STC, VIDEOS[2], 400_000, False),
    'WAN_HAPPYWAN_SECONDS':    (STC, VIDEOS[2],  20_000, True),
    'KOKO-seedance-2.6':       (POK, VIDEOS[0], 6_000_000, False),
    'KOKO-seedance-2.5-full':  (POK, VIDEOS[1], 5_300_000, False),
    'KOKO-happywan-FLQZ-720p': (POK, VIDEOS[2], 5_500_000, False),
}
UNITS = {STC: 10_000, POK: 100_000}


def purchase(code, upstream, model, duration):
    site, platform, rate, timed = RATES[upstream]
    assert (code, model) == (site, platform)
    if site == POK and model == 'seedance-2.5':
        assert duration in (5, 6, 8, 10, 12, 15, 20, 25, 30)
    return rate * (duration if timed else 1)


def window(metrics, failover=False):
    """Replay the mixed lab's two-Key and one-Key scopes independently."""
    h = metrics['forecast']
    p50, p90, p95 = h['P50'], h['P90'], h['P95']
    valid = 0 < p50 <= p90 <= p95
    cold = h['Samples'] < 20 or not valid
    service = 47 if cold else (6*p50 + 3*p90 + p95 + 9)//10
    assert 0 <= metrics['remaining'] <= 60 and metrics['keys'] in (1, 2)
    probes = max(3, (service+12)//13)
    base = min(metrics['limit'], 1+(max(45, service)-1)//probes)
    first = 12 if cold else max(10, min(p50, 15))
    buffer = 1 if metrics['wait_ms'] > 1000*first else min(base, 4)
    credit = 0 if metrics['wait_ms'] > 1000 else min(60, 2*metrics['remaining'])
    due = min(metrics.get('due', 0), metrics['active'])
    target = max(1, buffer + ((base-buffer)*credit+59)//60 - due)
    if 0 < h['Samples'] < 20 and valid and p95 <= 86400:
        n = min(h['Samples'], 4)
        measured = (6*p50 + 3*p90 + p95 + 9)//10
        service = (service + n*measured + n)//(n+1)
    wait = metrics['wait_ms'] or (metrics['refill_ms'] if due >= metrics['remaining'] else 0)
    eta = 1000*(service+due) + (500*service*min(metrics['active'],target) + target-1)//target + wait
    if cluster.POLICY.startswith('guard') or 'normal_target' in metrics:
        # Recheck the underlying soft target before permitting a failover
        # to use the protected headroom. The ETA always uses ordinary slots.
        flow = bool(metrics.get('flow'))
        version = metrics.get('admission_version',1)
        enhanced = version in (2,3)
        assert not enhanced or flow
        if cluster.LONG_BENCH:
            assert flow == cluster.POLICY.startswith(('next_', 'last_'))
        rolling = 0 < metrics['refill_ms'] <= 10000
        if flow and not due and metrics['wait_ms'] <= 1000 and metrics['remaining'] > 6:
            if rolling:
                target = max(target, min(12, 9 + metrics['remaining']//4))
            if (enhanced and failover and not metrics['wait_ms'] and metrics['remaining'] >= 12 and
                    metrics['refill_ms'] > 10000 and (metrics['refill_ms'] <= 15000 or metrics['remaining']>=18)
                    and metrics['active'] >= 12):
                target=max(target,12)
            if metrics.get('cheaper') and not failover and metrics['remaining'] >= 16:
                target = max(target, min(14, 12 + metrics['remaining']//16))
                if (enhanced or cluster.POLICY.startswith('last_')) and rolling and metrics['remaining'] >= 20:
                    target = max(target,14)
            target = min(metrics['limit'], target)
        if version==3:
            assert metrics['delivery_ms']>0 and 0<=metrics['success_pct']<=100
            tail=180000
            if h['Samples']>0 and valid and p95<=86400:
                n=min(h['Samples'],20)
                tail=(p95*n+180*(20-n))*50
            eta=(eta+2*tail)*100//(3*max(50,metrics['success_pct']))
            held=min(4,probes) + 2*(probes>=9)+2*(metrics['remaining']<16)+2*(metrics['remaining']<8 or due>0)
            assert metrics.get('poll_reserve',0)==held
            normal_cap=(60-held)//4
            if not failover:
                target=min(target,normal_cap)
            elif not due and not metrics['wait_ms'] and metrics['remaining'] and rolling:
                target=max(target,min(metrics['limit'],normal_cap))
        assert metrics['normal_target'] == target
        assert bool(metrics.get('failover', False)) == failover
        assert metrics['active'] <= metrics.get('scope_active', 0) < metrics['scope_limit']
        key_limit, scope_limit = metrics['limit'], metrics['scope_limit']
        assert 0 < key_limit <= scope_limit
        protected = min(3, max(1, target//4), key_limit-1)
        scope_protected = min(protected*metrics['keys'], scope_limit//4)
        if scope_limit >= 2 and protected:
            scope_protected = max(1, scope_protected)
        reserve = 0
        if not metrics.get('due',0) and metrics['wait_ms'] <= 1000:
            if flow:
                probes = min(probes, 6) - int(rolling)
            reserve = min(protected, max(0, (metrics['remaining']-6)//probes))
            if flow:
                reserve = min(reserve, max(0, 15-target))
        if ((enhanced or cluster.POLICY.startswith('last_')) and failover and reserve and rolling and
                metrics['remaining'] >= 12 and metrics['active'] >= target + reserve):
            reserve = min(protected, 15-target, (metrics['remaining']-6)//2, metrics['active']+1-target)
        if (enhanced and failover and not due and not metrics['wait_ms'] and metrics['remaining']>=12 and
                10000 < metrics['refill_ms'] <= 15000 and metrics['active']>=target+reserve):
            reserve=max(reserve,min(protected,15-target,(metrics['remaining']-6)//3,metrics['active']+1-target))
        initial_reserve = reserve
        if (enhanced and failover and not due and not metrics['wait_ms'] and rolling and
                7<=metrics['remaining']<12 and metrics['active']>=target+reserve):
            reserve=max(reserve,min(protected,13-target,metrics['remaining']-6,metrics['active']+1-target))
        if version==3 and failover and not due and not metrics['wait_ms'] and rolling and metrics['remaining'] and metrics['active']>=target+reserve:
            reserve=max(reserve,min(protected,14-target,metrics['remaining'],metrics['active']+1-target))
        assert metrics.get('short_reserve',False) == (reserve > initial_reserve)
        if metrics.get('short_reserve'):
            assert enhanced and failover and not due and not metrics['wait_ms'] and rolling
            assert target<=metrics['active']<14 and (version==3 or 7<=metrics['remaining']<12)
        assert metrics.get('reserve',0) == reserve, (metrics, reserve)
        room = scope_limit - metrics['scope_active']
        if failover:
            target = min(key_limit, target+reserve, metrics['active']+room)
        else:
            target = min(target, key_limit-protected, metrics['active']+max(0,room-scope_protected))
    assert metrics['target'] == target and metrics['eta_ms'] == eta, (metrics, target, eta)


def rank(choices, model, duration, failover=False):
    """Recheck all candidate costs and the logged ordering under the selected policy."""
    keys = []
    min_cost = min(row['cost'] for row in choices)
    min_eta = min(row['metrics']['eta_ms'] for row in choices)
    mixed = len({row['site'] for row in choices}) > 1
    for row in choices:
        cost, site, up, metrics = row['cost'], row['site'], row['model'], row['metrics']
        score, eta = metrics['score'], metrics['eta_ms']
        assert cost == purchase(site, up, model, duration)
        assert metrics['policy'] == cluster.STRATEGY
        assert metrics['keys'] == (2 if site == STC else 1)
        assert cost * 10000 <= duration * MU_SEC * 8500
        window(metrics, failover)
        assert 0 <= metrics['active'] < metrics['target'] <= metrics['limit']
        if metrics.get('blocked_price_mu'):
            assert 0<metrics['blocked_price_mu']<cost
        floor = metrics.get('blocked_price_mu',0)
        expected = (cluster.STRATEGY=='cost' and not failover and metrics.get('admission_version')==2 and
                    0<floor<=cost//4 and metrics['deadline_ms']>=30000 and 0<=metrics.get('queue_ms',0)<180000)
        calibrated=metrics.get('admission_version')==3
        if calibrated:
            expected=(cluster.STRATEGY=='cost' and not failover and 0<floor<=cost//4 and
                      metrics['deadline_ms']>=30000 and metrics['delivery_ms']>eta+15000 and
                      0<=metrics.get('queue_ms',0)<120000)
        assert bool(metrics.get('spill_limit')) == expected
        if metrics.get('spill_limit'):
            assert cluster.STRATEGY=='cost' and not failover and cost>=4*metrics['blocked_price_mu']
            age, total = metrics.get('queue_ms',0), metrics['target']
            assert 0<=age<180000 and metrics['deadline_ms']>=30000
            ceiling = total//2 if age<60000 else total-total//(3 if age<120000 else 6)
            if calibrated:
                ceiling = total//3 if age<60000 else total*2//3
            assert metrics['active'] < metrics['spill_limit'] == max(1,ceiling)
        if calibrated and metrics['delivery_ms']<eta+15000:
            assert score==eta and all(r['metrics']['delivery_ms']<r['metrics']['eta_ms']+15000 for r in choices)
        elif calibrated and cluster.STRATEGY=='speed':
            assert score==eta
        elif calibrated and cluster.STRATEGY=='balanced':
            spend = min(10000, cost*10000//metrics['sale_mu'])
            latency = (eta-min_eta)*10000//eta
            failures = (100-metrics['success_pct'])*100
            occupancy = max(metrics['active']*10000//metrics['target'],metrics['scope_active']*10000//metrics['scope_limit'])
            pressure = (occupancy+10000-metrics['remaining']*10000//60)//2
            assert score==(4*spend+3*latency+2*failures+pressure)//10
        elif cluster.STRATEGY == 'cost':
            assert score == cost
        elif cluster.STRATEGY == 'speed':
            premium = mixed and metrics.get('flow') and cost//2 >= min_cost
            penalty = min(30000, min_eta//8)
            if (metrics.get('admission_version')==2 or cluster.POLICY.startswith('last_')) and cost//4 >= min_cost:
                penalty = min(45000, min_eta//4)
            assert score == eta + (penalty if premium else 0)
        elif mixed:
            assert metrics['sale_mu'] == duration * MU_SEC
            spend = cost * 10000 // metrics['sale_mu']
            if metrics.get('flow') and cost//2 >= min_cost:
                spend += spend//4
            assert score == spend + (eta - min_eta) * 10000 // eta
        else:
            assert score == cost * 10000 // min_cost + eta * 10000 // min_eta
        keys.append((score, cost, eta, up, site, metrics['active'], metrics['alias']))
    assert keys and keys == sorted(keys)


async def get(session, port, key, path):
    async with session.get(f'http://127.0.0.1:{port}'+path,
                           headers={'Authorization': 'Bearer '+key}, allow_redirects=False) as r:
        assert r.status == 200, ('audit GET failed', r.status)
        return json.loads(await r.read(), parse_float=Decimal)


def source_check(db):
    # Each bill joins the order's approved price, credential, scope, funding pool,
    # one-use permit and original native quote. The amount is verified separately.
    rows = sql(db, """
        select a.id::text, ac.alias, m.code, a.attempt_no, h.amount_mu,
            q.detail->>'currency', (q.detail->>'amount')::numeric, q.cap_mu,
            n.debit,n.refund,n.net_mu, d.retryable,
            (select count(*) from app_channel_events e where e.attempt_id=a.id and e.stage='poll'),
            (select count(*) from app_channel_events e where e.attempt_id=a.id and e.stage='submit')
        from attempts a join accounts ac on ac.id=a.account_id join models m on m.id=a.model_id
        join holds h on h.task_id=a.task_id
        join dispatch_tickets d on d.attempt_id=a.id and d.consumed_at=a.sent_at
        join native_quotes q on q.attempt_id=a.id
        join route_versions v on v.id=a.version_id and v.price_id=q.price_id
        join provider_bindings b on b.version_id=v.id
        join provider_credentials cr on cr.id=b.credential_id and cr.account_id=ac.id and cr.scope_id=b.scope_id
        join provider_scopes sc on sc.id=b.scope_id
        join purchase_accounts pa on pa.account_id=ac.id and pa.pool_id=sc.shared_pool
        join funding_holds f on f.attempt_id=a.id and f.pool_id=pa.pool_id and f.cap_mu=q.cap_mu
        join native_facts n on n.attempt_id=a.id and n.kind='bill' and n.provider_scope=a.provider_scope
        where f.state='confirmed' and a.provider_scope='provider/'||sc.id
    """)
    sources = {r[0]: r[1:] for r in rows}
    assert len(sources) == len(rows) == sql(db, 'select count(*) from attempts')[0][0]
    return sources


def timing(rows):
    return {k: describe([x[k] for x in rows]) for k in
            ('wait_s', 'accepted_wait_s', 'delivery_s', 'transfer_s')}


def final_ledger(db, orders, switched, ledger):
    g, w = ledger['global'], ledger['window']
    assert g['orders'] == w['accepted_published'] == COUNT
    multi = sum(len(o['attempts']) == 2 for o in orders)
    refunded = sum(o['status'] == 'failed' and o['winner'] == POK for o in orders)
    for category in ('customer', 'dispatch', 'procurement'):
        for key, value in g[category].items():
            if key in ('multi_attempt', 'multi_permit'):
                assert value == multi
            elif key == 'success_without_one_permit':
                # Exactly one accepted receipt per delivered task, even when the
                # first provider explicitly refused the post before acceptance.
                assert value == switched
            elif key == 'open_cases':
                assert value == ({'poll_refunded': refunded} if refunded else {})
            elif key not in ('slots', 'spent_mu', 'available_mu'):
                assert not value, (category, key, value)
    assert all(not x['occupied'] and x['peak'] <= x['max_active'] for x in g['dispatch']['slots'].values())
    funds = sql(db, """select c.code,f.spent_mu,f.held_mu from funding_pools f
        join provider_scopes s on s.shared_pool=f.id join provider_credentials cr on cr.scope_id=s.id
        join accounts a on a.id=cr.account_id join channels c on c.id=a.channel_id group by c.code,f.id""")
    assert len(funds) == 2
    for code, spent, held in funds:
        assert held == 0 and spent == sum(o['purchase_mu'] for o in orders if o['winner'] == code)
    assert g['procurement']['spent_mu'] == sum(o['purchase_mu'] for o in orders)
    assert g['customer']['available_mu'] == 80_000_000_000 - sum(o['charged_mu'] for o in orders)
    assert sql(db, "select deadlocks from pg_stat_database where datname=current_database()") == [(0,)]
    return g['dispatch']['open_cases']


async def verify(db, lab, session):
    scenario, http = audit.load('scenario'), audit.load('http')
    assert scenario['profile'] == cluster.POLICY and http['unique'] == COUNT
    assert http['counts']['submit:202'] == 2*COUNT
    assert http['counts']['foreign:404'] == http['counts']['conflict:409'] == 8
    rows = audit.get_rows(db, scenario)
    sources, routes = source_check(db), audit.worker_log()
    assert len(sources) == len(rows) == len(routes)
    ledger = audit.cli_audit()
    audit.save('ledger', ledger)

    star, pok = lab['stations']
    aliases = {'K-01': star['key'], **{x['alias']: x['key'] for x in star['extra']}}
    async def pok_get(path):
        return await get(session, pok['port'], pok['key'], path)
    stats = await pok_get('/mock-stats')
    tickets = {t['id']: t for t in stats['tasks']}
    assert len(tickets) == len(stats['tasks'])
    receipts = cluster.folder(star)/'receipts'
    tenant_map = {t['name']: i for i, t in enumerate(lab['tenants'])}
    clip = (audit.root/'backend/testdata/mock.mp4').read_bytes()
    by_order, readback, upstream_seen, ids = defaultdict(list), [], set(), {}
    counts = Counter()
    worker_counts = Counter()
    candidates = Counter()
    for row in rows:
        (aid, name, task, key, state, seconds, site, up, rid, remote, cap, net, charged,
         created, sent, finished, closed, stage, wire, tries, digest, size) = row
        i = int(key.split('-')[-1]) * 8 + tenant_map[name]
        model, duration, scenario_tag = item(i)
        assert key == idem(i) and duration == seconds and (state, charged) == expected(i), (i, state, stage, charged)
        assert ids.setdefault(i, task) == task
        alias, product, seq, hold, currency, native, quoted, debit, refund, booked, retry, polls, submits = sources[aid]
        assert product == model and submits == 1 and hold == duration*MU_SEC
        assert cap == quoted == purchase(site, up, model, duration) == native*UNITS[site]
        assert currency == ('HAPPY_BEANS' if site == STC else 'KOKO_POINTS')
        assert net == booked == (cap if stage == 'succeeded' else 0)
        is_refund = stage == 'failed' and site == POK
        assert refund == (native if is_refund else 0)
        assert debit == (native if is_refund or stage == 'succeeded' else 0)
        worker, choices = routes[aid]
        rank(choices, model, duration, seq>1)
        best = choices[0]
        assert (site, up, alias, cap) == (best['site'], best['model'], best['metrics']['alias'], best['cost'])
        metrics = best['metrics']
        normal = metrics.get('normal_target', metrics['target'])
        reserve_used = metrics['active'] >= normal
        if reserve_used:
            assert seq == 2 and metrics['failover'] and metrics['reserve'] > 0
        worker_counts[worker] += 1
        candidates['reserve_used'] += int(reserve_used)
        if metrics.get('admission_version') in (2,3):
            candidates['v2_decisions']+=1
            candidates['calibrated']+=int(metrics.get('admission_version')==3)
            for key in ('short_reserve','spill_limit','blocked_price_mu'):
                candidates[key]+=int(bool(metrics.get(key)))
        candidates['checked'] += len(choices)
        candidates['two_providers'] += int(len({q['site'] for q in choices}) == 2)
        candidates['above_min_cost'] += int(cap > min(q['cost'] for q in choices))
        if seq == 2:
            assert all(x['site'] == site for x in choices), 'rejected provider still in candidate set'
        counts[site] += 1
        rejected = (A if site == STC else B) in scenario_tag
        if rejected:
            assert stage == 'rejected' and not remote and polls == net == 0
        else:
            assert stage == state and remote and remote not in upstream_seen and polls >= 1
            upstream_seen.add(remote)
            if site == STC:
                key_hash = hashlib.sha256(aliases[alias].encode()).digest()
                assert remote == 'local_' + audit.sha(key_hash + rid.encode())[:32]
                ticket = json.loads((receipts/(remote+'.json')).read_text(), parse_float=Decimal)['Record']
                assert ticket['ID'] == remote and ticket['AccountHash'] == key_hash.hex() and ticket['WireHash'] == wire
                assert ticket['Model'] == up and ticket['Beans'] == native and ticket['Polls'] == polls
                assert ticket['SeenAt'] >= ticket['ReadyAt'] > 0
            else:
                ticket = tickets[remote]
                assert ticket['model'] == up and ticket['points'] == native and ticket['polls'] == polls
                assert ticket['state'] == ('completed' if state == 'succeeded' else 'failed')
                if cluster.LONG_BENCH:
                    assert ticket['ready_ms'] - ticket['created_ms'] == wall_seconds(i)*1000
                    assert ticket['poll_ms'][-1] >= ticket['ready_ms']
            if cluster.LONG_BENCH:
                assert finished - sent >= wall_seconds(i) - .002, (i, sent, finished)
            if state == 'succeeded':
                assert digest == audit.sha(clip) and size == len(clip) and tries >= 1
                readback.append(row)
            else:
                assert digest is None
        by_order[i].append(dict(seq=seq, tenant=name, model=model, seconds=seconds, site=site, upstream=up,
                                worker=worker, state=stage, retryable=retry, polls=polls, quote_mu=cap,
                                paid_mu=net, charged_mu=charged, created=created, sent=sent, finished=finished,
                                closed=closed, choices=len(choices), reserve_used=reserve_used,
                                normal_target=normal, active=metrics['active'], reserve=metrics.get('reserve',0),
                                window_remaining=metrics['remaining'], refill_ms=metrics['refill_ms'],
                                queue_ms=metrics.get('queue_ms',0), deadline_ms=metrics.get('deadline_ms',0),
                                short_reserve=metrics.get('short_reserve',False),
                                spill_limit=metrics.get('spill_limit',0),blocked_price_mu=metrics.get('blocked_price_mu',0)))
    assert set(ids) == set(range(COUNT)) and len(set(ids.values())) == COUNT
    assert upstream_seen == set(tickets) | {f.stem for f in receipts.glob('local_*.json')}
    # An object write may fail after downloading. Each completed transfer
    # attempt in this lab fetches the upstream bytes, never another POST.
    assert stats['submits'] == counts[POK]
    pok_deliveries = [x for x in readback if x[6] == POK]
    assert stats['downloads'] == sum(x[19] for x in pok_deliveries), 'unexplained download count'
    candidates['pok_downloads'] = stats['downloads']
    candidates['transfer_retries'] = sum(x[19]-1 for x in readback)
    assert stats['submits'] >= len(tickets)
    mock_log = (cluster.STATE/'mock1.log').read_text()
    post_codes = Counter(re.findall(r'method=POST status=(\d+)', mock_log))
    assert sum(post_codes.values()) == counts[STC] and set(post_codes) <= {'201', '402'}
    assert post_codes['201'] == len(upstream_seen)-len(tickets)

    orders, switches, retry_delays = [], Counter(), []
    for i in range(COUNT):
        path = sorted(by_order[i], key=lambda x: x['seq'])
        model, duration, tag = item(i)
        first, last = path[0], path[-1]
        assert [x['seq'] for x in path] in ([1], [1, 2])
        assert not last['retryable']
        if len(path) == 2:
            assert first['retryable'] and first['state'] == 'rejected' and first['site'] != last['site']
            assert first['finished'] <= last['sent'] and first['paid_mu'] == 0
            if last['state'] == 'succeeded':
                switches[first['site']+'->'+last['site']] += 1
                retry_delays.append(last['sent'] - first['finished'])
        if tag == A+B:
            assert len(path) == 2 and last['state'] == 'rejected'
        else:
            assert last['state'] == expected(i)[0]
        orders.append(dict(i=i, tenant=last['tenant'], model=model, duration=duration, injected=tag,
                           attempts=path, winner=last['site'] if last['state'] != 'rejected' else None,
                           status=expected(i)[0], charged_mu=last['charged_mu'], purchase_mu=last['paid_mu'],
                           polls=sum(x['polls'] for x in path), wait_s=first['sent']-first['created'],
                           accepted_wait_s=last['sent']-last['created'], delivery_s=last['closed']-last['created'],
                           transfer_s=last['closed']-last['finished']))
    if cluster.LONG_BENCH:
        for o in orders:
            o.update(wall_s=wall_seconds(o['i']), wave=o['i']//48+1)
        for site in (STC, POK):
            assert any(o['wall_s']==600 and o['winner']==site for o in orders)
    audit.save('orders', orders)
    reviews = final_ledger(db, orders, sum(switches.values()), ledger)
    total_pok = sum(o['purchase_mu'] for o in orders if o['winner'] == POK)
    assert (await pok_get('/v1/balance'))['balance_points'] * UNITS[POK] == 100_000 * UNITS[POK] - total_pok
    delays = sql(db, """with events as (
      select code, lead(at) over (partition by attempt_id order by at,event_id)-at gap
      from app_channel_events where stage='poll')
      select extract(epoch from gap)::float from events where code='limited/RATE_LIMITED'""")
    assert len(delays) == 4 and all(x[0] >= 2 for x in delays)
    assert sum(o['polls'] for o in orders) == sql(db, "select count(*) from app_channel_events where stage='poll'")[0][0]
    await check_api(lab, session, orders, ids)
    downloads = await audit.readback(readback, lab)
    results = report(orders, switches, retry_delays, candidates, counts, worker_counts, delays, downloads, reviews)
    audit.save('verified', results)
    print('PASS', json.dumps({k: v for k, v in results.items() if k not in ('per_model', 'per_tenant', 'per_provider')},
                             ensure_ascii=False), flush=True)


async def check_api(lab, session, orders, ids):
    # Read each result back under its own API key and compare the public model,
    # cap, charge and release to the immutable synthetic input, not a DB quote.
    limit = asyncio.Semaphore(24)

    async def one(i):
        key = lab['tenants'][i % 8]['key']
        async with limit:
            r = await get(session, cluster.BASE_PORT, key, '/v1/tasks/'+ids[i])
        model, duration, _ = item(i)
        state, paid = expected(i)
        assert r['model'] == model and r['duration'] == duration and r['status'] == state
        assert r['held_mu'] == r['refunded_mu'] == 0
        assert r['charged_mu'] == paid and r['authorized_mu'] == duration*MU_SEC
        assert r['released_mu'] == duration*MU_SEC - paid
        assert len(r['outputs']) == int(state == 'succeeded')

    await asyncio.gather(*(one(i) for i in range(COUNT)))
    for t in lab['tenants']:
        due = sum(o['charged_mu'] for o in orders if o['tenant'] == t['name'])
        b = await get(session, cluster.BASE_PORT, t['key'], '/v1/balance')
        assert b['available_mu'] == 10_000_000_000-due and b['held_mu'] == 0


def report(orders, switches, retry_delays, candidates, counts, worker_counts, delays, downloads, reviews):
    good = [o for o in orders if o['status'] == 'succeeded']
    elapsed = max(o['attempts'][-1]['closed'] for o in orders)
    window = audit.load('scenario')['duration']
    delivered_in_window = sum(o['attempts'][-1]['closed'] < window for o in good)
    polls = sum(o['polls'] for o in orders)
    sales = sum(o['charged_mu'] for o in orders)
    purchase = sum(o['purchase_mu'] for o in orders)
    released = sum(o['duration'] * MU_SEC - o['charged_mu'] for o in orders)

    def group(field):
        result = {}
        for key in sorted({o[field] for o in orders if o[field]}):
            selected = [o for o in orders if o[field] == key]
            completed = [o for o in selected if o['status'] == 'succeeded']
            result[key] = dict(orders=len(selected), delivered=len(completed),
                               charged_mu=sum(o['charged_mu'] for o in selected),
                               purchase_mu=sum(o['purchase_mu'] for o in selected),
                               polls=sum(o['polls'] for o in selected), **timing(completed))
        return result

    return dict(profile=cluster.POLICY, strategy=cluster.STRATEGY, orders=len(orders), delivered=len(good),
                failed=len(orders)-len(good), simulated_generation_failures=4, double_rejections=2,
                duplicate_captures=0, duplicate_acceptances=0, pending=0, deadlocks=0, drift_mu=0,
                customer_held_mu=0, supplier_held_mu=0, open_cases=reviews,
                seconds=round(elapsed, 3), delivered_per_minute=round(len(good)*60/elapsed, 3),
                submission_window_s=window, delivered_in_window=delivered_in_window,
                window_per_minute=round(delivered_in_window*60/window, 3),
                first_dispatch=Counter(o['attempts'][0]['site'] for o in orders), sent=counts,
                accepted=len(orders)-2, candidates=candidates, workers=worker_counts,
                polls=polls, polls_per_accepted=round(polls/(len(orders)-2), 3), limited=len(delays),
                min_retry_s=round(min(x[0] for x in delays), 3), switched=switches,
                switch_delay_s=describe(retry_delays), readback_pairs=downloads,
                authorized_mu=sales+released, charged_mu=sales, released_mu=released,
                purchase_mu=purchase, gross_margin_mu=sales-purchase,
                per_delivery_mu=round(purchase/len(good), 2), per_provider=group('winner'),
                per_model=group('model'), per_tenant=group('tenant'), **timing(good))
