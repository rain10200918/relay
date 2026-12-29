<script setup lang="ts">
import { ArrowLeft, ArrowUpRight, Info, ListChecks, LockKeyhole, Plus, Sparkles, X } from '@lucide/vue'
import { describe, draftModelId, formatSize, mediaLabel, mediaOf, money, type Quote } from '../lib/domain'
import { issue, request } from '../lib/api'
import { addFiles, balance, busy, confirmOrder, currentModels, draft, durations, media, mode, models, notify, page, preview, previewId, quote, quoteError, quoting, reason, review, selectedModel, selectModel, sendError, submit, toggleAsset, unresolved, uploading } from '../lib/state'
const samples={
  video:'低空掠过金色沙丘，夕阳在沙脊上拉出细长的阴影。\n镜头缓慢上升，露出远处的山峦，保留自然风声。\n电影质感，暖色逆光。',
  image:'蓝调黄昏，起伏的沙丘在远处层层叠起。\n沿用参考图的构图和色彩，保留沙纹细节。\n横向全景，适合电影海报。',
}
if(!draft.prompt) draft.prompt=samples[media.value]
watch(media,(to,from)=>{if(draft.prompt===samples[from]) draft.prompt=samples[to]})
const reviewedBilling=computed(()=>{
  const current=review.value
  if(!current) return
  const id=current.body.model
  return current.billing ?? models.value.find(m=>m.id===id)?.billing ?? (draftModelId(id)!==id?'per_video':undefined)
})
const video=computed(()=>media.value==='video')
const samplePhoto=computed(()=>video.value?'/photos/3.jpg':'/photos/4.jpg')
const sampleName=computed(()=>video.value?'金沙远山.jpg':'蓝金光影.jpg')
const processing=ref(false)
const changingRatio=ref(false)
const ratioChoices=computed(()=>{
  if(unresolved.value || review.value?.body.model!==selectedModel.value?.id) return []
  return ['16:9','9:16'].filter(r=>selectedModel.value?.aspect_ratios.includes(r))
})
async function changeRatio(ratio:string){
  const order=review.value
  if(!order||busy.value||unresolved.value||changingRatio.value||ratio===order.body.aspect_ratio) return
  const updated={...order.body,aspect_ratio:ratio}
  changingRatio.value=true
  sendError.value=''
  try {
    const refreshed=await request<Quote>('/v1/quotes',updated)
    if(page.value!=='confirm'||review.value!==order) return
    review.value={...order,body:updated,key:crypto.randomUUID(),quote:refreshed}
    draft.aspect_ratio=ratio
  } catch(err){sendError.value=issue(err)}
  finally {changingRatio.value=false}
}
const formValid=computed(()=>quote.value && !reason.value && !busy.value && !unresolved.value)
const insufficient=computed(()=>!unresolved.value && review.value && balance.value && review.value.quote.authorized_mu>balance.value.available_mu)
const frozenPreview=computed(()=>draft.assets.find(a=>review.value?.body.references.some(r=>r.file_id===a.file_id)))
async function usePhoto(){
  processing.value=true
  try {
    const photo=await fetch(samplePhoto.value)
    if(!photo.ok) throw new Error()
    await addFiles([new File([await photo.blob()],sampleName.value,{type:'image/jpeg'})])
  } catch {notify('示例图读取失败。')}
  finally {processing.value=false}
}
</script>
<template>
  <div v-if="page==='confirm'&&review" class="stack">
    <section class="panel between summary">
      <div class="row"><span class="tile"><ListChecks/></span>
        <div><div class="row"><h2>{{unresolved?'核查原请求':'提交前确认'}}</h2><span class="badge blue">{{unresolved?'待确认':'待授权'}}</span></div>
          <p class="muted">{{unresolved?'上次提交未收到明确结果。以下操作沿用原请求与幂等键。':'画幅与计价规则随首次受理保存。之后如需调整规格，请创建新任务。'}}</p>
        </div>
      </div>
      <div><small>最高授权</small><b>{{ money(review.quote.authorized_mu) }}</b></div>
    </section>
    <div class="grid confirmation">
      <section class="panel">
        <div class="between panel-head">
          <h2>画面与规格</h2>
          <div v-if="ratioChoices.length===2&&ratioChoices.includes(review.body.aspect_ratio)" class="segments ratios">
            <button v-for="choice in ratioChoices" :key="choice" :class="{on:choice===review.body.aspect_ratio}" :disabled="busy||changingRatio" @click="changeRatio(choice)">{{choice==='16:9'?'横屏':'竖屏'}} {{choice}}</button>
          </div>
          <span v-else class="badge">{{review.body.aspect_ratio}}</span>
        </div>
        <div class="frame proof">
          <MediaView v-if="frozenPreview" :asset="frozenPreview" :style="{aspectRatio:review.body.aspect_ratio.replace(':','/')}"/>
          <div v-else class="prompt-proof"><Sparkles/><p>{{review.body.references.length?'已附 '+review.body.references.length+' 项素材':'仅使用提示词生成'}}</p></div>
        </div>
        <div class="lines">
          <div class="kv"><span>平台模型</span><span>{{models.find(m=>m.id===review?.body.model)?.name||review.body.model}}</span></div>
          <div class="kv"><span>分辨率与比例</span><span>{{review.body.resolution}} / {{review.body.aspect_ratio}}</span></div>
          <div class="kv"><span>{{review.mode==='video'?'输出时长':'输出张数'}}</span><span>{{review.mode==='video'?review.body.duration+' 秒':'1 张'}}</span></div>
          <div class="kv"><span>参考组合</span><span>{{unresolved?review.body.references.length+' 项':describe(draft.assets)}}</span></div>
        </div>
        <p class="wrap subtle message">{{review.body.prompt}}</p>
      </section>
      <section class="panel stack charge">
        <h2>套餐计费明细</h2>
        <div><Costs :billing="reviewedBilling" :quote="review.quote" :media="review.mode" :duration="review.body.duration"/>
          <div class="kv total"><span>本次授权上限</span><span class="blue">{{money(review.quote.authorized_mu)}}</span></div>
          <div class="kv"><span>可用余额</span><span :class="{red:insufficient}">{{money(balance?.available_mu)}}</span></div>
        </div>
        <div class="notice" :class="{warn:mode==='live'}">
          <h3 class="row"><Info class="blue"/>{{ mode==='mock'?'本地模拟 · 不产生真实费用':'确认后将提交真实生成任务' }}</h3>
          <p>提交时冻结授权金额，交付后按实际用量结算并解冻差额。若任务失败，冻结金额将全部释放。</p>
        </div>
        <p v-if="sendError||insufficient" class="notice error" role="alert">{{insufficient?'可用余额不足，请调整规格或联系账户管理员。':sendError}}</p>
        <div class="row">
          <a :href="unresolved?'#tasks':'#studio'" class="btn large"><ArrowLeft/>{{unresolved?'任务记录':'返回修改'}}</a>
          <button class="btn large primary" :disabled="!!insufficient||busy||changingRatio" @click="submit"><LockKeyhole/>{{changingRatio?'更新报价中…':busy?'正在提交…':unresolved?'按原请求重试':'确认冻结并生成'}}</button>
        </div>
      </section>
    </div>
  </div>
  <div v-else class="grid studio">
    <section class="panel stack build">
      <div class="segments">
        <button :class="{on:video}" @click="!video&&selectModel('video')">视频生成</button>
        <button :class="{on:!video}" @click="video&&selectModel('image')">图片生成</button>
      </div>
      <div>
        <div class="between field-head"><b>平台模型</b><a class="link" href="#models">模型能力 <ArrowUpRight/></a></div>
        <select aria-label="平台模型" :value="draft.model" @change="selectModel(media,($event.target as HTMLSelectElement).value)">
          <option v-if="!currentModels.length" value="">暂无可用模型</option>
          <option v-for="m in currentModels" :key="m.id" :value="m.id" :disabled="!m.available">{{m.name}}{{m.available?'':' · 暂不可用'}}</option>
        </select>
      </div>
      <div>
        <div class="between field-head"><b>提示词</b><button v-if="draft.prompt!==samples[media]" class="link" @click="draft.prompt=samples[media]">填入示例</button></div>
        <textarea v-model="draft.prompt" aria-label="提示词" placeholder="描述主体、场景、构图与风格…" rows="3"/>
      </div>
      <div>
        <div class="between field-head"><b>{{video?'混合参考':'风格参考'}} · {{draft.assets.length}} 项</b><a class="link" href="#assets">从素材库选择 <ArrowUpRight/></a></div>
        <div class="refs row">
          <div v-for="(asset,i) in draft.assets" :key="asset.file_id" class="thumb">
            <button :title="asset.filename" :class="{picked:asset===preview}" @click="previewId=asset.file_id">
              <MediaView :asset="asset" thumb/>
            </button>
            <button class="remove" :aria-label="'移除'+asset.filename" @click="toggleAsset(asset)"><X/></button>
            <small>{{mediaLabel[mediaOf(asset)]}} {{i+1}}</small>
          </div>
          <a href="#upload" class="plus" aria-label="上传参考素材"><Plus/></a>
          <small v-if="!draft.assets.length">参考素材可选<br>{{video?'添加图片、视频或音频':'添加参考图片'}}</small>
        </div>
      </div>
      <div class="trio options">
        <label>比例<select v-model="draft.aspect_ratio"><option v-for="ratio in selectedModel?.aspect_ratios" :key="ratio">{{ratio}}</option></select></label>
        <label>分辨率<select v-model="draft.resolution"><option v-for="res in selectedModel?.resolutions" :key="res">{{res}}</option></select></label>
        <label v-if="video">生成时长<select v-model.number="draft.duration"><option v-for="d in durations" :key="d" :value="d">{{d}} 秒</option></select></label>
        <label v-else>输出张数<input value="1 张" readonly></label>
      </div>
      <div class="bottom">
        <div class="between"><span class="muted">最高预冻结</span><b>{{quoting?'询价中…':money(quote?.authorized_mu)}}</b></div>
        <p class="small" :class="reason||quoteError?'red':'muted'" aria-live="polite">{{reason||quoteError||(!draft.prompt.trim()?'请输入提示词后获取报价。':mode==='mock'?'当前为本地模拟，使用示例结果，不产生真实费用。':'确认后提交生成，任务交付后解冻差额。')}}</p>
        <button class="btn large primary fill" :disabled="!formValid" @click="confirmOrder"><Sparkles/>{{video?'核对并生成':'生成图片'}}</button>
      </div>
    </section>
    <div class="stack right">
      <section class="panel">
        <div class="between panel-head"><h2>参考画面</h2><a class="link" href="#assets">管理素材 <ArrowUpRight/></a></div>
        <div class="frame">
          <MediaView v-if="preview" :asset="preview"/>
          <img v-else :src="samplePhoto" alt="沙丘示例照片" class="example">
        </div>
        <div class="between photo-label">
          <h3 class="ellipsis">{{preview?.filename||sampleName}}</h3>
          <span v-if="preview" class="badge green">已就绪</span>
          <button v-else class="link" :disabled="processing||uploading" @click="usePhoto">{{processing?'上传中…':'用作参考图'}}<ArrowUpRight/></button>
        </div>
        <small v-if="preview">{{mediaLabel[mediaOf(preview)]}}　/　{{formatSize(preview.size_bytes)}}　/　{{preview.content_type.split('/')[1]?.toUpperCase()}}{{preview.duration_ms?'　/　'+preview.duration_ms/1000+' 秒':''}}</small>
        <small v-else>示例画面，未加入参考　/　{{video?'1280 × 852':'1280 × 850'}}　/　JPEG</small>
      </section>
      <section class="panel estimate">
        <div class="between panel-head"><h2>本次费用预估</h2><small>人民币</small></div>
        <Costs :billing="selectedModel?.billing" :media="media" :quote="quote" :unit="selectedModel?.unit_mu" :duration="draft.duration"/>
        <p>提交即授权冻结上限金额。任务交付后按实际用量结算。</p>
      </section>
    </div>
  </div>
