<script setup lang="ts">
import { Box, Check, ChevronDown, Clock3, Image as ImageIcon, Images, Search, Upload, Video } from '@lucide/vue'
import { mediaLabel, unitPrice, type Mode, type Model } from '../lib/domain'
import { saleFor } from '../lib/catalog'
import { catalogBusy, currentModels, draft, durations, media, selectedModel, selectModel } from '../lib/state'

const emit=defineEmits(['upload','recent'])
const video=computed(()=>media.value==='video')
const kinds=['image','video'] as const
const query=ref('')
const filtered=computed(()=>{
  const q=query.value.trim().toLowerCase()
  return currentModels.value.filter(m=>(m.name+' '+m.id).toLowerCase().includes(q))
})
function choose(kind:Mode,id?:string){
  if(media.value!==kind || (id && id!==draft.model)) selectModel(kind,id)
}
function referenceLabel(m:Model) {
  if(m.max_references!=null) return m.max_references?'最多 '+m.max_references+' 项参考':'不支持参考'
  if(m.max_images===0 && m.max_videos===0 && m.max_audios===0) return '不支持参考'
  return [m.max_images&&m.max_images+' 图',m.max_videos&&m.max_videos+' 视频',m.max_audios&&m.max_audios+' 音频'].filter(Boolean).join(' · ')
}
function durationLabel(m:Model){
  if(m.durations?.length) return m.durations.length>6 ? m.durations.length+' 档时长' : m.durations.join(' / ')+'s'
  if(m.min_duration>0 && m.max_duration>=m.min_duration) return m.min_duration===m.max_duration?m.min_duration+'s':m.min_duration+'–'+m.max_duration+'s'
  return '时长未提供'
}
const states={available:'可用',flaky:'波动',unavailable:'不可用',maintenance:'维护中',soldout:'售罄',listed:'目录可用',unknown:'状态未知'}
function ratio(value:string){
  const [w,h]=value.split(':').map(Number)
  return w&&h?w/h:1
}
const ratios=computed(()=>[...selectedModel.value?.aspect_ratios??[]].sort((a,b)=>ratio(b)-ratio(a)))
function frame(value:string){
  const r=ratio(value)
  return {width:Math.min(17,13*Math.sqrt(r))+'px',height:Math.min(17,13/Math.sqrt(r))+'px'}
}
const index=computed(()=>Math.max(0,durations.value.indexOf(draft.duration)))
const ticks=computed(()=>{
  const values=durations.value
  if(values.length<=5) return values.map((_,i)=>i)
  const end=values.length-1
  const step=(values[end]??0)>30?15:10
  const nice=values.map((v,i)=>v%step===0?i:-1).filter(i=>i>=2&&i<=end-2)
  return [0,...nice,end]
})
function setTime(input:HTMLInputElement) {
  const value=input.valueAsNumber
  if(Number.isFinite(value) && durations.value.length){
    draft.duration=durations.value.reduce((a,b)=>Math.abs(b-value)<Math.abs(a-value)?b:a)
  }
  input.value=String(draft.duration)
}
</script>
<template>
  <StudioMenu label="生成类型" :width="200" class="mode">
    <template #trigger="{open}">
      <Video v-if="video"/><ImageIcon v-else/>{{mediaLabel[media]}}生成<ChevronDown class="caret" :class="{up:open}"/>
    </template>
    <template #default="{close}">
      <div class="heading">创作类型</div>
      <button v-for="kind in kinds" :key="kind" class="option" :aria-pressed="kind===media" @click="choose(kind);close()">
        <Video v-if="kind==='video'"/><ImageIcon v-else/>{{mediaLabel[kind]}}生成<Check v-if="kind===media" class="check"/>
      </button>
    </template>
  </StudioMenu>

  <StudioMenu label="平台模型" :width="400" class="model" @open="query=''">
    <template #trigger>
      <Box/><span class="ellipsis">{{selectedModel?.name||(catalogBusy?'读取中…':'暂无可用模型')}}</span>
    </template>
    <template #default="{close}">
      <div class="search"><Search/><input v-model="query" type="search" placeholder="搜索模型" aria-label="搜索模型" @keydown.enter.prevent="filtered.length===1&&filtered[0]?.available&&(choose(media,filtered[0].id),close())"></div>
      <div role="listbox" aria-label="可选模型">
        <button v-for="m in filtered" :key="m.id" class="option product" role="option" :data-model="m.id" :aria-selected="m.id===draft.model"
          :disabled="!m.available" @click="choose(media,m.id);close()">
          <span class="symbol"><Video v-if="video"/><ImageIcon v-else/></span>
          <span class="info">
            <span class="ellipsis">{{m.name}}</span>
            <span class="tags">
              <span>{{states[m.status??'unknown']}}</span>
              <span v-if="referenceLabel(m)">{{referenceLabel(m)}}</span>
              <span v-if="video">{{durationLabel(m)}}</span>
              <span v-if="m.resolutions?.length">{{m.resolutions.join(' / ').toUpperCase()}}</span>
            </span>
          </span>
          <Check v-if="m.id===draft.model" class="check"/>
        </button>
        <p v-if="!filtered.length" class="no-result">{{catalogBusy?'正在读取目录…':query?'未找到匹配的模型':'尚未获取到'+mediaLabel[media]+'模型'}}</p>
      </div>
    </template>
  </StudioMenu>

  <StudioMenu label="参考素材" :width="208" class="library">
    <template #trigger><Images/>参考素材</template>
    <template #default="{close}">
      <div class="heading">添加参考素材</div>
      <button class="option" @click="close();emit('upload')"><Upload/>上传本地素材</button>
      <button class="option" @click="close();emit('recent')"><Images/>从最近上传选择</button>
    </template>
  </StudioMenu>

  <StudioMenu label="画面比例和分辨率" :width="337" class="specs" :disabled="!selectedModel">
    <template #trigger>
      <template v-if="selectedModel&&draft.aspect_ratio"><i class="frame" :style="frame(draft.aspect_ratio)"/>{{draft.aspect_ratio}}</template>
      <span v-if="selectedModel&&draft.aspect_ratio&&draft.resolution" class="dot">·</span>
      <template v-if="selectedModel&&draft.resolution">{{draft.resolution.toUpperCase()}}</template>
      <span v-else-if="!selectedModel||!draft.aspect_ratio">规格待定</span>
    </template>
    <template #default>
      <div class="format">
        <div class="heading">画面比例</div>
        <div v-if="ratios.length" class="options ratios" role="group" aria-label="画面比例">
          <button v-for="r in ratios" :key="r" :aria-pressed="draft.aspect_ratio===r" @click="draft.aspect_ratio=r">
            <span><i class="frame" :style="frame(r)"/></span>{{r}}
          </button>
        </div>
        <p v-else class="heading">暂无比例信息</p>
        <div class="heading">分辨率</div>
        <div v-if="selectedModel?.resolutions?.length" class="options resolution priced" role="group" aria-label="分辨率">
          <button v-for="r in selectedModel.resolutions" :key="r" :aria-pressed="draft.resolution===r" @click="draft.resolution=r">
            {{r.toUpperCase()}}
            <small>{{unitPrice(saleFor(selectedModel,r))}}</small>
          </button>
        </div>
        <p v-else class="heading">暂无分辨率信息</p>
      </div>
    </template>
  </StudioMenu>

  <StudioMenu v-if="video" label="生成时长" :width="400" class="duration" :disabled="!durations.length">
    <template #trigger><Clock3/>{{draft.duration>0&&durations.includes(draft.duration)?draft.duration+'s':'时长待定'}}</template>
    <template #default>
      <div class="length">
        <div class="heading">选择视频生成时长</div>
        <p v-if="durations.length===1">固定 {{durations[0]}} 秒</p>
        <div v-else-if="durations.length" class="timing">
          <div class="track">
            <input type="range" aria-label="时长滑杆" :aria-valuetext="draft.duration+' 秒'" min="0" :max="durations.length-1"
              :value="index" :style="{'--progress':index/Math.max(durations.length-1,1)*100+'%'}"
              @input="draft.duration=durations[($event.target as HTMLInputElement).valueAsNumber]??draft.duration">
            <div class="ticks">
              <button v-for="i in ticks" :key="i" :style="{left:i/Math.max(durations.length-1,1)*100+'%'}" @click="draft.duration=durations[i]??draft.duration">{{durations[i]}}</button>
            </div>
          </div>
          <label class="seconds"><input type="number" aria-label="秒数" inputmode="numeric" :value="draft.duration" :min="durations[0]" :max="durations[durations.length-1]"
            @change="setTime($event.target as HTMLInputElement)" @keydown.enter.prevent="setTime($event.target as HTMLInputElement)">s</label>
        </div>
        <p v-else>暂无可选时长</p>
      </div>
    </template>
  </StudioMenu>
