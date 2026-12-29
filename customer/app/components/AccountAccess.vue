<script setup lang="ts">
import {
  ArrowLeft,
  ArrowRight,
  ChevronLeft,
  ChevronRight,
  Eye,
  EyeOff,
  KeyRound,
  LoaderCircle,
  LockKeyhole,
  Mail,
  UserRound,
} from '@lucide/vue'
import { passwordProblem, type User } from '../lib/account'
import moon from '../../../shared/access/moonrise.webp'
import '../../../shared/access/access.css'
import { issue, request } from '../lib/api'

const emit = defineEmits<{ signedIn: [User, string?]; reset: [string] }>()
const gallery = [
  { image: moon, title: '云海之上', subtitle: 'Above the Clouds' },
  { image: '/photos/4.jpg', title: '流金沙海', subtitle: 'Shifting Sands' },
  { image: '/photos/tokyo.jpg', title: '东京雨夜', subtitle: 'Tokyo After Rain' },
] as const
const frame = ref(0)
const scene = computed(() => gallery[frame.value] ?? gallery[0])
function step(delta: number) {
  frame.value = (frame.value + delta + gallery.length) % gallery.length
}
const visible = ref(false)
const headings = { login: '登录', register: '创建账号', reset: '重置密码' }
type Screen = keyof typeof headings
const screen = ref<Screen>('login')
const name = ref(''),
  email = ref(''),
  password = ref(''),
  confirmation = ref(''),
  recovery = ref('')
const error = ref(''),
  busy = ref(false)
