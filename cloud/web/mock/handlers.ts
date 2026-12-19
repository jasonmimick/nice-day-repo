// SPDX-License-Identifier: Apache-2.0
// In-memory mock of the console API (api/openapi.yaml), used by `npm run dev:mock`
// and by tests. Pure: request in, response out; no Node or DOM APIs.
//
// It behaves like the real API where the console depends on it: session cookie,
// CSRF header + JSON content type on mutations, 404 for another org's slug,
// secrets returned once, policy limited to the six OSS fields.
import type { components } from '../src/api/schema'
import { seed, type State } from './data.ts'

type S = components['schemas']

export interface MockRequest {
  method: string
  url: string // path + query
  headers: Record<string, string | undefined> // lower-case names
  body?: string
}
export interface MockResponse {
  status: number
  headers?: Record<string, string>
  body?: unknown
}

const CSRF = 'mock-csrf-3b9f0c'
const SESSION = 'mock-session'

export function createMock(opts: { signedIn?: boolean } = {}) {
  let st: State = seed()
  let signedIn = opts.signedIn ?? true
  let seq = 0
  const rid = () => `mock-${(++seq).toString(36)}`

  const json = (status: number, body?: unknown, headers: Record<string, string> = {}): MockResponse => ({
    status,
    headers: { 'Content-Type': 'application/json', 'X-Request-Id': rid(), ...headers },
    body,
  })
  const err = (status: number, error: string, message: string) => json(status, { error, message, request_id: rid() })
  const sessionCookie = (on: boolean) => ({
    'Set-Cookie': on ? `nd_session=${SESSION}; Path=/; HttpOnly; SameSite=Lax` : 'nd_session=; Path=/; HttpOnly; SameSite=Lax; Max-Age=0',
  })
  const randHex = (n: number) => Array.from({ length: n }, () => Math.floor(Math.random() * 16).toString(16)).join('')
  const randSecret = () => {
    const a = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_'
    return Array.from({ length: 43 }, () => a[Math.floor(Math.random() * a.length)]).join('')
  }

  function audit(action: string, target?: { type: string; id: string }, fleet?: string, data?: Record<string, unknown>) {
    const top = st.audit[0]
    const next = (top?.seq ?? 0) + 1
    st.audit.unshift({
      seq: next,
      id: `a${String(next).padStart(7, '0')}-0000-4000-8000-000000000000`,
      time: new Date().toISOString(),
      actor: { type: 'user', id: st.user.id, label: st.user.email },
      action,
      target,
      fleet,
      data: data ?? {},
      prev_hash: top?.hash ?? '0'.repeat(64),
      hash: randHex(64),
    })
  }

  function effective(fleet: string): S['Policy'] {
    const o = st.overrides[fleet] ?? {}
    const p: S['Policy'] = { ...st.orgPolicy }
    if (o.mode) p.mode = o.mode
    for (const k of ['worktree_idle_hours', 'temp_idle_hours', 'branch_idle_hours', 'junk_idle_hours', 'lot_days'] as const) {
      const v = o[k]
      if (typeof v === 'number') p[k] = v
    }
    if (st.org.force_observe) p.mode = 'observe'
    return p
  }
  function syncFleet(slug: string) {
    const f = st.fleets.find((x) => x.slug === slug)
    if (!f) return
    const o = st.overrides[slug] ?? {}
    f.has_override = Object.values(o).some((v) => v !== null && v !== undefined)
    f.effective_mode = effective(slug).mode
    f.node_count = st.nodes.filter((n) => n.fleet === slug).length
    for (const n of st.nodes) if (n.fleet === slug) n.policy_mode = f.effective_mode
  }

  const POLICY_KEYS = ['mode', 'worktree_idle_hours', 'temp_idle_hours', 'branch_idle_hours', 'junk_idle_hours', 'lot_days']
  function validPolicy(b: Record<string, unknown>, nullable: boolean): string | undefined {
    for (const k of Object.keys(b)) if (!POLICY_KEYS.includes(k)) return `unknown field ${k}`
    for (const k of POLICY_KEYS) {
      const v = b[k]
      if (v === undefined || (nullable && v === null)) {
        if (!nullable) return `${k} is required`
        continue
      }
      if (k === 'mode') {
        if (v !== 'observe' && v !== 'tow') return 'mode must be observe or tow'
      } else if (typeof v !== 'number' || !Number.isInteger(v) || v < 1 || v > (k === 'lot_days' ? 3650 : 87600)) return `${k} out of range`
    }
    return undefined
  }

  function nodeWithToken(n: S['Node']): S['NodeWithToken'] {
    const token = `ndt_${randHex(16)}_${randSecret()}`
    const server = st.org.ingest_url ?? 'https://ingest.example'
    return { ...n, token, server_url: server, command: `niceday node --server ${server} --name ${n.name} ~/code` }
  }

  function handle(req: MockRequest): MockResponse {
    const u = new URL(req.url, 'http://mock')
    const path = u.pathname
    const m = req.method.toUpperCase()
    const q = u.searchParams
    let body: Record<string, unknown> = {}
    const form = (req.headers['content-type'] ?? '').startsWith('application/x-www-form-urlencoded')
    if (req.body && !form) {
      try {
        body = JSON.parse(req.body) as Record<string, unknown>
      } catch {
        return err(400, 'invalid', 'body is not JSON')
      }
    }
    const mutation = m !== 'GET' && m !== 'HEAD'

    // --- unauthenticated
    if (path === '/healthz') return { status: 200, headers: { 'Content-Type': 'text/plain' }, body: 'ok\n' }
    if (path === '/auth/login' && m === 'POST') {
      const email = String(body.email ?? '')
      if (!email.includes('@')) return err(422, 'invalid', 'email required')
      // Emails at sso.example go through the (mock) IdP; others get a link.
      if (email.endsWith('@sso.example') || (typeof body.org === 'string' && body.org !== st.org.slug)) return json(200, { next: 'redirect', redirect_url: '/auth/magic/mock-link' })
      return json(200, { next: 'check_email' })
    }
    if (path === '/auth/signup' && m === 'POST') return { status: 202, headers: { 'X-Request-Id': rid() } }
    // D-22: GET only shows a confirm page; the POST from that page signs in.
    if (path.startsWith('/auth/magic/') && m === 'GET') {
      const page = `<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Sign in</title></head><body><main><h1>Sign in to Nice Day Cloud</h1><form method="post" action="${path}"><input type="hidden" name="confirm" value="mock-confirm"><button type="submit">Continue</button></form></main></body></html>`
      return { status: 200, headers: { 'Content-Type': 'text/html; charset=utf-8', 'Cache-Control': 'no-store' }, body: page }
    }
    if (path.startsWith('/auth/magic/') && m === 'POST') {
      signedIn = true
      return { status: 302, headers: { Location: '/', ...sessionCookie(true) } }
    }
    if (path.startsWith('/auth/oidc/') && path.endsWith('/start')) {
      return { status: 302, headers: { Location: '/auth/magic/mock-link' } }
    }
    if (path === '/setup' && m === 'POST') {
      if (!(req.headers.authorization ?? '').startsWith('Bearer ')) return err(401, 'unauthorized', 'setup token required')
      return err(409, 'conflict', 'setup already done')
    }

    if (!path.startsWith('/api/v1/') && path !== '/auth/logout') return err(404, 'not_found', 'no such route')

    // --- authenticated
    if (!signedIn) return err(401, 'unauthorized', 'sign in')
    if (mutation) {
      if (!(req.headers['content-type'] ?? '').startsWith('application/json')) return err(415, 'unsupported_media_type', 'Content-Type must be application/json')
      if (req.headers['x-niceday-csrf'] !== CSRF) return err(403, 'forbidden', 'missing or wrong X-Niceday-CSRF')
    }
    if (path === '/auth/logout' && m === 'POST') {
      signedIn = false
      return { status: 204, headers: sessionCookie(false) }
    }
    if (path === '/api/v1/me' && m === 'GET') {
      return json(200, {
        user: st.user,
        org: st.org,
        role: 'owner',
        orgs: [
          { slug: st.org.slug, name: st.org.name, role: 'owner' },
          { slug: 'acme-labs', name: 'Acme Labs (sandbox)', role: 'admin' },
        ],
        csrf: CSRF,
      } satisfies S['Me'])
    }

    const seg = path.slice('/api/v1/'.length).split('/').map(decodeURIComponent)
    if (seg[0] !== 'orgs' || !seg[1]) return err(404, 'not_found', 'no such route')
    if (seg[1] !== st.org.slug) return err(404, 'not_found', 'not found') // other tenants are 404
    const rest = seg.slice(2)
    const r = rest.join('/')
    const fleetOf = (slug: string | undefined) => st.fleets.find((f) => f.slug === slug)

    // org
    if (r === '') {
      if (m === 'GET') return json(200, st.org)
      if (m === 'PATCH') {
        for (const k of Object.keys(body)) if (!['name', 'force_observe', 'path_mode', 'audit_retention_days'].includes(k)) return err(422, 'invalid', `unknown field ${k}`)
        if (typeof body.force_observe === 'boolean') {
          st.org.force_observe = body.force_observe
          audit('org.force_observe', { type: 'org', id: st.org.slug }, undefined, { force_observe: body.force_observe })
          st.fleets.forEach((f) => syncFleet(f.slug))
        }
        if (typeof body.name === 'string') st.org.name = body.name
        return json(200, st.org)
      }
    }
    // fleets
    if (rest[0] === 'fleets') {
      if (rest.length === 1) {
        if (m === 'GET') return json(200, { items: st.fleets } satisfies S['FleetList'])
        if (m === 'POST') {
          const slug = String(body.slug ?? '')
          if (!/^[a-z0-9][a-z0-9-]{0,62}$/.test(slug) || !body.name) return err(422, 'invalid', 'slug and name required')
          if (fleetOf(slug)) return err(409, 'conflict', 'a fleet with that id exists')
          const f: S['Fleet'] = { id: crypto.randomUUID(), slug, name: String(body.name), node_count: 0, has_override: false, effective_mode: effective(slug).mode, totals: {}, created_at: new Date().toISOString() }
          st.fleets.push(f)
          st.overrides[slug] = {}
          audit('fleet.create', { type: 'fleet', id: slug }, slug)
          return json(201, f)
        }
      }
      const f = fleetOf(rest[1])
      if (!f) return err(404, 'not_found', 'fleet not found')
      if (rest.length === 2) {
        if (m === 'GET') return json(200, f)
        if (m === 'DELETE') {
          st.fleets = st.fleets.filter((x) => x !== f)
          st.nodes = st.nodes.filter((n) => n.fleet !== f.slug)
          audit('fleet.delete', { type: 'fleet', id: f.slug }, f.slug)
          return { status: 204 }
        }
      }
      if (rest[2] === 'policy' && rest.length === 3) {
        const fp = (): S['FleetPolicy'] => ({ org_default: st.orgPolicy, override: st.overrides[f.slug] ?? {}, effective: effective(f.slug), force_observe: st.org.force_observe })
        if (m === 'GET') return json(200, fp())
        if (m === 'PUT') {
          const e = validPolicy(body, true)
          if (e) return err(422, 'invalid', e)
          st.overrides[f.slug] = body as S['PolicyOverride']
          syncFleet(f.slug)
          audit('policy.update', { type: 'fleet', id: f.slug }, f.slug, { override: body })
          return json(200, fp())
        }
        if (m === 'DELETE') {
          st.overrides[f.slug] = {}
          syncFleet(f.slug)
          audit('policy.update', { type: 'fleet', id: f.slug }, f.slug, { override: null })
          return { status: 204 }
        }
      }
      if (rest[2] === 'nodes') {
        if (rest.length === 3) {
          if (m === 'GET') {
            const status = q.get('status')
            return json(200, { items: st.nodes.filter((n) => n.fleet === f.slug && (!status || n.status === status)) } satisfies S['NodeList'])
          }
          if (m === 'POST') {
            const name = String(body.name ?? '')
            if (!/^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/.test(name)) return err(422, 'invalid', 'bad node name')
            if (st.nodes.some((n) => n.fleet === f.slug && n.name === name)) return err(409, 'conflict', 'a node with that name exists in this fleet')
            if (st.billing.node_limit && st.nodes.length >= st.billing.node_limit) return err(402, 'plan_limit', 'Node limit reached for your plan')
            const exp = typeof body.expires_in_seconds === 'number' ? new Date(Date.now() + body.expires_in_seconds * 1000).toISOString() : undefined
            const n: S['Node'] = { id: crypto.randomUUID(), name, fleet: f.slug, status: 'never_reported', policy_mode: effective(f.slug).mode, created_at: new Date().toISOString(), token_expires_at: exp }
            st.nodes.push(n)
            syncFleet(f.slug)
            audit('node.enroll', { type: 'node', id: name }, f.slug)
            return json(201, nodeWithToken(n))
          }
        }
        const n = st.nodes.find((x) => x.fleet === f.slug && x.name === rest[3])
        if (!n) return err(404, 'not_found', 'node not found')
        if (rest.length === 4) {
          if (m === 'GET') return json(200, n)
          if (m === 'DELETE') {
            st.nodes = st.nodes.filter((x) => x !== n)
            syncFleet(f.slug)
            audit('node.delete', { type: 'node', id: n.name }, f.slug)
            return { status: 204 }
          }
        }
        if (rest[4] === 'rotate' && m === 'POST') {
          audit('node.rotate', { type: 'node', id: n.name }, f.slug, { grace_seconds: body.grace_seconds ?? 0 })
          return json(200, nodeWithToken(n))
        }
        if (rest[4] === 'revoke' && m === 'POST') {
          n.status = 'revoked'
          n.towing = false
          audit('node.revoke', { type: 'node', id: n.name }, f.slug)
          return { status: 204 }
        }
        if (rest[4] === 'report' && m === 'GET') {
          if (!n.last_report_at) return err(404, 'not_found', 'no report yet')
          return json(200, st.report(n))
        }
      }
    }
    if (r === 'policy') {
      if (m === 'GET') return json(200, st.orgPolicy)
      if (m === 'PUT') {
        const e = validPolicy(body, false)
        if (e) return err(422, 'invalid', e)
        st.orgPolicy = body as S['Policy']
        st.fleets.forEach((f) => syncFleet(f.slug))
        audit('policy.update', { type: 'org', id: st.org.slug }, undefined, { policy: body })
        return json(200, st.orgPolicy)
      }
    }
    if (r === 'review-items' && m === 'GET') {
      const fleet = q.get('fleet')
      const agent = q.get('agent')
      let items = st.reviewItems.filter((i) => (!fleet || i.fleet === fleet) && (!agent || (i.agent || 'unknown') === agent))
      items = [...items].sort((a, b) => (q.get('sort') === 'age' ? Date.parse(a.first_seen_at) - Date.parse(b.first_seen_at) : b.bytes - a.bytes))
      const limit = Number(q.get('limit') ?? 50)
      const total = fleet || agent ? { count: items.length, bytes: items.reduce((s, i) => s + i.bytes, 0) } : { count: 72, bytes: Object.values(st.byAgent).reduce((s, t) => s + t.bytes, 0) }
      const byAgent = fleet || agent ? items.reduce<Record<string, S['Tally']>>((acc, i) => {
        const k = i.agent || 'unknown'
        const t = acc[k] ?? { count: 0, bytes: 0 }
        acc[k] = { count: t.count + 1, bytes: t.bytes + i.bytes }
        return acc
      }, {}) : st.byAgent
      return json(200, { items: items.slice(0, limit), total, by_agent: byAgent } satisfies S['ReviewItemList'])
    }
    if (r === 'metrics' && m === 'GET') {
      if (!q.get('from') || !q.get('to')) return err(422, 'invalid', 'from and to are required')
      const GB = 1024 ** 3
      return json(200, {
        summary: {
          reclaimed_bytes: 412 * GB,
          impounded_bytes: 258 * GB,
          ready_to_tow: { count: 36, bytes: 24 * GB },
          towed: { count: 811, bytes: 690 * GB },
          crushed: { count: 640, bytes: 412 * GB },
          review: { count: 72, bytes: 58.3 * GB },
          active_nodes: st.nodes.filter((n) => n.status === 'active').length,
          towing_nodes: st.nodes.filter((n) => n.towing).length,
        },
        series: [],
      } satisfies S['Metrics'])
    }
    if (r === 'audit' && m === 'GET') {
      let items = st.audit
      const action = q.get('action')
      const fleet = q.get('fleet')
      const at = q.get('actor_type')
      const from = q.get('from')
      const to = q.get('to')
      items = items.filter((e) => (!action || e.action === action) && (!fleet || e.fleet === fleet) && (!at || e.actor.type === at) && (!from || e.time >= from) && (!to || e.time <= to))
      if (q.get('format') === 'csv') {
        const esc = (v: unknown) => `"${String(v ?? '').replace(/"/g, '""')}"`
        const csv = ['seq,time,actor_type,actor,action,fleet,target,hash', ...items.map((e) => [e.seq, e.time, e.actor.type, e.actor.label, e.action, e.fleet, e.target?.id, e.hash].map(esc).join(','))].join('\n')
        return { status: 200, headers: { 'Content-Type': 'text/csv', 'Content-Disposition': 'attachment; filename="niceday-audit.csv"' }, body: csv }
      }
      const limit = Math.min(200, Number(q.get('limit') ?? 50))
      const start = Number(q.get('cursor') ?? 0)
      const page = items.slice(start, start + limit)
      return json(200, { items: page, next_cursor: start + limit < items.length ? String(start + limit) : undefined } satisfies S['AuditList'])
    }
    if (r === 'audit/verify' && m === 'GET') {
      const top = st.audit[0]
      return json(200, { ok: true, from_seq: 1, to_seq: top?.seq ?? 0, head_hash: top?.hash ?? '' })
    }
    if (rest[0] === 'audit-sinks') {
      if (rest.length === 1 && m === 'GET') return json(200, { items: st.sinks })
      if (rest.length === 1 && m === 'POST') {
        const kind = String(body.kind ?? '')
        if (!['s3', 'gcs', 'azblob', 'webhook'].includes(kind)) return err(422, 'invalid', 'bad kind')
        const s: S['AuditSink'] = {
          id: crypto.randomUUID(),
          kind,
          config: (body.config ?? {}) as Record<string, unknown>,
          enabled: true,
          verified: kind === 's3' || kind === 'webhook',
          external_id: kind === 's3' ? 'nd-ext-' + randHex(6) : undefined,
          verify_token: kind === 'gcs' || kind === 'azblob' ? 'ndv_' + randHex(24) : undefined,
          exported_seq: 0,
        }
        st.sinks.push(s)
        audit('audit_sink.create', { type: 'audit_sink', id: s.id })
        return json(201, s)
      }
      const s = st.sinks.find((x) => x.id === rest[1])
      if (!s) return err(404, 'not_found', 'sink not found')
      if (rest.length === 2 && m === 'DELETE') {
        st.sinks = st.sinks.filter((x) => x !== s)
        audit('audit_sink.delete', { type: 'audit_sink', id: s.id })
        return { status: 204 }
      }
      if (rest[2] === 'test' && m === 'POST') return json(200, s.last_error ? { ok: false, error: s.last_error } : { ok: true })
    }
    if (rest[0] === 'members') {
      if (rest.length === 1 && m === 'GET') return json(200, { items: st.members })
      const mem = st.members.find((x) => x.user_id === rest[1])
      if (!mem) return err(404, 'not_found', 'member not found')
      if (m === 'PATCH') {
        if (mem.source === 'scim' && body.role) return err(409, 'conflict', 'This member is managed by SCIM; change the role in your IdP.')
        if (typeof body.role === 'string') mem.role = body.role as S['Role']
        audit('member.role', { type: 'user', id: mem.email }, undefined, { role: mem.role })
        return json(200, mem)
      }
      if (m === 'DELETE') {
        if (mem.role === 'owner' && st.members.filter((x) => x.role === 'owner').length === 1) return err(409, 'conflict', 'The last owner cannot be removed.')
        st.members = st.members.filter((x) => x !== mem)
        audit('member.remove', { type: 'user', id: mem.email })
        return { status: 204 }
      }
    }
    if (r === 'invitations' && m === 'POST') {
      audit('member.invite', { type: 'user', id: String(body.email) }, undefined, { role: body.role })
      return { status: 201, headers: { 'X-Request-Id': rid() } }
    }
    if (rest[0] === 'api-keys') {
      if (rest.length === 1 && m === 'GET') return json(200, { items: st.keys })
      if (rest.length === 1 && m === 'POST') {
        if (!body.name || !body.role || typeof body.expires_in_seconds !== 'number') return err(422, 'invalid', 'name, role and expires_in_seconds required')
        if (body.role === 'enroller' && !body.fleet) return err(422, 'invalid', 'enroller keys need a fleet')
        const id = randHex(16)
        const k: S['ApiKey'] = { id, name: String(body.name), role: body.role as S['KeyRole'], fleet: body.fleet as string | undefined, created_by: st.user.email, created_at: new Date().toISOString(), expires_at: new Date(Date.now() + body.expires_in_seconds * 1000).toISOString() }
        st.keys.push(k) // the secret is never stored
        audit('api_key.create', { type: 'api_key', id })
        return json(201, { ...k, secret: `ndk_${id}_${randSecret()}` } satisfies S['ApiKeyWithSecret'])
      }
      if (rest.length === 2 && m === 'DELETE') {
        if (!st.keys.some((k) => k.id === rest[1])) return err(404, 'not_found', 'key not found')
        st.keys = st.keys.filter((k) => k.id !== rest[1])
        audit('api_key.revoke', { type: 'api_key', id: rest[1]! })
        return { status: 204 }
      }
    }
    if (r === 'sso') {
      if (m === 'GET') return json(200, st.sso)
      if (m === 'PUT') {
        const kind = body.kind
        if (kind !== 'oidc' && kind !== 'saml') return err(422, 'invalid', 'kind must be oidc or saml')
        if (body.sso_enforced === true && !(st.sso.connection?.enabled && st.sso.domains?.some((d) => d.verified))) return err(422, 'invalid', 'Enforced SSO needs an enabled connection and a verified domain.')
        const prev = st.sso.connection
        const oidc = body.oidc as { issuer?: string; client_id?: string } | undefined
        st.sso.connection = {
          id: prev?.id ?? crypto.randomUUID(),
          kind,
          enabled: typeof body.enabled === 'boolean' ? body.enabled : prev?.enabled,
          jit_role: body.jit_role === undefined ? prev?.jit_role : ((body.jit_role as string | null) ?? undefined),
          group_roles: body.group_roles === undefined ? prev?.group_roles : (body.group_roles as Record<string, 'admin' | 'viewer' | 'auditor'>),
          oidc: kind === 'oidc' ? { issuer: oidc?.issuer ?? prev?.oidc?.issuer, client_id: oidc?.client_id ?? prev?.oidc?.client_id, redirect_uri: `https://app.us.niceday.example/auth/oidc/${prev?.id ?? 'new'}/callback` } : undefined,
          saml: kind === 'saml' ? { sp_entity_id: 'https://app.us.niceday.example/saml', acs_url: 'https://app.us.niceday.example/auth/saml/x/acs', metadata_url: 'https://app.us.niceday.example/auth/saml/x/metadata' } : undefined,
        }
        if (typeof body.sso_enforced === 'boolean') {
          st.sso.sso_enforced = body.sso_enforced
          st.org.sso_enforced = body.sso_enforced
        }
        audit('sso.update', { type: 'sso', id: st.sso.connection.id ?? '' })
        return json(200, st.sso)
      }
      if (m === 'DELETE') {
        st.sso.connection = undefined
        st.sso.sso_enforced = false
        st.org.sso_enforced = false
        audit('sso.delete', { type: 'sso', id: 'connection' })
        return { status: 204 }
      }
    }
    if (rest[0] === 'domains') {
      if (rest.length === 1 && m === 'POST') {
        const domain = String(body.domain ?? '').toLowerCase()
        const d: S['Domain'] = { domain, txt_name: `_niceday-verify.${domain}`, txt_value: `niceday-verify=${randHex(10)}`, verified: false }
        st.sso.domains = [...(st.sso.domains ?? []), d]
        return json(201, d)
      }
      if (rest[2] === 'verify' && m === 'POST') {
        const d = st.sso.domains?.find((x) => x.domain === rest[1])
        if (!d) return err(404, 'not_found', 'domain not found')
        return json(200, d)
      }
    }
    if (r === 'scim-tokens' && m === 'POST') {
      st.sso.scim_enabled = true
      audit('scim_token.create', { type: 'scim_token', id: 'current' })
      return json(201, { token: `nds_${randHex(16)}_${randSecret()}`, scim_base_url: 'https://app.us.niceday.example/scim/v2' })
    }
    if (r === 'billing' && m === 'GET') return json(200, st.billing)
    if (r === 'billing/portal' && m === 'POST') return json(200, { url: 'https://billing.stripe.com/p/session/mock' })

    return err(404, 'not_found', `no mock for ${m} ${path}`)
  }

  return {
    handle,
    reset() {
      st = seed()
      signedIn = opts.signedIn ?? true
    },
    get state() {
      return st
    },
    csrf: CSRF,
  }
}

export type Mock = ReturnType<typeof createMock>
