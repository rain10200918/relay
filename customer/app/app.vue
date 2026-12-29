<script setup lang="ts">
import { LoaderCircle } from '@lucide/vue'
import { ApiError, endRequests, invalidSession, issue, request } from './lib/api'
import type { User } from './lib/account'
import { notify, refreshBalance, refreshCatalog } from './lib/state'

const sessionChange='relay.auth.changed'
const user=ref<User>(), pending=ref<User>()
const checking=ref(true), error=ref(''), recovery=ref(''), signingOut=ref(false)
let closed=false

function announce() {
  // This is an invalidation signal only. No identity or credential is persisted.
  try { localStorage.setItem(sessionChange,crypto.randomUUID()) } catch {}
}
function clearSession(){
  closed=true
  endRequests()
  user.value=pending.value=undefined
  checking.value=true
  recovery.value=''
  history.replaceState(null,'',location.pathname)
  document.title='映流 Relay'
}
function restart(){
  clearSession()
  // Drop the complete module graph including in-memory drafts and previews.
  location.reload()
}
function onStorage(event:StorageEvent) {
  if(event.key===sessionChange && !closed) restart()
}
function onRestore(event:PageTransitionEvent){
  if(event.persisted) restart()
}
function onHide(event:PageTransitionEvent) {
  if(event.persisted) clearSession()
}
async function checkSession(){
  if(closed||recovery.value||signingOut.value) return
  const previous=user.value
  if(!previous) checking.value=true
  error.value=''
  try {
    const result=await request<{user:User}>('/v1/auth/me')
    if(previous && (result.user.id!==previous.id||result.user.tenant_id!==previous.tenant_id)) return restart()
    if(user.value===previous) user.value=result.user
    if(previous&&!document.hidden) {
      void refreshBalance()
      void refreshCatalog()
    }
  } catch(err) {
    if(closed) return
    if(err instanceof ApiError && err.status===401) {
      if(previous) restart()
    } else if(!previous) error.value=issue(err)
    else notify(issue(err))
  } finally {
    if(!closed) checking.value=false
  }
}
function onVisible() {
  // Don't remount a partially filled login form on a visit to a password manager.
  if(!document.hidden&&user.value) void checkSession()
}
function signedIn(account:User,code?:string){
  announce()
  if(!code) user.value=account
  else {
    pending.value=account
    recovery.value=code
  }
}
function reset(code:string) {
  clearSession()
  announce()
  recovery.value=code
}
function saved(){
  if(!pending.value) return restart()
  user.value=pending.value
  pending.value=undefined
  recovery.value=''
}
async function logout(){
  if(signingOut.value) return
  signingOut.value=true
  try {
    await request('/v1/auth/logout',{})
    announce()
    restart()
  } catch(err) { notify('退出未完成。'+issue(err)) }
  finally {signingOut.value=false}
}
watch(invalidSession,expired=>{ if(expired&&!closed&&user.value) restart() })
onMounted(()=>{
  try {
    sessionStorage.removeItem('relay.customer.key')
    sessionStorage.removeItem('relay.awaiting')
  } catch {}
  window.addEventListener('storage',onStorage)
  window.addEventListener('pageshow',onRestore)
  window.addEventListener('pagehide',onHide)
  document.addEventListener('visibilitychange',onVisible)
  void checkSession()
})
onUnmounted(()=>{
  window.removeEventListener('storage',onStorage)
  window.removeEventListener('pageshow',onRestore)
  window.removeEventListener('pagehide',onHide)
  document.removeEventListener('visibilitychange',onVisible)
})
</script>
<template>
  <SecretDialog v-if="recovery" :secret="recovery" title="保存账户恢复码" @saved="saved">
    仅显示一次。请存入密码管理器，忘记密码时凭此码重置。<template v-if="!pending">旧恢复码已失效，保存后请重新登录。</template>
  </SecretDialog>
  <div v-else-if="checking" class="empty session" role="status"><LoaderCircle class="spin"/>正在检查登录状态</div>
  <div v-else-if="error" class="empty session" role="alert">{{error}}<button class="btn" @click="checkSession">重试</button></div>
  <Workspace v-else-if="user" :user="user" @logout="logout" @password="reset" @update="user=$event"/>
  <AccountAccess v-else @signed-in="signedIn" @reset="reset"/>
</template>
<style scoped>
.session{min-height:100dvh}
</style>
