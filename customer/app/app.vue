<script setup lang="ts">
import { ArrowLeft, ArrowRight, ArrowLeftRight, BookOpen, Boxes, ChevronRight, CodeXml, History, Images, KeyRound, LoaderCircle, Menu, Play, Plus, Search, SquareTerminal, Wallet, WandSparkles, X } from '@lucide/vue'
import { authFailed } from './lib/api'
import { money } from './lib/domain'
import { balance, error, go, init, loading, loadPending, mode, page, pages, readPage, toast, unresolved, watchQuote, type Page } from './lib/state'
const icons={studio:WandSparkles,models:Boxes,assets:Images,tasks:History,keys:KeyRound,guide:SquareTerminal,billing:Wallet}
const nav=[['studio','models','assets','tasks'],['keys','guide'],['billing']] as const
const aliases={confirm:'studio',result:'tasks',upload:'assets'} as Partial<Record<Page,Page>>
const actions:Record<Page,[Page,string,typeof ArrowLeft]>={
  studio:['guide','查看示例代码',CodeXml],confirm:['studio','返回调试',ArrowLeft],
  result:['billing','查看费用明细',ArrowRight],tasks:['studio','新建任务',Plus],
  models:['guide','快速接入',CodeXml],assets:['studio','带入调试',ArrowRight],upload:['assets','返回素材库',ArrowLeft],
  billing:['tasks','查看任务记录',History],keys:['guide','查看接入指南',ArrowRight],guide:['studio','打开生成调试',Play],
}
const current=computed(()=>authFailed.value?'keys':page.value)
const action=computed(()=>actions[current.value])
const drawer=ref(false), query=ref(''), search=ref<HTMLInputElement>()
function keyboard(e:KeyboardEvent) {
  if((e.metaKey||e.ctrlKey)&&e.key.toLowerCase()==='k'){e.preventDefault();search.value?.focus()}
  if(e.key==='Escape') drawer.value=false
}
function route(){drawer.value=false;readPage()}
function lookup(){
  if(query.value.trim()){go('result',query.value.trim());query.value='';search.value?.blur()}
}
watchQuote()
onMounted(()=>{
  loadPending()
  route()
  init()
  window.addEventListener('hashchange',route)
  window.addEventListener('keydown',keyboard)
})
onUnmounted(()=>{
  window.removeEventListener('hashchange',route)
  window.removeEventListener('keydown',keyboard)
})
</script>
<template>
  <button v-if="drawer" class="veil" aria-label="关闭导航" @click="drawer=false"/>
  <aside :class="{open:drawer}" @click="drawer=false">
    <a class="brand row" href="#studio"><img src="/relay.svg" width="35" alt="">映流 Relay</a>
    <nav v-for="section in nav" :key="section[0]">
      <p>{{ pages[section[0]][1] }}</p>
      <a v-for="key in section" :key="key" :href="'#'+key" :aria-current="(aliases[current]||current)===key?'page':undefined">
        <component :is="icons[key]"/>{{ pages[key][0] }}
      </a>
    </nav>
    <div class="nav-bottom">
      <a class="account" href="#billing"><small>可用余额</small><b>{{ money(balance?.available_mu) }}</b><span class="link">账户明细 <ArrowRight/></span></a>
      <a href="#keys" class="profile row"><span>映</span><div><b>{{mode==='mock'?'本地体验':'客户账户'}}</b><br><small>{{mode==='live'?'正式环境':'映流 Relay'}}</small></div><KeyRound/></a>
    </div>
  </aside>
  <div class="layout">
    <header class="between">
      <div class="row crumbs">
        <button aria-label="打开导航" class="icon hamburger" @click="drawer=true"><Menu/></button>
        <strong>客户控制台</strong><ChevronRight/><span>{{ pages[current][1] }}</span>
      </div>
      <div class="row tools">
        <form class="row" @submit.prevent="lookup">
          <button aria-label="搜索任务"><Search/></button>
          <input ref="search" v-model="query" type="search" placeholder="搜索任务 ID" aria-label="搜索任务 ID" maxlength="90">
          <small v-if="!query">⌘ K</small>
        </form>
        <a class="icon" href="#guide" title="快速接入"><BookOpen/></a>
        <a href="#keys" class="env row" :class="{live:mode==='live'}"><i/>{{mode==='mock'?'本地模拟':mode==='live'?'正式环境':'连接中'}}</a>
        <a class="icon" href="/admin/" title="切换至运营后台" aria-label="切换至运营后台"><ArrowLeftRight/></a>
      </div>
    </header>
    <main>
      <div class="title between">
        <h1>{{pages[current][0]}}</h1>
        <a class="btn" :class="{primary:['tasks','guide'].includes(current)}" :href="'#'+action[0]"><component :is="action[2]"/>{{action[1]}}</a>
      </div>
      <div v-if="unresolved&&current!=='confirm'" class="notice warn between" style="margin-bottom:16px">上次提交的结果待确认，请按原请求核查。<a href="#confirm" class="link">继续核查 →</a></div>
      <div v-if="loading" class="empty panel"><LoaderCircle class="spin"/>正在读取账户与模型</div>
      <Developer v-else-if="current==='keys'"/>
      <div v-else-if="error" class="empty panel"><p>{{error}}</p><button class="btn" @click="init">重新加载</button></div>
      <Studio v-else-if="current==='studio'||current==='confirm'"/>
      <Library v-else-if="current==='assets'||current==='upload'"/>
      <Records v-else-if="current==='tasks'||current==='billing'"/>
      <Result v-else-if="current==='result'"/>
      <Developer v-else/>
    </main>
  </div>
  <div v-if="toast" role="status" class="toast row">{{ toast }}<button aria-label="关闭" @click="toast=''"><X/></button></div>
