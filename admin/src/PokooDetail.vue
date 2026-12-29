<script setup lang="ts">
import { computed } from 'vue'
import { modelHealth, points, series, type Availability, type PokooModel } from './pokoo'
import { statuses } from './domain'

const props = defineProps<{ data: Availability; model: PokooModel }>()
const labels = { ...statuses, soldout: '售罄' }
const status = computed(() => (props.model ? modelHealth(props.model) : 'unknown'))
const spec = computed(() => props.model?.capabilities)
const durations = computed(() => {
  const c = spec.value
  if (c?.durations?.length) {
    const list = c.durations
    if (list.length > 3 && list.every((value, index) => value === list[0] + index)) {
      return list[0] + ' 至 ' + list.at(-1) + ' 秒'
    }
    return list.join(' / ') + ' 秒'
  }
  return c?.minDuration && c.maxDuration ? c.minDuration + ' 至 ' + c.maxDuration + ' 秒' : '未提供'
})
</script>
<template>
  <div class="pokoo-view">
    <small>{{ model.windowLabel || '统计周期未提供' }} · 每格 {{ data.bucketMinutes }} 分钟</small>
    <section>
      <h2>渠道信息</h2>
      <dl>
        <dt>系列</dt>
        <dd>{{ series(model) }}</dd>
        <template v-if="model.approved && model.platform"
          ><dt>平台 ID</dt>
          <dd>
            <RouterLink :to="{ path: '/quote', query: { platform: model.platform, model: model.id } }"
              >{{ model.platform }} · 对比成本</RouterLink
            >
          </dd></template
        >
        <dt>状态</dt>
        <dd>{{ labels[status] }}{{ model.soldOut && status !== 'soldout' ? ' · 售罄' : '' }}</dd>
        <dt v-if="model.isHighQueue || model.isPeakCongested || model.isBusy">排队情况</dt>
        <dd v-if="model.isHighQueue || model.isPeakCongested || model.isBusy">
          {{ model.isPeakCongested ? '高峰拥堵' : model.isHighQueue ? '排队较长' : '繁忙' }}
        </dd>
      </dl>
      <div v-if="model.maintenanceNote" class="notice disabled">{{ model.maintenanceNote }}</div>
    </section>

    <section>
      <h2>参考素材上限</h2>
      <div class="limits">
        <div
          v-for="(limit, label) in {
            参考图片: spec?.maxRefImages,
            参考视频: spec?.maxRefVideos,
            参考音频: spec?.maxRefAudios,
          }"
          :key="label"
        >
          <small>{{ label }}</small>{{ limit == null ? '未提供' : limit ? limit + ' 份' : '不支持' }}
        </div>
      </div>
      <small v-if="spec?.maxRefTotal != null">素材总量最多 {{ spec.maxRefTotal }} 份</small>
      <small v-if="spec?.promptLimit">提示词上限 {{ spec.promptLimit }} 字符</small>
    </section>
    <section>
      <h2>输出规格与公示价</h2>
      <dl>
        <dt>分辨率</dt>
        <dd>{{ spec?.resolutions?.join(' / ') || '未提供' }}</dd>
        <dt>画幅</dt>
        <dd>{{ spec?.ratios?.join(' / ') || '未提供' }}</dd>
        <dt>时长</dt>
        <dd>{{ durations }}</dd>
        <dt>公示价</dt>
        <dd>{{ points(model) }}</dd>
        <template v-for="(price, duration) in model.durationPrices" :key="duration">
          <dt>{{ duration }} 秒</dt>
          <dd>{{ price }} 积分</dd>
        </template>
      </dl>
    </section>
  </div>
</template>
