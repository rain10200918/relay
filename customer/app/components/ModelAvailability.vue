<script setup lang="ts">
import { ArrowUpRight, ChevronDown, Clapperboard, Copy, Image as Picture, Layers, RefreshCw, Search } from '@lucide/vue'
import { mediaLabel, money, unitPrice, type Model, type Mode } from '../lib/domain'
import { chooseTime, estimateSale, saleFor, videoDurations } from '../lib/catalog'
import { catalogBusy, catalogTime, catalogWarnings, copy, draft, go, models, modelSearch, refreshCatalog, selectModel } from '../lib/state'

const logos=new Map([
  ['seedance-2.6','/model-logos/bytedance.svg'],
  ['seedance-2.5','/model-logos/bytedance.svg'],
  ['happywan','/model-logos/wan.png'],
  ['gpt-image-2.6','/model-logos/openai.svg'],
])
const types=[
  {key:'all',label:'全部模型',icon:Layers},
  {key:'video',label:'视频',icon:Clapperboard},
  {key:'image',label:'图片',icon:Picture},
] as const
const states={
  all:'全部状态',available:'可用',flaky:'波动',unavailable:'不可用',
  maintenance:'维护中',soldout:'售罄',listed:'目录上架',unknown:'待确认',
} as const
const kind=ref<Mode|'all'>('all')
const status=ref<keyof typeof states>('all')
const search=modelSearch
const updated=computed(()=>Date.parse(catalogTime.value))
const refreshing=computed(()=>catalogBusy.value)
const details=ref<string[]>([])

const clock=(time:number)=>new Date(time).toLocaleTimeString('zh-CN',{hour12:false})
// In read-only mode `available` just permits draft editing. Only an actual
// observation can justify a health badge, even if a model is listed.
const current=(m:Model)=>m.status??'unknown'
const canEdit=(m:Model)=>m.available
function stateLabel(m:Model){
  if(current(m)==='available') return m.source==='account'?'账户可用':'公示可用'
  return states[current(m)]
}
function observed(value?:string) {
  if(!value || !Number.isFinite(Date.parse(value))) return ''
  const date=new Date(value)
  return date.toDateString()===new Date().toDateString()?clock(date.getTime()):date.toLocaleString('zh-CN',{hour12:false})
}
function duration(m:Model,short=false) {
  if(short && m.durations && m.durations.length>6) return m.durations.length+' 档时长'
  if(m.durations?.length) return m.durations.join('、')+' 秒'
  if(!m.min_duration||!m.max_duration) return '未提供'
  return (m.min_duration===m.max_duration?m.min_duration:m.min_duration+'–'+m.max_duration)+' 秒'
}
function referenceLimit(m:Model){
  const limits=[]
  if(m.max_images!=null) limits.push(m.max_images+' 张图片')
  if(m.max_videos!=null) limits.push(m.max_videos+' 段视频')
  if(m.max_audios!=null) limits.push(m.max_audios+' 段音频')
  if(m.max_references!=null) limits.push('合计最多 '+m.max_references+' 项')
  return limits.join('、')||'未提供'
}
const matching=computed(()=>{
  const q=search.value.trim().toLowerCase()
  return models.value.filter(m=>(m.name+' '+m.id).toLowerCase().includes(q))
})
const byType=computed(()=>matching.value.filter(m=>kind.value==='all'||m.media===kind.value))
// Preview choices stay local until the user explicitly opens a draft.
type Trial={resolution:string;duration:number}
const trials=reactive(new Map<string,Trial>())
function preview(model:Model){
  const previous=trials.get(model.id)??(model.id===draft.model?draft:undefined)
  const resolution=model.resolutions?.find(r=>r.toLowerCase()===previous?.resolution.toLowerCase())??model.resolutions?.[0]??''
  const trial={resolution,duration:chooseTime(model,previous?.duration)}
  const options=videoDurations(model)
  const rate=saleFor(model,resolution)
  const estimate=estimateSale(model,resolution,trial.duration)
  return {model,trial,options,rate,estimate}
}
const visible=computed(()=>byType.value.filter(m=>status.value==='all'||current(m)===status.value).map(preview))
function reset(){
  search.value=''
  kind.value='all'
  status.value='all'
}
function useModel(model:Model,trial:Trial){
  if(!canEdit(model)) return
  if(draft.model!==model.id) selectModel(model.media,model.id)
  Object.assign(draft,trial)
  go('studio')
}
const refresh=refreshCatalog
</script>

