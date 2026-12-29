import type { Offer } from './procurement'

export type Rate = {
  resolution: string
  billing: 'per_video' | 'per_second' | 'per_image'
  unit_mu: number
}
export type AdminModel = {
  id: string
  name: string
  media: 'video' | 'image'
  resolutions: string[]
  customer_resolutions?: string[]
  offers?: Offer[]
  version: number
  updated_at?: string
  rates: Rate[]
}
export type PriceRow = Pick<Rate, 'resolution' | 'billing'> & { price: string }
export const units = { per_video: '条', per_second: '秒', per_image: '张' } as const

// 空值继承，显式输入的零价保留。直接拼接微元位，避开小数乘法误差。
export function parsePrice(raw: string): number | undefined | null {
  const input = raw.trim()
  if (!input) return undefined
  if (!/^(?:\d+|\d*\.\d{1,6})$/.test(input)) return null
  const [whole, fraction = ''] = input.split('.')
  const mu = Number(whole + fraction.padEnd(6, '0'))
  return mu <= 1_000_000_000_000 ? mu : null
}

export function yuan(mu: number): string {
  const fraction = String(mu % 1_000_000)
    .padStart(6, '0')
    .replace(/0+$/, '')
    .padEnd(2, '0')
  return Math.floor(mu / 1_000_000) + '.' + fraction
}

export function pricingRows(model: AdminModel): PriceRow[] {
  const rates = new Map((model.rates ?? []).map((r) => [r.resolution.toLowerCase(), r]))
  const resolutions = new Map([['*', '*']])
  for (const resolution of model.resolutions ?? []) resolutions.set(resolution.toLowerCase(), resolution)
  // 不因渠道规格短暂变化而在保存其他价格时移除已有规则。
  for (const [key, rate] of rates) if (!resolutions.has(key)) resolutions.set(key, rate.resolution)
  const base = model.media === 'image' ? 'per_image' : (rates.get('*')?.billing ?? 'per_video')
  return Array.from(resolutions, ([key, resolution]) => {
    const rate = rates.get(key)
    return { resolution, billing: rate?.billing ?? base, price: rate ? yuan(rate.unit_mu) : '' }
  })
}

// null 标记输入错误，不能被通用价覆盖，更不能提交为清空定价。
export function readRate(row: PriceRow): Rate | undefined | null {
  const amount = parsePrice(row.price)
  return amount == null ? amount : { resolution: row.resolution, billing: row.billing, unit_mu: amount }
}

export function effectiveRate(rows: PriceRow[], row: PriceRow) {
  const rate = readRate(row)
  return rate === undefined && row.resolution !== '*' ? readRate(rows[0]) : rate
}

export function serializeRates(rows: PriceRow[]): Rate[] | null {
  const rates: Rate[] = []
  for (const row of rows) {
    const rate = readRate(row)
    if (rate === null) return null
    if (rate) rates.push(rate)
  }
  return rates
}

export function trialCost(rate: Rate, seconds: string) {
  if (rate.billing !== 'per_second') return rate.unit_mu
  const duration = Number(seconds)
  return /^\d+$/.test(seconds) && duration >= 1 && duration <= 3600 ? rate.unit_mu * duration : null
}
