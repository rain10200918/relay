// Invoked only by TestPricingBrowser, with a fresh DB and no generation route.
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
  const context = await browser.newContext({ viewport: { width: 1440, height: 960 } })
  context.setDefaultTimeout(12000)
  const admin = await context.newPage()
  const user = await context.newPage()
  const errors = []
  for (const page of [admin, user]) page.on('pageerror', (e) => errors.push(e.message))
  await admin.goto(base + '/admin/#/pricing')
  await user.goto(base + '/#models')
  for (const [page, email] of [
    [admin, process.env.RELAY_TEST_ADMIN_EMAIL],
    [user, 'portal@example.org'],
  ]) {
    await page.getByLabel('邮箱', { exact: true }).fill(email)
    await page.getByLabel('密码', { exact: true }).fill(process.env.RELAY_TEST_ADMIN_PASSWORD)
    await page.getByRole('button', { name: '登录', exact: true }).click()
  }
  const card = user.locator('article').filter({ hasText: 'Seedance 2.6' })
  await card.getByText('暂未定价').waitFor()
  const field = admin.getByLabel('通用价单价（元）')
  const override = admin.getByLabel(/^720p单价（元）$/i)
  await field.fill('0.123456')
  await admin.getByRole('group', { name: '通用价计费方式' }).getByText('按秒').click()
  await override.fill('4.23')
  await admin
    .getByRole('group', { name: /^720p计费方式$/i })
    .getByText('按条')
    .click()
  const beans = admin.getByLabel('每元星创豆数')
  const points = admin.getByLabel('每元 Pokoo 积分')
  await admin.getByText('待填豆换算率').first().waitFor()
  await admin.getByText('待填积分换算率').first().waitFor()
  await beans.fill('20')
  await points.fill('10')
  const quotes = admin.getByRole('listitem').filter({ has: admin.locator('[data-label="单次毛利"]') })
  const star = quotes.filter({ hasText: '星创' }).first()
  const pokoo = quotes.filter({ hasText: 'Pokoo' }).first()
  const readMargin = async (row, sale) => {
    const cost = Number((await row.locator('[data-label="单次成本"]').innerText()).replace('¥', ''))
    const profit = Number(
      (await row.locator('[data-label="单次毛利"]').innerText()).replace('¥', '').replace('−', '-'),
    )
    const percent = await row.locator('[data-label="毛利率"]').innerText()
    assert.equal(profit, Number((sale - cost).toFixed(6)))
    assert.equal(percent, ((profit / sale) * 100).toFixed(2) + '%')
  }
  await readMargin(star, 4.23)
  await readMargin(pokoo, 4.23)
  await override.fill('0')
  await star.getByText('—', { exact: true }).waitFor()
  await override.fill('4.23')
  await readMargin(star, 4.23)
  await admin.getByRole('button', { name: '保存换算率', exact: true }).click()
  await admin.getByText('已保存换算率', { exact: true }).waitFor()
  await card.getByText('暂未定价').waitFor()
  const save = async () => {
    const synced = user.waitForResponse((r) => r.url() === base + '/v1/catalog' && r.ok())
    await admin.getByText('保存售价', { exact: true }).click()
    await admin.getByText('已保存', { exact: true }).waitFor()
    const payload = await (await synced).json()
    assert.ok(
      payload.data.every(
        (m) =>
          ![
            'prices',
            'offers',
            'cost',
            'profit',
            'margin',
            'conversions',
            'units_per_yuan',
            'account_name',
            'upstream_id',
          ].some((k) => k in m) && Array.isArray(m.sale_prices),
      ),
    )
  }
  await save()
  await readMargin(star, 4.23)
  await card.getByText('¥4.23/条', { exact: true }).waitFor()
  await card.getByText('¥0.123456/秒', { exact: true }).first().waitFor()
  await card.getByRole('button', { name: /720P/ }).click()
  await card.getByText('¥4.23', { exact: true }).waitFor()
  await card.getByText('编辑草稿').click()
  const estimate = user.getByRole('button', { name: '本次费用预估' })
  await estimate.waitFor()
  assert.equal((await estimate.innerText()).trim(), '¥4.23')
  await admin.reload()
  await override.waitFor()
  assert.equal(await override.inputValue(), '4.23')
  await readMargin(star, 4.23)
  assert.equal(await beans.inputValue(), '20')
  assert.equal(await points.inputValue(), '10')
  assert.doesNotMatch(await user.locator('body').innerText(), /换算率|毛利|采购|积分|星创|Pokoo/)
  await override.fill('')
  await save()
  await user.getByRole('button', { name: /预估.*0\.123456.*秒/ }).waitFor()
  await field.fill('')
  await save()
  await user.getByText('未定价', { exact: true }).first().waitFor()
  await admin.getByRole('button', { name: /GPT Image 2\.6/ }).click()
  await field.fill('0')
  await save()
  await user.goto(base + '/#models')
  await user.getByText('¥0.00/张', { exact: true }).first().waitFor()
  for (const width of [1440, 900, 390]) {
    await admin.setViewportSize({ width, height: 900 })
    assert.equal(
      await admin.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth),
      true,
      'overflow at ' + width,
    )
  }
  assert.deepEqual(errors, [])
  console.log(
    'Pricing UI: persisted and reloaded a video override, refreshed two customer views, inherited per-second rate, withdrew prices, and published free images on isolated DB.',
  )
} finally {
  await browser.close()
}
