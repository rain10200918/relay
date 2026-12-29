<script setup lang="ts">
import { ArrowRight, Check, CircleCheck, CloudUpload, Files, Images, Info, RefreshCw, Upload } from '@lucide/vue'
import { addFiles, draft, library, libraryBusy, libraryError, media, page, reason, refreshLibrary, selectedModel, toggleAsset, transfer, transfers, uploading } from '../lib/state'
import { countBy, describe, formatSize, mediaLabel, mediaOf, mediaTypes, type Asset, type Media } from '../lib/domain'
const filter=ref<Media|'all'>('all')
const drag=ref(false), input=ref<HTMLInputElement>()
const assets=computed(()=>library.value.filter(a=>filter.value==='all'||mediaOf(a)===filter.value))
const checked=(a:Asset)=>draft.assets.some(v=>v.file_id===a.file_id)
function accept(files?:FileList|null){
  drag.value=false
  if(files?.length) addFiles(Array.from(files))
  if(input.value) input.value.value=''
}
onMounted(()=>{ if(page.value==='assets'&&!library.value.length&&!libraryBusy.value) refreshLibrary() })
</script>
<template>
  <div v-if="page==='assets'" class="panel stack">
    <div class="between">
      <div class="row"><h2>素材库</h2><small>已选 {{draft.assets.length}} 项</small></div>
      <a href="#upload" class="btn primary"><Upload/>上传素材</a>
    </div>
    <div class="between filters">
      <div class="segments">
        <button :class="{on:filter==='all'}" @click="filter='all'">全部 {{library.length}}</button>
        <button v-for="type in mediaTypes" :key="type" :class="{on:filter===type}" @click="filter=type">{{mediaLabel[type]}} {{countBy(library,type)}}</button>
      </div>
      <small class="row">仅本账户可见 · 最近 100 项<button class="icon" title="刷新素材库" @click="refreshLibrary"><RefreshCw :class="{spin:libraryBusy}"/></button></small>
    </div>
    <div v-if="libraryError" class="notice error">{{libraryError}}</div>
    <div v-else-if="!assets.length" class="empty">
      <Images/><h3>{{libraryBusy?'正在加载素材…':'暂无'+(filter==='all'?'':mediaLabel[filter])+'素材'}}</h3>
      <a v-if="!libraryBusy" href="#upload" class="btn primary"><Upload/>上传素材</a>
    </div>
    <div v-else class="trio cards">
      <button v-for="asset in assets" :key="asset.file_id" class="card" :aria-pressed="checked(asset)" @click="toggleAsset(asset)">
        <MediaView :asset="asset" thumb class="visual"/>
        <span v-if="checked(asset)" class="check"><Check/></span>
        <div class="between">
          <div>
            <b class="ellipsis" :title="asset.filename">{{asset.filename}}</b>
            <small>{{mediaLabel[mediaOf(asset)]}} · {{formatSize(asset.size_bytes)}} {{asset.duration_ms?' · '+asset.duration_ms/1000+' 秒':''}}</small>
          </div>
          <span class="badge green">已就绪</span>
        </div>
      </button>
    </div>
    <div class="notice between footer">
      <div class="row"><Files class="blue"/><b>{{describe(draft.assets)}}</b></div>
      <button v-if="draft.assets.length" class="link" @click="draft.assets=[]">清空选择</button>
      <a href="#studio" class="btn primary"><ArrowRight/>带入{{mediaLabel[media]}}调试</a>
    </div>
  </div>
  <div v-else class="grid upload">
    <section class="panel stack">
      <h2>添加参考素材</h2>
      <input ref="input" type="file" multiple accept="image/jpeg,image/png,image/webp,image/gif,video/mp4,video/webm,video/quicktime,audio/mpeg,audio/mp4,audio/wav,audio/x-wav,audio/ogg,audio/flac" hidden @change="accept(input?.files)">
      <button class="drop" :class="{drag}" @click="input?.click()" @dragover.prevent="drag=true" @dragleave="drag=false" @drop.prevent="accept($event.dataTransfer?.files)">
        <span class="tile"><CloudUpload/></span>
        <h2>拖入图片、视频或音频</h2>
        <span class="muted">或点击选择本地文件，支持一次上传多项</span><small>单个文件不超过 128 MiB，参考视频每段最长 15 秒</small>
      </button>
      <div class="between"><h2>本次上传</h2><span v-if="transfers.length" class="badge" :class="uploading?'blue':'green'">{{uploading?'上传中':'已完成 '+transfers.filter(t=>t.ready).length+' 项'}}</span></div>
      <small v-if="!transfers.length">上传并通过校验的素材会自动保存在素材库中。</small>
      <div v-for="t in transfers" :key="t.key" class="row file">
        <MediaView v-if="t.ready" :asset="t.ready" thumb class="thumbnail"/>
        <span v-else class="tile"><Files/></span>
        <div>
          <b class="ellipsis">{{t.file.name}}</b>
          <small v-if="t.error" class="red">{{t.error}}</small>
          <progress v-else :value="t.progress" max="100"/>
        </div>
        <button v-if="t.error" class="link" @click="transfer(t)">重试</button>
        <template v-else><small>{{t.progress}}%</small><CircleCheck v-if="t.ready" class="green"/></template>
      </div>
    </section>
    <section class="panel stack constraints">
      <h2>参考素材限制</h2>
      <div class="lines">
        <div class="kv"><span>当前模型</span><span>{{selectedModel?.name}}</span></div>
        <div class="kv"><span>图片</span><span>最多 {{selectedModel?.max_images}} 张</span></div>
        <div class="kv"><span>视频</span><span>最多 {{selectedModel?.max_videos}} 段</span></div>
        <div class="kv"><span>音频</span><span>最多 {{selectedModel?.max_audios}} 段</span></div>
      </div>
      <div class="notice"><h3 class="row"><Info class="blue"/>选用方式</h3>上传完成后，符合模型要求的素材会自动选中。可在素材库中继续调整，选中顺序即为提交顺序。</div>
      <div class="kv"><span>已选素材</span><span>{{describe(draft.assets)}}</span></div>
      <p v-if="reason" class="small amber">{{reason}}</p>
      <a href="#assets" class="btn">管理素材</a>
      <a href="#studio" class="btn primary large"><Check/>确认素材组合</a>
    </section>
  </div>
