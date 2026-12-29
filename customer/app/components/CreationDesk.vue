<script setup lang="ts">
import { Coins, ImagePlus, CloudUpload, LockKeyhole, X } from '@lucide/vue'
import Library from './Library.vue'
import PromptEditor from './PromptEditor.vue'
import { formatSize, mediaLabel, mediaOf, money, saleUnit, unitPrice } from '../lib/domain'
import { estimateSale, saleFor } from '../lib/catalog'
import { catalogBusy, catalogWarnings, draft, media, notify, preview, reason, refreshCatalog, selectedModel, transfer, transfers, uploading } from '../lib/state'

const ideas={
  video:[
    {title:'沙丘航拍大片',photo:'3',name:'金沙远山',tone:'#514234',
      prompt:'低空掠过金色沙丘，夕阳在沙脊上拉出细长的阴影。\n镜头缓慢上升，露出远处的山峦，保留自然风声。\n电影质感，暖色逆光。'},
    {title:'霓虹夜行短片',photo:'tokyo',name:'东京雨夜',tone:'#313349',
      prompt:'雨夜的东京街头，镜头贴近积水的路面，跟随白色汽车驶入霓虹深处。红色尾灯在雨幕里逐渐模糊，保留雨声与车流声。'},
    {title:'花园里的小猫',photo:'garden',name:'花丛橘猫',tone:'#354433',
      prompt:'午后的花园里，橘猫从紫色花丛间回头望向镜头。微风吹动花瓣，焦点从前景的花朵慢慢移到猫的眼睛，日系胶片质感。'},
  ],
  image:[
    {title:'蓝调风景海报',photo:'4',name:'蓝金光影',tone:'#343e4c',
      prompt:'蓝调黄昏，起伏的沙丘在远处层层叠起。\n沿用参考图的构图和色彩，保留沙纹细节。\n横向全景，适合电影海报。'},
    {title:'东京电影街拍',photo:'tokyo',name:'东京雨夜',tone:'#313349',
      prompt:'雨后的东京，白色汽车穿过霓虹闪烁的街道。路面倒映红蓝灯光，以街道为引导线，低机位广角，电影剧照。'},
    {title:'治愈系宠物写真',photo:'garden',name:'花丛橘猫',tone:'#354433',
      prompt:'一只绿眼睛的橘猫在花丛里回眸，紫色的小花点缀在侧，细腻的毛发被阳光照亮。浅景深，柔和自然光，胶片颗粒。'},
  ],
}
type Idea=typeof ideas.video[number]
const video=computed(()=>media.value==='video')
const editor=ref<InstanceType<typeof PromptEditor>>()
const picker=ref<InstanceType<typeof Library>>()
const drag=ref(false)
const failed=computed(()=>transfers.value.find(item=>item.error))
function pasted(e:ClipboardEvent){
  if(e.clipboardData?.files.length){
    e.preventDefault()
    picker.value?.accept(e.clipboardData.files)
  }
}
function dropped(e:DragEvent){
  drag.value=false
  picker.value?.accept(e.dataTransfer?.files)
}
const processing=ref('')
const viewer=ref<HTMLDialogElement>()
const sample=ref<Idea>()
const viewing=ref(false)
const fees=ref<HTMLDialogElement>()
const draftNotice=computed(()=>{
  const m=selectedModel.value
  if(!m) return catalogBusy.value?'正在获取模型目录…':'暂无匹配的模型，可继续编辑草稿。'
  if(!m.available) return m.status==='unknown'?'当前模型的运行状态未知。':'当前模型暂不可用，可切换到其他模型。'
  return reason.value
})
const estimate=computed(()=>estimateSale(selectedModel.value,draft.resolution,draft.duration))
const priceLabel=computed(()=>{
  if(estimate.value) return money(estimate.value.total_mu)
  if(!selectedModel.value || !draft.resolution) return '待选规格'
  return saleFor(selectedModel.value,draft.resolution)?'时长待定':'未定价'
})
const formula=computed(()=>{
  const e=estimate.value
  return e ? unitPrice(e.price)+' × '+e.quantity+' '+saleUnit[e.price.billing] : ''
})

