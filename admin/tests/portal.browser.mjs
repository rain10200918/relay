// Invoked by TestPricingBrowser on a fresh database only, never on a running project.
import assert from 'node:assert/strict'
import { chromium } from 'playwright-core'
const [, , base, marker] = process.argv
assert.match(base, /^http:\/\/127\.0\.0\.1:\d+$/)
assert.match(marker, /^[a-f0-9-]{36}$/)
assert.equal(await (await fetch(base + '/isolated-pricing-check')).text(), marker)
const browser = await chromium.launch(
  process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : { channel: 'chrome' },
)
try {
  const ctx = await browser.newContext({ viewport: { width: 1440, height: 940 } })
  ctx.setDefaultTimeout(12000)
  const admin = await ctx.newPage(),
    user = await ctx.newPage()
  const errors = []
  for (const page of [admin, user]) {
    page.on('pageerror', (e) => errors.push(e.message))
    page.on('response', (r) => {
      // Reload can revalidate cached bundles and artwork without a response body.
      const path = new URL(r.url()).pathname
      if (
        r.status() === 304 &&
        (path === '/relay.svg' ||
          ['/admin/assets/', '/_nuxt/', '/photos/'].some((prefix) => path.startsWith(prefix)))
      )
        return
      if (!r.ok() && !(r.status() === 401 && r.url().endsWith('/auth/me'))) errors.push([path, r.status()])
    })
  }
  const fill = (page, label, text) => page.getByLabel(label, { exact: true }).fill(text)
  const click = (page, name) => page.getByRole('button', { name, exact: true }).click()
  await user.goto(base + '/#keys')
  await user.getByRole('button', { name: '登录', exact: true }).waitFor()
  const art = user.locator('.access-art')
  const first = await art.getAttribute('src')
  await click(user, '下一张画面')
  await art.evaluate((img) => img.decode())
  assert.notEqual(await art.getAttribute('src'), first)
  await click(user, '上一张画面')
  assert.equal(await art.getAttribute('src'), first)
  const field = user.getByLabel('密码', { exact: true })
  await click(user, '显示密码')
  assert.equal(await field.getAttribute('type'), 'text')
  await click(user, '隐藏密码')
  assert.equal(await field.getAttribute('type'), 'password')
  const initialAdminReads = []
  admin.on('request', (r) => {
    const path = new URL(r.url()).pathname
    if (path.startsWith('/control/')) initialAdminReads.push([r.method(), path])
  })
  await admin.goto(base + '/admin/#/users')
  await admin.getByRole('button', { name: '登录', exact: true }).waitFor()
  assert.deepEqual(initialAdminReads, [['GET', '/control/auth/me']])
  assert.equal((await ctx.cookies()).length, 0)
  const pwd = process.env.RELAY_TEST_ADMIN_PASSWORD
  await fill(admin, '邮箱', process.env.RELAY_TEST_ADMIN_EMAIL)
  await fill(admin, '密码', pwd)
  await click(admin, '登录')
  await admin.getByLabel('搜索用户').waitFor()
  await click(user, '注册账号')
  await fill(user, '显示名', '验收用户')
  await fill(user, '邮箱', 'portal@example.org')
  await fill(user, '密码', pwd)
  await fill(user, '确认密码', pwd)
  await click(user, '创建账号')
  assert.match(await user.getByTestId('secret').innerText(), /^recovery_/)
  await click(user, '我已保存')
  await user.goto(base + '/#keys')
  await click(user, '创建 API Key')
  await fill(user, '名称', '服务调用')
  await click(user, '确认创建')
  const token = await user.getByTestId('secret').innerText()
  assert.match(token, /^rk_/)
  await click(user, '我已保存')
  await user.reload()
  await user.getByText('服务调用', { exact: true }).waitFor()
  assert.equal((await user.locator('body').innerText()).includes(token), false)
  const checkKey = async () =>
    (await fetch(base + '/v1/catalog', { headers: { Authorization: 'Bearer ' + token } })).status
  assert.equal(await checkKey(), 200)
  assert.equal((await ctx.cookies()).filter((c) => c.httpOnly && c.sameSite === 'Strict').length, 2)
  await admin.reload()
  await admin.getByRole('link', { name: '管理', exact: true }).first().click()
  await admin.getByText('服务调用', { exact: true }).waitFor()
  await click(admin, '调整余额')
  await fill(admin, '调整金额（元）', '8.123456')
  await fill(admin, '调账原因', '仅隔离库验收')
  await click(admin, '确认调账')
  await admin.getByText('仅隔离库验收', { exact: true }).waitFor()
  assert.equal((await (await ctx.request.get(base + '/v1/balance')).json()).available_mu, 8123456)
  await click(admin, '吊销')
  const revoked = admin.waitForResponse((r) => r.url().endsWith('/revoke'))
  await click(admin, '确认吊销')
  assert.equal((await revoked).status(), 200)
  assert.equal(await checkKey(), 401)
  await user.goto(base + '/#profile')
  await click(user, '退出登录')
  await user.getByRole('button', { name: '登录', exact: true }).waitFor()
  assert.equal((await ctx.request.get(base + '/v1/auth/me')).status(), 401)
  assert.equal((await ctx.request.get(base + '/control/auth/me')).status(), 200)
  assert.deepEqual(errors, [])
  console.log('Admin login, customer signup, API Key, wallet, revocation and independent logout passed.')
} finally {
  await browser.close()
}
