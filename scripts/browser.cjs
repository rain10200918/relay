// Integration smoke test: no interception or substitute endpoints.
const {chromium}=require(process.env.PLAYWRIGHT_PATH||'../admin/node_modules/playwright-core')
const fs=require('node:fs'),assert=require('node:assert/strict'),crypto=require('node:crypto')
const base='http://127.0.0.1:8810'
;(async()=>{
 assert.equal((await (await fetch(base+'/healthz')).json()).mode,'mock')
 const browser=await chromium.launch({headless:true,executablePath:process.env.CHROME_PATH||(process.platform==='darwin'?'/Applications/Google Chrome.app/Contents/MacOS/Google Chrome':undefined)})
 const page=await browser.newPage({viewport:{width:1440,height:970}})
 page.setDefaultTimeout(15000)
 const errors=[]
 page.on('response',r=>{if(r.status()>=400)errors.push([new URL(r.url()).pathname,r.status()])})
 page.on('pageerror',e=>errors.push(e.message.slice(0,150)))
 fs.mkdirSync('.run/screens',{recursive:true})
 async function shot(name){await page.waitForTimeout(450);await page.screenshot({path:'.run/screens/'+name+'.png',fullPage:true})}
 const click=t=>page.getByText(t,{exact:true}).first().click()
 try{
 if(!process.env.ADMIN_ONLY){
 await page.goto(base+'/')
 await page.getByRole('button',{name:'核对并生成',disabled:false}).waitFor()
 await shot('studio')
 await click('用作参考图')
 await page.getByText('已就绪',{exact:true}).first().waitFor()
 await click('核对并生成')
 await page.getByRole('button',{name:'确认冻结并生成',disabled:false}).waitFor()
 await shot('confirm')
 await click('确认冻结并生成')
 await page.waitForURL('**/#result/*')
 const id=page.url().split('/').pop()
 console.log('order',id)
 await page.reload()
 await page.locator('video').waitFor({timeout:45000})
 await page.waitForFunction(()=>document.querySelector('video')?.readyState>0)
 assert.equal(await page.locator('video').evaluate(el=>el.duration),5)
 const dl=page.waitForEvent('download')
 await page.locator('a[download]').first().click()
 const file=await dl;assert.deepEqual(fs.readFileSync(await file.path()),fs.readFileSync('backend/testdata/mock.mp4'))
 console.log('download',file.suggestedFilename())
 await shot('result')
 await page.goto(base+'/#billing')
 await shot('bill')
 await page.goto(base+'/admin/#/orders/'+id)
 await page.getByText(/订单追踪/).first().waitFor()
 await shot('order')
 }
 for(const part of ['models','channels','monitor','billing','ledger','simulate','quote']){
 await page.goto(base+'/admin/#/'+part)
 await page.waitForTimeout(650)
 if(part==='models')await page.getByText('SEEDANCE_26_V3',{exact:true}).first().waitFor()
 await shot(part)
 console.log(part,await page.title())
 }
 assert.deepEqual(errors,[])
 }catch(e){await shot('error');console.error(errors);throw e}
 finally{await browser.close()}
})().catch(e=>{console.error(e);process.exitCode=1})