function applyIdea(item:Idea) {
  draft.prompt=item.prompt
  viewer.value?.close()
  editor.value?.focus()
}
function showPhoto(item?:Idea) {
  viewing.value=true
  sample.value=item
  viewer.value?.showModal()
}
async function usePhoto(item:Idea) {
  if(processing.value || uploading.value) return
  viewer.value?.close()
  processing.value=item.photo
  try {
    const photo=await fetch('/photos/'+item.photo+'.jpg')
    if(!photo.ok) throw new Error()
    const file=new File([await photo.blob()],item.name+'.jpg',{type:'image/jpeg'})
    await picker.value?.accept([file])
  } catch { notify('示例图读取失败。') }
  finally {processing.value=''}
}
</script>

<template>
  <div class="desk">
    <section class="ideas" aria-label="创作灵感">
      <h1>你好，想创作什么？</h1>
      <div class="gallery">
        <article v-for="item in ideas[media]" :key="item.title" :style="{'--tone':item.tone}">
          <button class="cover" :aria-label="'预览'+item.name" @click="showPhoto(item)">
            <img :src="'/photos/'+item.photo+'.jpg'" :alt="item.name">
          </button>
          <button class="use" :title="'将'+item.name+'用作参考图'" :disabled="!!processing||uploading" @click="usePhoto(item)">
            <ImagePlus/><span>{{processing===item.photo?'上传中…':'用作参考图'}}</span>
          </button>
          <div class="caption between">
            <h2>{{item.title}}</h2>
            <button class="try" :title="'填入'+item.title+'提示词'" @click="applyIdea(item)">用模板</button>
          </div>
          <p :title="item.prompt">{{item.prompt}}</p>
        </article>
      </div>
    </section>

    <section class="composer" aria-label="生成设置">
      <div class="box" @paste="pasted" @dragover.prevent="drag=!!$event.dataTransfer?.types.includes('Files')" @dragleave.self="drag=false" @drop.prevent="dropped">
        <div v-if="drag" class="drop" @dragleave="drag=false"><CloudUpload/>松开以上传参考素材</div>
        <div v-if="failed" class="failed row">
          <span class="ellipsis" :title="failed.file.name">{{failed.file.name}}</span><span>{{failed.error}}</span>
          <button @click="transfer(failed)">重试</button>
          <button aria-label="移除失败的上传" @click="transfers.splice(transfers.indexOf(failed),1)"><X/></button>
        </div>
        <div class="writing">
          <Library ref="picker" @preview="showPhoto()" @picked="editor?.finishMention()"/>
          <PromptEditor ref="editor" @upload="picker?.pick()" @recent="picker?.openRecent()"/>
        </div>

        <div class="controls">
          <StudioSettings @upload="picker?.pick()" @recent="picker?.openRecent()"/>
          <div class="submit">
            <button class="tool price" aria-label="本次费用预估" title="查看本次费用预估" @click="fees?.showModal()">
              <Coins/>{{priceLabel}}
            </button>
            <button class="send locked" disabled title="付费生成未开放" aria-label="付费生成未开放"><LockKeyhole/></button>
          </div>
        </div>
      </div>
      <div class="note between" aria-live="polite">
        <span>仅限编辑草稿，付费生成未开放。</span>
        <button v-if="estimate" @click="fees?.showModal()">预估 {{formula}} = {{priceLabel}}</button>
      </div>
      <div v-if="(draftNotice||catalogWarnings.length)" class="note between">
        <span class="warning">{{draftNotice || catalogWarnings.join(' ')}}</span>
        <button v-if="!selectedModel?.available||catalogWarnings.length" :disabled="catalogBusy" @click="refreshCatalog()">刷新目录</button>
      </div>
    </section>

    <dialog ref="viewer" class="viewer" aria-label="素材预览" @click.self="viewer?.close()" @close="viewing=false">
      <div v-if="viewing" class="preview">
        <img v-if="sample" :src="'/photos/'+sample.photo+'.jpg'" :alt="sample.name">
        <MediaView v-else-if="preview" :asset="preview"/>
      </div>
      <button class="close" aria-label="关闭预览" @click="viewer?.close()"><X/></button>
      <div v-if="sample" class="detail">
        <div class="between"><h2>{{sample.title}}</h2><button class="try" @click="applyIdea(sample)">用模板</button></div>
        <p>{{sample.prompt}}</p>
        <button class="tool mode" :disabled="!!processing||uploading" @click="usePhoto(sample)"><ImagePlus/>用作参考图</button>
      </div>
      <div v-else-if="preview" class="detail">
        <h2 class="wrap">{{preview.filename}}</h2>
        <small>{{mediaLabel[mediaOf(preview)]}} · {{formatSize(preview.size_bytes)}} · {{preview.content_type.split('/')[1]?.toUpperCase()}}{{preview.duration_ms?' · '+preview.duration_ms/1000+' 秒':''}}</small>
      </div>
    </dialog>
    <dialog ref="fees" class="fees" aria-label="本次费用预估" @click.self="fees?.close()">
      <div class="detail">
        <div class="between"><h2>本次费用预估</h2><button aria-label="关闭费用预估" @click="fees?.close()"><X/></button></div>
        <h3 v-if="selectedModel">{{selectedModel.name}} {{draft.resolution.toUpperCase()}}</h3>
        <div v-if="estimate" class="kv rate"><span>平台售价 × 用量</span><strong>{{formula}}</strong></div>
        <div class="kv"><span>预估合计</span><b>{{priceLabel}}</b></div>
        <p>仅限编辑草稿，当前不会扣费。</p>
        <p v-if="catalogWarnings.length" class="warning">{{catalogWarnings.join(' ')}}</p>
      </div>
    </dialog>
  </div>
