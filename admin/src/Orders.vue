<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import {
  Button as AButton,
  Input as AInput,
  Modal as AModal,
  Pagination as APagination,
} from '@arco-design/web-vue'
import {
  ArrowLeft,
  ArrowUpRight,
  Building2,
  CircleCheck,
  Coins,
  Download,
  ReceiptText,
  Shield,
  Wallet,
} from '@lucide/vue'
import {
  canReconcile,
  channelTotals,
  checkBill,
  currency,
  isEnd,
  isException,
  nativeAmount,
  nativeUnit,
  purchaseStatus,
  short,
  taskStatus,
  time,
  type Order,
  type Overview,
} from './domain'
import { change, error, writing } from './control'
import Kpis from './Kpis.vue'

const props = defineProps<{ info: Overview }>()
const route = useRoute()
const ch = computed(() => props.info.channel)
const stats = computed(() => props.info.stats)
const totals = computed(() => channelTotals(props.info))
const billing = computed(() => route.path === '/billing')
const ledger = computed(() => route.path === '/ledger')
const exceptions = computed(() => route.path === '/exceptions')
const order = computed(() => props.info.orders.find((o) => o.id === route.params.id))
const q = ref('')
const status = ref('')
const purchase = ref('')
const provider = ref('')
const station = (o: Order) =>
  o.channel_code || (o.currency === undefined && o.attempt_id ? ch.value.code : '')
const codes = computed(() => [...new Set(props.info.orders.map(station).filter(Boolean))].sort())
const page = ref(1)
const rows = computed(() =>
  props.info.orders.filter(
    (o) =>
      (!exceptions.value || isException(o)) &&
      (!ledger.value || !!o.attempt_id) &&
      (!provider.value || station(o) === provider.value) &&
      (!status.value || status.value === o.status) &&
      (!purchase.value || purchase.value === o.purchase_state) &&
      [
        o.id,
        o.model,
        o.upstream_id,
        o.upstream_model,
        o.attempt_id,
        o.source,
        station(o),
        o.currency,
        nativeUnit(o),
      ].some((s) => s?.toLowerCase().includes(q.value.toLowerCase().trim())),
  ),
)
const visible = computed(() => rows.value.slice((page.value - 1) * 12, page.value * 12))
const current = ref<Order>()
const debit = ref('')
const refund = ref('')
const source = ref('')
const revision = computed(() => (current.value?.revision || 0) + 1)
const issue = computed(() => {
  const row = props.info.orders.find((o) => o.id === current.value?.id)
  if (
    !row ||
    !canReconcile(row) ||
    row.attempt_id !== current.value?.attempt_id ||
    row.currency !== current.value.currency ||
    row.channel_code !== current.value.channel_code ||
    row.revision !== current.value.revision
  )
    return '订单已更新，请关闭窗口后重新核账'
  return checkBill(debit.value, refund.value, source.value)
})
watch(
  () => route.fullPath,
  () => {
    q.value = String(route.query.q || '')
    status.value = String(route.query.status || '')
    purchase.value = String(route.query.purchase || '')
    provider.value = String(route.query.channel || '')
    current.value = undefined
    page.value = 1
  },
  { immediate: true },
)
watch([q, status, purchase, provider], () => (page.value = 1))
watch(
  () => rows.value.length,
  (n) => (page.value = Math.min(page.value, Math.ceil(n / 12) || 1)),
)
function edit(o: Order) {
  debit.value = o.revision ? o.debit : ''
  refund.value = o.revision ? o.refund : '0'
  source.value = ''
  current.value = o
}
async function submit() {
  if (!current.value || error.value || issue.value || writing.value) return
  const ok = await change('reconcile', {
    attempt_id: current.value.attempt_id,
    debit: debit.value,
    refund: refund.value,
    revision: revision.value,
    source: source.value.trim(),
  })
  if (ok) current.value = undefined
}
function download() {
  const head = [
    '订单号',
    '平台模型',
    '渠道编号',
    '上游模型',
    '上游任务号',
    '原币代码',
    '原币单位',
    '原币预占',
    '累计扣款',
    '累计退回',
    '已确认采购（微元）',
    '凭证号',
    '版本',
    '采购状态',
  ]
  const lines = rows.value.map((o) => [
    o.id,
    o.model,
    station(o),
    o.upstream_model,
    o.upstream_id,
    o.currency ?? (!o.channel_code ? 'HAPPY_BEANS' : ''),
    nativeUnit(o),
    o.beans,
    o.revision ? o.debit : '',
    o.revision ? o.refund : '',
    o.purchase_state === 'confirmed' ? o.purchase_mu : '',
    o.source,
    o.revision,
    purchaseStatus[o.purchase_state],
  ])
  const csv = [head, ...lines]
    .map((row) =>
      row
        .map((v) => {
          const s = String(v ?? '').replaceAll('"', '""')
          return '"' + (/^\s*[=+@-]/.test(s) ? "'" : '') + s + '"'
        })
        .join(','),
    )
    .join('\r\n')
  const link = document.createElement('a')
  link.href = URL.createObjectURL(new Blob(['\ufeff', csv], { type: 'text/csv;charset=utf-8' }))
  link.download = 'Relay-原币采购账单.csv'
  link.click()
  setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}
