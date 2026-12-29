<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { Check } from '@lucide/vue'
import { request } from './control'
import { validFactor, type Conversion } from './procurement'

const emit = defineEmits<{ change: [Conversion] }>()
const persisted = ref<Conversion>()
const fields = ref({ bean: '', point: '' })
const error = ref('')
const busy = ref(false)
const saved = ref(false)
const dirty = computed(
  () =>
    !!persisted.value &&
    (fields.value.bean !== persisted.value.bean || fields.value.point !== persisted.value.point),
)
const factors = computed(() => ({
  version: persisted.value?.version ?? 0,
  bean: normalize(fields.value.bean),
  point: normalize(fields.value.point),
}))
const valid = computed(() => validFactor(factors.value.bean) && validFactor(factors.value.point))
function normalize(value: string) {
  return value.trim().replace(/^\./, '0.')
}
watch(factors, (value) => {
  emit('change', value)
  if (dirty.value) saved.value = false
})
async function sync(save = false) {
  if (busy.value || (save && (!dirty.value || !valid.value))) return
  if (!save && dirty.value && !window.confirm('重新读取将放弃未保存的换算率，确定继续吗？')) return
  busy.value = true
  error.value = ''
  try {
    const result = await request<Conversion>('pricing/conversions', save, save ? factors.value : undefined)
    if (
      typeof result.bean !== 'string' ||
      typeof result.point !== 'string' ||
      !Number.isSafeInteger(result.version)
    )
      throw new Error('换算数据格式异常')
    persisted.value = result
    fields.value = { bean: result.bean, point: result.point }
    saved.value = save
    if (save) {
      try {
        localStorage.setItem('relay.ops.fx.version', String(result.version))
      } catch {
        /* Restricted storage does not prevent saving. */
      }
    }
  } catch (e) {
    error.value = e instanceof Error ? e.message : '操作失败，请重新读取换算率。'
  } finally {
    busy.value = false
  }
}
function beforeUnload(e: BeforeUnloadEvent) {
  if (dirty.value) {
    e.preventDefault()
    e.returnValue = true
  }
}
function updated(event: StorageEvent) {
  if (event.key !== 'relay.ops.fx.version' || busy.value) return
  if (dirty.value) error.value = '换算率已在另一页面更新，当前试算仍使用你的输入。'
  else void sync()
}
onMounted(() => {
  sync()
  window.addEventListener('storage', updated)
  window.addEventListener('beforeunload', beforeUnload)
})
onUnmounted(() => {
  window.removeEventListener('beforeunload', beforeUnload)
  window.removeEventListener('storage', updated)
})
onBeforeRouteLeave(() => !dirty.value || (!busy.value && window.confirm('换算率尚未保存，确定离开吗？')))
</script>
<template>
  <section class="conversion" aria-label="采购换算">
    <div class="factors">
      <b>每 1 元</b>
      <label
        >星创<input
          v-model="fields.bean"
          aria-label="每元星创豆数"
          inputmode="decimal"
          placeholder="未设置"
          :aria-invalid="!validFactor(factors.bean)"
          :disabled="busy || !persisted"
        />豆</label
      >
      <label
        >Pokoo<input
          v-model="fields.point"
          aria-label="每元 Pokoo 积分"
          inputmode="decimal"
          placeholder="未设置"
          :aria-invalid="!validFactor(factors.point)"
          :disabled="busy || !persisted"
        />积分</label
      >
      <button type="button" :disabled="!dirty || busy || !valid" @click="sync(true)">
        <Check v-if="saved && !dirty" />{{
          busy ? '处理中' : saved && !dirty ? '已保存换算率' : '保存换算率'
        }}
      </button>
    </div>
    <small v-if="error" role="alert">{{ error }} <button @click="sync()">重新读取</button></small>
    <small v-else-if="!valid" role="alert">请填写正数，最多 9 位整数、6 位小数，留空可取消换算。</small>
    <small v-else-if="dirty" class="pending">正在使用未保存的换算率试算，保存后适用于所有模型。</small>
    <small v-else>优先使用渠道人民币报价或账号换算率。缺少时按上方设置折算，仅用于试算。</small>
  </section>
</template>
<style scoped>
.conversion {
  display: grid;
  gap: 8px;
  background: var(--bg);
  border-radius: 10px;
  padding: 12px 14px;
}
.factors,
label {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
}
.factors {
  flex-wrap: wrap;
  column-gap: 14px;
}
.factors b {
  font-weight: 600;
}
label,
small {
  color: var(--muted);
}
input {
  border: 1px solid #d9e2f1;
  border-radius: 7px;
  color: var(--ink);
  height: 31px;
  text-align: center;
  min-width: 0;
  width: 74px;
  padding: 0 4px;
  background: white;
}
input[aria-invalid='true'] {
  border-color: var(--red);
}
button {
  color: var(--blue);
  font-weight: 500;
  gap: 4px;
}
.factors button {
  margin-left: auto;
}
small {
  font-size: 12px;
}
small[role='alert'] {
  color: var(--red);
}
small button {
  display: inline;
}
.pending {
  color: var(--orange);
}
@container (max-width: 485px) {
  .factors {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 10px;
  }
  .factors b {
    grid-column: 1;
  }
  .factors button {
    grid-column: 2;
    grid-row: 1;
  }
  label {
    gap: 4px;
  }
  input {
    flex: 1;
    width: 56px;
    min-width: 42px;
  }
}
</style>
