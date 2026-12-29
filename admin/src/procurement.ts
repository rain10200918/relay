import type { Rate } from './modelPricing'

export type Currency = 'bean' | 'point' | 'cny'
export type Conversion = { version: number; bean: string; point: string }
export type Tier = {
  resolution: string
  seconds?: number
  currency: Currency
  unit: 'request' | 'second' | 'unknown'
  kind: 'base' | 'with_video' | 'reference_extra' | 'total_seconds'
  amount: string
  label?: string
}
export type Offer = {
  provider: 'pokoo' | 'starcreate'
  source: 'account' | 'public'
  account_id?: string
  account_name?: string
  upstream_id: string
  name: string
  status: string
  observed_at: string
  resolutions: string[]
  durations?: number[]
  min_duration?: number
  max_duration?: number
  max_videos?: number
  video_required?: boolean
  units_per_yuan?: string
  prices: Tier[]
}

export type Scenario = {
  resolution: string
  media: 'image' | 'video'
  seconds: string
  reference: string
  sale: Rate | null | undefined
  fx: Conversion
}
export type Comparison = {
  raw?: string
  basis?: string
  reason?: string
  excluded?: boolean
  cost?: bigint
  profit?: bigint
  margin?: string
}

const names = { bean: '豆', point: '积分', cny: '元' }
const scale = 1_000_000_000_000n
// Preserve decimal provider quotes through multiplication and currency conversion.
// Round only the order total (half up to one microyuan).
function decimal(raw: string) {
  if (!/^\d{1,18}(?:\.\d{1,12})?$/.test(raw)) return
  const [whole, fraction = ''] = raw.split('.')
  return BigInt(whole) * scale + BigInt(fraction.padEnd(12, '0'))
}
export function validFactor(raw: string) {
  return raw === '' || (/^\d{1,9}(?:\.\d{1,6})?$/.test(raw) && decimal(raw)! > 0n)
}
function rounded(a: bigint, b: bigint) {
  return (a + b / 2n) / b
}
function formatted(value: bigint, digits: number, min: number) {
  const raw = (value < 0n ? -value : value).toString().padStart(digits + 1, '0')
  const fraction = raw.slice(-digits).replace(/0+$/, '').padEnd(min, '0')
  return (value < 0n ? '-' : '') + raw.slice(0, -digits) + (fraction ? '.' + fraction : '')
}
export function cash(mu: bigint) {
  return (mu < 0n ? '−¥' : '¥') + formatted(mu < 0n ? -mu : mu, 6, 2)
}

function matchTier(offer: Offer, resolution: string, seconds: number, reference: boolean) {
  const candidates = offer.prices.filter(
    (p) =>
      (p.resolution === '*' || p.resolution.toLowerCase() === resolution.toLowerCase()) &&
      (p.seconds == null || p.seconds === seconds) &&
      (reference ? p.kind !== 'base' : p.kind === 'base'),
  )
  // A duration and a resolution schedule with equal specificity cannot
  // safely substitute for each other. Never pick the cheapest arbitrarily.
  const rank = (p: Tier) => Number(p.resolution !== '*') + Number(p.seconds != null)
  const highest = Math.max(...candidates.map(rank))
  const best = candidates.filter((p) => rank(p) === highest)
  if (best.length < 2) return best[0]
  const first = best[0]
  if (
    best.some(
      (p) =>
        p.kind !== first.kind ||
        p.unit !== first.unit ||
        p.seconds !== first.seconds ||
        p.resolution.toLowerCase() !== first.resolution.toLowerCase(),
    )
  )
    return null
  const cny = best.filter((p) => p.currency === 'cny')
  // A Pokoo quote may give the same price in CNY AND points.
  return cny.length === 1 ? cny[0] : null
}
export function describeTier(tier: Tier, media: Scenario['media']) {
  const amount = decimal(tier.amount)
  const unit =
    tier.unit === 'second' ? '秒' : tier.unit === 'request' ? (media === 'image' ? '张' : '条') : '单位未知'
  return (amount == null ? '—' : formatted(amount, 12, 0)) + names[tier.currency] + '/' + unit
}
function unsupported(reason: string): Comparison {
  return { reason, excluded: true }
}

