<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import { useRoute } from 'vue-router'
import { RefreshCw } from '@lucide/vue'
import { pokooAvailability } from './control'
import { clock, visibleModels, type Availability } from './pokoo'
import type { Overview } from './domain'
import Models from './Models.vue'

defineProps<{ info: Overview }>()
const route = useRoute()
const pokoo = computed(() => route.query.source === 'pokoo')
const feed = shallowRef<Availability>()
const busy = ref(false)
const error = ref('')
let sequence = 0
let timer: number

async function load() {
  if (!pokoo.value || busy.value) return
  const version = ++sequence
  busy.value = true
  try {
    const next = await pokooAvailability()
    if (version !== sequence) return
    if (!Array.isArray(next.items) || !['snapshot', 'public'].includes(next.source)) {
      throw new Error('可用率数据格式异常')
    }
    feed.value = { ...next, items: visibleModels(next.items) }
    error.value = ''
  } catch (e) {
    if (version === sequence) error.value = e instanceof Error ? e.message : '读取失败'
  } finally {
    if (version === sequence) busy.value = false
  }
}

watch(
  pokoo,
  (enabled) => {
    sequence++
    busy.value = false
    error.value = ''
    feed.value = undefined
    if (enabled) load()
  },
  { immediate: true },
)

onMounted(() => {
  timer = window.setInterval(() => {
    if (!document.hidden && feed.value?.source === 'public') load()
  }, 30000)
})
onUnmounted(() => {
  sequence++
  clearInterval(timer)
})
</script>

<template>
  <div class="provider-bar split">
    <nav class="provider-tabs" aria-label="模型数据来源">
      <RouterLink
        :to="pokoo ? '/models' : { path: '/models', query: route.query }"
        data-source="starcreate"
        :class="{ current: !pokoo }"
        >星创 AI</RouterLink
      >
      <RouterLink
        :to="!pokoo ? '/models?source=pokoo' : { path: '/models', query: route.query }"
        data-source="pokoo"
        :class="{ current: pokoo }"
        >Pokoo · KOKO</RouterLink
      >
    </nav>
    <div class="source-note" v-if="pokoo">
      <small v-if="feed">
        {{ feed.source === 'public' ? '公开数据' : '公开快照' }} · {{ clock(feed.updatedAt, true) }}
      </small>
      <button :disabled="busy" aria-label="重新读取 Pokoo 数据" @click="load">
        <RefreshCw :class="{ spin: busy }" />重新读取
      </button>
    </div>
    <small v-else>{{ info.channel.code }} · Relay 任务统计</small>
  </div>
  <template v-if="pokoo">
    <div class="error-bar" v-if="error" role="alert">
      {{ feed ? '已保留上次数据' : '无法读取 Pokoo 可用率' }} · {{ error }}
      <button @click="load">重试</button>
    </div>
    <div v-if="busy && !feed" role="status" class="blank">正在读取 Pokoo 模型…</div>
    <template v-if="feed">
      <small class="pokoo-context"
        >上游公开状态仅供参考，不参与调度。公示价与 Key
        的实际采购价可能不同。核准标记仅适用于本地模拟。</small
      >
      <Models :info="info" :pokoo="feed" key="pokoo" />
    </template>
  </template>
  <Models v-else :info="info" key="starcreate" />
</template>

<style scoped>
.provider-bar {
  padding-bottom: 16px;
  gap: 10px;
}
.provider-tabs,
.source-note {
  display: flex;
  align-items: center;
  gap: 16px;
}
.provider-tabs {
  gap: 5px;
}
.provider-tabs a {
  padding: 7px 15px;
  color: var(--muted);
  border: 1px solid transparent;
  border-radius: 9px;
  font-weight: 550;
}
.provider-tabs a.current {
  color: var(--ink);
  background: var(--soft);
  border-color: #44495f;
}
.source-note button {
  font-size: 13px;
}
.pokoo-context {
  margin: -3px 0 16px;
  line-height: 1.7;
}
@media (max-width: 680px) {
  .source-note {
    width: 100%;
    justify-content: space-between;
    gap: 8px;
  }
  .provider-bar small {
    font-size: 12px;
  }
}
</style>
