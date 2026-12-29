"""Fixed-rate mixed StarCreate/Pokoo workload against isolated loopback replicas only.

MULTI_POLICY=guardcost RELAY_USE_EXISTING_LAB_PG=1 python3 scripts/unified_run.py
A second run with --verify-only repeats the independent checks on an intact lab.
"""
import argparse
import asyncio
from collections import Counter, defaultdict
import json
import math
import os
import subprocess
import time

import aiohttp

import multi_cluster as cluster
import multi_verify as audit


STC = 'STC-01'
POK = 'POK-02'
VIDEOS = ('seedance-2.6', 'seedance-2.5', 'happywan')
A, B = '[stc-reject]', '[pok-reject]'
# Identical schedule and tenant/idempotency pairs for every policy. The failure
# tags request deterministic behaviour from a simulator, never a route override.
LONG = cluster.LONG_BENCH
COUNT = 144 if LONG else 128
DURATION = 330 if LONG else 72


def wall_seconds(i):
    # Immutable workload, unrelated to sales duration. Each wave contains a
    # short majority, a mid-range cohort and a separate long tail. Exact
    # finish times are available only to the two local simulator processes.
    local = i % 48
    if i in (0,4):
        return 600
    if local == 9:
        return (420,480,360)[i//48]
    if local == 17:
        return (300,360,300)[i//48]
    return (30,35,40,45,50,55,60,65,75,90,105,120,150,180,210,240)[(i*7+i//16*3)%16]


def waves():
    if not LONG:
        return [(tick*6, 0 if not tick else 24+8*tick, 32+8*tick) for tick in range(13)]
    return [(r*120+tick*30, r*48+(0 if not tick else 16+tick*8), r*48+24+tick*8)
            for r in range(3) for tick in range(4)]
MU_SEC = 500_000


def item(i):
    model = VIDEOS[i % 3]
    flag = {2: A+B, 83: A+B, 5: '[fail]', 41: '[fail]', 75: '[fail]', 123: '[fail]',
            10: '[429]', 46: '[429]', 84: '[429]', 121: '[429]'}.get(i, '')
    if i % 32 in (0, 7, 13):
        flag = A
    if i % 32 in (4, 15, 24):
        flag = B
    duration = (15, 20, 25, 30)[(i // 8 + i) % 4]
    if i in (1, 22, 49, 70, 91, 124):
        assert model == VIDEOS[1] and not flag
        duration = 16  # A legal public duration excluded from Pokoo's 2.5 route.
    return model, duration, flag


def expected(i):
    model, seconds, flag = item(i)
    return ('failed', 0) if flag in (A+B, '[fail]') else ('succeeded', seconds * MU_SEC)


def body(i):
    model, seconds, flag = item(i)
    return dict(model=model, prompt=flag+(f'[wall={wall_seconds(i)}]' if LONG else '')+' 本地双渠道测试，远景日出。', resolution='720p',
                duration=seconds, aspect_ratio='16:9', route_class='standard', references=[],
                max_charge_mu=seconds * MU_SEC)


def idem(i):
    return f'unified-{i // 8:02d}'  # Same keys deliberately reused by different tenants.


def describe(values):
    v = sorted(values)
    if not v:
        return {'n': 0}
    return dict(n=len(v), mean=round(sum(v)/len(v), 3), p50=round(v[math.ceil(.5*len(v))-1], 3),
                p95=round(v[math.ceil(.95*len(v))-1], 3), p99=round(v[math.ceil(.99*len(v))-1], 3),
                max=round(v[-1], 3))


def sql(db, query, args=None):
    with db.cursor() as cur:
        cur.execute(query, args)
        return cur.fetchall()


def redis_counts():
    """Only non-identifying statistics from this profile's private Redis socket."""
    socket = cluster.STATE/'redis'/'redis.sock'
    if not socket.is_socket():
        raise RuntimeError('missing private Redis socket')
    output = subprocess.check_output(['redis-cli','--raw','-s',str(socket),'INFO','all'],
                                     text=True, timeout=5, env={'PATH':os.environ['PATH']})
    fields = dict(s.split(':',1) for s in output.splitlines() if not s.startswith('#') and ':' in s)
    counts = {k:int(fields[k]) for k in ('total_connections_received','total_commands_processed','rejected_connections')}
    for name in ('eval','evalsha','info'):
        value = fields.get('cmdstat_'+name,'calls=0')
        counts[name] = int(dict(field.split('=',1) for field in value.split(','))['calls'])
    return fields['run_id'], counts


def redis_delta(before):
    run_id, end = redis_counts()
    if run_id != before[0]:
        return {'restarted':True}
    delta = {k:n-before[1][k] for k,n in end.items()}
    if min(delta.values()) < 0:
        return {'counters_reset':True}
    # The trailing stats connection and the preceding INFO call are visible.
    # Keep the raw counters and name them explicitly in the report.
    return dict(delta,restarted=False,counters_reset=False)


async def traffic(db, lab, session):
    tenants = lab['tenants']
    counts, latencies = Counter(), defaultdict(list)
    samples, owned = [], {}
    target = cluster.URL

    async def request(ti, path, label, expected_code=200, data=None, key=None):
        headers = {'Authorization': 'Bearer '+tenants[ti]['key']}
        if key:
            headers['Idempotency-Key'] = key
        start = time.monotonic()
        for retry in range(4):
            async with session.request('GET' if data is None else 'POST', target+path, headers=headers,
                                       json=data, allow_redirects=False) as resp:
                payload = await resp.read()
                counts[f'{label}:{resp.status}'] += 1
                latencies[label].append(1000 * (time.monotonic()-start))
                if LONG and resp.status == 503 and retry < 3:
                    await asyncio.sleep(.5 * 2**retry)
                    continue
                assert resp.status == expected_code, (ti, label, resp.status)
                if expected_code < 300:
                    return json.loads(payload)
                return

    # Preflight must succeed before sending the first order.
    assert (await request(0, '/healthz', 'health'))['mode'] == 'mock'
    assert all(x['ready'] for x in cluster.command('status').values())
    assert sql(db, 'select count(*) from tasks') == [(0,)], 'use a fresh simulator lab'
    assert len(tenants) == 8
    for ti in range(8):
        balance = await request(ti, '/v1/balance', 'balance')
        assert balance['available_mu'] == 10_000_000_000 and balance['held_mu'] == 0
        products = (await request(ti, '/v1/models', 'models'))['data']
        videos = [v for v in products if v['media'] == 'video']
        assert sorted(v['id'] for v in videos) == sorted(VIDEOS)
        assert all(v['available'] and v['billing'] == 'per_second' and v['unit_mu'] == MU_SEC for v in videos)
    for i in (0, 1, 2, 4):
        payload = body(i)
        payload.pop('max_charge_mu')
        quote = await request(i, '/v1/quotes', 'quote', data=payload)
        assert quote['authorized_mu'] == payload['duration'] * MU_SEC
    audit.metrics.mkdir(mode=0o700, exist_ok=True)
    guard=cluster.POLICY.startswith('guard') or LONG
    if guard:
        before=redis_counts()
    t0 = sql(db, 'select clock_timestamp()::text')[0][0]
    start = time.monotonic()
    now = lambda: time.monotonic() - start
    audit.save('scenario', dict(start=t0, profile=cluster.POLICY, strategy=cluster.STRATEGY,
                               unique=COUNT, tenants=len(tenants), duration=DURATION,
                               initial=24 if LONG else 32, every_s=30 if LONG else 6, per_wave=8, repetitions=2, rounds=3 if LONG else 1))

    async def submit(i):
        ti, payload = i % 8, body(i)

        async def post():
            return await request(ti, '/v1/videos', 'submit', 202, payload, idem(i))

        a, b = await asyncio.gather(post(), post())
        task = a['id']
        assert task and b['id'] == task and task not in owned, ('duplicate task', i)
        owned[task] = i
        if i < 8:
            await request((ti+1) % 8, '/v1/tasks/'+task, 'foreign', 404)
            changed = dict(payload, prompt='同一幂等键修改请求')
            await request(ti, '/v1/videos', 'conflict', 409, changed, idem(i))

    async def schedule():
        for t, first, stop in waves():
            await asyncio.sleep(max(0, t-now()))
            await asyncio.gather(*(submit(i) for i in range(first, stop)))
            print('submitted', round(now(), 2), 'unique', len(owned), flush=True)

    async def observe():
        while now() < DURATION+(1600 if LONG else 360):
            states = dict(sql(db, 'select status,count(*) from tasks group by 1'))
            slots = dict(sql(db, 'select code,occupied from quota_buckets'))
            samples.append(dict(t=round(now(), 3), states=states, slots=slots))
            finished = sum(states.get(s, 0) for s in ('succeeded', 'failed', 'canceled'))
            if (len(samples)-1) % 10 == 0 or finished == COUNT:
                print('state', round(now(), 2), states, slots, flush=True)
                audit.save('series', samples)
            if finished == COUNT:
                return
            await asyncio.sleep(1)
        raise TimeoutError('drain deadline exceeded')

    async with asyncio.TaskGroup() as group:
        group.create_task(schedule())
        group.create_task(observe())
    elapsed=now()
    if guard:
        audit.save('redis',redis_delta(before))
    assert len(owned) == COUNT
    assert {uid: (name, key) for uid, name, key in sql(db, """select t.id::text,n.name,t.idem_key
        from tasks t join tenants n on n.id=t.tenant_id""")} == {
            uid: (tenants[i % 8]['name'], idem(i)) for uid, i in owned.items()}
    audit.save('http', dict(elapsed_s=round(elapsed, 3), counts=counts, unique=len(owned),
                            latency_ms={k: describe(v) for k, v in latencies.items()}))


async def main(verify_only):
    if not __debug__ or not cluster.MIXED_BENCH or not cluster.POLICY.startswith(('fused', 'guard', 'base_', 'next_', 'last_')):
        raise RuntimeError('use a dedicated fused/guard benchmark profile, Python assertions required')
    assert cluster.POLICY[5:] == cluster.STRATEGY and cluster.URL.startswith('http://127.0.0.1:')
    lab = cluster.config()
    assert [s['code'] for s in lab['stations']] == [STC, POK]
    db = cluster.connect()
    try:
        async with aiohttp.ClientSession(connector=aiohttp.TCPConnector(limit=128), trust_env=False,
                                         timeout=aiohttp.ClientTimeout(total=40)) as session:
            if not verify_only:
                await traffic(db, lab, session)
            from unified_verify import verify
            await verify(db, lab, session)
    finally:
        db.close()


if __name__ == '__main__':
    os.umask(0o077)
    parser = argparse.ArgumentParser()
    parser.add_argument('--verify-only', action='store_true')
    asyncio.run(main(parser.parse_args().verify_only))
