"""Exercise a hard outage and incompatible requests on isolated demo 10510, 10910 or 12210."""
import argparse
import check
import json
import time
from check import call, request, uid, root, wait

def run(guard=False, cost=False):
    assert __debug__
    base = root/'.run'/('mnd' if cost else 'mgd' if guard else 'mfu')
    check.base='http://127.0.0.1:'+('12210' if cost else '10910' if guard else '10510')
    check.tokens=dict(l.split('=',1) for l in (base/'.env').read_text().splitlines() if l.startswith('RELAY_'))
    assert call('/healthz')['mode']=='mock'
    overview=lambda:call('/control/overview')
    state=overview()
    if cost:
        assert state["dispatch_policy"] == "cost"
    assert state['channel']['enabled'] and state['pokoo_channel']['enabled']
    assert state['stats']['total']==state['stats']['success']+state['stats']['failed']
    before=call('/v1/balance')
    assert not before['held_mu']
    body=request('seedance-2.5',20,'云上山川，镜头缓慢拉远。')
    idem=uid()
    try:
        call('/control/channel',{'enabled':False})
        for wrong in [request('seedance-2.5',16),request('seedance-2.6',10)]:
            assert call('/v1/quotes',wrong,expected=(503,))['error']['code']=='route_unavailable'
            call('/v1/videos',wrong,uid(),(503,))
        assert call('/v1/balance')==before
        assert call('/v1/quotes',body)['authorized_mu']==10_000_000
        task=call('/v1/videos',body,idem)
        for _ in range(80):
            row=next(o for o in overview()['orders'] if o['id']==task['id'])
            if row['upstream_id']: break
            time.sleep(.25)
        assert row['channel_code']=='POK-02' and row['upstream_id']
    finally:
        call('/control/channel',{'enabled':True})
    assert call('/v1/videos',body,idem)['id']==task['id']
    assert call('/v1/quotes',request('seedance-2.5',16))['authorized_mu']==8_000_000
    delivered=wait(task)
    assert delivered['status']=='succeeded' and delivered['charged_mu']==10_000_000
    end=overview()
    settled=next(o for o in end['orders'] if o['id']==task['id'])
    assert settled['attempt_id']==row['attempt_id'] and settled['upstream_id']==row['upstream_id']
    assert settled['purchase_mu']==5_300_000 and settled['purchase_state']=='confirmed'
    balance=call('/v1/balance')
    assert before['available_mu']-balance['available_mu']==10_000_000 and not balance['held_mu']
    assert end['channel']['enabled'] and end['stats']['total']==state['stats']['total']+1
    result=dict(starcreate_paused=True,incompatible_orders_blocked=2,
                no_hold_for_invalid=True,restored_without_resubmit=True,
                fallback=settled['channel_code'],charged_mu=delivered['charged_mu'],purchase_mu=settled['purchase_mu'])
    (base/'.run/gate-results.json').write_text(json.dumps(result,indent=2)+'\n')
    print('PASS',result)
if __name__=='__main__':
    if not __debug__:raise RuntimeError('assertions required')
    parser=argparse.ArgumentParser()
    target=parser.add_mutually_exclusive_group()
    target.add_argument('--cost',action='store_true',help='use costdemo on loopback port 12210')
    target.add_argument('--guard',action='store_true',help='use guarddemo on loopback port 10910')
    run(**vars(parser.parse_args()))
