<script setup lang="ts">
import { ArrowUpRight, Check, Clock3, Copy, Download, LoaderCircle, RefreshCw, TriangleAlert, X } from '@lucide/vue'
import { issue, request, objectURL } from '../lib/api'
import { dateOf, isFinal, money, shortId, taskText, taskTone, timeOf, type Task } from '../lib/domain'
import { copy, mode, models, refreshBalance, reuse, taskId } from '../lib/state'
const task=ref<Task>(), error=ref(''), loading=ref(false), canceling=ref(false)
const current=computed(()=>task.value)
const video=computed(()=>current.value?.operation==='video')
const status=computed(()=>current.value?.status)
const output=computed(()=>current.value?.outputs?.[0])
const progress=computed(()=>{
  const done=status.value==='succeeded'
  if(status.value==='failed'||status.value==='canceled') return ['任务受理',status.value==='failed'?'交付失败':'任务取消','订单关闭']
  if(status.value==='confirming') return ['任务受理','等待受理确认','转存与文件校验','交付完成']
  return ['任务受理',done?'生成完成':'生成中','转存与文件校验','交付完成']
})
const reached=computed(()=>status.value==='succeeded'?4:status.value==='failed'||status.value==='canceled'?3:status.value==='transferring'?2:1)
let serial=0
let timer:number
async function load(cancel=false) {
  const generation=++serial
  window.clearTimeout(timer)
  if(cancel) canceling.value=true
  loading.value=true
  error.value=''
  try {
    const path='/v1/tasks/'+encodeURIComponent(taskId.value)
    const result=await request<Task>(cancel?path+'/cancel':path,cancel?null:undefined)
    if(serial!==generation) return
    task.value=result
    if(isFinal(result)) refreshBalance()
    else timer=window.setTimeout(load,2000)
  } catch(err){
    if(serial===generation) {
      error.value=issue(err)
      if(task.value&&!isFinal(task.value)) timer=window.setTimeout(load,5000)
    }
  } finally {
    if(serial===generation) {loading.value=false;canceling.value=false}
  }
}
function cancelTask() {
  if(window.confirm('申请取消当前任务？若生成先完成，仍会按交付结果结算。')) load(true)
}
watch(taskId,()=>{task.value=undefined;load()},{immediate:true})
onUnmounted(()=>{serial++;window.clearTimeout(timer)})
</script>
<template>
  <div v-if="!task" class="panel empty">
    <LoaderCircle v-if="loading" class="spin"/><TriangleAlert v-else/>
    {{loading?'正在查询任务…':error}}
    <button v-if="!loading" class="btn" @click="load()">重新查询</button>
    <a href="#tasks" class="link">返回任务记录</a>
  </div>
  <div v-else class="result grid">
    <section class="panel work">
      <div class="between panel-head">
        <div class="row"><h2>{{video?'视频':'图片'}}生成</h2><span class="badge" :class="taskTone(task)">{{taskText(task)}}</span></div>
        <button class="link id" :title="task.id" @click="copy(task.id)">{{shortId(task.id)}}<Copy/></button>
      </div>
      <div class="viewer">
        <template v-if="output">
          <video v-if="video" :key="output.url" :src="objectURL(output.url)" controls playsinline preload="metadata"/>
          <img v-else :src="objectURL(output.url)" alt="任务生成结果">
          <span v-if="mode==='mock'" class="mock">本地模拟结果</span>
        </template>
        <div v-else class="waiting">
          <LoaderCircle v-if="!isFinal(task)" class="spin"/><TriangleAlert v-else/>
          <h2>{{taskText(task)}}</h2>
          <span v-if="task.failure">{{task.failure.message}}（{{task.failure.code}}）</span>
          <span v-else-if="status==='confirming'">平台正在核查受理结果，请勿重复提交。</span>
          <span v-else-if="status==='succeeded'">交付文件暂不可用或已过期，请刷新后检查。</span>
          <span v-else-if="!isFinal(task)">进度会自动更新，也可以稍后在任务记录中查看。</span>
        </div>
      </div>
      <div class="between specs">
        <div><h2>{{models.find(m=>m.id===task?.model)?.name||task.model}}</h2>
          <span class="muted">{{task.resolution}}　/　{{task.aspect_ratio}}　/　{{video?task.duration+' 秒':'1 张'}}</span>
        </div>
        <a v-if="output" class="btn primary" :download="task.id+(video?'.mp4':'.'+output.content_type.split('/')[1])" :href="objectURL(output.url)" target="_blank" rel="noreferrer"><Download/>下载{{video?'视频':'图片'}}</a>
        <button v-else-if="!isFinal(task)&&!task.cancel_requested" class="btn" :disabled="canceling" @click="cancelTask"><X/>申请取消</button>
      </div>
      <div v-if="error" class="notice warn">{{error}}</div>
      <div v-if="task.cancel_requested&&!isFinal(task)" class="notice warn">取消已登记，仍待执行结果确认。任务可能先于取消完成。</div>
      <div v-if="status==='failed'||status==='canceled'" class="notice" :class="{warn:!!task.held_mu}">
        本单已解冻 {{money(task.released_mu)}}，当前冻结 {{money(task.held_mu)}}。实际扣款 {{money(task.charged_mu)}}。
      </div>
      <p class="muted">提示词</p><p class="prompt wrap">{{task.prompt}}</p>
      <button v-if="isFinal(task)" class="link" @click="reuse(task)">使用相同参数 <ArrowUpRight/></button>
      <a v-else class="link" href="#tasks">查看任务记录 <ArrowUpRight/></a>
    </section>
    <div class="stack">
      <section class="panel">
        <div class="between panel-head"><h2>任务进度</h2>
          <button class="link" :disabled="loading" @click="load()"><RefreshCw :class="{spin:loading}"/>刷新</button>
        </div>
        <div v-for="(label,i) in progress" :key="label" class="step row" :class="{done:i<reached,active:i===reached&&!isFinal(task),failed:status==='failed'&&i===1}">
          <span><X v-if="status==='failed'&&i===1"/><Check v-else-if="i<reached"/><Clock3 v-else/></span>{{label}}
          <small v-if="i===0">{{dateOf(task.created_at).slice(5)}} {{timeOf(task.created_at)}}</small>
        </div>
        <div v-if="!isFinal(task)" class="notice" style="margin-top:12px">
          任务已受理，已冻结 {{money(task.held_mu)}}。请保留原任务号，无需重复提交。
          <p v-if="task.release_due_at">若未能交付，将于 {{dateOf(task.release_due_at)}} {{timeOf(task.release_due_at)}} 前解冻。</p>
        </div>
      </section>
      <section class="panel funds">
        <div class="between panel-head"><h2>本单结算</h2><a :href="'#billing/'+task.id" class="link">查看明细 <ArrowUpRight/></a></div>
        <div class="kv"><span>原冻结</span><span>{{money(task.authorized_mu)}}</span></div>
        <div class="kv"><span>已解冻</span><span class="green">{{money(task.released_mu)}}</span></div>
        <div class="kv"><span>当前冻结</span><span>{{money(task.held_mu)}}</span></div>
        <div class="kv"><span>已退款</span><span>{{money(task.refunded_mu)}}</span></div>
        <div class="between"><b>实际扣款</b><strong class="blue">{{money(task.charged_mu)}}</strong></div>
      </section>
    </div>
  </div>
