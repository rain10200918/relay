<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Message } from '@arco-design/web-vue'
import OperatorAccess from './OperatorAccess.vue'
import {
  Activity,
  ArrowLeftRight,
  Building2,
  ChevronRight,
  Gauge,
  GitFork,
  Layers,
  LayoutDashboard,
  LogOut,
  Menu,
  ShieldCheck,
  UsersRound,
  ReceiptText,
  RefreshCw,
  Search,
  SlidersHorizontal,
  Tags,
  TriangleAlert,
  X,
} from '@lucide/vue'
import {
  authorized,
  data,
  error,
  endSession,
  operator,
  request,
  mode,
  refresh,
  refreshed,
  updating,
} from './control'
import { channelTotals, isException, percent } from './domain'
import { feeds, lab as explicitLab, liveFeeds, loadingFeeds, readFeeds } from './publicStatus'
const route = useRoute()
const router = useRouter()
const account = computed(() => !!route.meta.account)
const lab = computed(() => !route.meta.publicFeed && !account.value)
function reload(force = false) {
  if (!authorized.value || account.value) return
  return lab.value ? refresh(force) : readFeeds(force)
}
const busy = computed(() => (lab.value ? updating.value : loadingFeeds.value))
const searchTitle = computed(() => (lab.value ? '搜索订单号或上游任务号' : '搜索模型、ID 或渠道'))
const totals = computed(() => data.value && channelTotals(data.value))
const open = ref(false)
const refreshId = ref(0)
const signingOut = ref(false)
const q = ref('')
const sections = [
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
      { path: '/catalog', label: '上游目录与报价', icon: SlidersHorizontal },
      { path: '/pricing', label: '模型定价', icon: Tags },
    ],
  },
  { title: '财务', links: [{ path: '/billing', label: '计费与对账', icon: Building2 }] },
  {
    title: '平台管理',
    links: [
      { path: '/users', label: '用户管理', icon: UsersRound },
      { path: '/security', label: '账号安全', icon: ShieldCheck },
    ],
  },
]
const nav = sections
  .map((section) => ({
    ...section,
    links: section.links.filter((link) => {
      const { meta } = router.resolve(link.path)
      return explicitLab || meta.publicFeed || meta.account
    }),
  }))
  .filter((section) => section.links.length)
