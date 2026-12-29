<script setup lang="ts">
import { KeyRound, Pencil, Plus, RefreshCw, Trash2, X } from '@lucide/vue'
import { keyFields, keyRequest, scopes, type CustomerKey } from '../lib/account'
import { issue, list, request } from '../lib/api'
import { dateOf, money, timeOf } from '../lib/domain'
import { notify } from '../lib/state'

const keys=ref<CustomerKey[]>([])
const loading=ref(true), loadError=ref(''), saving=ref(false), error=ref('')
const secret=ref(''), modal=ref<HTMLDialogElement>(), selected=ref<CustomerKey>()
const fields=ref(keyFields()), enabled=ref(true), revoking=ref(false)
const now=ref(Date.now())
const title=computed(()=>revoking.value?'吊销 API Key':selected.value?'编辑 API Key':'创建 API Key')
function expired(key:CustomerKey){return !!key.expires_at&&Date.parse(key.expires_at)<=now.value}
function timestamp(iso:string){return dateOf(iso)+' '+timeOf(iso)}
async function refresh(){
  loading.value=true
  loadError.value=''
  try { keys.value=await list<CustomerKey>('/v1/keys') }
  catch(err){ loadError.value=issue(err) }
  finally { loading.value=false;now.value=Date.now() }
}
function open(key?:CustomerKey,revoke=false) {
  if(saving.value||loading.value) return
  selected.value=key
  revoking.value=revoke
  fields.value=keyFields(key)
  enabled.value=key?.enabled??true
  error.value=''
  nextTick(()=>modal.value?.showModal())
}
async function submit(){
  if(saving.value) return
  const key=selected.value
  const path=key?'/v1/keys/'+encodeURIComponent(key.id):'/v1/keys'
  error.value=''
  saving.value=true
  try {
    if(key && revoking.value){
      await request(path+'/revoke',{})
      keys.value=keys.value.filter(k=>k.id!==key.id)
      notify('API Key 已吊销')
    } else {
      const parsed=keyRequest(fields.value)
      if(!parsed.body) {error.value=parsed.error;return}
      if(key){
        const updated=await request<{key:CustomerKey}>(path+'/update',{...parsed.body,enabled:enabled.value})
        keys.value=keys.value.map(k=>k.id===key.id?updated.key:k)
        notify('API Key 已更新')
      } else {
        const created=await request<{key:CustomerKey;secret:string}>(path,parsed.body)
        keys.value.unshift(created.key)
        secret.value=created.secret
      }
    }
    now.value=Date.now()
    modal.value?.close()
  } catch(err) {error.value=issue(err)}
  finally {saving.value=false}
}
let timer:number
onMounted(()=>{
  void refresh()
  timer=window.setInterval(()=>now.value=Date.now(),10000)
})
onBeforeUnmount(()=>window.clearInterval(timer))
</script>
<template>
  <section class="panel">
    <div class="between top">
      <div>
        <h2>我的密钥 <small v-if="!loading&&!loadError">{{keys.length}} 个</small></h2>
        <p class="muted">仅用于服务端调用映流 API。请按应用分配权限及限额，妥善保管密钥。</p>
      </div>
      <div class="row">
        <button class="icon" aria-label="刷新密钥列表" :disabled="loading" @click="refresh"><RefreshCw :class="{spin:loading}"/></button>
        <button class="btn primary" :disabled="loading||!!loadError" @click="open()"><Plus/>创建 API Key</button>
      </div>
    </div>
    <div v-if="loadError" class="notice error" role="alert">{{loadError}}</div>
    <div v-else-if="!keys.length" class="empty">
      <KeyRound/>
      <h3>{{loading?'正在加载密钥':'还没有 API Key'}}</h3>
      <p v-if="!loading">创建后可在接入指南中查看调用示例。</p>
    </div>
    <article v-for="key in keys" v-else :key="key.id" class="item">
      <div class="between top">
        <div>
          <div class="row"><h3 class="wrap">{{key.name}}</h3>
            <span class="badge" :class="expired(key)?'amber':key.enabled?'green':''">{{expired(key)?'已过期':key.enabled?'已启用':'已停用'}}</span>
          </div>
          <div class="meta"><code>{{key.prefix}}…</code> <span>{{key.scopes.map(s=>scopes[s]).join(' · ')}}</span></div>
        </div>
        <div class="row">
          <button class="btn" :disabled="loading" @click="open(key)"><Pencil/>编辑</button>
          <button class="btn red" :disabled="loading" @click="open(key,true)"><Trash2/>吊销</button>
        </div>
      </div>
      <div class="metrics">
        <div><small>今日请求 / 每日上限</small><p>{{key.today_requests}} / {{key.daily_limit||'不限'}}</p></div>
        <div><small>累计消费 / 消费上限</small><p>{{money(key.spent_mu)}} / {{key.limit_mu?money(key.limit_mu):'不限'}}</p></div>
        <div><small>累计请求</small><p>{{key.requests}}</p></div>
        <div><small>最后使用</small><p>{{key.last_used_at?timestamp(key.last_used_at):'暂无调用'}}</p></div>
      </div>
      <div class="meta"><span>创建于 {{timestamp(key.created_at)}}</span>
        <span>{{key.expires_at?'到期于 '+timestamp(key.expires_at):'长期有效'}}</span>
      </div>
    </article>
  </section>
  <dialog ref="modal" class="panel" :aria-label="title" @cancel="saving&&$event.preventDefault()">
    <form class="stack" @submit.prevent="submit">
      <div class="between">
        <h2>{{title}}</h2>
        <button type="button" class="icon" aria-label="关闭" :disabled="saving" @click="modal?.close()"><X/></button>
      </div>
      <div v-if="revoking" class="wrap">确认永久吊销 <b>{{selected?.name}}</b>（{{selected?.prefix}}…）？使用此密钥的应用将立即失去访问权限，吊销后无法恢复。</div>
      <template v-else>
        <label>名称<input v-model="fields.name" maxlength="60" autofocus required placeholder="填写应用名称"></label>
        <fieldset>
          <legend>访问权限</legend>
          <div class="pair">
            <label v-for="(label,scope) in scopes" :key="scope" class="row">
              <input v-model="fields.scopes" type="checkbox" :value="scope">{{label}}
            </label>
          </div>
        </fieldset>
        <div class="limits">
          <label>每日请求上限<input v-model="fields.daily" required maxlength="8" inputmode="numeric"></label>
          <label>累计消费上限（元）<input v-model="fields.limit" required maxlength="14" inputmode="decimal"></label>
          <small>填 0 表示不限。消费上限最多支持 6 位小数。</small>
        </div>
        <label>到期时间<input v-model="fields.expires" type="datetime-local" step="1"></label>
        <small>使用本地时间，留空表示长期有效。</small>
        <label v-if="selected" class="row"><input v-model="enabled" type="checkbox">启用此密钥</label>
      </template>
      <p v-if="error" class="notice error" role="alert">{{error}}</p>
      <div class="row buttons">
        <button class="btn" type="button" :disabled="saving" @click="modal?.close()">取消</button>
        <button class="btn" :class="revoking?'revoke':'primary'" :disabled="saving">{{revoking?'确认吊销':selected?'保存修改':'确认创建'}}</button>
      </div>
    </form>
  </dialog>
  <SecretDialog v-if="secret" :secret="secret" title="保存 API Key" @saved="secret=''">
    完整密钥仅显示一次，请立即保存到安全位置。不要放入浏览器代码或公开仓库。
  </SecretDialog>
