"""在一个空闲的本地实例上，用一次真实进程重启验证同一模拟任务的恢复。
由外部调用者重启自己的进程。脚本本身不会停止任何进程。
"""
from check import call,request,wait,uid,root
import json,sys,time

assert call('/healthz')['mode']=='mock'
receipt=root/'.run/restart-check.json'
def order(id):
    return next(i for i in call('/control/overview')['orders'] if i['id']==id)
if sys.argv[1]=='prepare':
    channel=call('/control/overview')['channel']
    assert channel['enabled'] and not channel['active']
    body=request('happywan',24,'[202] 重启后继续查询同一任务')
    key=uid()
    t=call('/v1/videos',body,key)
    for _ in range(80):
        o=order(t['id'])
        if o['upstream_id']: break
        time.sleep(.1)
    assert o['upstream_id'] and o['status'] in ('processing','confirming')
    receipt.write_text(json.dumps([o['id'],o['upstream_id'],o['attempt_id'],key,body]))
    print('before restart',o['id'],o['status'],o['upstream_id'],flush=True)
elif sys.argv[1]=='verify':
    id,up,attempt,key,body=json.loads(receipt.read_text())
    t=wait({'id':id})
    assert t['status']=='succeeded' and t['held_mu']==0 and t['charged_mu']==12000000
    assert call('/v1/videos',body,key)['id']==id
    o=order(id)
    assert o['upstream_id']==up and o['attempt_id']==attempt
    assert o['purchase_mu']==400000 and o['purchase_state']=='confirmed'
    cursor='0'
    matches=[]
    while True:
        page=call('/v1/usage?after_seq='+cursor)['data']
        matches.extend(x for x in page if x['task_id']==id)
        if len(page)<100:break
        cursor=page[-1]['seq']
    assert len(matches)==1 and matches[0]['amount_mu']==12000000
    call('/v1/tasks/'+id+'/cancel',{},expected=(409,))
    call('/v1/usage?after_seq=-1',expected=(400,))
    print('PASS same provider ID, one charge, terminal cancel denied')
else:raise ValueError('prepare | verify')
