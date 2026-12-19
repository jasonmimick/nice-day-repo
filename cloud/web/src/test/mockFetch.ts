// SPDX-License-Identifier: Apache-2.0
// Routes fetch() to the in-memory mock API, recording every request.
import { createMock, type Mock } from '../../mock/handlers'

export interface Recorded {
  method: string
  url: string
  headers: Record<string, string>
  body?: string
}

export function mockFetch(opts: { signedIn?: boolean } = {}): { mock: Mock; calls: Recorded[]; fetch: typeof fetch } {
  const mock = createMock(opts)
  const calls: Recorded[] = []
  const f = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url
    const headers: Record<string, string> = {}
    for (const [k, v] of Object.entries((init?.headers ?? {}) as Record<string, string>)) headers[k.toLowerCase()] = v
    const rec: Recorded = { method: init?.method ?? 'GET', url, headers, body: init?.body as string | undefined }
    calls.push(rec)
    const out = mock.handle({ method: rec.method, url, headers, body: rec.body })
    const body = out.body === undefined ? null : typeof out.body === 'string' ? out.body : JSON.stringify(out.body)
    return new Response(out.status === 204 ? null : body, { status: out.status, headers: out.headers })
  }) as typeof fetch
  return { mock, calls, fetch: f }
}