watch(
  screen,
  (value) => {
    document.title = headings[value] + ' · 映流 Relay'
  },
  { immediate: true },
)
function switchTo(value: Screen) {
  visible.value = false
  password.value = confirmation.value = recovery.value = name.value = error.value = ''
  screen.value = value
}
async function submit() {
  if (busy.value) return
  if (screen.value !== 'login') {
    error.value = passwordProblem(password.value, confirmation.value)
    if (error.value) return
  }
  if (screen.value === 'register' && !name.value.trim()) {
    error.value = '请输入显示名。'
    return
  }
  busy.value = true
  error.value = ''
  try {
    const credentials = { email: email.value.trim(), password: password.value }
    if (screen.value === 'reset') {
      const result = await request<{ recovery_code: string }>('/v1/auth/reset', {
        ...credentials,
        recovery_code: recovery.value.trim(),
      })
      emit('reset', result.recovery_code)
    } else if (screen.value === 'register') {
      const result = await request<{ user: User; recovery_code: string }>('/v1/auth/register', {
        ...credentials,
        name: name.value.trim(),
      })
      emit('signedIn', result.user, result.recovery_code)
    } else {
      const { user } = await request<{ user: User }>('/v1/auth/login', credentials)
      emit('signedIn', user)
    }
    password.value = confirmation.value = recovery.value = ''
  } catch (err) {
    error.value = issue(err)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <main class="relay-access" :class="{ 'access-long': screen !== 'login' }">
    <div class="access-scene">
      <img :key="scene.image" :src="scene.image" class="access-art" fetchpriority="high" alt="" />
      <div class="access-wordmark"><img src="/relay.svg" alt="" width="36" height="36" />映流 Relay</div>
      <div class="access-caption">
        <div class="access-title" aria-live="polite">
          {{ scene.title }}<span lang="en">{{ scene.subtitle }}</span>
        </div>
        <div class="gallery-controls">
          <span class="gallery-index" aria-hidden="true">0{{ frame + 1 }} <i /> 0{{ gallery.length }}</span>
          <button type="button" aria-label="上一张画面" @click="step(-1)"><ChevronLeft /></button>
          <button type="button" aria-label="下一张画面" @click="step(1)"><ChevronRight /></button>
        </div>
      </div>
    </div>
    <section class="access-body">
      <form :key="screen" class="access-form" @submit.prevent="submit">
        <header class="access-heading">
          <h1>{{ screen === 'login' ? '欢迎回来' : headings[screen] }}</h1>
          <p v-if="screen === 'login'">登录映流，继续你的创作</p>
          <p v-else-if="screen === 'register'">使用邮箱注册映流账号</p>
          <p v-else>请输入注册邮箱和保存的恢复码</p>
        </header>
        <p v-if="screen === 'reset'" class="notice warn small">
          重置后，所有设备都需要重新登录，原有的 API Key 将永久失效。
        </p>
        <div v-if="screen === 'register'" class="access-field">
          <label for="member-name">显示名</label>
          <div class="access-input">
            <UserRound />
            <input
              id="member-name"
              v-model="name"
              autocomplete="nickname"
              placeholder="在工作台显示的名称"
              required
              maxlength="60"
            />
          </div>
        </div>
        <div class="access-field">
          <label for="member-email">邮箱</label>
          <div class="access-input">
            <Mail />
            <input
              id="member-email"
              v-model="email"
              autocomplete="username"
              type="email"
              placeholder="请输入邮箱地址"
              required
              maxlength="254"
              spellcheck="false"
              autocapitalize="off"
            />
          </div>
        </div>
        <div v-if="screen === 'reset'" class="access-field">
          <label for="member-code">恢复码</label>
          <div class="access-input">
            <KeyRound />
            <input
              id="member-code"
              v-model="recovery"
              type="password"
              required
              autocomplete="off"
              maxlength="255"
              placeholder="请输入恢复码"
            />
          </div>
        </div>
        <div class="access-field">
          <div class="access-row">
            <label for="member-password">{{ screen === 'reset' ? '新密码' : '密码' }}</label>
            <button
              v-if="screen === 'login'"
              type="button"
              class="access-link"
              :disabled="busy"
              @click="switchTo('reset')"
            >
              忘记密码
            </button>
          </div>
          <div class="access-input">
            <LockKeyhole />
            <input
              id="member-password"
              v-model="password"
              :type="visible ? 'text' : 'password'"
              :autocomplete="screen === 'login' ? 'current-password' : 'new-password'"
              :placeholder="screen === 'login' ? '请输入密码' : '10～128 个字符'"
              required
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
        <div v-if="screen !== 'login'" class="access-field">
          <label for="member-confirm">确认密码</label>
          <div class="access-input">
            <LockKeyhole />
            <input
              id="member-confirm"
              v-model="confirmation"
              :type="visible ? 'text' : 'password'"
              autocomplete="new-password"
              required
              placeholder="请再次输入密码"
            />
          </div>
        </div>
        <p v-if="error" class="notice error small" role="alert">{{ error }}</p>
        <button type="submit" class="access-submit" :disabled="busy">
          <LoaderCircle v-if="busy" class="spin" />{{ headings[screen] }}<ArrowRight v-if="!busy" />
        </button>
        <div class="access-alternate">
          <template v-if="screen === 'login'">
            还没有账号？
            <button type="button" class="access-link" :disabled="busy" @click="switchTo('register')">
              注册账号
            </button>
          </template>
          <button v-else type="button" class="access-link" :disabled="busy" @click="switchTo('login')">
            <ArrowLeft />返回登录
          </button>
        </div>
      </form>
    </section>
  </main>
</template>

<style scoped>
.gallery-controls,
.gallery-index,
.gallery-controls button {
  display: flex;
  align-items: center;
}
.gallery-controls {
  gap: 10px;
}
.gallery-index {
  gap: 10px;
  margin-right: 13px;
  font:
    500 13px/1 ui-monospace,
    monospace;
  letter-spacing: 0.06em;
}
.gallery-index i {
  width: 42px;
  height: 1px;
  background: #ffffff80;
}
.gallery-controls button {
  justify-content: center;
  width: 42px;
  height: 42px;
  color: white;
  border-radius: 50%;
  background: rgb(13 24 42 / 0.28);
  border: 1px solid #ffffff59;
}
.gallery-controls button:hover {
  background: #ffffff32;
  border-color: #ffffffad;
}
.gallery-controls svg {
  width: 20px;
  height: 20px;
}
@media (max-width: 990px) {
  .gallery-index {
    display: none;
  }
}
@media (prefers-reduced-motion: no-preference) {
  .access-art {
    animation: reveal 0.48s ease-out;
  }
  @keyframes reveal {
    from {
      opacity: 0.45;
    }
  }
}
</style>
