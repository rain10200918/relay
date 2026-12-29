<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Button as AButton, InputPassword } from '@arco-design/web-vue'
import {
  Activity,
  ArrowLeft,
  ArrowLeftRight,
  Building2,
  ChevronRight,
  Gauge,
  GitFork,
  Layers,
  LayoutDashboard,
  Menu,
  ReceiptText,
  RefreshCw,
  Search,
  SlidersHorizontal,
  TriangleAlert,
  X,
} from '@lucide/vue'
import { authorized, data, error, login, mode, refresh, refreshed, updating } from './control'
import { channelTotals, isException, percent } from './domain'

const route = useRoute()
const router = useRouter()
const dark = computed(() => route.name === '模型状态')
const totals = computed(() => data.value && channelTotals(data.value))
const open = ref(false)
const token = ref('')
const q = ref('')
const nav = [
  {
    title: '工作台',
    links: [
      { path: '/', label: '运行总览', icon: LayoutDashboard },
      { path: '/models', label: '模型状态', icon: Activity },
      { path: '/monitor', label: '调度监控', icon: Gauge },
      { path: '/exceptions', label: '异常订单', icon: TriangleAlert },
      { path: '/orders', label: '订单追踪', icon: ReceiptText },
    ],
  },
  {
    title: '渠道管理',
    links: [
      { path: '/channels', label: '渠道与资源池', icon: Layers },
      { path: '/simulate', label: '路由模拟', icon: GitFork },
      { path: '/catalog', label: '目录与价格', icon: SlidersHorizontal },
    ],
  },
  { title: '财务', links: [{ path: '/billing', label: '计费与对账', icon: Building2 }] },
]
const count = computed(() => data.value?.orders.filter(isException).length)
const active = computed(() =>
  route.path === '/account'
    ? '/channels'
    : ['/ledger', '/quote'].includes(route.path)
      ? '/billing'
      : route.path.startsWith('/orders/')
        ? '/orders'
        : route.path,
)
function shortcut(e: KeyboardEvent) {
  if (e.key === 'Escape') open.value = false
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
    const node = document.querySelector<HTMLInputElement>('#global-search')
    if (node) {
      e.preventDefault()
      node.focus()
      node.select()
    }
  }
}
function search() {
  router.push({ path: '/orders', query: { q: q.value.trim() } })
  q.value = ''
}
watch(
  () => route.path,
  () => (open.value = false),
)
let timer: number
function signIn() {
  login(token.value)
  token.value = ''
}
function update() {
  refresh()
}
onMounted(() => {
  refresh(true)
  timer = window.setInterval(update, 5000)
  document.addEventListener('visibilitychange', update)
  document.addEventListener('keydown', shortcut)
})
onUnmounted(() => {
  clearInterval(timer)
  document.removeEventListener('visibilitychange', update)
  document.removeEventListener('keydown', shortcut)
})
</script>

<template>
  <div v-if="!data" class="access">
    <div class="panel pad stack">
      <div class="brand"><Layers /> 映流 Relay</div>
      <h2>运营后台</h2>
      <p v-if="error" class="bad" role="alert">{{ error }}</p>
      <form v-if="!authorized" class="stack" @submit.prevent="signIn">
        <InputPassword v-model="token" placeholder="输入运营访问令牌" autocomplete="off" />
        <a-button type="primary" html-type="submit" :disabled="!token.trim()" :loading="updating"
          >登录</a-button
        >
      </form>
      <a-button v-else :loading="updating" @click="refresh(true)">{{
        updating ? '正在读取运行数据' : '重新连接'
      }}</a-button>
    </div>
  </div>
  <div v-else-if="totals" :class="dark ? 'dark' : 'light'">
    <header v-if="dark" class="head-dark">
      <RouterLink to="/" class="brand"><Layers />映流 Relay</RouterLink>
      <nav>
        <RouterLink to="/models">模型状态</RouterLink><RouterLink to="/channels">渠道管理</RouterLink>
        <RouterLink to="/monitor">调度监控</RouterLink><RouterLink to="/billing">计费对账</RouterLink>
      </nav>
      <button class="stamp" title="重新读取" @click="refresh(true)">
        <i class="dot" /> {{ mode }} {{ refreshed }}
      </button>
      <RouterLink class="catalog-link" to="/catalog"><SlidersHorizontal /> 目录与价格</RouterLink>
      <RouterLink class="return" to="/"><ArrowLeft /> 后台</RouterLink>
    </header>
    <template v-else>
      <button v-if="open" class="veil" aria-label="关闭导航" @click="open = false" />
      <aside :class="{ open }">
        <RouterLink to="/" class="brand" @click="open = false"><Layers /> 映流 Relay</RouterLink>
        <nav v-for="section in nav" :key="section.title">
          <small>{{ section.title }}</small>
          <RouterLink
            v-for="link in section.links"
            :key="link.path"
            :to="link.path"
            :class="{ active: active === link.path }"
            @click="open = false"
          >
            <component :is="link.icon" />{{ link.label }}
            <b class="counter" v-if="link.path === '/exceptions' && count">{{ count }}</b>
          </RouterLink>
        </nav>
        <div class="side-fill" />
        <RouterLink class="loadbox" to="/monitor">
          <div class="row">
            <i class="dot" :class="{ warn: totals.enabled !== totals.count }" />
            已启用渠道 {{ totals.enabled }} / {{ totals.count }}
          </div>
          <progress :max="totals.capacity || 1" :value="totals.active" />
          <div class="split">
            <small>并发占用</small><b>{{ percent(totals.active, totals.capacity) }}</b>
          </div>
        </RouterLink>
        <a class="operator" href="/" title="前往客户控制台"
          ><b>运</b>
          <div>平台运营<small>客户控制台</small></div>
          <ArrowLeftRight
        /></a>
      </aside>
      <header class="head-light">
        <button class="hamburger" @click="open = !open" aria-label="展开导航">
          <X v-if="open" /><Menu v-else />
        </button>
        <RouterLink to="/">运营后台</RouterLink><ChevronRight /><span>{{ route.name }}</span>
        <form class="search" @submit.prevent="search">
          <Search /><input
            v-model="q"
            id="global-search"
            placeholder="搜索订单号或模型"
            aria-label="搜索订单号或模型"
          /><kbd>⌘ K</kbd>
        </form>
        <button title="刷新运行数据" @click="refresh(true)"><RefreshCw :class="{ spin: updating }" /></button>
        <div class="stamp"><i class="dot" />{{ mode }}</div>
      </header>
    </template>
    <main>
      <div v-if="error" class="error-bar" role="alert">
        已保留 {{ refreshed }} 的数据 · {{ error }} <button @click="refresh(true)">重试</button>
      </div>
      <RouterView :info="data" />
    </main>
  </div>
</template>
