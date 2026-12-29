import { strict as assert } from 'node:assert'
import { test } from 'node:test'
import { assetMentions, missingMention, removeMention, draftModelId, describe, isFinal, money, payload, taskText, validateAssets, type Asset, type Model, type Task } from '../app/lib/domain.ts'
const assets=['video/mp4','image/jpeg','audio/wav'].map((content_type,index)=>({
  content_type, file_id:'file-'+index, url:'https://invalid.test/private/'+index, filename:'a',
})) as Asset[]
const draft={model:'a',prompt:' 示例 ',duration:10,aspect_ratio:'9:16',resolution:'720p',assets}

test('按原顺序提交混合参考，只传文件编号与角色',()=>{
  const request=payload(draft,'video')
  assert.equal(request.prompt,'示例')
  assert.equal(request.duration,10)
  assert.ok(!('count' in request))
  assert.deepEqual(request.references,[
    {type:'video',role:'reference_video',file_id:'file-0'},
    {type:'image',role:'reference_image',file_id:'file-1'},
    {type:'audio',role:'reference_audio',file_id:'file-2'},
  ])
  assert.equal(describe(assets),'1 张图片、1 段视频、1 段音频')
})
test('图片不提交视频时长，不自动丢弃超出模型限制的参考',()=>{
  const model={name:'图片',max_images:1,max_videos:0,max_audios:0} as Model
  const request=payload({...draft,assets:[]},'image')
  assert.ok(!('duration' in request))
  assert.equal(request.count,1)
  assert.match(validateAssets(model,assets),/不支持视频/)
  assert.match(validateAssets(model,[assets[1]!,assets[1]!]),/最多支持 1/)
  assert.equal(validateAssets(model,[assets[1]!]),'')
})
test('金额保留到微元，未取到余额不伪造零元',()=>{
  assert.equal(money(5000000),'¥5.00')
  assert.equal(money(200000),'¥0.20')
  assert.equal(money(1),'¥0.000001')
  assert.equal(money(0),'¥0.00')
  assert.equal(money(undefined),'—')
})
test('核查中与取消待确认不能视为终态',()=>{
  for(const status of ['queued','processing','transferring','confirming']){
    const t={status,cancel_requested:true} as Task
    assert.equal(isFinal(t),false)
    assert.equal(taskText(t),'取消待确认')
  }
  for(const status of ['failed','canceled','succeeded']) assert.equal(isFinal({status} as Task),true)
})
test('HappyWan 分别校验单类参考和素材总数',()=>{
  const model={name:'HappyWan',max_images:50,max_videos:10,max_audios:10,max_references:60} as Model
  const mixed=[...Array(50).fill(assets[1]),...Array(10).fill(assets[0])]
  assert.equal(validateAssets(model,mixed),'')
  assert.match(validateAssets(model,[...mixed,assets[2]!]),/60/)
})

test('沿用旧订单只给新草稿转换已合并的模型 ID，保留按秒计量及标准路由',()=>{
  for(const id of ['seedance-2.6','seedance-2.5','happywan']){
    const old={...draft,model:'pokoo-'+id}
    const request=payload({...old,model:draftModelId(old.model)},'video')
    assert.equal(request.model,id)
    assert.equal(request.duration,old.duration)
    assert.equal(request.route_class,'standard')
    assert.equal(old.model,'pokoo-'+id)
    assert.equal(draftModelId(id),id)
  }
  assert.equal(draftModelId('pokoo-next'),'pokoo-next')
  assert.equal(draftModelId('gpt-image-2.6'),'gpt-image-2.6')
})

test('引用按媒体类型单独编号，顺序与请求一致',()=>{
  const mixed=[...assets,{...assets[1]!,file_id:'later'}]
  assert.deepEqual(assetMentions(mixed).map(m=>m.tag),['@视频1','@图片1','@音频1','@图片2'])
  const prompt='＠图片2 模仿 @视频1，音色参考 @音频1'
  const request=payload({...draft,assets:mixed,prompt},'video')
  assert.equal(request.prompt,'@图片2 模仿 @视频1，音色参考 @音频1')
  assert.deepEqual(request.references.filter(a=>a.type==='image').map(r=>r.file_id),['file-1','later'])
  assert.equal(missingMention(prompt,mixed),undefined)
  assert.equal(missingMention(prompt,assets),'＠图片2')
  assert.equal(missingMention('联系 a@b.com',[]),undefined)
})

test('删除参考图时相同素材的多处引用一起改号，不会指向下一张',()=>{
  const mixed=[...assets,...Array.from({length:10},(_,n)=>({...assets[1]!,file_id:'ref-'+n}))]
  const before='@图片1@图片2 模仿 @视频1，@图片11 和 @图片2 使用 @音频1'
  assert.equal(removeMention(before,mixed,assets[1]!),'@图片1 模仿 @视频1，@图片10 和 @图片1 使用 @音频1')
  assert.equal(missingMention('@视频1 和 @图片12',mixed),'@图片12')
})
