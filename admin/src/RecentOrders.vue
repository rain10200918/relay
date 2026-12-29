<script setup lang="ts">
import { computed } from 'vue'
import { short, taskStatus, time, type Order } from './domain'

const props = defineProps<{ orders: Order[] }>()
const counts = computed(() =>
  Object.entries(taskStatus)
    .map(([key, label]) => ({
      key,
      label,
      count: props.orders.filter((o) => o.status === key).length,
    }))
    .filter((s) => s.count),
)
</script>
<template>
  <div class="recent">
    <template v-if="orders.length">
      <div class="row">
        <span>匹配 {{ orders.length }} 单</span>
        <b v-for="s in counts" :key="s.key" :class="{ good: s.key === 'succeeded', bad: s.key === 'failed' }"
          >{{ s.label }} {{ s.count }}</b
        >
      </div>
      <div class="split">
        <small>最新提交 {{ time(orders[0].created_at) }}</small>
        <RouterLink :to="'/orders/' + encodeURIComponent(orders[0].id)">{{ short(orders[0].id) }}</RouterLink>
      </div>
    </template>
    <small v-else>当前订单样本中无匹配记录</small>
  </div>
</template>
<style scoped>
.recent {
  font-size: 13px;
  display: grid;
  gap: 6px;
  margin-bottom: 15px;
}
.row {
  flex-wrap: wrap;
  gap: 8px 14px;
}
.split {
  gap: 5px;
}
</style>
