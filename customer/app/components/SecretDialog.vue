<script setup lang="ts">
import { Check, Copy, ShieldCheck } from '@lucide/vue'
const props=defineProps<{title:string;secret:string}>()
defineEmits<{saved:[]}>()
const dialog=ref<HTMLDialogElement>(), copied=ref(false), failed=ref(false)
async function copy(){
  try {await navigator.clipboard.writeText(props.secret); copied.value=true;failed.value=false}
  catch {failed.value=true}
}
onMounted(()=>dialog.value?.showModal())
</script>
<template>
  <dialog ref="dialog" class="panel" :aria-label="title" @cancel.prevent>
    <div class="stack">
      <h2 class="row"><ShieldCheck class="green"/>{{title}}</h2>
      <p class="muted"><slot/></p>
      <code class="wrap" data-testid="secret" dir="ltr">{{secret}}</code>
      <p v-if="failed" class="amber" role="alert">剪贴板不可用，请选中上方文本手动复制。</p>
      <div class="between">
        <button class="btn" @click="copy"><Check v-if="copied"/><Copy v-else/>{{copied?'已复制':'复制'}}</button>
        <button class="btn primary" @click="$emit('saved')">我已保存</button>
      </div>
    </div>
  </dialog>
</template>
<style scoped>
dialog{width:min(430px,92vw);color:var(--ink)}
dialog::backdrop{background:#000b}
code{user-select:all;font-size:15px;background:var(--canvas);letter-spacing:.03em;line-height:1.7;border-radius:8px;padding:14px}
</style>
