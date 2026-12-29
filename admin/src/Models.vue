<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import {
  ArrowLeft,
  ArrowUpRight,
  Boxes,
  ChevronLeft,
  ChevronRight,
  Clapperboard,
  Image,
  Layers,
  Search,
  SlidersHorizontal,
  X,
} from '@lucide/vue'
import {
  filterModels,
  gates,
  statuses,
  variant,
  seriesOrder,
  position,
  sortByCard,
  type Overview,
  type Model,
} from './domain'
import Mark from './Mark.vue'
import { pokooCards, points, series, type Availability, type PokooModel, type Health } from './pokoo'
import PokooPerformance from './PokooPerformance.vue'
import PokooDetail from './PokooDetail.vue'
import Performance from './Performance.vue'
import './models.css'

const props = defineProps<{ info: Overview; pokoo?: Availability }>()
interface Card {
  model: string
  name: string
  media: Model['media']
  status: Health
  local?: Model
  pokoo?: PokooModel
}
const labels = { ...statuses, soldout: '售罄' }
const statusLabels = computed(() => (props.pokoo ? labels : statuses))
const route = useRoute()
const router = useRouter()
const family = ref(String(route.query.family || ''))
const media = ref(props.pokoo ? '' : String(route.query.media || ''))
const status = ref(String(route.query.status || ''))
const query = ref(String(route.query.q || ''))
const page = ref(Math.max(1, Math.trunc(Number(route.query.page)) || 1))
const approvedOnly = ref(!!props.pokoo && route.query.approved === '1')
const ch = computed(() => props.info.channel)
const m = computed(() => props.info.models.find((row) => row.model === route.params.id))
const publicModel = computed(() => props.pokoo?.items.find((row) => row.id === route.params.id))
const names = computed(() =>
  props.pokoo ? props.pokoo.items.map(series) : props.info.models.map((row) => row.name),
)
const groups = computed(() => [
  '',
  ...[...new Set(names.value)].sort((a, b) => position(seriesOrder, a) - position(seriesOrder, b)),
])
const types = [
  { key: '', label: '全部模型', icon: Layers },
  { key: 'video', label: '视频模型', icon: Clapperboard },
  { key: 'image', label: '图片模型', icon: Image },
]
const byFamily = computed<Card[]>(() =>
  props.pokoo
    ? pokooCards(props.pokoo.items, query.value, family.value, approvedOnly.value)
    : filterModels(props.info.models, query.value, family.value, '', '')
        .sort(sortByCard)
        .map((local) => ({
          model: local.model,
          name: local.name,
          media: local.media,
          status: local.status,
          local,
        })),
)
const byMedia = computed(() => byFamily.value.filter((row) => !media.value || row.media === media.value))
const matched = computed(() => byMedia.value.filter((row) => !status.value || row.status === status.value))
const pages = computed(() => Math.max(1, Math.ceil(matched.value.length / 6)))
const shown = computed(() => matched.value.slice((page.value - 1) * 6, page.value * 6))
const filters = computed(() => ({
  source: props.pokoo ? 'pokoo' : undefined,
  approved: approvedOnly.value ? '1' : undefined,
  family: family.value || undefined,
  media: media.value || undefined,
  q: query.value || undefined,
  status: status.value || undefined,
  page: page.value > 1 ? String(page.value) : undefined,
}))
watch([family, media, status, query, approvedOnly], () => {
  page.value = 1
})
watch(
  pages,
  (n) => {
    page.value = Math.min(n, page.value)
  },
  { immediate: true },
)
watch(filters, (query) => {
  if (!route.params.id) router.replace({ path: '/models', query })
})
function reset() {
  approvedOnly.value = false
  family.value = ''
  media.value = ''
  status.value = ''
  query.value = ''
  page.value = 1
}
function detail(id: string) {
  const path = '/models/' + encodeURIComponent(id)
  router.push({ path, query: filters.value })
}
</script>