export function compareOffer(offer: Offer, s: Scenario): Comparison {
  const video = s.media === 'video'
  const seconds = video ? Number(s.seconds) : 1
  const ref = video ? Number(s.reference) : 0
  if (!s.resolution || s.resolution === '*') return { reason: '请选择规格' }
  if (
    offer.resolutions?.length &&
    !offer.resolutions.some((r) => r.toLowerCase() === s.resolution.toLowerCase())
  )
    return unsupported('不支持该分辨率')
  if (video && (!/^\d+$/.test(s.seconds) || seconds < 1 || seconds > 3600))
    return { reason: '请填写输出秒数' }
  if (video && (!/^\d+$/.test(s.reference) || ref > 3600)) return { reason: '请填写参考秒数' }
  if (
    video &&
    (offer.durations?.length
      ? !offer.durations.includes(seconds)
      : seconds < (offer.min_duration || 1) || seconds > (offer.max_duration || 3600))
  )
    return unsupported('不支持该时长')
  if (video && !ref && offer.video_required) return unsupported('需要参考视频')
  if (ref && offer.max_videos === 0) return unsupported('不支持参考视频')
  const base = matchTier(offer, s.resolution, seconds, false)
  const alt = ref ? matchTier(offer, s.resolution, seconds, true) : undefined
  if (alt === null || ((!alt || alt.kind === 'reference_extra') && base === null))
    return { reason: '同档报价有冲突' }
  if (ref && !alt && offer.prices.some((p) => p.kind !== 'base')) return { reason: '该档参考价缺失' }
  if (ref && !alt && offer.max_videos == null) return { reason: '参考视频规则未知' }
  const p = alt && alt.kind !== 'reference_extra' ? alt : base
  if (!p) return { reason: '该档缺报价' }
  if (!offer.resolutions?.length && p.resolution === '*')
    return { raw: describeTier(p, s.media), reason: '适用分辨率未知' }
  const raw =
    describeTier(p, s.media) + (alt?.kind === 'reference_extra' ? ' + ' + describeTier(alt, s.media) : '')
  const amount = decimal(p.amount)
  if (
    amount == null ||
    p.unit === 'unknown' ||
    (!video && p.unit !== 'request') ||
    (p.kind === 'total_seconds' && p.unit !== 'second')
  )
    return { raw, reason: '报价单位待确认' }
  const qty = p.unit === 'second' ? seconds + (p.kind === 'total_seconds' ? ref : 0) : 1
  let total = amount * BigInt(qty)
  let basis = p.unit === 'second' ? qty + ' 秒' : video ? '1 条' : '1 张'
  if (alt?.kind === 'reference_extra') {
    const surcharge = decimal(alt.amount)
    if (alt.unit !== 'second' || alt.currency !== p.currency || surcharge == null)
      return { raw, reason: '附加费待确认' }
    total += surcharge * BigInt(ref)
    basis += ' + 参考 ' + ref + ' 秒'
  } else if (p.kind === 'total_seconds') basis += '（含参考）'
  else if (p.kind === 'with_video') basis += '（参考价档）'
  const native = formatted(total, 12, 0) + names[p.currency]
  const accountFactor =
    p.currency === 'point' && offer.source === 'account' ? decimal(offer.units_per_yuan || '') : undefined
  const factor =
    p.currency === 'cny'
      ? scale
      : accountFactor || (validFactor(s.fx[p.currency]) ? decimal(s.fx[p.currency]) : undefined)
  const note = accountFactor ? ' · 账号换算' : p.currency === 'cny' ? ' · 人民币报价' : ''
  const detail = { raw, basis: basis + ' · ' + native + note }
  if (total !== 0n && !factor) return { ...detail, reason: '待填' + names[p.currency] + '换算率' }
  const cost = total === 0n ? 0n : rounded(total * 1_000_000n, factor!)
  if (!s.sale) return { ...detail, cost, reason: s.sale === null ? '售价格式有误' : '未定价' }
  const sale = BigInt(s.sale.unit_mu) * BigInt(s.sale.billing === 'per_second' ? seconds : 1)
  const profit = sale - cost
  // Gross margin is divided by revenue. Free orders have no defined margin.
  const margin =
    sale > 0n
      ? formatted((profit < 0n ? -1n : 1n) * rounded((profit < 0n ? -profit : profit) * 10000n, sale), 2, 2) +
        '%'
      : undefined
  return { ...detail, cost, profit, margin }
}
