// Offline browser test. Requests never leave Playwright's route handler.
import { chromium } from 'playwright-core'
import { strict as assert } from 'node:assert'
import { readFile, mkdir } from 'node:fs/promises'
import { extname, resolve } from 'node:path'

const browser=await chromium.launch(process.env.CHROME_PATH?{executablePath:process.env.CHROME_PATH}:{channel:'chrome'})
try {
  const page=await browser.newPage({viewport:{width:1440,height:960}})
  page.setDefaultTimeout(5000)
  const files=[], tasks=[], submissions=[], errors=[]
  const root=resolve('.output/public')
  const base='http://127.0.0.1:18080'
  const model={id:'seedance-2.6',name:'Seedance 2.6',media:'video',resolutions:['720p'],aspect_ratios:['16:9','9:16'],default_aspect_ratio:'16:9',min_duration:4,max_duration:30,max_images:30,max_videos:10,max_audios:10,unit_mu:500000,billing:'per_second',available:true}
  const image={...model,id:'gpt-image-2.6',name:'GPT Image 2.6',media:'image',resolutions:['1k'],max_videos:0,max_audios:0,unit_mu:200000,billing:'per_image'}
  page.on('pageerror',e=>{console.error(e.message); errors.push(e.message)})
  page.on('console',e=>{ if(e.type()==='warning') console.warn(e.text()) })
  let registered, retry=true, tries=0
  await page.route('**/*',async route=>{
    const req=route.request()
    const {origin,pathname:path}=new URL(req.url())
    if(origin!==base) return route.abort()
    const data=body=>route.fulfill({json:body})
    if(path==='/healthz') return data({mode:'mock'})
    if(path==='/v1/balance') return data({available_mu:1000000000,held_mu:0})
    if(path==='/v1/models') return data({data:[model,image]})
    if(path==='/v1/usage') return data({data:[]})
    if(path==='/v1/quotes'){
      const request=req.postDataJSON()
      const price=request.duration?request.duration*500000:200000
      return data({authorized_mu:price,output_mu:price,unit_mu:request.duration?500000:200000,input_ms:0,input_mu:0})
    }
    if(path==='/v1/files'){
      if(req.method()==='GET') return data({data:files})
      registered=req.postDataJSON()
      return data({url:'/objects/put',file_id:'sample',method:'PUT',headers:{'Content-Type':'image/jpeg'}})
    }
    if(path==='/objects/put') {
      assert.equal(req.headers().authorization,undefined)
      return route.fulfill({status:200})
    }
    if(path==='/v1/files/sample/complete'){
      files.push({...registered,file_id:'sample',url:'/photos/3.jpg',status:'ready',created_at:new Date().toISOString()})
      return data(files[0])
    }
    if(path==='/v1/tasks') return data({data:tasks})
    if(path==='/v1/videos'||path==='/v1/images/generations'){
      const input=req.postDataJSON()
      submissions.push([req.headers()['idempotency-key'],input])
      if(retry){retry=false;return route.abort()}
      const task={...input,id:String(tasks.length+1),operation:input.duration?'video':'image_generation',status:'queued',created_at:new Date().toISOString(),authorized_mu:input.max_charge_mu,held_mu:input.max_charge_mu,charged_mu:0,released_mu:0,refunded_mu:0}
      tasks.push(task)
      return data(task)
    }
    if(path.startsWith('/v1/tasks/')) {
      const task=tasks.find(t=>path.includes('/'+t.id))
      if(++tries>=2) Object.assign(task,{status:'succeeded',held_mu:0,charged_mu:task.authorized_mu,outputs:[{file_id:'example',url:'/photos/3.jpg',content_type:'image/jpeg'}]})
      return data(task)
    }
    const file=resolve(root,'.'+(path==='/'?'/index.html':path))
    if(!file.startsWith(root+'/')) return route.abort()
    const types={'.html':'text/html','.js':'text/javascript','.css':'text/css','.svg':'image/svg+xml','.jpg':'image/jpeg','.json':'application/json'}
    try{return await route.fulfill({body:await readFile(file),contentType:types[extname(file)]})}catch{return route.fulfill({status:404})}
  })
  await mkdir('.output/screens',{recursive:true})
  async function shot(name) {
    assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true,'横向溢出 '+name)
    if(process.env.SCREENSHOTS) await page.screenshot({path:'.output/screens/'+name+'.png',fullPage:true})
  }
  const click=label=>page.getByText(label,{exact:true}).first().click()
  await page.goto(base+'/')
  await page.getByRole('button',{name:'核对并生成',disabled:false}).waitFor()
  await shot('studio')
  await click('用作参考图')
  await page.getByText('已就绪',{exact:true}).waitFor()
  await click('图片生成')
  await page.getByRole('button',{name:'生成图片',disabled:false}).waitFor()
  await click('生成图片')
  await click('竖屏 9:16')
  await page.getByText('1k / 9:16',{exact:true}).waitFor()
  await shot('confirmation')
  await click('确认冻结并生成')
  await page.getByText('按原请求重试',{exact:true}).waitFor()
  await page.reload()
  await click('按原请求重试')
  await page.getByText('下载图片',{exact:true}).waitFor()
  assert.deepEqual(submissions[0],submissions[1])
  assert.ok(submissions[0][0])
  assert.equal(submissions[0][1].references[0].file_id,'sample')
  assert.equal(submissions[0][1].max_charge_mu,200000)
  assert.equal(submissions[0][1].aspect_ratio,'9:16')
  assert.ok(!('duration' in submissions[0][1]))
  await shot('result')
  for(const size of [{width:390,height:844},{width:1280,height:800}]) {
    await page.setViewportSize(size)
    for(const hash of ['result/1','tasks','billing','models','assets','upload','guide','keys','studio']){
      await page.goto(base+'/#'+hash)
      await page.waitForTimeout(140)
      await shot(size.width+'-'+hash.replace('/','-'))
    }
  }
  // A pending pre-migration order retains its old ID, per-video offer and replay key.
  const pending={
    key:'old-attempt',mode:'video',
    body:{model:'pokoo-seedance-2.6',prompt:'same request',resolution:'720p',aspect_ratio:'16:9',duration:10,references:[],route_class:'standard'},
    quote:{authorized_mu:8000000,unit_mu:8000000,output_mu:8000000,input_ms:0,input_mu:0}
  }
  await page.evaluate(o=>{sessionStorage.setItem('relay.awaiting',JSON.stringify(o))},pending)
  await page.reload()
  await page.goto(base+'/#confirm')
  await page.getByText(/1 条 × ¥8.00/).waitFor()
  await click('按原请求重试')
  await page.getByText('下载视频',{exact:true}).waitFor()
  assert.deepEqual(submissions.at(-1),[pending.key,{...pending.body,max_charge_mu:8000000}])
  assert.deepEqual(errors,[])
  console.log('界面检查通过，覆盖素材上传、图片报价、提交中断、刷新后原键重试、任务轮询及三种宽度。')
} finally {await browser.close()}
