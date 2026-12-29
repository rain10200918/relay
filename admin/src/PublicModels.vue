<script setup lang="ts">
import { computed, nextTick, watch, ref, shallowRef, onUnmounted } from 'vue'
import { catalogOnly, type Account, type AccountList } from './channelAccounts'
import { request } from './control'
import { useRoute, useRouter } from 'vue-router'
import {
  ArrowUpRight,
  ChevronDown,
  ChevronLeft,
  ChevronRight,
  Clapperboard,
  Copy,
  Image,
  Layers,
  Search,
  X,
} from '@lucide/vue'
import { Message } from '@arco-design/web-vue'
import { clock, rate, seconds } from './pokoo'
import type { PublicFeed, PublicItem } from './publicStatus'
import Mark from './Mark.vue'
import './models.css'

const props = defineProps<{ feeds: PublicFeed[]; refreshId: number }>()
const route = useRoute()
const router = useRouter()
const catalog = computed(() => route.path === '/catalog')
const labels = {
  available: '可用',
  flaky: '波动',
  unavailable: '不可用',
  maintenance: '维护中',
  soldout: '售罄',
  unknown: '运行状态未知',
}
const names: Record<string, string> = {
  'seedance-2.6': 'Seedance 2.6',
  'seedance-2.5': 'Seedance 2.5',
  happywan: 'HappyWan',
  'gpt-image-2.6': 'GPT Image 2.6',
}
const types = [
  { key: '', label: '全部模型', icon: Layers },
  { key: 'video', label: '视频', icon: Clapperboard },
  { key: 'image', label: '图片', icon: Image },
]
const base = computed(() => (catalog.value ? '/catalog' : '/models'))
const source = computed(() => String(route.query.source || ''))
const family = computed(() => String(route.query.family || ''))
const media = computed(() => String(route.query.media || ''))
const status = computed(() => String(route.query.status || ''))
const query = computed(() => String(route.query.q || ''))
const id = computed(() => String(route.params.id || ''))
// An explicit Key view never falls back to a different account or public
// pricing on failure. Anonymous browsing needs no credential-list requests.
const accountId = computed(() => String(route.query.account || ''))
const account = shallowRef<Account>()
const accountError = ref('')
let refreshTimer: number
let revision = 0
async function readAccount() {
  const version = ++revision
  clearTimeout(refreshTimer)
  if (!accountId.value || document.hidden) return
  try {
    const result = await request<AccountList>('accounts')
    if (version !== revision) return
    account.value = result.accounts.find((a) => a.id === accountId.value)
    accountError.value = account.value ? '' : '未找到此密钥，请重新选择渠道'
  } catch (e) {
    if (version !== revision) return
    account.value = undefined
    accountError.value = e instanceof Error ? e.message : '无法读取渠道密钥'
  }
  refreshTimer = window.setTimeout(readAccount, account.value?.syncing ? 1800 : 30000)
}
function changeView() {
  account.value = undefined
  accountError.value = ''
  readAccount()
}
watch(accountId, changeView, { immediate: true })
watch(
  () => props.refreshId,
  () => readAccount(),
)
document.addEventListener('visibilitychange', changeView)
onUnmounted(() => {
  revision++
  clearTimeout(refreshTimer)
  document.removeEventListener('visibilitychange', changeView)
})
const privatePrice = computed(() => account.value?.catalogSource === 'account')
const sources = computed<PublicFeed[]>(() => {
  if (!accountId.value) return props.feeds.filter((f) => !source.value || f.provider === source.value)
  const a = account.value
  if (!a || a.syncing || !a.checkedAt) return []
  const origin = props.feeds.find((f) => f.provider === a.provider)
  if (!origin) return []
  return [
    {
      ...origin,
      label: origin.label + ' · ' + a.name,
      error: '',
      loading: false,
      report: {
        provider: a.provider,
        fetchedAt: a.checkedAt,
        items: a.items ?? [],
        warning: a.warnings?.join(' '),
      },
    },
  ]
})
const loading = computed(() =>
  accountId.value
    ? !accountError.value && (!account.value || account.value.syncing)
    : sources.value.some((f) => f.loading && !f.report),
)
const rows = computed(() => {
  const needle = query.value.trim().toLowerCase()
  const all = sources.value.flatMap((feed) =>
    (feed.report?.items || [])
      .filter((item) =>
        [item.name, item.id, item.platform, names[item.platform], feed.label, feed.provider].some((s) =>
          s?.toLowerCase().includes(needle),
        ),
      )
      .map((item) => ({ feed, item })),
  )
  // Keep each upstream's ordering within a model, without burying entire providers on later pages.
  const groups = new Map<string, typeof all>()
  for (const row of all) {
    const key = row.feed.provider + ':' + row.item.platform
    if (!groups.has(key)) groups.set(key, [])
    groups.get(key)!.push(row)
  }
  const result: typeof all = []
  for (let i = 0; result.length < all.length; i++) {
    for (const group of groups.values()) if (group[i]) result.push(group[i])
  }
  return result
})
const filtered = computed(() => rows.value.filter(({ item }) => !media.value || item.media === media.value))
const families = computed(() =>
  Object.keys(names).filter(
    (code) => code === family.value || filtered.value.some((r) => r.item.platform === code),
  ),
)
const byFamily = computed(() =>
  filtered.value.filter(({ item }) => !family.value || item.platform === family.value),
)
const matched = computed(() =>
  byFamily.value.filter(({ item }) => !status.value || item.status === status.value),
)
const limit = 8
const pages = computed(() => Math.max(1, Math.ceil(matched.value.length / limit)))
const page = computed(() => {
  const idx = matched.value.findIndex((r) => r.item.id === id.value)
  return idx >= 0
    ? 1 + Math.floor(idx / limit)
    : Math.min(pages.value, Math.max(1, Math.trunc(Number(route.query.page)) || 1))
})
const shown = computed(() => matched.value.slice((page.value - 1) * limit, page.value * limit))
const expanded = computed(() => shown.value.find((r) => r.item.id === id.value))
function filter(key: string, value: string) {
  router.replace({
    path: base.value,
    query: {
      ...route.query,
      page: undefined,
      ...(key === 'media' ? { family: undefined } : {}),
      [key]: value || undefined,
    },
  })
}
function details(item: PublicItem) {
  return {
    path: !catalog.value && id.value === item.id ? '/models' : '/models/' + encodeURIComponent(item.id),
    query: route.query,
  }
}
async function copy(value: string) {
  try {
    await navigator.clipboard.writeText(value)
    Message.success('已复制模型 ID')
  } catch {
    Message.error('复制失败，请手动复制')
  }
}
function duration(item: PublicItem) {
  if (item.durations?.length) return item.durations.join(' / ') + ' 秒'
  if (item.minDuration && item.maxDuration) return item.minDuration + '–' + item.maxDuration + ' 秒'
  return '未公示'
}
function stamp(at?: string) {
  return at ? new Date(at).toLocaleTimeString('zh-CN', { hour12: false }) : '—'
}
watch(
  () => expanded.value?.item.id,
  async (value) => {
    if (!value) return
    await nextTick()
    document.querySelector('.public-list .expanded')?.scrollIntoView({ block: 'nearest' })
  },
  { immediate: true },
)
</script>

