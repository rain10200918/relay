<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { ArrowUpRight, CircleCheck, CircleHelp, ExternalLink, Layers, TriangleAlert } from '@lucide/vue'
import Kpis from './Kpis.vue'
import ChannelAccounts from './ChannelAccounts.vue'
import type { PublicFeed } from './publicStatus'

const props = defineProps<{ feeds: PublicFeed[]; refreshId: number }>()
const route = useRoute()
const home = computed(() => route.path === '/')
const states = {
  available: '可用',
  flaky: '波动',
  unavailable: '不可用',
  maintenance: '维护中',
  soldout: '售罄',
  unknown: '未公示状态',
}
const severity = ['unavailable', 'maintenance', 'soldout', 'flaky']
function timestamp(value?: string) {
  return value && Number.isFinite(Date.parse(value))
    ? new Date(value).toLocaleString('zh-CN', { hour12: false })
    : '未公示'
}
const sources = computed(() =>
  props.feeds.map((feed) => {
    const items = feed.error ? [] : (feed.report?.items ?? [])
    const counts = Object.keys(states)
      .map((status) => ({
        status,
        label:
          status === 'unknown' && items.length && items.every((i) => i.catalogAvailable)
            ? '目录可用'
            : states[status as keyof typeof states],
        count: items.filter((m) => m.status === status).length,
      }))
      .filter((s) => s.count)
    const coverage = [...new Set(items.map((m) => m.platform))].map((platform) => {
      const models = items.filter((m) => m.platform === platform)
      const resolutions = [...new Set(models.flatMap((m) => m.resolutions ?? []))]
      return { platform, count: models.length, resolutions: resolutions.join(' / ') || '未公示' }
    })
    return { feed, items, counts, coverage }
  }),
)
const items = computed(() => sources.value.flatMap(({ items }) => items))
const known = computed(() => items.value.filter((m) => m.status !== 'unknown'))
const issues = computed(() =>
  sources.value
    .flatMap(({ feed, items }) =>
      items.filter((m) => severity.includes(m.status)).map((item) => ({ feed, item })),
    )
    .sort((a, b) => severity.indexOf(a.item.status) - severity.indexOf(b.item.status)),
)
const pending = computed(() => props.feeds.some((f) => f.loading && !f.report))
const missing = computed(() => (pending.value ? '读取中' : '未采集'))
</script>

