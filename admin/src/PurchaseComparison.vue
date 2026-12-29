<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RefreshCw } from '@lucide/vue'
import ProcurementConversion from './ProcurementConversion.vue'
import { trialCost, yuan, type AdminModel, type Rate } from './modelPricing'
import { compareOffer, cash, type Conversion, type Offer } from './procurement'

const props = defineProps<{
  model: AdminModel
  choices: string[]
  sale: Rate | undefined | null
  refreshing: boolean
  failure: boolean
}>()
const resolution = defineModel<string>('resolution', { required: true })
const seconds = defineModel<string>('seconds', { required: true })
const emit = defineEmits<{ refresh: [] }>()
const reference = ref('0')
const fx = ref<Conversion>({ bean: '', point: '', version: 0 })
const video = computed(() => props.model.media === 'video')
const revenue = computed(() => (props.sale ? trialCost(props.sale, seconds.value) : undefined))
const filter = ref('all')
const providers = { starcreate: '星创', pokoo: 'Pokoo' }
const state: Record<string, string> = {
  flaky: '波动',
  maintenance: '维护中',
  unavailable: '不可用',
  soldout: '售罄',
}
function source(o: Offer) {
  return o.source === 'account'
    ? (o.account_name || '账号') +
        ' · ' +
        (o.prices.find((p) => p.currency === 'cny')?.label || o.prices[0]?.label || '账号价')
    : '公示价'
}
const offers = computed(() => (props.failure ? [] : props.model.offers || []))
const compared = computed(() =>
  offers.value
    .filter((o) => filter.value === 'all' || filter.value === o.provider)
    .map((o) => ({
      offer: o,
      quote: compareOffer(o, {
        resolution: resolution.value,
        media: props.model.media,
        seconds: seconds.value,
        reference: reference.value,
        sale: props.sale,
        fx: fx.value,
      }),
    }))
    .sort((a, b) => {
      if (a.quote.cost == null && b.quote.cost != null) return 1
      if (b.quote.cost == null && a.quote.cost != null) return -1
      if (a.quote.cost != null && b.quote.cost != null && a.quote.cost !== b.quote.cost)
        return a.quote.cost < b.quote.cost ? -1 : 1
      return (
        a.offer.provider.localeCompare(b.offer.provider) ||
        a.offer.upstream_id.localeCompare(b.offer.upstream_id)
      )
    }),
)
const matching = computed(() => compared.value.filter((c) => !c.quote.excluded))
const excluded = computed(() => compared.value.filter((c) => c.quote.excluded))
const losses = computed(
  () => matching.value.filter((c) => c.quote.profit != null && c.quote.profit < 0n).length,
)
const stamp = (s: string) => new Date(s).toLocaleTimeString('zh-CN', { hour12: false })
watch(
  () => props.model.id,
  () => {
    filter.value = 'all'
    reference.value = '0'
  },
)
</script>

