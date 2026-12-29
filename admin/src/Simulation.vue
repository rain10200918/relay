<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { ArrowLeft, ArrowUpRight, Calculator, GitFork, Plus, Trash2 } from '@lucide/vue'
import {
  billingNames,
  contracts,
  dispatchPolicy,
  matchQuote,
  supportsDuration,
  type Contract,
  beans as formatAmount,
  subtotal,
  currency,
  referenceSeconds,
  type Overview,
  type Quote,
} from './domain'
import { quote } from './control'
const props = defineProps<{ info: Overview }>()
const route = useRoute()
const pricing = computed(() => route.path === '/quote')
const bindings = computed(() => contracts(props.info).filter((m) => m.platform))
const platforms = computed(() =>
  [...new Set(bindings.value.map((m) => m.platform))].sort((a, b) => b.localeCompare(a)),
)
const platform = ref('')
const duration = ref(10)
const references = ref<number[]>([])
const routes = computed(() => bindings.value.filter((m) => m.platform === platform.value))
const policy = computed(() => dispatchPolicy(props.info.dispatch_policy))
const model = computed(() => routes.value[0])
const channels = computed(() => [...new Set(routes.value.map((r) => r.supplier))].join('、'))
const minTime = computed(
  () => model.value?.platform_min_duration ?? Math.min(...routes.value.map((r) => r.min_duration)),
)
const maxTime = computed(
  () => model.value?.platform_max_duration ?? Math.max(...routes.value.map((r) => r.max_duration)),
)
const limited = computed(() => routes.value.filter((r) => r.durations?.length))
const durations = computed(() =>
  routes.value.every((r) => r.durations?.length)
    ? [...new Set(routes.value.flatMap((r) => r.durations ?? []))].sort((a, b) => a - b)
    : [],
)
type Priced = Quote & { contract: Contract }
const candidates = ref<Priced[]>([])
const selected = ref('')
const selectedChannel = ref('')
const requested = computed(() =>
  candidates.value.find(
    (row) =>
      row.model === selected.value &&
      (!selectedChannel.value || selectedChannel.value === row.contract.channel_code),
  ),
)
const picked = computed(() => requested.value || candidates.value[0])
const resolution = computed(() => {
  const tier = picked.value?.tier?.replace(/_with_video$/, '')
  return tier && tier !== 'base' ? tier : '未采集'
})
const nativeUnit = computed(() => (picked.value?.contract.points ? '积分' : '豆'))
function show(row: Priced) {
  selected.value = row.model
  selectedChannel.value = row.contract.channel_code
}
const pending = ref(false)
const failure = ref('')
const image = computed(() => model.value?.media === 'image')
const maxVideos = computed(() => Math.max(0, ...routes.value.map((r) => r.max_videos)))
const tariffs = computed(() => picked.value?.rule || picked.value)
const unit = computed(() =>
  picked.value?.billing === 'per_second' ? '秒' : picked.value?.billing === 'per_request' ? '次' : '条',
)
const included = computed(() => tariffs.value?.input_basis === 'included' && tariffs.value.input_unit === 0)
const metered = computed(
  () =>
    (tariffs.value?.input_basis === 'actual_total' || tariffs.value?.input_basis === 'ceil_each') &&
    tariffs.value.input_unit != null,
)
const presets = computed(() =>
  [10, 15, 16, 20].filter((n) => routes.value.some((r) => supportsDuration(r, n))),
)
const target = computed(() => ({
  path: pricing.value ? '/simulate' : '/quote',
  query: {
    platform: platform.value,
    duration: String(duration.value),
    refs: references.value.join(','),
    model: picked.value?.model,
    channel: picked.value?.contract.channel_code,
  },
}))
const query = computed(() => ({
  platform: platform.value,
  duration: image.value ? 0 : duration.value,
  video_ms: image.value ? [] : references.value.slice(),
}))
const validity = computed(() => {
  const m = model.value
  if (!m) return '当前目录暂无已绑定的平台模型'
  if (
    !image.value &&
    (!Number.isInteger(duration.value) || duration.value < minTime.value || duration.value > maxTime.value)
  )
    return '请输入 ' + minTime.value + ' 至 ' + maxTime.value + ' 秒的整数时长'
  if (!image.value && !routes.value.some((r) => supportsDuration(r, duration.value)))
    return '当前规格没有支持此时长的采购线路'
  if (!image.value && references.value.length > maxVideos.value)
    return '参考视频不能超过 ' + maxVideos.value + ' 段'
  if (!image.value && references.value.some((ms) => !Number.isSafeInteger(ms) || ms <= 0 || ms > 15000))
    return '单段参考视频时长需在 1 至 15000 毫秒之间'
  return ''
})
const refreshKey = ref(0)
const gateVersion = computed(() =>
  [...props.info.models, ...(props.info.pokoo_models ?? [])]
    .map((m) =>
      [
        m.platform,
        m.model,
        m.currency,
        m.channel_code,
        m.price,
        m.resolution,
        m.unit,
        m.gate,
        m.enabled,
        m.min_duration,
        m.max_duration,
        m.platform_min_duration,
        m.platform_max_duration,
        m.max_videos,
        m.durations?.join('.'),
      ].join(':'),
    )
    .join(','),
)
watch(
  () => route.fullPath,
  () => {
    const preset = pricing.value ? 'seedance-2.5' : 'seedance-2.6'
    const id = String(
      route.query.platform || (platforms.value.includes(preset) ? preset : platforms.value[0] || ''),
    )
    platform.value = platforms.value.includes(id) ? id : id.replace(/^pokoo-/, '')
    selectedChannel.value = String(route.query.channel || '')
    duration.value = Number(route.query.duration) || 10
    references.value = String(route.query.refs || '').split(',').filter(Boolean).map(Number)
    selected.value = String(route.query.model || '')
  },
  { immediate: true },
)
watch(
  [query, gateVersion, refreshKey],
  ([body], _, cleanup) => {
    candidates.value = []
    failure.value = ''
    pending.value = !validity.value
    if (validity.value) return
    let active = true
    const timer = setTimeout(async () => {
      try {
        const result = await quote(body)
        if (!active) return
        const rows = result.data || []
        const valid: Priced[] = []
        for (const row of rows) {
          if (
            row.amount == null ||
            row.amount === '' ||
            !Number.isSafeInteger(row.cap_mu) ||
            row.cap_mu < 0
          ) {
            failure.value = '采购报价金额未采集，无法比较'
            return
          }
          const contract = matchQuote(routes.value, row, body.duration, body.video_ms.length)
          if (!contract) {
            failure.value = '采购报价与当前模型、规格或原币不匹配，请复核渠道合同'
            return
          }
          valid.push({ ...row, contract })
        }
        candidates.value = valid.sort((a, b) => a.cap_mu - b.cap_mu)
      } catch (e) {
        if (active) failure.value = e instanceof Error ? e.message : '报价失败'
      } finally {
        if (active) pending.value = false
      }
    }, 200)
    cleanup(() => {
      active = false
      clearTimeout(timer)
    })
  },
  { immediate: true },
)
function reset() {
  references.value = []
  selected.value = ''
  selectedChannel.value = ''
  duration.value = 10
}
</script>
<template>
  <div class="stack">
    <div class="page-title">
      <h1>{{ route.name }}</h1>
      <RouterLink v-if="pricing" to="/ledger" class="btn"><ArrowLeft /> 返回原币账单</RouterLink>
      <RouterLink v-else to="/orders" class="btn primary">查看订单追踪 <ArrowUpRight /></RouterLink>
    </div>
    <div class="sim">
      <section class="panel pad stack inputs">
        <div class="split">
          <h2>模拟条件</h2>
          <span class="badge processing">仅试算</span>
        </div>
        <dl>
          <dt>调度策略</dt>
          <dd>{{ policy.name }}</dd>
          <dt>已绑定渠道</dt>
          <dd>{{ channels || '—' }}</dd>
          <dt>输出规格</dt>
          <dd>
            {{
              pending
                ? '试算中…'
                : !picked
                  ? '未采集'
                  : resolution + ' · ' + (image ? '1 张' : duration + ' 秒')
            }}
          </dd>
        </dl>
        <label
          >平台模型
          <select aria-label="平台模型" v-model="platform" @change="reset">
            <option v-for="id in platforms" :key="id" :value="id">{{ id }}</option>
          </select>
        </label>
        <template v-if="!image">
          <label
            >生成时长 <small v-if="durations.length">支持 {{ durations.length }} 档时长</small>
            <small v-else-if="model">支持 {{ minTime }} 至 {{ maxTime }} 秒</small>
            <select v-if="durations.length" v-model.number="duration" aria-label="生成时长">
              <option v-if="!durations.includes(duration)" :value="duration" disabled>请选择时长</option>
              <option v-for="n in durations" :key="n" :value="n">{{ n }} 秒</option>
            </select>
            <input
              v-else
              aria-label="生成时长"
              type="number"
              v-model.number="duration"
              :min="minTime"
              :max="maxTime"
              step="1"
            />
          </label>
          <div class="switches">
            <button v-for="n in presets" :key="n" :class="{ on: duration === n }" @click="duration = n">
              {{ n }} 秒
            </button>
          </div>
          <small v-for="r in limited" :key="r.model" :class="{ warn: !supportsDuration(r, duration) }">
            {{ r.supplier }} 支持 {{ r.durations?.join('、') }} 秒{{
              supportsDuration(r, duration) ? '' : '，当前时长已排除该线路'
            }}
          </small>
          <div class="split">
            <b>参考视频</b
            ><button :disabled="references.length >= maxVideos" @click="references.push(1000)">
              <Plus /> 添加视频
            </button>
          </div>
          <div class="switches">
            <button :class="{ on: !references.length }" @click="references = []">不含视频</button>
            <button
              :class="{ on: references.join(',') === '2100,3200' }"
              :disabled="maxVideos < 2"
              @click="references = [2100, 3200]"
            >
              双视频示例
            </button>
          </div>
          <div v-for="(_, i) in references" :key="i" class="row">
            <input
              type="number"
              :aria-label="'参考视频 ' + (i + 1) + ' 时长'"
              v-model.number="references[i]"
              min="1"
              step="1"
            />
            <small>毫秒</small
            ><button :aria-label="'删除参考视频 ' + (i + 1)" @click="references.splice(i, 1)">
              <Trash2 />
            </button>
          </div>
        </template>
        <small>修改条件后自动重算。试算不占用资金或并发名额，也不会向上游发单。</small>
        <RouterLink to="/catalog" class="btn secondary">查看模型映射与价格 <ArrowUpRight /></RouterLink>
      </section>
      <div class="stack">
        <section v-if="validity || failure || pending || !picked" class="panel pad" aria-live="polite">
          <p :class="{ bad: validity || failure }">
            {{ validity || failure || (pending ? '正在试算…' : '暂无符合条件的采购档位') }}
          </p>
          <button v-if="failure || (!validity && !pending)" @click="refreshKey++">重新试算</button>
        </section>
        <template v-else>
          <section class="panel pad">
            <div class="split">
              <h2>{{ pricing ? '采购预算上界' : '候选线路试算' }}</h2>
              <RouterLink :to="target"
                >{{ pricing ? '查看路由模拟' : '查看采购试算' }} <ArrowUpRight
              /></RouterLink>
            </div>
            <h2 class="choice">
              <span class="tile"><Calculator v-if="pricing" /><GitFork v-else /></span>
              {{ picked.contract.supplier }} · {{ picked.contract.name }} /
              {{ billingNames[picked.billing] }}采购
            </h2>
            <small v-if="selected && !requested" class="warn"
              >所选线路暂无匹配报价，以下显示当前最低报价。</small
            >
            <small v-else>{{ requested ? '当前选中的报价' : '当前最低报价' }}，实际派发由调度器决定。</small>
            <div class="result-grid">
              <div><small>采购报价</small>{{ formatAmount(picked.amount) }} {{ nativeUnit }}</div>
              <div><small>采购上限</small>{{ currency(picked.cap_mu) }}</div>
              <div><small>人民币微元</small>{{ picked.cap_mu.toLocaleString() }}</div>
            </div>
          </section>
          <section class="panel">
            <div class="section-head">
              <h2>{{ pricing ? '采购合同档位' : '候选对比' }}</h2>
              <small>{{ candidates.length }} 条 · 按折算采购上限升序</small>
            </div>
            <div class="scroll">
              <table>
                <thead>
                  <tr>
                    <th>渠道 / 上游模型</th>
                    <th>采购原价</th>
                    <th>采购上限</th>
                    <th>计费方式</th>
                    <th>与最低价差额</th>
                  </tr>
                </thead>
                <tbody>
                  <tr
                    v-for="row in candidates"
                    :key="row.contract.channel_code + row.model"
                    :class="{ 'selected-row': row === picked }"
                  >
                    <td>
                      <button :aria-pressed="row === picked" @click="show(row)">{{ row.model }}</button>
                      <small
                        >{{ row.contract.supplier }} · {{ row.contract.channel_code }} · {{ row.tier }}</small
                      >
                    </td>
                    <td>{{ formatAmount(row.amount) }} {{ row.contract.points ? '积分' : '豆' }}</td>
                    <td>{{ currency(row.cap_mu) }}</td>
                    <td>{{ billingNames[row.billing] }}</td>
                    <td>
                      <span
                        class="badge"
                        :class="row.cap_mu === candidates[0].cap_mu ? 'good' : 'processing'"
                        >{{
                          row.cap_mu === candidates[0].cap_mu
                            ? '报价最低'
                            : '+' + currency(row.cap_mu - candidates[0].cap_mu)
                        }}</span
                      >
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
            <div class="pad">
              <small
                >{{ policy.name }} ·
                {{
                  policy.description
                }}。点击上游模型查看计量明细。正式派发时还会校验毛利、渠道健康、负载和预算。</small
              >
            </div>
          </section>
          <section class="panel">
            <div class="section-head">
              <h2>投递素材与输出</h2>
              <small>{{ picked.model }} · {{ picked.tier }}</small>
            </div>
            <div class="scroll">
              <table>
                <thead>
                  <tr>
                    <th>项目</th>
                    <th>用量依据</th>
                    <th>计费量</th>
                    <th>原币单价</th>
                    <th>小计 / {{ nativeUnit }}</th>
                  </tr>
                </thead>
                <tbody>
                  <tr>
                    <td>{{ image ? '生成图片' : '生成视频' }}</td>
                    <td>{{ image ? '1 张' : duration + ' 秒' }}</td>
                    <td>{{ picked.billing === 'per_second' ? duration : 1 }} {{ unit }}</td>
                    <td>
                      {{ tariffs?.unit != null ? tariffs.unit + ' ' + nativeUnit + ' / ' + unit : '未采集' }}
                    </td>
                    <td>
                      {{
                        tariffs?.unit != null
                          ? subtotal(tariffs.unit, picked.billing === 'per_second' ? duration : 1)
                          : '未采集'
                      }}
                    </td>
                  </tr>
                  <tr v-for="(ms, i) in query.video_ms" :key="i">
                    <td>参考视频 {{ i + 1 }}</td>
                    <td>{{ ms.toLocaleString() }} ms</td>
                    <td>
                      {{
                        included
                          ? '已含'
                          : metered
                            ? referenceSeconds(ms, tariffs?.input_basis) + ' 秒'
                            : '未采集'
                      }}
                    </td>
                    <td>
                      {{
                        included
                          ? '—'
                          : tariffs?.input_unit != null
                            ? tariffs.input_unit + ' ' + nativeUnit + ' / 秒'
                            : '未采集'
                      }}
                    </td>
                    <td>
                      {{
                        metered && tariffs?.input_unit != null
                          ? subtotal(tariffs.input_unit, referenceSeconds(ms, tariffs.input_basis))
                          : included
                            ? '—'
                            : '未采集'
                      }}
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
            <div class="pad split">
              <b>合计 {{ formatAmount(picked.amount) }} {{ nativeUnit }}</b>
              <small v-if="picked.cost_mu && picked.units"
                >合同汇率 {{ currency(picked.cost_mu) }} / {{ picked.units }} {{ nativeUnit }}</small
              >
              <small v-if="query.video_ms.length && included">参考视频已含在采购价中</small>
              <small v-else-if="query.video_ms.length && (!metered || picked.input_ms == null)"
                >输入计费依据未采集</small
              >
              <small v-else-if="query.video_ms.length"
                >{{ tariffs?.input_basis === 'ceil_each' ? '每段参考视频分别向上取整，' : '' }}输入计费时长
                {{ picked.input_ms / 1000 }} 秒</small
              >
            </div>
          </section>
        </template>
      </div>
    </div>
  </div>
