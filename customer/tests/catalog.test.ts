import { strict as assert } from 'node:assert'
import { test } from 'node:test'
import { customerEndpoint,validCatalog,chooseTime,videoDurations,catalogExample,estimateSale,saleFor } from '../app/lib/catalog.ts'
import { validateAssets,unitPrice,money,type Model,type Asset,type SalePrice } from '../app/lib/domain.ts'

const video:Model={
  id:'id',name:'Video',media:'video',source:'public',available:true,
  resolutions:['480p','720p','1080P','2K'],aspect_ratios:['16:9'],default_aspect_ratio:'16:9',
  min_duration:4,max_duration:15,durations:[4,8,15],
  sale_prices:[
    {resolution:'480P',billing:'per_video',unit_mu:0},
    {resolution:'720P',billing:'per_second',unit_mu:120001},
    {resolution:'1080p',billing:'per_video',unit_mu:3560000},
  ],
}

test('客户控制台按方法开放账户、密钥和账单查询，始终阻止付费及管理端路径',()=>{
  for(const path of ['/v1/files','/v1/keys']) {
    assert.equal(customerEndpoint(path,false),true)
    assert.equal(customerEndpoint(path,true),true)
  }
  for(const path of ['/v1/auth/me','/v1/catalog','/v1/tasks','/v1/tasks/t1','/v1/balance','/v1/usage','/v1/usage?after_seq=1']) {
    assert.equal(customerEndpoint(path,false),true)
    assert.equal(customerEndpoint(path,true),false)
  }
  for(const path of ['/v1/keys/k1/update','/v1/keys/k1/revoke','/v1/tasks/t1/cancel','/v1/files/input-id/complete',...['register','login','logout','profile','password','reset'].map(s=>'/v1/auth/'+s)]){
    assert.equal(customerEndpoint(path,false),false)
    assert.equal(customerEndpoint(path,true),true)
  }
  for(const path of ['/v1/usage?tenant_id=other','/v1/models','/v1/quotes','/healthz','/v1/videos','/v1/images/generations','/control/accounts','/v1/files/../complete','/v1/keys/../revoke','/v1/tasks/%2e%2e','//other/v1/catalog']){
    assert.equal(customerEndpoint(path,false),false)
    assert.equal(customerEndpoint(path,true),false)
  }
})

test('不把联调商品、缺少来源的行或假报价当成客户目录',()=>{
  const m={...video,sale_prices:[]}
  const report={data:[m],fetched_at:new Date().toISOString(),warnings:[]}
  assert.ok(validCatalog(report))
  assert.ok(validCatalog({...report,data:[]}))
  assert.ok(!validCatalog({...report,data:[{...m,unit_mu:10}]}))
  const legacy={...m,prices:[{amount:54,unit:'legacy'}]}
  assert.ok(!validCatalog({...report,data:[legacy]}))
  assert.ok(!validCatalog({...report,data:[{...m,sale_prices:undefined} as unknown as Model]}))
  assert.ok(!validCatalog({...report,data:[{...m,source:undefined}]}))
  assert.ok(!validCatalog({...report,fetched_at:'invalid'}))
})

test('目录仅接受当前模型规格的有效售价，开发者页只显示指定字段',()=>{
  const valid=(sale_prices:SalePrice[])=>validCatalog({data:[{...video,sale_prices}],fetched_at:new Date().toISOString(),warnings:[]})
  const rate=video.sale_prices[1]!
  assert.ok(valid(video.sale_prices))
  assert.ok(!valid([rate,{...rate,resolution:'720p'}]))
  assert.ok(!valid([{...rate,resolution:'4K'}]))
  assert.ok(!valid([{...rate,billing:'per_image'}]))
  for(const unit_mu of [-1,1.25,Infinity,NaN,Number.MAX_SAFE_INTEGER+1,null,'0']){
    assert.ok(!valid([{...rate,unit_mu} as SalePrice]))
  }
  const extra={...video,prices:[{unit:'legacy'}],sale_prices:[{...rate,unknown:'legacy'}]}
  const shown=catalogExample(extra)
  assert.deepEqual(shown.sale_prices,[rate])
  assert.doesNotMatch(JSON.stringify(shown),/legacy/)
})

test('视频按分辨率匹配，按秒精确乘算，按条不随时长变化',()=>{
  const result=estimateSale(video,'720p',8)
  assert.equal(unitPrice(result?.price),'¥0.120001/秒')
  assert.equal(result?.quantity,8)
  assert.equal(result?.total_mu,960008)
  assert.equal(money(result?.total_mu),'¥0.960008')
  assert.equal(estimateSale(video,'720p',15)?.total_mu,1800015)
  assert.equal(estimateSale(video,'1080P',4)?.total_mu,3560000)
  assert.equal(estimateSale(video,'1080p',15)?.total_mu,3560000)
  assert.equal(unitPrice(saleFor(video,'1080P')),'¥3.56/条')
  for(const d of [0,-1,5,8.1,NaN]) assert.equal(estimateSale(video,'720p',d),undefined)
  const overflow={...video,sale_prices:[{...video.sale_prices[1]!,unit_mu:Number.MAX_SAFE_INTEGER}]}
  assert.equal(estimateSale(overflow,'720p',8),undefined)
})

test('显式免费与未定价分开，缺价不套用其他分辨率或联调价格',()=>{
  assert.equal(estimateSale(video,'480p',8)?.total_mu,0)
  assert.equal(unitPrice(saleFor(video,'480p')),'¥0.00/条')
  assert.equal(unitPrice(saleFor(video,'2K')),'未定价')
  assert.equal(estimateSale(video,'2K',8),undefined)
  assert.equal(estimateSale(undefined,'720p',8),undefined)
  assert.equal(estimateSale({...video,sale_prices:[],unit_mu:1},'720p',8),undefined)
})

test('图片单次一张，切换到图片不带入视频秒数',()=>{
  const image:Model={...video,media:'image',sale_prices:[{resolution:'2k',billing:'per_image',unit_mu:1}]}
  for(const d of [0,10]){
    const result=estimateSale(image,'2K',d)
    assert.equal(unitPrice(result?.price),'¥0.000001/张')
    assert.equal(result?.quantity,1)
    assert.equal(result?.total_mu,1)
  }
})

test('缺少规格不补秒数，离散时长保持在上游实际选项中',()=>{
  const m={media:'video',durations:[4,8,15]} as Model
  assert.equal(chooseTime(m),8)
  assert.equal(chooseTime(m,14),15)
  assert.deepEqual(videoDurations({media:'video',min_duration:0,max_duration:0} as Model),[])
  assert.deepEqual(videoDurations({media:'video',min_duration:5,max_duration:7} as Model),[5,6,7])
  assert.equal(chooseTime({media:'image'} as Model),0)
  const a=[{content_type:'image/jpeg'} as Asset]
  assert.equal(validateAssets(m,a),'')
  assert.match(validateAssets({...m,max_images:0},a),/不支持/)
})
