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
  assert.ok(health)
  const home=await fetch(base+'/')
  assert.equal(home.headers.get('set-cookie'),null)
  for (const path of ['auth/me','keys','balance','tasks','usage','files']) {
    const denied=await fetch(base+'/v1/'+path)
    assert.equal(denied.status,401,path)
    assert.equal(denied.headers.get('set-cookie')?.includes('Max-Age=0')??true,true)
  }
  console.log('Nuxt 本地代理未建立默认会话，请求租户数据需要登录。')
} finally {nuxt.kill('SIGTERM')}