</template>
<style scoped>
aside{position:fixed;inset:0 auto 0 0;width:var(--nav);display:flex;flex-direction:column;background:white;border-right:1px solid var(--line);padding:0 14px;z-index:6;overflow:auto}
.brand{font-size:21px;font-weight:700;height:84px;flex:none;border-bottom:1px solid var(--line);margin:0 6px;padding-left:4px}
nav{margin:18px 0 10px}
nav p{color:#7a8aa3;font-size:12px;padding:0 13px 6px}
nav a{display:flex;gap:12px;align-items:center;color:var(--text);border-radius:8px;font-weight:500;padding:0 14px;height:42px}
nav a+a{margin-top:4px}
nav svg{width:18px;height:18px;color:var(--muted)}
nav a:hover{background:var(--soft)}
nav a[aria-current]{background:var(--pale);color:var(--blue);font-weight:600}
nav a[aria-current] svg{color:inherit}
.nav-bottom{margin-top:auto;padding-top:22px}
.account{display:grid;gap:4px;background:var(--pale);border-radius:10px;padding:12px 14px;margin:0 2px}
.account b{font-size:21px;overflow-wrap:anywhere}
.profile{margin:25px 6px 0;min-height:78px;border-top:1px solid var(--line);padding:4px}
.profile>span{background:#ffe7cd;color:#9b511e;border-radius:50%;display:grid;place-items:center;width:34px;height:34px;font-size:15px;font-weight:600}
.profile svg{margin-left:auto;color:var(--muted)}
.layout{margin-left:var(--nav)}
header{height:66px;background:white;border-bottom:1px solid var(--line);padding:0 28px 0 32px}
.crumbs,.tools{gap:16px;color:var(--muted)}
.crumbs strong{color:var(--ink)}
.crumbs svg{width:14px}
.tools form{background:var(--soft);border-radius:8px;height:36px;padding:0 14px;width:241px;font-size:13px;gap:8px}
.tools form:focus-within{box-shadow:0 0 0 1px var(--blue)}
.tools form input{border:none;background:transparent;box-shadow:none;min-height:0;padding:0;flex:1}
.tools .env{color:var(--ink);font-weight:500;border-left:1px solid var(--line);padding-left:20px;white-space:nowrap}
.env i{width:8px;height:8px;background:var(--green);border-radius:50%}
.env.live i{background:var(--amber)}
main{max-width:1560px;margin:auto;padding:0 32px 32px}
.title{height:94px}
.toast{position:fixed;z-index:12;left:50%;transform:translateX(-50%);bottom:32px;max-width:92vw;width:max-content;background:#16233c;color:white;border-radius:9px;padding:13px 18px;box-shadow:0 8px 40px #0a163522}
.hamburger,.veil{display:none}
@media(max-width:1240px){main,header{padding-inline:20px}.title{height:80px}}
@media(max-width:1050px){
  aside{display:none;width:220px}
  aside.open{display:flex}
  .hamburger,.veil{display:flex}
  .veil{position:fixed;inset:0;background:#16233c55;z-index:5}
}
@media(max-width:760px){
  header{height:58px;gap:6px;padding:0 10px}
  .tools,.crumbs{gap:5px}
  .tools .env{font-size:12px;gap:6px;border:none;padding-left:4px}
  .tools form{width:min(34vw,165px);padding:0 8px;gap:4px}
  .tools form small,.tools .icon:first-of-type,.crumbs>svg,.crumbs span{display:none}
  .crumbs strong{font-size:13px;white-space:nowrap}
  main{padding:0 14px 22px}
  .title{height:72px}
  .title a{font-size:13px}
}
@media(max-width:380px){.crumbs strong{display:none}.tools form{width:44vw}}
</style>
