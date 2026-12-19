// SPDX-License-Identifier: Apache-2.0
import { describe, expect, it, vi } from 'vitest'
import { ApiError, buildUrl, createClient, fillPath, isSafeRedirect } from './client'
import { mockFetch } from '../test/mockFetch'

describe('fillPath', () => {
  it('fills and encodes path params', () => {
    expect(fillPath('/api/v1/orgs/{org}/fleets/{fleet}', { org: 'acme', fleet: 'ci' })).toBe('/api/v1/orgs/acme/fleets/ci')
    expect(fillPath('/x/{a}', { a: 'a/b?c#d' })).toBe('/x/a%2Fb%3Fc%23d')
  })
  it('refuses missing, empty and dot segments', () => {
    expect(() => fillPath('/x/{a}', {})).toThrow(/missing/)
    expect(() => fillPath('/x/{a}', { a: '' })).toThrow(/missing/)
    expect(() => fillPath('/x/{a}', { a: '..' })).toThrow(/invalid/)
    expect(() => fillPath('/x/{a}', { a: '.' })).toThrow(/invalid/)
  })
})

describe('buildUrl', () => {
  it('skips empty query values', () => {
    expect(buildUrl('', '/a', undefined, { x: 1, y: undefined, z: '', w: 'a b' })).toBe('/a?x=1&w=a+b')
  })
})

describe('client', () => {
  it('GETs with credentials, no CSRF header and no body', async () => {
    const { calls, fetch } = mockFetch()
    const api = createClient({ fetch })
    const me = await api.get('/api/v1/me')
    expect(me.org.slug).toBe('acme')
    expect(calls[0]!.method).toBe('GET')
    expect(calls[0]!.headers['x-niceday-csrf']).toBeUndefined()
    expect(calls[0]!.body).toBeUndefined()
  })

  it('sends JSON content type and the CSRF header on mutations', async () => {
    const { calls, fetch, mock } = mockFetch()
    const api = createClient({ fetch })
    api.setCsrf(mock.csrf)
    await api.post('/api/v1/orgs/{org}/fleets', { path: { org: 'acme' }, body: { slug: 'gpu', name: 'GPU boxes' } })
    const c = calls.at(-1)!
    expect(c.method).toBe('POST')
    expect(c.headers['content-type']).toBe('application/json')
    expect(c.headers['x-niceday-csrf']).toBe(mock.csrf)
    expect(JSON.parse(c.body!)).toEqual({ slug: 'gpu', name: 'GPU boxes' })
  })

  it('a mutation without CSRF is rejected by the server and surfaces as ApiError', async () => {
    const { fetch } = mockFetch()
    const api = createClient({ fetch })
    const e = await api.del('/api/v1/orgs/{org}/fleets/{fleet}', { path: { org: 'acme', fleet: 'laptops' } }).catch((x: unknown) => x)
    expect(e).toBeInstanceOf(ApiError)
    expect((e as ApiError).status).toBe(403)
    expect((e as ApiError).requestId).toMatch(/^mock-/)
  })

  it('returns undefined for 204', async () => {
    const { fetch, mock } = mockFetch()
    const api = createClient({ fetch })
    api.setCsrf(mock.csrf)
    await expect(api.post('/api/v1/orgs/{org}/fleets/{fleet}/nodes/{node}/revoke', { path: { org: 'acme', fleet: 'ci-linux', node: 'ci-linux-01' } })).resolves.toBeUndefined()
  })

  it('maps error bodies and calls onUnauthorized on 401', async () => {
    const onUnauthorized = vi.fn()
    const { fetch } = mockFetch({ signedIn: false })
    const api = createClient({ fetch, onUnauthorized })
    const e = (await api.get('/api/v1/me').catch((x: unknown) => x)) as ApiError
    expect(e.status).toBe(401)
    expect(e.code).toBe('unauthorized')
    expect(onUnauthorized).toHaveBeenCalledOnce()
  })

  it('another org slug is 404 (tenant comes from the credential)', async () => {
    const { fetch } = mockFetch()
    const api = createClient({ fetch })
    const e = (await api.get('/api/v1/orgs/{org}/fleets', { path: { org: 'someone-else' } }).catch((x: unknown) => x)) as ApiError
    expect(e.status).toBe(404)
  })

  it('handles non-JSON error bodies', async () => {
    const fetch = (async () => new Response('<html>bad gateway</html>', { status: 502, statusText: 'Bad Gateway' })) as typeof globalThis.fetch
    const api = createClient({ fetch })
    const e = (await api.get('/api/v1/me').catch((x: unknown) => x)) as ApiError
    expect(e.status).toBe(502)
    expect(e.code).toBe('http_502')
    expect(e.message).toBe('Bad Gateway')
  })

  it('never writes to web storage', async () => {
    const set = vi.spyOn(Storage.prototype, 'setItem')
    const { fetch, mock } = mockFetch()
    const api = createClient({ fetch })
    const me = await api.get('/api/v1/me')
    api.setCsrf(me.csrf)
    await api.post('/api/v1/orgs/{org}/api-keys', { path: { org: 'acme' }, body: { name: 'k', role: 'viewer', expires_in_seconds: 3600 } })
    expect(set).not.toHaveBeenCalled()
    expect(document.cookie).not.toContain(mock.csrf)
  })
})

describe('isSafeRedirect', () => {
  const o = 'https://app.example'
  it('allows https and same-origin http', () => {
    expect(isSafeRedirect('https://idp.example/authorize?x=1', o)).toBe(true)
    expect(isSafeRedirect('/auth/magic/x', o)).toBe(true)
    expect(isSafeRedirect('http://localhost:5173/x', 'http://localhost:5173')).toBe(true)
  })
  it('refuses script and data URLs and cross-origin http', () => {
    expect(isSafeRedirect('javascript:alert(1)', o)).toBe(false)
    expect(isSafeRedirect('JaVaScRiPt:alert(1)', o)).toBe(false)
    expect(isSafeRedirect('data:text/html,<script>alert(1)</script>', o)).toBe(false)
    expect(isSafeRedirect('http://evil.example/', o)).toBe(false)
  })
})