<template>
  <section aria-label="模型可用性" class="availability">
    <div class="between toolbar">
      <div class="types row" role="group" aria-label="模型类别">
        <button v-for="t in types" :key="t.key" class="row" :aria-pressed="kind===t.key" @click="kind=t.key">
          <component :is="t.icon"/>{{t.label}}<span>{{t.key==='all'?matching.length:matching.filter(m=>m.media===t.key).length}}</span>
        </button>
      </div>
      <label class="search"><Search/><input v-model="search" type="search" aria-label="搜索模型名称或 ID" placeholder="搜索模型名称或 ID"></label>
    </div>
    <div class="between filters">
      <div class="row states" role="group" aria-label="可用状态">
        <template v-for="(label,key) in states" :key="key">
          <button v-if="key==='all'||status===key||byType.some(m=>current(m)===key)" :aria-pressed="status===key" @click="status=key">
            <i v-if="key!=='all'" :class="key"/>{{label}}<span>{{key==='all'?byType.length:byType.filter(m=>current(m)===key).length}}</span>
          </button>
        </template>
      </div>
      <div class="row refresh">
        <span aria-live="polite">{{refreshing?'正在获取状态…':updated?'目录读取于 '+clock(updated):'尚未获取状态'}}</span>
        <button class="icon" aria-label="刷新模型状态" title="刷新模型状态" :disabled="refreshing" @click="refresh"><RefreshCw :class="{spin:refreshing}"/></button>
      </div>
    </div>
    <div v-if="catalogWarnings.length" class="notice warn" role="status">
      <p v-for="(message,i) in catalogWarnings" :key="i">{{message}}</p>
    </div>
    <div v-if="visible.length" class="catalog">
      <article v-for="{model,trial,options,rate,estimate} in visible" :key="model.id" class="panel model">
        <div class="between title">
          <div class="row">
            <span class="symbol" :class="model.media" aria-hidden="true">
              <img v-if="logos.has(model.id)" :src="logos.get(model.id)" alt="">
              <Clapperboard v-else-if="model.media==='video'"/>
              <Picture v-else/>
            </span>
            <div>
              <h2 class="wrap">{{model.name}}</h2>
              <button class="code" :title="'复制 '+model.id" @click="copy(model.id)">{{model.id}}<Copy/></button>
            </div>
          </div>
          <span class="indicator" :class="current(model)"><i/>{{stateLabel(model)}}</span>
        </div>
        <div class="between description">
          <span class="wrap">{{mediaLabel[model.media]}}<template v-if="!model.sale_prices?.length && model.resolutions?.length"> · {{model.resolutions.join(' / ').toUpperCase()}}</template><template v-if="model.media==='video' && (model.durations?.length || model.min_duration && model.max_duration)"> · {{duration(model,true)}}</template></span>
          <span v-if="model.variants && model.variants>1">{{model.variants}} 个版本</span>
        </div>
        <div v-if="model.metrics" class="observation">
          <div v-if="model.metrics.success_rate!=null||model.metrics.avg_seconds!=null" class="stats">
            <span v-if="model.metrics.success_rate!=null">成功率 <b>{{model.metrics.success_rate.toFixed(2)}}%</b></span>
            <span v-if="model.metrics.avg_seconds!=null">平均耗时 <b>{{model.metrics.avg_seconds.toFixed(1)}} 秒</b></span>
            <small>公示{{model.metrics.window?' · '+model.metrics.window:''}}</small>
          </div>
          <template v-if="model.metrics.trend?.length">
            <div class="history" role="img" :aria-label="model.name+' 近 '+model.metrics.minutes+' 分钟公示趋势，灰色表示无样本'"
              :style="{gridTemplateColumns:'repeat('+model.metrics.trend.length+', minmax(0,1fr))'}">
              <span v-for="(point,i) in model.metrics.trend" :key="i" :class="point" :title="point==='unknown'?'暂无样本':states[point]"/>
            </div>
            <div class="axis between"><span>近 {{model.metrics.minutes}} 分钟</span><span>最新公示</span></div>
          </template>
        </div>
        <div v-else class="no-sample">该版本未公示运行指标</div>
        <div class="between source">
          <span>状态来源 · {{model.source==='account'?'账户目录':'公开目录'}}</span>
          <span v-if="observed(model.observed_at)">更新于 {{observed(model.observed_at)}}</span>
        </div>
        <template v-if="model.sale_prices.length">
          <span class="rate-label">平台售价</span>
          <div class="rates" role="group" :aria-label="model.name+' 平台售价与分辨率'">
            <button v-for="r in model.resolutions" :key="r" :aria-pressed="r===trial.resolution"
              @click="trials.set(model.id,{...trial,resolution:r})">
              {{r.toUpperCase()}} <span>{{unitPrice(saleFor(model,r))}}</span>
            </button>
          </div>
          <div class="between pricing">
            <div class="row">
              <span>费用预估</span>
              <StudioMenu v-if="options.length>1" :label="model.name+' 试算时长'" :width="132" class="timing">
                <template #trigger>{{trial.duration}} 秒<ChevronDown/></template>
                <template #default="{close}">
                  <button v-for="t in options" :key="t" class="seconds" :aria-pressed="trial.duration===t"
                    @click="trials.set(model.id,{...trial,duration:t});close()">{{t}} 秒</button>
                </template>
              </StudioMenu>
              <span v-else>{{model.media==='image'?'1 张':trial.duration?trial.duration+' 秒':'1 条'}}</span>
            </div>
            <b aria-live="polite">{{estimate?money(estimate.total_mu):rate?'时长待定':'未定价'}}</b>
          </div>
        </template>
        <div v-else class="between pricing"><span>平台售价</span><span>暂未定价</span></div>
        <div class="between actions">
          <button class="row" :aria-expanded="details.includes(model.id)" @click="details=details.includes(model.id)?details.filter(id=>id!==model.id):[...details,model.id]">模型规格<ChevronDown/></button>
          <button class="row create" :disabled="!canEdit(model)" @click="useModel(model,trial)">编辑草稿<ArrowUpRight/></button>
        </div>
        <dl v-if="details.includes(model.id)">
          <dt>画面比例</dt><dd>{{model.aspect_ratios?.join('、')||'未提供'}}</dd>
          <template v-if="model.media==='video'">
            <dt>生成时长</dt><dd>{{duration(model)}}</dd>
          </template>
          <dt>参考上限</dt>
          <dd>{{referenceLimit(model)}}</dd>
        </dl>
      </article>
    </div>
    <div v-else class="empty panel">
      <p>{{!models.length?(refreshing?'正在读取模型目录…':'暂无可选模型'):'没有符合当前筛选条件的模型'}}</p>
      <button v-if="models.length" class="btn" @click="reset">清空筛选</button>
      <button v-else-if="!refreshing" class="btn" @click="refresh">重新获取</button>
    </div>
    <p class="foot">选择分辨率和时长，按平台售价估算单次生成费用。编辑草稿不会扣费。目录上架表示运行状态尚未公示，灰色趋势块表示无样本。</p>
  </section>
