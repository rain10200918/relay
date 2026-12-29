// Start the local Go service before running this test. No task is submitted.
import { strict as assert } from 'node:assert'
import { spawn } from 'node:child_process'
const nuxt = spawn(process.execPath,['node_modules/nuxt/bin/nuxt.mjs','dev','--host','127.0.0.1','--port','18818','--no-fork'],{stdio:'inherit'})
const base='http://127.0.0.1:18818'
try {
  let health
  for(let n=0;n<45&&!health;n++){
    await new Promise(r=>setTimeout(r,500))
    try{
      const result=await fetch(base+'/healthz')
      if(result.ok) health=await result.json()
    }catch{}
    if(nuxt.exitCode!==null) break
  }
  assert.equal(health?.mode,'mock')
  const session=await fetch(base+'/__relay/session')
  const cookie=session.headers.get('set-cookie')?.split(';')[0]
  assert.ok(cookie)
  const models=await fetch(base+'/v1/models',{headers:{cookie}})
  assert.equal(models.status,200)
  const model=(await models.json()).data.find(item=>item.available&&item.media==='video')
  assert.ok(model)
  const quote=await fetch(base+'/v1/quotes',{
    headers:{cookie,origin:base,'Content-Type':'application/json'},
    method:'POST',body:JSON.stringify({model:model.id,prompt:'本地代理报价验证',resolution:model.resolutions[0],aspect_ratio:model.default_aspect_ratio,duration:model.min_duration,references:[]}),
  })
  assert.equal(quote.status,200)
  assert.ok((await quote.json()).authorized_mu>0)
  console.log('Nuxt 本地代理、会话、目录和报价通过。')
} finally {nuxt.kill('SIGTERM')}
