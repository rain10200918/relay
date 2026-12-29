import assert from 'node:assert/strict'
import test from 'node:test'
import { accountState, catalogSummary, credentialError, type Account } from '../src/channelAccounts.ts'
import type { PublicItem } from '../src/publicStatus.ts'

const account: Account = {
  id: 'id',
  name: '账户',
  provider: 'starcreate',
  mask: '••••',
  syncing: false,
  authenticated: false,
  checkedAt: '2026-01-01T00:00:00Z',
}

const model: PublicItem = {
  id: 'ModelID',
  platform: 'seedance-2.6',
  name: 'Seedance',
  media: 'video',
  status: 'unknown',
}

test('保存前限制别名和密钥格式，错误提示不复述输入', () => {
  const value = 'x'.repeat(12)
  assert.equal(credentialError('a'.repeat(40), value), '')
  assert.equal(credentialError('a', 'x'.repeat(512)), '')
  for (const alias of ['', 'a'.repeat(41), 'a' + value]) {
    const error = credentialError(alias, value)
    assert.ok(error)
    assert.ok(!error.includes(value))
  }
  for (const rejected of ['x'.repeat(11), 'x'.repeat(513), 'Bearer ' + value, '🚧' + value, value + '\na']) {
    assert.ok(credentialError('a', rejected))
  }
})

test('公开目录和未知状态不代表密钥验证成功或渠道不可用', () => {
  const result: Account = { ...account, items: [model], catalogSource: 'public' }
  assert.equal(accountState(result).label, '密钥未验证')
  assert.equal(catalogSummary(result), '公示型号 1 · 状态未知 1')
  assert.equal(
    catalogSummary({ ...result, items: [{ ...model, catalogAvailable: true }] }),
    '公示型号 1 · 目录可用 1',
  )
  assert.equal(accountState({ ...result, errors: ['余额读取失败'] }).tone, 'bad')
})

test('区分账户部分同步、未知型号、零余额和同步中', () => {
  const result: Account = {
    ...account,
    authenticated: true,
    balance: { amount: '0', unit: '豆' },
    items: [model, { ...model, id: model.id.toLowerCase(), status: 'available' }],
    catalogSource: 'account',
  }
  assert.equal(accountState(result).label, '已验证')
  assert.equal(catalogSummary(result), '账户型号 2 · 可用 1 · 状态未知 1')
  assert.equal(accountState({ ...result, errors: ['目录异常'] }).tone, 'warn')
  assert.equal(catalogSummary({ ...result, syncing: true }), '正在读取模型')
  assert.equal(accountState({ ...result, syncing: true }).label, '同步中')
})
