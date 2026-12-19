// SPDX-License-Identifier: Apache-2.0
// Serves the production build (dist/) the way `cloud api` should (see
// docs/CONTRACT-ISSUES.md, "Console static files"): strict CSP, SPA fallback,
// immutable caching for hashed assets. API calls go to the in-memory mock.
// Used by `npm run smoke -- --dist` to prove the build runs under the CSP.
//
//   node scripts/serve-dist.mjs [port]
import { createServer } from 'node:http'
import { readFile, stat } from 'node:fs/promises'
import { dirname, extname, join, normalize } from 'node:path'
import { fileURLToPath } from 'node:url'
import { createMock } from '../mock/handlers.ts'

const root = join(dirname(fileURLToPath(import.meta.url)), '..')
const dist = join(root, 'dist')
const port = Number(process.argv[2] ?? 5299)
const mock = createMock()

export const SECURITY_HEADERS = {
  'Content-Security-Policy':
    "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'",
  'X-Content-Type-Options': 'nosniff',
  'Referrer-Policy': 'same-origin',
  'Cross-Origin-Opener-Policy': 'same-origin',
  'Permissions-Policy': 'camera=(), microphone=(), geolocation=()',
}

const TYPES = { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.png': 'image/png' }

createServer(async (req, res) => {
  const url = req.url ?? '/'
  for (const [k, v] of Object.entries(SECURITY_HEADERS)) res.setHeader(k, v)
  if (url === '/__mock/reset') {
    mock.reset()
    res.statusCode = 204
    return res.end()
  }
  if (url.startsWith('/api/') || url.startsWith('/auth/') || (url.startsWith('/setup') && req.method === 'POST')) {
    let body = ''
    for await (const c of req) body += c
    const headers = {}
    for (const [k, v] of Object.entries(req.headers)) headers[k] = Array.isArray(v) ? v.join(', ') : v
    const out = mock.handle({ method: req.method ?? 'GET', url, headers, body: body || undefined })
    res.statusCode = out.status
    for (const [k, v] of Object.entries(out.headers ?? {})) res.setHeader(k, v)
    return res.end(out.body === undefined ? undefined : typeof out.body === 'string' ? out.body : JSON.stringify(out.body))
  }
  const path = normalize(decodeURIComponent(url.split('?')[0])).replace(/^(\.\.[/\\])+/, '')
  let file = join(dist, path)
  if (!file.startsWith(dist)) {
    res.statusCode = 400
    return res.end()
  }
  try {
    if (!(await stat(file)).isFile()) throw new Error('dir')
  } catch {
    if (path.startsWith('/assets/')) {
      res.statusCode = 404
      return res.end('not found')
    }
    file = join(dist, 'index.html') // SPA fallback
  }
  res.setHeader('Content-Type', TYPES[extname(file)] ?? 'application/octet-stream')
  res.setHeader('Cache-Control', file.includes('/assets/') ? 'public, max-age=31536000, immutable' : 'no-cache')
  res.end(await readFile(file))
}).listen(port, () => console.log(`Local: http://localhost:${port}/`))
