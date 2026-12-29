import assert from 'node:assert/strict'
import test from 'node:test'
import {
  canReconcile,
  contracts,
  dispatchPolicy,
  matchQuote,
  nativeAmount,
  supportsDuration,
  type Order,
  type Overview,
  type Quote,
} from '../src/domain.ts'
import {
  history,
  modelHealth,
  pokooCards,
  points,
  rate,
  seconds,
  visibleModels,
  type Availability,
  type PokooModel,
} from '../src/pokoo.ts'

const video: PokooModel = {
  id: 'KOKO-seedance-2.6',
  name: '视频标准版',
  groupTag: 'Seedance 2.6',
  platform: 'seedance-2.6',
  category: 'video',
  healthStatus: 'ok',
  customerPrice: 60,
  billingMode: 'per_task',
  approved: true,
}

test('公开列表仅展示三个视频系列，核准、关键词、系列筛选互相独立', () => {
  const both: PokooModel[] = [video, { ...video, id: 'xx', groupTag: 'HappyWan', approved: false }]
  assert.deepEqual(
    visibleModels([
      ...both,
      { ...video, groupTag: 'MAGI-2' },
      { ...video, category: 'image' } as unknown as PokooModel,
    ]),
    both,
  )
  assert.equal(pokooCards(both, 'koko-SEEDANCE', 'Seedance 2.6', true)[0].model, video.id)
  assert.equal(pokooCards(both, 'seedance-2.6', '', false).length, 1)
  assert.equal(pokooCards(both, 'POKOO', '', false).length, 2)
  assert.equal(pokooCards(both, 'xx', '', true).length, 0)
  assert.equal(pokooCards(both, '', 'Wan', false).length, 0)
})

test('维护与售罄优先，缺失统计不展示虚构数据', () => {
  assert.equal(modelHealth({ ...video, maintenance: true }), 'maintenance')
  assert.equal(modelHealth({ ...video, soldOut: true }), 'soldout')
  assert.equal(modelHealth({ ...video, healthStatus: 'warn' }), 'flaky')
  assert.equal(modelHealth({ ...video, healthStatus: 'err' }), 'unavailable')
  assert.equal(modelHealth({ ...video, healthStatus: 'future' }), 'unknown')
  assert.equal(rate(undefined), '—')
  assert.equal(rate(0), '0.00%')
  assert.equal(rate(1), '1.00%')
  assert.equal(seconds(null), '—')
  const chart = history({ windowMinutes: 120, bucketMinutes: 10 } as Availability, {
    ...video,
    buckets: [
      { status: 'ok', hasSample: false },
      { status: 'ok', hasSample: true, successRate: 100, avgSec: 12.5 },
    ],
  })
  assert.equal(chart.length, 12)
  assert.equal(chart[10].status, 'unknown')
  assert.equal(chart[11].status, 'available')
  assert.match(chart[11].title, /100.00%.*12.5 秒/)
})

test('公示积分按次或按秒展示，未知单位不换算', () => {
  assert.equal(points(video), '60 积分 / 次')
  assert.equal(points({ ...video, billingMode: 'per_second', customerPrice: 0.8 }), '0.8 积分 / 秒')
  assert.equal(points({ ...video, billingMode: 'custom' }), '未提供单价')
  assert.equal(points({ ...video, durationPrices: { 10: 60 } }), '分时长报价')
})

test('订单保留供应商原币单位，未知币种拒绝手工核账', () => {
  const row = {
    attempt_id: 'a',
    status: 'succeeded',
    purchase_state: 'open',
    channel_code: 'POK-02',
    currency: 'KOKO_POINTS',
  } as Order
  assert.equal(nativeAmount(row, '6.25'), '6.25 积分')
  assert.equal(nativeAmount({ ...row, currency: 'HAPPY_BEANS' }, '65'), '65 豆')
  assert.equal(nativeAmount(row, ''), '—')
  assert.equal(canReconcile(row), true)
  assert.equal(canReconcile({ ...row, currency: 'unknown' }), false)
  assert.equal(canReconcile({ ...row, currency: undefined }), false)
})

test('同一平台 ID 下按时长、原币、渠道和上游模型匹配采购合同', () => {
  const platform = 'seedance-2.5'
  const model = { platform, media: 'video', max_videos: 10, min_duration: 4, max_duration: 30 }
  const list = contracts({
    channel: { name: '星创', code: 'STC-01' },
    models: [{ ...model, model: 'SEEDANCE_25_PER_SECOND' }],
    pokoo_models: [
      {
        ...model,
        model: 'KOKO-seedance-2.5-full',
        currency: 'KOKO_POINTS',
        channel_code: 'POK-02',
        min_duration: 5,
        durations: [5, 6, 8, 10, 12, 15, 20, 25, 30],
      },
    ],
  } as Overview)
  const quote = {
    model: 'KOKO-seedance-2.5-full',
    currency: 'KOKO_POINTS',
    channel_code: 'POK-02',
    billing: 'per_video',
  } as Quote
  assert.equal(list.length, 2)
  assert.equal(matchQuote(list, quote, 15, 10)?.supplier, 'Pokoo')
  assert.equal(matchQuote(list, quote, 16, 0), undefined)
  assert.equal(matchQuote(list, quote, 15, 11), undefined)
  assert.equal(matchQuote(list, { ...quote, channel_code: 'STC-01' }, 10, 0), undefined)
  assert.equal(matchQuote(list, { ...quote, currency: 'HAPPY_BEANS' }, 10, 0), undefined)
  assert.equal(matchQuote(list, { ...quote, billing: 'per_second' }, 10, 0), undefined)
  assert.equal(
    matchQuote(
      list,
      {
        ...quote,
        model: 'SEEDANCE_25_PER_SECOND',
        channel_code: 'STC-01',
        currency: 'HAPPY_BEANS',
        billing: 'per_second',
      },
      16,
      0,
    )?.supplier,
    '星创',
  )
  assert.ok(supportsDuration(list[0], 4))
  assert.equal(supportsDuration({ ...list[0], min_duration: 2, platform_min_duration: 4 }, 3), false)
  assert.equal(supportsDuration(list[0], 4.5), false)
  assert.equal(supportsDuration(list[0], 31), false)
})
test('调度策略来源于后台，未返回时不推定为成本优先', () => {
  assert.equal(dispatchPolicy('cost').name, '成本优先')
  assert.equal(dispatchPolicy('speed').name, '速度优先')
  assert.equal(dispatchPolicy('balanced').name, '均衡')
  assert.equal(dispatchPolicy().name, '未提供策略')
})
