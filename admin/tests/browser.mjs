// Read-only run against the Go server and its isolated local StarCreate adapter.
import assert from 'node:assert/strict'
import { chromium } from 'playwright-core'

const email = process.env.RELAY_TEST_ADMIN_EMAIL
const password = process.env.RELAY_TEST_ADMIN_PASSWORD
if (!email || !password) {
  console.log(
    'SKIP admin lab browser checks. Set RELAY_TEST_ADMIN_EMAIL and RELAY_TEST_ADMIN_PASSWORD to enable.',
  )
  process.exit(0)
}
const port = process.env.RELAY_DEMO_PORT || '8810'
assert.match(port, /^[1-9][0-9]{0,4}$/)
const root = `http://127.0.0.1:${port}/admin/?lab=1#/`
const browser = await chromium.launch(
  process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : { channel: 'chrome' },
)
try {
  const page = await browser.newPage({ viewport: { width: 1440, height: 960 } })
  const failures = []
  const login = await page.request.post(new URL('/control/auth/login', root).href, {
    data: { email, password },
    headers: { Origin: new URL(root).origin },
    maxRedirects: 0,
  })
  assert.equal(login.status(), 200, 'Test administrator login failed')
  page.on('pageerror', (e) => failures.push(e.message))
  page.on('response', (r) => {
    if (!r.ok() && r.status() >= 400) failures.push(r.url() + ' ' + r.status())
  })
  page.setDefaultTimeout(7000)
  const overview = page.waitForResponse((r) => r.url().endsWith('/control/overview'))
  await page.goto(root + 'models')
  const data = await (await overview).json()
  await page.waitForSelector('.cards article')
  const cards = page.locator('.cards article')
  const products = data.platform_models
  assert.ok(products.length > 0 && products.length <= 6)
  assert.equal(await page.locator('aside .active').innerText(), '模型状态')
  assert.equal(await page.locator('.head-dark').count(), 0)
  assert.equal(await cards.count(), products.length)
  assert.equal(await page.locator('.history i').count(), 12 * products.length)
  for (const product of products) {
    const row = cards.filter({ has: page.getByRole('button', { name: product.code, exact: true }) })
    assert.equal(await row.locator('.badge').innerText(), product.available ? '可用' : '不可用')
    if (!product.total) assert.match(await row.innerText(), /暂无完结订单/)
  }
  await page.locator('.types button').last().click()
  assert.equal(await cards.count(), products.filter((m) => m.media === 'image').length)
  await page.locator('.types button').first().click()
  await page.locator('#model-search').fill('gpt-image')
  await page.locator('[data-model="gpt-image-2.6"] footer button').click()
  await page.waitForSelector('.model-view')
  assert.equal(await cards.count(), 1)
  await page.reload()
  await page.waitForSelector('.route-detail')
  assert.equal(await page.locator('#model-search').inputValue(), 'gpt-image')
  await page.locator('button[aria-expanded="true"]').click()
  await page.locator('.model-view').waitFor({ state: 'hidden' })
  await page.locator('[aria-label="清空搜索"]').click()
  await page.locator('.time-range button').last().click()
  await page.waitForSelector('.cards .recent')
  assert.equal(await cards.count(), products.length)
  await page.goto(root + 'quote?platform=seedance-2.5&duration=10&refs=2100,3200')
  await page.waitForSelector('.result-grid')
  assert.match(await page.locator('.result-grid').innerText(), /411,400/)
  const body = await page.locator('.sim').innerText()
  assert.match(body, /7\.26/)
  assert.match(body, /9\.68/)
  await page.goto(root + 'simulate')
  const selected = () => page.locator('.selected-row button').innerText()
  assert.equal(await selected(), 'SEEDANCE_26_SECONDS')
  await page.getByText('16 秒', { exact: true }).click()
  assert.equal(await selected(), 'SEEDANCE_26_V3')
  await page.locator('select').selectOption('gpt-image-2.6')
  assert.equal(await selected(), 'gpt-image-2.6')
  await page.locator('select').selectOption('happywan')
  assert.equal(await selected(), 'WAN_HAPPYWAN_SECONDS')
  for (const width of [1440, 1280, 1024, 768, 390, 320]) {
    await page.setViewportSize({ width, height: 960 })
    for (const name of [
      '',
      'channels',
      'account',
      'catalog',
      'monitor',
      'billing',
      'ledger',
      'exceptions',
      'orders',
      'models',
      'models/STARCREATE_V1',
      'quote',
    ]) {
      await page.goto(root + name)
      if (name === 'quote') await page.waitForSelector('.result-grid')
      await page.evaluate(
        () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))),
      )
      assert.equal(
        await page.evaluate(
          () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
        ),
        0,
        name + ' at ' + width,
      )
      assert.doesNotMatch(await page.locator('body').innerText(), /NaN|undefined|Invalid Date/)
    }
  }
  assert.deepEqual(failures, [])
  console.log('运营后台模型、试算和 6 种屏宽检查通过')
} finally {
  await browser.close()
}