</template>
<style scoped>
.sim td {
  height: 54px;
}
.sim .section-head {
  min-height: 60px;
}
.sim .pad {
  padding: 18px 22px;
}
.sim {
  display: grid;
  grid-template-columns: minmax(290px, 30%) minmax(0, 1fr);
  gap: 18px;
  align-items: start;
}
.inputs dl {
  margin: 0;
  padding-bottom: 10px;
  border-bottom: 1px solid var(--line);
}
label {
  display: block;
  font-weight: 600;
}
label small {
  float: right;
}
select,
input {
  display: block;
  height: 38px;
  width: 100%;
  min-width: 0;
  border-radius: 8px;
  border: 1px solid var(--line);
  background: white;
  padding: 0 10px;
  font-weight: 400;
}
label select,
label input {
  margin-top: 10px;
}
.inputs .row small {
  white-space: nowrap;
}
.switches {
  display: flex;
  background: var(--bg);
  padding: 4px;
  border-radius: 9px;
  gap: 4px;
}
.switches button {
  flex: 1;
  color: var(--muted);
  font-size: 13px;
  height: 32px;
  justify-content: center;
  border-radius: 6px;
}
.switches .on {
  color: var(--ink);
  font-weight: 600;
  background: white;
  box-shadow: 0 1px 4px #2438591a;
}
.choice {
  margin: 20px 0;
  flex-wrap: wrap;
  font-size: 20px;
}
.result-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  font-size: 22px;
  font-weight: 650;
  gap: 10px;
  overflow-wrap: anywhere;
}
.result-grid small {
  margin-bottom: 7px;
}
.result-grid > div:last-child {
  color: var(--blue);
}
@media (max-width: 940px) {
  .sim {
    grid-template-columns: 1fr;
  }
  .result-grid {
    font-size: 18px;
  }
}
@media (max-width: 490px) {
  .result-grid {
    grid-template-columns: 1fr 1fr;
  }
  .choice {
    font-size: 17px;
  }
}
</style>