<template>
  <section class="panel comparison" aria-label="渠道采购与毛利">
    <div class="stack">
      <div class="split">
        <h2>渠道采购与毛利</h2>
        <button class="refresh" type="button" :disabled="refreshing" @click="emit('refresh')">
          <RefreshCw :class="{ spin: refreshing }" />刷新报价
        </button>
      </div>
      <div class="scenario">
        <label
          >分辨率
          <select v-model="resolution" aria-label="试算分辨率">
            <option v-for="r in choices" :key="r" :value="r">{{ r === '*' ? '通用' : r }}</option>
          </select>
        </label>
        <label v-if="video"
          >生成<input v-model="seconds" inputmode="numeric" aria-label="试算时长（秒）" />秒</label
        >
        <label v-if="video" title="多段参考视频按各段向上取整后相加，不含参考视频填 0"
          >参考视频<input v-model="reference" inputmode="numeric" aria-label="参考视频计费秒数" />秒</label
        >
        <span v-else>单张图片</span>
        <div class="revenue">
          单次售价<strong aria-live="polite">{{
            sale === null ? '输入有误' : !sale ? '未定价' : revenue == null ? '时长有误' : '¥' + yuan(revenue)
          }}</strong>
        </div>
      </div>
      <ProcurementConversion @change="fx = $event" />
      <div class="split meta">
        <div class="tabs" role="group" aria-label="筛选报价来源">
          <button
            v-for="(label, key) in { all: '全部渠道', ...providers }"
            :key="key"
            :aria-pressed="filter === key"
            @click="filter = key"
          >
            {{ label }}
          </button>
        </div>
        <span v-if="!failure"
          >{{ matching.length }} 个匹配型号 <b v-if="losses" class="negative"> · {{ losses }} 个亏损</b></span
        >
      </div>
    </div>
    <div v-if="failure" class="message">报价刷新失败，旧报价已隐藏。请重新刷新报价。</div>
    <div v-else-if="!matching.length" class="message">
      {{ excluded.length ? '当前规格没有匹配的渠道型号' : '暂无该渠道的有效报价' }}
    </div>
    <template v-else>
      <div class="line heading" aria-hidden="true">
        <span>渠道 / 型号</span><span>采购单价</span><span>单次成本</span><span>单次毛利</span
        ><span>毛利率</span>
      </div>
      <div class="results" role="list">
        <div
          v-for="{ offer: o, quote: q } in matching"
          :key="[o.provider, o.source, o.account_id, o.upstream_id].join(':')"
          class="line offer"
          role="listitem"
          :aria-label="providers[o.provider] + ' ' + o.upstream_id"
        >
          <div class="identity">
            <div>
              <b>{{ providers[o.provider] }}</b> <span>{{ source(o) }}</span>
              <em v-if="state[o.status]">{{ state[o.status] }}</em>
            </div>
            <small :title="o.name + ' · ' + stamp(o.observed_at)">{{ o.upstream_id }}</small>
          </div>
          <div class="raw" data-label="采购单价">
            <span>{{ q.raw || '—' }}</span>
            <small v-if="q.basis">{{ q.basis }}</small>
          </div>
          <div class="value" data-label="单次成本">{{ q.cost == null ? '—' : cash(q.cost) }}</div>
          <template v-if="q.profit != null">
            <b
              class="value"
              :class="{ positive: q.profit > 0n, negative: q.profit < 0n }"
              data-label="单次毛利"
              >{{ cash(q.profit) }}</b
            >
            <span
              class="value"
              :class="{ positive: q.profit > 0n, negative: q.profit < 0n }"
              data-label="毛利率"
              :title="q.margin ? undefined : '售价为零，无法计算毛利率'"
              >{{ q.margin || '—' }}</span
            >
          </template>
          <small v-else class="reason">{{ q.reason || '—' }}</small>
        </div>
      </div>
    </template>
    <details v-if="excluded.length">
      <summary>其他 {{ excluded.length }} 个型号不适用当前规格</summary>
      <div
        v-for="{ offer: o, quote: q } in excluded"
        :key="[o.provider, o.account_id, o.upstream_id].join(':')"
        class="split omitted"
      >
        <span>{{ providers[o.provider] }} · {{ o.account_name || '公示' }} · {{ o.upstream_id }}</span>
        <span>{{ q.reason }}</span>
      </div>
    </details>
    <small class="foot"
      >按单次成功生成估算，毛利 = 售价 − 采购成本，毛利率 = 毛利 ÷ 售价。未计入存储、带宽等费用。{{
        video ? '多段参考视频按各段向上取整后相加。' : ''
      }}公示价仅供参考。</small
    >
  </section>
</template>

