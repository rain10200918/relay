// Offline UI checks only. Fulfil every request in-process. No upstream or tenant credentials.
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { chromium } from 'playwright-core'

const root = 'http://127.0.0.1:8810/admin/?lab=1#/'
const order = {
  id: 'x',
  attempt_id: 'try-1',
  status: 'succeeded',
  model: 'seedance-2.6',
  purchase_state: 'open',
  upstream_model: 'KOKO-seedance-2.6',
  beans: '60',
  debit: '',
  refund: '',
  source: '',
  revision: 0,
  currency: 'KOKO_POINTS',
  channel_code: 'POK-02',
  held_mu: 0,
  released_mu: 0,
  charged_mu: 10000000,
  refunded_mu: 0,
  cap_mu: 6000000,
  purchase_mu: 0,
  authorized_mu: 10000000,
  created_at: '2026-12-24T01:15:00Z',
  poll_count: 2,
}
const overview = {
  mode: 'mock',
  dispatch_policy: 'speed',
  channel: {
    code: 'STC-01',
    name: '星创',
    poll_used: 0,
    enabled: true,
    key_limit: 60,
    poll_limit: 120,
    cooldown_s: 0,
    key: 'K-01',
    active: 0,
    capacity: 24,
    held_mu: 0,
    spent_mu: 0,
    approved_mu: 1000000,
  },
  pokoo_channel: {
    code: 'POK-02',
    supplier: 'Pokoo · KOKO',
    alias: 'K-02',
    enabled: true,
    approved_mu: 10000000,
    spent_mu: 1000000,
    held_mu: 3000000,
    occupied: 1,
    max_active: 40,
  },
  stats: { confirming: 0, charged_mu: 10000000, refunded_mu: 0, purchase_mu: 500000 },
  models: [],
  orders: [
    order,
    { ...order, id: 'y', attempt_id: 'try-2', beans: '50', currency: 'HAPPY_BEANS', channel_code: 'STC-01' },
  ],
}
const availability = {
  source: 'snapshot',
  updatedAt: order.created_at,
  windowMinutes: 120,
  bucketMinutes: 10,
  items: Array.from({ length: 9 }, (_, i) => ({
    id: i === 0 ? 'KOKO-seedance-2.6' : 'Pokoo-' + i,
    name: i === 0 ? 'PPseedance-2.6(满血满参)' : '模型 ' + i,
    category: i === 8 ? 'image' : 'video',
    groupTag: i === 7 ? 'HappyWan' : i === 6 ? 'Seedance 2.5' : 'Seedance 2.6',
    platform: i === 0 ? 'seedance-2.6' : '',
    billingMode: 'per_task',
    customerPrice: i === 8 ? 5 : 60,
    approved: i === 0,
    healthStatus: 'ok',
    maintenance: i === 1,
    soldOut: i === 2,
    windowLabel: '近24小时',
    hasSample: true,
    successRate: 99,
    failRate: 1,
    avgDurationSec: 215.5,
    buckets: [{ status: 'ok', hasSample: true }],
    capabilities: { maxRefImages: 16, resolutions: ['720P'], ratios: ['16:9', '9:16'] },
  })),
}
const browser = await chromium.launch(
  process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : { channel: 'chrome' },
)
try {
  const page = await browser.newPage({ viewport: { width: 1440, height: 960 } })
  page.setDefaultTimeout(7000)
  const errors = []
  let mismatch = false
  const quoted = []
  page.on('pageerror', (e) => errors.push(e.message))
  let failed = false
  await page.route('**/*', (r) => {
    const url = new URL(r.request().url())
    if (
      url.origin === 'http://127.0.0.1:8810' &&
      r.request().method() === 'POST' &&
      url.pathname === '/control/quote'
    ) {
      const body = r.request().postDataJSON()
      const m = overview.pokoo_models.find((item) => item.platform === body.platform)
      quoted.push(body)
      const first = overview.models.find((item) => item.platform === body.platform)
      if (!first || body.duration < first.min_duration || body.duration > first.max_duration) {
        errors.push('Unexpected quote for ' + body.platform)
        return r.fulfill({ status: 422, json: {} })
      }
      const data = [
        {
          model: first.model,
          currency: 'HAPPY_BEANS',
          channel_code: 'STC-01',
          amount: String(body.duration * 2),
          cap_mu: body.duration * 20000,
          tier: '720p',
          input_ms: 0,
          billing: 'per_second',
          unit: 2,
          cost_mu: 1000000,
          units: 100,
        },
      ]
      if (m && (!m.durations?.length || m.durations.includes(body.duration))) {
        data.push({
          model: m.model,
          currency: mismatch ? 'HAPPY_BEANS' : 'KOKO_POINTS',
          channel_code: 'POK-02',
          amount: String(m.price),
          cap_mu: m.price * 100000,
          tier: '720p',
          input_ms: 0,
          billing: 'per_video',
          unit: m.price,
          input_basis: 'included',
          input_unit: 0,
          cost_mu: 1000000,
          units: 10,
        })
      }
      return r.fulfill({ json: { data } })
    }
    if (url.origin === 'http://127.0.0.1:8810' && r.request().method() === 'GET') {
      if (url.pathname === '/control/auth/me')
        return r.fulfill({
          json: {
            user: { role: 'admin', enabled: true, name: '离线测试', email: 'offline@example.invalid' },
          },
        })
      if (url.pathname === '/control/overview') return r.fulfill({ json: overview })
      if (url.pathname === '/control/pokoo/availability')
        return failed ? r.fulfill({ status: 503, json: {} }) : r.fulfill({ json: availability })
      if (url.pathname === '/admin/') return r.fulfill({ path: 'dist/index.html' })
      if (/^\/admin\/assets\/[\w.-]+\.(css|js)$/.test(url.pathname))
        return r.fulfill({ path: 'dist' + url.pathname.slice(6) })
      if (url.pathname === '/favicon.ico') return r.fulfill({ status: 204 })
    }
    errors.push('Unexpected request: ' + url.pathname)
    return r.abort()
  })
  async function checkFit() {
    for (const width of [1440, 1280, 1024, 768, 390, 320]) {
      await page.setViewportSize({ width, height: 960 })
      await page.evaluate(
        () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve()))),
      )
      assert.equal(
        await page.evaluate(
          () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
        ),
        0,
        page.url() + ' at ' + width,
      )
      assert.doesNotMatch(await page.locator('body').innerText(), /NaN|undefined|Invalid Date/)
    }
    await page.setViewportSize({ width: 1440, height: 960 })
  }
  await page.goto(root + 'models')
  await page.getByText(/未获取到平台模型状态/).waitFor()
  await page.locator('[data-source=pokoo]').click()
  await page.getByText('Pokoo 历史快照').waitFor()
  await page.waitForSelector('.pokoo-board .cards article')
  assert.equal(await page.locator('.history i').count(), 72)
  await checkFit()
  assert.equal(await page.locator('.types button').count(), 0)
  assert.equal(await page.locator('.families button').count(), 4)
  assert.match(await page.locator('.pokoo-title').innerText(), /8/)
  assert.match(await page.locator('.cards').innerText(), /seedance-2.6/)
  await page.locator('.families button').last().click()
  assert.equal(await page.locator('.cards article').count(), 1)
  await page.locator('.families button').first().click()
  await page.locator('.status-types button').filter({ hasText: '售罄' }).click()
  assert.equal(await page.locator('.cards article').count(), 1)
  await page.locator('.status-types button').first().click()
  await page.locator('.only-approved').click()
  assert.equal(await page.locator('.cards article').count(), 1)
  await page.locator('#model-search').fill('seedance')
  await page.locator('.cards article footer button').first().click()
  await page.waitForSelector('.model-view .pokoo-view')
  assert.match(await page.locator('.model-view').innerText(), /60 积分/)
  await page.reload()
  await page.waitForSelector('.model-view .pokoo-view')
  await checkFit()
  await page.locator('.cards button[aria-expanded=true]').click()
  assert.equal(await page.locator('#model-search').inputValue(), 'seedance')
  assert.equal(await page.locator('.only-approved').getAttribute('aria-pressed'), 'true')
  failed = true
  await page.locator('.source-note button').click()
  await page.waitForSelector('.error-bar')
  assert.equal(await page.locator('.cards article').count(), 1)
  failed = false
  await page.locator('.error-bar button').click()
  await page.locator('.error-bar').waitFor({ state: 'hidden' })
  await page.locator('[data-source=platform]').click()
  await page.waitForSelector('.board:not(.pokoo-board)')
  await page.goto(root + 'ledger')
  await page.waitForSelector('tbody tr')
  assert.match(await page.locator('tbody').innerText(), /60 积分/)
  assert.match(await page.locator('tbody').innerText(), /50 豆/)
  await page.locator('select[aria-label="采购渠道"]').selectOption('POK-02')
  assert.equal(await page.locator('tbody tr').count(), 1)
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    page.getByText('导出筛选结果').click(),
  ])
  const csv = await readFile(await download.path(), 'utf8')
  assert.match(csv, /POK-02.*KOKO_POINTS.*积分/)
  assert.doesNotMatch(csv, /HAPPY_BEANS/)
  await page.getByRole('button', { name: '核账', exact: true }).click()
  assert.match(await page.locator('.bill-form').innerText(), /累计扣款（积分）/)
  await page.keyboard.press('Escape')
  await page.goto(root + 'billing')
  await page.waitForSelector('.kpis')
  assert.match(await page.locator('.kpis').innerText(), /STC-01.*POK-02/s)
  assert.match(await page.locator('.kpis').innerText(), /¥3.00.*¥7.00/s)
  await checkFit()
  const fixtureRoot = '../backend/internal/pokoodata/'
  const feed = JSON.parse(await readFile(fixtureRoot + 'availability.json', 'utf8'))
  const products = new Map([
    ['KOKO-seedance-2.6', 'seedance-2.6'],
    ['KOKO-seedance-2.5-full', 'seedance-2.5'],
    ['KOKO-happywan-FLQZ-720p', 'happywan'],
  ])
  Object.assign(availability, feed, { source: 'snapshot' })
  for (const item of availability.items) {
    item.approved = products.has(item.id)
    item.platform = products.get(item.id)
  }
  await page.goto(root + 'models?source=pokoo')
  await page.waitForSelector('.pokoo-board .cards article')
  await checkFit()
  assert.equal(await page.locator('.families button').count(), 4)
  assert.equal(await page.locator('.local-code').count(), products.size)
  assert.equal(await page.locator('.pokoo-title small').innerText(), String(feed.items.length))
  if (process.env.SCREENSHOTS === '1')
    await page.screenshot({ path: '.run/pokoo-catalog-test.png', fullPage: true })
  await page.locator('[data-model="KOKO-happywan-FLQZ-720p"] footer button').click()
  await page.waitForSelector('.pokoo-view')
  await checkFit()
  assert.match(await page.locator('.pokoo-view').innerText(), /happywan/)
  if (process.env.SCREENSHOTS === '1')
    await page.screenshot({ path: '.run/pokoo-detail-test.png', fullPage: true })
  const catalog = JSON.parse(await readFile(fixtureRoot + 'catalog.json', 'utf8'))
  overview.pokoo_models = catalog.map((m) => ({
    platform: products.get(m.model),
    model: m.model,
    media: 'video',
    name: m.displayName,
    price: m.pricePoints,
    currency: m.currency,
    max_videos: m.maxVideos,
    min_duration: m.minDuration,
    max_duration: m.maxDuration,
    durations: m.durations,
    enabled: true,
    gate: 'enabled',
    channel_code: 'POK-02',
  }))
  overview.models = overview.pokoo_models.map((m) => ({
    ...m,
    name: m.platform,
    model: {
      'seedance-2.5': 'SEEDANCE_25_PER_SECOND',
      'seedance-2.6': 'SEEDANCE_26_SECONDS',
      happywan: 'WAN_HAPPYWAN_SECONDS',
    }[m.platform],
    min_duration: 4,
    durations: undefined,
    price: 2,
    currency: undefined,
    channel_code: 'STC-01',
    unit: '秒',
  }))
  await page.goto(root + 'channels')
  await page.reload()
  await page.waitForSelector('.route-map')
  assert.equal(await page.locator('.route-map tbody tr').count(), 3)
  assert.match(await page.locator('.route-map').innerText(), /速度优先/)
  await checkFit()
  await page.goto(root + 'monitor')
  await page.waitForSelector('.route-map')
  assert.match(await page.locator('.kpis').innerText(), /1 \/ 64/)
  await checkFit()
  await page.goto(root + 'catalog')
  await page.waitForSelector('tbody tr')
  assert.equal(await page.locator('tbody tr').count(), 6)
  await checkFit()
  await page.goto(root + 'quote?platform=seedance-2.5&duration=16&refs=')
  await page.waitForSelector('.result-grid')
  assert.equal(quoted.at(-1).platform, 'seedance-2.5')
  const input = page.locator('select[aria-label="平台模型"]')
  assert.equal(await input.locator('option').count(), 3)
  const time = page.locator('input[aria-label="生成时长"]')
  assert.equal(await time.inputValue(), '16')
  assert.match(await page.locator('.inputs').innerText(), /当前时长已排除该线路/)
  assert.match(await page.locator('.result-grid').innerText(), /32 豆/)
  const byName = (name) => page.getByRole('button', { name, exact: true })
  const pokoo = byName('KOKO-seedance-2.5-full')
  assert.equal(await pokoo.count(), 0)
  await time.fill('15')
  await pokoo.waitFor()
  assert.match(await page.locator('.sim').innerText(), /STC-01.*30 豆.*POK-02.*53 积分/s)
  await pokoo.click()
  assert.match(await page.locator('.result-grid').innerText(), /53 积分.*¥5.30/s)
  await page.getByText('双视频示例').click()
  await page.getByText('参考视频已含在采购价中').waitFor()
  assert.deepEqual(quoted.at(-1).video_ms, [2100, 3200])
  await checkFit()
  await page.getByText('查看路由模拟').click()
  await page.waitForSelector('.result-grid')
  assert.equal(await time.inputValue(), '15')
  assert.match(await page.locator('.result-grid').innerText(), /53 积分/)
  await input.selectOption('happywan')
  await byName('KOKO-happywan-FLQZ-720p').click()
  assert.match(await page.locator('.result-grid').innerText(), /55 积分.*¥5.50/s)
  await input.selectOption('seedance-2.6')
  await byName('KOKO-seedance-2.6').click()
  assert.match(await page.locator('.result-grid').innerText(), /60 积分.*¥6.00/s)
  mismatch = true
  await page.getByText('16 秒', { exact: true }).click()
  await page.waitForSelector('.sim .bad')
  assert.equal(await page.locator('.result-grid').count(), 0)
  assert.deepEqual(errors, [])
  console.log(
    'PASS Pokoo availability, filters, mobile, detail, reload, error fallback, ledger, CSV bill modal and three unified multi-provider quotes',
  )
} finally {
  await browser.close()
}