</template>
<style scoped>
.filters{flex-wrap:wrap}
.filters .segments{width:min(370px,100%)}
.cards{gap:18px}
.card{border:1px solid var(--line);padding:1px;border-radius:10px;background:white;overflow:hidden;text-align:left;position:relative;min-width:0}
.card[aria-pressed=true],.card:hover{border-color:#7894ff}
.visual{width:100%;aspect-ratio:2.13;object-fit:cover;border-radius:8px}
.check{position:absolute;top:16px;right:16px;display:grid;place-items:center;background:var(--blue);border-radius:50%;width:22px;height:22px;color:white}
.card .between{padding:13px}
.ellipsis{display:block;margin-bottom:5px}
.card small{font-size:12px}
.footer{margin-top:6px;flex-wrap:wrap}
.upload{grid-template-columns:minmax(0,691fr) minmax(0,449fr)}
.drop{padding:12px;display:flex;flex-direction:column;align-items:center;justify-content:center;background:#f6f9ff;border:1px dashed #becaec;border-radius:12px;min-height:222px;gap:16px}
.drop.drag,.drop:hover{background:var(--pale);border-color:var(--blue)}
.file>div:not(.thumbnail){flex:1}
.file .thumbnail{width:62px;height:44px;object-fit:cover;border-radius:6px}
.file small,.file button{flex:none}
progress{width:100%;height:5px;accent-color:var(--green);display:block}
.constraints{align-self:start}
@media(max-width:1120px){.cards{grid-template-columns:repeat(2,minmax(0,1fr))}}
@media(max-width:760px){.upload,.cards{grid-template-columns:minmax(0,1fr)}.footer .btn{width:100%}.filters small{display:none}}
</style>
