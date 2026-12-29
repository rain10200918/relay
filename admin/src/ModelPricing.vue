<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { Check, X } from '@lucide/vue'
import PurchaseComparison from './PurchaseComparison.vue'
import Mark from './Mark.vue'
import { request } from './control'
import {
  effectiveRate,
  pricingRows,
  readRate,
  serializeRates,
  units,
  yuan,
  type AdminModel,
  type PriceRow,
  type Rate,
} from './modelPricing'

defineOptions({ inheritAttrs: false })
const props = defineProps<{ refreshId?: number }>()
const models = ref<AdminModel[]>([])
const selected = ref<AdminModel>()
const rows = ref<PriceRow[]>([])
const resolution = ref('')
const seconds = ref('10')
const loading = ref(false)
const saving = ref(false)
const saved = ref(false)
const error = ref('')
const busy = computed(() => loading.value || saving.value)
const rates = computed(() => serializeRates(rows.value))
const dirty = computed(
  () =>
    selected.value &&
    JSON.stringify(rates.value) !== JSON.stringify(serializeRates(pricingRows(selected.value))),
)
const previewRows = computed(() => (rows.value.length > 1 ? rows.value.slice(1) : rows.value))
const preview = computed(() => {
  const row = previewRows.value.find((r) => r.resolution === resolution.value)
  return row && effectiveRate(rows.value, row)
})
const refreshing = ref(false)
const failed = ref(false)
let tick: number
let epoch = 0
let fetched = 0
// Refresh procurement observations without changing a draft or its original sale revision.
async function refreshOffers() {
  if (document.hidden || busy.value || refreshing.value || !selected.value) return
  const token = epoch
  refreshing.value = true
  if (Date.now() - fetched > 75000) failed.value = true
  try {
    const response = await request<{ models: AdminModel[] }>('pricing')
    if (token !== epoch) return
    for (const model of models.value) {
      const next = response.models.find((m) => m.id === model.id)
      model.offers = next?.offers ?? []
      model.customer_resolutions = next?.customer_resolutions
      // A channel can add a resolution between two refreshes. Keep any draft
      // rows and include the new options even after an initial feed outage.
      for (const choice of next?.resolutions ?? []) {
        if (model.resolutions.some((r) => r.toLowerCase() === choice.toLowerCase())) continue
        model.resolutions.push(choice)
        if (
          model === selected.value &&
          !rows.value.some((r) => r.resolution.toLowerCase() === choice.toLowerCase())
        ) {
          rows.value.push({ resolution: choice, billing: rows.value[0].billing, price: '' })
        }
      }
      if (model === selected.value && resolution.value === '*' && model.resolutions.length) {
        resolution.value = model.resolutions[0]
      }
    }
    fetched = Date.now()
    failed.value = false
  } catch {
    if (token === epoch) failed.value = true
  } finally {
    refreshing.value = false
  }
}
function choose(row: PriceRow) {
  if (row.resolution !== '*') resolution.value = row.resolution
  else if (preview.value && preview.value.resolution !== '*') {
    const fallback = previewRows.value.find((r) => !r.price.trim())
    if (fallback) resolution.value = fallback.resolution
  }
}
const videoModes = ['per_video', 'per_second'] as const

