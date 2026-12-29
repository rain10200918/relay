<script setup lang="ts">
import { computed, nextTick, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { Message } from '@arco-design/web-vue'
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
import { availabilityLabels, contracts, mediaLabel, platformCards, statuses, type Overview } from './domain'
import { pokooCards, points, series, type Availability } from './pokoo'
import { error } from './control'
import Mark from './Mark.vue'
import Performance from './Performance.vue'
import RecentOrders from './RecentOrders.vue'
import RouteDetail from './RouteDetail.vue'
import PokooPerformance from './PokooPerformance.vue'
import PokooDetail from './PokooDetail.vue'
import './models.css'

const props = defineProps<{ info: Overview; pokoo?: Availability }>()
const route = useRoute()
const router = useRouter()
const types = [
  { key: '', label: '全部模型', icon: Layers },
  { key: 'video', label: '视频', icon: Clapperboard },
  { key: 'image', label: '图片', icon: Image },
]
const labels = { ...statuses, soldout: '售罄' }
const statusLabels = computed(() => {
  if (props.pokoo) return labels
  if (status.value === 'unknown' || byMedia.value.some((r) => r.status === 'unknown'))
    return availabilityLabels
  const { available, unavailable } = availabilityLabels
  return { available, unavailable }
})
const query = computed(() => String(route.query.q || ''))
const media = computed(() => (props.pokoo ? '' : String(route.query.media || '')))
const family = computed(() => String(route.query.family || ''))
const recent = computed(() => !props.pokoo && route.query.view === 'orders')
const approved = computed(() => route.query.approved === '1')
const status = computed(() => String(route.query.status || ''))
const families = computed(() => ['', ...new Set(props.pokoo?.items.map(series))])
const rows = computed(() =>
  props.pokoo
    ? pokooCards(props.pokoo.items, query.value, family.value, approved.value)
    : platformCards(props.info, query.value, !!error.value),
)
const byMedia = computed(() => rows.value.filter((r) => !media.value || r.media === media.value))
const matched = computed(() => byMedia.value.filter((r) => !status.value || status.value === r.status))
const pages = computed(() => Math.max(1, Math.ceil(matched.value.length / 6)))
const id = computed(() => String(route.params.id || ''))
const selected = computed(() =>
  !props.pokoo && id.value ? contracts(props.info).find((r) => r.model === id.value) : undefined,
)
const expanded = computed(() => selected.value?.platform || id.value)
const page = computed(() => {
  const index = matched.value.findIndex((row) => row.model === expanded.value)
  if (index >= 0) return Math.floor(index / 6) + 1
  return Math.min(pages.value, Math.max(1, Math.trunc(Number(route.query.page)) || 1))
})
const shown = computed(() => matched.value.slice((page.value - 1) * 6, page.value * 6))
const detached = computed(() => id.value && !shown.value.some((row) => row.model === expanded.value))
function filter(key: string, value: string) {
  if (key === 'view') {
    router.replace({ path: route.path, query: { ...route.query, view: value || undefined } })
    return
  }
  router.replace({ path: '/models', query: { ...route.query, page: undefined, [key]: value || undefined } })
}
function reset() {
  router.replace({ path: '/models', query: props.pokoo ? { source: 'pokoo' } : {} })
}
function toggle(model: string) {
  const open = model !== expanded.value
  router.push({ path: open ? '/models/' + encodeURIComponent(model) : '/models', query: route.query })
}
async function copy(model: string) {
  try {
    await navigator.clipboard.writeText(model)
    Message.success('已复制模型 ID')
  } catch {
    Message.error('复制失败，请手动复制模型 ID')
  }
}
// Direct links from the route table reveal the same inline disclosure as a click.
watch(
  id,
  async (value) => {
    if (!value) return
    await nextTick()
    const target =
      document.querySelector<HTMLElement>('.models .route-detail.highlight') ??
      document.querySelector<HTMLElement>('.models .model-view')
    if (
      target &&
      (target.getBoundingClientRect().bottom > window.innerHeight || target.getBoundingClientRect().top < 0)
    )
      target.scrollIntoView({ block: 'nearest' })
  },
  { immediate: true },
)
</script>

<template>
  <div class="board stack" :class="{ 'pokoo-board': pokoo }">
    <div class="panel filters">
      <div class="split">
        <template v-if="pokoo">
          <h2 class="pokoo-title">
            <Clapperboard />视频模型 <small>{{ pokoo.items.length }}</small>
          </h2>
          <button
            class="only-approved"
            :aria-pressed="approved"
            @click="filter('approved', approved ? '' : '1')"
          >
            仅本地核准 {{ pokoo.items.filter((r) => r.approved === true).length }}
          </button>
        </template>
        <div v-else class="types" role="group" aria-label="模型类别">
          <button
            v-for="type in types"
            :key="type.key"
            :aria-pressed="media === type.key"
            @click="filter('media', type.key)"
          >
            <component :is="type.icon" />{{ type.label
            }}<span>{{ rows.filter((r) => !type.key || r.media === type.key).length }}</span>
          </button>
        </div>
        <label class="search">
          <Search /><input
            id="model-search"
            :value="query"
            placeholder="搜索模型、ID 或渠道"
            aria-label="搜索模型、ID 或渠道"
            @input="filter('q', ($event.target as HTMLInputElement).value)"
          />
          <button v-if="query" @click="filter('q', '')" aria-label="清空搜索"><X /></button>
        </label>
      </div>
      <div v-if="pokoo" class="families" role="group" aria-label="模型系列">
        <button
          v-for="name in families"
          :key="name"
          :aria-pressed="family === name"
          @click="filter('family', name)"
        >
          {{ name || '全部系列' }}
        </button>
      </div>
      <div class="split">
        <div class="status-types" role="group" aria-label="可用状态">
          <button :aria-pressed="!status" @click="filter('status', '')">
            全部状态<span>{{ byMedia.length }}</span>
          </button>
          <button
            v-for="(label, key) in statusLabels"
            :key="key"
            :aria-pressed="status === key"
            @click="filter('status', key)"
          >
            <i class="dot" :class="key" />{{ label
            }}<span>{{ byMedia.filter((r) => r.status === key).length }}</span>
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
        <div v-if="!pokoo" class="time-range" role="group" aria-label="订单统计范围">
          <button :aria-pressed="!recent" @click="filter('view', '')">近 120 分钟</button>
          <button :aria-pressed="recent" @click="filter('view', 'orders')">
            最近 {{ info.orders.length }} 单
          </button>
        </div>
      </div>
    </div>

    <small v-if="!pokoo" class="scope-note">
      <template v-if="recent">按当前租户最近提交的订单统计，渠道归属取每单最后一次派发。</template>
      <template v-else>
        <span>当前租户已派发的完结订单 · 每格 10 分钟</span>
        <span class="outcome-key">
          <span><i class="dot available" />全部成功</span>
          <span><i class="dot flaky" />部分失败</span>
          <span><i class="dot unavailable" />全部失败</span>
          <span><i class="dot unknown" />无样本</span>
        </span>
      </template>
    </small>
    <section v-if="detached" class="panel pad stack model-view">
      <div class="split">
        <h2>{{ selected?.name || id }}</h2>
        <button @click="reset">返回全部模型<X /></button>
      </div>
      <RouteDetail v-if="selected" :row="selected" :info="info" :recent="recent" />
      <small v-else>当前列表未找到该模型，请检查模型 ID 和筛选条件。</small>
    </section>
    <div class="cards" v-if="shown.length">
      <article v-for="item in shown" :key="item.model" class="panel model-panel" :data-model="item.model">
        <div class="model-heading">
          <Mark :name="item.name" :media="item.media" />
          <div>
            <h2>{{ item.name }}</h2>
            <button class="model-code" :title="'复制 ' + item.model" @click="copy(item.model)">
              {{ item.model }}<Copy />
            </button>
          </div>
          <span class="badge" :class="item.status">
            {{
              'platform' in item
                ? availabilityLabels[item.status]
                : (pokoo?.source === 'snapshot' ? '快照 · ' : '公示 · ') + labels[item.status]
            }}
          </span>
        </div>
        <template v-if="'platform' in item">
          <div class="channel-row">
            <span>{{ mediaLabel(item.media) }} · 可用线路</span>
            <b v-for="channel in item.channels" :key="channel.code" :title="channel.code">
              {{ channel.name }} {{ error ? '—' : channel.enabled + '/' + channel.total }}
            </b>
            <span v-if="!item.channels.length">未返回渠道明细</span>
          </div>
          <RecentOrders v-if="recent" :orders="info.orders.filter((o) => o.model === item.model)" />
          <Performance v-else :model="item.platform" />
        </template>
        <template v-else-if="pokoo">
          <div class="spec">
            <b>{{ item.pokoo.name }}</b>
            <small
              >{{ points(item.pokoo) }} · {{ item.pokoo.approved ? '本地已核准' : '仅展示' }}
              <span class="local-code" v-if="item.pokoo.approved">{{ item.pokoo.platform }}</span></small
            >
          </div>
          <PokooPerformance :data="pokoo" :model="item.pokoo" />
        </template>
        <footer class="split">
          <button :aria-expanded="item.model === expanded" @click="toggle(item.model)">
            {{ 'platform' in item ? '渠道明细' : '公示详情' }} <ChevronDown />
          </button>
          <RouterLink v-if="'platform' in item" :to="{ path: '/orders', query: { q: item.model } }"
            >查看订单 <ArrowUpRight
          /></RouterLink>
          <RouterLink
            v-else-if="item.pokoo.approved && item.pokoo.platform"
            :to="'/models/' + encodeURIComponent(item.pokoo.id)"
            >本地线路 <ArrowUpRight
          /></RouterLink>
        </footer>
        <div class="model-view" v-if="item.model === expanded">
          <template v-if="'platform' in item">
            <RouteDetail
              v-for="r in item.bindings"
              :key="r.channel_code + r.model"
              :row="r"
              :info="info"
              :recent="recent"
              :selected="selected?.model === r.model"
            />
            <small v-if="!item.bindings.length">当前渠道范围内无绑定记录。</small>
          </template>
          <PokooDetail v-else-if="pokoo" :data="pokoo" :model="item.pokoo" />
        </div>
      </article>
    </div>
    <div class="blank panel" v-else-if="!detached">
      <template v-if="!pokoo && !info.platform_models">未获取到平台模型状态，请检查管理接口版本。</template>
      <template v-else-if="!(pokoo ? pokoo.items.length : info.platform_models?.length)"
        >当前暂无模型</template
      >
      <template v-else>
        <p>没有符合条件的模型</p>
        <button @click="reset">清除筛选</button>
      </template>
    </div>
  </div>
</template>
