#!/usr/bin/env python3
"""素材并发演练，使用与 test_support.py 相同的隔离测试库设置和 psycopg2。

在已部署新版 01 至 10 的测试库中执行
python3 test_media.py。保留每批模拟数据，不访问真实对象或上游。
本脚本与 test_support.py 必须位于同一目录。要求 READ COMMITTED。
"""

from concurrent.futures import Future, ThreadPoolExecutor
from importlib.util import module_from_spec, spec_from_file_location
from pathlib import Path
from time import monotonic, sleep

import psycopg2


spec = spec_from_file_location("relay_test_support", Path(__file__).with_name("test_support.py"))
support = module_from_spec(spec)
spec.loader.exec_module(support)
check, one, transaction = support.check, support.one, support.transaction
RUN = support.RUN


def race(leader, follower, rejection=None):
    """让两个事务确实发生锁等待。只接受指定的业务拒绝，超时和死锁直接失败。"""
    follower_pid = Future()

    def contend():
        try:
            with transaction() as cur:
                follower_pid.set_result(one(cur, "SELECT pg_backend_pid()"))
                check(one(cur, "SHOW transaction_isolation") == "read committed", "须使用 READ COMMITTED")
                result = follower(cur)
                check(rejection is None, f"竞争方本应被拒绝，预期 {rejection}")
            return result
        except psycopg2.Error as err:
            if rejection is None or err.pgcode != "P0001" or err.diag.message_primary != rejection:
                raise
            return rejection

    with ThreadPoolExecutor(max_workers=1) as executor:
        with transaction() as cur:
            check(one(cur, "SHOW transaction_isolation") == "read committed", "须使用 READ COMMITTED")
            first = leader(cur)
            pending = executor.submit(contend)
            pid = follower_pid.result(timeout=5)
            deadline = monotonic() + 3  # 短于 04 的 5 秒 lock_timeout
            while not one(cur, "SELECT pg_backend_pid()=ANY(pg_blocking_pids(%s))", pid):
                if pending.done():
                    raise AssertionError(f"竞争方未等待持锁方就已返回 {pending.result()}")
                check(monotonic() < deadline, "没有观察到两个会话间的锁等待")
                sleep(0.01)
        # 确认后提交持锁事务，阻塞的另一方才能继续。
        return first, pending.result(timeout=12)


def fixtures(cur):
    model = one(cur, "INSERT INTO models(code,media,capabilities) VALUES (%s,'video','{}') RETURNING id", RUN)
    sale = one(cur, """INSERT INTO price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
                       VALUES (%s,'sale','demo',1,'{}',now(),'fixture') RETURNING id""", model)
    tenant, tasks = support.basket(cur, model, sale, "-media", 2)
    channel = one(cur, """INSERT INTO channels(code,supplier,adapter)
                          VALUES (%s,'demo','test') RETURNING id""", RUN)
    account = one(cur, """INSERT INTO accounts(channel_id,alias,secret_ref)
                          VALUES (%s,'demo','mock') RETURNING id""", channel)
    node = one(cur, """INSERT INTO storage_nodes(code,driver,endpoint,bucket,secret_ref,policy)
                       VALUES (%s,'mock','https://demo.invalid','demo','mock','{}') RETURNING id""", RUN)
    files = []
    for i in (1, 2):
        key = f"{RUN}/image-{i}.png"
        blob = one(cur, """INSERT INTO media_blobs(tenant_id,node_id,object_key,generation,sha256,
                           bytes,kind,mime,width,height,scope_key)
                           VALUES (%s,%s,%s,'v1',%s,512,'image','image/png',32,32,'fixture') RETURNING id""",
                   tenant, node, key, str(i) * 64)
        file_id = one(cur, """INSERT INTO media_files(tenant_id,node_id,object_key,purpose,state,blob_id,
                              bytes,mime,sha256,expires_at)
                              VALUES (%s,%s,%s,'input','ready',%s,512,'image/png',%s,now()+interval '1 hour')
                              RETURNING id""", tenant, node, key, blob, str(i) * 64)
        files.append((file_id, blob))
    variant = one(cur, """INSERT INTO media_variants(tenant_id,blob_id,recipe_digest,node_id,object_key,
                          generation,metadata,verified_at)
                          SELECT tenant_id,id,'original',node_id,object_key,generation,'{"bytes":512}',now()
                          FROM media_blobs WHERE id=%s RETURNING id""", files[0][1])
    return tenant, tasks, files, account, variant


