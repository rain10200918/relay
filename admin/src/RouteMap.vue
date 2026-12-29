<script setup lang="ts">
import { computed } from 'vue'
import { ArrowUpRight } from '@lucide/vue'
import { contracts, dispatchPolicy, type Overview } from './domain'

const props = defineProps<{ info: Overview }>()
const policy = computed(() => dispatchPolicy(props.info.dispatch_policy))
const groups = computed(() => {
  const catalog = contracts(props.info).filter((m) => m.platform && m.media === 'video')
  return [...new Set(catalog.map((m) => m.platform))].map((platform) => {
    const items = catalog.filter((m) => m.platform === platform)
    const orders = props.info.orders.filter((o) => o.model === platform && !!o.channel_code)
    return {
      platform,
      items,
      volume: [...new Set(items.map((m) => m.channel_code))].map((code) => ({
        code,
        count: orders.filter((o) => o.channel_code === code).length,
      })),
    }
  })
})
</script>

<template>
  <section v-if="info.pokoo_models?.length" class="panel route-map">
    <div class="section-head">
      <h2>视频模型调度</h2>
      <span class="badge processing">{{ policy.name }}</span>
      <small>{{ policy.description }}</small>
      <RouterLink to="/catalog">渠道目录 <ArrowUpRight /></RouterLink>
    </div>
    <div class="scroll">
      <table>
        <thead>
          <tr>
            <th>平台模型 ID</th>
            <th>{{ info.channel.name || info.channel.code }} 上游模型</th>
            <th>{{ info.pokoo_channel?.supplier || 'Pokoo' }} 上游模型</th>
            <th>最近派发</th>
            <th>操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="group in groups" :key="group.platform">
            <td>
              <b>{{ group.platform }}</b>
            </td>
            <td v-for="points in [false, true]" :key="String(points)">
              <RouterLink
                v-for="m in group.items.filter((r) => r.points === points)"
                :key="m.model"
                :to="'/models/' + encodeURIComponent(m.model)"
              >
                <i class="dot" :class="{ warn: !m.enabled }" :title="m.enabled ? '已启用' : '未启用'" />{{
                  m.model
                }}
              </RouterLink>
              <template v-if="!group.items.some((r) => r.points === points)">—</template>
            </td>
            <td>
              <small v-for="v in group.volume" :key="v.code">{{
                v.code ? v.code + ' · ' + v.count + ' 单' : '渠道编号未采集'
              }}</small>
            </td>
            <td>
              <RouterLink
                :to="{ path: '/quote', query: { platform: group.platform, duration: '10', refs: '' } }"
              >
                对比成本 <ArrowUpRight />
              </RouterLink>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <small class="legend"
      ><i class="dot" />已启用 <i class="dot warn" />未启用 · 最近
      {{ info.orders.length }} 单按最后一次派发渠道统计。正式选路还需匹配时长、参考素材和预算。</small
    >
  </section>
</template>
<style scoped>
.route-map td a {
  display: flex;
  gap: 8px;
  align-items: center;
  line-height: 1.9;
}
.route-map td:not(:last-child) a {
  color: var(--ink);
}
.route-map td a:hover {
  color: var(--blue);
}
.legend {
  padding: 12px 24px 18px;
  line-height: 1.8;
}
.legend i {
  margin-right: 6px;
}
.legend i + i {
  margin-left: 8px;
}
</style>