</template>

<style scoped>
.caret{width:13px!important;height:13px!important;transition:transform .16s}
.up{transform:rotate(180deg)}
.heading{font-size:12px;color:#a7a7ab;padding:7px 11px 4px}
.option{display:flex;align-items:center;gap:9px;padding:0 12px;width:100%;min-height:37px;border-radius:11px;margin-bottom:2px;text-align:left}
.option:hover:not(:disabled),.option[aria-selected=true],.option[aria-pressed=true]{background:#ffffff12}
.option:focus-visible,.options button:focus-visible{outline-offset:-2px}
.check{margin-left:auto}
.search{display:flex;align-items:center;gap:8px;padding:0 10px;color:#aaa}
.search input[type=search]{background:none;border:none;box-shadow:none;font-size:13px;color:white;padding:0;min-height:34px}
.search input::placeholder{color:#9a9a9d}
.product{min-height:62px;gap:12px;padding-block:7px;font-size:14px}
.symbol{width:36px;height:36px;border-radius:9px;border:1px solid #ffffff17;display:grid;place-items:center;flex:none}
.product[aria-selected=true] .symbol{background:#ffffff08}
.info{display:grid;min-width:0;gap:3px}
.tags{display:flex;gap:4px;flex-wrap:wrap;color:#bdbdc1;font-size:10px}
.tags span{background:#ffffff09;border-radius:4px;padding:0 4px}
.no-result{color:#bbb;padding:18px;text-align:center}
.dot{color:#aaa}
.frame{display:block;border:1.5px solid;border-radius:3px;flex:none}
.format,.length{padding:9px 11px 11px}
.format .heading,.length .heading{padding:0 0 9px}
.options{display:grid;gap:2px;background:#ffffff10;padding:2px;border-radius:11px}
.options button{height:41px;border-radius:9px}
.options button:hover{background:#ffffff09}
.options button[aria-pressed=true]{background:#ffffff18}
.ratios{grid-template-columns:repeat(auto-fit,minmax(min(15%,45px),1fr));margin-bottom:20px}
.ratios button{height:56px;display:grid;justify-items:center;align-content:center;gap:3px;font-size:12px}
.ratios span{display:grid;place-items:center;height:20px}
.resolution{grid-template-columns:repeat(auto-fit,minmax(65px,1fr))}
.resolution.priced{grid-template-columns:repeat(auto-fit,minmax(94px,1fr))}
.resolution.priced button{height:auto;min-height:54px;padding:5px 3px;overflow-wrap:anywhere}
.resolution small{display:block;font-size:11px;color:#bdbdc1;font-variant-numeric:tabular-nums}
.timing{display:flex;align-items:center;gap:24px}
.track{flex:1;min-width:0}
.track input[type=range]{appearance:none;display:block;cursor:pointer;border:0;border-radius:5px;box-shadow:none;min-height:12px;height:12px;margin:5px 0 0;padding:0;background:linear-gradient(to right,#646464 var(--progress),#3a3a3a var(--progress))}
.track input[type=range]:focus-visible{outline:1px solid var(--blue)}
.track input::-webkit-slider-thumb{appearance:none;width:4px;height:16px;border-radius:2px;background:white}
.track input::-moz-range-thumb{width:4px;height:16px;border-radius:2px;border:0;background:white}
.ticks{height:21px;position:relative;color:#bbb;font-size:10px}
.ticks button{position:absolute;top:3px;height:21px;min-width:22px;transform:translateX(-50%)}
.ticks button:hover{color:white}
.seconds{display:flex;align-items:center;gap:2px;width:88px;padding:0 10px;background:#ffffff13;color:#aaa;border-radius:9px}
.seconds input[type=number]{min-height:36px;padding:0 1px;border:none;background:none;box-shadow:none;color:white}
.seconds:focus-within{box-shadow:0 0 0 1px #ffffff36}
.count{padding-inline:7px}
</style>
