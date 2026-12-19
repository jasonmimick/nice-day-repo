// SPDX-License-Identifier: Apache-2.0
// Live smoke: drives headless Chromium through the production console served
// by a real `cloud all` (not the mock), at 375px. Signs in by following a
// magic link (its landing page POSTs the confirm form, D-22), then opens every
// screen and fails on console errors, page errors (CSP violations included),
// failed API calls, or horizontal overflow. Used by scripts/e2e.sh.
//
//   NICEDAY_BASE=http://127.0.0.1:18462 NICEDAY_LINK=<magic link> \
//   NICEDAY_FLEET=ci NICEDAY_NODE=build-07 node scripts/smoke-live.mjs
//
// Browser: $CHROME_PATH, else /usr/bin/google-chrome, else Playwright's Chromium.
import { existsSync } from 'node:fs'
import { chromium } from 'playwright-core'

const base = process.env.NICEDAY_BASE
const link = process.env.NICEDAY_LINK
const fleet = process.env.NICEDAY_FLEET ?? 'ci'
const node = process.env.NICEDAY_NODE ?? 'build-07'
if (!base || !link) {
  console.error('set NICEDAY_BASE and NICEDAY_LINK')
  process.exit(2)
}

const pages = [
  ['overview', '/'],
  ['fleets', '/fleets'],
  ['fleet-detail', `/fleets/${fleet}`],
  ['nodes', '/nodes'],
  ['node-detail', `/fleets/${fleet}/nodes/${node}`],
  ['review', '/review'],
  ['policy-org', '/policy'],
  ['policy-fleet', `/fleets/${fleet}/policy`],
  ['audit', '/audit'],
  ['members', '/members'],
  ['api-keys', '/api-keys'],
  ['sso', '/settings/sso'],
  ['billing', '/billing'],
]

const exe = process.env.CHROME_PATH ?? (existsSync('/usr/bin/google-chrome') ? '/usr/bin/google-chrome' : undefined)
const browser = await chromium.launch({ executablePath: exe, args: ['--no-sandbox'] })
const failures = []
try {
  const ctx = await browser.newContext({ viewport: { width: 375, height: 812 }, deviceScaleFactor: 1 })
  ctx.setDefaultTimeout(15000)
  const page = await ctx.newPage()
  const errors = []
  page.on('console', (m) => m.type() === 'error' && errors.push(m.text()))
  page.on('pageerror', (e) => errors.push(String(e)))
  page.on('response', (r) => {
    if (r.url().includes('/api/') && r.status() >= 400) errors.push(`${r.status()} ${r.request().method()} ${new URL(r.url()).pathname}`)
  })
  const check = async (name) => {
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
    if (overflow > 1) failures.push(`${name}: horizontal overflow ${overflow}px at 375px`)
    if (errors.length) failures.push(`${name}: ${errors.splice(0).join(' | ')}`)
  }

  // Sign in: the link's GET is a confirm page; its form POST sets the session.
  await page.goto(link, { waitUntil: 'load' })
  await page.getByRole('button', { name: 'Continue' }).click()
  await page.waitForURL((u) => !u.pathname.startsWith('/auth/')).catch(async (e) => {
    throw new Error(`sign-in did not leave ${page.url()}: ${(await page.textContent('body'))?.slice(0, 300)} (${e.message})`)
  })
  await page.waitForSelector('#page-title')
  await check('sign-in')

  for (const [name, path] of pages) {
    await page.goto(base + path, { waitUntil: 'networkidle' })
    await page.waitForSelector('#page-title')
    if (page.url().includes('/login')) failures.push(`${name}: bounced to /login`)
    await check(name)
  }
  // The node reported: its name shows on the node screen.
  await page.goto(base + `/fleets/${fleet}/nodes/${node}`, { waitUntil: 'networkidle' })
  if (!(await page.getByText(node).first().isVisible())) failures.push('node-detail: node name not shown')
  await ctx.close()
} finally {
  await browser.close()
}
if (failures.length) {
  console.error('LIVE SMOKE FAILED\n' + failures.join('\n'))
  process.exit(1)
}
console.log(`live smoke ok: ${pages.length} screens at 375px against ${base} under the production CSP`)
