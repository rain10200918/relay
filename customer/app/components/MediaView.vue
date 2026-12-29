<script setup lang="ts">
import { AudioLines } from '@lucide/vue'
import { objectURL } from '../lib/api'
import { mediaOf, type Asset } from '../lib/domain'
defineProps<{asset:Asset; thumb?:boolean}>()
</script>
<template>
  <img v-if="mediaOf(asset)==='image'" :src="objectURL(asset.url)" :alt="asset.filename" loading="lazy">
  <video v-else-if="mediaOf(asset)==='video'" :src="objectURL(asset.url)" :controls="!thumb" :muted="thumb" playsinline preload="metadata"/>
  <div v-else class="sound">
    <AudioLines v-if="thumb"/>
    <audio v-else :src="objectURL(asset.url)" controls preload="metadata"/>
  </div>
</template>
<style scoped>
.sound{display:grid;place-items:center;background:var(--control);color:var(--blue)}
.sound svg{width:54%;height:54%;stroke-width:1.4}
audio{width:90%;max-width:360px}
</style>
