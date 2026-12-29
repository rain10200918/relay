<script setup lang="ts">
const props=defineProps<{label:string;width:number}>()
const id=useId()
const trigger=ref<HTMLButtonElement>()
const panel=ref<HTMLDivElement>()
const open=ref(false)
const emit=defineEmits(['open'])
function position(){
  if(!trigger.value||!panel.value||!open.value) return
  const rect=trigger.value.getBoundingClientRect()
  const bar=trigger.value.closest('.controls')?.getBoundingClientRect()??rect
  const viewport=window.visualViewport
  const w=viewport?.width??window.innerWidth
  const h=viewport?.height??window.innerHeight
  const top=viewport?.offsetTop??0
  const width=Math.min(props.width,w-24)
  const above=bar.top-top>Math.min(240,h/2)
  const y=above?Math.min(bar.top-8,top+h-12):Math.max(bar.bottom+8,top+12)
  const height=above?y-top-12:h+top-y-12
  const left=Math.max(12,Math.min(w-width-12,rect.left-14))
  Object.assign(panel.value.style,{
    width:width+'px',left:left+'px',maxHeight:Math.min(480,Math.max(80,height))+'px',
    top:above?'auto':y+'px',bottom:above?window.innerHeight-y+'px':'auto'
  })
}
function toggle(event:ToggleEvent){
  open.value=event.newState==='open'
  if(open.value){
    emit('open')
    position()
  }
}
function close(){
  panel.value?.hidePopover()
  trigger.value?.focus({preventScroll:true})
}
function navigate(e:KeyboardEvent){
  if(!panel.value||!['ArrowDown','ArrowUp'].includes(e.key)) return
  if(e.target instanceof HTMLInputElement && e.target.type!=='search') return
  const elements=Array.from(panel.value.querySelectorAll<HTMLElement>('button:not(:disabled),a,input[type=search]'))
  if(!elements.length) return
  e.preventDefault()
  const index=elements.indexOf(document.activeElement as HTMLElement)
  const next=(index+(e.key==='ArrowDown'?1:-1)+elements.length)%elements.length
  elements[next]?.focus()
}
watch(open,(active,_,cleanup)=>{
  if(!active) return
  const viewport=window.visualViewport
  window.addEventListener('scroll',position)
  window.addEventListener('resize',position)
  viewport?.addEventListener('resize',position)
  cleanup(()=>{
    window.removeEventListener('scroll',position)
    window.removeEventListener('resize',position)
    viewport?.removeEventListener('resize',position)
  })
  nextTick(()=>{
    const search=panel.value?.querySelector<HTMLInputElement>('input[type=search]')
    if(search && matchMedia('(pointer:fine)').matches) search.focus({preventScroll:true})
    else panel.value?.focus({preventScroll:true})
  })
})
</script>
<template>
  <button ref="trigger" class="trigger" :aria-label="label" :aria-expanded="open" :popovertarget="id" aria-haspopup="dialog" v-bind="$attrs">
    <slot name="trigger" :open="open"/>
  </button>
  <div :id="id" ref="panel" popover="auto" role="dialog" tabindex="-1" :aria-label="label" class="menu" @beforetoggle="toggle" @keydown="navigate">
    <slot v-if="open" :close="close"/>
  </div>
</template>
<style scoped>
.trigger{display:flex;align-items:center;gap:6px;min-width:0;height:34px;padding:0 8px;border-radius:9px;color:#efeff1}
.trigger:hover,.trigger[aria-expanded=true]{background:#ffffff12}
.trigger :deep(svg){width:16px;height:16px}
.menu{position:fixed;inset:auto;margin:0;padding:5px;border-radius:16px;border:1px solid #ffffff0a;box-shadow:0 10px 40px #0004,0 1px 4px #0002;background:#272727f5;backdrop-filter:blur(30px);color:#f5f5f6;overflow:auto;overscroll-behavior:contain;outline:0;scrollbar-width:thin;font-size:13px;white-space:normal}
@media(max-width:840px){.trigger{padding-inline:6px;gap:4px}}
@media(max-width:730px){.trigger{height:35px}}
@media(max-width:374px){.trigger{padding-inline:3px;font-size:12px}}
</style>
