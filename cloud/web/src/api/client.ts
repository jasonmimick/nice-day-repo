// SPDX-License-Identifier: Apache-2.0
// Thin typed fetch wrapper over the types generated from api/openapi.yaml
// (`npm run gen:api`). Paths, path/query params, bodies and responses are all
// checked against the contract at compile time.
//
// Session rules (docs/ARCHITECTURE.md, Identity and access): the session is an
// HttpOnly cookie the browser sends by itself; we never see or store it. Mutations
// send `Content-Type: application/json` and `X-Niceday-CSRF`, whose value comes from
// GET /api/v1/me and is kept only in memory (never web storage).
import type { components, paths } from './schema'

export type Schemas = components['schemas']
export type Method = 'get' | 'post' | 'put' | 'patch' | 'delete'

type Op<P extends keyof paths, M extends Method> = NonNullable<paths[P][M]>

/** Paths that define method M. */
export type PathsFor<M extends Method> = {
  [P in keyof paths]: [NonNullable<paths[P][M]>] extends [never] ? never : P
}[keyof paths]

type PathParams<O> = O extends { parameters: { path: infer X } } ? X : never
type QueryParams<O> = O extends { parameters: { query?: infer Q } } ? NonNullable<Q> : never
type JsonBody<O> = O extends { requestBody: { content: { 'application/json': infer B } } }
  ? { body: B }
  : O extends { requestBody?: { content: { 'application/json': infer B } } }
    ? { body?: B }
    : { body?: undefined }

export type RequestOptions<O> = ([PathParams<O>] extends [never]
  ? { path?: undefined }
  : { path: PathParams<O> }) &
  ([QueryParams<O>] extends [never] ? { query?: undefined } : { query?: QueryParams<O> }) &
  JsonBody<O> & { headers?: Record<string, string>; signal?: AbortSignal }

type JsonOf<R> = R extends { content: { 'application/json': infer J } } ? J : undefined
export type Success<O> = O extends { responses: infer R }
  ? 200 extends keyof R
    ? JsonOf<R[200]>
    : 201 extends keyof R
      ? JsonOf<R[201]>
      : undefined
  : never

export class ApiError extends Error {
  readonly status: number
  readonly code: string
  readonly requestId?: string
  constructor(status: number, code: string, message: string, requestId?: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.code = code
    this.requestId = requestId
  }
}

export interface ClientConfig {
  baseUrl?: string
  fetch?: typeof fetch
  /** Called on any 401 (session expired or missing). */
  onUnauthorized?: () => void
}

const SAFE_SEGMENT = /^[A-Za-z0-9._~-]+$/

/** Fill `{name}` placeholders; values are URL-encoded and must be non-empty. */
export function fillPath(template: string, params: Record<string, unknown> | undefined): string {
  return template.replace(/\{(\w+)\}/g, (_, key: string) => {
    const v = params?.[key]
    if (v === undefined || v === null || v === '') throw new Error(`missing path parameter ${key}`)
    const s = String(v)
    // "." and ".." would be normalized away by the URL parser and change the route.
    if (s === '.' || s === '..') throw new Error(`invalid path parameter ${key}`)
    return SAFE_SEGMENT.test(s) ? s : encodeURIComponent(s)
  })
}

export function buildUrl(
  baseUrl: string,
  template: string,
  path?: Record<string, unknown>,
  query?: Record<string, unknown>,
): string {
  let url = baseUrl + fillPath(template, path)
  if (query) {
    const qs = new URLSearchParams()
    for (const [k, v] of Object.entries(query)) {
      if (v === undefined || v === null || v === '') continue
      qs.set(k, String(v))
    }
    const s = qs.toString()
    if (s) url += '?' + s
  }
  return url
}

