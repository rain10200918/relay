<script setup lang="ts">
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import {
  Activity,
  ArrowUpRight,
  CircleCheck,
  Gauge,
  Layers,
  ListVideo,
  ShieldAlert,
  TriangleAlert,
  Wallet,
} from '@lucide/vue'
import { channelTotals, currency, isEnd, percent, short, taskStatus, type Overview } from './domain'
import { error, refreshed } from './control'
import Kpis from './Kpis.vue'
import RouteMap from './RouteMap.vue'
import PollChart from './PollChart.vue'
const props = defineProps<{ info: Overview }>()
const route = useRoute()
const home = computed(() => route.path === '/')
const ch = computed(() => props.info.channel)
const stats = computed(() => props.info.stats)
const totals = computed(() => channelTotals(props.info))
const rows = computed(() =>
  home.value ? props.info.orders.slice(0, 6) : props.info.orders.filter((o) => !isEnd(o)),
)
const counts = computed(() =>
  Object.entries(taskStatus).map(([key, name]) => ({
    key,
    name,
    n: props.info.orders.filter((o) => o.status === key).length,
  })),
)
const share = computed(() => {
  const map = new Map<string, number>()
  props.info.orders.forEach((o) => map.set(o.model, (map.get(o.model) || 0) + 1))
  return Array.from(map).sort((a, b) => b[1] - a[1])
})
const palette = ['#385bff', '#16b89d', '#8562ea', '#ffb556', '#8397c0']
const ring = computed(() => {
  let start = 0
  return (
    'conic-gradient(' +
    share.value
      .map(([, n], i) => {
        const s = start
        start += (n / props.info.orders.length) * 100
        return palette[i % palette.length] + ' ' + s + '% ' + start + '%'
      })
      .join(',') +
    ')'
  )
})
</script>
<template>
  <div class="stack">
    <div class="page-title">
      <h1>{{ route.name }}</h1>
      <small
        ><i class="dot" :class="{ warn: !!error }" /> {{ refreshed }} {{ error ? '快照' : '更新' }}</small
      >
      <RouterLink v-if="home" class="btn" to="/exceptions"><TriangleAlert /> 异常订单</RouterLink>
      <RouterLink class="btn primary" :to="home ? '/simulate' : '/channels'"
        ><ArrowUpRight />{{ home ? '路由模拟' : '查看渠道账户' }}</RouterLink
      >
    </div>
    <Kpis
      :items="
        home
          ? [
              [
                '累计受理任务',
                stats.total ?? '未采集',
                '成功 ' + (stats.success ?? '未采集') + ' · 失败 ' + (stats.failed ?? '未采集'),
                ListVideo,
              ],
              [
                '交付成功率',
                stats.success + stats.failed > 0
                  ? percent(stats.success, stats.success + stats.failed)
                  : '未采集',
                '按成功、失败任务计算',
                CircleCheck,
              ],
              ['当前在途', totals.active, totals.codes + ' · 上限 ' + totals.capacity, Activity],
              [
                '销售净额',
                currency(stats.charged_mu - stats.refunded_mu),
                '已退 ' + currency(stats.refunded_mu),
                Wallet,
              ],
            ]
          : [
              [
                '在途任务 / 账户总上限',
                totals.active + ' / ' + totals.capacity,
                totals.codes + ' · 占用 ' + percent(totals.active, totals.capacity),
                Layers,
              ],
              [
                ch.code + ' 近 60 秒查单',
                (ch.poll_used ?? '未采集') + ' / ' + (ch.poll_limit ?? '未采集'),
                '按查单请求发起时间统计',
                Gauge,
              ],
              [
                ch.code + ' 账户冷却',
                ch.cooldown_s == null ? '未采集' : ch.cooldown_s + ' 秒',
                ch.enabled ? '渠道已启用' : '已暂停新单',
                Activity,
              ],
              [
                '受理不明',
                stats.confirming == null ? '未采集' : stats.confirming + ' 单',
                '待核查上游受理结果',
                ShieldAlert,
              ],
            ]
      "
    />
    <RouteMap v-if="!home" :info="info" />
    <div class="two wide">
      <PollChart v-if="!home" :code="ch.code" :limit="ch.poll_limit" :history="info.poll_history" />
      <section v-else class="panel pad">
        <div class="split">
          <h2>任务状态分布</h2>
          <small>最近 {{ info.orders.length }} 单</small>
        </div>
        <div class="bars">
          <div v-for="row in counts" :key="row.key">
            <RouterLink :to="{ path: '/orders', query: { status: row.key } }">{{ row.name }}</RouterLink>
            <progress :value="row.n" :max="info.orders.length || 1" /><b>{{ row.n }}</b>
          </div>
        </div>
      </section>
      <section v-if="home" class="panel pad">
        <div class="split">
          <h2>模型订单占比</h2>
          <small>最近 {{ info.orders.length }} 单</small>
        </div>
        <div v-if="share.length" class="share">
          <div class="ring" :style="{ background: ring }">
            <div>
              <b>{{ info.orders.length }}</b><small>订单量</small>
            </div>
          </div>
          <div>
            <div class="row" v-for="([name, n], i) in share" :key="name">
              <i class="dot" :style="{ background: palette[i % palette.length] }" />{{ name
              }}<b>{{ percent(n, info.orders.length) }}</b>
            </div>
          </div>
        </div>
        <p class="blank" v-else>暂无订单</p>
      </section>
      <section v-else class="panel pad">
        <div class="split">
          <h2>共享账户与凭据</h2>
          <RouterLink to="/account">{{ ch.code }} <ArrowUpRight /></RouterLink>
        </div>
        <dl>
          <dt>{{ ch.code }} 在途</dt>
          <dd>{{ ch.active }} / {{ ch.capacity }}</dd>
          <template v-if="info.pokoo_channel">
            <dt>{{ info.pokoo_channel.code }} 在途</dt>
            <dd>{{ info.pokoo_channel.occupied }} / {{ info.pokoo_channel.max_active }}</dd>
          </template>
          <dt>{{ ch.code }} 查单 / 分</dt>
          <dd>{{ ch.poll_used ?? '未采集' }} / {{ ch.poll_limit ?? '未采集' }}</dd>
          <dt>单 Key 每分钟上限</dt>
          <dd>{{ ch.key_limit ?? '未采集' }}</dd>
          <dt>采购预占合计</dt>
          <dd>{{ currency(totals.held) }}</dd>
        </dl>
      </section>
    </div>
    <section class="panel">
      <div class="section-head">
        <h2>{{ home ? '最近订单' : '未完结订单' }}</h2>
        <small>最近 {{ info.orders.length }} 单内 · 仅显示最后一次派发</small>
        <RouterLink to="/orders">订单列表 <ArrowUpRight /></RouterLink>
      </div>
      <div v-if="rows.length" class="scroll">
        <table>
          <thead>
            <tr>
              <th>订单号</th>
              <th>平台模型</th>
              <th>派发渠道</th>
              <th>上游任务号</th>
              <th>查单回执数</th>
              <th>当前冻结</th>
              <th>状态</th>
              <th>操作</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="o in rows" :key="o.id">
              <td>{{ short(o.id) }}</td>
              <td>{{ o.model }}</td>
              <td>
                {{ o.channel_code || '—' }}<small>{{ o.upstream_model }}</small>
              </td>
              <td>{{ short(o.upstream_id || '—') }}</td>
              <td>{{ o.attempt_id ? (o.poll_count ?? '未采集') : '—' }}</td>
              <td>{{ currency(o.held_mu) }}</td>
              <td>
                <span class="badge" :class="o.status">{{ taskStatus[o.status] }}</span>
              </td>
              <td><RouterLink :to="'/orders/' + o.id">追踪</RouterLink></td>
            </tr>
          </tbody>
        </table>
      </div>
      <p class="blank" v-else>{{ home ? '暂无订单' : '最近订单中没有未完结任务' }}</p>
    </section>
  </div>
</template>
