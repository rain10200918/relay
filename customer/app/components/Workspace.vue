<script setup lang="ts">
import { ArrowRight, UserRound, BookOpen, Activity, CodeXml, History, KeyRound, LoaderCircle, Menu, PanelLeftClose, PanelLeftOpen, Play, Plus, Search, SquareTerminal, Wallet, WandSparkles, X } from '@lucide/vue'
import type { User } from '../lib/account'
import { money } from '../lib/domain'
import { balance, catalogBusy, catalogTime, catalogWarnings, error, go, init, loading, modelSearch, page, pages, readPage, refreshCatalog, refreshBalance, taskId, toast, type Page } from '../lib/state'
defineProps<{user:User}>()
const emit=defineEmits<{update:[User];logout:[];password:[string]}>()
const icons={studio:WandSparkles,models:Activity,tasks:History,keys:KeyRound,guide:SquareTerminal,billing:Wallet}
const nav=[['studio','tasks','models'],['billing','keys','guide']] as const
const aliases={result:'tasks'} as Partial<Record<Page,Page>>
const actions:Record<Page,[Page,string,typeof ArrowRight]>={
  studio:['guide','查看示例代码',CodeXml],profile:['keys','管理 API Key',KeyRound],
  result:['billing','查看费用明细',ArrowRight],tasks:['studio','编辑草稿',Plus],
  models:['guide','快速接入',CodeXml],
  billing:['tasks','查看任务记录',History],keys:['guide','查看接入指南',ArrowRight],guide:['studio','前往创作',Play],
}
const current=page
const creative=computed(()=>current.value==='studio')
const compact=ref(false)
const action=computed(()=>actions[current.value])
const drawer=ref(false), query=ref(''), search=ref<HTMLInputElement>()
function keyboard(e:KeyboardEvent) {
  if((e.metaKey||e.ctrlKey)&&e.key.toLowerCase()==='k'){e.preventDefault();search.value?.focus()}
  if(e.key==='Escape') drawer.value=false
}
function route(){drawer.value=false;readPage()}
const searchLabel='搜索模型或 ID'
function lookup(){
  const value=query.value.trim()
  if(!value) return
  modelSearch.value=value
  go('models')
  query.value=''
  search.value?.blur()
}
let timer:number
function syncVisible(){
  if(!document.hidden&&!loading.value) {
    void refreshCatalog()
    void refreshBalance()
  }
}
async function onPriceChange(event:StorageEvent) {
  if(event.key!=='relay.sale.updated') return
  if(catalogBusy.value) await refreshCatalog()
  if(!document.hidden) await refreshCatalog()
}
const feedState=computed(()=>catalogBusy.value?'同步中':catalogWarnings.value.length?'目录有提示':catalogTime.value?'实时目录':'未连接')
onMounted(()=>{
  route()
  init()
  timer=window.setInterval(syncVisible,30000)
  window.addEventListener('storage',onPriceChange)
  window.addEventListener('hashchange',route)
  window.addEventListener('keydown',keyboard)
})
onUnmounted(()=>{
  window.clearInterval(timer)
  window.removeEventListener('storage',onPriceChange)
  window.removeEventListener('hashchange',route)
  window.removeEventListener('keydown',keyboard)
})
</script>
<template>
  <button v-if="drawer" class="veil" aria-label="关闭导航" @click="drawer=false"/>
  <aside :class="{open:drawer,compact}" @click="drawer=false">
    <a class="brand row" href="#studio" aria-label="映流 Relay"><img src="/relay.svg" width="35" alt=""><span>映流 Relay</span></a>
    <button class="collapse" :aria-label="compact?'展开侧栏':'收起侧栏'" @click="compact=!compact">
      <PanelLeftOpen v-if="compact"/><PanelLeftClose v-else/>
    </button>
    <nav v-for="section in nav" :key="section[0]">
      <a v-for="key in section" :key="key" :href="'#'+key" :title="pages[key][0]" :aria-current="(aliases[current]||current)===key?'page':undefined">
        <component :is="icons[key]"/><span>{{ pages[key][0] }}</span>
      </a>
    </nav>
    <div class="nav-bottom">
      <a class="account" href="#billing">
        <small>可用余额</small><span class="link">账户明细 <ArrowRight/></span>
        <b>{{ money(balance?.available_mu) }}</b>
      </a>
      <a href="#profile" title="个人中心" class="profile row" :aria-current="current==='profile'?'page':undefined">
        <span>{{Array.from(user.name)[0]}}</span>
        <div class="ellipsis"><b>{{user.name}}</b><br><small>个人中心</small></div><UserRound/>
      </a>
    </div>
  </aside>
  <div class="layout" :class="{creative,compact}">
    <header class="between">
      <div class="row crumbs">
        <button aria-label="打开导航" class="icon hamburger" @click="drawer=true"><Menu/></button>
        <strong>映流</strong>
      </div>
      <div class="row tools">
        <form class="row" @submit.prevent="lookup">
          <button aria-label="搜索模型"><Search/></button>
          <input ref="search" v-model="query" type="search" :placeholder="searchLabel" :aria-label="searchLabel" maxlength="90">
          <small v-if="!query">⌘ K</small>
        </form>
        <a class="icon" href="#guide" title="快速接入"><BookOpen/></a>
        <a href="#models" class="env row" :class="{live:!catalogTime||!!catalogWarnings.length}"><i/>{{feedState}}</a>
      </div>
    </header>
    <main>
      <div v-if="!creative" class="title between">
        <h1>{{pages[current][0]}}</h1>
        <a class="btn" :class="{primary:['tasks','guide'].includes(current)}" :href="'#'+action[0]"><component :is="action[2]"/>{{action[1]}}</a>
      </div>
      <AccountProfile v-if="current==='profile'" :user="user" @update="emit('update',$event)" @password="emit('password',$event)" @logout="emit('logout')"/>
      <KeyManager v-else-if="current==='keys'" />
      <Records v-else-if="current==='tasks'||current==='billing'"/>
      <Result v-else-if="current==='result'" :key="taskId"/>
      <div v-else-if="loading" class="empty panel"><LoaderCircle class="spin"/>正在获取模型目录</div>
      <div v-else-if="error" class="empty panel"><p>{{error}}</p><button class="btn" @click="init">重新加载</button></div>
      <Studio v-else-if="current==='studio'"/>
      <ModelAvailability v-else-if="current==='models'"/>
      <Developer v-else/>
    </main>
  </div>
  <div v-if="toast" role="status" class="toast row">{{ toast }}<button aria-label="关闭" @click="toast=''"><X/></button></div>
