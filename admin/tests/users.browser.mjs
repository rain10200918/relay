// Read only against an isolated local backend with an existing administrator. Never create an
// operator or customers here. Only login/logout may write session state.
import assert from 'node:assert/strict'
import { chromium } from 'playwright-core'

const email = process.env.RELAY_TEST_ADMIN_EMAIL
const password = process.env.RELAY_TEST_ADMIN_PASSWORD
if (!email || !password) {
  console.log(
    'SKIP user management checks. Set RELAY_TEST_ADMIN_EMAIL and RELAY_TEST_ADMIN_PASSWORD to enable.',
  )
  process.exit(0)
}
const port = process.env.RELAY_DEMO_PORT || '8810'
assert.match(port, /^[1-9][0-9]{0,4}$/)
const origin = 'http://127.0.0.1:' + port
const root = origin + '/admin/#/users'
const browser = await chromium.launch(
  process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : { channel: 'chrome' },
)
try {
  const context = await browser.newContext({ serviceWorkers: 'block' })
  context.setDefaultTimeout(10000)
  const errors = []
  const reads = []
  await context.route('**/*', (route) => {
    const request = route.request()
    const { origin: host, pathname } = new URL(request.url())
    const action = request.method()
    if (
      origin === host &&
      !request.headers().authorization &&
      ((action === 'GET' &&
        (pathname.startsWith('/admin/') ||
          pathname === '/favicon.ico' ||
          pathname === '/control/auth/me' ||
          /^\/control\/users(?:\/[-\w]+)?$/.test(pathname))) ||
        (action === 'POST' && ['/control/auth/login', '/control/auth/logout'].includes(pathname)))
    ) {
      if (pathname.startsWith('/control/users')) reads.push(pathname)
      return route.continue()
    }
    errors.push('Unexpected request: ' + action + ' ' + pathname)
    return route.abort()
  })
  const page = await context.newPage()
  page.on('pageerror', (e) => errors.push(e.message))
  const button = (name) => page.getByRole('button', { name, exact: true })
  const login = button('登录')
  async function fit() {
    for (const width of [1440, 768, 390, 320]) {
      await page.setViewportSize({ width, height: 920 })
      assert.equal(
        await page.evaluate(
          () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
        ),
        0,
        'Overflow at width ' + width,
      )
    }
    await page.setViewportSize({ width: 1440, height: 960 })
  }
  await page.goto(root)
  await login.waitFor()
  assert.equal(reads.length, 0, 'No customer reads before login')
  await fit()
  await button('忘记密码').click()
  await page.getByLabel('恢复码', { exact: true }).waitFor()
  await button('返回登录').click()
  await page.getByLabel('邮箱', { exact: true }).fill(email)
  await page.getByLabel('密码', { exact: true }).fill(password)
  const response = page.waitForResponse((r) => new URL(r.url()).pathname === '/control/users')
  await login.click()
  const result = await response
  assert.equal(result.status(), 200)
  const { data } = await result.json()
  assert.ok(Array.isArray(data) && data.every((u) => u.role === 'customer'))
  await page.getByLabel('搜索用户').waitFor()
  assert.equal(await page.locator('a[href*="/orders"],a[href*="/simulate"]').count(), 0)
  await fit()
  if (data.length) {
    await page.getByLabel('搜索用户').fill(data[0].email)
    const search = page.waitForResponse((r) => new URL(r.url()).searchParams.get('q') === data[0].email)
    await button('搜索').click()
    assert.equal((await search).status(), 200)
    await page.getByRole('link', { name: '管理', exact: true }).first().click()
    await button('调整余额').waitFor()
    await fit()
    for (const name of ['调整余额', '修改上限']) {
      await button(name).click()
      await page.getByRole('dialog').waitFor()
      await fit()
      await button('取消').click()
    }
  } else {
    await page.getByText('还没有注册用户').waitFor()
  }
  const second = await context.newPage()
  await second.goto(root)
  await second.getByLabel('搜索用户').waitFor()
  await page.reload()
  await button('退出登录').waitFor()
  assert.equal(await page.evaluate(() => sessionStorage.getItem('relay.ops')), null)
  await button('退出登录').click()
  await login.waitFor()
  await second.getByRole('button', { name: '登录', exact: true }).waitFor()
  const count = reads.length
  await page.goto(root)
  await login.waitFor()
  assert.equal(reads.length, count, 'No customer reads after logout')
  assert.deepEqual(errors, [])
  console.log('Admin login, session restore, user management, responsive layout and multi-tab logout passed.')
} finally {
  await browser.close()
}
