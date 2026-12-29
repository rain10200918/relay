import { test } from 'node:test'
import assert from 'node:assert/strict'
import { authorized, data, endSession, operator, refresh, request } from '../src/control.ts'
import type { User } from '../src/members.ts'

test('未登录、客户或停用账号都不会发起管理业务请求', async (t) => {
  const send = t.mock.method(globalThis, 'fetch', async () => {
    throw new Error('unexpected request')
  })
  for (const user of [undefined, { role: 'customer', enabled: true }, { role: 'admin', enabled: false }]) {
    operator.value = user as User | undefined
    assert.equal(authorized.value, false)
    await assert.rejects(request('users'), { status: 401 })
    await assert.rejects(request('auth/password', true, {}), { status: 401 })
    await refresh(true)
  }
  assert.equal(send.mock.callCount(), 0)
  endSession(false)
})

test('管理端使用同源 cookie，未写入 Bearer，401 后清除会话和业务数据', async (t) => {
  const send = t.mock.method(
    globalThis,
    'fetch',
    async () => new Response('{"error":{"message":"会话已失效"}}', { status: 401 }),
  )
  operator.value = { role: 'admin', enabled: true } as User
  data.value = { models: [], orders: [] } as any
  await assert.rejects(request('users/test/update', true, { enabled: true }), { status: 401 })
  const [url, init] = send.mock.calls[0].arguments
  assert.equal(url, '/control/users/test/update')
  assert.equal(init.credentials, 'same-origin')
  assert.equal(init.cache, 'no-store')
  assert.equal(new Headers(init.headers).get('Authorization'), null)
  assert.equal(new Headers(init.headers).get('Content-Type'), 'application/json')
  assert.equal(authorized.value, false)
  assert.equal(data.value, undefined)
})

test('退出后到达的旧会话响应不能恢复登录或污染下一次会话', async (t) => {
  let reply: (value: Response) => void
  t.mock.method(globalThis, 'fetch', () => new Promise<Response>((resolve) => (reply = resolve)))
  operator.value = { role: 'admin', enabled: true, id: 'first' } as User
  const stale = request('users')
  endSession(false)
  operator.value = { role: 'admin', enabled: true, id: 'second' } as User
  reply!(new Response('{"data":[]}'))
  await assert.rejects(stale, /会话已变更/)
  assert.equal(operator.value.id, 'second')
  endSession(false)
})
