<script setup lang="ts">
import { computed } from 'vue'
import { percent, type PerformanceData } from './domain'
const props = defineProps<{ model: PerformanceData }>()
const n = computed(() => props.model.success + props.model.failed)
const outcomes = {
  available: '全部成功',
  flaky: '有成功也有失败',
  unavailable: '全部失败',
  unknown: '无完结订单',
  maintenance: '维护中',
}
</script>
<template>
  <div class="performance">
    <div v-if="n" class="metrics">
      <div>
        <small>完结订单</small><b>{{ n }}</b>
      </div>
      <div>
        <small>成功率</small><b>{{ percent(model.success, n) }}</b>
      </div>
      <div>
        <small>平均交付耗时</small
        ><b>{{
          model.success && Number.isFinite(model.avg_seconds) ? model.avg_seconds.toFixed(1) + ' 秒' : '—'
        }}</b>
      </div>
    </div>
    <div
      class="history"
      v-if="model.history?.length === 12"
      role="img"
      aria-label="近 120 分钟交付结果，每格 10 分钟，灰色表示没有完结订单"
    >
      <i
        v-for="(status, i) in model.history"
        :key="i"
        :class="status"
        :title="120 - i * 10 + ' 至 ' + (110 - i * 10) + ' 分钟前 · ' + outcomes[status]"
      />
    </div>
    <div class="axis">
      <span>近 120 分钟</span>
      <span v-if="n">{{ model.success }} 成功 · {{ model.failed }} 失败</span>
      <span v-else>{{ n === 0 ? '暂无完结订单' : '未采集交付数据' }}</span>
    </div>
  </div>
</template>
