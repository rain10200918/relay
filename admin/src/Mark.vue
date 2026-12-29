<script setup lang="ts">
import { Aperture, Clapperboard, LayoutGrid, Orbit, Sailboat } from '@lucide/vue'
defineProps<{ name: string }>()
</script>
<template>
  <span class="mark">
    <span class="seedance" v-if="/seedance/i.test(name)"><i /><i /><i /><i /></span>
    <svg v-else-if="/happywan/i.test(name)" viewBox="0 0 32 32" aria-hidden="true">
      <path d="M1 15 L7 4 L14 4 L20 15 L13 15 L10 10 L5 20 Z" fill="#4337B9" />
      <path d="M16 4 L25 4 L31 15 L27 21 L21 10 L19 10 Z" fill="#8071F5" />
      <path d="M5 17 L11 17 L16 26 L22 15 L28 15 L20 29 L12 29 Z" fill="#5552E0" />
    </svg>
    <LayoutGrid v-else-if="!name" /><Orbit v-else-if="/kling|可灵/i.test(name)" />
    <Aperture v-else-if="/gpt/i.test(name)" /><Sailboat v-else-if="/midjourney/i.test(name)" />
    <Clapperboard v-else />
  </span>
</template>
