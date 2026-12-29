"""并发提交 16 个不同订单，每单 4 个请求。仅在空闲本地模拟栈运行。"""
from concurrent.futures import ThreadPoolExecutor
from check import call, request, uid
from collections import Counter
import time

assert call('/healthz')['mode']=='mock'
overview=lambda: call('/control/overview')
start=overview()
assert start['channel']['enabled'] and start['channel']['active']==0
pre=call('/v1/balance')
assert pre['held_mu']==0
n=16
cases=[(uid(),request('seedance-2.6',5+i,'本地并发回归 %02d'%i)) for i in range(n)]
def send(i):
    key,body=cases[i]
    return call('/v1/videos',body,key)['id']
with ThreadPoolExecutor(24) as workers:
    ids=list(workers.map(send,list(range(n))*4))
assert len(set(ids))==n and ids[:n]*4==ids
ids=set(ids)
print('64 requests, 16 unique orders, 4 identical results per key',flush=True)
cap=start['channel']['capacity']
peak=0
canceled=None
for _ in range(400):
    view=overview()
    orders=[o for o in view['orders'] if o['id'] in ids]
    assert len(orders)==n
    peak=max(peak,view['channel']['active'])
    assert peak<=cap
    if not canceled and peak==cap:
        # 最后一笔仍在排队，取消后应解冻，不允许创建上游订单。
        queued=[o for o in orders if o['status']=='queued' and not o['attempt_id']]
        if queued:
            canceled=queued[0]['id']
            t=call('/v1/tasks/'+canceled+'/cancel',{})
            assert t['status']=='canceled' and t['released_mu']==t['authorized_mu']>0
    if all(o['status'] in ('canceled','succeeded','failed') for o in orders):break
    time.sleep(.3)
counts=Counter(o['status'] for o in orders)
print('peak',peak,'capacity',cap,'orders',counts)
assert canceled and counts=={'succeeded':n-1,'canceled':1}
assert all(o['held_mu']==0 for o in orders)
assert all(o['purchase_state']=='confirmed' and o['charged_mu']==o['authorized_mu'] and o['upstream_id'] for o in orders if o['id']!=canceled)
assert not next(o for o in orders if o['id']==canceled)['attempt_id']
assert len({o['upstream_id'] for o in orders if o['id']!=canceled})==n-1
post=call('/v1/balance')
assert post['held_mu']==0 and pre['available_mu']-post['available_mu']==sum(o['charged_mu'] for o in orders)
print('PASS queue, limits, cancellation, charge and release')
