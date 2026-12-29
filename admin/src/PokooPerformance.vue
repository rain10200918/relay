<script setup lang="ts">
import { computed } from 'vue'
import { clock, history, rate, seconds, type Availability, type PokooModel } from './pokoo'

const props = defineProps<{ data: Availability; model: PokooModel }>()
const bars = computed(() => history(props.data, props.model))
const sampled = computed(() => props.model.hasSample !== false)
</script>
<template>
  <div class="performance">
    <div class="metrics">
      <div>
        <small>成功率</small><b>{{ sampled ? rate(model.successRate) : '—' }}</b>
      </div>
      <div>
        <small>失败率</small><b>{{ sampled ? rate(model.failRate) : '—' }}</b>
      </div>
      <div>
        <small>平均耗时</small><b>{{ sampled ? seconds(model.avgDurationSec) : '—' }}</b>
      </div>
    </div>
    <div
      v-if="bars.length"
      class="history"
      :style="{ gridTemplateColumns: 'repeat(' + bars.length + ', minmax(0,1fr))' }"
    >
      <i v-for="(bucket, index) in bars" :key="index" :class="bucket.status" :title="bucket.title" />
    </div>
    <div class="axis">
      <span>{{ bars.length ? '公示窗口 ' + data.windowMinutes + ' 分钟' : '无分时数据' }}</span>
      <span>{{ model.windowLabel ? '指标 · ' + model.windowLabel : '' }}</span>
      <span>{{ clock(data.updatedAt) }}</span>
    </div>
  </div>
</template>
