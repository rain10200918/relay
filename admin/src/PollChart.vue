<script setup lang="ts">
import { computed } from 'vue'
import type { Overview } from './domain'
const props = defineProps<{ code: string; limit: number; history: Overview['poll_history'] }>()
// Redis counts requests when sent. Only the event history measures receipts.
const samples = computed(() =>
  (props.history ?? [])
    .filter(({ at, count }) => Number.isFinite(at) && at > 0 && Number.isInteger(count) && count >= 0)
    .sort((a, b) => a.at - b.at),
)
const now = computed(() => samples.value.at(-1)?.at ?? 0)
const scale = computed(() =>
  Math.max(props.limit > 0 ? props.limit : 0, ...samples.value.map((row) => row.count)),
)
const lines = computed(() => {
  const result: string[][] = []
  for (const [i, row] of samples.value.entries()) {
    if (!i || row.at - samples.value[i - 1].at > 7500) result.push([])
    result
      .at(-1)!
      .push((1 - (now.value - row.at) / 900000) * 600 + ',' + (168 - (168 * row.count) / scale.value))
  }
  return result
})
function stamp(min: number) {
  return new Date(now.value - min * 60000).toLocaleTimeString('zh-CN', {
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  })
}
</script>
<template>
  <section class="panel pad poll-chart">
    <div class="split">
      <h2>{{ code }} 查单回执</h2>
      <small v-if="samples.length">截至 {{ stamp(0) }} · 近 15 分钟</small>
      <small v-if="samples.length"><i class="dot" /> 近 60 秒 {{ samples.at(-1)?.count }} 次</small>
    </div>
    <p v-if="!samples.length" class="blank">查单回执历史未采集</p>
    <div v-else-if="scale" class="plot">
      <div class="grid-line" v-for="n in 5" :key="n">
        <span>{{ (scale * (5 - n)) / 4 }}</span>
      </div>
      <svg viewBox="0 0 600 168" preserveAspectRatio="none" aria-label="查单次数折线图">
        <polyline
          v-for="(line, i) in lines"
          :key="i"
          :points="line.join(' ')"
          fill="none"
          stroke="currentColor"
          stroke-width="2.5"
          vector-effect="non-scaling-stroke"
        />
      </svg>
      <i
        v-for="p in samples"
        :key="p.at"
        :title="new Date(p.at).toLocaleTimeString() + ' · ' + p.count + ' 次'"
        :style="{
          top: (1 - p.count / scale) * 100 + '%',
          left: (1 - (now - p.at) / 900000) * 100 + '%',
        }"
      />
      <div>
        <span v-for="n in [15, 12, 9, 6, 3, 0]" :key="n">{{ stamp(n) }}</span>
      </div>
    </div>
    <small v-if="samples.length">每 5 秒统计此前 60 秒内的查单回执。上方额度按发起查单的时间计算。</small>
  </section>
</template>
<style scoped>
.poll-chart .dot {
  background: var(--blue);
  margin-right: 6px;
}
.plot {
  position: relative;
  margin: 34px 8px 40px 40px;
  height: 168px;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  font-size: 12px;
  color: var(--muted);
}
.grid-line {
  border-top: 1px solid var(--line);
  position: relative;
}
.grid-line:first-child {
  border-top: 1px dashed #f6a53d;
}
.grid-line span {
  position: absolute;
  right: calc(100% + 12px);
  top: -10px;
}
.plot svg {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  color: var(--blue);
  overflow: visible;
}
.plot i {
  position: absolute;
  transform: translate(-50%, -50%);
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: white;
  border: 2px solid var(--blue);
  opacity: 0;
}
.plot i:hover,
.plot i:last-of-type {
  opacity: 1;
}
.plot > div:last-child {
  position: absolute;
  bottom: -30px;
  width: 100%;
  display: flex;
  justify-content: space-between;
}
@media (max-width: 500px) {
  .plot > div:last-child span:nth-child(2),
  .plot > div:last-child span:nth-child(4) {
    display: none;
  }
}
</style>
