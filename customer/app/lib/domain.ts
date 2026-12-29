export type Media = 'image' | 'video' | 'audio'
export type Mode = Exclude<Media, 'audio'>
export interface Model {
  id: string
  name: string
  media: Mode
  resolutions: string[]
  aspect_ratios: string[]
  default_aspect_ratio: string
  min_duration: number
  max_duration: number
  max_images: number
  max_videos: number
  max_audios: number
  unit_mu: number
  durations?: number[]
  max_references?: number
  billing: 'per_second' | 'per_image' | 'per_video'
  available: boolean
}
// Only a new draft may move to the common ID. Previously submitted requests,
// including any pending idempotent retry, must preserve their original body.
export function draftModelId(id:string) {
  return /^(pokoo-)(seedance-2[.]6|seedance-2[.]5|happywan)$/.test(id) ? id.slice(6) : id
}
export interface Asset {
  file_id: string
  filename: string
  content_type: string
  size_bytes: number
  duration_ms?: number
  status: string
  url: string
  created_at: string
}
export interface Quote {
  authorized_mu: number
  unit_mu: number
  output_mu: number
  input_mu: number
  input_ms: number
}
export interface Balance { available_mu: number; held_mu: number }
export interface Entry { entry_id: string; seq: string; task_id: string; model: string; kind: 'charge' | 'refund'; amount_mu: number; posted_at: string }
export interface Draft {
  model: string
  prompt: string
  aspect_ratio: string
  resolution: string
  duration: number
  assets: Asset[]
}
export interface Task {
  id: string
  model: string
  prompt: string
  operation: 'video' | 'image_generation'
  aspect_ratio: string
  resolution: string
  duration: number
  status: keyof typeof statusText
  stage: string
  created_at: string
  authorized_mu: number
  held_mu: number
  charged_mu: number
  released_mu: number
  refunded_mu: number
  release_due_at?: string
  cancel_requested: boolean
  outputs?: {url:string; file_id:string; content_type:string}[]
  failure?: {code:string; message:string}
}
export const statusText = {
  queued:'排队中', processing:'生成中', confirming:'受理待确认', transferring:'转存校验中',
  succeeded:'已交付', failed:'已失败', canceled:'已取消',
}
export const isFinal = (t:Task) => ['succeeded','failed','canceled'].includes(t.status)
export const taskText = (t:Task) => t.cancel_requested && !isFinal(t) ? '取消待确认' : statusText[t.status]
export const taskTone = (t:Task) => t.status === 'succeeded' ? 'green' : t.status === 'failed' ? 'red' : t.status === 'canceled' ? '' : t.status === 'confirming' || t.cancel_requested ? 'amber' : 'blue'
export const mediaLabel = {image:'图片',video:'视频',audio:'音频'} as const
export const mediaOf = (a:Asset) => a.content_type.split('/')[0] as Media
export const money = (mu?:number) => mu == null ? '—' : '¥' + (mu / 1e6).toLocaleString('zh-CN', {minimumFractionDigits:2, maximumFractionDigits:6})
export const shortId = (id:string) => id.length > 14 ? id.slice(0,8) + '…' + id.slice(-4) : id
export const dateOf = (iso:string) => new Date(iso).toLocaleDateString('sv-SE')
export const timeOf = (iso:string) => new Date(iso).toLocaleTimeString('zh-CN', {hour12:false})
export const formatSize = (bytes:number) => bytes < 1024*1024 ? Math.ceil(bytes/1024)+' KB' : (bytes/1024/1024).toFixed(1)+' MB'
export const mediaTypes: Media[] = ['image','video','audio']
export const countBy = (assets:Asset[], type:Media) => assets.filter(a=>mediaOf(a)===type).length
export function describe(assets:Asset[]) {
  return mediaTypes.map(k=>{
    const n = countBy(assets,k)
    return n ? n + (k==='image'?' 张':' 段') + mediaLabel[k] : ''
  }).filter(Boolean).join('、') || '仅提示词'
}
export function validateAssets(model:Model, assets:Asset[]) {
  if(model.max_references && assets.length>model.max_references) return model.name+' 最多支持 '+model.max_references+' 个参考素材'
  for (const kind of mediaTypes) {
    const max = model[('max_'+kind+'s') as 'max_images'|'max_videos'|'max_audios']
    if (countBy(assets,kind) > max) return max ? model.name+' 最多支持 '+max+' 个'+mediaLabel[kind]+'素材' : model.name+' 不支持'+mediaLabel[kind]+'素材'
  }
  return ''
}
export interface Generation extends Omit<Draft,"assets"|"duration"> { duration?:number; count?:number; route_class:string; references:{type:Media;role:string;file_id:string}[] }
export function payload(draft:Draft, mode:Mode):Generation {
  const {model,prompt,aspect_ratio,resolution,duration,assets} = draft
  return {
    model,prompt:prompt.trim(),aspect_ratio,resolution,
    ...(mode === 'video' ? {duration} : {count:1}),
    route_class:'standard',
    references:assets.map(a=>({ type:mediaOf(a), role:'reference_'+mediaOf(a), file_id:a.file_id })),
  }
}
export function selectedDates(tasks:Task[], date:string) {
  return date ? tasks.filter(t=>dateOf(t.created_at)===date) : tasks
}
