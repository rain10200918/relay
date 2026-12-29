"""独立的本地运营端演练，结束时恢复原开关，不向星创真实出口发送请求。"""
from check import call,request,wait,uid
import time
from decimal import Decimal
assert call('/healthz')['mode']=='mock'
view=lambda:call('/control/overview')
def quote(platform,duration,*refs):
    return call('/control/quote',dict(platform=platform,duration=duration,video_ms=list(refs)))['data']
assert quote('seedance-2.6',15)[0]['cap_mu']==525000
assert quote('seedance-2.6',16)[0]['cap_mu']==550000
assert quote('seedance-2.5',10,2100,3200)[0]['cap_mu']==411400
assert quote('happywan',20)[0]['cap_mu']==400000
assert quote('gpt-image-2.6',0)[0]['cap_mu']==10000
print('quote PASS')
start=view()
assert start['channel']['enabled'] and start['channel']['active']==0,'Run only on idle local stack'
pre=call('/v1/balance')
key=uid()
data=request('happywan',5,'[refund] 模拟上游退豆')
task=call('/v1/videos',data,key)
def order(t):
    return next(o for o in view()['orders'] if o['id']==t['id'])
for _ in range(60):
    if order(task)['upstream_id']: break
    time.sleep(.1)
assert order(task)['upstream_id']
try:
    call('/control/channel',{'enabled':False})
    assert not view()['channel']['enabled']
    call('/v1/videos',data,uid(),(503,))
    assert task['id']==call('/v1/videos',data,key)['id']
    t=wait(task)
    assert t['status']=='failed' and t['held_mu']==0 and t['released_mu']==2500000 and t['charged_mu']==0
    result=order(task)
    assert result['purchase_mu']==0 and Decimal(result['refund'])==Decimal(result['debit'])>0
finally:call('/control/channel',{'enabled':True})
assert view()['channel']['enabled']
print('pause + replay + old poll + provider refund PASS')
call('/control/sync',{})
t=wait(call('/v1/videos',request('seedance-2.6',10,'[reject] 模拟拒单'),uid()))
assert t['status']=='failed' and t['held_mu']==0
assert pre==call('/v1/balance')
print('reject and release PASS')
# 独立的测试账单修订。只改本次模拟单的上游成本，不能重复累计、不能动客户钱包。
t=wait(call('/v1/videos',request('happywan',5,'模拟采购账单更正'),uid()))
assert t['status']=='succeeded'
before=call('/v1/balance')
o=order(t);assert o['debit']=='10' or Decimal(o['debit'])==10
change=dict(attempt_id=o['attempt_id'],debit='10',refund='1',revision=2,source='local-test/'+uid())
for _ in range(2):call('/control/reconcile',change)
call('/control/reconcile',dict(change,refund='2'),expected=(409,))
call('/control/reconcile',dict(change,revision=3,refund='12'),expected=(422,))
assert order(t)['purchase_mu']==90000 and before==call('/v1/balance')
print('revision + conflict + excess refund PASS')

