<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import {
  Check,
  Copy,
  LoaderCircle,
  ArrowLeft,
  ArrowRight,
  Eye,
  EyeOff,
  LockKeyhole,
  Mail,
  KeyRound,
} from '@lucide/vue'
import brand from '../../customer/public/relay.svg?inline'
import moon from '../../shared/access/moonrise.webp'
import '../../shared/access/access.css'
import { ControlError, endSession, newRecoveryCode, operator, request } from './control'
import type { User } from './members'

type Screen = 'login' | 'reset' | 'password' | 'loading' | 'failed'
const props = defineProps<{ security?: boolean }>()
const screen = ref<Screen>(props.security ? 'password' : 'loading')
const headings = {
  loading: '正在检查登录状态',
  failed: '暂时无法连接后台',
  login: '管理员登录',
  reset: '重置管理员密码',
  password: '修改登录密码',
}
const actions = { login: '登录', reset: '重置密码', password: '保存新密码' }
const email = ref('')
const password = ref('')
const confirm = ref('')
const recovery = ref('')
const current = ref('')
const busy = ref(false)
const message = ref('')
const copied = ref(false)
const visible = ref(false)
const login = computed(() => screen.value === 'login')

function change(next: Screen) {
  password.value = confirm.value = current.value = recovery.value = message.value = ''
  visible.value = false
  screen.value = next
}

function checkAdmin(user: User) {
  if (user?.role !== 'admin' || !user.enabled) throw new Error('该账号没有管理权限')
  return user
}

async function init() {
  if (props.security || newRecoveryCode.value) return
  change('loading')
  try {
    const { user } = await request<{ user: User }>('auth/me')
    operator.value = checkAdmin(user)
  } catch (e) {
    if (e instanceof ControlError && e.status === 401) return change('login')
    change('failed')
    message.value = e instanceof Error ? e.message : '检查登录状态失败'
  }
}
onMounted(init)

async function submit() {
  if (busy.value) return
  message.value = ''
  if (!login.value && password.value !== confirm.value) {
    message.value = '两次输入的密码不一致'
    return
  }
  busy.value = true
  const credentials = { email: email.value.trim(), password: password.value }
  try {
    if (login.value) {
      const { user } = await request<{ user: User }>('auth/login', true, credentials)
      operator.value = checkAdmin(user)
    } else {
      const result =
        screen.value === 'password'
          ? await request<{ recovery_code: string }>('auth/password', true, {
              current_password: current.value,
              password: password.value,
            })
          : await request<{ recovery_code: string }>('auth/reset', true, {
              ...credentials,
              recovery_code: recovery.value.trim(),
            })
      change('login')
      endSession()
      newRecoveryCode.value = result.recovery_code
    }
  } catch (e) {
    message.value = e instanceof Error ? e.message : '操作失败，请重试'
  } finally {
    busy.value = false
  }
}

async function copy() {
  try {
    await navigator.clipboard.writeText(newRecoveryCode.value)
    copied.value = true
    message.value = ''
  } catch {
    message.value = '请手动选中并复制恢复码'
  }
}

function saved() {
  newRecoveryCode.value = ''
  copied.value = false
  change('login')
}
</script>

