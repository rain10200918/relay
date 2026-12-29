"""A fully locked tenant must not starve another tenant in the same fair group."""
from uuid import uuid4

from test_support import RUN, check, guard, one, transaction


def enroll(c, model, name, quantum, count):
    tenant = one(c, "insert into tenants(name) values(%s) returning id", RUN+name)
    c.execute("insert into wallets(tenant_id) values(%s)", (tenant,))
    key = one(c, """insert into api_keys(tenant_id,key_prefix,key_digest,scopes,limits)
        values(%s,'demo',%s,array['generate'],'{}') returning id""", tenant, uuid4().bytes)
    one(c, "select credit_wallet(%s,%s,10000000)", tenant, RUN+name)
    position = one(c, """insert into fair_clients(group_key,tenant_id,quantum)
        values(%s,%s,%s) returning position""", RUN, tenant, quantum)
    orders = []
    for i in range(count):
        task = one(c, """select submit_order(%s,%s,%s,%s,'video','{"duration":5}')""",
                   tenant, key, RUN+name+str(i), model)
        one(c, "select enqueue_fair(%s,%s,1,now()-interval '1 minute'+%s*interval '1 second')",
            RUN, task, i)
        orders.append(task)
    return tenant, position, orders


def pick(expected):
    # A fresh transaction mirrors Worker committing even a null result.
    with transaction() as c:
        c.execute("set local lock_timeout='800ms'")
        got = one(c, "select pick_fair(%s)", RUN)
        check(got == expected, f"wrong fair result {got}, expected {expected}")
        if got:
            one(c, "select request_cancel(%s)", got)


def main():
    guard()
    with transaction() as c:
        model = one(c, "insert into models(code,media,capabilities) values(%s,'video','{}') returning id", RUN)
        sale = one(c, """insert into price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
            values(%s,'sale','mock',1,'{"billing":"per_video","unit_mu":100000}',now(),'fixture') returning id""",
            model)
        c.execute("insert into sales_bindings(model_id,price_id) values(%s,%s)", (model, sale))
        c.execute("insert into dispatch_groups(group_key,credit_cap) values(%s,8)", (RUN,))
        tenant_a, pos_a, orders_a = enroll(c, model, 'A', 3, 3)
        _, pos_b, orders_b = enroll(c, model, 'B', 1, 2)
        check(pos_a < pos_b, "unexpected position ordering")

    # After A draws one unit it normally gets the next two consecutive picks.
    pick(orders_a[0])
    with transaction() as blocker:
        blocker.execute("select id from tasks where tenant_id=%s and status='queued' for update", (tenant_a,))
        check(len(blocker.fetchall()) == 2, "partial lock fixture")
        for order_b in orders_b:
            # First skip interrupts continuing=true. Second skip crosses a round boundary.
            pick(None)
            with transaction() as c:
                c.execute("""select g.cursor_no,g.continuing,f.deficit
                    from dispatch_groups g join fair_clients f using(group_key)
                    where g.group_key=%s and f.tenant_id=%s""", (RUN, tenant_a))
                check(c.fetchone() == (pos_a, False, 2), "empty pick changed deficit or stuck on A")
                check(one(c, "select count(*) from dispatch_queue where tenant_id=%s", tenant_a) == 2,
                      "locked order was removed")
            pick(order_b)
    # The skipped tenant still gets its original orders after the lock clears.
    for task in orders_a[1:]:
        pick(task)
    with transaction() as c:
        check(one(c, "select count(*) from dispatch_queue where group_key=%s", RUN) == 0, "queue not empty")
        for view in ("wallet_drift", "admission_drift", "quota_drift", "funding_drift"):
            check(one(c, "select count(*) from "+view) == 0, view)
    print("PASS fully locked A preserves credit while B progresses, then A resumes in order")


if __name__ == "__main__":
    main()
