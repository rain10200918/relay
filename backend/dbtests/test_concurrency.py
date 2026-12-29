#!/usr/bin/env python3
"""在 run_checks.sh 创建的新库中，多个独立事务同步起跑。全程不调用 HTTP。"""
from test_support import guard,one,transaction as tx,check,RUN
from concurrent.futures import ThreadPoolExecutor
from threading import Barrier
from uuid import uuid4
import psycopg2

def concurrent(actions,allowed=()):
    gate=Barrier(len(actions),timeout=12)
    def worker(func):
        try:
            with tx() as c:
                gate.wait()
                value=func(c)
            return value
        except psycopg2.Error as e:
            if e.pgcode=='P0001' and e.diag.message_primary in allowed: return 'denied'
            raise
    with ThreadPoolExecutor(max_workers=len(actions)) as executor:
        return list(executor.map(worker,actions))

def buyer(c,n):
    t=one(c,"insert into tenants(name,max_outstanding) values(%s,1) returning id",RUN+str(n))
    c.execute("insert into wallets(tenant_id) values(%s)",(t,))
    k=one(c,"insert into api_keys(tenant_id,key_prefix,key_digest,scopes,limits) values(%s,'demo',%s,array['generate'],'{}') returning id",t,uuid4().bytes)
    one(c,"select credit_wallet(%s,%s,40000000)",t,RUN+str(n))
    return t,k

guard()
with tx() as c:
    model=one(c,"insert into models(code,media,capabilities) values(%s,'video','{}') returning id",RUN)
    sale,buy=[one(c,"""insert into price_versions(model_id,side,rule_code,revision,terms,valid_from,source)
      values(%s,%s,'mock',1,jsonb_build_object('billing','per_video','unit_mu',%s::int),now(),'fixture') returning id""",
        model,side,amt) for side,amt in [('sale',10000000),('buy',7500000)]]
    c.execute("insert into sales_bindings(model_id,price_id) values(%s,%s)",(model,sale))
    ch=one(c,"insert into channels(code,supplier,adapter) values(%s,'mock','mock') returning id",RUN)
    pool=one(c,"insert into quota_buckets(code,kind,max_active) values(%s,'pool',2) returning id",RUN)
    funds=one(c,"insert into funding_pools(code,approved_mu) values(%s,10000000) returning id",RUN)
    node=one(c,"insert into storage_nodes(code,driver,endpoint,bucket,secret_ref,policy) values(%s,'mock','https://mock.invalid','out','nil','{}') returning id",RUN)
    tenants=[]; keys=[]; versions=[]
    for i in range(2):
        t,k=buyer(c,i); tenants.append(t);keys.append(k)
        ac=one(c,"insert into accounts(channel_id,alias,secret_ref) values(%s,%s,'nil') returning id",ch,str(i))
        c.execute("insert into purchase_accounts(account_id,pool_id) values(%s,%s)",(ac,funds))
        r=one(c,"insert into routes(model_id,channel_id,account_id,lane) values(%s,%s,%s,'standard') returning id",model,ch,ac)
        v=one(c,"""insert into route_versions(route_id,model_id,revision,upstream_model,endpoint,adapter_revision,features,price_id)
            values(%s,%s,1,'demo','https://example.invalid','1','{}',%s) returning id""",r,model,buy)
        c.execute("insert into route_limits values(%s,%s)",(v,pool))
        c.execute("insert into route_health(version_id,breaker,observed_at,price_checked_at,stats) values(%s,'closed',now(),now(),'{}')",(v,))
        c.execute("update routes set state='active',current_version=%s where id=%s",(v,r))
        versions.append(v)
def submit(i,idem):
    return lambda c:one(c,"""select submit_order(%s,%s,%s,%s,'video','{"duration":10}')""",tenants[i],keys[i],idem,model)
same=concurrent([submit(0,'same') for _ in range(12)])
check(len(set(same))==1,'同键产生多个订单')
different=concurrent([submit(1,'order'+str(i)) for i in range(8)],['tenant backlog full'])
check(different.count('denied')==7,'入场超限')
orders=[same[0],next(x for x in different if x!='denied')]
print('PASS T1 12 连接同键得到同一订单，8 连接竞争单租户最后一个在途名额只有 1 单受理')
def reserve(i):
    return lambda c:one(c,"select reserve_dispatch(%s,%s,7500000,'f')",orders[i],versions[i])
def check_totals(c,quantity,held):
    check(one(c,"select occupied from quota_buckets where id=%s",pool)==quantity,'并发池错误')
    check(one(c,"select held_mu from funding_pools where id=%s",funds)==held,'资金占用错误')
    for view in ['wallet_drift','admission_drift','quota_drift','funding_drift']:
        check(one(c,'select count(*) from '+view)==0,view)
