"""Exercise only loopback KOKO and StarCreate, with development storage if configured."""
from concurrent.futures import ThreadPoolExecutor
import json
import services
import argparse
import time
import urllib.request as http
import check
from check import uid, upload, request, call, root

PRODUCTS = {
    'happywan': ('KOKO-happywan-FLQZ-720p', 55),
    'seedance-2.6': ('KOKO-seedance-2.6', 60),
    'seedance-2.5': ('KOKO-seedance-2.5-full', 53),
}

def verify(multi=False, koko=False, guard=False, restart=False, cost=False):
    name, port = ('mfu',10510)
    if multi:
        name, port = ('mpk',10010)
    elif koko:
        name, port = ('mko',10110)
    elif guard:
        name, port = ('mgd',10910)
    elif cost:
        name, port = ('mnd',12210)
    folder = root/'.run'/name
    check.base=f'http://127.0.0.1:{port}'
    check.tokens=dict(l.split('=',1) for l in (folder/'.env').read_text().splitlines() if l.startswith('RELAY_'))
    mock=f'http://127.0.0.1:{port + (6 if multi else 1)}'
    lab=json.loads((folder/'.run/lab.json').read_text()) if multi else None
    key=lab['stations'][1]['key'] if multi else '0'*64
    def upstream(path):
        with http.urlopen(http.Request(mock+path,headers={'Authorization':'Bearer '+key}),timeout=8) as r:
            return json.load(r)
    assert call('/healthz')['mode']=='mock'
    if multi:
        # The isolated bearer-only admin gateway has its own port.
        check.base='http://127.0.0.1:10012'
        assert len(call('/control/lab'))==3
    status=call('/control/pokoo/availability')
    if multi: check.base='http://127.0.0.1:10010'
    enabled={x['platform']:x['id'] for x in status['items'] if x['approved']}
    assert enabled=={k:v[0] for k,v in PRODUCTS.items()},enabled
    assert all(x['category']=='video' and x['groupTag'] in ('HappyWan','Seedance 2.5','Seedance 2.6') for x in status['items'])
    models={m['id']:m for m in call('/v1/models')['data']}
    assert not any(k.startswith('pokoo-') for k in models) and {k for k,v in models.items() if v['media']=='video'}==set(PRODUCTS)
    assert {x['id']:x['points'] for x in upstream('/v1/models')['data']}=={x[0]:x[1] for x in PRODUCTS.values()}
    if not multi:
        for code,(up,points) in PRODUCTS.items():
            price=call('/control/quote',{'platform':code,'duration':20,'video_ms':[2150]})['data']
            assert {p['channel_code'] for p in price}=={'STC-01','POK-02'}
            price=[p for p in price if p['channel_code']=='POK-02']
            assert len(price)==1 and price[0]['model']==up and price[0]['currency']=='KOKO_POINTS'
            assert price[0]['cap_mu']==points*100_000
        assert {p['channel_code'] for p in call('/control/quote',{'platform':'seedance-2.5','duration':16})['data']}=={'STC-01'}
    pre=upstream('/v1/balance')['balance_points']
    before=upstream('/mock-stats') if multi else {}
    start=call('/v1/balance')
    for code,(up,points) in PRODUCTS.items():
        assert models[code]['available'] and models[code]['billing']=='per_second'
        for duration in (models[code]['min_duration'],models[code]['max_duration']):
            assert call('/v1/quotes',request(code,duration))['authorized_mu']==duration*500_000
    assert call('/v1/quotes',request('seedance-2.5',7))['authorized_mu']==3_500_000
    call('/v1/quotes',request('seedance-2.6',31),expected=(422,))
    call('/v1/quotes',request('happywan',46),expected=(422,))
    pic=upload(root/'backend/testdata/3.jpg','image/jpeg')
    video=upload(root/'backend/testdata/mock.mp4','video/mp4')
    refs=[pic,video]
    if (root/'.run/tone.wav').is_file():
        refs.append(upload(root/'.run/tone.wav','audio/wav'))
    items=[
        request('happywan',45,'明亮山谷，镜头缓缓升起。',refs),
        request('seedance-2.6',20,'[429] 海面上的微光。',refs),
        request('seedance-2.5',15,'[running] 积云缓慢流动。',refs),
        request('seedance-2.5',20,'[fail] 故障退款。'),
        request('happywan',15,'[balance] 余额不足。'),
        request('seedance-2.6',20,'[running]' if multi else '[noinvoice] 需要单独的账单。'),
    ]
    if not multi:
        items.append(request('seedance-2.6',10,'星创回归。'))
    else:
        # One extra set for each of seven additional, independently funded tenants.
        for i in range(1,8):
            for code in PRODUCTS: items.append(request(code,20,'跨租户回归 '+str(i)))
    # Force the Pokoo fallback via a definitive decline on StarCreate.
    # A 10 s control cannot select Pokoo because of the margin floor.
    for i,body in enumerate(items):
        if multi or i!=6:body['prompt']='[stc-reject] '+body['prompt']
    prices=[call('/v1/quotes',item)['authorized_mu'] for item in items]
    initial_by_tenant={t['name']:0 for t in lab['tenants']} if multi else {}
    work=[]
    for i,body in enumerate(items):
        tenant=lab['tenants'][0 if i<6 else 1+(i-6)//3]['key'] if multi else check.tokens['RELAY_API_KEY']
        work.append((body,uid(),tenant))
    def api(path,token,body=None,idem=None):
        req=http.Request(check.base+path,data=None if body is None else json.dumps(body).encode(),
                         headers={'Content-Type':'application/json','Authorization':'Bearer '+token})
        if idem:req.add_header('Idempotency-Key',idem)
        try:
            with http.urlopen(req,timeout=16) as reply:return json.load(reply)
        except http.HTTPError as e:raise RuntimeError((path,e.code,e.read()[:120]))
    def submit(w):
        body,idem,token=w
        return api('/v1/videos',token,body,idem)['id']
    if multi:
        for t in lab['tenants']:
            initial_by_tenant[t['name']]=api('/v1/balance',t['key'])
    with ThreadPoolExecutor(10) as pool:
        tasks=list(pool.map(submit,work*2))
    count=len(work)
    assert tasks[:count]==tasks[count:] and len(set(tasks))==count
    print('submitted',2*count,'unique',count,flush=True)
    call('/v1/videos',dict(items[0],duration=10),work[0][1],(409,))
    if multi and restart:
        # Wait until the simulator has replied, but before first scheduled poll.
        for _ in range(80):
            live=upstream('/mock-stats')
            in_flight={t['id']:t['points'] for t in live['tasks'] if t['state']=='submitting'}
            if in_flight: break
            time.sleep(.1)
        assert in_flight
        admin_socket=str(folder/'.run/manager.sock')
        services.command('restart','mock2',endpoint=admin_socket)
        after=upstream('/mock-stats')
        restored={t['id']:t['points'] for t in after['tasks']}
        assert all(restored.get(k)==v for k,v in in_flight.items())
        print('recovered',len(in_flight),'upstream tasks after Pokoo restart',flush=True)
    def finish(i):
        token=work[i][2]
        for _ in range(110):
            data=api('/v1/tasks/'+tasks[i],token)
            if data['status'] in ('failed','succeeded','canceled'):break
            time.sleep(1)
        success=i not in (3,4)
        assert data['status']==('succeeded' if success else 'failed'),(i,data['status'])
        expected=prices[i]
        assert data['held_mu']==0 and data['charged_mu']==(expected if success else 0),i
        if success:
            link=data['outputs'][0]['url']
            assert link.startswith(check.base+'/objects/')
            with http.urlopen(link,timeout=25) as r: assert r.read()==(root/'backend/testdata/mock.mp4').read_bytes()
        else:assert data['released_mu']==expected
        return data['charged_mu']
    with ThreadPoolExecutor(16) as pool:
        charged=list(pool.map(finish,range(count)))
    end=call('/v1/balance')
    assert end['held_mu']==start['held_mu'] and start['available_mu']-end['available_mu']==sum(charged[:6] if multi else charged)
    purchase=sum(PRODUCTS[x['model']][1] for i,x in enumerate(items) if i not in (3,4) and (multi or i!=6))
    assert pre-upstream('/v1/balance')['balance_points']==purchase
    summary={'orders':count,'submitted':2*count,'delivered':count-2,'failed':2,'reference_types':[x['type'] for x in refs],
        'pokoo_points':purchase,'pokoo_procurement_mu':purchase*100_000,'pokoo_customer_mu':sum(charged)-(0 if multi else 5_000_000)}
    if not multi:
        def orders():return {o['id']:o for o in call('/control/overview')['orders']}
        rows=orders()
        missing=rows[tasks[5]]
        assert missing['purchase_state']!='confirmed' and missing['revision']==0
        statement=dict(attempt_id=missing['attempt_id'],debit='60',refund='0',revision=1,source='pokoo-mock-'+uid())
        call('/control/reconcile',statement)
        call('/control/reconcile',statement)
        rows=orders()
        for i,body in enumerate(items):
            o=rows[tasks[i]]
            assert o['purchase_state']=='confirmed',(i,o['purchase_state'])
            if i==6:
                assert o['channel_code']=='STC-01' and o['currency']=='HAPPY_BEANS'
                continue
            up,points=PRODUCTS[body['model']]
            assert (o['channel_code'],o['currency'],o['upstream_model'])==('POK-02','KOKO_POINTS',up)
            assert o['purchase_mu']==(0 if i in (3,4) else points*100_000)
        assert float(rows[tasks[3]]['refund'])==53
        summary['estimate_then_invoice']=True
        summary['starcreate_regression']=True
    else:
        call('/v1/tasks/'+tasks[6],expected=(404,))
        stats=upstream('/mock-stats')
        seen={x['id'] for x in before['tasks']}
        stats['tasks']=[x for x in stats['tasks'] if x['id'] not in seen]
        assert stats['submits']-before['submits']==count and len(stats['tasks'])==count-1
        assert sum(x['references'] for x in stats['tasks'])==3*len(refs)
        retry=next(t for t in stats['tasks'] if t['scenario']=='429')
        assert retry['polls']==2 and retry['poll_ms'][1]-retry['poll_ms'][0]>=5000
        summary['retry_after_ms']=retry['poll_ms'][1]-retry['poll_ms'][0]
        summary['tenants']=8
        for t in lab['tenants']:
            previous=initial_by_tenant[t['name']]
            final=api('/v1/balance',t['key'])
            assert final['held_mu']==previous['held_mu']==0
            assert previous['available_mu']-final['available_mu']==sum(charged[i] for i,x in enumerate(work) if x[2]==t['key'])
        if restart:summary['restored_in_flight']=len(in_flight)
    print('PASS',summary)
    (folder/'.run/pokoo-results.json').write_text(json.dumps(summary,indent=2)+'\n')

if __name__=='__main__':
    if not __debug__:raise RuntimeError('assertions required')
    parser=argparse.ArgumentParser()
    lab=parser.add_mutually_exclusive_group()
    lab.add_argument('--multi', action='store_true')
    lab.add_argument('--koko', action='store_true')
    lab.add_argument('--cost', action='store_true', help='use costdemo on loopback port 12210')
    lab.add_argument('--guard', action='store_true', help='use guarddemo on loopback port 10910')
    parser.add_argument('--restart', action='store_true')
    args=parser.parse_args()
    if args.restart and not args.multi:
        parser.error('--restart requires --multi')
    verify(**vars(args))
