"""Deterministic ordering checks on a disposable PostgreSQL cluster only."""
from concurrent.futures import ThreadPoolExecutor
from queue import Queue
import time
from uuid import uuid4

from test_support import RUN, check, guard, one, transaction


def fixture(c):
    tenant = one(c, "insert into tenants(name) values(%s) returning id", RUN)
    c.execute("insert into wallets(tenant_id) values(%s)", (tenant,))
    key = one(c, """insert into api_keys(tenant_id,key_prefix,key_digest,scopes,limits)
        values(%s,'demo',%s,array['generate'],'{}') returning id""", tenant, uuid4().bytes)
    one(c, "select credit_wallet(%s,%s,10000000)", tenant, RUN)
    model = one(c, "insert into models(code,media,capabilities) values(%s,'video','{}') returning id", RUN)
    sale, buy = [one(c, """insert into price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
        values(%s,%s,'mock',1,'{"billing":"per_video","unit_mu":%s}',now(),'fixture') returning id""",
        model, side, 500000 if side=="sale" else 100000) for side in ("sale", "buy")]
    c.execute("insert into sales_bindings(model_id,price_id) values(%s,%s)", (model, sale))
    channel = one(c, "insert into channels(code,supplier,adapter) values(%s,'mock','mock') returning id", RUN)
    account = one(c, "insert into accounts(channel_id,alias,secret_ref) values(%s,'test','mock') returning id", channel)
    bucket = one(c, "insert into quota_buckets(code,kind,max_active) values(%s,'pool',2) returning id", RUN)
    pool = one(c, "insert into funding_pools(code,approved_mu) values(%s,1000000) returning id", RUN)
    c.execute("insert into purchase_accounts(account_id,pool_id) values(%s,%s)", (account, pool))
    route = one(c, """insert into routes(model_id,channel_id,account_id,lane)
        values(%s,%s,%s,'standard') returning id""", model, channel, account)
    version = one(c, """insert into route_versions(route_id,model_id,revision,upstream_model,
        endpoint,adapter_revision,features,price_id)
        values(%s,%s,1,'mock','https://mock.invalid','test','{}',%s) returning id""", route, model, buy)
    c.execute("insert into route_limits values(%s,%s)", (version, bucket))
    c.execute("""insert into route_health(version_id,breaker,observed_at,price_checked_at,stats)
        values(%s,'closed',now(),now(),'{}')""", (version,))
    c.execute("update routes set state='active',current_version=%s where id=%s", (version, route))
    c.execute("insert into dispatch_groups(group_key,credit_cap) values(%s,5)", (RUN,))
    c.execute("insert into fair_clients(group_key,tenant_id,quantum) values(%s,%s,2)", (RUN, tenant))
    orders = [one(c, """select submit_order(%s,%s,%s,%s,'video','{"duration":10}')""",
                  tenant, key, RUN+str(i), model) for i in range(3)]
    for offset, order in enumerate(orders[:2]):
        one(c, "select enqueue_fair(%s,%s,1,now()-interval '1 minute'+%s*interval '1 second')",
            RUN, order, offset)
    return orders, version, pool, bucket


def finish_attempt(attempt, pid):
    with transaction() as c:
        pid.put(one(c, "select pg_backend_pid()"))
        one(c, "select converge_dispatch(%s,'submit','rejected','confirmed-rejection')", attempt)
        one(c, "select confirm_procurement(%s,0,1,%s)", attempt, RUN)


def main():
    guard()
    with transaction() as c:
        orders, version, pool, bucket = fixture(c)
    # Simulate concurrent cancellation holding the oldest task but not yet its queue row.
    with transaction() as cancel:
        one(cancel, "select id from tasks where id=%s for update", orders[0])
        with transaction() as dispatch:
            dispatch.execute("set local lock_timeout='800ms'")
            check(one(dispatch, "select pick_fair(%s)", RUN) == orders[1], "blocked by cancel")
            check(one(cancel, "select task_id from dispatch_queue where task_id=%s for update nowait", orders[0]) == orders[0],
                  "skipping locked task retained its queue lock")
            attempt = one(dispatch, "select reserve_dispatch(%s,%s,100000,'payload')", orders[1], version)
            fence = one(dispatch, "select claim_send(%s,'worker')", attempt)
            permit = one(dispatch, "select authorize_dispatch(%s,'worker',%s)", attempt, fence)
            check(one(dispatch, "select consume_dispatch(%s,'payload')", permit), "missing permit")
        one(cancel, "select request_cancel(%s)", orders[0])
    # A holds the pool. B processes the final receipt and must wait before touching quota.
    # Under the old ordering B holds the bucket while waiting on A, blocking A's reservation.
    pid = Queue()
    with ThreadPoolExecutor(max_workers=1) as executor:
        with transaction() as c:
            one(c, "select id from funding_pools where id=%s for no key update", pool)
            pending = executor.submit(finish_attempt, attempt, pid)
            other = pid.get(timeout=3)
            deadline = time.monotonic()+3
            while not one(c, "select pg_backend_pid()=any(pg_blocking_pids(%s))", other):
                check(time.monotonic()<deadline, "receipt did not contend for pool")
                time.sleep(.01)
            one(c, "select id from quota_buckets where id=%s for no key update nowait", bucket)
            one(c, "select reserve_dispatch(%s,%s,100000,'new')", orders[2], version)
        pending.result(timeout=5)
    with transaction() as c:
        one(c, "select request_cancel(%s)", orders[2])
        check(one(c, "select occupied from quota_buckets where id=%s", bucket)==0, "slot leaked")
        check(one(c, "select held_mu+spent_mu from funding_pools where id=%s", pool)==0, "funds leaked")
        check(one(c, "select count(*) from dispatch_queue where group_key=%s", RUN)==0, "stale queue")
        for view in ("wallet_drift", "admission_drift", "funding_drift", "quota_drift"):
            check(one(c, "select count(*) from "+view)==0, view)
    print("PASS skip concurrently canceled head and lock funding before quota during settlement")


if __name__ == "__main__":
    main()
