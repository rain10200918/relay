<script setup lang="ts">
import { computed } from 'vue'
import { percent, statuses, type Model } from './domain'
const props = defineProps<{ model: Model }>()
const n = computed(() => props.model.success + props.model.failed)
const bars = computed(() =>
  Array.from({ length: 12 }, (_, i) => props.model.history?.at(i - 12) || 'unknown'),
)
</script>
<template>
  <div class="performance">
    <div class="metrics">
      <div>
        <small>成功率</small><b>{{ percent(model.success, n) }}</b>
      </div>
      <div>
        <small>失败率</small><b>{{ percent(model.failed, n) }}</b>
      </div>
      <div>
        <small>{{ model.media === 'image' ? '图片' : '视频' }}完成耗时</small
        ><b>{{ model.success ? model.avg_seconds.toFixed(1) + ' 秒' : '—' }}</b>
      </div>
      <slot />
    </div>
    <div class="history">
      <i
        v-for="(status, i) in bars"
        :key="i"
        :class="status"
        :title="120 - i * 10 + ' 至 ' + (110 - i * 10) + ' 分钟前 · ' + statuses[status]"
      />
    </div>
    <div class="axis"><span>120 分钟前</span><span>60 分钟前</span><span>现在</span></div>
  </div>
</template>
