<script setup lang="ts">
import { ArrowUpRight, Copy, LockKeyhole, LogOut, UserRound } from '@lucide/vue'
import { passwordProblem, type User } from '../lib/account'
import { issue, request } from '../lib/api'
import { dateOf, money } from '../lib/domain'
import { balance, copy, notify } from '../lib/state'

const props=defineProps<{user:User}>()
const emit=defineEmits<{update:[User];logout:[];password:[string]}>()
const name=ref(props.user.name), current=ref(''), password=ref(''), confirmation=ref('')
const saving=ref(false), profileError=ref(''), passwordError=ref('')
watch(()=>props.user.name,(next,old)=>{if(name.value===old) name.value=next})
async function update(){
  if(saving.value) return
  profileError.value=''
  saving.value=true
  try {
    const {user}=await request<{user:User}>('/v1/auth/profile',{name:name.value.trim()})
    name.value=user.name
    emit('update',user)
    notify('显示名已更新')
  } catch(err){profileError.value=issue(err)}
  finally {saving.value=false}
}
async function changePassword(){
  if(saving.value) return
  passwordError.value=passwordProblem(password.value,confirmation.value)
  if(passwordError.value) return
  saving.value=true
  try {
    const result=await request<{recovery_code:string}>('/v1/auth/password',{current_password:current.value,password:password.value})
    current.value=password.value=confirmation.value=''
    emit('password',result.recovery_code)
  } catch(err){passwordError.value=issue(err)}
  finally {saving.value=false}
}
</script>
<template>
  <div class="pair profile-grid">
    <div class="stack">
      <form class="panel stack" @submit.prevent="update">
        <div class="between">
          <h2 class="row"><UserRound/>账户信息</h2>
          <button class="btn" :disabled="saving" type="button" @click="$emit('logout')"><LogOut/>退出登录</button>
        </div>
        <div>
          <small>登录邮箱</small><p class="wrap email">{{user.email}}</p>
        </div>
        <label>显示名<input v-model="name" autocomplete="nickname" maxlength="60" required></label>
        <div v-if="profileError" class="notice error" role="alert">{{profileError}}</div>
        <button class="btn primary" :disabled="saving||!name.trim()||name.trim()===user.name">保存修改</button>
      </form>
      <section class="panel">
        <div class="row between panel-head">
          <h2>租户信息</h2>
          <a class="link" href="#billing">费用明细 <ArrowUpRight/></a>
        </div>
        <div class="kv"><span>租户 ID</span><button class="row" title="复制租户 ID" @click="copy(user.tenant_id)">{{user.tenant_id}} <Copy/></button></div>
        <div class="kv"><span>注册日期</span><span>{{dateOf(user.created_at)}}</span></div>
        <div class="kv"><span>在途任务上限</span><span>{{user.max_outstanding}}</span></div>
        <div class="kv"><span>可用余额</span><span>{{money(balance?.available_mu)}}</span></div>
        <div class="kv"><span>当前冻结</span><span>{{money(balance?.held_mu)}}</span></div>
      </section>
    </div>
    <form class="panel stack" @submit.prevent="changePassword">
      <h2 class="row"><LockKeyhole/>修改密码</h2>
      <p class="muted">修改后请保存新的恢复码。所有设备都需要重新登录。</p>
      <input hidden :value="user.email" autocomplete="username">
      <label>当前密码<input v-model="current" type="password" autocomplete="current-password" required></label>
      <label>新密码<input v-model="password" type="password" autocomplete="new-password" required placeholder="10～128 个字符"></label>
      <label>确认新密码<input v-model="confirmation" type="password" autocomplete="new-password" required></label>
      <p v-if="passwordError" class="notice error" role="alert">{{passwordError}}</p>
      <button class="btn primary" :disabled="saving">更新密码</button>
    </form>
  </div>
</template>
<style scoped>
.profile-grid{align-items:start;max-width:1000px}
h2 svg{color:var(--blue)}
.email{margin-top:6px;font-size:16px}
button.primary{align-self:flex-end}
.kv>span:first-child{flex:none}
.kv button{font-size:13px;word-break:break-all}
@media(max-width:860px){.profile-grid{grid-template-columns:1fr}}
</style>