</template>
<style scoped>
.top{flex-wrap:wrap;gap:14px;margin-bottom:17px}
.top p{margin-top:6px}
.item{padding:22px 0;border-top:1px solid var(--line)}
.item:last-child{padding-bottom:0}
.meta{display:flex;flex-wrap:wrap;align-items:center;gap:5px 18px;color:var(--muted);margin-top:10px;font-size:13px}
code{background:var(--control);padding:3px 7px;color:var(--text);border-radius:5px;user-select:all}
.metrics{display:grid;grid-template-columns:1fr 1.3fr .7fr 1fr;gap:12px;background:var(--soft);padding:16px;border-radius:10px}
.metrics p{margin-top:5px;overflow-wrap:anywhere}
.btn.red{color:var(--red)}
dialog{width:min(460px,94vw);max-height:90dvh;color:var(--ink)}
dialog::backdrop{background:#000b}
dialog form{gap:16px}
fieldset{padding:0;margin:0;border:none}
legend{padding:0 0 10px}
.pair{gap:12px;grid-template-columns:1fr 1fr}
input[type=checkbox]{padding:0;margin:0;min-height:0;width:16px;height:16px;accent-color:var(--blue)}
.limits{display:grid;gap:6px 12px;grid-template-columns:1fr 1fr}
.limits small{grid-column:1/-1}
label+small{margin-top:-10px}
.buttons{justify-content:flex-end}
.revoke{background:var(--red-soft);color:var(--red);border-color:transparent}
@media(max-width:930px){.metrics{grid-template-columns:1fr 1fr}}
@media(max-width:420px){.limits{grid-template-columns:1fr}}
</style>
