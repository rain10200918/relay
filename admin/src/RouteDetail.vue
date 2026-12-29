<script setup lang="ts">
import { computed } from 'vue'
import { ArrowUpRight } from '@lucide/vue'
import {
  availability,
  availabilityLabels,
  gates,
  listedPrice,
  percent,
  type Contract,
  type Overview,
} from './domain'
import { error } from './control'
import Performance from './Performance.vue'
import RecentOrders from './RecentOrders.vue'
const props = defineProps<{ row: Contract; info: Overview; selected?: boolean; recent: boolean }>()
const state = computed(() => availability(props.row.enabled, !!error.value))
const channel = computed(() => (props.row.points ? props.info.pokoo_channel : props.info.channel))
const label = computed(() => {
  if (state.value === 'unknown') return availabilityLabels.unknown
  if (props.row.gate !== 'enabled') return gates[props.row.gate] || '待确认'
  if (channel.value?.enabled === false) return '渠道未启用'
  return availabilityLabels[state.value]
})
const durations = computed(() => {
  const m = props.row
  if (m.durations?.length) return m.durations.join(' / ') + ' 秒'
  return m.min_duration && m.max_duration ? m.min_duration + '–' + m.max_duration + ' 秒' : '未提供时长'
})
</script>
<template>
  <section class="route-detail" :class="{ highlight: selected }">
    <div class="split">
      <b>{{ row.supplier }} · {{ row.channel_code }}</b>
      <span class="badge" :class="state">{{ label }}</span>
    </div>
    <small>{{ row.model }}</small>
    <div class="split route-price">
      <span
        >{{ row.resolution === 'base' ? '默认规格' : row.resolution || '未提供规格'
        }}<template v-if="row.media === 'video'"> · {{ durations }}</template></span
      >
      <b>{{ listedPrice(row) }}</b>
    </div>
    <RecentOrders
      v-if="recent"
      :orders="
        info.orders.filter(
          (o) =>
            o.model === row.platform && o.channel_code === row.channel_code && o.upstream_model === row.model,
        )
      "
    />
    <small v-else-if="row.total">{{ row.total }} 单完结 · 成功率 {{ percent(row.success, row.total) }}</small>
    <small v-else>{{ row.total === 0 ? '近 120 分钟无完结订单' : '暂无交付数据' }}</small>
    <div class="split route-buttons">
      <details :open="selected">
        <summary>{{ !recent && row.total ? '规格与交付' : '规格与容量' }}</summary>
        <dl>
          <dt>画幅</dt>
          <dd>{{ row.aspect_ratios?.join(' / ') || '未提供' }}</dd>
          <dt>参考上限</dt>
          <dd>
            {{ row.max_images ?? '—' }} 图 · {{ row.max_videos ?? '—' }} 视频 ·
            {{ row.max_audios ?? '—' }} 音频
          </dd>
          <dt>渠道在途</dt>
          <dd v-if="channel && !error">
            {{
              'occupied' in channel
                ? channel.occupied + ' / ' + channel.max_active
                : channel.active + ' / ' + channel.capacity
            }}
          </dd>
          <dd v-else>—</dd>
        </dl>
        <Performance v-if="!recent && row.total" :model="row" />
      </details>
      <RouterLink
        v-if="row.platform && row.gate === 'enabled'"
        :to="{
          path: '/quote',
          query: { platform: row.platform, model: row.model, channel: row.channel_code },
        }"
        >价格试算 <ArrowUpRight
      /></RouterLink>
    </div>
  </section>
</template>
