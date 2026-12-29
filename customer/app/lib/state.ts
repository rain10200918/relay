import { ApiError, issue, list, request, upload } from './api'
import { chooseTime, validCatalog, videoDurations, type Catalog } from './catalog'
import { draftModelId, missingMention, removeMention, validateAssets, type Asset, type Balance, type Draft, type Mode, type Model, type Task } from './domain'

export const pages = {
  studio:['创作','工作台'], profile:['个人中心','账户'], models:['模型广场','工作台'],
  tasks:['任务记录','工作台'], result:['生成结果','任务记录'],
  keys:['API Key','开发者'], guide:['快速接入','开发者'], billing:['费用明细','账户'],
} as const
export type Page = keyof typeof pages
export const page=ref<Page>('studio'), taskId=ref('')
export const catalogWarnings=ref<string[]>([]),catalogTime=ref(''),catalogBusy=ref(false)
export const modelSearch=ref('')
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
  if(route==='assets'||route==='upload') history.replaceState(null,'','#studio')
  if(next==='result' && (!value || !/^[a-zA-Z0-9_-]+$/.test(value))) next='tasks'
  page.value=next
  taskId.value=value||''
  document.title=pages[next][0]+' · 映流 Relay'
  window.scrollTo(0,0)
}
export const balance=ref<Balance>(), models=ref<Model[]>([]), library=ref<Asset[]>([])
export const media=ref<Mode>('video')
export const draft=reactive<Draft>({model:'',prompt:'',resolution:'',aspect_ratio:'',duration:10,assets:[]})
export const selectedModel=computed(()=>models.value.find(m=>m.id===draft.model))
export const currentModels=computed(()=>models.value.filter(m=>m.media===media.value))
export const previewId=ref('')
export const preview=computed(()=>draft.assets.find(a=>a.file_id===previewId.value)||draft.assets[0])
export const durations=computed(()=>videoDurations(selectedModel.value))
export function selectModel(kind:Mode,id='') {
  media.value=kind
  const m=currentModels.value.find(v=>v.id===id)||currentModels.value.find(v=>v.available)||currentModels.value[0]
  draft.model=m?.id||''
  draft.resolution=m?.resolutions[0]||''
  draft.aspect_ratio=m?.default_aspect_ratio || m?.aspect_ratios[0] || ''
  draft.duration=chooseTime(m)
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
let balanceRead:Promise<void>|undefined
export function refreshBalance(){
  if(balanceRead) return balanceRead
  balanceRead=request<Balance>('/v1/balance')
    .then(result=>{balance.value=result})
    .catch(err=>{balance.value=undefined;notify(issue(err))})
    .finally(()=>{balanceRead=undefined})
  return balanceRead
}
let catalogRead:Promise<void>|undefined
let lastRead=0
export function refreshCatalog():Promise<void> {
  if(catalogRead) return catalogRead
  if(lastRead && Date.now()-lastRead>75000) {
    models.value=[]
    catalogTime.value=''
    catalogWarnings.value=[]
  }
  catalogBusy.value=true
  catalogRead=(async()=>{
    try{
      const next=await request<Catalog>('/v1/catalog')
      if(!validCatalog(next)) throw new ApiError('目录格式异常，请稍后刷新。')
      const oldId=draft.model
      models.value=next.data
      catalogWarnings.value=next.warnings
      catalogTime.value=next.fetched_at
      lastRead=Date.now()
      const m=selectedModel.value
      if(!m){
        if(!oldId) selectModel(next.data.find(v=>v.available)?.media||media.value)
        else if(next.data.length) {
          // Do not switch an existing draft to another model without notice.
          if(draft.resolution || draft.aspect_ratio || draft.duration) notify('原模型已不在目录中，请重新选择模型。')
          draft.resolution=draft.aspect_ratio=''
          draft.duration=0
        }
      } else {
        const before=[draft.resolution,draft.aspect_ratio,draft.duration].join('|')
        if(!m.resolutions.includes(draft.resolution)) draft.resolution=m.resolutions[0]||''
        if(!m.aspect_ratios.includes(draft.aspect_ratio)) draft.aspect_ratio=m.default_aspect_ratio||m.aspect_ratios[0]||''
        draft.duration=chooseTime(m,draft.duration||10)
        if(before!==[draft.resolution,draft.aspect_ratio,draft.duration].join('|') && page.value==='studio')
          notify('模型规格已更新，请核对草稿的比例、分辨率和时长。')
      }
    }catch(err){
      models.value=[]
      catalogTime.value=''
      catalogWarnings.value=[issue(err)]
    }finally{
      catalogBusy.value=false
      catalogRead=undefined
    }
  })()
  return catalogRead
}
export async function init() {
  loading.value=true
  error.value=''
  try {
    await Promise.all([refreshBalance(),refreshCatalog()])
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
  if(idx>=0) {
    const updated=removeMention(draft.prompt,draft.assets,a)
    if(updated!==draft.prompt) {
      draft.prompt=updated
      notify('已同步更新提示词中的素材引用。')
    }
    draft.assets.splice(idx,1)
  } else {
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
  finally {
    item.running=false
    // Once registered, keep only the asset metadata, not the local File.
    if(item.ready) transfers.value=transfers.value.filter(t=>t.key!==item.key)
  }
}
export async function addFiles(files:File[]) {
  for(const file of files) {
    const item=reactive<Transfer>({key:crypto.randomUUID(),file,progress:0,error:'',running:false})
    transfers.value.unshift(item)
    await transfer(item)
  }
}
export const reason=computed(()=>{
  const m=selectedModel.value
  if(!m?.available) return '当前模型暂不可用，请选择其他模型。'
  if(Array.from(draft.prompt).length>4000) return '提示词最多支持 4000 个字符。'
  if(uploading.value) return '正在上传素材，请稍候。'
  const missing=missingMention(draft.prompt,draft.assets)
  if(missing) return missing+' 尚未添加，请选择对应素材或删除引用。'
  return validateAssets(m,draft.assets)
})