<template>
  <div class="relay-access access-ops" :class="{ 'access-long': !login, 'access-security': security }">
    <div v-if="!security" class="access-scene">
      <img :src="moon" class="access-art" fetchpriority="high" alt="" />
      <div class="access-wordmark"><img :src="brand" width="36" height="36" alt="" />映流 Relay</div>
      <div class="access-caption">
        <div class="access-title">管理后台<span lang="en">Relay Console</span></div>
      </div>
    </div>
    <div class="access-body">
      <section v-if="newRecoveryCode" class="access-form">
        <header class="access-heading">
          <h1>保存管理员恢复码</h1>
          <p>忘记密码时，凭此码重置。恢复码仅显示一次，请保存在安全的地方。</p>
        </header>
        <div class="recovery stack">
          <label for="recovery">恢复码</label>
          <output id="recovery">{{ newRecoveryCode }}</output>
          <button type="button" @click="copy">
            <Check v-if="copied" /><Copy v-else />{{ copied ? '已复制' : '复制恢复码' }}
          </button>
        </div>
        <small>旧恢复码和所有登录会话已失效，请用新密码重新登录。</small>
        <button class="access-submit" type="button" @click="saved">我已保存恢复码</button>
        <p v-if="message" class="bad" role="alert">{{ message }}</p>
      </section>
      <section v-else-if="screen === 'loading' || screen === 'failed'" class="access-form">
        <div v-if="screen === 'loading'" role="status" class="access-alternate">
          <LoaderCircle class="spin" />{{ headings[screen] }}
        </div>
        <template v-else>
          <header class="access-heading">
            <h1>{{ headings[screen] }}</h1>
            <p role="alert">{{ message }}</p>
          </header>
          <button type="button" class="access-submit" @click="init">重试连接</button>
        </template>
      </section>
      <form v-else :key="screen" class="access-form" @submit.prevent="submit">
        <header class="access-heading">
          <h1>{{ headings[screen] }}</h1>
          <p v-if="login">使用管理员账号登录映流后台</p>
          <p v-else-if="screen === 'password'">{{ operator?.email }} · 修改后需重新登录并保存新恢复码。</p>
          <p v-else>请输入管理员邮箱和保存的恢复码</p>
        </header>
        <div v-if="screen === 'password'" class="access-field">
          <label for="ops-current">当前密码</label>
          <div class="access-input">
            <LockKeyhole /><input
              id="ops-current"
              v-model="current"
              type="password"
              required
              autocomplete="current-password"
              placeholder="请输入当前密码"
            />
          </div>
        </div>
        <div v-else class="access-field">
          <label for="ops-email">邮箱</label>
          <div class="access-input">
            <Mail /><input
              id="ops-email"
              v-model="email"
              type="email"
              required
              autocomplete="username"
              placeholder="请输入管理员邮箱"
              autocapitalize="off"
              spellcheck="false"
            />
          </div>
        </div>
        <div v-if="screen === 'reset'" class="access-field">
          <label for="ops-code">恢复码</label>
          <div class="access-input">
            <KeyRound /><input
              id="ops-code"
              v-model="recovery"
              type="password"
              required
              autocomplete="off"
              placeholder="请输入恢复码"
            />
          </div>
        </div>
        <div class="access-field">
          <div class="access-row">
            <label for="ops-password">{{
              screen === 'password' || screen === 'reset' ? '新密码' : '密码'
            }}</label>
            <button v-if="login" type="button" class="access-link" :disabled="busy" @click="change('reset')">
              忘记密码
            </button>
          </div>
          <div class="access-input">
            <LockKeyhole />
            <input
              id="ops-password"
              v-model="password"
              :type="visible ? 'text' : 'password'"
              required
              :minlength="login ? undefined : 10"
              maxlength="128"
              :autocomplete="login ? 'current-password' : 'new-password'"
              :placeholder="login ? '请输入密码' : '10～128 个字符'"
            />
            <button
              type="button"
              class="access-eye"
              :aria-label="visible ? '隐藏密码' : '显示密码'"
              :aria-pressed="visible"
              @click="visible = !visible"
            >
              <EyeOff v-if="visible" /><Eye v-else />
            </button>
          </div>
        </div>
        <div v-if="!login" class="access-field">
          <label for="ops-confirm">确认密码</label>
          <div class="access-input">
            <LockKeyhole /><input
              id="ops-confirm"
              v-model="confirm"
              :type="visible ? 'text' : 'password'"
              required
              autocomplete="new-password"
              maxlength="128"
              placeholder="请再次输入密码"
            />
          </div>
        </div>
        <p v-if="message" class="bad" role="alert">{{ message }}</p>
        <button class="access-submit" type="submit" :disabled="busy">
          <LoaderCircle v-if="busy" class="spin" />{{ actions[screen] }}<ArrowRight v-if="!busy" />
        </button>
        <div v-if="!security" class="access-alternate">
          <a v-if="login" href="/" class="access-link"><ArrowLeft />客户控制台</a>
          <button v-else type="button" class="access-link" :disabled="busy" @click="change('login')">
            <ArrowLeft />返回登录
          </button>
        </div>
      </form>
    </div>
  </div>
</template>

<style scoped>
.relay-access.access-security {
  min-height: 0;
  padding: 28px;
  display: block;
  max-width: 450px;
  border-radius: 14px;
  border: 1px solid var(--line);
}
.access-security .access-body {
  padding: 0;
}
.access-security .access-heading h1 {
  font-size: 22px;
}
.access-security .access-heading p {
  font-size: 14px;
}
.recovery {
  border-radius: 10px;
  background: var(--bg);
  padding: 16px;
  gap: 10px;
}
output {
  user-select: all;
  font-family: ui-monospace, monospace;
  font-size: 16px;
}
</style>
