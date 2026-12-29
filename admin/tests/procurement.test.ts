import { test } from 'node:test'
import assert from 'node:assert/strict'
import { cash, compareOffer, validFactor, type Offer, type Scenario, type Tier } from '../src/procurement.ts'

const base: Tier = { currency: 'bean', unit: 'request', amount: '30', resolution: '720p', kind: 'base' }
const offer: Offer = {
  provider: 'starcreate',
  source: 'public',
  upstream_id: 'A',
  name: 'A',
  status: 'unknown',
  observed_at: '',
  resolutions: ['720P', '1080P'],
  min_duration: 2,
  max_duration: 30,
  max_videos: 1,
  prices: [base],
}
const scenario: Scenario = {
  resolution: '720P',
  media: 'video',
  seconds: '10',
  reference: '0',
  sale: { resolution: '*', billing: 'per_second', unit_mu: 500000 },
  fx: { version: 1, bean: '20', point: '10' },
}
const run = (prices: Tier[], trial: Partial<Scenario> = {}, data: Partial<Offer> = {}) =>
  compareOffer({ ...offer, prices, ...data }, { ...scenario, ...trial })

test('按条采购按秒售出，按秒采购按条售出，亏损以收入为分母', () => {
  const result = run([base])
  assert.equal(result.raw, '30豆/条')
  assert.equal(result.cost, 1500000n)
  assert.equal(result.profit, 3500000n)
  assert.equal(result.margin, '70.00%')
  const loss = run([{ ...base, unit: 'second', amount: '3.5' }], {
    sale: { resolution: '720P', billing: 'per_video', unit_mu: 1200000 },
  })
  assert.equal(loss.cost, 1750000n)
  assert.equal(cash(loss.profit!), '−¥0.55')
  assert.equal(loss.margin, '-45.83%')
})
test('账号人民币优先，双币不相加，账号积分换算优先于手填', () => {
  const points: Tier = { ...base, currency: 'point', amount: '35', resolution: '*' }
  const direct: Tier = { ...points, currency: 'cny', amount: '1.1' }
  const privateData: Partial<Offer> = { source: 'account', units_per_yuan: '25', provider: 'pokoo' }
  assert.equal(run([points, direct], {}, privateData).cost, 1100000n)
  assert.equal(run([points], {}, privateData).cost, 1400000n)
  assert.equal(run([points], {}, { provider: 'pokoo' }).cost, 3500000n)
  assert.equal(run([points, { ...direct, amount: '0' }], {}, privateData).cost, 0n)
})
test('先累计采购总量，换算后四舍五入到微元，毛利率保留两位', () => {
  assert.equal(
    run([{ ...base, unit: 'second', amount: '1' }], { fx: { version: 0, bean: '3', point: '' } }).cost,
    3333333n,
  )
  assert.equal(run([{ ...base, amount: '0.00001' }]).cost, 1n)
  assert.equal(run([{ ...base, amount: '0.000009999999' }]).cost, 0n)
  assert.equal(cash(123456789123456789n), '¥123456789123.456789')
  assert.equal(
    run([{ ...base, currency: 'cny', amount: '1' }], {
      sale: { resolution: '*', unit_mu: 3000000, billing: 'per_video' },
    }).margin,
    '66.67%',
  )
})
test('缺换算、缺售价、免费、输入错误、图片按张均有明确语义', () => {
  const unknown = run([base], { fx: { version: 0, bean: '', point: '' } })
  assert.equal(unknown.cost, undefined)
  assert.equal(unknown.profit, undefined)
  assert.ok(unknown.raw)
  for (const rate of ['0', '-1', '0.0000001', '1e3', '0.000', '1000000000'])
    assert.equal(validFactor(rate), false)
  for (const rate of ['', '0.000001', '2.5', '999999999.999999']) assert.ok(validFactor(rate))
  const unset = run([base], { sale: undefined })
  assert.equal(unset.cost, 1500000n)
  assert.equal(unset.profit, undefined)
  assert.equal(run([base], { sale: null }).profit, undefined)
  const image = run([base], {
    media: 'image',
    seconds: '',
    sale: { resolution: '*', billing: 'per_image', unit_mu: 0 },
  })
  assert.equal(image.profit, -1500000n)
  assert.equal(image.margin, undefined)
  assert.equal(run([{ ...base, amount: '0' }], { fx: { bean: '', point: '', version: 0 } }).margin, '100.00%')
})
test('按分辨率和时长精确匹配，不借用其他档位，不换算未知单位', () => {
  assert.equal(run([base], { resolution: '1080P' }).cost, undefined)
  assert.ok(run([base], { resolution: '2K' }).excluded)
  assert.equal(run([base], { seconds: '0' }).cost, undefined)
  assert.ok(run([base], {}, { durations: [4, 8, 12] }).excluded)
  const timed = { ...base, resolution: '*', seconds: 10 }
  assert.equal(run([timed, { ...timed, amount: '2', seconds: 5 }]).cost, 1500000n)
  assert.equal(run([timed], { seconds: '6' }).cost, undefined)
  assert.equal(run([timed, base]).cost, undefined)
  assert.equal(run([{ ...base, unit: 'unknown' }]).cost, undefined)
  assert.equal(run([{ ...base, amount: '-1' }]).cost, undefined)
  assert.equal(run([{ ...base, resolution: '*' }], {}, { resolutions: [] }).cost, undefined)
})
test('参考视频的附加、替代和合并秒数是三种不同的计费方式', () => {
  const ref: Tier = { ...base, unit: 'second', kind: 'reference_extra', amount: '0.8' }
  const trial = { reference: '5' }
  assert.equal(run([base, ref]).cost, 1500000n)
  assert.equal(run([base, ref], trial).cost, 1700000n)
  assert.equal(run([base, { ...ref, kind: 'with_video' }], trial).cost, 400000n)
  const total = run([base, { ...ref, kind: 'total_seconds' }], trial)
  assert.equal(total.cost, 600000n)
  assert.equal(total.profit, 4400000n)
  assert.ok(run([base], trial, { max_videos: 0 }).excluded)
  assert.ok(run([base], {}, { video_required: true }).excluded)
  assert.equal(run([base, { ...ref, resolution: '1080p' }], trial).cost, undefined)
})
