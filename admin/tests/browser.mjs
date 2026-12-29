// Read-only run against the Go server and its isolated local StarCreate adapter.
import assert from 'node:assert/strict'
import { chromium } from 'playwright-core'

const root = 'http://127.0.0.1:8810/admin/#/'
const browser = await chromium.launch(
  process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : { channel: 'chrome' },
)
try {
  const page = await browser.newPage({ viewport: { width: 1440, height: 960 } })
  const failures = []
  page.on('pageerror', (e) => failures.push(e.message))
  page.on('response', (r) => {
    if (!r.ok() && r.status() >= 400) failures.push(r.url() + ' ' + r.status())
  })
  page.setDefaultTimeout(7000)
  await page.goto(root + 'models')
  await page.waitForSelector('.cards article')
  assert.equal(await page.locator('.cards article').count(), 6)
  assert.equal(await page.locator('.history i').count(), 72)
  await page.locator('.types button').last().click()
  assert.equal(await page.locator('.cards article').count(), 2)
  await page.locator('.types button').first().click()
  await page.locator('.page-controls button').last().click()
  await page.locator('.cards article button').first().click()
  await page.waitForSelector('.model-view')
  await page.goBack()
  assert.match(await page.locator('.page-controls').innerText(), /2 \/ 3/)
  await page.locator('#global-search').fill('gpt-image')
  assert.equal(await page.locator('.cards article').count(), 1)
  await page.goto(root + 'quote')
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
        await page.evaluate(() => document.documentElement.scrollWidth - innerWidth),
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
