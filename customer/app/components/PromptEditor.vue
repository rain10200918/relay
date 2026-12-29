<script setup lang="ts">
import { AtSign, Images, Maximize2, Minimize2, Upload } from '@lucide/vue'
import { assetMentions, mediaOf, mentionPattern } from '../lib/domain'
import { draft, media, uploading } from '../lib/state'
const emit=defineEmits(['upload','recent'])
const editor=ref<HTMLTextAreaElement>()
const list=ref<HTMLElement>()
const expanded=ref(false)
const scroll=ref(0)
const start=ref(-1)
const term=ref('')
const selected=ref(0)
let anchor:{offset:number;prompt:string}|undefined
const mentions=computed(()=>assetMentions(draft.assets))
const options=computed(()=>{
  const q=term.value.toLowerCase()
  return mentions.value.filter(m=>m.tag.includes(q)||m.asset.filename.toLowerCase().includes(q))
})
const chunks=computed(()=>{
  const parts:{text:string;tag?:boolean}[]=[]
  let p=0
  for(const match of draft.prompt.matchAll(mentionPattern)){
    parts.push({text:draft.prompt.slice(p,match.index)},{text:match[0],tag:true})
    p=match.index+match[0].length
  }
  parts.push({text:draft.prompt.slice(p)})
  return parts
})
function close(){start.value=-1}
function update(){
  const el=editor.value
  if(!el||el.selectionStart!==el.selectionEnd) return close()
  const prefix=el.value.slice(0,el.selectionStart)
  const match=prefix.match(/[@＠]([^\s@＠]{0,40})$/u)
  if(!match || /[\w.]/.test(prefix.charAt(match.index!-1))) return close()
  selected.value=0
  term.value=match[1]??''
  start.value=match.index!
  if(term.value && !options.value.length) close()
  if(list.value) list.value.scrollTop=0
}
function replace(text:string,from:number,to:number){
  const el=editor.value!
  el.focus()
  el.setRangeText(text,from,to,'end')
  draft.prompt=el.value
  nextTick(()=>{scroll.value=el.scrollTop})
}
function trigger(){
  const el=editor.value!
  if(start.value>=0){close();return}
  const at=el.selectionStart
  replace((/[\w.]/.test(el.value.charAt(at-1))?' ':'')+'@',at,el.selectionEnd)
  update()
}
function insert(tag:string){
  const el=editor.value!
  if(start.value<0) return
  const end=el.selectionStart
  replace(tag+(/\s/.test(el.value.charAt(end))?'':' '),start.value,end)
  close()
}
function add(source:'upload'|'recent'){
  const offset=start.value
  replace('',offset,editor.value!.selectionStart)
  anchor={offset,prompt:draft.prompt}
  close()
  emit(source)
}
function finishMention() {
  const at=anchor
  anchor=undefined
  // This path starts with no assets. Insert only after selection is complete,
  // and never overwrite text the user typed while the files were uploading.
  if(!at || draft.prompt!==at.prompt || !mentions.value.length) return
  const tags=mentions.value.map(m=>m.tag).join(' ')
  replace(tags+(/\s/.test(at.prompt.charAt(at.offset))?'':' '),at.offset,at.offset)
}
function key(e:KeyboardEvent) {
  if(e.isComposing) return
  if(e.key==='Escape'){
    if(start.value>=0) {e.preventDefault();close()}
    else expanded.value=false
    return
  }
  if(start.value<0) return
  const n=options.value.length
  if(n && (e.key==='ArrowUp'||e.key==='ArrowDown')){
    e.preventDefault()
    selected.value=(selected.value+(e.key==='ArrowDown'?1:-1)+n)%n
    list.value?.children[selected.value]?.scrollIntoView({block:'nearest'})
  }else if(n && (e.key==='Enter'||e.key==='Tab')){
    e.preventDefault()
    insert(options.value[selected.value]?.tag??options.value[0]!.tag)
  }else if(['ArrowLeft','ArrowRight','Home','End','Tab','Enter'].includes(e.key)) close()
}
defineExpose({focus:()=>editor.value?.focus(),finishMention})
</script>
<template>
  <div class="editor" @focusout="!$el.contains($event.relatedTarget)&&close()" @keydown.esc="close">
    <div class="field">
      <div class="mirror" aria-hidden="true">
        <div :style="{transform:'translateY(-'+scroll+'px)'}"><span v-for="(part,i) in chunks" :key="i" :class="{mark:part.tag}">{{part.text}}</span></div>
      </div>
      <textarea ref="editor" v-model="draft.prompt" rows="3" aria-label="提示词" :class="{expanded}"
        :placeholder="media==='video'?'描述想生成的视频，输入 @ 引用图片、视频或音频…':'描述画面、构图与风格，输入 @ 引用图片…'"
        :aria-controls="start>=0?'prompt-choices':undefined" :aria-activedescendant="start>=0&&options.length?'mention-'+selected:undefined"
        @input="update" @click="update" @keydown="key" @scroll="scroll=editor?.scrollTop||0"/>
    </div>
    <div class="tools">
      <button :aria-label="expanded?'收起提示词':'展开提示词'" :aria-expanded="expanded" @click="expanded=!expanded;close()">
        <Minimize2 v-if="expanded"/><Maximize2 v-else/>
      </button>
      <button aria-label="引用素材" title="输入 @ 引用素材" :aria-expanded="start>=0" @mousedown.prevent @click="trigger"><AtSign/></button>
    </div>
    <div v-if="start>=0" class="mentions" id="prompt-choices" @mousedown.prevent>
      <div class="heading">{{mentions.length?'引用素材':'添加素材后即可引用'}}</div>
      <div v-if="mentions.length" ref="list" role="listbox" aria-label="引用素材" class="choices">
        <button v-for="(item,i) in options" :id="'mention-'+i" :key="item.asset.file_id" :aria-selected="i===selected"
          role="option" class="row" @mouseenter="selected=i" @click="insert(item.tag)">
          <MediaView :asset="item.asset" thumb class="thumb"/>
          <b>{{item.tag}}</b><span class="ellipsis">{{item.asset.filename}}</span>
          <small v-if="mediaOf(item.asset)!=='image'&&item.asset.duration_ms">{{item.asset.duration_ms/1000}}s</small>
        </button>
      </div>
      <template v-else>
        <button class="row" :disabled="uploading" @click="add('upload')"><Upload/>上传本地素材</button>
        <button class="row" @click="add('recent')"><Images/>从最近上传选择</button>
      </template>
    </div>
  </div>
