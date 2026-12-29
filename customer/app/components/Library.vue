<script setup lang="ts">
import { Check, Images, LoaderCircle, Plus, RefreshCw, Upload, X } from '@lucide/vue'
import { addFiles, draft, library, libraryBusy, libraryError, notify, previewId, refreshLibrary, selectedModel, toggleAsset, transfer, transfers, uploading } from '../lib/state'
import { assetMentions, formatSize, mediaLabel, mediaOf, mediaTypes, type Asset, type Media } from '../lib/domain'

const emit=defineEmits<{preview:[];picked:[]}>()
const input=ref<HTMLInputElement>()
const recent=ref<HTMLDialogElement>()
const filter=ref<Media|'all'>('all')
const hovered=ref<Asset>()
const mentions=computed(()=>assetMentions(draft.assets))
const expanded=ref(false)
const active=computed(()=>transfers.value.filter(item=>item.running||item.error))
const assets=computed(()=>library.value.filter(a=>filter.value==='all'||mediaOf(a)===filter.value))
const checked=(a:Asset)=>draft.assets.some(v=>v.file_id===a.file_id)
const formats={
  image:'image/jpeg,image/png,image/webp,image/gif',
  video:'video/mp4,video/webm,video/quicktime',
  audio:'audio/mpeg,audio/mp4,audio/wav,audio/x-wav,audio/ogg,audio/flac',
}
const maxFor=(kind:Media)=>selectedModel.value?.[('max_'+kind+'s') as 'max_images'|'max_videos'|'max_audios']
// A missing limit is not a ban. Keep draft attachments editable while
// the provider is unavailable, but enforce each explicit zero or limit.
const supported=computed(()=>mediaTypes.filter(k=>maxFor(k)!==0 && selectedModel.value?.max_references!==0))
const acceptTypes=computed(()=>supported.value.map(k=>formats[k]).join(','))
const limits=computed(()=>{
  const m=selectedModel.value
  if(!supported.value.length) return '当前型号不支持参考素材'
  const labels=mediaTypes.map(k=>{
    const limit=maxFor(k)
    return limit==null?mediaLabel[k]+'上限未知':limit?mediaLabel[k]+' '+limit+(k==='image'?' 张':' 段'):''
  })
  if(m?.max_references) labels.push('合计最多 '+m.max_references+' 项')
  return labels.filter(Boolean).join(' · ')
})
function pick(){
  if(!supported.value.length){ notify('当前型号不支持参考素材。'); return }
  if(!uploading.value) input.value?.click()
}
function openRecent(){
  filter.value='all'
  recent.value?.showModal()
  refreshLibrary()
}
function fileChosen(){
  accept(input.value?.files)
  if(input.value) input.value.value=''
  if(!uploading.value) emit('picked')
}
function accept(files?:FileList|File[]|null){
  if(!files?.length) return
  if(uploading.value){notify('请等待本次上传完成。');return}
  const source=Array.from(files)
  if(!supported.value.length){ notify('当前型号不支持参考素材。'); return }
  if(source.some(file=>!acceptTypes.value.split(',').includes(file.type))){
    notify('请选择当前模型支持的'+supported.value.map(k=>mediaLabel[k]).join('、')+'文件。')
    return
  }
  if(source.some(file=>!file.size||file.size>128*1024*1024)){notify('请检查空文件或超过 128 MiB 的素材。');return}
  const m=selectedModel.value
  if(m?.max_references!=null && source.length+draft.assets.length>m.max_references){
    notify('最多可添加 '+m.max_references+' 个参考素材。');return
  }
  for(const kind of supported.value){
    const max=maxFor(kind)
    if(max!=null && source.filter(file=>file.type.startsWith(kind+'/')).length+draft.assets.filter(a=>mediaOf(a)===kind).length>max){
      notify('最多可添加 '+max+' 个'+mediaLabel[kind]+'素材。');return
    }
  }
  recent.value?.close()
  return addFiles(source).finally(()=>emit('picked'))
}
function previewAsset(asset:Asset){
  hovered.value=undefined
  previewId.value=asset.file_id
  emit('preview')
}
function leave(){
  expanded.value=false
  hovered.value=undefined
}
defineExpose({pick,openRecent,accept})
</script>
<template>
  <div class="refs" @mouseleave="leave" @keydown.esc="leave" @focusout="!$el.contains($event.relatedTarget)&&leave()">
    <input ref="input" type="file" multiple :accept="acceptTypes" hidden @cancel="emit('picked')" @change="fileChosen">
    <button v-if="!draft.assets.length&&!active.length" class="add" aria-label="上传参考素材" :disabled="uploading" @click="pick">
      <Plus/><span class="tip">上传参考内容</span>
    </button>
    <template v-else>
      <div class="pile" :class="{expanded}" @focusin="expanded=true" @mouseenter="expanded=true">
        <div v-for="(asset,i) in draft.assets" :key="asset.file_id" class="attachment" :style="{'--turn':i%2?'6deg':'-6deg'}"
          @mouseenter="hovered=asset" @mouseleave="hovered=undefined">
          <button class="thumbnail" :aria-label="'预览'+asset.filename" @click="previewAsset(asset)">
            <MediaView :asset="asset" thumb/>
          </button>
          <button class="remove" :aria-label="'移除'+asset.filename" @click="hovered=undefined;toggleAsset(asset)"><X/></button>
        </div>
        <button v-for="item in active" :key="item.key" class="pending" :class="{failed:item.error}" :title="item.error||item.file.name" :disabled="item.running"
          @click="transfer(item)">
          <RefreshCw v-if="item.error"/><LoaderCircle v-else class="spin"/>{{item.error?'重试':item.progress+'%'}}
        </button>
        <button class="plus" :disabled="uploading" aria-label="继续添加参考素材" @click="pick"><Plus/></button>
      </div>
      <button v-if="draft.assets.length>1" class="number" @click="expanded=true">{{draft.assets.length}} 项</button>
      <span v-if="draft.assets.length" class="ready">已就绪</span>
      <div v-if="hovered" class="peek">
        <MediaView :asset="hovered" thumb/><div class="ellipsis">{{mentions.find(m=>m.asset===hovered)?.tag}} · {{hovered.filename}}</div>
      </div>
    </template>
    <dialog ref="recent" aria-label="最近上传" @close="!uploading&&emit('picked')" @click.self="recent?.close()">
      <div class="sheet">
        <div class="between">
          <div class="row"><h2>最近上传</h2><button class="icon" aria-label="刷新" @click="refreshLibrary"><RefreshCw :class="{spin:libraryBusy}"/></button></div>
          <button class="icon" aria-label="关闭" @click="recent?.close()"><X/></button>
        </div>
        <div class="row types">
          <button :class="{on:filter==='all'}" @click="filter='all'">全部</button>
          <button v-for="type in supported" :key="type" :class="{on:filter===type}" @click="filter=type">{{mediaLabel[type]}}</button>
          <button class="btn" :disabled="uploading" @click="pick"><Upload/>本地上传</button>
        </div>
        <div v-if="libraryError" class="notice error">{{libraryError}}</div>
        <div v-else-if="!assets.length" class="empty"><Images/>{{libraryBusy?'正在读取素材…':'暂无上传的素材'}}</div>
        <div v-else class="items">
          <button v-for="asset in assets" :key="asset.file_id" class="item" :aria-pressed="checked(asset)" :disabled="!checked(asset)&&!supported.includes(mediaOf(asset))" @click="toggleAsset(asset)">
            <MediaView :asset="asset" thumb class="visual"/>
            <span v-if="checked(asset)" class="check"><Check/></span>
            <div class="ellipsis" :title="asset.filename">{{asset.filename}}</div>
            <small>{{mediaLabel[mediaOf(asset)]}} · {{formatSize(asset.size_bytes)}}</small>
          </button>
        </div>
        <div class="between"><small>{{limits}}</small><button class="btn primary" @click="recent?.close()">完成{{draft.assets.length?' ('+draft.assets.length+')':''}}</button></div>
      </div>
    </dialog>
  </div>
