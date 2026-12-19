// SPDX-License-Identifier: Apache-2.0
import { useState, type FormEvent } from 'react'
import { api, type Schemas } from '../api'
import { useMe } from '../lib/session'
import { can } from '../lib/rbac'
import { useQuery } from '../lib/useQuery'
import { ConfirmDialog } from '../components/Modal'
import { Empty, ErrorBox, Field, Loading, PageHeader } from '../components/ui'

type Role = Schemas['Role']
const ROLE_HELP: Record<Role, string> = {
  owner: 'Everything, including SSO and billing',
  admin: 'Fleets, policy, nodes, members, API keys',
  viewer: 'Read fleets, nodes and reports',
  auditor: 'Read, plus the audit log',
  member: 'Only what fleet roles grant',
}

export function Members() {
  const me = useMe()
  const org = me.org.slug
  const q = useQuery(() => api.get('/api/v1/orgs/{org}/members', { path: { org }, query: { limit: 200 } }), [org])
  const canManage = can(me.role, 'members.manage')
  const grantable: Role[] = me.role === 'owner' ? ['owner', 'admin', 'viewer', 'auditor', 'member'] : ['admin', 'viewer', 'auditor', 'member']
  const [error, setError] = useState<unknown>()
  const [removing, setRemoving] = useState<Schemas['Member']>()
  const [busy, setBusy] = useState(false)

  async function setRole(m: Schemas['Member'], role: Role) {
    setError(undefined)
    try {
      const updated = await api.patch('/api/v1/orgs/{org}/members/{user}', { path: { org, user: m.user_id }, body: { role } })
      q.setData({ ...q.data!, items: q.data!.items.map((x) => (x.user_id === m.user_id ? updated : x)) })
    } catch (e) {
      setError(e)
    }
  }

  return (
    <>
      <PageHeader title="Members" kicker={me.org.name} />
      {canManage && <Invite org={org} grantable={grantable} />}
      <ErrorBox error={q.error ?? error} onRetry={q.reload} />
      {q.loading && !q.data ? (
        <Loading />
      ) : q.data?.items.length ? (
        <ul className="rows card">
          {q.data.items.map((m) => {
            const scim = m.source === 'scim'
            const editable = canManage && !scim && m.user_id !== me.user.id && (me.role === 'owner' || m.role !== 'owner')
            const id = `role-${m.user_id}`
            return (
              <li key={m.user_id} className="row member-row">
                <div className="row-main">
                  <span className="row-title">{m.name || m.email}</span>
                  <span className="muted small break">
                    {m.name ? m.email + ' · ' : ''}
                    {m.source === 'scim' ? 'from your IdP (SCIM)' : m.source === 'sso_jit' ? 'joined through SSO' : m.source}
                    {!m.active && ' · deactivated'}
                    {m.user_id === me.user.id && ' · you'}
                  </span>
                  {m.fleet_roles && m.fleet_roles.length > 0 && (
                    <span className="small">Fleet roles: {m.fleet_roles.map((f) => `${f.role} on ${f.fleet}`).join(', ')}</span>
                  )}
                </div>
                <div className="row-actions">
                  <label htmlFor={id} className="sr-only">
                    Role for {m.email}
                  </label>
                  {editable ? (
                    <select id={id} value={m.role} onChange={(e) => void setRole(m, e.target.value as Role)}>
                      {grantable.map((r) => (
                        <option key={r} value={r}>
                          {r}
                        </option>
                      ))}
                    </select>
                  ) : (
                    <span className="badge" id={id} title={scim ? 'Managed in your identity provider' : undefined}>
                      {m.role}
                    </span>
                  )}
                  {editable && (
                    <button type="button" className="btn btn-small btn-danger" onClick={() => setRemoving(m)}>
                      Remove
                    </button>
                  )}
                </div>
              </li>
            )
          })}
        </ul>
      ) : (
        <Empty title="Just you so far" />
      )}
      <details className="card section">
        <summary>What each role can do</summary>
        <dl className="kv">
          {(Object.keys(ROLE_HELP) as Role[]).map((r) => (
            <div key={r} className="kv-row">
              <dt>{r}</dt>
              <dd>{ROLE_HELP[r]}</dd>
            </div>
          ))}
        </dl>
      </details>
      {removing && (
        <ConfirmDialog
          title={`Remove ${removing.email}?`}
          confirmLabel="Remove member"
          danger
          busy={busy}
          onCancel={() => setRemoving(undefined)}
          onConfirm={async () => {
            setBusy(true)
            try {
              await api.del('/api/v1/orgs/{org}/members/{user}', { path: { org, user: removing.user_id } })
              q.reload()
            } catch (e) {
              setError(e)
            } finally {
              setBusy(false)
              setRemoving(undefined)
            }
          }}
        >
          <p>They are signed out everywhere right away. Their actions stay in the audit log.</p>
        </ConfirmDialog>
      )}
    </>
  )
}

function Invite({ org, grantable }: { org: string; grantable: Role[] }) {
  const [email, setEmail] = useState('')
  const [role, setRole] = useState<Role>('viewer')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const [sent, setSent] = useState('')
  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(undefined)
    setSent('')
    try {
      await api.post('/api/v1/orgs/{org}/invitations', { path: { org }, body: { email: email.trim(), role } })
      setSent(`Invitation sent to ${email.trim()}.`)
      setEmail('')
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <form className="card section invite" onSubmit={submit} aria-labelledby="h-invite">
      <h2 id="h-invite">Invite someone</h2>
      <div className="invite-fields">
        <Field id="inv-email" label="Email">
          <input id="inv-email" type="email" autoComplete="off" required value={email} onChange={(e) => setEmail(e.target.value)} />
        </Field>
        <Field id="inv-role" label="Role">
          <select id="inv-role" value={role} onChange={(e) => setRole(e.target.value as Role)}>
            {grantable.map((r) => (
              <option key={r} value={r}>
                {r}
              </option>
            ))}
          </select>
        </Field>
        <button type="submit" className="btn btn-primary" disabled={busy || !email.includes('@')}>
          {busy ? 'Sending...' : 'Send invite'}
        </button>
      </div>
      <ErrorBox error={error} />
      {sent && (
        <p className="alert alert-ok" role="status">
          {sent}
        </p>
      )}
    </form>
  )
}