</template>

<style scoped>
.availability{font-size:13px;min-width:0}
.toolbar,.filters{flex-wrap:wrap;gap:12px}
.types{background:var(--panel);border:1px solid var(--line);border-radius:12px;padding:4px;gap:3px}
.types button,.states button{min-height:35px;gap:7px;border-radius:8px;color:var(--muted);padding-inline:14px}
.types button[aria-pressed=true],.states button[aria-pressed=true]{color:var(--ink);background:#ffffff12}
.types button:hover,.states button:hover{color:var(--ink)}
.types span,.states span{opacity:.78;font-size:12px}
.types svg{width:16px;height:16px}
.search{width:min(100%,290px);display:flex;align-items:center;position:relative}
.search svg{position:absolute;left:13px;color:var(--muted)}
.search input[type=search]{padding-left:39px;color:var(--ink);border-radius:11px;border:1px solid var(--line);background:#1a1a1a;min-height:41px}
.search input[type=search]:focus{border-color:var(--blue)}
.filters{margin:14px 0 18px}
.states{gap:2px;flex-wrap:wrap}
.states button,.indicator{display:flex;align-items:center;white-space:nowrap;font-size:12px}
.states button{padding-inline:10px;min-height:30px;gap:6px}
.available{--status:var(--green)}
.unavailable{--status:var(--red)}
.maintenance{--status:#bda1ff}
.flaky,.soldout{--status:var(--amber)}
.listed{--status:var(--blue)}
.unknown{--status:#515158}
.states i,.indicator i{display:inline-block;width:7px;height:7px;background:var(--status);border-radius:50%}
.refresh,.foot,.axis{color:var(--muted);font-size:12px}
.refresh{gap:4px}
.refresh svg{height:15px;width:15px}
.notice{margin:0 0 16px}
.catalog{display:grid;gap:16px;grid-template-columns:repeat(auto-fit,minmax(min(100%,395px),1fr));align-items:start}
.model{min-width:0;padding:20px 21px 10px;border-radius:16px}
.title{align-items:flex-start}
.title>.row{gap:12px}
.symbol{display:grid;place-items:center;border-radius:12px;width:42px;height:42px;background:#253345;color:#a3ccff;flex:none}
.symbol.image{background:#372e4a;color:#cfb3ff}
.symbol img{width:100%;height:100%;border-radius:inherit;object-fit:contain;padding:16%;background:#fafbff}
.symbol svg{width:21px;height:21px}
.code{display:flex;align-items:center;gap:6px;font:12px/1.5 ui-monospace,monospace;color:var(--muted);overflow-wrap:anywhere;text-align:left}
.code:hover,.actions button:hover:not(:disabled){color:white}
.code svg{width:12px;height:12px;opacity:.75}
.indicator{flex:none;color:var(--status);background:color-mix(in srgb,var(--status) 11%,transparent);border-radius:20px;gap:6px;padding:4px 10px;margin-top:1px}
.indicator.unknown{color:var(--muted);background:#ffffff0a}
.description{margin:20px 0 16px;color:#babac1;gap:6px;flex-wrap:wrap}
.description b{font-size:15px;color:var(--ink);font-weight:500}
.rate-label{color:var(--muted)}
.rates{display:flex;flex-wrap:wrap;gap:6px;margin:8px 0 10px}
.rates button{flex:1 1 auto;display:grid;gap:2px;padding:6px 9px;border:1px solid var(--line);border-radius:9px;font-size:12px;color:var(--text)}
.rates span{color:var(--muted);font-variant-numeric:tabular-nums}
.rates button[aria-pressed=true]{border-color:var(--blue);background:var(--blue-soft)}
.rates button[aria-pressed=true] span{color:var(--blue)}
.rates button:hover,.seconds:hover,.seconds[aria-pressed=true]{background:#ffffff10}
.pricing,.source{color:var(--muted);gap:5px 12px;flex-wrap:wrap}
.pricing b{color:var(--ink);font-size:16px;font-weight:550;font-variant-numeric:tabular-nums}
.pricing :deep(.timing){background:#ffffff0c;height:29px}
.seconds{display:block;width:100%;padding:8px;border-radius:10px}
.source{font-size:12px;margin:8px 0 14px}
.stats{display:flex;align-items:baseline;gap:5px 16px;flex-wrap:wrap;font-size:12px;color:var(--muted);margin-bottom:12px}
.stats b{font-size:15px;font-weight:550;color:var(--text);margin-left:3px;font-variant-numeric:tabular-nums}
.stats small{margin-left:auto;font-size:11px}
.no-sample{display:grid;place-items:center;background:#ffffff04;color:var(--muted);font-size:12px;min-height:64px;border-radius:8px}
.history{display:grid;grid-template-columns:repeat(15,minmax(0,1fr));gap:4px}
.history span{background:var(--status);height:10px;border-radius:3px}
.history .unknown{background:#3a3a40}
.axis{font-size:11px;margin-top:6px}
.actions{margin-top:14px;border-top:1px solid var(--line);padding-top:7px;color:var(--muted)}
.actions button{min-height:34px;gap:5px}
.actions svg{width:15px;height:15px}
.actions [aria-expanded=true] svg{transform:rotate(180deg)}
.create{color:var(--blue)}
.create:disabled{color:var(--muted)}
dl{display:grid;grid-template-columns:auto 1fr;gap:9px 20px;margin:5px 0 8px;padding-top:13px;border-top:1px solid var(--line)}
dt{color:var(--muted)}
dd{margin:0;color:var(--text);overflow-wrap:anywhere}
.foot{margin:17px 0;line-height:1.7}
@media(max-width:800px){
  .search{width:100%}
  .filters{margin:10px 0 12px;gap:4px}
  .refresh{margin-left:auto}
  .types{width:100%}
  .types button{flex:1 0 auto;justify-content:center;white-space:nowrap;padding-inline:4px;gap:5px}
  .catalog{gap:12px}
  .model{padding:16px 15px 8px}
}
@media(max-width:410px){
  .types svg{display:none}
  .description{font-size:12px}
  .title>.row{gap:8px}
  .symbol{width:35px;height:35px}
  .title h2{font-size:15px}
}
</style>
