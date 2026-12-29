<script setup lang="ts">
import { ArrowUpRight, CircleAlert, Clock3, Info, ListVideo, LockKeyhole, ReceiptText, RefreshCw, Wallet } from '@lucide/vue'
import { issue, list } from '../lib/api'
import { dateOf, isFinal, money, selectedDates, shortId, taskText, taskTone, timeOf, type Entry, type Task } from '../lib/domain'
import { balance, models, page, refreshBalance, taskId } from '../lib/state'
const billing=computed(()=>page.value==='billing')
const tasks=ref<Task[]>([]), entries=ref<Entry[]>([]), date=ref(''), selected=ref(''), loading=ref(false), error=ref('')
const today=dateOf(new Date().toISOString())
const visible=computed(()=>selectedDates(tasks.value,date.value))
const todayTasks=computed(()=>selectedDates(tasks.value,today))
const active=computed(()=>tasks.value.filter(t=>!isFinal(t)))
const focused=computed(()=>visible.value.find(t=>t.id===selected.value)||visible.value.find(t=>t.status==='confirming')||visible.value[0])
const taskEntries=computed(()=>entries.value.filter(e=>e.task_id===focused.value?.id))
const stats=computed(()=>{
  const totals=(kind:Entry['kind'])=>entries.value.reduce((n,e)=>n+(e.kind===kind&&dateOf(e.posted_at)===today?e.amount_mu:0),0)
  return billing.value?[
    {title:'可用余额',value:money(balance.value?.available_mu),info:'扣除冻结后的可用金额',icon:Wallet},
    {title:'当前冻结',value:money(balance.value?.held_mu),info:'含受理结果待确认的任务',icon:LockKeyhole},
    {title:'今日实扣',value:money(totals('charge')),info:'今日退款 '+money(totals('refund')),icon:ReceiptText},
  ]:[
    {title:'今日任务',value:todayTasks.value.length,info:'成功交付 '+todayTasks.value.filter(t=>t.status==='succeeded').length+' 个',icon:ListVideo},
    {title:'正在处理',value:active.value.length,info:'受理待确认 '+active.value.filter(t=>t.status==='confirming').length+' 个',icon:Clock3},
    {title:'今日失败',value:todayTasks.value.filter(t=>t.status==='failed').length,info:'已解冻 '+money(todayTasks.value.filter(t=>t.status==='failed').reduce((n,t)=>n+t.released_mu,0)),icon:CircleAlert},
  ]
})
let serial=0, timer:number
async function usageHistory(id:number) {
  const rows:Entry[]=[]
  let cursor='0'
  while (id===serial) {
    const batch=await list<Entry>('/v1/usage?after_seq='+encodeURIComponent(cursor))
    rows.push(...batch)
    const next=batch.at(-1)?.seq
    if(!next || next===cursor || batch.length<100) break
    cursor=next
  }
  return rows
}
async function refresh(){
  const id=++serial
  window.clearTimeout(timer)
  loading.value=true
  error.value=''
  try{
    const [jobs,usage]=await Promise.all([list<Task>('/v1/tasks'),billing.value?usageHistory(id):Promise.resolve([])])
    if(serial!==id) return
    tasks.value=jobs
    entries.value=usage
    refreshBalance()
    if(active.value.length) timer=window.setTimeout(refresh,5000)
  }catch(err){ if(id===serial) error.value=issue(err) }
  finally {if(id===serial) loading.value=false}
}
watch([page,taskId],()=>{date.value='';selected.value=taskId.value;refresh()},{immediate:true})
onUnmounted(()=>{serial++;window.clearTimeout(timer)})
</script>
<template>
  <div class="stack">
    <section class="trio">
      <div v-for="s in stats" :key="s.title" class="panel stat">
        <span class="tile"><component :is="s.icon"/></span>
        <span class="muted">{{s.title}}</span>
        <b>{{loading&&!tasks.length?'—':s.value}}</b><small>{{s.info}}</small>
      </div>
    </section>
    <section class="panel list">
      <p v-if="tasks.length>=100&&!billing" class="notice">统计与日期筛选仅覆盖最近 100 笔任务。查询更早的记录请使用任务 ID。</p>
      <div class="between filters">
        <h2>{{billing?'任务账单':'全部任务'}} <small v-if="tasks.length>=100">最近 100 笔</small></h2>
        <div class="row">
          <button class="icon" title="刷新" @click="refresh"><RefreshCw :class="{spin:loading}"/></button>
          <button v-if="date" class="link" @click="date=''">全部日期</button>
          <input v-model="date" aria-label="按提交日期筛选" type="date">
        </div>
      </div>
      <p v-if="error" class="notice error">{{error}}</p>
      <template v-else-if="visible.length">
      <div class="compact">
        <div v-for="t in visible" :key="t.id" class="compact-row" @click="selected=t.id">
          <div class="between">
            <a :href="'#result/'+t.id" class="link">{{shortId(t.id)}} <ArrowUpRight/></a>
            <span class="badge" :class="taskTone(t)">{{taskText(t)}}</span>
          </div>
          <div class="between">
            <b>{{models.find(m=>m.id===t.model)?.name||t.model}}</b>
            <small>{{dateOf(t.created_at).slice(5)}} {{timeOf(t.created_at)}}</small>
          </div>
          <div v-if="billing" class="kv"><span>原冻结 {{money(t.authorized_mu)}}</span><span class="green">已解冻 {{money(t.released_mu)}}</span></div>
          <div class="kv"><span>{{billing?'当前冻结 '+money(t.held_mu):t.resolution+' / '+(t.operation==='video'?t.duration+' 秒':'1 张')}}</span><span>实扣 {{money(t.charged_mu)}}</span></div>
        </div>
      </div>
      <div class="scroll">
        <table>
          <thead><tr>
            <th>任务 ID</th><th>{{billing?'计费项目':'平台模型'}}</th>
            <template v-if="billing"><th>原冻结</th><th>已解冻</th><th>当前冻结</th><th>实际扣款</th><th>状态</th></template>
            <template v-else><th>提交时间</th><th>生成规格</th><th>实扣</th><th>状态</th><th>操作</th></template>
          </tr></thead>
          <tbody>
            <tr v-for="t in visible" :key="t.id" @click="selected=t.id">
              <td><a :href="'#result/'+t.id" :title="t.id" :class="{blue:focused===t}">{{shortId(t.id)}}</a></td>
              <td>{{models.find(m=>m.id===t.model)?.name||t.model}}</td>
              <template v-if="billing">
                <td>{{money(t.authorized_mu)}}</td><td :class="{green:t.released_mu>0}">{{money(t.released_mu)}}</td><td>{{money(t.held_mu)}}</td><td>{{money(t.charged_mu)}}</td>
                <td><span class="badge" :class="t.held_mu?'amber':t.charged_mu?'green':''">{{t.held_mu?'冻结中':t.refunded_mu?'已退款':t.charged_mu?'已结算':'已解冻'}}</span></td>
              </template>
              <template v-else>
                <td>{{dateOf(t.created_at).slice(5)}} {{timeOf(t.created_at)}}</td>
                <td>{{t.resolution}} / {{t.operation==='video'?t.duration+' 秒':'1 张'}}</td>
                <td>{{money(t.charged_mu)}}</td>
                <td><span class="badge" :class="taskTone(t)">{{taskText(t)}}</span></td>
                <td><a :href="'#result/'+t.id" class="link">{{t.status==='succeeded'?'查看结果':isFinal(t)?'解冻明细':'查看进度'}}</a></td>
              </template>
            </tr>
          </tbody>
        </table>
      </div>
      </template>
      <div v-else class="empty"><ReceiptText v-if="billing"/><ListVideo v-else/>
        <p>{{loading?'正在查询…':date?'所选日期暂无记录':'还没有任务记录'}}</p>
        <a v-if="!loading" href="#studio" class="btn">打开生成调试</a>
      </div>
      <div v-if="focused" class="between notice detail" :class="{warn:focused.status==='confirming'}">
        <div>
          <h3 class="row"><Info/>任务 {{shortId(focused.id)}} · {{billing?'计费明细':taskText(focused)}}</h3>
          <p v-if="billing">原冻结 {{money(focused.authorized_mu)}}，已解冻 {{money(focused.released_mu)}}，实扣 {{money(focused.charged_mu)}}，已退款 {{money(focused.refunded_mu)}}。</p>
          <p v-else-if="focused.status==='confirming'">正在核实接单结果，请勿重复提交。</p>
          <p v-else class="wrap">{{focused.failure?.message||focused.prompt}}</p>
          <small v-for="entry in taskEntries" :key="entry.entry_id">流水 #{{entry.seq}}　{{timeOf(entry.posted_at)}}　{{entry.kind==='refund'?'退款':'扣款'}} {{money(entry.amount_mu)}}　</small>
        </div>
        <a :href="'#result/'+focused.id" class="link">查看详情 <ArrowUpRight/></a>
      </div>
    </section>
  </div>
