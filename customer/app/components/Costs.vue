<script setup lang="ts">
import { money, mediaLabel, type Quote, type Mode } from '../lib/domain'
defineProps<{quote?:Quote;media:Mode;duration?:number;unit?:number;billing?:string}>()
</script>
<template>
  <div class="kv"><span>生成{{mediaLabel[media]}} · {{media==='video'?(billing==='per_video'?'1 条':duration+' 秒'):'1 张'}} × {{money(quote?.unit_mu??unit)}}</span><span>{{ money(quote?.output_mu) }}</span></div>
  <div class="kv"><span>参考素材{{quote?.input_ms?' · 视频 '+quote.input_ms/1000+' 秒':''}}</span><span>{{ money(quote?.input_mu) }}</span></div>
  <div class="kv"><span>渠道调度</span><span>平台自动选择</span></div>
</template>
