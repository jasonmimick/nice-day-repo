// SPDX-License-Identifier: Apache-2.0
import { useState, type FormEvent } from 'react'
import { api, type Schemas } from '../api'
import { useMe } from '../lib/session'
import { useQuery } from '../lib/useQuery'
import { ago, dateTime } from '../lib/format'
import { ConfirmDialog, Modal } from '../components/Modal'
import { Empty, ErrorBox, Field, Loading, PageHeader, SecretOnce } from '../components/ui'

const ROLE_INFO: Record<Schemas['KeyRole'], string> = {
  admin: 'Manage fleets, policy and nodes. Fleet-scoped admin keys also work with the OSS PUT /v1/policy off switch.',
  viewer: 'Read fleets, nodes, reports. Fleet-scoped viewer keys work with GET /v1/nodes.',
  auditor: 'Read and export the audit log.',
  enroller: 'Only enroll nodes in one fleet (CI runner bootstrap). Node tokens it creates must expire within 7 days.',
}

export function ApiKeys() {
  const me = useMe()
  const org = me.org.slug
  const q = useQuery(() => api.get('/api/v1/orgs/{org}/api-keys', { path: { org }, query: { limit: 200 } }), [org])
  const [creating, setCreating] = useState(false)
  const [secret, setSecret] = useState<Schemas['ApiKeyWithSecret']>()
  const [revoking, setRevoking] = useState<Schemas['ApiKey']>()
  const [error, setError] = useState<unknown>()
  const [busy, setBusy] = useState(false)
  const [now] = useState(() => Date.now())

  return (
    <>
      <PageHeader title="API keys" kicker="For scripts, CI and Terraform">
        {!secret && (
          <button type="button" className="btn btn-primary" onClick={() => setCreating(true)}>
            New key
          </button>
        )}
      </PageHeader>
      {secret && (
        <SecretOnce label={`API key ${secret.name}`} value={secret.secret} onDone={() => setSecret(undefined)}>
          <p className="small">
            Use it as <code>Authorization: Bearer &lt;key&gt;</code>. It expires {dateTime(secret.expires_at)}.
          </p>
        </SecretOnce>
      )}
      <ErrorBox error={q.error ?? error} onRetry={q.reload} />
      {q.loading && !q.data ? (
        <Loading />
      ) : q.data?.items.length ? (
        <ul className="rows card">
          {q.data.items.map((k) => {
            const expired = Date.parse(k.expires_at) < now
            return (
              <li key={k.id} className="row">
                <div className="row-main">
                  <span className="row-title">
                    {k.name} <span className="badge">{k.role}</span> {k.fleet ? <span className="badge">fleet {k.fleet}</span> : <span className="badge">org-wide</span>}
                    {expired && <span className="badge status-revoked">expired</span>}
                  </span>
                  <span className="small muted">
                    <span className="mono">ndk_{k.id}_…</span> · expires {dateTime(k.expires_at)} · last used {ago(k.last_used_at)}
                    {k.created_by ? ` · by ${k.created_by}` : ''}
                  </span>
                </div>
                <button type="button" className="btn btn-small btn-danger" onClick={() => setRevoking(k)}>
                  Revoke
                </button>
              </li>
            )
          })}
        </ul>
      ) : (
        <Empty title="No API keys">Keys always expire (at most one year) and are shown once.</Empty>
      )}
      {creating && (
        <CreateKey
          org={org}
          onClose={() => setCreating(false)}
          onCreated={(k) => {
            setCreating(false)
            setSecret(k)
            q.reload()
          }}
        />
      )}
      {revoking && (
        <ConfirmDialog
          title={`Revoke ${revoking.name}?`}
          confirmLabel="Revoke key"
          danger
          busy={busy}
          onCancel={() => setRevoking(undefined)}
          onConfirm={async () => {
            setBusy(true)
            try {
              await api.del('/api/v1/orgs/{org}/api-keys/{key}', { path: { org, key: revoking.id } })
              q.reload()
            } catch (e) {
              setError(e)
            } finally {
              setBusy(false)
              setRevoking(undefined)
            }
          }}
        >
          <p>Anything using it gets 401 on its next request.</p>
        </ConfirmDialog>
      )}
    </>
  )
}

function CreateKey({ org, onClose, onCreated }: { org: string; onClose: () => void; onCreated: (k: Schemas['ApiKeyWithSecret']) => void }) {
  const fleets = useQuery(() => api.get('/api/v1/orgs/{org}/fleets', { path: { org }, query: { limit: 200 } }), [org])
  const [name, setName] = useState('')
  const [role, setRole] = useState<Schemas['KeyRole']>('viewer')
  const [fleet, setFleet] = useState('')
  const [expires, setExpires] = useState('7776000')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const needsFleet = role === 'enroller'
  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(undefined)
    try {
      const body: Schemas['ApiKeyCreate'] = { name: name.trim(), role, expires_in_seconds: Number(expires) }
      if (fleet) body.fleet = fleet
      onCreated(await api.post('/api/v1/orgs/{org}/api-keys', { path: { org }, body }))
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal title="New API key" onClose={onClose}>
      <form onSubmit={submit}>
        <Field id="key-name" label="Name" hint="What uses it, e.g. terraform or ci-bootstrap.">
          <input id="key-name" data-autofocus required value={name} onChange={(e) => setName(e.target.value)} aria-describedby="key-name-hint" />
        </Field>
        <Field id="key-role" label="Role" hint={ROLE_INFO[role]}>
          <select id="key-role" value={role} onChange={(e) => setRole(e.target.value as Schemas['KeyRole'])} aria-describedby="key-role-hint">
            <option value="viewer">viewer</option>
            <option value="auditor">auditor</option>
            <option value="admin">admin</option>
            <option value="enroller">enroller</option>
          </select>
        </Field>
        <Field id="key-fleet" label={needsFleet ? 'Fleet (required)' : 'Fleet (optional)'} hint="A fleet-scoped key cannot see or change other fleets.">
          <select id="key-fleet" value={fleet} onChange={(e) => setFleet(e.target.value)} aria-describedby="key-fleet-hint">
            {!needsFleet && <option value="">Whole org</option>}
            {needsFleet && <option value="">Pick a fleet</option>}
            {fleets.data?.items.map((f) => (
              <option key={f.slug} value={f.slug}>
                {f.name}
              </option>
            ))}
          </select>
        </Field>
        <Field id="key-exp" label="Expires in">
          <select id="key-exp" value={expires} onChange={(e) => setExpires(e.target.value)}>
            <option value="86400">1 day</option>
            <option value="2592000">30 days</option>
            <option value="7776000">90 days</option>
            <option value="31536000">1 year (maximum)</option>
          </select>
        </Field>
        <ErrorBox error={error} />
        <div className="modal-actions">
          <button type="button" className="btn" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary" disabled={busy || !name.trim() || (needsFleet && !fleet)}>
            {busy ? 'Creating...' : 'Create and show key'}
          </button>
        </div>
      </form>
    </Modal>
  )
}