</template>
<style scoped>
.stat{position:relative;padding:20px 22px}
.stat b{display:block;font-size:28px;margin:10px 0 12px;overflow-wrap:anywhere}
.stat .tile{position:absolute;right:20px}
.stat:nth-child(2) .tile{color:#7044cf;background:#f0eaff}
.stat:nth-child(3) .tile{color:var(--green);background:#e5f7f0}
.list{padding:0;overflow:hidden}
.filters{padding:21px var(--pad);flex-wrap:wrap}
.filters input{width:161px}
tbody tr{cursor:pointer}
tbody tr:hover{background:#f7faff}
.detail{margin:var(--pad)}
.detail h3{margin-bottom:5px}
.detail a{flex:none}
.detail p{display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden}
.compact{display:none}
.scroll{max-height:60vh}
th{position:sticky;top:0}
@media(max-width:760px){
  .compact{display:block}
  .compact-row{border-top:1px solid var(--line);padding:14px var(--pad)}
  .compact-row .between{margin-bottom:5px}
  .compact-row .kv{min-height:24px;font-size:13px}
  .scroll{display:none}
  .trio{grid-template-columns:repeat(3,minmax(0,1fr));gap:7px}
  .stat{padding:12px 8px;font-size:13px}
  .stat .tile{display:none}
  .stat b{font-size:17px;margin:5px 0}
  .stat small{font-size:11px}
  .filters input{width:133px}
  .filters{padding-block:14px}
  .detail{flex-wrap:wrap}
}
</style>