export function createClient(config: ClientConfig = {}) {
  const baseUrl = config.baseUrl ?? ''
  let csrf: string | undefined

  async function request<P extends PathsFor<M>, M extends Method>(
    method: M,
    path: P,
    // eslint-disable-next-line @typescript-eslint/no-empty-object-type -- "all fields optional" test
    ...[opts]: {} extends RequestOptions<Op<P, M>> ? [RequestOptions<Op<P, M>>?] : [RequestOptions<Op<P, M>>]
  ): Promise<Success<Op<P, M>>> {
    const o = (opts ?? {}) as {
      path?: Record<string, unknown>
      query?: Record<string, unknown>
      body?: unknown
      headers?: Record<string, string>
      signal?: AbortSignal
    }
    const url = buildUrl(baseUrl, path as string, o.path, o.query)
    const headers: Record<string, string> = { Accept: 'application/json', ...o.headers }
    const init: RequestInit = { method: method.toUpperCase(), headers, credentials: 'same-origin', signal: o.signal }
    if (method !== 'get') {
      headers['Content-Type'] = 'application/json'
      if (csrf) headers['X-Niceday-CSRF'] = csrf
      if (o.body !== undefined) init.body = JSON.stringify(o.body)
    }
    const f = config.fetch ?? globalThis.fetch.bind(globalThis)
    const res = await f(url, init)
    if (res.status === 401) config.onUnauthorized?.()
    if (!res.ok) {
      let code = 'http_' + res.status
      let message = res.statusText || 'request failed'
      let requestId = res.headers.get('X-Request-Id') ?? undefined
      try {
        const e = (await res.json()) as Partial<Schemas['Error']>
        if (typeof e.error === 'string') code = e.error
        if (typeof e.message === 'string') message = e.message
        if (typeof e.request_id === 'string') requestId = e.request_id
      } catch {
        /* non-JSON error body */
      }
      throw new ApiError(res.status, code, message, requestId)
    }
    if (res.status === 204 || res.headers.get('Content-Length') === '0') {
      return undefined as Success<Op<P, M>>
    }
    const type = res.headers.get('Content-Type') ?? ''
    if (!type.includes('json')) return undefined as Success<Op<P, M>>
    return (await res.json()) as Success<Op<P, M>>
  }

  return {
    request,
    get: <P extends PathsFor<'get'>>(path: P, ...rest: OptArgs<P, 'get'>) => request('get', path, ...(rest as never)),
    post: <P extends PathsFor<'post'>>(path: P, ...rest: OptArgs<P, 'post'>) => request('post', path, ...(rest as never)),
    put: <P extends PathsFor<'put'>>(path: P, ...rest: OptArgs<P, 'put'>) => request('put', path, ...(rest as never)),
    patch: <P extends PathsFor<'patch'>>(path: P, ...rest: OptArgs<P, 'patch'>) => request('patch', path, ...(rest as never)),
    del: <P extends PathsFor<'delete'>>(path: P, ...rest: OptArgs<P, 'delete'>) => request('delete', path, ...(rest as never)),
    /** URL for a plain link (e.g. CSV export); the cookie authenticates it. */
    url: (template: keyof paths, path?: Record<string, unknown>, query?: Record<string, unknown>) =>
      buildUrl(baseUrl, template, path, query),
    setCsrf(v: string | undefined) {
      csrf = v
    },
    hasCsrf: () => csrf !== undefined,
  }
}

// eslint-disable-next-line @typescript-eslint/no-empty-object-type -- "all fields optional" test
type OptArgs<P extends keyof paths, M extends Method> = {} extends RequestOptions<Op<P, M>>
  ? [RequestOptions<Op<P, M>>?]
  : [RequestOptions<Op<P, M>>]

export type Client = ReturnType<typeof createClient>

/** Is this a URL the browser may be sent to after login (no javascript:, data:, etc.)? */
export function isSafeRedirect(url: string, origin: string): boolean {
  try {
    const u = new URL(url, origin)
    return u.protocol === 'https:' || (u.protocol === 'http:' && u.origin === origin)
  } catch {
    return false
  }
}
