// SPDX-License-Identifier: Apache-2.0
// Smoke test: starts `vite --mode mock`, drives headless Chromium through every
// screen at phone and desktop widths, fails on console errors, page errors, or
// horizontal overflow at 375px. With --screenshots, writes PNGs to screenshots/.
// With --dist, serves the production build under the strict CSP (serve-dist.mjs)
// instead of the Vite dev server, so CSP violations fail the run.
//
// Browser: $CHROME_PATH, else /usr/bin/google-chrome, else Playwright's own
// Chromium (`npx playwright install chromium`).
import { spawn } from 'node:child_process'
import { existsSync, mkdirSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright-core'

const root = join(dirname(fileURLToPath(import.meta.url)), '..')
const shots = process.argv.includes('--screenshots')
const useDist = process.argv.includes('--dist')
const port = Number(process.env.PORT ?? 5199)
const base = `http://localhost:${port}`

const pages = [
  ['overview', '/'],
  ['fleets', '/fleets'],
  ['fleet-detail', '/fleets/ci-linux'],
  ['nodes', '/nodes'],
  ['node-detail', '/fleets/ci-linux/nodes/ci-linux-03'],
  ['review', '/review'],
  ['policy-org', '/policy'],
  ['policy-fleet', '/fleets/ci-linux/policy'],
  ['audit', '/audit'],
  ['members', '/members'],
  ['api-keys', '/api-keys'],
  ['sso', '/settings/sso'],
  ['billing', '/billing'],
  ['setup', '/setup'],
]

function startServer() {
  const [cmd, args] = useDist
    ? [process.execPath, [join(root, 'scripts', 'serve-dist.mjs'), String(port)]]
    : [join(root, 'node_modules', '.bin', 'vite'), ['--mode', 'mock', '--port', String(port), '--strictPort']]
  const p = spawn(cmd, args, {
    detached: true,
    cwd: root,
    env: { ...process.env, VITE_CONFIG_NATIVE_IGNORE_WARNING: 'true' },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  return new Promise((resolve, reject) => {
    const t = setTimeout(() => reject(new Error('vite did not start')), 30000)
    p.stdout.on('data', (d) => {
      if (String(d).includes('Local')) {
        clearTimeout(t)
        resolve(p)
      }
    })
    p.stderr.on('data', (d) => process.stderr.write(d))
    p.on('exit', (c) => reject(new Error('vite exited ' + c)))
  })
}

function browserPath() {
  if (process.env.CHROME_PATH) return process.env.CHROME_PATH
  if (existsSync('/usr/bin/google-chrome')) return '/usr/bin/google-chrome'
  return undefined
}

const failures = []
const server = await startServer()
const browser = await chromium.launch({ executablePath: browserPath(), args: ['--no-sandbox'] })
try {
  if (shots) mkdirSync(join(root, 'screenshots'), { recursive: true })
  for (const [w, h, tag] of [
    [375, 812, 'mobile'],
    [1280, 860, 'desktop'],
  ]) {
    const ctx = await browser.newContext({ viewport: { width: w, height: h }, deviceScaleFactor: 1 })
    ctx.setDefaultTimeout(15000)
    const page = await ctx.newPage()
    const errors = []
    page.on('console', (m) => m.type() === 'error' && errors.push(m.text()))
    page.on('pageerror', (e) => errors.push(String(e)))
    await page.request.get(base + '/__mock/reset').catch(() => {})

    // Modal states are shot at the viewport (what a phone shows); a full-page
    // shot of a fixed overlay puts the sticky header in the middle of the image.
    const check = async (name, { viewportOnly = false } = {}) => {
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
      if (overflow > 1) failures.push(`${tag}/${name}: horizontal overflow ${overflow}px`)
      if (errors.length) failures.push(`${tag}/${name}: ${errors.splice(0).join(' | ')}`)
      if (shots) await page.screenshot({ path: join(root, 'screenshots', `${name}-${w}.png`), fullPage: !viewportOnly })
    }

    for (const [name, path] of pages) {
      await page.goto(base + path, { waitUntil: 'networkidle' })
      await page.waitForSelector('#page-title')
      await check(name)
    }

    // Flows: open the nav on mobile, enroll a node, the tow confirmation, sign in.
    if (tag === 'mobile') {
      await page.goto(base + '/', { waitUntil: 'networkidle' })
      await page.getByRole('button', { name: 'Menu' }).click()
      await check('menu-open')
    }
    await page.goto(base + '/fleets/laptops/enroll', { waitUntil: 'networkidle' })
    await page.getByLabel('Node name').fill('build-07')
    await page.getByRole('button', { name: 'Enroll and show token' }).click()
    await page.getByText('Shown once.').waitFor()
    await check('enroll-token')

    await page.goto(base + '/fleets/laptops/policy', { waitUntil: 'networkidle' })
    await page.getByRole('radio', { name: /^Tow/ }).check()
    await page.getByRole('button', { name: 'Save policy' }).click()
    await page.getByRole('dialog').waitFor()
    await check('tow-confirm', { viewportOnly: true })
    await page.getByRole('button', { name: 'Cancel' }).click()

    await page.goto(base + '/api-keys', { waitUntil: 'networkidle' })
    await page.getByRole('button', { name: 'New key' }).click()
    await page.getByLabel('Name').fill('terraform-ci')
    await page.getByRole('button', { name: 'Create and show key' }).click()
    await page.getByText('Shown once.').waitFor()
    await check('api-key-once')

    // sign out, then the sign-in screen
    await page.goto(base + '/', { waitUntil: 'networkidle' })
    if (tag === 'mobile') await page.getByRole('button', { name: 'Menu' }).click()
    await page.getByRole('button', { name: 'Sign out' }).click()
    await page.getByLabel('Work email').waitFor()
    await check('login')
    await page.getByLabel('Work email').fill('jamie@acme.example')
    await page.getByRole('button', { name: 'Continue' }).click()
    await page.getByText('Check your email').waitFor()
    await check('login-check-email')
    // SSO path: the mock IdP redirects back to a sign-in link, whose landing
    // page (D-22) only signs in when its form is posted.
    await page.getByRole('button', { name: 'Use a different email' }).click()
    await page.getByLabel('Work email').fill('pat@sso.example')
    await page.getByRole('button', { name: 'Continue' }).click()
    await page.waitForURL('**/auth/magic/**')
    await page.getByRole('button', { name: 'Continue' }).click()
    await page.waitForSelector('text=Disk reclaimed')
    await ctx.close()
  }
} finally {
  await browser.close()
  try {
    process.kill(-server.pid, 'SIGTERM')
  } catch {
    server.kill()
  }
}

if (failures.length) {
  console.error('SMOKE FAILED\n' + failures.join('\n'))
  process.exit(1)
}
console.log(`smoke ok${useDist ? ' against dist/ under the production CSP' : ''}${shots ? ' (screenshots in screenshots/)' : ''}`)
