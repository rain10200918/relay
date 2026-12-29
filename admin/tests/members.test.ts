import test from 'node:test'
import assert from 'node:assert/strict'
import { adjustment, concurrency, keyStatus, money } from '../src/members.ts'

test('调账将元精确转换为微元，金额只由调账方向决定正负', () => {
  assert.deepEqual(adjustment(' 12.000001 ', 'debit', ' 订单冲正 '), {
    delta_mu: -12000001,
    reason: '订单冲正',
  })
  assert.deepEqual(adjustment('.000001', 'credit', '充值'), { delta_mu: 1, reason: '充值' })
  assert.equal(adjustment('1000000.00', 'credit', '充值')?.delta_mu, 1e12)
  assert.equal(money(-1), '−¥0.000001')
  assert.equal(money(12340000), '¥12.34')
})

test('拒绝零金额、超额、符号、精度溢出和空原因', () => {
  for (const n of ['0', '0.0', '-9', '+20', '20e1', '1000000.000001', '0.0000001', '', 'xx']) {
    assert.equal(adjustment(n, 'credit', '补款'), undefined)
  }
  for (const reason of [' ', '超'.repeat(201)]) assert.equal(adjustment('10', 'debit', reason), undefined)
})

test('并发上限只接受 1 到 10000 的正整数', () => {
  for (const n of ['0', '10001', '1.2', '2e2', '+1', '']) assert.equal(concurrency(n), undefined)
  for (const n of [1, 100, 10000]) assert.equal(concurrency(String(n)), n)
})

test('未吊销的密钥区分停用、有效和过期', () => {
  const expires_at = '2026-01-01T00:00:00Z'
  assert.equal(keyStatus({ enabled: true, expires_at }, Date.parse(expires_at)), '已过期')
  assert.equal(keyStatus({ enabled: true, expires_at }, Date.parse(expires_at) - 1), '已启用')
  assert.equal(keyStatus({ enabled: true, expires_at: null }), '已启用')
  assert.equal(keyStatus({ enabled: false }), '已停用')
})
