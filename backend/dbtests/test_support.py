#!/usr/bin/env python3
"""PostgreSQL 并发回归演示。先在隔离测试库导入 01 至 10。

显式设置 PGHOST（当前用户私有的 Unix socket 目录）、PGPORT、PGUSER、
PGDATABASE（以 relay_test 开头）。依赖 psycopg2。每次使用独立标识，保留测试记录。
"""

import os
import re
import stat
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing, contextmanager
from pathlib import Path
from threading import Barrier
from uuid import uuid4

import psycopg2


RUN = "race-" + uuid4().hex


def check(ok, msg):
    if not ok:
        raise AssertionError(msg)


def guard():
    host, port, user, db = (os.environ.get("PG" + k, "") for k in ("HOST", "PORT", "USER", "DATABASE"))
    check(re.fullmatch(r"relay_test[A-Za-z0-9_]*", db), "仅允许 relay_test 开头的隔离测试库")
    check(user and port.isdigit() and 0 < int(port) < 65536, "须设置 PGUSER、PGPORT")
    check(not any(os.environ.get(k) for k in ("PGSERVICE", "PGHOSTADDR", "PGOPTIONS")),
          "请清除 PGSERVICE、PGHOSTADDR、PGOPTIONS 后再运行")
    check(Path(host).is_absolute() and "," not in host, "PGHOST 必须为单个 Unix socket 目录")
    folder = Path(host).resolve(strict=True)
    meta = folder.stat()
    check(folder.is_dir() and meta.st_uid == os.geteuid() and meta.st_mode & 0o077 == 0,
          "PGHOST 目录需由当前账号持有，且不允许组或其他用户访问，建议权限 0700")
    sock = (folder / (".s.PGSQL." + port)).lstat()
    check(stat.S_ISSOCK(sock.st_mode) and sock.st_uid == meta.st_uid, "需使用当前用户的本地测试实例")
    return db, user, port


def one(cur, sql, *args):
    cur.execute(sql, args)
    return cur.fetchone()[0]


@contextmanager
def transaction():
    expected = guard()
    with closing(psycopg2.connect("")) as conn, conn, conn.cursor() as cur:
        cur.execute("SELECT current_database(), session_user, current_setting('port'), inet_server_addr()")
        check(cur.fetchone() == expected + (None,), "拒绝非预期数据库连接")
        cur.execute("SET LOCAL search_path = pg_catalog, relay")
        cur.execute("SET LOCAL lock_timeout = '5s'")
        cur.execute("SET LOCAL statement_timeout = '12s'")
        yield cur


def race(left, right, rejection):
    """两条独立连接在事务中同步起跑。死锁、锁超时、语法和约束错误均会直接报错。"""
    barrier = Barrier(2, timeout=10)

    def run(action):
        try:
            with transaction() as cur:
                barrier.wait()
                result = action(cur)
            return result, None
        except psycopg2.Error as err:
            if err.pgcode != "P0001" or err.diag.message_primary != rejection:
                raise
            return None, err.diag.message_primary

    with ThreadPoolExecutor(max_workers=2) as executor:
        outcomes = list(executor.map(run, (left, right)))
    winners = [i for i, (value, error) in enumerate(outcomes) if error is None and value]
    check(len(winners) == 1 and outcomes[1 - winners[0]][1] is not None,
          f"应一笔成功、一笔明确拒绝，实际为 {outcomes}")
    i = winners[0]
    return i, outcomes[i][0]


def post(cur, tenant, task, ref, kind, amount):
    return one(cur, "SELECT relay.post_wallet(%s,%s,%s,%s,%s)", tenant, task, RUN + ref, kind, amount)


def basket(cur, model, sale, name, count, inputs=1):
    tenant = one(cur, "INSERT INTO tenants(name) VALUES (%s) RETURNING id", RUN + name)
    cur.execute("INSERT INTO wallets(tenant_id) VALUES (%s)", (tenant,))
    key = one(cur, """INSERT INTO api_keys(tenant_id,key_prefix,key_digest,scopes,limits)
                      VALUES (%s,'demo',%s,ARRAY['generate'],'{}') RETURNING id""", tenant, uuid4().bytes)
    post(cur, tenant, None, name + "-credit", "credit", 10_000_000)
    tasks = [one(cur, """INSERT INTO tasks(tenant_id,key_id,idem_key,request_digest,model_id,
                              operation,params,sale_id,quote,deadline,input_count,stage)
                         VALUES (%s,%s,%s,%s,%s,'video','{}',%s,'{}',now()+interval '1 hour',%s,'preparing_inputs')
                         RETURNING id""", tenant, key, RUN + str(i), uuid4().hex, model, sale, inputs)
             for i in range(count)]
    return tenant, tasks


def wallet(cur, tenant, available, held, expected_seq):
    cur.execute("SELECT available_mu,held_mu,seq FROM wallets WHERE tenant_id=%s", (tenant,))
    check(cur.fetchone() == (available, held, expected_seq), "钱包余额或流水序号错误")
    cur.execute("""SELECT seq,delta_available_mu,delta_held_mu,after_available_mu,after_held_mu
                   FROM wallet_entries WHERE tenant_id=%s ORDER BY seq""", (tenant,))
    a = h = seq = 0
    for n, da, dh, after_a, after_h in cur.fetchall():
        a, h, seq = a + da, h + dh, seq + 1
        check((seq, a, h) == (n, after_a, after_h) and min(a, h) >= 0, "流水逐笔回放不一致")
    check((a, h, seq) == (available, held, expected_seq), "流水汇总与钱包不一致")
    check(one(cur, "SELECT coalesce(sum(amount_mu),0) FROM holds WHERE tenant_id=%s AND state='open'",
              tenant) == h, "未终结预占合计与冻结额不一致")


