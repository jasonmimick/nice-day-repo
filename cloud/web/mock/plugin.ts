// SPDX-License-Identifier: Apache-2.0
// Vite dev-server plugin: serves the in-memory mock API (handlers.ts) on the same
// origin as the console, so `npm run dev:mock` needs no backend.
import type { IncomingMessage, ServerResponse } from 'node:http'
import type { Plugin } from 'vite'
import { createMock } from './handlers.ts'

function readBody(req: IncomingMessage): Promise<string> {
  return new Promise((resolve, reject) => {
    let data = ''
    req.setEncoding('utf8')
    req.on('data', (c: string) => {
      data += c
      if (data.length > 1 << 20) reject(new Error('body too large'))
    })
    req.on('end', () => resolve(data))
    req.on('error', reject)
  })
}

export function mockApi(): Plugin {
  const mock = createMock({ signedIn: process.env.MOCK_SIGNED_OUT ? false : true })
  return {
    name: 'niceday-mock-api',
    configureServer(server) {
      server.middlewares.use(async (req: IncomingMessage, res: ServerResponse, next: () => void) => {
        const url = req.url ?? '/'
        const isApi = url.startsWith('/api/') || url.startsWith('/auth/') || url === '/healthz' || (url.startsWith('/setup') && req.method === 'POST')
        if (url === '/__mock/reset') {
          mock.reset()
          res.statusCode = 204
          return res.end()
        }
        if (!isApi) return next()
        try {
          const body = req.method === 'GET' || req.method === 'HEAD' ? undefined : await readBody(req)
          const headers: Record<string, string | undefined> = {}
          for (const [k, v] of Object.entries(req.headers)) headers[k.toLowerCase()] = Array.isArray(v) ? v.join(', ') : v
          const out = mock.handle({ method: req.method ?? 'GET', url, headers, body })
          res.statusCode = out.status
          for (const [k, v] of Object.entries(out.headers ?? {})) res.setHeader(k, v)
          if (out.body === undefined) return res.end()
          res.end(typeof out.body === 'string' ? out.body : JSON.stringify(out.body))
        } catch (e) {
          res.statusCode = 500
          res.end(String(e))
        }
      })
    },
  }
}