<style scoped>
.comparison {
  container-type: inline-size;
  align-self: start;
  --p: 18px;
}
.stack {
  padding: var(--p) var(--p) 12px;
  gap: 14px;
}
.refresh,
.meta,
.scenario {
  color: var(--muted);
  font-size: 13px;
}
.refresh {
  color: var(--blue);
  gap: 5px;
}
.refresh svg {
  width: 14px;
}
.scenario,
.scenario label,
.revenue,
.tabs {
  display: flex;
  align-items: center;
  gap: 6px;
}
.scenario {
  flex-wrap: wrap;
  gap: 10px 14px;
}
select,
input {
  height: 32px;
  border: 1px solid #dbe3f3;
  color: var(--ink);
  background: white;
  border-radius: 7px;
  padding: 0 6px;
}
input {
  width: 46px;
  text-align: center;
}
.revenue {
  margin-left: auto;
}
.revenue strong {
  font-size: 17px;
  color: var(--blue);
}
.tabs {
  gap: 2px;
}
.tabs button {
  padding: 5px 9px;
  border-radius: 6px;
}
.tabs button[aria-pressed='true'] {
  background: var(--soft);
  color: var(--blue);
  font-weight: 600;
}
.line {
  display: grid;
  grid-template-columns: minmax(0, 1.55fr) minmax(0, 1.08fr) minmax(0, 0.84fr) minmax(0, 0.84fr) minmax(
      0,
      0.77fr
    );
  gap: 10px;
  align-items: center;
  padding: 13px var(--p);
  font-size: 13px;
  text-align: right;
}
.line > :nth-child(-n + 2) {
  text-align: left;
}
.heading {
  background: #f6f8fc;
  padding-block: 10px;
  color: var(--muted);
  font-size: 12px;
}
.offer {
  border-bottom: 1px solid var(--line);
  overflow-wrap: anywhere;
}
.offer:hover {
  background: #fafbff;
}
.identity div {
  display: flex;
  align-items: center;
  gap: 3px 6px;
  flex-wrap: wrap;
}
.identity span,
em,
.offer small,
.foot,
details {
  font-size: 12px;
  color: var(--muted);
  font-style: normal;
}
.identity em {
  color: var(--orange);
}
.raw small,
.identity small {
  margin-top: 3px;
}
.identity small {
  font-family: ui-monospace, monospace;
  line-height: 1.35;
}
.positive {
  color: var(--green);
}
.negative {
  color: var(--red);
}
.reason {
  grid-column: 4/6;
}
.message {
  padding: 32px 12px;
  color: var(--muted);
  text-align: center;
}
.foot,
details {
  padding: 14px var(--p);
  line-height: 1.7;
}
summary {
  cursor: pointer;
}
details {
  border-bottom: 1px solid var(--line);
}
.omitted {
  margin-top: 8px;
  overflow-wrap: anywhere;
}
@container (max-width:570px) {
  .line {
    grid-template-columns: minmax(0, 1.35fr) minmax(0, 1fr) minmax(0, 0.78fr) minmax(0, 1fr);
    gap: 6px;
  }
  .heading span:nth-child(4)::after {
    content: ' / 毛利率';
  }
  .heading span:last-child {
    display: none;
  }
  .offer > :nth-child(-n + 3) {
    grid-row: 1/3;
  }
  .offer > :nth-child(5) {
    font-size: 12px;
    grid-column: 4;
  }
  .reason {
    grid-column: 4;
    grid-row: 1/3;
  }
}
@container (max-width:435px) {
  .heading {
    display: none;
  }
  .line {
    grid-template-columns: 1fr 1fr;
    align-items: start;
    gap: 10px;
  }
  .offer > :nth-child(n) {
    grid-row: auto;
    grid-column: auto;
    text-align: left;
  }
  .offer .identity {
    grid-column: 1/-1;
  }
  .identity small {
    font-size: 11px;
  }
  .offer .reason {
    grid-column: 1/-1;
  }
  [data-label]:before {
    content: attr(data-label);
    display: block;
    color: var(--muted);
    font-weight: 400;
    font-size: 12px;
    margin-bottom: 3px;
  }
  .scenario {
    gap: 8px;
  }
  .scenario .revenue {
    margin-left: 0;
  }
}
</style>
