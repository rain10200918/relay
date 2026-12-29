<script setup lang="ts">
import type { Component } from 'vue'
defineProps<{ items: [string, string | number, string, Component][] }>()
</script>
<template>
  <div class="kpis">
    <section class="panel" v-for="[label, value, note, icon] in items" :key="label">
      <small>{{ label }}</small><component :is="icon" />
      <strong>{{ value }}</strong>
      <small>{{ note }}</small>
    </section>
  </div>
</template>