pick=concurrent([reserve(0),reserve(1)],['funding budget exhausted or paused'])
check(pick.count('denied')==1,'突破采购金额')
w=1-pick.index('denied'); a=pick[w]; t=tenants[w];o=orders[w]
with tx() as c:
    check_totals(c,1,7500000)
    check(one(c,'select count(*) from attempts where task_id=%s',orders[1-w])==0,'占位回滚不完整')
    check(one(c,'select request_cancel(%s)',o)=='canceled','未发取消')
    check_totals(c,0,0)
    orders[w]=submit(w,'second')(c)
    c.execute('update funding_pools set approved_mu=30000000 where id=%s',(funds,))
    c.execute('update quota_buckets set max_active=1 where id=%s',(pool,))
print('PASS T2a 两个账号共 10 元预算，各 7.50 元只有一方成功，失败方未残留，取消后两种预占均归零')
pick=concurrent([reserve(0),reserve(1)],['quota exhausted: '+pool])
check(pick.count('denied')==1,'突破共享并发池')
w=1-pick.index('denied'); a=pick[w]; t=tenants[w];o=orders[w]
def allow(c,a):
    f=one(c,"select claim_send(%s,'worker')",a)
    return one(c,"select authorize_dispatch(%s,'worker',%s)",a,f)
with tx() as c:
    check_totals(c,1,7500000)
    permit=allow(c,a)
check(permit is not None,'许可缺失')
results=concurrent([lambda c:one(c,"select consume_dispatch(%s,'f')",permit) for _ in range(8)])
check(len([v for v in results if v])==1,'发单许可重复消费')
with tx() as c:
    one(c,"select converge_dispatch(%s,'a','unknown','mock-timeout')",a)
    check_totals(c,1,7500000)
    check(one(c,'select count(*) from unknown_exposure where pool_id=%s and exposure_mu=7500000',funds)==1,'未知敞口漏记')
    one(c,"select converge_dispatch(%s,'b','succeeded','mock-result','id-one')",a)
    check_totals(c,0,7500000)
    check(one(c,'select status from tasks where id=%s',o)=='transferring','未进入转存')
    c.execute("""insert into media_files(tenant_id,task_id,node_id,object_key,purpose,ordinal,state,bytes,sha256,mime,duration_ms)
       values(%s,%s,%s,%s,'output',1,'ready',8000,repeat('b',64),'video/mp4',10000)""",(t,o,node,RUN))
print('PASS T2b 共享最后一个名额，8 连接仅消费一次许可。未知保留两种额度，成功释放并发且保留未结资金')
captures=concurrent([lambda c:one(c,"select settle_delivery(%s,%s)",t,o) for _ in range(5)])
check(len(set(captures))==1,'交付重复扣款')
def correct(c):return one(c,"select confirm_procurement(%s,7200000,1,%s)",a,RUN+'bill')
def estimate(c):return one(c,"select estimate_procurement(%s,7100000,1,%s)",a,RUN+'estimate')
concurrent([estimate,correct,correct])
with tx() as c:
    check_totals(c,0,0)
    check(one(c,"select sum(delta_mu) from purchase_entries where attempt_id=%s",a)==7200000,'乱序采购成本错误')
    check(one(c,"select spent_mu from funding_pools where id=%s",funds)==7200000,'已耗错误')
    high=one(c,"select seq from wallets where tenant_id=%s",t)
    check(one(c,"select count(*) from usage_increment(%s,0,%s,50)",t,high)==1,'首批对账错误')
    one(c,"select refund_order(%s,%s,%s,1200000)",t,o,RUN+'ref')
    check(one(c,"select count(*) from usage_increment(%s,0,%s,50)",t,high)==1,'快照变化')
    check(one(c,"select amount_mu from usage_increment(%s,%s,%s,50)",t,high,high+1)==1200000,'遗漏退款')
    b=reserve(1-w)(c); p=allow(c,b)
print('PASS T3/T4 5 方同时结算仅 1 笔，暂估与账单并发净额 7.20 元，固定序号快照和退款增量正确')
def refund(i):
    return lambda c:one(c,"select refund_order(%s,%s,%s,5000000)",t,o,RUN+'ref'+str(i))
partial=concurrent([refund(1),refund(2)],['refund above remaining capture or zero'])
check(partial.count('denied')==1,'退款上限')
cancel,send=concurrent([lambda c:one(c,"select request_cancel(%s)",orders[1-w]),lambda c:one(c,"select consume_dispatch(%s,'f')",p)])
check((cancel=='pending' and send is not None) or (cancel=='canceled' and send is None),'已释放仍可出站')
with tx() as c:
    if send:
        check_totals(c,1,7500000)
        one(c,"select converge_dispatch(%s,'c','canceled','confirmed')",b)
        one(c,"select confirm_procurement(%s,0,1,%s)",b,RUN+'void')
    check_totals(c,0,0)
    check(one(c,'select sum(outstanding) from tenants')==0,'未结订单计数错误')
print('PASS 并发退款只放行 1 笔，取消与许可消费竞争结果',cancel,'，最终四类账目和配额核对无差异')
