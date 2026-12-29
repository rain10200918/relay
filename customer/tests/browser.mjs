// Offline browser test. Requests never leave Playwright's route handler.
import { chromium } from 'playwright-core'
import { strict as assert } from 'node:assert'
import { readFile, mkdir } from 'node:fs/promises'
import { extname, resolve } from 'node:path'

const browser=await chromium.launch(process.env.CHROME_PATH?{executablePath:process.env.CHROME_PATH}:{channel:'chrome'})
try {
  const page=await browser.newPage({viewport:{width:1440,height:960}})
  page.setDefaultTimeout(5000)
  const files=[], errors=[], keys=[]
  const root=resolve('.output/public')
  const base='http://127.0.0.1:18080'
  const model={id:'seedance-2.6',name:'Seedance 2.6',media:'video',resolutions:['720p'],aspect_ratios:['16:9','9:16'],default_aspect_ratio:'16:9',min_duration:4,max_duration:30,max_images:30,max_videos:10,max_audios:10,unit_mu:500000,billing:'per_second',available:true}
  const image={...model,id:'gpt-image-2.6',name:'GPT Image 2.6',media:'image',resolutions:['1k'],max_videos:0,max_audios:0,unit_mu:200000,billing:'per_image'}
  const customerModel={
    ...model,source:'public',status:'available',unit_mu:undefined,billing:undefined,resolutions:['720p','1080P','2K'],
    sale_prices:[{resolution:'720P',billing:'per_second',unit_mu:120001},{resolution:'1080p',billing:'per_video',unit_mu:3300000}],
  }
  const customerImage={...image,source:'account',status:'listed',unit_mu:undefined,billing:undefined,
    sale_prices:[{resolution:'1K',billing:'per_image',unit_mu:0}]}
  const customerCalls=[]
  const now=new Date().toISOString()
  const profile={name:'用户甲',tenant_id:'tenant-1',id:'1',email:'member@example.test',enabled:true,role:'customer',max_outstanding:10,created_at:now}
  let member=null,registered
  page.on('pageerror',e=>{console.error(e.message); errors.push(e.message)})
  page.on('console',e=>{ if(e.type()==='warning') console.warn(e.text()) })
  await page.route('**/*',async route=>{
    const req=route.request()
    const {origin,pathname:path}=new URL(req.url())
    if(origin!==base) return route.abort()
    const data=body=>route.fulfill({json:body})
    if(path.startsWith('/v1/')) {
      customerCalls.push([req.method(),path])
      assert.equal(req.headers().authorization,undefined)
      if(path==='/v1/auth/register'){
        member={...profile,name:req.postDataJSON().name}
        return data({user:member,recovery_code:'recovery-once'})
      }
      if(path==='/v1/auth/login'){
        member={...profile,name:'用户乙',id:'2',tenant_id:'tenant-2'}
        return data({user:member})
      }
      if(path==='/v1/auth/reset'||path==='/v1/auth/password'){
        member=null
        return data({recovery_code:'new-recovery-once'})
      }
      if(!member) return route.fulfill({status:401,json:{error:{message:'登录后访问'}}})
      if(path==='/v1/auth/me') return data({user:member})
      if(path==='/v1/auth/logout') {member=null;return data({ok:true})}
      if(path==='/v1/auth/profile') {
        member.name=req.postDataJSON().name
        return data({user:member})
      }
      if(path==='/v1/keys'){
        if(req.method()==='GET') return data({data:keys})
        const key={id:'k1',prefix:'rel-',enabled:true,created_at:now,requests:0,today_requests:0,spent_mu:0,...req.postDataJSON()}
        keys.push(key)
        return data({key,secret:'secret-once'})
      }
      if(path==='/v1/keys/k1/update'){
        Object.assign(keys[0],req.postDataJSON())
        return data({key:keys[0]})
      }
      if(path==='/v1/keys/k1/revoke') {keys.splice(0,1);return data({ok:true})}
      if(path==='/v1/catalog') return data({fetched_at:now,warnings:[],data:[customerModel,customerImage]})
      if(path==='/v1/balance') return data({available_mu:1000000000,held_mu:0})
      if(path==='/v1/tasks') return data({data:[]})
      if(path==='/v1/usage') return data({data:[
        {seq:'1',entry_id:'a',task_id:null,model:null,kind:'credit',posted_at:now,amount_mu:1001000000},
        {seq:'2',entry_id:'b',task_id:null,model:null,kind:'debit',posted_at:now,amount_mu:1000000},
      ]})
      if(path==='/v1/files'){
        if(req.method()==='GET') return data({data:files})
        registered=req.postDataJSON()
        return data({url:'/v1/files/sample/content?expires=1&sig=test',file_id:'sample',method:'PUT',headers:{'Content-Type':'image/jpeg'}})
      }
      if(path==='/v1/files/sample/content') {
        if(req.method()==='PUT') return route.fulfill({status:200})
        return route.fulfill({body:await readFile(resolve(root,'photos/3.jpg')),contentType:'image/jpeg'})
      }
      if(path==='/v1/files/sample/complete'){
        files.push({...registered,file_id:'sample',url:'/v1/files/sample/content?expires=1&sig=test',status:'ready',created_at:now})
        return data(files[0])
      }
      errors.push('unexpected '+path)
      return route.abort()
    }
    const file=resolve(root,'.'+(path==='/'?'/index.html':path))
    if(!file.startsWith(root+'/')) return route.abort()
    const types={'.html':'text/html','.js':'text/javascript','.css':'text/css','.svg':'image/svg+xml','.png':'image/png','.jpg':'image/jpeg','.json':'application/json'}
    try{return await route.fulfill({body:await readFile(file),contentType:types[extname(file)]})}catch{return route.fulfill({status:404})}
  })
  await mkdir('.output/screens',{recursive:true})
  async function shot(name) {
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true,'横向溢出 '+name)
    if(process.env.SCREENSHOTS) await page.screenshot({path:'.output/screens/'+name+'.png',fullPage:true})
  }
  const button=name=>page.getByRole('button',{name,exact:true,disabled:false})
  const input=name=>page.getByLabel(name,{exact:true})
  const secret=page.getByTestId('secret')
  const password='offline-browser-test'
  const credentials=async()=>{
    await input('邮箱').fill(profile.email)
    await input('密码').fill(password)
  }
  const saved=async expected=>{
    assert.equal(await secret.innerText(),expected)
    await button('我已保存').click()
    await secret.waitFor({state:'detached'})
    assert.ok(!await page.evaluate(s=>JSON.stringify([sessionStorage,localStorage]).includes(s),expected))
  }
  await page.goto(base+'/?lab=1#keys')
  await button('登录').waitFor()
  await shot('login')
  assert.deepEqual(customerCalls,[['GET','/v1/auth/me']])
  await button('注册账号').click()
  await input('显示名').fill(profile.name)
  await credentials()
  await page.evaluate(()=>document.dispatchEvent(new Event('visibilitychange')))
  await input('确认密码').fill(password)
  await button('创建账号').click()
  await saved('recovery-once')
  await button('创建 API Key').click()
  await input('名称').fill('应用甲')
  await input('每日请求上限').fill('300')
  await input('累计消费上限（元）').fill('1.000001')
  await input('余额与账单').check()
  await shot('key-create')
  await button('确认创建').click()
  await saved('secret-once')
  assert.deepEqual(keys[0].scopes,['catalog','billing'])
  assert.equal(keys[0].limit_mu,1000001)
  await page.reload()
  await button('编辑').click()
  await input('启用此密钥').uncheck()
  await button('保存修改').click()
  await page.getByText('已停用').waitFor()
  assert.equal(keys[0].enabled,false)
  await page.setViewportSize({width:390,height:844})
  await shot('keys-mobile')
  await button('吊销').click()
  await button('确认吊销').click()
  await page.getByText('还没有 API Key').waitFor()
  await page.setViewportSize({width:1440,height:960})
  await page.goto(base+'/?lab=1#studio')
  await page.getByRole('button',{name:'付费生成未开放'}).waitFor()
  assert.ok(await page.getByRole('button',{name:'付费生成未开放'}).isDisabled())
  await shot('studio')
  await button('用作参考图').first().click()
  await page.getByText('已就绪',{exact:true}).waitFor()
  const prompt=page.getByRole('textbox',{name:'提示词'})
  await prompt.fill('参考 @')
  await page.getByRole('option',{name:/@图片1/}).click()
  assert.equal((await prompt.inputValue()).trim(),'参考 @图片1')
  const specs=page.getByRole('dialog',{name:'画面比例和分辨率'})
  for(const size of [{width:390,height:844},{width:1280,height:800}]) {
    await page.setViewportSize(size)
    for(const hash of ['profile','tasks','billing','models','guide','keys','studio']){
      await page.goto(base+'/?lab=1#'+hash)
      if(hash==='billing') await page.getByText('账户调减').waitFor()
      await page.waitForTimeout(120)
      await shot(size.width+'-'+hash)
    }
  }
  await page.emulateMedia({reducedMotion:'reduce'})
  await page.goto(base+'/#models')
  const videoCard=page.getByRole('article').filter({hasText:customerModel.name})
  await videoCard.getByText('¥1.20001',{exact:true}).waitFor()
  await button(customerModel.name+' 试算时长').click()
  await button('12 秒').click()
  await videoCard.getByText('¥1.440012',{exact:true}).waitFor()
  await videoCard.getByRole('button',{name:/1080P/}).click()
  await videoCard.getByText('¥3.30',{exact:true}).waitFor()
  await shot('retail-models-desktop')
  await page.setViewportSize({width:390,height:844})
  await shot('retail-models')
  await videoCard.getByRole('button',{name:'编辑草稿'}).click()
  await page.getByText('预估 ¥3.30/条 × 1 条 = ¥3.30').waitFor()
  assert.equal(await button('生成时长').innerText(),'12s')
  assert.ok(await page.getByRole('button',{name:'付费生成未开放'}).isDisabled())
  await button('画面比例和分辨率').click()
  await specs.getByRole('button',{name:/2K/}).click()
  assert.equal(await button('本次费用预估').innerText(),'未定价')
  await specs.getByRole('button',{name:/720P/}).click()
  await page.keyboard.press('Escape')
  await page.getByText('预估 ¥0.120001/秒 × 12 秒 = ¥1.440012').waitFor()
  await shot('retail-studio')
  await button('生成类型').click()
  await button('图片生成').click()
  await page.getByText('预估 ¥0.00/张 × 1 张 = ¥0.00').waitFor()
  await shot('retail-image')
  await page.goto(base+'/#guide')
  await page.getByText(/"sale_prices"/).waitFor()
  await page.goto(base+'/#profile')
  await input('显示名').fill('修改之后')
  await button('保存修改').click()
  await page.getByText('显示名已更新').waitFor()
  await button('退出登录').click()
  await button('登录').waitFor()
  await button('忘记密码').click()
  await input('邮箱').fill(profile.email)
  await input('恢复码').fill('recovery-once')
  await input('新密码').fill(password)
  await input('确认密码').fill(password)
  await button('重置密码').click()
  await saved('new-recovery-once')
  await credentials()
  await button('登录').click()
  await prompt.waitFor()
  assert.equal(await prompt.inputValue(),'')
  assert.ok(!(await page.locator('body').innerText()).includes('修改之后'))
  await page.goto(base+'/#profile')
  await input('当前密码').fill(password)
  await input('新密码').fill(password+'2')
  await input('确认新密码').fill(password+'2')
  await button('更新密码').click()
  await saved('new-recovery-once')
  await button('登录').waitFor()
  await credentials()
  await button('登录').click()
  await prompt.waitFor()
  await prompt.fill('private draft')
  // Simulate another tab replacing the active cookie. The page must not
  // combine the new tenant's session with this tenant's draft.
  member={...profile}
  await page.evaluate(()=>window.dispatchEvent(new StorageEvent('storage',{key:'relay.auth.changed'})))
  await page.waitForFunction(()=>document.querySelector('textarea[aria-label=提示词]')?.value==='')
  await page.goto(base+'/#profile')
  assert.equal(await input('显示名').inputValue(),profile.name)
  member=null
  await page.goto(base+'/#tasks')
  await button('登录').waitFor()
  assert.deepEqual(errors,[])
  console.log('离线界面检查通过，覆盖登录注册、恢复、密码与资料、密钥管理、会话失效、账单、售价试算、素材引用及移动端布局。')
} finally {await browser.close()}