<template>
  <div v-if="!route.params.id" class="board" :class="{ 'pokoo-board': pokoo }">
    <section class="families">
      <button v-for="name in groups" :key="name" :class="{ chosen: family === name }" @click="family = name">
        <Mark :name="name" />
        <span
          ><b>{{ name || '全部系列' }}</b
          ><small
            >{{ names.filter((r) => !name || r === name).length }} 个{{ pokoo ? '模型' : '渠道' }}</small
          ></span
        >
      </button>
      <RouterLink v-if="!pokoo" to="/catalog"><Boxes />星创目录 · {{ ch.code }}</RouterLink>
    </section>
    <section class="wall">
      <div class="split type-row">
        <h2 v-if="pokoo" class="pokoo-title">
          <Clapperboard />视频模型 <small>{{ pokoo.items.length }}</small>
        </h2>
        <div class="types" v-else>
          <button
            v-for="type in types"
            :key="type.key"
            :class="{ chosen: media === type.key }"
            @click="media = type.key"
          >
            <component :is="type.icon" />{{ type.label
            }}<span>{{ byFamily.filter((r) => !type.key || r.media === type.key).length }}</span>
          </button>
        </div>
        <button
          v-if="pokoo"
          class="only-approved"
          :aria-pressed="approvedOnly"
          @click="approvedOnly = !approvedOnly"
        >
          <i class="dot" />仅本地核准 {{ pokoo.items.filter((row) => row.approved === true).length }}
        </button>
        <label class="search"
          ><Search /><input
            id="global-search"
            v-model="query"
            placeholder="搜索模型、编码或提供商"
            aria-label="搜索模型、编码或提供商"
          /><button v-if="query" @click="query = ''" aria-label="清空搜索"><X /></button
          ><kbd v-else>⌘ K</kbd></label
        >
      </div>
      <div class="split state-row">
        <div class="status-types">
          <button :class="{ selected: !status }" @click="status = ''">
            全部状态<span>{{ byMedia.length }}</span>
          </button>
          <button
            v-for="(label, key) in statusLabels"
            :key="key"
            :class="{ selected: status === key }"
            @click="status = key"
          >
            <i class="dot" :class="key" />{{ label
            }}<span>{{ byMedia.filter((r) => r.status === key).length }}</span>
          </button>
        </div>
        <div class="page-controls">
          <small>{{ matched.length }} 个{{ pokoo ? '模型' : '渠道' }} · {{ page }} / {{ pages }}</small>
          <button :disabled="page === 1" aria-label="上一页" @click="page--"><ChevronLeft /></button>
          <button :disabled="page === pages" aria-label="下一页" @click="page++"><ChevronRight /></button>
        </div>
      </div>
      <div class="cards">
        <article v-for="item in shown" :key="item.model" class="model-panel" :data-model="item.model">
          <div class="model-heading">
            <Mark :name="item.name" />
            <h2>{{ item.name }}</h2>
            <span class="health" :class="item.status"><i class="dot" />{{ labels[item.status] }}</span>
          </div>
          <template v-if="item.pokoo && pokoo">
            <div class="spec">
              <b>{{ item.pokoo.name }}</b>
              <small
                ><em>{{ points(item.pokoo) }}</em>
                {{ item.pokoo.capabilities?.resolutions?.join(' / ') }}</small
              >
              <span>{{ item.model }}</span>
              <span v-if="item.pokoo.approved && item.pokoo.platform" class="local-code"
                >平台 ID · {{ item.pokoo.platform }}</span
              >
            </div>
            <PokooPerformance :data="pokoo" :model="item.pokoo" />
          </template>
          <template v-else-if="item.local">
            <div class="spec">
              <b
                >{{ variant(item.local) }}{{ variant(item.local) ? ' · ' : '' }}{{ item.local.resolution }}
                {{ item.local.price }} 豆 / {{ item.local.unit }}</b
              >
              <small
                >参考上限 {{ item.local.max_images }} 图<span v-if="item.media === 'video'">
                  / {{ item.local.max_videos }} 视频 / {{ item.local.max_audios }} 音频</span
                ></small
              >
              <span>{{ item.model }}</span>
            </div>
            <Performance :model="item.local" />
          </template>
          <footer>
            <Clapperboard v-if="item.media === 'video'" /><Image v-else />
            {{ item.media === 'video' ? '视频' : '图片' }}模型
            <span v-if="item.pokoo" :class="{ approved: item.pokoo.approved === true }">{{
              item.pokoo.approved === true ? '本地已核准' : '仅展示'
            }}</span>
            <span v-else-if="item.local">{{ gates[item.local.gate] }}</span>
            <button @click="detail(item.model)" :aria-label="'查看详情 ' + item.model">
              查看详情 <ChevronRight />
            </button>
          </footer>
        </article>
      </div>
      <div class="blank" v-if="!shown.length">
        <p>{{ names.length ? '没有符合条件的模型' : '暂未获取模型目录' }}</p>
        <button v-if="names.length" @click="reset">清除筛选</button>
        <RouterLink v-else-if="!pokoo" to="/catalog">前往校验目录</RouterLink>
      </div>
    </section>
  </div>
  <PokooDetail v-else-if="pokoo" :data="pokoo" :model="publicModel" :filters="filters" />
  <div v-else class="model-view stack">
    <div class="row crumb">
      <RouterLink :to="{ path: '/models', query: filters }"><ArrowLeft /> 全部模型</RouterLink>
      <ChevronRight /> 模型详情 <span>{{ ch.name }} / {{ ch.code }} · 近 120 分钟</span>
    </div>
    <template v-if="m">
      <section class="model-panel model-heading">
        <Mark :name="m.name" />
        <div>
          <h2>{{ m.name }} · {{ variant(m) || m.resolution }}</h2>
          <small>{{ m.model }}</small>
        </div>
        <span class="health" :class="m.status"><i class="dot" />{{ statuses[m.status] }}</span>
        <div>
          <small>平台模型</small
          ><RouterLink
            v-if="m.platform"
            :to="{ path: '/quote', query: { platform: m.platform, model: m.model } }"
            >{{ m.platform }}</RouterLink
          ><template v-else>未绑定</template>
        </div>
        <div><small>介质</small>{{ m.media === 'video' ? '视频' : '图片' }}模型</div>
        <div><small>目录价格</small>{{ m.resolution }} {{ m.price }} 豆 / {{ m.unit }}</div>
        <RouterLink class="purple" to="/account"><SlidersHorizontal /> 查看渠道账户</RouterLink>
      </section>
      <div class="two wide">
        <section class="model-panel">
          <div class="split">
            <h2>生成表现</h2>
            <small>按完结任务统计 · 每格 10 分钟</small>
          </div>
          <Performance :model="m"
            ><div>
              <small>完结任务</small><b>{{ m.success + m.failed }}</b>
            </div></Performance
          >
          <footer class="split">
            <small v-for="(label, key) in statuses" :key="key"
              ><i class="dot" :class="key" />{{ label }}</small
            >
            <RouterLink to="/monitor">调度监控 <ArrowUpRight /></RouterLink>
          </footer>
        </section>
        <section class="model-panel">
          <div class="split">
            <h2>新单准入</h2>
            <RouterLink to="/catalog">复核目录 <ArrowUpRight /></RouterLink>
          </div>
          <dl>
            <dt>模型与规格</dt>
            <dd>
              <template v-if="m.max_duration">{{ m.min_duration }} 至 {{ m.max_duration }} 秒 · </template
              >{{ m.resolution }}
            </dd>
            <dt>账户名额</dt>
            <dd>{{ ch.active }} / {{ ch.capacity }}</dd>
            <dt>共享查询预算</dt>
            <dd>{{ ch.poll_used }} / {{ ch.poll_limit }} 次每分钟</dd>
            <dt>接入状态</dt>
            <dd>{{ gates[m.gate] }}</dd>
          </dl>
          <div class="notice" :class="{ disabled: !ch.enabled || !m.enabled }">
            {{
              !ch.enabled
                ? '渠道已暂停接单'
                : m.enabled
                  ? '已启用，提交时校验预算和可用名额'
                  : '当前模型未开放新单'
            }}
          </div>
        </section>
      </div>
      <div class="two">
        <section class="model-panel">
          <h2>参考素材与规格</h2>
          <div class="limits">
            <div
              v-for="(limit, label) in {
                参考图片: m.max_images,
                参考视频: m.max_videos,
                参考音频: m.max_audios,
              }"
              :key="label"
            >
              <small>{{ label }}</small>{{ limit ? '最多 ' + limit + ' 份' : '不支持' }}
            </div>
          </div>
          <small>可选画幅　{{ m.aspect_ratios?.join(' / ') || '未提供' }}</small>
        </section>
        <section class="model-panel">
          <div class="split">
            <h2>原币采购价</h2>
            <RouterLink to="/ledger">原币账单 <ArrowUpRight /></RouterLink>
          </div>
          <dl>
            <dt>输出规格</dt>
            <dd>{{ m.resolution }}</dd>
            <dt>目录单价</dt>
            <dd>{{ m.price }} 豆 / {{ m.unit }}</dd>
            <dt>采购渠道</dt>
            <dd>{{ ch.name }} · {{ ch.code }}</dd>
          </dl>
        </section>
      </div>
    </template>
    <p v-else>该模型不在当前目录中</p>
  </div>
</template>