</template>

<style scoped>
.desk{min-width:0;display:flex;flex-direction:column;flex:1;gap:clamp(32px,7dvh,76px)}
.ideas{margin-block:auto;min-width:0;padding-top:clamp(12px,3dvh,42px)}
h1{text-align:center;font-size:24px;letter-spacing:0;font-weight:500;margin-bottom:clamp(22px,5dvh,42px)}
.gallery{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:10px}
article{position:relative;background:#1c1c1c;border-radius:13px;overflow:hidden;isolation:isolate}
.cover{display:block;width:100%;aspect-ratio:1.34;overflow:hidden;position:relative}
.cover img{width:100%;height:100%;object-fit:cover;transition:transform .45s ease}
.cover::after{content:"";position:absolute;inset:0;background:linear-gradient(transparent 41%,color-mix(in srgb,var(--tone) 25%,transparent) 57%,var(--tone) 95%)}
.cover:hover img{transform:scale(1.045)}
.cover:focus-visible{outline-offset:-3px}
.use,.try,.close{display:flex;align-items:center;justify-content:center;color:#fff}
.use,.close{position:absolute;top:11px;right:11px;height:29px;min-width:29px;background:#1118;backdrop-filter:blur(8px);border-radius:16px;font-size:12px}
.use svg{width:16px;height:16px}
.use span{position:absolute;inset:0;opacity:0;overflow:hidden;white-space:nowrap}
article:hover .use,article:focus-within .use{padding:0 10px;gap:5px}
article:hover .use span,article:focus-within .use span{position:static;opacity:1}
.use:hover,.close:hover{background:#111c}
.caption{position:relative;padding:0 12px 12px;margin-top:-41px;pointer-events:none}
.caption h2{font-size:15px;font-weight:500;color:white}
.try{padding:0 10px;height:29px;border:1px solid #ffffff70;border-radius:8px;font-size:12px;pointer-events:auto;white-space:nowrap}
.try:hover{background:#ffffff20;border-color:white}
article p{color:#bbbabe;margin:12px 13px 15px;font-size:12.5px;line-height:20px;display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden}
.composer{margin-top:auto}
.box{position:relative;padding:18px 14px 13px;box-shadow:inset 0 0 0 1px #ffffff0e,0 6px 28px #0002;background:linear-gradient(#1b1b1b,#252525);border-radius:24px}
.box:focus-within{box-shadow:inset 0 0 0 1px #ffffff2b,0 6px 28px #0002}
.writing{display:flex;align-items:flex-start;gap:19px;min-height:91px;padding:0 4px 0 11px}
.drop{position:absolute;inset:0;display:flex;align-items:center;justify-content:center;gap:8px;background:#25292eee;color:var(--blue);border:1px dashed var(--blue);border-radius:inherit;z-index:5}
.drop svg{pointer-events:none}
.failed{color:var(--red);font-size:12px;padding:0 8px 14px;flex-wrap:wrap}
.failed button{color:var(--text);flex:none}
.controls,.tool,.submit{display:flex;align-items:center}
.controls{gap:4px 6px;font-size:13px;flex-wrap:wrap;white-space:nowrap}
.tool{min-width:0;position:relative;gap:6px;height:34px;padding:0 8px;border-radius:9px;color:#ededf0;cursor:pointer}
.tool:hover,.tool:focus-within{background:#ffffff0d}
.tool svg{width:16px;height:16px}
.mode,.controls :deep(.mode){color:#7ec1ff;font-weight:500}
.controls :deep(.model){max-width:180px}
.controls :deep(.specs){gap:5px}
.submit{gap:5px;margin-left:auto}
.price{color:#e8e8ea;font-weight:500}
.price svg{width:15px;height:15px}
.send{width:37px;height:37px;border-radius:50%;background:#fff;color:#131313;display:flex;align-items:center;justify-content:center;font-size:0;transition:background .15s}
.send svg{width:21px;height:21px;stroke-width:2.35}
.send.locked{background:#ffffff19;color:#ccc;opacity:1}
.send.locked svg{width:16px;height:16px;stroke-width:1.7}
.send:hover:not(:disabled){background:#bde3ff}
.sr{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%);white-space:nowrap}
.note{font-size:12px;min-height:28px;color:#959599;padding:4px 15px 0;overflow-wrap:anywhere}
.note button{flex-shrink:0;max-width:60%;text-align:right}
.note button:hover{color:#ddd}
.warning{color:#ffb094}
dialog{padding:0;max-height:89dvh;border:1px solid #ffffff1a;border-radius:18px;background:#242424;color:var(--ink);overflow:auto;overscroll-behavior:contain;box-shadow:0 16px 60px #0004}
dialog::backdrop{background:#000a;backdrop-filter:blur(6px)}
.viewer{width:min(720px,92vw)}
.preview{display:grid;place-items:center;background:#121212}
.preview>*{width:100%;max-height:55dvh;object-fit:contain}
.preview .sound{height:160px}
.detail{padding:18px 22px}
.detail p{color:#bebec2;white-space:pre-line;margin-top:8px;font-size:13px;line-height:1.7}
.detail .mode{margin:10px 0 0 -8px;font-size:13px}
.fees{width:min(390px,92vw)}
.fees .between{margin-bottom:14px}
.fees .kv{margin-top:8px;padding-top:12px;border-top:1px solid var(--line)}
.fees .kv b{font-size:20px}
.fees .rate{gap:12px;overflow-wrap:anywhere}
.fees .rate strong{color:var(--ink);white-space:nowrap}
@media(max-width:840px){
  .controls{column-gap:1px}
  .tool{padding-inline:6px;gap:4px}
  .controls :deep(.model){max-width:148px}
}
@media(max-width:730px){
  .desk{gap:32px}
  .gallery{display:flex;overflow-x:auto;overscroll-behavior-x:contain;scroll-snap-type:x mandatory;scrollbar-width:none}
  article{flex:0 0 clamp(215px,66vw,272px);scroll-snap-align:start}
  .writing{gap:12px;min-height:102px;padding-left:5px}
  .box{padding:16px 10px 10px;border-radius:20px}
  .controls{row-gap:3px}
  .send{width:35px;height:35px}
  .tool{height:35px}
  .note{min-height:35px;padding-inline:7px;font-size:11px}
}
@media(hover:none),(max-width:540px){
  .use{padding:0 10px;gap:5px}
  .use span{position:static;opacity:1}
}
@media(max-width:540px){
  .ideas{padding-top:10px}
  h1{font-size:21px;margin-bottom:24px}
  .controls{display:grid;grid-template-columns:auto 1fr auto;column-gap:4px}
  .controls :deep(.model){max-width:none;justify-self:start}
  .controls :deep(.library){justify-self:end}
  .controls :deep(.specs){padding-inline:4px}
  .controls :deep(.duration){justify-self:start}
  .submit{grid-column:3;max-width:40vw}
  .price{padding-inline:3px;display:block;overflow:hidden;text-overflow:ellipsis}
  .price svg{display:none}
}
@media(max-width:374px){
  .controls .tool{padding-inline:3px;font-size:12px}
  .controls :deep(.model svg),.price svg,.controls :deep(.duration svg){display:none}
  .writing{gap:7px}
}
@media(max-height:680px){
  .ideas{padding-top:6px}
  h1{margin-bottom:18px;font-size:20px}
  .cover{max-height:25dvh}
  .desk{gap:20px}
}
</style>
