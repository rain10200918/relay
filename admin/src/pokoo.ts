import type { Model } from './domain'

interface Bucket {
  startIso?: string
  endIso?: string
  hasSample?: boolean
  status?: string
  successRate?: number | null
  avgSec?: number | null
}

interface Capabilities {
  resolutions?: string[]
  ratios?: string[]
  minDuration?: number
  maxDuration?: number
  durations?: number[]
  maxRefImages?: number
  maxRefVideos?: number
  maxRefAudios?: number
  maxRefTotal?: number
  promptLimit?: number
}

export interface PokooModel {
  id: string
  name: string
  category: 'video'
  platform?: string
  groupTag?: string
  billingMode?: string
  customerPrice?: number | null
  durationPrices?: Record<string, number>
  capabilities?: Capabilities
  approved?: boolean
  healthStatus?: string
  maintenance?: boolean
  maintenanceNote?: string
  soldOut?: boolean
  isBusy?: boolean
  isHighQueue?: boolean
  isPeakCongested?: boolean
  windowLabel?: string
  hasSample?: boolean
  successRate?: number | null
  failRate?: number | null
  avgDurationSec?: number | null
  buckets?: Bucket[]
}

export interface Availability {
  source: 'snapshot' | 'public'
  updatedAt: string
  windowMinutes: number
  bucketMinutes: number
  items: PokooModel[]
}

export type Health = Model['status'] | 'soldout'

export function health(status?: string): Health {
  switch (status) {
    case 'ok':
      return 'available'
    case 'warn':
      return 'flaky'
    case 'err':
      return 'unavailable'
    case 'maintenance':
      return 'maintenance'
    case 'soldout':
    case 'sold_out':
      return 'soldout'
    default:
      return 'unknown'
  }
}

export function modelHealth(m: PokooModel): Health {
  if (m.maintenance) return 'maintenance'
  if (m.soldOut) return 'soldout'
  return health(m.healthStatus)
}

const families = ['Seedance 2.6', 'Seedance 2.5', 'HappyWan']
export function visibleModels(items: PokooModel[]) {
  return items
    .filter(
      (m) => m && m.category === 'video' && typeof m.id === 'string' && m.id && families.includes(series(m)),
    )
    .sort(
      (a, b) =>
        Number(b.approved === true) - Number(a.approved === true) ||
        families.indexOf(series(a)) - families.indexOf(series(b)),
    )
}

export function pokooCards(items: PokooModel[], query: string, family: string, approvedOnly: boolean) {
  const needle = query.trim().toLowerCase()
  return items
    .filter(
      (m) =>
        (!approvedOnly || m.approved === true) &&
        (!family || family === series(m)) &&
        [m.id, m.name, m.approved ? m.platform : '', series(m), 'Pokoo KOKO'].some((v) =>
          v?.toLowerCase().includes(needle),
        ),
    )
    .map((pokoo) => ({
      name: series(pokoo),
      model: pokoo.id,
      media: pokoo.category,
      status: modelHealth(pokoo),
      pokoo,
    }))
}

export const series = (m: PokooModel) => m.groupTag?.trim() || ''

export function points(m: PokooModel) {
  const unit = m.billingMode === 'per_second' ? '秒' : m.billingMode === 'per_task' ? '次' : ''
  if (Object.keys(m.durationPrices ?? {}).length) return '分时长报价'
  if (
    !unit ||
    typeof m.customerPrice !== 'number' ||
    !Number.isFinite(m.customerPrice) ||
    m.customerPrice < 0
  )
    return '未提供单价'
  return m.customerPrice + ' 积分 / ' + unit
}

export function rate(value?: number | null) {
  return typeof value === 'number' && value >= 0 && value <= 100 ? value.toFixed(2) + '%' : '—'
}

export function seconds(value?: number | null) {
  return typeof value === 'number' && value > 0 && Number.isFinite(value) ? value.toFixed(1) + ' 秒' : '—'
}

export function clock(value?: string, full = false) {
  if (!value || !Number.isFinite(Date.parse(value))) return '—'
  const d = new Date(value)
  return full
    ? d.toLocaleString('zh-CN', { hour12: false })
    : d.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })
}

export function history(data: Availability, model: PokooModel) {
  const count = data.windowMinutes / data.bucketMinutes
  if (!Number.isInteger(count) || count <= 0 || count > 144) return []
  const buckets = model.buckets ?? []
  return Array.from({ length: count }, (_, i) => {
    const item = buckets[i + buckets.length - count]
    const status = item?.hasSample === false ? 'unknown' : health(item?.status)
    const label =
      item?.startIso && item.endIso
        ? clock(item.startIso) + ' – ' + clock(item.endIso)
        : (count - i) * data.bucketMinutes + ' 至 ' + (count - i - 1) * data.bucketMinutes + ' 分钟前'
    const title =
      status === 'unknown'
        ? '暂无数据'
        : '成功率 ' + rate(item.successRate) + ' · 平均 ' + seconds(item.avgSec)
    return { status, title: label + ' · ' + title }
  })
}