</template>
<style scoped>
.editor{position:relative;display:flex;align-items:flex-start;gap:12px;min-width:0;flex:1}
.field{position:relative;flex:1;min-width:0}
.field textarea,.mirror{font-size:14px;line-height:1.7;white-space:pre-wrap;overflow-wrap:break-word;word-break:normal;tab-size:8;letter-spacing:normal}
.field textarea{position:relative;resize:none;border:0;box-shadow:none;background:none;padding:0;border-radius:0;color:#e8e8ea;scrollbar-width:none;min-height:74px}
.field textarea::placeholder{color:#8e8e94}
.field textarea.expanded{height:clamp(190px,30dvh,320px)}
.mirror{position:absolute;inset:0;overflow:hidden;pointer-events:none;color:transparent}
.mark{background:#569fe34a;box-shadow:0 0 0 2px #569fe34a;border-radius:4px}
.tools{display:grid;gap:9px}
.tools button{color:#a2a2a6;display:grid;place-items:center;padding:4px}
.tools button:hover,.tools button[aria-expanded=true]{color:var(--blue)}
.tools svg{width:16px;height:16px}
.mentions{position:absolute;bottom:calc(100% + 14px);left:0;width:min(338px,100%);padding:6px;background:#292929;border:1px solid var(--line);border-radius:15px;box-shadow:0 12px 38px #0005;z-index:4}
.heading{padding:7px 10px;color:var(--muted);font-size:12px}
.choices{max-height:min(33dvh,252px);overflow:auto}
.mentions button{width:100%;border-radius:10px;color:var(--text);padding:7px 10px;text-align:left;font-size:13px;min-height:38px}
.mentions button:hover,.mentions button[aria-selected=true]{background:var(--pale)}
.mentions b{color:#b4daff;font-weight:500;white-space:nowrap;flex:none}
.mentions .ellipsis{color:#bbb}
.mentions small{margin-left:auto;flex:none}
.thumb{width:34px;height:34px;border-radius:6px;object-fit:cover;flex:none}
@media(max-width:730px){
  .editor{gap:5px}
  .field textarea,.mirror{font-size:16px;line-height:1.55}
  .field textarea{min-height:96px}
  .mentions{left:-52px;width:calc(100% + 52px)}
}
@media(max-width:540px) and (min-height:750px){
  .field textarea:not(.expanded){field-sizing:content;min-height:100px;max-height:152px}
}
</style>