function label(row: PriceRow) {
  return row.resolution === '*' ? '通用价' : row.resolution
}
function describe(rate: Rate | null | undefined) {
  if (rate === null) return '输入有误'
  if (!rate) return '未定价'
  return '¥' + yuan(rate.unit_mu) + ' / ' + units[rate.billing]
}
function coverage(model: AdminModel) {
  if (!model.rates?.length) return '未定价'
  if (model.rates.some((r) => r.resolution === '*')) return '已定价'
  const configured = new Set(model.rates.map((r) => r.resolution.toLowerCase()))
  return model.resolutions?.length && model.resolutions.every((r) => configured.has(r.toLowerCase()))
    ? '已定价'
    : '部分定价'
}
function confirmLeave() {
  return !saving.value && (!dirty.value || window.confirm('当前模型有未保存的售价，确定放弃修改吗？'))
}
function beforeUnload(event: BeforeUnloadEvent) {
  if (!dirty.value) return
  event.preventDefault()
  event.returnValue = true
}
function reset(model?: AdminModel) {
  selected.value = model
  rows.value = model ? pricingRows(model) : []
  const current = model?.customer_resolutions?.[0]?.toLowerCase()
  resolution.value =
    previewRows.value.find((r) => r.resolution.toLowerCase() === current)?.resolution ??
    previewRows.value[0]?.resolution ??
    ''
  error.value = ''
  saved.value = false
}
function select(model: AdminModel) {
  if (model.id !== selected.value?.id && confirmLeave()) reset(model)
}
async function load() {
  if (busy.value || !confirmLeave()) return
  ++epoch
  loading.value = true
  try {
    const response = await request<{ models: AdminModel[] }>('pricing')
    if (!Array.isArray(response.models)) throw new Error('模型售价数据格式异常')
    fetched = Date.now()
    failed.value = false
    models.value = response.models
    reset(models.value.find((m) => m.id === selected.value?.id) ?? models.value[0])
  } catch (e) {
    failed.value = true
    error.value = e instanceof Error ? e.message : '读取售价失败'
  } finally {
    loading.value = false
  }
}
function setBilling(row: PriceRow, billing: Rate['billing']) {
  choose(row)
  row.billing = billing
  if (row.resolution === '*') {
    for (const other of rows.value) if (!other.price.trim()) other.billing = billing
  }
}
function setPrice(row: PriceRow, price: string) {
  choose(row)
  row.price = price
  if (!price.trim() && row.resolution !== '*') row.billing = rows.value[0].billing
}
async function save() {
  const model = selected.value
  if (!model || !rates.value || !dirty.value || busy.value) return
  error.value = ''
  saving.value = true
  try {
    const response = await request<AdminModel>('pricing', true, {
      model: model.id,
      version: model.version,
      rates: rates.value,
    })
    if (response.id !== model.id) throw new Error('保存结果异常，请重新加载核对')
    // Saving only touches local rates. Keep observed resolutions until the next catalog refresh.
    response.offers = model.offers
    response.resolutions = model.resolutions
    response.customer_resolutions = model.customer_resolutions
    models.value = models.value.map((m) => (m.id === model.id ? response : m))
    const previous = resolution.value
    reset(response)
    if (previewRows.value.some((r) => r.resolution === previous)) resolution.value = previous
    saved.value = true
    try {
      localStorage.setItem('relay.sale.updated', String(Date.now()))
    } catch {
      // Storage may be disabled. The customer console also refreshes periodically.
    }
  } catch (e) {
    const reason = e instanceof Error ? e.message : '保存失败，请重新加载核对'
    error.value = reason.includes('409') ? '此模型的售价已被修改，请重新加载后再编辑。' : reason
  } finally {
    saving.value = false
  }
}
watch(dirty, (changed) => {
  if (changed) saved.value = false
})
watch(() => props.refreshId, load)
onBeforeRouteLeave(confirmLeave)
onMounted(() => {
  tick = window.setInterval(refreshOffers, 30000)
  document.addEventListener('visibilitychange', refreshOffers)
  window.addEventListener('beforeunload', beforeUnload)
  load()
})
onUnmounted(() => {
  ++epoch
  window.clearInterval(tick)
  document.removeEventListener('visibilitychange', refreshOffers)
  window.removeEventListener('beforeunload', beforeUnload)
})
</script>

