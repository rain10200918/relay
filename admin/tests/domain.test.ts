import assert from 'node:assert/strict'
import test from 'node:test'
import {
  subtotal,
  channelTotals,
  type Overview,
  beans,
  referenceSeconds,
  canReconcile,
  currency,
  checkBill,
  platformCards,
  listedPrice,
  contracts,
  percent,
  budget,
  type Channel,
  type Order,
} from '../src/domain.ts'

test('原币扣退按字符串比对，缺证、负值、过度退豆及指数记法都拒绝', () => {
  assert.ok(checkBill('55', '0', ' '))
  assert.ok(checkBill('55', '55.000001', 'A'))
  assert.ok(checkBill('10', '-1', 'B'))
  assert.ok(checkBill('1e6', '0', 'B'))
  assert.equal(checkBill('2.42', '2.4200', 'C'), '')
})
test('微元展示不丢尾数，缺样本不伪造成功率', () => {
  assert.equal(currency(411400), '¥0.4114')
  assert.equal(currency(1), '¥0.000001')
  assert.equal(currency(5800000), '¥5.80')
  assert.equal(percent(0, 0), '—')
  assert.equal(percent(2, 3), '66.67%')
  assert.equal(budget({ approved_mu: 20, spent_mu: 12, held_mu: 10 } as Channel), -2)
})
test('模型可用性按平台目录读取，支持跨渠道搜索，最近没有订单也可接单', () => {
  const info = {
    channel: { code: 'STC', name: '星创' },
    platform_models: [
      { code: 'seedance', name: 'Seedance', media: 'video', available: true, total: 0 },
      { code: 'gpt', name: 'GPT', media: 'image', available: false, total: 8, success: 8 },
    ],
    models: [
      { platform: 'seedance', model: 'SEEDANCE_26', enabled: true, unit: '秒', price: 3 },
      { platform: 'seedance', model: 'SEEDANCE_ALT', enabled: false },
      { platform: '', model: 'not-bound', enabled: false },
    ],
    pokoo_models: [
      {
        platform: 'seedance',
        model: 'KOKO-26',
        channel_code: 'POK',
        enabled: true,
        currency: 'KOKO_POINTS',
        price: 60,
        unit: '条',
      },
    ],
  } as unknown as Overview
  const rows = platformCards(info, '')
  assert.deepEqual(
    rows.map((row) => row.status),
    ['available', 'unavailable'],
  )
  assert.deepEqual(
    rows[0].channels.map((c) => [c.enabled, c.total]),
    [
      [1, 2],
      [1, 1],
    ],
  )
  for (const q of ['  seedance_26  ', '星创', 'pokoo', 'KOKO-26', 'POK']) {
    assert.deepEqual(platformCards(info, q), [rows[0]])
  }
  assert.equal(platformCards(info, 'not-bound').length, 0)
  assert.deepEqual(
    platformCards(info, '', true).map((row) => row.status),
    ['unknown', 'unknown'],
  )
  assert.deepEqual(platformCards({ ...info, platform_models: undefined }, ''), [])
  assert.deepEqual(contracts(info).map(listedPrice), ['3 豆 / 秒', '未采集', '未采集', '60 积分 / 条'])
})
test('仅有采购记录的终态任务可核账', () => {
  const row = { attempt_id: 'A', status: 'succeeded', purchase_state: 'open' } as Order
  assert.equal(canReconcile(row), true)
  assert.equal(canReconcile({ ...row, status: 'confirming' }), false)
  assert.equal(canReconcile({ ...row, purchase_state: 'none' }), false)
  assert.equal(canReconcile({ ...row, status: 'failed', purchase_state: 'confirmed' }), true)
})
test('双视频分别进位，原币小计保留小数精度', () => {
  assert.equal(beans('41.140000'), '41.14')
  assert.equal(beans('40.000000'), '40')
  assert.equal(subtotal(2.42, referenceSeconds(2100, 'ceil_each')), '7.26')
  assert.equal(subtotal(2.42, referenceSeconds(3200, 'ceil_each')), '9.68')
  assert.equal(subtotal(0.000001, referenceSeconds(1, 'actual_total')), '0.000000001')
})

test('账户资金和在途按独立池合计，暂停的渠道不增加可用名额', () => {
  const overview = {
    channel: {
      code: 'STC-01',
      enabled: true,
      active: 2,
      capacity: 6,
      held_mu: 25,
      spent_mu: 15,
      approved_mu: 100,
    },
    pokoo_channel: {
      code: 'POK-02',
      enabled: false,
      occupied: 1,
      max_active: 10,
      held_mu: 80,
      spent_mu: 100,
      approved_mu: 200,
    },
  } as Overview
  assert.deepEqual(channelTotals(overview), {
    codes: 'STC-01 / POK-02',
    count: 2,
    enabled: 1,
    active: 3,
    capacity: 16,
    free: 4,
    held: 105,
    approved: 300,
    available: 80,
  })
  assert.equal(channelTotals({ ...overview, pokoo_channel: null }).available, 60)
})
