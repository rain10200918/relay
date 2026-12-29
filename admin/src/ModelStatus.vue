<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, shallowRef, watch } from 'vue'
import { useRoute } from 'vue-router'
import { ArrowLeft, BookOpen, Library, RefreshCw } from '@lucide/vue'
import { pokooAvailability, refreshed, error as overviewError } from './control'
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
  <div class="stack models">
    <div class="page-title">
      <h1>模型状态</h1>
      <small v-if="!pokoo">{{ overviewError ? '上次成功读取' : '更新于' }} {{ refreshed }}</small>
      <RouterLink v-if="pokoo" data-source="platform" class="btn" to="/models">
        <ArrowLeft />平台模型
      </RouterLink>
      <RouterLink v-else data-source="pokoo" class="btn" to="/models?source=pokoo">
        <BookOpen />Pokoo 公示
      </RouterLink>
      <RouterLink to="/catalog" class="btn"><Library />目录与价格</RouterLink>
    </div>
    <template v-if="pokoo">
      <div class="source-note split panel">
        <div>
          <b>{{ feed?.source === 'snapshot' ? 'Pokoo 历史快照' : 'Pokoo 上游公示' }}</b>
          <span v-if="feed"> · {{ clock(feed.updatedAt, true) }}</span>
          <small>公示状态和价格仅供参考。平台接单状态、实际交付和采购报价请查看平台模型。</small>
        </div>
        <button class="btn" :disabled="busy" aria-label="重新读取 Pokoo 数据" @click="load">
          <RefreshCw :class="{ spin: busy }" />重新读取
        </button>
      </div>
      <div class="error-bar" v-if="error" role="alert">
        {{ feed ? '已保留上次公示' : '无法读取 Pokoo 公示' }} · {{ error }}
        <button @click="load">重试</button>
      </div>
      <div v-if="busy && !feed" role="status" class="blank">正在读取 Pokoo 模型…</div>
      <Models v-if="feed" :info="info" :pokoo="feed" key="public" />
    </template>
    <Models v-else :info="info" key="platform" />
  </div>
</template>