</template>

<style scoped>
.refs{position:relative;flex:none;align-self:flex-start;width:50px;height:65px;margin:3px 2px 10px;z-index:2}
.add,.plus,.pending{display:grid;place-items:center;width:48px;height:64px;background:#303030;color:#bdbdc1;transform:rotate(-8deg);border-radius:4px;box-shadow:0 3px 10px #0002;transition:background .18s,transform .18s}
.add:hover,.add:focus-visible,.plus:hover{color:white;background:#393939;transform:rotate(-6deg) scale(1.07)}
.add svg{width:19px;height:19px}
.tip{position:absolute;bottom:calc(100% + 12px);left:50%;width:max-content;transform:translateX(-50%) rotate(6deg);color:#ddd;font-size:11px;background:#333;padding:5px 9px;border-radius:7px;opacity:0;pointer-events:none}
.add:hover .tip,.add:focus-visible .tip{opacity:1}
.pile{position:absolute;inset:0}
.attachment,.pending{position:absolute;inset:0 auto auto 0;transform:rotate(var(--turn,-7deg));z-index:3}
.attachment:nth-child(2){left:4px;z-index:2}
.attachment:nth-child(3){left:7px;z-index:1}
.pile:not(.expanded) .attachment:nth-child(n+4),.pile:not(.expanded) .pending:not(:first-child){display:none}
.thumbnail{width:46px;height:61px;display:block;border-radius:4px;overflow:hidden;box-shadow:0 1px 6px #0005;background:#333}
.thumbnail>*{width:100%;height:100%;object-fit:cover}
.pile.expanded .attachment:hover{z-index:8;transform:rotate(-3deg) translateY(-5px)}
.remove{position:absolute;top:-7px;right:-6px;padding:3px;color:white;background:#242424;border-radius:50%;box-shadow:0 1px 3px #0005}
.remove svg{width:12px;height:12px}
.remove:hover{background:#555}
.pending{font-size:11px;align-content:center;gap:4px}
.failed{color:#ffa9b2}
.plus{position:absolute;top:33px;left:26px;width:32px;height:34px;border-radius:12px;transform:none;z-index:5;background:#3f3f40ee;color:white;backdrop-filter:blur(6px)}
.number{position:absolute;top:66px;left:0;font-size:11px;color:#bbb;width:48px}
.ready{position:absolute;clip-path:inset(50%);width:1px;height:1px;overflow:hidden}
.pile.expanded{display:flex;align-items:center;gap:8px;width:max-content;max-width:min(68vw,610px);height:94px;padding:17px 12px 12px;top:-17px;left:-12px;overflow:auto;overscroll-behavior:contain;scrollbar-width:thin;background:#232323fa;border-radius:14px;box-shadow:0 3px 14px #0002;z-index:5}
.pile.expanded>*{position:relative;inset:auto;flex:none}
.pile.expanded .plus{width:44px;height:60px;border-radius:4px;transform:rotate(5deg)}
.peek{position:absolute;bottom:calc(100% + 30px);left:0;width:195px;background:#212121;box-shadow:0 6px 24px #0005;border-radius:12px;overflow:hidden;pointer-events:none}
.peek>*:first-child{object-fit:contain;width:100%;max-height:min(240px,35dvh)}
.peek div.ellipsis{padding:7px 10px;font-size:12px}
dialog{width:min(700px,93vw);padding:0;max-height:88dvh;border:1px solid var(--line);border-radius:18px;background:#222;color:var(--ink);overscroll-behavior:contain}
dialog::backdrop{background:#0009;backdrop-filter:blur(6px)}
.sheet{padding:20px;display:grid;gap:16px;grid-template-columns:minmax(0,1fr)}
.types{gap:4px;flex-wrap:wrap}
.types button{color:#bbb;padding:6px 10px;border-radius:8px;font-size:13px}
.types .on{background:#ffffff14;color:white}
.types .btn{margin-left:auto}
.items{display:grid;grid-template-columns:repeat(auto-fill,minmax(min(130px,100%),1fr));gap:12px;max-height:44dvh;overflow:auto;padding:3px}
.item{position:relative;min-width:0;display:grid;gap:4px;border-radius:11px;overflow:hidden;background:#303030;padding-bottom:9px;text-align:left}
.item:hover{background:#3a3a3a}
.item[aria-pressed=true]{box-shadow:0 0 0 2px var(--blue)}
.item .visual{width:100%;aspect-ratio:4/3;object-fit:cover;margin-bottom:5px}
.item .ellipsis,.item small{padding-inline:10px;font-size:12px}
.check{position:absolute;top:7px;right:7px;padding:3px;color:#141414;background:var(--blue);border-radius:50%}
@media(hover:hover) and (pointer:fine){
  .attachment:not(:hover):not(:focus-within) .remove{opacity:0}
}
@media(max-width:730px){
  .refs{width:40px;height:57px}
  .add,.thumbnail{width:39px;height:52px}
  .plus{width:28px;height:28px;left:19px;top:30px}
  .number{top:60px}
  .tip{left:28px}
  .number{padding-block:3px}
}
</style>
