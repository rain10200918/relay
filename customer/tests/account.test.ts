import { strict as assert } from 'node:assert'
import { test } from 'node:test'
import { keyFields, keyRequest, localExpiry, passwordProblem } from '../app/lib/account.ts'

test('新密钥仅授予模型查询，限额按整数微元保存',()=>{
  const initial=keyFields()
  assert.equal(keyRequest(initial).body,undefined)
  const fields={...initial,name:' demo ',limit:'12.000001'}
  assert.deepEqual(keyRequest(fields).body,{name:'demo',daily_limit:0,limit_mu:12000001,expires_at:null,scopes:['catalog']})
  assert.equal(keyRequest({...fields,scopes:[]}).body,undefined)
  assert.equal(keyRequest({...fields,name:' '}).body,undefined)
  assert.equal(keyRequest({...fields,limit:'0.000001'}).body?.limit_mu,1)
  assert.equal(keyRequest({...fields,limit:'1000000',daily:'10000000'}).body?.limit_mu,1e12)
  for(const limit of ['', '0.0000001','1.1111111','-0.1','1000000.000001','1e-5','NaN']){
    assert.equal(keyRequest({...fields,limit}).body,undefined,limit)
  }
  for(const daily of ['','-1','1.5','1e5','10000001']){
    assert.equal(keyRequest({...fields,daily}).body,undefined,daily)
  }
})
test('到期时间使用本地显示和 UTC 提交，拒绝无效或过期时间',()=>{
  const fields={...keyFields(),name:'test'}
  const iso='2028-08-15T07:02:09.000Z', expires=localExpiry(iso)
  assert.equal(keyRequest({...fields,expires},0).body?.expires_at,iso)
  assert.equal(keyRequest({...fields,expires},Date.parse(iso)).body,undefined)
  assert.equal(keyRequest({...fields,expires:'wrong'}).body,undefined)
})
test('密码按 Unicode 字符核验长度与两次输入，不修剪空格',()=>{
  for(const s of ['123456789','x'.repeat(129),'🚀'.repeat(9)]) assert.ok(passwordProblem(s,s))
  for(const s of ['123456789 ','x'.repeat(128),'🚀'.repeat(10)]) assert.equal(passwordProblem(s,s),'')
  assert.ok(passwordProblem('123456789 ','123456789'))
})