const count = computed(() => data.value?.orders.filter(isException).length)
const active = computed(() =>
  route.path === '/account'
    ? '/channels'
    : ['/ledger', '/quote'].includes(route.path)
      ? '/billing'
      : route.path.startsWith('/orders/')
        ? '/orders'
        : route.path.startsWith('/users/')
          ? '/users'
          : route.path.startsWith('/models/')
            ? '/models'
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
  router.push({
    path: lab.value ? '/orders' : route.path === '/catalog' ? '/catalog' : '/models',
    query: { q: q.value.trim(), account: lab.value ? undefined : route.query.account },
  })
  q.value = ''
}
watch(
  () => route.path,
  () => (open.value = false),
)
let timer: number
async function signOut() {
  if (signingOut.value) return
  signingOut.value = true
  try {
    await request('auth/logout', true, {})
    endSession()
    await router.replace('/')
  } catch (e) {
    if (authorized.value) Message.error(e instanceof Error ? e.message : '退出失败，请重试')
  } finally {
    signingOut.value = false
  }
}
function refreshView() {
  refreshId.value++
  reload(true)
}
async function update() {
  if (document.hidden || !authorized.value) return
  if (!account.value) return reload()
  // Account views do not poll business data. Check the session separately so
  // invalidated credentials also dismiss the detail page in an idle tab.
  try {
    const { user } = await request<{ user: NonNullable<typeof operator.value> }>('auth/me')
    if (operator.value && (operator.value.id !== user.id || !user.enabled || user.role !== 'admin'))
      endSession(false)
  } catch {
    // request() handles expired sessions. A temporary connection failure leaves
    // the next server response responsible for verifying authorization.
  }
}
function beginRefresh() {
  clearInterval(timer)
  q.value = ''
  if (!authorized.value) {
    open.value = false
    for (const feed of feeds) {
      feed.error = ''
      feed.report = undefined
    }
    return
  }
  if (!account.value) reload(true)
  timer = window.setInterval(update, account.value ? 60000 : lab.value ? 5000 : 30000)
}
watch([authorized, lab, account], beginRefresh)
onMounted(() => {
  beginRefresh()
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
  <OperatorAccess v-if="!authorized" />
  <div v-else class="light">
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
      <RouterLink v-if="totals && lab" class="loadbox" to="/monitor">
        <div class="row">
          <i class="dot" :class="{ warn: totals.enabled !== totals.count }" />
          已启用渠道 {{ totals.enabled }} / {{ totals.count }}
        </div>
        <progress :max="totals.capacity || 1" :value="totals.active" />
        <div class="split">
          <small>并发占用</small><b>{{ percent(totals.active, totals.capacity) }}</b>
        </div>
      </RouterLink>
      <RouterLink v-if="!lab && !account" class="loadbox" to="/channels">
        <div class="row">
          <i class="dot" :class="{ warn: liveFeeds.length !== feeds.length }" />公示来源
          {{ liveFeeds.length }} / {{ feeds.length }}
        </div>
        <small>每 30 秒自动更新</small>
      </RouterLink>
      <a v-if="explicitLab" href="/admin/#/models" class="scope-link"><Activity />返回上游实况</a>

      <a class="scope-link" href="/"><ArrowLeftRight />客户控制台</a>
      <div class="operator">
        <RouterLink to="/security" :title="operator?.email">
          <b>{{ Array.from(operator?.name || '运')[0] }}</b>
          <div>{{ operator?.name }}<small>管理员</small></div>
        </RouterLink>
        <button type="button" aria-label="退出登录" title="退出登录" :disabled="signingOut" @click="signOut">
          <LogOut />
        </button>
      </div>
    </aside>
    <header class="head-light">
      <button class="hamburger" @click="open = !open" aria-label="展开导航">
        <X v-if="open" /><Menu v-else />
      </button>
      <RouterLink to="/">运营后台</RouterLink><ChevronRight /><span>{{ route.name }}</span>
      <form v-if="!account" class="search" @submit.prevent="search">
        <Search /><input
          v-model="q"
          id="global-search"
          :placeholder="searchTitle"
          :aria-label="searchTitle"
        /><kbd>⌘ K</kbd>
      </form>
      <button v-if="!account" title="刷新运行数据" :disabled="busy" @click="refreshView">
        <RefreshCw :class="{ spin: busy }" />
      </button>
      <div v-if="account" class="stamp account-stamp"><ShieldCheck />管理员</div>
      <div v-else-if="route.path === '/pricing'" class="stamp">平台售价</div>
      <div v-else-if="!lab" class="stamp">
        <i class="dot" :class="{ warn: liveFeeds.length !== feeds.length }" />{{
          busy ? '读取中' : route.path === '/channels' || route.query.account ? '只读接入' : '上游公示'
        }}
      </div>
      <div v-else class="stamp"><i class="dot" :class="{ warn: error }" />{{ mode }}</div>
    </header>
    <main>
      <div v-if="lab && error" class="error-bar" role="alert">
        <span v-if="data">已保留 {{ refreshed }} 的数据 ·</span> {{ error }}
        <button @click="refresh(true)">重试</button>
      </div>
      <RouterView v-if="account" />
      <template v-else-if="lab">
        <RouterView v-if="data" :info="data" />
        <div v-else-if="busy" class="blank" role="status">读取联调数据…</div>
      </template>
      <template v-else>
        <template v-for="feed in feeds" :key="feed.provider">
          <div v-if="feed.error && !route.query.account" class="error-bar" role="alert">
            {{ feed.label }} · {{ feed.error }}<button :disabled="busy" @click="readFeeds(true)">重试</button>
          </div>
        </template>
        <RouterView :feeds="feeds" :refresh-id="refreshId" />
      </template>
    </main>
  </div>
</template>

<style scoped>
.account-stamp {
  margin-left: auto;
}
.operator a {
  color: var(--ink);
  min-width: 0;
  flex: 1;
}
.operator b {
  flex: none;
}
.operator a div {
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}
.operator button {
  padding: 8px;
}
</style>
