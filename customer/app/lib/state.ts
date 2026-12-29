import { ApiError, issue, list, request, upload } from './api'
import { draftModelId, payload, validateAssets, type Asset, type Balance, type Draft, type Mode, type Model, type Quote, type Task } from './domain'

export const pages = {
  studio:['生成调试','工作台'], confirm:['确认生成规格','生成调试'], models:['模型广场','工作台'],
  assets:['参考素材','工作台'], upload:['上传参考素材','参考素材'],
  tasks:['任务记录','工作台'], result:['生成结果','任务记录'],
  keys:['API 凭证','开发者'], guide:['快速接入','开发者'], billing:['费用明细','账户'],
} as const
export type Page = keyof typeof pages
export const page=ref<Page>('studio'), taskId=ref('')
export const mode=ref<'mock'|'live'>()
export const toast=ref(''), error=ref(''), loading=ref(true)
let toastTimer:number
export function notify(message:string) {
  toast.value=message
  window.clearTimeout(toastTimer)
  toastTimer=window.setTimeout(()=>toast.value='',3500)
}
export async function copy(value:string) {
  try { await navigator.clipboard.writeText(value); notify('已复制到剪贴板') }
  catch { notify('浏览器未允许访问剪贴板，请手动复制。') }
}
export function go(next:Page,id='') {
  window.location.hash=next+(id?'/'+encodeURIComponent(id):'')
}
export function readPage() {
  const [route,value]=location.hash.slice(1).split('/')
  let next:Page=route && Object.hasOwn(pages,route) ? route as Page : 'studio'
  if(next==='confirm' && !unresolved.value && !busy.value && review.value && JSON.stringify(review.value.body)!==JSON.stringify(body.value)) review.value=undefined
  if(next==='confirm' && !review.value){ next='studio';history.replaceState(null,'','#studio') }
  if(next==='result' && !value) next='tasks'
  page.value=next
  taskId.value=value||''
  document.title=pages[next][0]+' · 映流 Relay'
  window.scrollTo(0,0)
  if(!loading.value && ['studio','confirm'].includes(next)) refreshBalance()
  if(next==='assets' && !loading.value) refreshLibrary()
}
export const balance=ref<Balance>(), models=ref<Model[]>([]), library=ref<Asset[]>([])
export const media=ref<Mode>('video')
export const draft=reactive<Draft>({model:'',prompt:'',resolution:'',aspect_ratio:'',duration:10,assets:[]})
export const selectedModel=computed(()=>models.value.find(m=>m.id===draft.model))
export const currentModels=computed(()=>models.value.filter(m=>m.media===media.value))
export const previewId=ref('')
export const preview=computed(()=>draft.assets.find(a=>a.file_id===previewId.value)||draft.assets[0])
export const durations=computed(()=>{
  const m=selectedModel.value
  if (m?.durations?.length) return m.durations
  return m?.media==='video' ? Array.from({length:m.max_duration-m.min_duration+1},(_,i)=>i+m.min_duration) : []
})
export function selectModel(kind:Mode,id='') {
  media.value=kind
  const m=currentModels.value.find(v=>v.id===id)||currentModels.value.find(v=>v.available)||currentModels.value[0]
  draft.model=m?.id||''
  draft.resolution=m?.resolutions[0]||''
  draft.aspect_ratio=m?.default_aspect_ratio || m?.aspect_ratios[0] || ''
  draft.duration=m && kind==='video' ? Math.max(m.min_duration,Math.min(10,m.max_duration)) : 0
}
export function reuse(t:Task) {
  const id=draftModelId(t.model)
  if(!models.value.some(m=>m.id===id)) {
    notify('原模型已下架，请在工作台重新选用模型。')
    return
  }
  selectModel(t.operation==='video'?'video':'image',id)
  draft.prompt=t.prompt
  draft.assets=[]
  if(id===draft.model) {
    draft.resolution=t.resolution
    draft.aspect_ratio=t.aspect_ratio
    if(t.duration) draft.duration=t.duration
  }
  notify(id===t.model?'已带入提示词与规格。如需参考素材，请重新选择。':'已带入同款平台模型，新订单按当前套餐重新报价。请重新选择参考素材。')
  go('studio')
}
export async function refreshBalance() {
  try { balance.value=await request<Balance>('/v1/balance') }
  catch(err){ balance.value=undefined; notify(issue(err)) }
}
export async function init() {
  loading.value=true
  error.value=''
  try {
    if(import.meta.dev) await fetch('/__relay/session',{cache:'no-store'})
    const [health,catalog] = await Promise.all([request<{mode:'mock'|'live'}>('/healthz'), list<Model>('/v1/models')])
    mode.value=health.mode
    models.value=catalog
    selectModel(catalog.find(m=>m.available)?.media || media.value)
    await refreshBalance()
  } catch(err){ error.value=issue(err) }
  finally { loading.value=false }
}
export const libraryBusy=ref(false), libraryError=ref('')
export async function refreshLibrary() {
  libraryBusy.value=true
  libraryError.value=''
  try {
    library.value=await list<Asset>('/v1/files')
    draft.assets=draft.assets.map(a=>library.value.find(v=>v.file_id===a.file_id)||a)
  } catch(err){ libraryError.value=issue(err) }
  finally { libraryBusy.value=false }
}
export function toggleAsset(a:Asset) {
  const idx=draft.assets.findIndex(v=>v.file_id===a.file_id)
  if(idx>=0) draft.assets.splice(idx,1)
  else {
    const next=[...draft.assets,a]
    const reason=selectedModel.value && validateAssets(selectedModel.value,next)
    if(reason){ notify(reason); return }
    draft.assets=next
    previewId.value=a.file_id
  }
}
export interface Transfer { key:string; file:File; progress:number; error:string; running:boolean; ready?:Asset }
export const transfers=ref<Transfer[]>([])
export const uploading=computed(()=>transfers.value.some(t=>t.running))
export async function transfer(item:Transfer) {
  if(item.running || item.ready) return
  item.running=true
  item.error=''
  try {
    item.ready=await upload(item.file,item.key,p=>item.progress=p)
    library.value=[item.ready,...library.value.filter(v=>v.file_id!==item.ready?.file_id)]
    if(!draft.assets.some(a=>a.file_id===item.ready?.file_id)) toggleAsset(item.ready)
  } catch(err){ item.error=issue(err) }
  finally { item.running=false }
}
export async function addFiles(files:File[]) {
  for(const file of files) {
    const item=reactive<Transfer>({key:crypto.randomUUID(),file,progress:0,error:'',running:false})
    transfers.value.unshift(item)
    await transfer(item)
  }
}
export const quote=ref<Quote>(), quoteError=ref(''), quoting=ref(false)
export const review=ref<{key:string;body:ReturnType<typeof payload>;quote:Quote;mode:Mode;billing?:Model['billing']}>()
export const busy=ref(false), sendError=ref('')
export const reason=computed(()=>{
  const m=selectedModel.value
  if(!m?.available) return '当前模型暂不可用，请选择其他模型。'
  if(Array.from(draft.prompt).length>4000) return '提示词最多支持 4000 个字符。'
  if(uploading.value) return '正在上传素材，请稍候。'
  return validateAssets(m,draft.assets)
})
export const body=computed(()=>payload(draft,media.value))
export function watchQuote() {
  watch([body,reason],([value,blocked],_,onCleanup)=>{
    let stale=false
    quote.value=undefined
    quoteError.value=''
    quoting.value=false
    if(!value.model||blocked||!value.prompt) return
    quoting.value=true
    const timer=window.setTimeout(async()=>{
      try {
        const result=await request<Quote>('/v1/quotes',value)
        if(!stale) quote.value=result
      } catch(err){ if(!stale) quoteError.value=issue(err) }
      finally { if(!stale) quoting.value=false }
    },320)
    onCleanup(()=>{stale=true; window.clearTimeout(timer)})
  },{immediate:true,flush:'sync'})
}
export function confirmOrder() {
  if(!quote.value||reason.value||busy.value||unresolved.value) return
  sendError.value=''
  const previous=review.value
  const same=previous && JSON.stringify(body.value)===JSON.stringify(previous.body) && previous.quote.authorized_mu===quote.value.authorized_mu
  review.value={ key:same?previous.key:crypto.randomUUID(), body:body.value, mode:media.value, quote:quote.value, billing:selectedModel.value?.billing }
  go('confirm')
}
const pendingKey='relay.awaiting'
export const unresolved=ref(false)
export function loadPending(){
  const saved=sessionStorage.getItem(pendingKey)
  if(!saved) return
  try {
    const pending=JSON.parse(saved)
    if(!pending?.body || !pending.key) return
    review.value=pending
    unresolved.value=true
  }catch{ sessionStorage.removeItem(pendingKey) }
}
export async function submit() {
  const order=review.value
  if(!order || busy.value) return
  busy.value=true
  sendError.value=''
  try {
    sessionStorage.setItem(pendingKey,JSON.stringify(order))
    const path=order.mode==='video'?'/v1/videos':'/v1/images/generations'
    const task=await request<Task>(path,{...order.body,max_charge_mu:order.quote.authorized_mu},order.key)
    sessionStorage.removeItem(pendingKey)
    unresolved.value=false
    review.value=undefined
    go('result',task.id)
    refreshBalance()
  } catch(err) {
    if(err instanceof ApiError && err.status>=400 && err.status<500 && err.status!==408) {
      sessionStorage.removeItem(pendingKey)
      unresolved.value=false
    } else unresolved.value=true
    sendError.value=issue(err)
  } finally { busy.value=false }
}