<template>
  <div class="models stack public-list">
    <div class="page-title">
      <h1>{{ route.name }}</h1>
      <small v-if="!accountId">上游公示 · 每 30 秒刷新</small>
      <template v-else>
        <small
          >{{ account?.name || '密钥视图' }} {{ account?.mask }} ·
          {{
            privatePrice ? '账户报价' : account?.catalogSource === 'public' ? '公开报价' : '只读同步'
          }}</small
        >
        <RouterLink :to="base">返回全部公示</RouterLink>
        <RouterLink to="/channels">管理密钥</RouterLink>
      </template>
      <RouterLink :to="{ path: catalog ? '/models' : '/catalog', query: route.query }" class="btn"
        >{{ catalog ? '模型状态' : '目录与价格' }} <ArrowUpRight
      /></RouterLink>
    </div>
    <div v-if="accountError || account?.errors?.length" class="error-bar" role="alert">
      {{ accountError || account?.errors?.join(' ') }}
    </div>
    <div class="panel filters">
      <div class="split">
        <div class="types" role="group" aria-label="模型类别">
          <button
            v-for="t in types"
            :key="t.key"
            :aria-pressed="media === t.key"
            @click="filter('media', t.key)"
          >
            <component :is="t.icon" />{{ t.label
            }}<span>{{ rows.filter((r) => !t.key || r.item.media === t.key).length }}</span>
          </button>
        </div>
        <label class="search"
          ><Search /><input
            id="model-search"
            aria-label="筛选型号或渠道"
            placeholder="筛选型号或渠道"
            :value="query"
            @input="filter('q', ($event.target as HTMLInputElement).value)" /><button
            v-if="query"
            aria-label="清空搜索"
            @click="filter('q', '')"
          >
            <X /></button
        ></label>
      </div>
      <div class="split">
        <div class="families" role="group" aria-label="型号系列">
          <button :aria-pressed="!family" @click="filter('family', '')">全部系列</button>
          <button
            v-for="code in families"
            :key="code"
            :aria-pressed="family === code"
            @click="filter('family', code)"
          >
            {{ names[code] }}
          </button>
        </div>
        <div v-if="!accountId" class="families" role="group" aria-label="上游渠道">
          <button :aria-pressed="!source" @click="filter('source', '')">全部渠道</button>
          <button
            v-for="feed in feeds"
            :key="feed.provider"
            :aria-pressed="source === feed.provider"
            @click="filter('source', feed.provider)"
          >
            {{ feed.label }} {{ feed.report?.items.length ?? '—' }}
          </button>
        </div>
      </div>
      <div class="split">
        <div class="status-types" role="group" aria-label="可用状态">
          <button :aria-pressed="!status" @click="filter('status', '')">
            全部状态 {{ byFamily.length }}
          </button>
          <button
            v-for="(name, key) in labels"
            :key="key"
            :aria-pressed="status === key"
            @click="filter('status', key)"
          >
            <i class="dot" :class="key" />{{ name }}
            {{ byFamily.filter((r) => r.item.status === key).length }}
          </button>
        </div>
        <div v-if="pages > 1" class="page-controls row">
          <small>{{ page }} / {{ pages }}</small>
          <button :disabled="page === 1" aria-label="上一页" @click="filter('page', String(page - 1))">
            <ChevronLeft />
          </button>
          <button :disabled="page === pages" aria-label="下一页" @click="filter('page', String(page + 1))">
            <ChevronRight />
          </button>
        </div>
      </div>
    </div>
    <div class="feed-info">
      <small v-for="f in sources" :key="f.provider">
        <a :href="f.url" target="_blank" rel="noopener noreferrer">{{ f.label }}<ArrowUpRight /></a>
        <template v-if="f.report">
          <span :title="clock(f.report.fetchedAt, true)"
            >{{ f.report.updatedAt ? '公示更新' : '目录读取' }}
            {{ stamp(f.report.updatedAt || f.report.fetchedAt) }}</span
          >
          <span v-if="f.report.warning">{{ f.report.warning }}</span>
        </template>
        <span v-else>{{ f.loading ? '正在读取…' : '未获取数据' }}</span>
      </small>
    </div>
    <div v-if="id && !expanded && !loading" class="error-bar">
      当前结果未找到 {{ id }}，请检查筛选条件或上游型号。
    </div>
    <div v-if="!shown.length" class="blank panel">
      <span v-if="loading">正在读取上游数据…</span>
      <span v-else-if="sources.length && sources.every((f) => f.error)">无法读取上游数据</span>
      <span v-else-if="accountId && (accountError || account?.errors?.length)"
        >本次未获取到型号，请在渠道页核对同步结果</span
      >
      <span v-else>没有符合条件的型号</span>
      <RouterLink v-if="!loading" :to="base">清除筛选</RouterLink>
    </div>
    <section v-else-if="catalog" class="panel">
      <div class="section-head">
        <h2>{{ privatePrice ? '账户报价' : '公开报价' }}</h2>
        <small>{{
          privatePrice
            ? '取自当前密钥的模型目录，实际扣费以账单为准。'
            : '按渠道原币展示，账户专属价和实际扣费需另行核对。'
        }}</small>
      </div>
      <div class="scroll">
        <table>
          <thead>
            <tr>
              <th>渠道 / 上游模型 ID</th>
              <th>状态</th>
              <th>计费规格</th>
              <th>{{ privatePrice ? '账户单价' : '公示单价' }}</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="{ feed, item } in shown" :key="feed.provider + ':' + item.id">
              <td>
                <b>{{ names[item.platform] }} · {{ feed.label }}</b
                ><small>{{ item.id }}</small>
              </td>
              <td>
                <span class="badge" :class="item.status">{{
                  catalogOnly(item) ? '目录可用' : labels[item.status]
                }}</span>
              </td>
              <td>
                <div v-for="(p, i) in item.prices" :key="i">{{ p.label || '默认' }}</div>
                <span v-if="!item.prices?.length">—</span>
              </td>
              <td>
                <div v-for="(p, i) in item.prices" :key="i">{{ p.amount }} {{ p.unit }}</div>
                <span v-if="!item.prices?.length">未公示</span>
              </td>
              <td><RouterLink :to="details(item)">查看详情</RouterLink></td>
            </tr>
          </tbody>
        </table>
      </div>
    </section>
    <div v-else class="cards">
      <article
        v-for="{ feed, item } in shown"
        :key="feed.provider + ':' + item.id"
        class="panel model-panel"
        :class="{ expanded: id === item.id }"
        :data-model="item.id"
      >
        <div class="model-heading">
          <Mark :name="names[item.platform]" :media="item.media" />
          <div>
            <h2>
              {{ names[item.platform] }} <small>{{ feed.label }}</small>
            </h2>
            <button class="model-code" @click="copy(item.id)" :title="'复制 ' + item.id">
              {{ item.id }}<Copy />
            </button>
          </div>
          <span class="badge" :class="item.status">{{
            catalogOnly(item) ? '目录可用' : labels[item.status]
          }}</span>
        </div>
        <div class="spec">
          <b>{{ item.name }}</b>
          <small v-if="item.note" class="warn">{{ item.note }}</small>
        </div>
        <template v-if="feed.report?.updatedAt">
          <div class="metrics">
            <div>
              <small>成功率</small><b>{{ rate(item.successRate) }}</b>
            </div>
            <div>
              <small>失败率</small><b>{{ rate(item.failRate) }}</b>
            </div>
            <div>
              <small>平均耗时</small><b>{{ seconds(item.avgSeconds) }}</b>
            </div>
          </div>
          <div
            class="history"
            v-if="item.buckets?.length"
            :style="{ gridTemplateColumns: 'repeat(' + item.buckets.length + ',minmax(0,1fr))' }"
          >
            <i
              v-for="(b, idx) in item.buckets"
              :key="idx"
              :class="b.status"
              :title="
                [
                  clock(b.start) + ' – ' + clock(b.end),
                  b.status === 'unknown' ? '无样本' : labels[b.status],
                  rate(b.successRate),
                  seconds(b.avgSeconds),
                ].join(' · ')
              "
            />
          </div>
          <div class="axis">
            <span>{{
              item.buckets?.length ? '趋势 · 近 ' + feed.report.windowMinutes + ' 分钟' : '未公示趋势'
            }}</span><span>指标 · {{ item.windowLabel || '周期未公示' }}</span>
          </div>
        </template>
        <template v-else>
          <div class="split attributes">
            <span>{{ item.resolutions?.join(' / ') || '分辨率未提供' }}</span>
            <span v-if="item.media === 'video'">{{ duration(item) }}</span>
          </div>
          <small class="catalog-only">此目录未提供成功率和耗时</small>
        </template>
        <footer class="split">
          <span v-if="item.prices?.length" class="price"
            >{{ item.prices[0].label }} {{ item.prices[0].amount }} {{ item.prices[0].unit }}
            <small v-if="item.prices.length > 1">等 {{ item.prices.length }} 项</small></span
          >
          <span v-else>价格未公示</span>
          <RouterLink :to="details(item)" :aria-expanded="id === item.id"
            >规格与价格 <ChevronDown
          /></RouterLink>
        </footer>
        <div v-if="id === item.id" class="model-view">
          <div class="route-detail">
            <b>{{ privatePrice ? '账户报价' : '上游公示价' }}</b>
            <dl>
              <template v-for="(p, i) in item.prices" :key="i"
                ><dt>{{ p.label || '默认' }}</dt>
                <dd>{{ p.amount }} {{ p.unit }}</dd></template
              >
            </dl>
            <small v-if="!item.prices?.length">未公示</small>
            <dl class="limits-detail">
              <dt>分辨率</dt>
              <dd>{{ item.resolutions?.join(' / ') || '未提供' }}</dd>
              <dt>画幅</dt>
              <dd>{{ item.ratios?.join(' / ') || '未提供' }}</dd>
              <template v-if="item.media === 'video'"
                ><dt>时长</dt>
                <dd>{{ duration(item) }}</dd></template
              >
              <dt>参考上限</dt>
              <dd>
                {{ item.maxImages ?? '—' }} 图
                <template v-if="item.media === 'video'"
                  >· {{ item.maxVideos ?? '—' }} 视频 · {{ item.maxAudios ?? '—' }} 音频</template
                >
              </dd>
            </dl>
            <div class="split">
              <small>读取于 {{ clock(feed.report?.fetchedAt, true) }}</small
              ><a :href="feed.url" target="_blank" rel="noopener noreferrer">查看官方状态<ArrowUpRight /></a>
            </div>
          </div>
        </div>
      </article>
    </div>
  </div>