</template>
<style scoped>
.result{grid-template-columns:minmax(0,733fr) minmax(0,407fr)}
.id{color:var(--muted)}
.viewer{width:100%;aspect-ratio:16/9;background:#152137;border-radius:10px;overflow:hidden;position:relative;display:grid;grid-template:100%/100%}
.viewer video,.viewer img{width:100%;height:100%;object-fit:contain}
.waiting{color:white;display:grid;justify-items:center;align-content:center;gap:14px;padding:16px;text-align:center;overflow:auto}
.waiting svg{width:34px;height:34px}
.waiting span{color:#bbc7de;overflow-wrap:anywhere}
.mock{position:absolute;top:12px;left:12px;border-radius:5px;font-size:12px;background:#152137bf;color:white;padding:4px 9px;pointer-events:none}
.specs{margin:26px 0 23px;padding-bottom:28px;border-bottom:1px solid var(--line)}
.specs h2{margin-bottom:6px}
.prompt{line-height:1.95;font-size:15px;white-space:pre-wrap;margin:14px 0 25px}
.work .notice{margin-bottom:18px}
.step{position:relative;gap:16px;min-height:65px;color:var(--muted)}
.step>span{display:grid;place-items:center;height:22px;width:22px;border-radius:50%;background:var(--soft);flex:none}
.step small{margin-left:auto}
.step svg{width:14px;height:14px;stroke-width:2.3}
.step:not(:last-of-type):after{content:'';position:absolute;top:calc(50% + 11px);left:10px;width:2px;height:calc(100% - 22px);background:var(--line)}
.step.done:not(:last-of-type):after{background:#cdeee4}
.step.done{color:var(--ink)}
.step.done>span{color:var(--green);background:#dff7ec}
.step.active>span{color:var(--blue);background:var(--pale)}
.step.failed>span{color:var(--red);background:#fdecef}
.funds{flex:1}
.funds .kv{min-height:45px}
.funds .between:last-child{border-top:1px solid var(--line);padding-top:20px;margin-top:13px}
.funds strong{font-size:26px}
@media(max-width:760px){.result{grid-template-columns:minmax(0,1fr)}.viewer{min-height:200px}.step{min-height:52px}.panel-head{flex-wrap:wrap}.specs{flex-wrap:wrap}.id{font-size:12px}}
</style>
