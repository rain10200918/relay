import type { Model, SalePrice } from './domain'

// Only issue the same-origin calls exposed by this UI. The server authorizes
// each request independently. Generation and operator paths are never exposed.
export function customerEndpoint(path:string,post:boolean) {
  if (path === '/v1/files' || path === '/v1/keys') return true
  if (!post) return /^\/v1\/(auth\/me|catalog|balance|tasks(?:\/[\w-]+)?|usage(?:\?after_seq=\d+)?)$/.test(path)
  return /^\/v1\/(auth\/(login|logout|register|reset|password|profile)|files\/[\w-]+\/complete|tasks\/[\w-]+\/cancel|keys\/[\w-]+\/(update|revoke))$/.test(path)
}

export interface Catalog {data:Model[]; warnings:string[]; fetched_at:string}

function validRate(m:Model,p:SalePrice) {
  return p && typeof p.resolution==='string' && !!p.resolution &&
    m.resolutions.some(r=>r.toLowerCase()===p.resolution.toLowerCase()) &&
    (m.media==='image'?p.billing==='per_image':p.billing==='per_video'||p.billing==='per_second') &&
    Number.isSafeInteger(p.unit_mu) && p.unit_mu>=0
}

function validPricing(m:Model) {
  if ('prices' in m || 'unit_mu' in m || 'billing' in m || !Array.isArray(m.sale_prices)) return false
  const seen=new Set<string>()
  for (const p of m.sale_prices) {
    if (!validRate(m,p) || seen.has(p.resolution.toLowerCase())) return false
    seen.add(p.resolution.toLowerCase())
  }
  return true
}

export function validCatalog(c:Catalog) {
  return Number.isFinite(Date.parse(c.fetched_at)) &&
    Array.isArray(c.warnings) && c.warnings.every(w=>typeof w==='string') &&
    Array.isArray(c.data) && c.data.every(m=>m && typeof m.id==='string' && !!m.id &&
      ['video','image'].includes(m.media) &&
      (m.source==='account'||m.source==='public') && typeof m.available==='boolean' &&
      Array.isArray(m.resolutions) && m.resolutions.every(r=>typeof r==='string') &&
      Array.isArray(m.aspect_ratios) && validPricing(m))
}

// Project the fields shown in the developer guide, even if a future API adds
// unrelated metadata. Never render an arbitrary server response in the console.
export function catalogExample(m:Model) {
  const {id,name,media,status,available,resolutions,aspect_ratios,durations,min_duration,max_duration}=m
  return {id,name,media,status,available,resolutions,aspect_ratios,durations,min_duration,max_duration,
    sale_prices:m.sale_prices.map(({resolution,billing,unit_mu})=>({resolution,billing,unit_mu}))}
}

export function videoDurations(m?:Model) {
  if (!m || m.media!=='video') return []
  if (m.durations?.length) return m.durations
  if (!m.min_duration || m.max_duration<m.min_duration || m.max_duration>3600) return []
  return Array.from({length:m.max_duration-m.min_duration+1},(_,i)=>i+m.min_duration)
}

export function chooseTime(m?:Model, previous=10) {
  const values=videoDurations(m)
  if (!values.length) return 0
  return values.reduce((a,b)=>Math.abs(b-previous)<Math.abs(a-previous)?b:a)
}

// The catalog already expands model defaults into supported resolutions.
// An absent resolution is unpriced, never an invitation to borrow another rate.
export function saleFor(m:Model|undefined,resolution:string) {
  if (!m || !resolution) return
  const price=m.sale_prices?.find(p=>p.resolution.toLowerCase()===resolution.toLowerCase())
  if (price && validRate(m,price)) return price
}

export function estimateSale(m:Model|undefined,resolution:string,duration:number) {
  const price=saleFor(m,resolution)
  if (!price) return
  const quantity=price.billing==='per_second'?duration:1
  if (price.billing==='per_second' && (!Number.isSafeInteger(duration) || duration<=0 || !videoDurations(m).includes(duration))) return
  const total_mu=price.unit_mu*quantity
  if (Number.isSafeInteger(total_mu)) return {price,quantity,total_mu}
}
