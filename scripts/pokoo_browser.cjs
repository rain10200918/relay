// Read-only integration checks. Both the customer and operator use the same loopback host.
// No generation, upload or administration writes are allowed by this script.
const { chromium } = require('../customer/node_modules/playwright-core')
const assert = require('node:assert/strict')
const fs = require('node:fs')
const port = process.env.RELAY_DEMO_PORT || '10510'
assert.match(port, /^[1-9][0-9]{0,4}$/)
const base = 'http://127.0.0.1:' + port
const screenshots = port === '12210' ? '.run/real' : port === '10910' ? '.run/guard' : '.run/unified'
const products = [
  ['happywan', 42, 'KOKO-happywan-FLQZ-720p', 3],
  ['seedance-2.6', 27, 'KOKO-seedance-2.6', 3],
  ['seedance-2.5', 27, 'KOKO-seedance-2.5-full', 2],
]
;(async () => {
  const browser = await chromium.launch({
    headless: true,
    executablePath:
      process.env.CHROME_PATH ||
      (process.platform === 'darwin'
        ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
        : undefined),
  })
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 960 } })
    page.setDefaultTimeout(10000)
    const errors = []
    fs.mkdirSync(screenshots, { recursive: true })
    async function capture(name) {
      await page.screenshot({ path: screenshots + '/' + name + '.png', fullPage: true })
      for (const width of [390, 1024, 1440]) {
        await page.setViewportSize({ width, height: 960 })
        await page.evaluate(
          () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))),
        )
        assert.equal(
          await page.evaluate(() => document.documentElement.scrollWidth - innerWidth),
          0,
          name + ' ' + width,
        )
        assert.doesNotMatch(await page.locator('body').innerText(), /NaN|undefined|Invalid Date/)
      }
    }
    await page.route('**/*', (route) => {
      const req = route.request()
      const url = new URL(req.url())
      if (
        url.origin === base &&
        (req.method() === 'GET' ||
          (req.method() === 'POST' && ['/v1/quotes', '/control/quote'].includes(url.pathname)))
      )
        return route.continue()
      errors.push('Unexpected request ' + url.pathname)
      return route.abort()
    })
    page.on('pageerror', (e) => errors.push(e.message))
    page.on('response', (r) => {
      if (r.status() >= 400) errors.push([new URL(r.url()).pathname, r.status()])
    })
    const catalog = page.waitForResponse(base + '/v1/models')
    await page.goto(base + '/?lab=1')
    assert.deepEqual((await (await catalog).json()).data.map((m) => m.id).sort(), [
      'gpt-image-2.6',
      'happywan',
      'seedance-2.5',
      'seedance-2.6',
    ])
    const button = (name) => page.getByRole('button', { name, exact: true })
    const select = button('平台模型')
    const menu = page.getByRole('listbox')
    await select.click()
    await page.getByPlaceholder('搜索模型').waitFor()
    assert.equal(await menu.getByRole('option').count(), 3)
    assert.doesNotMatch(await menu.innerText(), /星创|pokoo|koko|标准线路/i)
    // Re-selecting the active option need not trigger a quote, so test it last.
    const active = await menu.getByRole('option', { selected: true }).getAttribute('data-model')
    const ordered = [...products].sort(([a], [b]) => Number(a === active) - Number(b === active))
    for (const [code, n] of ordered) {
      if (!(await menu.isVisible())) await select.click()
      const q = page.waitForResponse(
        (r) => r.url() === base + '/v1/quotes' && r.request().postDataJSON().model === code,
      )
      await menu.locator('button[data-model="' + code + '"]').click()
      const response = await q
      const body = response.request().postDataJSON()
      assert.equal(body.route_class, 'standard')
      assert.equal(body.duration, 10)
      assert.equal((await response.json()).authorized_mu, 5000000)
      await page
        .getByText(/10 秒 × ¥0.50/)
        .first()
        .waitFor()
      await button('生成时长').click()
      const slider = page.getByRole('slider', { name: '时长滑杆' })
      assert.equal(await slider.getAttribute('min'), '0')
      assert.equal(await slider.getAttribute('max'), String(n - 1))
      assert.equal(await page.getByRole('spinbutton', { name: '秒数' }).inputValue(), '10')
      await page.keyboard.press('Escape')
      await slider.waitFor({ state: 'hidden' })
    }
    await page.getByRole('button', { name: '生成视频', disabled: false }).waitFor()
    await capture('customer')
    await page.goto(base + '/?lab=1#models')
    await page.locator('.model').filter({ hasText: 'seedance-2.5' }).waitFor()
    assert.equal(await page.locator('.model').count(), 4)
    for (const [id, logo] of [
      ['seedance-2.5', 'bytedance.svg'], ['seedance-2.6', 'bytedance.svg'],
      ['happywan', 'wan.png'], ['gpt-image-2.6', 'openai.svg'],
    ]) {
      const icon = page.locator('.model').filter({ hasText: id }).locator('.symbol img')
      assert.equal(await icon.getAttribute('src'), '/model-logos/' + logo)
      await icon.evaluate((img) => img.decode())
    }
    assert.equal(await page.locator('.model').filter({ hasText: ' / 秒' }).count(), 3)
    assert.doesNotMatch(await page.locator('body').innerText(), /星创|pokoo|koko/i)

    const admin = base + '/admin/?lab=1#/'
    await page.goto(admin + 'channels')
    await page.waitForSelector('.route-map')
    assert.equal(await page.locator('.route-map tbody tr').count(), 3)
    assert.match(await page.locator('.route-map').innerText(), port === '12210' ? /成本优先/ : /成本优先|速度优先|均衡/)
    await capture('channels')
    await page.goto(admin + 'monitor')
    await page.waitForSelector('.poll-chart')
    await capture('monitor')
    for (const [code, , upstream, n] of products) {
      const rows = page.waitForResponse(
        (r) => r.url() === base + '/control/quote' && r.request().postDataJSON().platform === code,
      )
      await page.goto(admin + 'quote?platform=' + code + '&duration=15&refs=2100,3200')
      const data = (await (await rows).json()).data
      assert.equal(data.length, n)
      assert.deepEqual([...new Set(data.map((row) => row.channel_code))].sort(), ['POK-02', 'STC-01'])
      const pick = page.getByRole('button', { name: upstream, exact: true })
      await pick.click()
      assert.match(await page.locator('.result-grid').innerText(), /积分.*¥/s)
      assert.match(await page.locator('.sim').innerText(), /豆/)
    }
    await capture('quote')
    await page.getByText('16 秒', { exact: true }).click()
    await page.getByText(/当前时长已排除该线路/).waitFor()
    await page.waitForSelector('.result-grid')
    assert.equal(await page.locator('.sim button').filter({ hasText: 'KOKO-' }).count(), 0)
    assert.match(await page.locator('.result-grid').innerText(), /豆/)
    assert.deepEqual(errors, [])
    console.log(
      'PASS unified models, common customer quote, mixed-currency procurement, 2.5 route constraints, channels and monitoring',
    )
  } finally {
    await browser.close()
  }
})().catch((e) => {
  console.error(e)
  process.exitCode = 1
})
