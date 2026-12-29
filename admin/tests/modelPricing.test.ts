import assert from 'node:assert/strict'
import test from 'node:test'
import {
  effectiveRate,
  parsePrice,
  pricingRows,
  serializeRates,
  trialCost,
  yuan,
  type AdminModel,
} from '../src/modelPricing.ts'

const model: AdminModel = {
  id: 'test',
  name: 'Video',
  media: 'video',
  version: 1,
  resolutions: ['480p', '720p', '1080p'],
  rates: [
    { resolution: '*', billing: 'per_second', unit_mu: 100005 },
    { resolution: '720p', billing: 'per_video', unit_mu: 0 },
  ],
}

test('人民币按字符串换算成微元，区分留空、零价、越界和精度错误', () => {
  assert.equal(parsePrice('  '), undefined)
  assert.equal(parsePrice('0'), 0)
  assert.equal(parsePrice('.000001'), 1)
  assert.equal(parsePrice(' 00.100005 '), 100005)
  for (const mu of [0, 1, 999_999, 12_000_001, 999_999_999_999, 1_000_000_000_000]) {
    assert.equal(parsePrice(yuan(mu)), mu)
  }
  assert.equal(yuan(100000), '0.10')
  for (const raw of ['-1', '-0', '.', '1.', '2.0000001', '1e2', '1,000', '1000000.000001', 'Infinity']) {
    assert.equal(parsePrice(raw), null)
  }
})

test('分辨率可覆盖通用计费方式与价格，清空后恢复继承，错误值不允许保存', () => {
  const rows = pricingRows(model)
  assert.deepEqual(serializeRates(rows), model.rates)
  assert.deepEqual(effectiveRate(rows, rows[1]), model.rates[0])
  assert.deepEqual(effectiveRate(rows, rows[2]), model.rates[1])
  rows[2].price = '1.2345678'
  assert.equal(effectiveRate(rows, rows[2]), null)
  assert.equal(serializeRates(rows), null)
  rows[2].price = ''
  assert.deepEqual(effectiveRate(rows, rows[2]), model.rates[0])
  rows[0].price = ''
  assert.equal(effectiveRate(rows, rows[2]), undefined)
  assert.deepEqual(serializeRates(rows), [])
})

test('未配置的图片不默认免费，保留已有规格且忽略大小写差异', () => {
  const image = pricingRows({ ...model, media: 'image', resolutions: [], rates: [] })
  assert.deepEqual(image, [{ resolution: '*', billing: 'per_image', price: '' }])
  assert.deepEqual(serializeRates(image), [])
  const rows = pricingRows({ ...model, resolutions: ['1080P', '1080p'] })
  assert.deepEqual(
    rows.map((r) => r.resolution),
    ['*', '1080p', '720p'],
  )
  assert.deepEqual(serializeRates(rows), model.rates)
})

test('试算按秒乘时长，按条按张固定费用', () => {
  assert.equal(trialCost(model.rates[0], '10'), 1000050)
  assert.equal(trialCost(model.rates[0], '1.5'), null)
  assert.equal(trialCost(model.rates[0], '0'), null)
  assert.equal(trialCost(model.rates[0], '3601'), null)
  assert.equal(trialCost(model.rates[1], '10'), 0)
  assert.equal(trialCost({ resolution: '*', billing: 'per_image', unit_mu: 20 }, ''), 20)
})