</template>

<style scoped>
.feed-info,
.feed-info small,
.price {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 5px 10px;
}
.feed-info {
  gap: 6px 24px;
}
.feed-info a {
  gap: 2px;
}
.feed-info svg {
  width: 14px;
}
.public-list .spec {
  min-height: 40px;
  margin: 16px 0 10px;
}
.public-list .spec b {
  font-weight: 500;
}
.public-list .model-heading h2 {
  flex-wrap: wrap;
  gap: 2px 8px;
}
.public-list .expanded {
  border-color: #98adf7;
  scroll-margin: 12px;
}
.public-list a[aria-expanded='true'] svg {
  transform: rotate(180deg);
}
.catalog-only {
  margin: 8px 0 18px;
}
.attributes {
  font-size: 14px;
}
.public-list .price {
  font-weight: 550;
  gap: 6px;
}
.public-list .axis {
  flex-wrap: wrap;
}
.public-list .limits-detail {
  border-top: 1px solid var(--line);
  padding: 6px 0 12px;
}
.public-list .route-detail dl {
  grid-template-columns: minmax(0, 1fr) minmax(0, 1.4fr);
}
.public-list td > div {
  line-height: 1.85;
}
.public-list .blank a {
  margin: 12px auto;
  width: fit-content;
}
@media (max-width: 460px) {
  .public-list .model-heading h2 {
    font-size: 15px;
  }
  .public-list .badge {
    font-size: 11px;
    padding: 0 6px;
  }
  .public-list .spec {
    min-height: 0;
  }
  .public-list .metrics b {
    font-size: 15px;
  }
}
</style>