<template>
  <div class="stack pricing">
    <div class="page-title">
      <h1>模型定价</h1>
      <small>修改售价即可试算毛利，保存后用户端仅展示售价。</small>
    </div>
    <div v-if="error" class="error-bar split" role="alert">
      <span>{{ error }}</span><button :disabled="busy" @click="load">重新加载</button>
    </div>
    <template v-if="selected">
      <section class="panel choices" aria-label="平台模型">
        <div class="picker">
          <button
            v-for="m in models"
            :key="m.id"
            :aria-pressed="selected.id === m.id"
            :disabled="busy"
            @click="select(m)"
          >
            <Mark :name="m.name" :media="m.media" />
            <span
              >{{ m.name
              }}<small>{{ m.media === 'image' ? '图片' : '视频' }} · {{ coverage(m) }}</small></span
            >
          </button>
        </div>
      </section>
      <div class="editor">
        <section class="panel pad stack sale" :key="selected.id">
          <div class="split">
            <div>
              <h2>{{ selected.name }} 售价</h2>
              <small>{{ selected.id }}</small>
            </div>
            <small v-if="selected.updated_at"
              >更新于 {{ new Date(selected.updated_at).toLocaleString('zh-CN', { hour12: false }) }}</small
            >
          </div>
          <small>用户当前可选 · {{ selected.customer_resolutions?.join(' / ') || '暂无可展示规格' }}</small>
          <div class="table">
            <div class="fields headings">
              <span>分辨率</span><span>计费方式</span><span>单价（元）</span
              ><span>{{ dirty ? '保存后生效' : '生效价' }}</span>
            </div>
            <div
              v-for="row in rows"
              class="fields"
              :class="{ active: row.resolution === resolution }"
              :key="row.resolution"
            >
              <strong v-if="row.resolution === '*'">{{ label(row) }}</strong><button
                v-else
                class="choose"
                :aria-pressed="row.resolution === resolution"
                :title="'对比 ' + label(row) + ' 的渠道报价'"
                @click="choose(row)"
              >
                {{ label(row) }}
              </button>
              <div
                v-if="selected.media === 'video'"
                class="modes"
                role="group"
                :aria-label="label(row) + '计费方式'"
              >
                <button
                  v-for="mode in videoModes"
                  :key="mode"
                  :disabled="busy"
                  :aria-pressed="row.billing === mode"
                  @click="setBilling(row, mode)"
                >
                  按{{ units[mode] }}
                </button>
              </div>
              <span v-else>按张</span>
              <div class="amount" :class="{ invalid: readRate(row) === null }">
                ¥
                <input
                  :value="row.price"
                  @focus="choose(row)"
                  @input="setPrice(row, ($event.target as HTMLInputElement).value)"
                  inputmode="decimal"
                  autocomplete="off"
                  :aria-label="label(row) + '单价（元）'"
                  :aria-invalid="readRate(row) === null"
                  :placeholder="row.resolution === '*' || !readRate(rows[0]) ? '未设置' : '沿用通用价'"
                  :disabled="busy"
                />
                <button
                  v-if="row.price"
                  :aria-label="'清除' + label(row)"
                  :disabled="busy"
                  @click="setPrice(row, '')"
                >
                  <X />
                </button>
              </div>
              <div class="effective" :class="{ muted: !effectiveRate(rows, row) }">
                {{ describe(effectiveRate(rows, row)) }}
              </div>
            </div>
          </div>
          <small v-if="!rates" class="invalid-text" role="alert"
            >单价需在 0 至 1,000,000 元之间，最多保留 6 位小数。</small
          >
          <small v-else
            >分辨率单价留空时沿用通用价，两者都留空则显示“未定价”。输入 0 表示免费，最多保留 6 位小数。</small
          >
          <div class="actions">
            <span role="status" :class="{ changed: dirty, saved }">
              <Check v-if="saved" />{{
                saving
                  ? '正在保存…'
                  : loading
                    ? '正在刷新…'
                    : dirty
                      ? '有未保存的修改'
                      : saved
                        ? '已保存'
                        : ''
              }}
            </span>
            <button class="btn" :disabled="busy || !dirty" @click="reset(selected)">撤销更改</button>
            <button class="btn primary" :disabled="busy || !dirty || !rates" @click="save">保存售价</button>
          </div>
        </section>
        <PurchaseComparison
          v-model:resolution="resolution"
          v-model:seconds="seconds"
          :model="selected"
          :choices="previewRows.map((r) => r.resolution)"
          :sale="preview"
          :refreshing="refreshing"
          :failure="failed"
          @refresh="refreshOffers"
        />
      </div>
    </template>
    <div v-else-if="!error" class="panel blank" role="status">
      {{ loading ? '正在读取模型售价…' : '暂无可定价的平台模型' }}
    </div>
  </div>
</template>