const pending = (o: Order) => (o.purchase_state === 'open' ? '待核账' : '—')
</script>

<template>
  <div class="stack">
    <div class="page-title">
      <h1>{{ route.name }}</h1>
      <RouterLink v-if="route.params.id" to="/orders" class="btn"><ArrowLeft /> 返回订单列表</RouterLink>
      <RouterLink v-if="billing || ledger" to="/quote" class="btn primary"
        >采购试算 <ArrowUpRight
      /></RouterLink>
      <RouterLink v-if="billing" to="/ledger" class="btn"><ArrowUpRight /> 查看原币账单</RouterLink>
      <RouterLink v-else-if="ledger" to="/billing" class="btn"><ArrowLeft /> 返回计费与对账</RouterLink>
      <RouterLink v-else to="/billing" class="btn"><ArrowUpRight /> 查看计费与对账</RouterLink>
    </div>
    <template v-if="order">
      <section class="panel pad order-title">
        <span class="tile"><ReceiptText /></span>
        <div>
          <h2>{{ order.id }}</h2>
          <small
            >{{ order.model }} / {{ order.resolution }} / {{ order.aspect_ratio
            }}{{ order.duration ? ' / ' + order.duration + ' 秒' : '' }}</small
          >
        </div>
        <span class="badge" :class="order.status">{{ taskStatus[order.status] }}</span>
        <a-button
          v-if="canReconcile(order)"
          type="primary"
          :disabled="writing || !!error"
          @click="edit(order)"
          >{{ order.revision ? '修订原币账单' : '核对原币账单' }}</a-button
        >
      </section>
      <div class="two order-columns">
        <div class="stack">
          <section class="panel pad">
            <h2>订单资金</h2>
            <dl class="ruled">
              <dt>原冻结</dt>
              <dd>{{ currency(order.authorized_mu) }}</dd>
              <dt>客户实扣</dt>
              <dd>{{ currency(order.charged_mu) }}</dd>
              <dt>已解冻</dt>
              <dd class="good">{{ currency(order.released_mu) }}</dd>
              <dt>当前冻结</dt>
              <dd>{{ currency(order.held_mu) }}</dd>
              <dt>已退款</dt>
              <dd>{{ currency(order.refunded_mu) }}</dd>
              <dt>销售净额</dt>
              <dd>{{ currency(order.charged_mu - order.refunded_mu) }}</dd>
            </dl>
          </section>
          <section class="panel pad">
            <div class="split">
              <h2>最后一次派发的原币采购</h2>
              <span class="badge" :class="order.purchase_state">{{
                purchaseStatus[order.purchase_state]
              }}</span>
            </div>
            <dl>
              <dt>原币预占</dt>
              <dd>{{ nativeAmount(order, order.beans) }}</dd>
              <dt>初始采购上界</dt>
              <dd>{{ order.beans ? currency(order.cap_mu) : '—' }}</dd>
              <dt>累计实扣</dt>
              <dd>{{ order.revision ? nativeAmount(order, order.debit) : pending(order) }}</dd>
              <dt>累计退回</dt>
              <dd>{{ order.revision ? nativeAmount(order, order.refund) : pending(order) }}</dd>
              <dt>确认采购</dt>
              <dd>
                {{ order.purchase_state === 'confirmed' ? currency(order.purchase_mu) : pending(order) }}
              </dd>
              <template v-if="order.revision"
                ><dt>凭证号 · v{{ order.revision }}</dt>
                <dd>{{ order.source }}</dd></template
              >
            </dl>
          </section>
        </div>
        <div class="stack">
          <section class="panel pad">
            <div class="split">
              <h2>履约进度</h2>
              <small>{{ time(order.created_at) }} 受理</small>
            </div>
            <div class="events">
              <div>
                <CircleCheck /> <b>订单受理</b><small>最高授权 {{ currency(order.authorized_mu) }}</small>
              </div>
              <div v-if="order.attempt_id">
                <Shield /><b>最后一次派发</b
                ><small
                  >{{ order.upstream_id ? '上游任务号 ' + order.upstream_id : '尚无上游任务号' }} · 查单回执
                  {{ order.poll_count == null ? '未采集' : order.poll_count + ' 次' }}</small
                >
              </div>
              <div>
                <ReceiptText /><b
                  >{{ taskStatus[order.status]
                  }}{{ order.cancel_requested && !isEnd(order) ? ' · 已申请取消' : '' }}</b
                >
                <small>{{ order.failure?.message || order.stage }}</small>
              </div>
            </div>
            <div class="notice">
              {{
                order.held_mu
                  ? '仍冻结 ' + currency(order.held_mu)
                  : order.released_mu
                    ? '已解冻 ' + currency(order.released_mu)
                    : '当前无冻结，客户实扣 ' + currency(order.charged_mu)
              }}。{{ order.purchase_state === 'open' ? '采购金额待供应商账单核实。' : '' }}
            </div>
          </section>
          <section class="panel pad">
            <div class="split">
              <h2>派发详情</h2>
              <RouterLink
                v-if="order.upstream_model"
                :to="'/models/' + encodeURIComponent(order.upstream_model)"
                >查看渠道模型 <ArrowUpRight
              /></RouterLink>
              <RouterLink v-if="station(order) === ch.code" to="/account"
                >复核渠道 <ArrowUpRight
              /></RouterLink>
            </div>
            <dl>
              <dt>渠道编号</dt>
              <dd>{{ station(order) || '—' }}</dd>
              <dt>上游模型</dt>
              <dd>{{ order.upstream_model || '—' }}</dd>
              <dt>派发编号</dt>
              <dd>{{ order.attempt_id || '—' }}</dd>
              <dt>派发状态</dt>
              <dd>{{ order.attempt_state || '—' }}</dd>
            </dl>
          </section>
        </div>
      </div>
    </template>
    <section v-else-if="route.params.id" class="panel blank">
      最近 {{ info.orders.length }} 条订单中未找到此订单
    </section>
    <template v-else>
      <Kpis
        v-if="billing"
        :items="[
          [
            '销售净额',
            currency(stats.charged_mu - stats.refunded_mu),
            '已退 ' + currency(stats.refunded_mu),
            Wallet,
          ],
          ['已确认采购', currency(stats.purchase_mu), '累计全部派发，折算为人民币', Building2],
          ['采购预占', currency(totals.held), totals.codes + ' · 待核保留预占', Coins],
          [
            '账面剩余预算',
            currency(totals.available),
            totals.codes + ' · 预算 ' + currency(totals.approved),
            Shield,
          ],
        ]"
      />
      <section class="panel">
        <div class="section-head">
          <h2>
            {{
              ledger
                ? '原币核账'
                : billing
                  ? '订单收支核对'
                  : exceptions
                    ? '受理不明与已失败订单'
                    : '订单列表'
            }}
          </h2>
          <small
            >最近 {{ info.orders.length }} 单 · 匹配 {{ rows.length }} 单 ·
            渠道及采购仅显示最后一次派发</small
          >
          <button v-if="ledger" @click="download" :disabled="!rows.length"><Download /> 导出筛选结果</button>
          <RouterLink v-else-if="billing" to="/ledger?purchase=open">待核采购 <ArrowUpRight /></RouterLink>
        </div>
        <div class="tools">
          <a-input v-model="q" allow-clear placeholder="订单号、上游任务号、模型或凭证号" />
          <select v-if="codes.length || provider" v-model="provider" aria-label="采购渠道">
            <option value="">全部渠道</option>
            <option v-if="provider && !codes.includes(provider)" :value="provider">{{ provider }}</option>
            <option v-for="code in codes" :key="code" :value="code">{{ code }}</option>
          </select>
          <select v-if="!exceptions" v-model="status" aria-label="订单状态">
            <option value="">全部订单状态</option>
            <option v-for="(label, key) in taskStatus" :key="key" :value="key">{{ label }}</option>
          </select>
          <select v-model="purchase" aria-label="采购状态">
            <option value="">全部采购状态</option>
            <option v-for="(label, key) in purchaseStatus" :key="key" :value="key">{{ label }}</option>
          </select>
        </div>
        <div class="scroll">
          <table>
            <thead>
              <tr>
                <th>订单号 / 平台模型</th>
                <th>渠道</th>
                <template v-if="ledger"
                  ><th>原币预占</th>
                  <th>累计扣款</th>
                  <th>累计退回</th>
                  <th>确认采购</th>
                  <th>凭证号</th></template
                >
                <template v-else
                  ><th>当前冻结</th>
                  <th>已解冻</th>
                  <th>销售净额</th>
                  <th>采购预占</th>
                  <th>确认采购</th></template
                >
                <th>状态</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="o in visible" :key="o.id">
                <td>
                  <RouterLink :to="'/orders/' + o.id" :title="o.id">{{ short(o.id) }}</RouterLink><small>{{
                    o.model
                  }}</small>
                </td>
                <td>{{ station(o) || '—' }}</td>
                <template v-if="ledger">
                  <td>{{ nativeAmount(o, o.beans) }}</td>
                  <td>{{ o.revision ? nativeAmount(o, o.debit) : pending(o) }}</td>
                  <td>{{ o.revision ? nativeAmount(o, o.refund) : pending(o) }}</td>
                  <td>{{ o.purchase_state === 'confirmed' ? currency(o.purchase_mu) : pending(o) }}</td>
                  <td :title="o.source">{{ short(o.source || '—') }}</td>
                </template>
                <template v-else>
                  <td>{{ currency(o.held_mu) }}</td>
                  <td>{{ currency(o.released_mu) }}</td>
                  <td>{{ currency(o.charged_mu - o.refunded_mu) }}</td>
                  <td>{{ currency(o.purchase_state === 'open' ? o.cap_mu : 0) }}</td>
                  <td>{{ o.purchase_state === 'confirmed' ? currency(o.purchase_mu) : pending(o) }}</td>
                </template>
                <td>
                  <span v-if="ledger" class="badge" :class="o.purchase_state">{{
                    purchaseStatus[o.purchase_state]
                  }}</span>
                  <span v-else class="badge" :class="o.status">{{ taskStatus[o.status] }}</span>
                </td>
                <td>
                  <button v-if="ledger && canReconcile(o)" @click="edit(o)" :disabled="writing || !!error">
                    {{ o.revision ? '修订' : '核账' }}
                  </button>
                  <RouterLink v-else :to="'/orders/' + o.id">明细</RouterLink>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
        <div v-if="!rows.length" class="blank">暂无符合条件的订单</div>
        <div class="pad split" v-else>
          <small>{{ ledger ? '累计扣退以供应商凭证为准。' : '已解冻金额与售后退款分别记录。' }}</small>
          <a-pagination v-if="rows.length > 12" v-model:current="page" :total="rows.length" :page-size="12" />
        </div>
      </section>
    </template>
    <a-modal
      :visible="!!current"
      title="核对原币账单"
      :width="480"
      :mask-closable="false"
      :ok-loading="writing"
      :ok-button-props="{ disabled: !!issue || !!error }"
      ok-text="确认入账"
      @ok="submit"
      @cancel="current = undefined"
    >
      <form v-if="current" class="stack bill-form" @submit.prevent="submit">
        <div>
          订单 {{ current.id
          }}<small
            >{{ station(current) }} · 原预占 {{ nativeAmount(current, current.beans) }} · 账单版本
            {{ revision }}</small
          >
        </div>
        <label
          >累计扣款（{{ nativeUnit(current) }}）<a-input
            v-model="debit"
            placeholder="按供应商账单填写"
            :max-length="24"
        /></label>
        <label
          >累计退回（{{ nativeUnit(current) }}）<a-input
            v-model="refund"
            placeholder="未退回填 0"
            :max-length="24"
        /></label>
        <label
          >账单凭证号<a-input v-model="source" placeholder="供应商发票或账单编号" :max-length="192"
        /></label>
        <small :class="{ bad: !!issue }">{{
          issue || '请确认本次填写的是累计值，提交后将更新采购账。'
        }}</small>
      </form>
    </a-modal>
  </div>
</template>
