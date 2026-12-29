export interface Channel {
  code: string
  name: string
  enabled: boolean
  active: number
  capacity: number
  poll_used: number
  poll_limit: number
  key_limit: number
  key: string
  bucket: string
  checked_at: string
  approved_mu: number
  held_mu: number
  spent_mu: number
  cooldown_s: number
}

export const statuses = {
  available: '可用',
  flaky: '波动',
  unavailable: '不可用',
  maintenance: '维护中',
  unknown: '暂无数据',
}
export const gates = {
  enabled: '已接入',
  review: '待复核',
  blocked: '已阻断',
  unbound: '未绑定',
}

export interface Model {
  model: string
  name: string
  platform: string
  media: 'video' | 'image'
  resolution: string
  price: number
  unit: string
  max_images: number
  max_videos: number
  max_audios: number
  min_duration: number
  max_duration: number
  platform_min_duration?: number
  platform_max_duration?: number
  durations?: number[]
  currency?: string
  channel_code?: string
  aspect_ratios: string[]
  status: keyof typeof statuses
  enabled: boolean
  gate: keyof typeof gates
  total: number
  success: number
  failed: number
  avg_seconds: number
  history: (keyof typeof statuses)[]
}

export const taskStatus = {
  queued: '排队中',
  processing: '生成中',
  confirming: '受理不明',
  transferring: '转存中',
  succeeded: '已交付',
  failed: '已失败',
  canceled: '已取消',
}
export const purchaseStatus = { open: '待核账', confirmed: '已确认', none: '未采购' }
export interface Order {
  id: string
  model: string
  operation: 'video' | 'image_generation'
  aspect_ratio: string
  resolution: string
  duration: number
  status: keyof typeof taskStatus
  stage: string
  created_at: string
  authorized_mu: number
  held_mu: number
  charged_mu: number
  released_mu: number
  refunded_mu: number
  cancel_requested: boolean
  failure?: { code: string; message: string }
  attempt_id: string
  upstream_model: string
  upstream_id: string
  attempt_state: string
  beans: string
  currency?: string
  channel_code?: string
  cap_mu: number
  purchase_mu: number
  purchase_state: keyof typeof purchaseStatus
  poll_count: number
  debit: string
  refund: string
  revision: number
  source: string
}
export const policies = {
  cost: { name: '成本优先', description: '优先采用折算采购成本更低的可用线路' },
  speed: { name: '速度优先', description: '优先采用预计更早交付的可用线路' },
  balanced: { name: '均衡', description: '综合比较折算采购成本和预计交付时间' },
}
export const dispatchPolicy = (code?: keyof typeof policies) =>
  (code && policies[code]) || { name: '未提供策略', description: '按后台配置自动调度' }
export type PerformanceData = Pick<Model, 'success' | 'failed' | 'avg_seconds' | 'history' | 'total'>
export interface PlatformModel extends PerformanceData {
  code: string
  name: string
  media: Model['media']
  available?: boolean
}

export interface Overview {
  platform_models?: PlatformModel[]
  dispatch_policy?: keyof typeof policies
  mode: 'mock' | 'live'
  poll_history?: { at: number; count: number }[]
  channel: Channel
  models: Model[]
  pokoo_models?: Model[]
  pokoo_channel?: {
    code: string
    supplier: string
    alias: string
    enabled: boolean
    approved_mu: number
    spent_mu: number
    held_mu: number
    occupied: number
    max_active: number
  } | null
  orders: Order[]
  stats: {
    total: number
    success: number
    failed: number
    confirming: number
    charged_mu: number
    purchase_mu: number
    refunded_mu: number
  }
}

export const currency = (mu: number) =>
  !Number.isFinite(mu)
    ? '未采集'
    : '¥' +
      (mu / 1e6).toLocaleString('zh-CN', {
        minimumFractionDigits: 2,
        maximumFractionDigits: 6,
      })
