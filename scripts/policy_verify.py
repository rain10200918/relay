"""Offline replay of each logged candidate set, independent of Go and SQL scores."""
from decimal import Decimal


if not __debug__:
    raise RuntimeError('use Python without -O')

FIELDS = {'active', 'limit', 'target', 'remaining', 'wait_ms', 'refill_ms',
          'service_ms', 'success_pct', 'eta_ms', 'score'}


def capacity(m):
    """Recompute the cap and ETA using integer ceilings and one known refill."""
    quality = max(50, min(100, m['success_pct']))
    service = max(1, m['service_ms'])
    budget = m['remaining'] + int(0 < m['refill_ms'] <= service)
    permits = budget // 2
    target = 0
    if m['limit'] > 0 and m['remaining'] > 0 and m['wait_ms'] == 0:
        base = min(m['limit'], max(1, permits))
        target = -(-base * quality // 100)
    slots = max(1, target)
    busy = min(slots, m['active'])
    work = 100 * service * (slots + busy)
    delay = m['wait_ms']
    if m['active'] >= permits:
        delay = max(delay, m['refill_ms'] - service)
    return target, -(-work // (quality * slots)) + delay


def verify_choices(choices, policy, stations, seconds):
    """Validate all quotes, admissions and ranking, not only the selected route."""
    assert policy in ('', 'cost', 'speed', 'balanced')
    assert choices and len({(q['site'], q['model']) for q in choices}) == len(choices)
    values = []
    snapshots = {}
    for q in choices:
        site, model = q['site'], q['model']
        station = stations[site]
        assert set(q) == ({'site', 'model', 'cost', 'metrics'} if policy else {'site', 'model', 'cost'})
        assert model in ('SEEDANCE_26_SECONDS', 'SEEDANCE_26_V3')
        beans = (Decimal(str(station['second'])) * seconds if model == 'SEEDANCE_26_SECONDS'
                 else Decimal(str(station['fixed'])))
        cost = int(beans * 10000)
        assert type(q['cost']) is int and q['cost'] == cost > 0, ('quote', site, model)
        eta = 0
        if policy:
            m = q['metrics']
            assert set(m) == FIELDS | {'policy'} and m['policy'] == policy, ('policy', site)
            assert all(type(m[k]) is int for k in FIELDS), ('metrics', site)
            assert m['limit'] == station['limit'] and 0 <= m['success_pct'] <= 100
            assert 0 < m['remaining'] <= 60 and 0 <= m['refill_ms'] <= 60000
            assert m['wait_ms'] == 0 and 0 < m['service_ms'] <= 600000
            # Both tariff lanes use the same account, credential and service history.
            snapshot = {k: m[k] for k in FIELDS if k != 'score'}
            assert snapshots.setdefault(site, snapshot) == snapshot, ('inconsistent station', site)
            target, eta = capacity(m)
            assert 0 <= m['active'] < target <= m['limit'], ('ineligible', site)
            assert (m['target'], m['eta_ms']) == (target, eta), ('capacity or ETA', site, target, eta)
        values.append((cost, eta, model, site))

    min_cost = min(x[0] for x in values)
    min_eta = min(x[1] for x in values)
    ranks = []
    for q, (cost, eta, model, site) in zip(choices, values):
        if policy == 'balanced':
            score = cost * 10000 // min_cost + eta * 10000 // min_eta
        elif policy == 'speed':
            score = eta
        else:
            score = cost
        if policy:
            assert q['metrics']['score'] == score, ('score', site, model, score)
        ranks.append((score, cost, eta, model, site))
    # The legacy lab has score=cost and ETA=0, preserving its cost/model/site ordering.
    assert ranks == sorted(ranks), ('candidate order', policy)