<template>
  <div class="stack public-overview">
    <div class="page-title">
      <h1>{{ route.name }}</h1>
      <RouterLink class="btn primary" to="/models">模型状态 <ArrowUpRight /></RouterLink>
    </div>
    <ChannelAccounts v-if="!home" :refresh-id="refreshId" />
    <h2 v-if="!home">上游公示</h2>
    <Kpis
      v-if="home"
      :items="[
        ['公示型号', items.length || missing, '同款按渠道分别统计', Layers],
        [
          '未公示运行状态',
          items.length ? items.length - known.length : missing,
          '仅提供目录或状态未知',
          CircleHelp,
        ],
        [
          '公示可用',
          known.length ? known.filter((m) => m.status === 'available').length : missing,
          '按上游当前标记',
          CircleCheck,
        ],
        ['需要关注', known.length ? issues.length : missing, '波动、不可用、维护或售罄', TriangleAlert],
      ]"
    />
    <div class="two">
      <section
        v-for="{ feed, items: models, counts, coverage } in sources"
        :key="feed.provider"
        class="panel pad source"
      >
        <div class="split">
          <h2>{{ feed.label }}</h2>
          <a :href="feed.url" target="_blank" rel="noopener noreferrer">上游公示 <ExternalLink /></a>
        </div>
        <p v-if="feed.error" class="bad" role="alert">{{ feed.error }}，未计入本次统计。</p>
        <p v-else-if="!models.length" class="muted">
          {{ feed.loading ? '正在读取公示…' : feed.report ? '当前目录没有匹配的型号' : '未采集到公示型号' }}
        </p>
        <template v-else-if="feed.report">
          <div class="split">
            <b>{{ models.length }} 个型号</b>
            <small>{{ feed.loading ? '正在更新' : '获取于 ' + timestamp(feed.report.fetchedAt) }}</small>
          </div>
          <div class="distribution" aria-hidden="true">
            <i v-for="s in counts" :key="s.status" :class="s.status" :style="{ flex: s.count }" />
          </div>
          <div class="legend">
            <span v-for="s in counts" :key="s.status"
              ><i :class="s.status" />{{ s.label }} {{ s.count }}</span
            >
          </div>
          <small v-if="feed.report.updatedAt">上游更新于 {{ timestamp(feed.report.updatedAt) }}</small>
          <small v-if="feed.report.warning" class="warn">{{ feed.report.warning }}</small>
          <template v-if="!home">
            <div class="coverage" v-for="row in coverage" :key="row.platform">
              <div class="split">
                <b>{{ row.platform }}</b><small>{{ row.count }} 个型号</small>
              </div>
              <small>公示分辨率　{{ row.resolutions }}</small>
            </div>
          </template>
        </template>
        <div class="row actions">
          <RouterLink :to="{ path: '/models', query: { source: feed.provider } }"
            >查看型号 <ArrowUpRight
          /></RouterLink>
          <RouterLink :to="{ path: '/catalog', query: { source: feed.provider } }"
            >公示价格 <ArrowUpRight
          /></RouterLink>
        </div>
      </section>
    </div>
    <section v-if="home" class="panel">
      <div class="section-head">
        <h2>需要关注的型号</h2>
        <small>成功率与耗时采用各型号的公示周期</small>
      </div>
      <div v-for="{ feed, item } in issues" :key="feed.provider + ':' + item.id" class="issue">
        <div class="model-name">
          <b>{{ item.name }}</b>
          <small>{{ feed.label }} · {{ item.id }}</small>
        </div>
        <span class="badge" :class="item.status === 'unavailable' ? 'bad' : 'warn'">{{
          states[item.status]
        }}</span>
        <div>
          <span>{{ item.windowLabel || '周期未公示' }}</span>
          <small
            >成功率 {{ item.successRate == null ? '未采集' : item.successRate + '%' }} · 平均耗时
            {{ item.avgSeconds == null ? '未采集' : item.avgSeconds + ' 秒' }}</small
          >
        </div>
        <RouterLink :to="{ path: '/models/' + encodeURIComponent(item.id), query: { source: feed.provider } }"
          >详情 <ArrowUpRight
        /></RouterLink>
      </div>
      <div v-if="!issues.length" class="blank">
        {{ pending ? '正在读取公示…' : known.length ? '已公示状态的型号中暂无异常' : '暂无可核实的型号状态' }}
      </div>
    </section>
  </div>
</template>

<style scoped>
.public-overview {
  overflow-wrap: anywhere;
}
.source {
  display: flex;
  flex-direction: column;
  gap: 14px;
}
.source h2 {
  font-size: 19px;
}
.source .actions {
  margin-top: auto;
  padding-top: 15px;
  border-top: 1px solid var(--line);
  flex-wrap: wrap;
  gap: 20px;
}
.distribution,
.legend,
.legend span {
  display: flex;
  align-items: center;
  gap: 6px;
}
.distribution {
  height: 8px;
  gap: 3px;
  overflow: hidden;
  border-radius: 6px;
}
.distribution i {
  height: 100%;
}
.legend {
  flex-wrap: wrap;
  column-gap: 16px;
  font-size: 13px;
}
.legend i {
  width: 8px;
  height: 8px;
  border-radius: 50%;
}
i.available {
  background: var(--green);
}
i.unknown {
  background: #bec8da;
}
i.unavailable {
  background: var(--red);
}
i.flaky {
  background: #ffb441;
}
i.maintenance {
  background: #9072de;
}
i.soldout {
  background: #bc6a24;
}
.coverage {
  border-top: 1px solid var(--line);
  padding-top: 12px;
}
.coverage small,
.issue small {
  margin-top: 3px;
}
.issue {
  padding: 16px 24px;
  border-top: 1px solid var(--line);
  display: grid;
  align-items: center;
  gap: 16px;
  grid-template-columns: minmax(0, 1fr) 12% minmax(228px, 32%) auto;
}
.issue .badge {
  justify-self: start;
}
p {
  color: var(--muted);
  margin: 10px 0 0;
}
@media (max-width: 820px) {
  .issue {
    padding: 14px 16px;
    gap: 10px;
    grid-template-columns: minmax(0, 1fr) auto;
  }
  .issue .badge,
  .issue a {
    justify-self: end;
  }
}
</style>