def check_file(tenant, task, media, bind_first):
    file_id, blob = media

    def bind(cur):
        return one(cur, """INSERT INTO task_inputs(tenant_id,task_id,file_id,ordinal,role,media_type)
                           VALUES (%s,%s,%s,1,'reference_image','image') RETURNING blob_id""",
                   tenant, task, file_id)

    def remove(cur):
        return one(cur, """UPDATE media_files SET state='deleting'
                           WHERE tenant_id=%s AND id=%s AND state='ready' RETURNING state""", tenant, file_id)

    if bind_first:
        check(race(bind, remove, "file in use") == (blob, "file in use"), "已绑定文件被删除")
    else:
        check(race(remove, bind, "file unavailable") == ("deleting", "file unavailable"), "绑定了待删除文件")
    with transaction() as cur:
        cur.execute("""SELECT f.state,i.task_id,i.ordinal,i.blob_id,i.measured->>'bytes',i.released_at
                       FROM media_files f LEFT JOIN task_inputs i ON (i.tenant_id,i.file_id)=(f.tenant_id,f.id)
                       WHERE f.tenant_id=%s AND f.id=%s""", (tenant, file_id))
        expected = (("ready", task, 1, blob, "512", None) if bind_first
                    else ("deleting", None, None, None, None, None))
        check(cur.fetchall() == [expected], "文件状态、引用或不可变元数据与胜方不一致")


def check_cache(tenant, account, variant):
    def register(cur):
        cur.execute("""INSERT INTO provider_assets(tenant_id,account_id,namespace_key,variant_id,
                       state,lease_until,expires_at)
                       VALUES (%s,%s,'demo',%s,'uploading',now()+interval '1 minute',now()+interval '1 hour')
                       ON CONFLICT (tenant_id,account_id,namespace_key,variant_id)
                       WHERE state IN ('uploading','ready','unknown') DO NOTHING""", (tenant, account, variant))
        return cur.rowcount

    check(race(register, register) == (1, 0), "并发注册应仅有一个会话取得上传资格")
    with transaction() as cur:
        cur.execute("""SELECT id,state FROM provider_assets WHERE tenant_id=%s AND account_id=%s
                       AND namespace_key='demo' AND variant_id=%s""", (tenant, account, variant))
        rows = cur.fetchall()
        check(len(rows) == 1 and rows[0][1] == "uploading", "缓存记录重复或初始状态不符")
        cur.execute("UPDATE provider_assets SET state='unknown' WHERE id=%s", (rows[0][0],))
        check(register(cur) == 0, "远端结果待确认时不应取得第二次注册资格")


def main():
    with transaction() as cur:  # 每次连接都执行 04 的 guard 和数据库身份校验。
        print("隔离测试批次", RUN)
        tenant, tasks, files, account, variant = fixtures(cur)
    check_file(tenant, tasks[0], files[0], True)
    print("PASS 1  先绑定后删除，删除被拒绝，文件保持 ready 且仅一条有效引用")
    check_file(tenant, tasks[1], files[1], False)
    print("PASS 2  先标记删除后绑定，绑定被拒绝，文件保持 deleting 且无引用")
    check_cache(tenant, account, variant)
    print("PASS 3  并发登记同一素材，仅一方取得上传资格，远端结果未知时禁止重复登记")


if __name__ == "__main__":
    main()