</template>
<style scoped>
.studio{grid-template-columns:minmax(0,488fr) minmax(0,652fr)}
.build{gap:22px}
.field-head{margin-bottom:8px;min-height:24px}
.build textarea{min-height:106px}
.refs{flex-wrap:wrap;margin-top:15px;gap:10px;min-height:91px;align-content:flex-start;align-items:flex-start}
.refs>small{padding-top:10px}
.plus,.thumb>button:first-child{display:flex;width:65px;height:65px;border-radius:8px;background:var(--soft);color:var(--muted);border:1px solid var(--line);align-items:center;justify-content:center;overflow:hidden}
.plus:hover,.thumb>button.picked{border-color:var(--blue);box-shadow:0 0 0 1px var(--blue)}
.plus svg{width:21px;height:21px}
.thumb{position:relative;text-align:center}
.thumb>button:first-child>*{width:100%;height:100%;object-fit:cover}
.thumb small{display:block;margin-top:8px;font-size:12px}
.remove{position:absolute;top:-4px;right:-4px;background:#172339ce;color:white;padding:3px;border-radius:50%}
.remove svg{width:12px;height:12px}
.options{gap:10px;grid-template-columns:repeat(3,minmax(0,1fr));margin:7px 0 9px}
.bottom{margin-top:auto;border-top:1px solid var(--line);padding-top:15px}
.bottom b{font-size:23px}
.bottom p{margin:6px 0 19px}
.frame{width:100%;aspect-ratio:16/9;display:grid;place-items:center;background:#152137;border-radius:10px;overflow:hidden;grid-template:100% / 100%}
.frame>*{width:100%;height:100%;object-fit:contain}
.frame .example{object-fit:cover}
.photo-label{margin:24px 0 10px}
.photo-label h3{font-size:16px}
.estimate{flex:1;padding-block:20px 14px}
.estimate .panel-head{margin-bottom:12px}
.estimate p{border-top:1px solid var(--line);margin-top:6px;padding-top:9px;color:var(--muted);font-size:12px}
.summary .row{gap:18px}
.summary .tile{height:48px;width:48px}
.summary h2{font-size:19px}
.summary p{margin-top:9px}
.summary b{display:block;font-size:25px;margin-top:7px}
.summary>div:last-child{width:17%}
.confirmation .lines .kv{min-height:50px}
.confirmation{grid-template-columns:minmax(0,640fr) minmax(0,500fr)}
.ratios{width:42%;min-width:166px}
.proof{height:268px;aspect-ratio:auto;margin-bottom:18px}
.proof>*{width:auto;height:100%;max-width:100%;object-fit:contain}
.proof img{object-fit:cover}
.prompt-proof{display:grid;align-content:center;justify-items:center;color:#ccd9fa;gap:14px}
.prompt-proof svg{width:36px;height:36px}
.message{max-height:87px;overflow:auto;border-top:1px solid var(--line);padding-top:14px;white-space:pre-wrap}
.charge :deep(.kv){min-height:54px}
.charge .total{border-top:1px solid var(--line)}
.charge .notice{margin-top:auto}
.charge .btn:first-child{flex:1}
.charge .btn:last-child{flex:2}
@media(max-width:1150px){.studio{grid-template-columns:minmax(0,46fr) minmax(0,54fr)}.summary>div:last-child{width:auto;flex:none}.charge .btn{padding-inline:8px}}
@media(max-width:760px){
  .studio,.confirmation .lines .kv{min-height:50px}
.confirmation{grid-template-columns:minmax(0,1fr)}
  .build{gap:17px}
  .summary .tile{display:none}
  .summary{display:grid}
  .summary>div:last-child{display:flex;align-items:center;gap:12px}
  .proof{height:180px}
  .options{gap:7px;margin:0}
  .options select{padding-left:8px;padding-right:20px;background-position:right 4px center}
}
</style>
