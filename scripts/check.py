"""Local integration tests, isolated mock provider only. No cloud provider keys."""
import json,urllib.request as u,urllib.error,uuid,time,hashlib,concurrent.futures,subprocess
from pathlib import Path
root=Path(__file__).resolve().parent.parent
tokens=dict(l.split("=",1) for l in (root/'.env').read_text().splitlines() if l.startswith('RELAY_')) if (root/'.env').is_file() else {}
base='http://127.0.0.1:8810'
def call(path,body=None,key=None,expected=(200,201,202)):
    headers={'Authorization':'Bearer '+tokens['RELAY_ADMIN_KEY' if path.startswith('/control') else 'RELAY_API_KEY'],'Content-Type':'application/json'}
    if key:headers['Idempotency-Key']=key
    req=u.Request(base+path,data=None if body is None else json.dumps(body,ensure_ascii=False).encode(),headers=headers)
    try:
        with u.urlopen(req,timeout=45) as r: status=r.status;data=r.read()
    except urllib.error.HTTPError as err: status=err.code;data=err.read()
    assert status in expected,(path,status,data[:320])
    return json.loads(data) if data else {}
def uid():return str(uuid.uuid4())
def upload(src,mime):
    data=src.read_bytes()
    reg=call('/v1/files',dict(filename=src.name,content_type=mime,size_bytes=len(data)),uid())
    assert reg['url'].startswith(base+'/objects/')
    put=u.Request(reg['url'],data=data,method='PUT',headers=reg['headers'])
    with u.urlopen(put,timeout=80) as r:assert r.status==200
    f=call('/v1/files/'+reg['file_id']+'/complete',{})
    assert f['status']=='ready'
    assert call('/v1/files/'+reg['file_id']+'/complete',{})['id']==reg['file_id']
    with u.urlopen(f['url'],timeout=40) as r: assert r.read()==data
    print('S3 roundtrip',f['content_type'],len(data),f['duration_ms'],flush=True)
    kind=mime.split('/')[0]
    return dict(type=kind,role='reference_'+kind,file_id=f['id'])
def wait(task):
    last=None
    for _ in range(120):
        item=call('/v1/tasks/'+task['id'])
        if item['status']!=last:
            last=item['status'];print(f"{item['id'][:8]} {last} {item['held_mu']} {item['charged_mu']} {item['released_mu']}",flush=True)
        if last in ('failed','canceled','succeeded'): return item
        time.sleep(1)
    raise TimeoutError(task['id'])
def request(model,duration=10,prompt='山间日出，镜头缓慢前推。',refs=None):
    image=model=='gpt-image-2.6'
    return dict(model=model,prompt=prompt,resolution='1k' if image else '720p',aspect_ratio='1:1' if image else '16:9',route_class='standard',references=refs or [],**({'count':1} if image else {'duration':duration}))
def main():
    assert call('/healthz')['mode']=='mock'
    models=call('/v1/models')['data'];print('models',[(m['id'],m['available']) for m in models])
    assert len(models)==4
    assert len(call('/control/overview')['models'])==17
    initial=call('/v1/balance')
    pic=upload(root/'backend/testdata/3.jpg','image/jpeg')
    video=upload(root/'backend/testdata/mock.mp4','video/mp4')
    audio=root/'.run/tone.wav'
    subprocess.run(['ffmpeg','-nostdin','-loglevel','error','-y','-f','lavfi','-i','sine=duration=1',str(audio)],check=True)
    sound=upload(audio,'audio/wav')
    form=request('seedance-2.6',16,'参考三种素材，生成沙丘的延时摄影。',[pic,video,sound])
    quote=call('/v1/quotes',form);print('quote',quote)
    assert quote['authorized_mu']==8500000
    call('/v1/videos',dict(form,max_charge_mu=1),uid(),(409,))
    key=uid();form['max_charge_mu']=quote['authorized_mu']
    with concurrent.futures.ThreadPoolExecutor(8) as ex:
        batch=list(ex.map(lambda _:call('/v1/videos',form,key),range(8)))
    assert len({t['id'] for t in batch})==1
    print('concurrent replays 8 -> 1',flush=True)
    call('/v1/videos',dict(form,duration=15),key,(409,))
    jobs=[batch[0],call('/v1/images/generations',request('gpt-image-2.6',refs=[pic]),uid()),call('/v1/videos',request('seedance-2.5',10,'[429] 模拟第一次轮询限流',[video]),uid()),call('/v1/videos',request('happywan',5,'[fail] 失败解冻'),uid()),call('/v1/videos',request('seedance-2.6',10,'[202] 原单查证'),uid())]
    with concurrent.futures.ThreadPoolExecutor(5) as ex: results=list(ex.map(wait,jobs))
    for i,item in enumerate(results):
        assert item['held_mu']==0 and item['status']==('failed' if i==3 else 'succeeded'),item['status']
        if i==3: assert item['released_mu']==2500000 and item['charged_mu']==0;continue
        with u.urlopen(item['outputs'][0]['url'],timeout=45) as r: b=r.read()
        assert b==(root/'backend/testdata'/('3.jpg' if i==1 else 'mock.mp4')).read_bytes()
        print(item['operation'],'verified',len(b),hashlib.sha256(b).hexdigest()[:12])
    final=call('/v1/balance')
    assert final['held_mu']==initial['held_mu'] and initial['available_mu']-final['available_mu']==sum(t['charged_mu'] for t in results)
    cursor='0'
    charges=[]
    while True:
        page=call('/v1/usage?after_seq='+cursor)['data']
        charges.extend(x for x in page if x['task_id']==batch[0]['id'])
        if len(page)<100:break
        cursor=page[-1]['seq']
    assert len(charges)==1
    ops=call('/control/overview')
    for i,t in enumerate(results):
        o=next(o for o in ops['orders'] if o['id']==t['id'])
        print('settled',o['upstream_model'],o['beans'],o['purchase_mu'],o['purchase_state'],o['poll_count'])
        assert o['purchase_state']=='confirmed'
        assert o['purchase_mu']==[550000,10000,363000,0,350000][i]
    print('PASS local video/image/reference/idempotency/reconciliation')
if __name__=='__main__':main()