export const percent = (num: number, total: number) => (total ? ((num / total) * 100).toFixed(2) + '%' : '—')
export const short = (id: string) => (id.length > 18 ? id.slice(0, 9) + '…' + id.slice(-5) : id)
export const time = (value: string) =>
  value && !value.startsWith('0001') ? new Date(value).toLocaleString('zh-CN', { hour12: false }) : '尚未校验'
export const isEnd = (o: Order) => ['succeeded', 'failed', 'canceled'].includes(o.status)
export const isException = (o: Order) => ['failed', 'confirming'].includes(o.status)
// Rows from the original one-provider deployment predate both metadata fields.
export function nativeUnit(o: Order) {
  if (o.currency === 'KOKO_POINTS') return '积分'
  if (o.currency === 'HAPPY_BEANS' || (o.currency === undefined && !o.channel_code)) return '豆'
  return ''
}
export const nativeAmount = (o: Order, amount: string) =>
  amount ? amount + ' ' + (nativeUnit(o) || o.currency || '未知单位') : '—'
export const canReconcile = (o: Order) =>
  !!o.attempt_id && isEnd(o) && o.purchase_state !== 'none' && !!nativeUnit(o)
export const budget = (c: Pick<Channel, 'approved_mu' | 'spent_mu' | 'held_mu'>) =>
  c.approved_mu - c.spent_mu - c.held_mu

// Provider account totals, once per funding pool and never once per model.
export function channelTotals({ channel: s, pokoo_channel: p }: Overview) {
  return {
    codes: p ? s.code + ' / ' + p.code : s.code,
    active: s.active + (p?.occupied ?? 0),
    capacity: s.capacity + (p?.max_active ?? 0),
    free:
      (s.enabled ? Math.max(0, s.capacity - s.active) : 0) +
      (p?.enabled ? Math.max(0, p.max_active - p.occupied) : 0),
    available: budget(s) + (p ? budget(p) : 0),
    held: s.held_mu + (p?.held_mu ?? 0),
    approved: s.approved_mu + (p?.approved_mu ?? 0),
    enabled: Number(!!s.enabled) + Number(!!p?.enabled),
    count: p ? 2 : 1,
  }
}

// Compare decimal bean amounts exactly, without converting provider strings to floats.
export function checkBill(debit: string, refund: string, source: string) {
  if (!source.trim()) return '请填写原始账单凭证号'
  const amount = /^\d{1,15}(?:\.\d{1,6})?$/
  if (!amount.test(debit) || !amount.test(refund))
    return '扣款和退回金额请填写非负数，整数至多 15 位，小数至多 6 位'
  const scaled = (value: string) => {
    const [whole, fraction = ''] = value.split('.')
    return BigInt(whole + fraction.padEnd(6, '0'))
  }
  if (scaled(refund) > scaled(debit)) return '累计退回不能超过累计扣款'
  return ''
}

export interface Quote {
  channel_code?: string
  currency?: string
  model: string
  amount: string
  cap_mu: number
  tier: string
  input_ms: number
  billing: 'per_second' | 'per_video' | 'per_request'
  rule?: { unit: number; input_unit?: number; input_basis?: string }
  unit?: number
  input_unit?: number
  input_basis?: string
  cost_mu?: number
  units?: number
}
// Each row represents one provider contract, including fixed and time-based
// variants. The customer-facing platform ID can have several rows.
export function contracts(info: Overview) {
  return [
    ...info.models.map((m) => ({
      ...m,
      supplier: info.channel.name,
      channel_code: m.channel_code || info.channel.code,
      currency: m.currency || 'HAPPY_BEANS',
      points: false,
    })),
    ...(info.pokoo_models ?? []).map((m) => ({
      ...m,
      supplier: 'Pokoo',
      channel_code: m.channel_code || '',
      currency: m.currency,
      points: true,
    })),
  ]
}
export type Contract = ReturnType<typeof contracts>[number]
export function supportsDuration(m: Model, seconds: number) {
  if (m.media === 'image') return seconds === 0
  return (
    Number.isInteger(seconds) &&
    seconds >= (m.platform_min_duration ?? 0) &&
    seconds <= (m.platform_max_duration ?? m.max_duration) &&
    seconds >= m.min_duration &&
    seconds <= m.max_duration &&
    (!m.durations?.length || m.durations.includes(seconds))
  )
}

