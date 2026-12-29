<script setup lang="ts">
import { computed } from 'vue'
import { Clapperboard, Image } from '@lucide/vue'
import seedance from '../../customer/public/model-logos/bytedance.svg?inline'
import wan from '../../customer/public/model-logos/wan.png?inline'
import openai from '../../customer/public/model-logos/openai.svg?inline'
const props = defineProps<{ name: string; media?: string }>()
const logo = computed(() => {
  if (/seedance/i.test(props.name)) return seedance
  if (/happywan/i.test(props.name)) return wan
  if (/gpt[- ]?image/i.test(props.name)) return openai
  return ''
})
</script>
<template>
  <span class="mark" aria-hidden="true">
    <img v-if="logo" :src="logo" alt="" />
    <Image v-else-if="media === 'image'" />
    <Clapperboard v-else />
  </span>
</template>