</template>
<style scoped>
aside{position:fixed;inset:0 auto 0 0;width:var(--nav);display:flex;flex-direction:column;background:#171717;padding:0 12px;z-index:6;overflow:auto}
.brand{height:68px;font-size:19px;font-weight:700;flex:none;margin-left:10px;gap:9px;letter-spacing:-.5px}
.brand img{width:30px}
.collapse{position:absolute;right:15px;top:18px;color:#aeaeae;display:grid;place-items:center;width:32px;height:32px;border-radius:8px}
.collapse:hover,nav a:hover{color:white;background:var(--soft)}
nav{margin-top:8px}
nav+nav{border-top:1px solid var(--line);padding-top:12px;margin-top:12px}
nav a{height:39px;padding-inline:12px;display:flex;align-items:center;gap:13px;border-radius:9px;width:100%;font-weight:500;color:var(--text)}
nav svg{stroke-width:1.8;width:19px;height:19px}
nav a+a{margin-top:2px}
nav a[aria-current]{background:#ffffff10;color:#fff}
.nav-bottom{margin-top:auto;padding-top:22px}
.account{display:grid;grid-template-columns:1fr auto;align-items:center;background:#ffffff08;gap:6px;padding:10px 12px;border-radius:10px;margin:0 2px}
.account b{grid-row:2;grid-column:1/-1;font-size:18px;font-weight:500;overflow-wrap:anywhere}
.account .link{color:#bddeff;font-size:12px;gap:2px}
.profile{margin:12px 6px 0;min-height:68px;border-top:1px solid var(--line);padding:4px}
.profile:hover,.profile[aria-current]{color:var(--blue)}
.profile>span{flex:none;background:#c5e2fd;color:#163555;border-radius:50%;display:grid;place-items:center;width:34px;height:34px;font-size:15px;font-weight:600}
.profile svg{margin-left:auto;color:var(--muted)}
.profile small{font-size:12px}
.layout{margin-left:var(--nav);display:flex;flex-direction:column;min-height:100dvh}
header{padding-inline:24px;height:64px}
.crumbs,.veil{display:none}
.tools{gap:12px;color:var(--muted);margin-left:auto}
.tools form{width:185px;height:33px;border:1px solid #ffffff20;border-radius:18px;padding-inline:12px;gap:8px}
.tools form:focus-within{box-shadow:0 0 0 1px var(--blue)}
.tools form input{color:var(--ink);font-size:13px;border:none;background:transparent;box-shadow:none;min-height:0;padding:0;flex:1}
.tools form input::placeholder{color:#99999e}
.tools form small{font-size:11px}
.tools .icon{color:#cdcdcf}
.tools .icon:hover{color:#fff;background:var(--pale)}
.tools .env{font-size:13px;color:var(--text);padding-left:17px;gap:7px;border-left:1px solid var(--line);white-space:nowrap}
.env i{width:6px;height:6px;background:var(--green);border-radius:50%}
.env.live i{background:var(--amber)}
main{margin:0 auto;width:100%;max-width:1392px;padding:0 clamp(24px,3.6vw,62px) 36px;min-width:0}
.creative main{display:flex;flex-direction:column;flex:1;max-width:clamp(848px,65vw,936px);padding:0 24px 10px}
.title{height:86px}
.inactive{min-height:320px;text-align:center;padding:24px}
.inactive h2{color:var(--ink)}
.inactive p{line-height:1.7}
.inactive a{margin-top:10px}
.toast{position:fixed;z-index:12;left:50%;transform:translateX(-50%);top:18px;max-width:92vw;width:max-content;background:#353535;color:white;border:1px solid var(--line);border-radius:12px;padding:13px 18px;box-shadow:0 8px 40px #0005}
@media(min-width:1051px){
  aside,.layout{--nav:clamp(210px,18vw,240px)}
  .compact{--nav:66px}
  .compact .brand{justify-content:center;margin:0}
  .compact .brand span,.compact nav span,.compact .account,.compact .profile div,.compact .profile svg{display:none}
  .compact .profile{margin-inline:0;justify-content:center}
  .compact .collapse{position:static;align-self:center}
}
@media(max-width:1050px){
  .layout{margin-left:0}
  aside{display:none;width:220px}
  aside.open,.crumbs,.veil{display:flex}
  .collapse{display:none}
  .veil{position:fixed;inset:0;background:#0009;z-index:5}
}
@media(max-width:760px){
  header{padding:0 12px;height:54px}
  .tools,.crumbs{gap:6px}
  .tools form{width:min(34vw,155px);padding-inline:8px}
  .tools form small,.tools .icon:first-of-type{display:none}
  .tools .env{padding-left:3px;font-size:12px;border:0}
  main{padding:0 14px 24px}
  .creative main{padding:0 14px max(6px,env(safe-area-inset-bottom))}
  .title{height:72px}
  .title a{font-size:13px}
}
@media(max-width:365px){.crumbs strong{display:none}}
</style>