export function matchQuote(rows: Contract[], quote: Quote, seconds: number, videoCount: number) {
  const matches = rows.filter(
    (r) =>
      r.model === quote.model &&
      (!quote.channel_code || r.channel_code === quote.channel_code) &&
      supportsDuration(r, seconds) &&
      r.max_videos >= videoCount &&
      (r.points
        ? r.currency === 'KOKO_POINTS' && quote.currency === r.currency && quote.billing === 'per_video'
        : r.currency === 'HAPPY_BEANS' && (quote.currency === r.currency || quote.currency === undefined)),
  )
  return matches.length === 1 ? matches[0] : undefined
}
export const billingNames = { per_second: '按秒', per_video: '按条', per_request: '按次' }

export function referenceSeconds(ms: number, basis?: string) {
  if (basis === 'ceil_each') return Math.ceil(ms / 1000)
  if (basis === 'actual_total') return ms / 1000
  return 0
}

export function beans(value: string) {
  return String(value)
    .replace(/(\.\d*?[1-9])0+$/, '$1')
    .replace(/\.0+$/, '')
}

// Unit prices use up to six decimals. Keep line items exact even for millisecond billing.
export function subtotal(unit: number, quantity: number) {
  const price = BigInt(unit.toFixed(6).replace('.', ''))
  const units = BigInt(quantity.toFixed(3).replace('.', ''))
  const amount = (price * units).toString().padStart(10, '0')
  return beans(amount.slice(0, -9) + '.' + amount.slice(-9))
}

export function mediaLabel(media: string) {
  return media === 'video' ? '视频' : media === 'image' ? '图片' : media === 'audio' ? '音频' : '未采集'
}
export function listedPrice(m: Contract) {
  const unit = m.currency === 'KOKO_POINTS' ? '积分' : m.currency === 'HAPPY_BEANS' ? '豆' : m.currency
  if (!unit || !m.unit || !(m.price > 0)) return '未采集'
  return m.price + ' ' + unit + ' / ' + m.unit
}

export const availabilityLabels = { available: '可用', unavailable: '不可用', unknown: '待确认' }
export function availability(value?: boolean, stale = false): keyof typeof availabilityLabels {
  if (stale || typeof value !== 'boolean') return 'unknown'
  return value ? 'available' : 'unavailable'
}

// Only the server knows whether the tenant has an active sales binding and an eligible route.
// A catalog entry, or a successful delivery in the past, cannot establish current availability.
export function platformCards(info: Overview, query: string, stale = false) {
  const routes = contracts(info)
  const needle = query.trim().toLowerCase()
  return (info.platform_models ?? []).flatMap((platform) => {
    const bindings = routes.filter((r) => r.platform === platform.code)
    const keys = [
      platform.code,
      platform.name,
      ...bindings.flatMap((r) => [r.supplier, r.channel_code, r.model]),
    ]
    if (!keys.some((key) => key?.toLowerCase().includes(needle))) return []
    const channels = [...new Set(bindings.map((r) => r.channel_code))].map((code) => {
      const rows = bindings.filter((r) => r.channel_code === code)
      return {
        code,
        name: rows[0].supplier,
        enabled: rows.filter((r) => r.enabled === true).length,
        total: rows.length,
      }
    })
    return [
      {
        platform,
        bindings,
        channels,
        model: platform.code,
        name: platform.name || platform.code,
        media: platform.media,
        status: availability(platform.available, stale),
      },
    ]
  })
}