<style scoped>
.pricing {
  container-type: inline-size;
  gap: 16px;
}
.editor {
  display: grid;
  grid-template-columns: minmax(397px, 42fr) minmax(0, 58fr);
  align-items: start;
  gap: 16px;
}
.choices {
  padding: 6px;
}
.picker {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 6px;
}
.sale {
  padding: 18px;
  gap: 14px;
  position: sticky;
  top: 78px;
}
.sale small {
  font-size: 12px;
  line-height: 1.65;
}
.picker button {
  padding: 12px;
  color: var(--ink);
  text-align: left;
  gap: 12px;
  border-radius: 10px;
  white-space: normal;
  overflow-wrap: anywhere;
  font-weight: 600;
}
.picker small {
  margin-top: 2px;
  font-size: 12px;
}
.picker button:hover {
  background: var(--bg);
}
.picker button[aria-pressed='true'] {
  background: var(--soft);
  color: var(--blue);
}
.picker :deep(.mark) {
  flex: none;
  display: grid;
  place-items: center;
  width: 36px;
  height: 36px;
  background: white;
  border: 1px solid var(--line);
  border-radius: 10px;
}
.picker :deep(.mark img) {
  width: 24px;
  height: 24px;
}
.fields {
  display: grid;
  align-items: center;
  grid-template-columns: minmax(52px, 0.65fr) minmax(88px, 1fr) minmax(98px, 1.35fr) minmax(80px, 1.1fr);
  font-size: 13px;
  gap: 8px;
  padding: 11px 0;
  border-bottom: 1px solid var(--line);
}
.fields > :last-child {
  text-align: right;
}
.choose {
  font-weight: 600;
}
.active .choose,
.choose:hover {
  color: var(--blue);
}
.active .amount {
  border-color: #9bb0ff;
}
.fields strong,
.effective {
  overflow-wrap: anywhere;
}
.headings,
.muted,
.actions span {
  font-size: 13px;
  color: var(--muted);
}
.headings {
  padding: 6px 0 12px;
}
.modes {
  display: flex;
  background: var(--bg);
  border-radius: 8px;
  padding: 3px;
}
.modes button {
  flex: 1;
  height: 30px;
  font-size: 13px;
  color: var(--muted);
  border-radius: 6px;
  justify-content: center;
}
.modes button[aria-pressed='true'] {
  color: var(--blue);
  font-weight: 600;
  background: white;
  box-shadow: 0 1px 4px #17243f1c;
}
.amount {
  display: flex;
  align-items: center;
  background: white;
  border: 1px solid var(--line);
  border-radius: 8px;
  padding: 0 10px;
  height: 36px;
}
.amount {
  gap: 6px;
  color: var(--muted);
}
.amount input {
  min-width: 0;
  flex: 1;
  color: var(--ink);
  border: 0;
  outline: none;
  padding: 0;
}
.amount input::placeholder {
  font-size: 13px;
  color: #8795af;
}
.amount button {
  color: var(--muted);
}
.amount:focus-within {
  border-color: var(--blue);
}
.amount.invalid {
  border-color: var(--red);
}
.invalid-text {
  color: var(--red);
}
.actions,
.actions span {
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}
.actions {
  justify-content: flex-end;
}
.actions span {
  margin-right: auto;
  gap: 4px;
}
.actions .changed {
  color: var(--orange);
}
.actions .saved {
  color: var(--green);
}

@media (max-height: 795px) {
  .sale {
    position: static;
  }
}
@container (max-width:865px) {
  .editor {
    grid-template-columns: minmax(0, 1fr);
  }
  .sale {
    position: static;
  }
  .picker {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .picker button {
    padding: 8px;
    font-size: 13px;
    gap: 8px;
  }
}
@container (max-width:415px) {
  .fields {
    grid-template-columns: minmax(50px, 0.7fr) minmax(78px, 1fr) minmax(93px, 1.5fr);
    gap: 4px 6px;
  }
  .headings span:last-child {
    display: none;
  }
  .effective {
    grid-column: 2/-1;
    font-size: 12px;
  }
  .effective:before {
    content: '生效价 · ';
    color: var(--muted);
  }
  .sale {
    padding: 14px;
  }
  .picker :deep(.mark) {
    width: 26px;
    height: 26px;
  }
  .picker :deep(.mark img) {
    width: 20px;
    height: 20px;
  }
  .actions span:not(:empty) {
    flex-basis: 100%;
  }
}
</style>
