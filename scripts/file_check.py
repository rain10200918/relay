"""本机上传协议检查。只写测试图，不创建额外生成订单。"""
from check import call,uid,root,base,u
from urllib.error import HTTPError
import concurrent.futures
assert call('/healthz')['mode']=='mock'

def exchange(url,method='GET',payload=None,headers=None):
    try:
        req=u.Request(url,data=payload,method=method,headers=headers or {})
        with u.urlopen(req,timeout=60) as r:return r.status,r.read()
    except HTTPError as e:return e.code,b''

assert exchange(base+'/v1/balance')[0]==401
assert exchange(base+'/control/overview')[0]==401
assert exchange(base+'/healthz',headers={'Origin':'http://example.invalid'})[0]==403
data=(root/'backend/testdata/3.jpg').read_bytes()
key=uid()
form=dict(filename='reference.jpg',size_bytes=len(data),content_type='image/jpeg')
def register(_):return call('/v1/files',form,key)
with concurrent.futures.ThreadPoolExecutor(6) as ex:
    grants=list(ex.map(register,range(6)))
assert len({g['file_id'] for g in grants})==1
g=grants[0]
item='/v1/files/'+g['file_id']
call('/v1/files',dict(form,size_bytes=len(data)+1),key,(409,))
call(item+'/complete',{},expected=(409,))
assert exchange(g['url'])[0]==403
assert exchange(g['url']+'f','PUT',data,g['headers'])[0]==403
assert exchange(g['url'],'PUT',bytes(len(data)),g['headers'])[0]==422
assert call(item)['status']=='pending'
with concurrent.futures.ThreadPoolExecutor(2) as ex:
    statuses=list(ex.map(lambda _:exchange(g['url'],'PUT',data,g['headers'])[0],range(2)))
assert sorted(statuses)==[200,409]
f=call(item+'/complete',{})
assert f['status']=='ready'
assert exchange(g['url'],'PUT',data,g['headers'])[0]==409
assert exchange(f['url'],headers={'Range':'bytes=7-98'})==(206,data[7:99])
assert exchange(f['url']+'f')[0]==403
assert exchange(f['url'])==(200,data)
print('PASS auth, signed methods, replay, media type, concurrent writes, byte ranges')
