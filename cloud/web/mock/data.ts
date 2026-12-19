// SPDX-License-Identifier: Apache-2.0
// Fixtures for the mock API. Typed against the generated OpenAPI schema so the
// mock cannot drift from the contract without a type error. Placeholder names
// only (example.com, acme): nothing real.
import type { components } from '../src/api/schema'

type S = components['schemas']

const now = Date.now()
const h = (hours: number) => new Date(now - hours * 3600_000).toISOString()
const GB = 1024 ** 3
const MB = 1024 ** 2

export function seed() {
  const org: S['Org'] = {
    id: '6f1d2c1e-0000-4000-8000-000000000001',
    slug: 'acme',
    name: 'Acme Robotics',
    region: 'us',
    plan: 'team',
    force_observe: false,
    path_mode: 'full',
    sso_enforced: false,
    audit_retention_days: 365,
    ingest_url: 'https://ingest.us.niceday.example',
  }
  const user = { id: '6f1d2c1e-0000-4000-8000-0000000000a1', email: 'jamie@acme.example', name: 'Jamie Rivera' }

  const orgPolicy: S['Policy'] = { mode: 'observe', worktree_idle_hours: 72, temp_idle_hours: 24, branch_idle_hours: 168, junk_idle_hours: 72, lot_days: 7 }

  const fleets: S['Fleet'][] = [
    {
      id: 'f0000000-0000-4000-8000-000000000001',
      slug: 'ci-linux',
      name: 'CI runners (Linux)',
      node_count: 4,
      has_override: true,
      effective_mode: 'tow',
      totals: { review: { count: 9, bytes: 6.1 * GB }, lot: { count: 31, bytes: 48 * GB }, tow: { count: 12, bytes: 9 * GB } },
      created_at: h(24 * 60),
    },
    {
      id: 'f0000000-0000-4000-8000-000000000002',
      slug: 'laptops',
      name: 'Developer laptops',
      node_count: 3,
      has_override: false,
      effective_mode: 'observe',
      totals: { review: { count: 22, bytes: 14.2 * GB }, lot: { count: 0, bytes: 0 }, tow: { count: 17, bytes: 11 * GB } },
      created_at: h(24 * 45),
    },
    {
      id: 'f0000000-0000-4000-8000-000000000003',
      slug: 'agent-factory',
      name: 'Agent factory',
      node_count: 2,
      has_override: true,
      effective_mode: 'tow',
      totals: { review: { count: 41, bytes: 38 * GB }, lot: { count: 120, bytes: 210 * GB }, tow: { count: 7, bytes: 4 * GB } },
      created_at: h(24 * 12),
    },
  ]

  const overrides: Record<string, S['PolicyOverride']> = {
    'ci-linux': { mode: 'tow', worktree_idle_hours: 12, temp_idle_hours: 6, lot_days: 3 },
    laptops: {},
    'agent-factory': { mode: 'tow', worktree_idle_hours: 24 },
  }

  const node = (fleet: string, name: string, p: Partial<S['Node']>): S['Node'] => ({
    id: `n-${fleet}-${name}`.padEnd(36, '0').slice(0, 36),
    name,
    fleet,
    status: 'active',
    created_at: h(24 * 30),
    ...p,
  })

  const nodes: S['Node'][] = [
    node('ci-linux', 'ci-linux-01', { policy_mode: 'tow', reported_mode: 'tow', towing: true, last_report_at: h(0.2), totals: { review: { count: 2, bytes: 1.2 * GB }, lot: { count: 9, bytes: 14 * GB } } }),
    node('ci-linux', 'ci-linux-02', { policy_mode: 'tow', reported_mode: 'tow', towing: true, last_report_at: h(0.3), totals: { review: { count: 3, bytes: 2.4 * GB }, lot: { count: 12, bytes: 19 * GB } } }),
    node('ci-linux', 'ci-linux-03', { policy_mode: 'tow', reported_mode: 'observe', towing: false, last_report_at: h(0.25), totals: { review: { count: 4, bytes: 2.5 * GB }, lot: { count: 0, bytes: 0 } } }),
    node('ci-linux', 'ci-linux-04', { status: 'never_reported', policy_mode: 'tow', token_expires_at: new Date(now + 6 * 86400_000).toISOString() }),
    node('laptops', 'jamie-mbp', { policy_mode: 'observe', reported_mode: 'observe', towing: false, last_report_at: h(1), totals: { review: { count: 11, bytes: 8.1 * GB }, lot: { count: 0, bytes: 0 } } }),
    node('laptops', 'sam-thinkpad', { policy_mode: 'observe', reported_mode: 'observe', towing: false, last_report_at: h(3), totals: { review: { count: 11, bytes: 6.1 * GB }, lot: { count: 0, bytes: 0 } } }),
    node('laptops', 'old-imac', { status: 'stale', policy_mode: 'observe', reported_mode: 'observe', towing: false, last_report_at: h(24 * 9) }),
    node('agent-factory', 'factory-a', { policy_mode: 'tow', reported_mode: 'tow', towing: true, last_report_at: h(0.1), totals: { review: { count: 25, bytes: 22 * GB }, lot: { count: 80, bytes: 150 * GB } } }),
    node('agent-factory', 'factory-b', { status: 'revoked', policy_mode: 'tow', reported_mode: 'tow', towing: false, last_report_at: h(24 * 2) }),
  ]

  const items: S['Item'][] = [
    { kind: 'worktree', path: '/home/ci/.claude/worktrees/fix-flaky-test', repo: 'acme/api', branch: 'claude/fix-flaky-test', agent: 'claude-code', bytes: 1.4 * GB, last_used: h(30), verdict: 'tow', reason: 'idle 30h, clean, merged' },
    { kind: 'worktree', path: '/home/ci/.cursor/worktrees/api/feature-x', repo: 'acme/api', branch: 'cursor/feature-x', agent: 'cursor', bytes: 900 * MB, last_used: h(50), verdict: 'review', reason: 'uncommitted changes' },
    { kind: 'branch', path: 'codex/try-new-parser', repo: 'acme/web', agent: 'codex', bytes: 0, last_used: h(200), verdict: 'review', reason: 'not merged' },
    { kind: 'temp', path: '/tmp/claude-scratch-81f2', agent: 'claude-code', bytes: 2.1 * GB, last_used: h(40), verdict: 'tow', reason: 'idle 40h' },
    { kind: 'junk', path: '/home/ci/src/web/node_modules/.cache', repo: 'acme/web', agent: '', bytes: 3.3 * GB, last_used: h(100), verdict: 'tow', reason: 'regenerable, idle 100h' },
    { kind: 'worktree', path: '/home/ci/src/api-hotfix', repo: 'acme/api', branch: 'hotfix/2026-12', agent: '', bytes: 600 * MB, last_used: h(3), verdict: 'keep', reason: 'used 3h ago' },
  ]

  const report = (n: S['Node']): S['Report'] => ({
    node: n.name,
    mode: n.reported_mode ?? 'observe',
    time: n.last_report_at,
    auth: 'node',
    totals: {
      tow: { count: 3, bytes: 6.8 * GB },
      review: { count: 2, bytes: 900 * MB },
      keep: { count: 1, bytes: 600 * MB },
      lot: n.totals?.lot ?? { count: 0, bytes: 0 },
    },
    items,
    actions:
      n.reported_mode === 'tow'
        ? [
            { time: h(2), action: 'tow', id: 'lot-0193', kind: 'worktree', path: '/home/ci/.claude/worktrees/old-refactor', repo: 'acme/api', bytes: 1.1 * GB },
            { time: h(26), action: 'crush', id: 'lot-0101', kind: 'temp', path: '/tmp/codex-run-77', bytes: 4.2 * GB },
          ]
        : [],
  })

  const reviewItems: S['ReviewItem'][] = [
    { node: 'factory-a', fleet: 'agent-factory', kind: 'worktree', path: '/srv/agents/.claude/worktrees/migrate-db', repo: 'acme/core', branch: 'claude/migrate-db', agent: 'claude-code', bytes: 7.9 * GB, last_used: h(80), reason: 'unpushed commits', first_seen_at: h(70) },
    { node: 'jamie-mbp', fleet: 'laptops', kind: 'worktree', path: '/Users/jamie/.cursor/worktrees/web/redesign', repo: 'acme/web', branch: 'cursor/redesign', agent: 'cursor', bytes: 4.2 * GB, last_used: h(120), reason: 'uncommitted changes', first_seen_at: h(110) },
    { node: 'factory-a', fleet: 'agent-factory', kind: 'temp', path: '/srv/agents/tmp/codex-eval-31', agent: 'codex', bytes: 3.6 * GB, last_used: h(60), reason: 'in use by a claim', first_seen_at: h(55) },
    { node: 'ci-linux-03', fleet: 'ci-linux', kind: 'branch', path: 'claude/try-cache', repo: 'acme/api', agent: 'claude-code', bytes: 0, last_used: h(300), reason: 'not merged', first_seen_at: h(290) },
    { node: 'sam-thinkpad', fleet: 'laptops', kind: 'worktree', path: '/home/sam/src/api-wt-2', repo: 'acme/api', agent: '', bytes: 1.9 * GB, last_used: h(90), reason: 'unknown owner', first_seen_at: h(85) },
  ]
  const byAgent: Record<string, S['Tally']> = {
    'claude-code': { count: 38, bytes: 31.5 * GB },
    cursor: { count: 17, bytes: 12.4 * GB },
    codex: { count: 11, bytes: 9.8 * GB },
    unknown: { count: 6, bytes: 4.6 * GB },
  }

  const actors = [
    { type: 'user' as const, id: user.id, label: user.email },
    { type: 'node' as const, id: 'ci-linux-01', label: 'ci-linux/ci-linux-01' },
    { type: 'api_key' as const, id: '9a1b2c3d4e5f6071', label: 'terraform' },
    { type: 'system' as const, id: 'retention', label: 'system' },
  ]
  const actions = ['node.tow', 'node.crush', 'policy.update', 'node.enroll', 'api_key.create', 'login.success', 'member.role', 'node.rotate']
  const audit: S['AuditEvent'][] = Array.from({ length: 120 }, (_, i) => {
    const seq = 120 - i
    const action = actions[i % actions.length]!
    const actor = action.startsWith('node.t') || action === 'node.crush' ? actors[1]! : action === 'api_key.create' ? actors[2]! : actors[0]!
    const hex = (n: number) => (n * 2654435761).toString(16).padStart(8, '0').repeat(8).slice(0, 64)
    return {
      seq,
      id: `a${String(seq).padStart(7, '0')}-0000-4000-8000-000000000000`,
      time: h(i * 1.5),
      actor,
      action,
      target: { type: action.split('.')[0]!, id: action.startsWith('node') ? 'ci-linux-01' : 'org' },
      fleet: action.startsWith('node') || action === 'policy.update' ? 'ci-linux' : undefined,
      data: action === 'policy.update' ? { before: { mode: 'observe' }, after: { mode: 'tow' } } : action === 'node.tow' ? { bytes: 1181116006, kind: 'worktree' } : {},
      ip: actor.type === 'user' ? '203.0.113.7' : undefined,
      prev_hash: hex(seq - 1),
      hash: hex(seq),
    }
  })

  const sinks: S['AuditSink'][] = [
    { id: 's0000000-0000-4000-8000-000000000001', kind: 's3', config: { bucket: 'acme-audit-archive', prefix: 'niceday/', region: 'us-east-1' }, external_id: 'nd-ext-4b1c9e', verified: true, enabled: true, exported_seq: 118, last_success_at: h(0.08) },
    { id: 's0000000-0000-4000-8000-000000000002', kind: 'webhook', config: { url: 'https://siem.acme.example/hec', format: 'splunk_hec' }, verified: true, enabled: true, exported_seq: 96, last_success_at: h(5), last_error: 'HTTP 503 from https://siem.acme.example/hec (retrying)' },
  ]

  const members: S['Member'][] = [
    { user_id: user.id, email: user.email, name: user.name, role: 'owner', source: 'signup', active: true },
    { user_id: '6f1d2c1e-0000-4000-8000-0000000000a2', email: 'sam@acme.example', name: 'Sam Okafor', role: 'admin', source: 'invite', active: true },
    { user_id: '6f1d2c1e-0000-4000-8000-0000000000a3', email: 'priya@acme.example', role: 'viewer', source: 'sso_jit', active: true },
    { user_id: '6f1d2c1e-0000-4000-8000-0000000000a4', email: 'lee@acme.example', name: 'Lee Chen', role: 'auditor', source: 'scim', active: true },
    { user_id: '6f1d2c1e-0000-4000-8000-0000000000a5', email: 'ci-team-lead@acme.example', role: 'member', source: 'invite', active: true, fleet_roles: [{ fleet: 'ci-linux', role: 'admin' }] },
  ]

  const keys: S['ApiKey'][] = [
    { id: '9a1b2c3d4e5f6071', name: 'terraform', role: 'admin', created_by: user.email, created_at: h(24 * 20), expires_at: new Date(now + 70 * 86400_000).toISOString(), last_used_at: h(4) },
    { id: '1b2c3d4e5f607182', name: 'ci-bootstrap', role: 'enroller', fleet: 'ci-linux', created_by: user.email, created_at: h(24 * 10), expires_at: new Date(now + 80 * 86400_000).toISOString(), last_used_at: h(0.5) },
  ]

  const sso: S['SsoSettings'] = {
    connection: {
      id: 'c0000000-0000-4000-8000-000000000001',
      kind: 'oidc',
      enabled: true,
      oidc: { issuer: 'https://login.acme.example', client_id: 'niceday-console', redirect_uri: 'https://app.us.niceday.example/auth/oidc/c0000000-0000-4000-8000-000000000001/callback' },
      jit_role: 'viewer',
    },
    domains: [
      { domain: 'acme.example', txt_name: '_niceday-verify.acme.example', txt_value: 'niceday-verify=6b0d3f9a1e', verified: true },
      { domain: 'acme-labs.example', txt_name: '_niceday-verify.acme-labs.example', txt_value: 'niceday-verify=c27e41aa90', verified: false },
    ],
    scim_enabled: false,
    sso_enforced: false,
  }

  const billing: S['Billing'] = {
    plan: 'team',
    provider: 'stripe',
    status: 'active',
    node_limit: 25,
    current_period: { start: new Date(now).toISOString().slice(0, 8) + '01', active_nodes: 8 },
    history: [
      { period: '2026-11-01', active_nodes: 7 },
      { period: '2026-10-01', active_nodes: 5 },
      { period: '2026-09-01', active_nodes: 2 },
    ],
  }

  return { org, user, orgPolicy, fleets, overrides, nodes, report, reviewItems, byAgent, audit, sinks, members, keys, sso, billing }
}

export type State = ReturnType<typeof seed>
