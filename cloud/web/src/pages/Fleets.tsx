// SPDX-License-Identifier: Apache-2.0
import { useState, type FormEvent } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { api, type Schemas } from '../api'
import { useMe } from '../lib/session'
import { can } from '../lib/rbac'
import { useQuery } from '../lib/useQuery'
import { bytes, count, dateTime } from '../lib/format'
import { NodeRows } from '../components/NodeRows'
import { ConfirmDialog, Modal } from '../components/Modal'
import { Empty, ErrorBox, Field, Loading, ModeBadge, PageHeader, Stat } from '../components/ui'

const SLUG = /^[a-z0-9][a-z0-9-]{0,62}$/

export function Fleets() {
  const me = useMe()
  const org = me.org.slug
  const q = useQuery(() => api.get('/api/v1/orgs/{org}/fleets', { path: { org }, query: { limit: 200 } }), [org])
  const [creating, setCreating] = useState(false)
  const canEdit = can(me.role, 'fleets.edit')

  return (
    <>
      <PageHeader title="Fleets" kicker="Groups of nodes that share a policy">
        {canEdit && (
          <button type="button" className="btn btn-primary" onClick={() => setCreating(true)}>
            New fleet
          </button>
        )}
      </PageHeader>
      <ErrorBox error={q.error} onRetry={q.reload} />
      {q.loading && !q.data ? (
        <Loading />
      ) : q.data?.items.length ? (
        <ul className="cards">
          {q.data.items.map((f) => (
            <li key={f.id} className="card fleet-card">
              <Link to={`/fleets/${f.slug}`} className="card-link">
                <span className="row-title">{f.name}</span>
                <span className="muted small mono">{f.slug}</span>
              </Link>
              <div className="fleet-meta">
                <ModeBadge mode={f.effective_mode} label="mode" />
                {f.has_override && <span className="badge">own policy</span>}
              </div>
              <dl className="kv">
                <dt>Nodes</dt>
                <dd>{count(f.node_count)}</dd>
                <dt>Review</dt>
                <dd>{count(f.totals?.review?.count)}</dd>
                <dt>In the lot</dt>
                <dd>{bytes(f.totals?.lot?.bytes)}</dd>
              </dl>
            </li>
          ))}
        </ul>
      ) : (
        <Empty title="No fleets yet">
          A fleet is a group of machines (laptops, CI runners, dev boxes) that share a policy.
          {canEdit ? ' Create one to enroll your first node.' : ''}
        </Empty>
      )}
      {creating && (
        <CreateFleet
          org={org}
          onClose={() => setCreating(false)}
          onCreated={(f) => {
            setCreating(false)
            q.reload()
            return f
          }}
        />
      )}
    </>
  )
}

function CreateFleet({ org, onClose, onCreated }: { org: string; onClose: () => void; onCreated: (f: Schemas['Fleet']) => void }) {
  const nav = useNavigate()
  const [name, setName] = useState('')
  const [slug, setSlug] = useState('')
  const [touched, setTouched] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const auto = name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 63)
  const s = touched ? slug : auto
  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(undefined)
    try {
      const f = await api.post('/api/v1/orgs/{org}/fleets', { path: { org }, body: { slug: s, name: name.trim() } })
      onCreated(f)
      nav(`/fleets/${f.slug}`)
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal title="New fleet" onClose={onClose}>
      <form onSubmit={submit}>
        <Field id="fleet-name" label="Name" hint="For example: CI runners, Laptops, GPU boxes.">
          <input id="fleet-name" data-autofocus required value={name} onChange={(e) => setName(e.target.value)} aria-describedby="fleet-name-hint" />
        </Field>
        <Field id="fleet-slug" label="Fleet id" hint="Lowercase letters, digits and dashes. Cannot change later.">
          <input
            id="fleet-slug"
            required
            value={s}
            aria-invalid={s && !SLUG.test(s) ? true : undefined}
            aria-describedby="fleet-slug-hint"
            onChange={(e) => {
              setTouched(true)
              setSlug(e.target.value)
            }}
          />
        </Field>
        <ErrorBox error={error} />
        <div className="modal-actions">
          <button type="button" className="btn" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary" disabled={busy || !SLUG.test(s) || !name.trim()}>
            {busy ? 'Creating...' : 'Create fleet'}
          </button>
        </div>
      </form>
    </Modal>
  )
}

export function FleetDetail() {
  const me = useMe()
  const org = me.org.slug
  const { fleet = '' } = useParams()
  const nav = useNavigate()
  const f = useQuery(() => api.get('/api/v1/orgs/{org}/fleets/{fleet}', { path: { org, fleet } }), [org, fleet])
  const nodes = useQuery(() => api.get('/api/v1/orgs/{org}/fleets/{fleet}/nodes', { path: { org, fleet }, query: { limit: 200 } }), [org, fleet])
  const [deleting, setDeleting] = useState(false)
  const [confirmText, setConfirmText] = useState('')
  const [busy, setBusy] = useState(false)
  const [delError, setDelError] = useState<unknown>()
  const canEdit = can(me.role, 'fleets.edit')
  const canEnroll = can(me.role, 'nodes.manage')

  if (f.error) return <ErrorBox error={f.error} onRetry={f.reload} />
  if (!f.data) return <Loading />
  const fl = f.data

  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumb">
        <Link to="/fleets">Fleets</Link> <span aria-hidden="true">/</span> <span aria-current="page">{fl.name}</span>
      </nav>
      <PageHeader title={fl.name} kicker={`Fleet ${fl.slug}`}>
        <Link className="btn" to={`/fleets/${fl.slug}/policy`}>
          Policy
        </Link>
        {canEnroll && (
          <Link className="btn btn-primary" to={`/fleets/${fl.slug}/enroll`}>
            Enroll a node
          </Link>
        )}
      </PageHeader>

      <div className="stats">
        <Stat label="Mode" value={<ModeBadge mode={fl.effective_mode} />} note={fl.has_override ? 'Fleet override' : 'Inherits the org default'} />
        <Stat label="Nodes" value={count(fl.node_count)} />
        <Stat label="Review" value={count(fl.totals?.review?.count)} note={bytes(fl.totals?.review?.bytes)} />
        <Stat label="In the lot" value={count(fl.totals?.lot?.count)} note={bytes(fl.totals?.lot?.bytes)} />
      </div>

      <section className="section card" aria-labelledby="h-nodes">
        <h2 id="h-nodes">Nodes</h2>
        <ErrorBox error={nodes.error} onRetry={nodes.reload} />
        {nodes.loading && !nodes.data ? (
          <Loading />
        ) : nodes.data?.items.length ? (
          <NodeRows nodes={nodes.data.items} />
        ) : (
          <Empty title="No nodes in this fleet yet">
            {canEnroll ? (
              <>
                <Link to={`/fleets/${fl.slug}/enroll`}>Enroll a node</Link>: you get a token and one command to paste on the machine.
              </>
            ) : (
              'An owner or admin can enroll nodes.'
            )}
          </Empty>
        )}
      </section>

      {canEdit && (
        <section className="section card danger-zone" aria-labelledby="h-danger">
          <h2 id="h-danger">Danger zone</h2>
          <p className="muted small">Created {dateTime(fl.created_at)}. Deleting revokes every node token and fleet API key in this fleet. History and audit stay.</p>
          <button type="button" className="btn btn-danger" onClick={() => setDeleting(true)}>
            Delete fleet
          </button>
        </section>
      )}

      {deleting && (
        <ConfirmDialog
          title={`Delete ${fl.name}?`}
          confirmLabel="Delete fleet"
          danger
          busy={busy}
          disabled={confirmText !== fl.slug}
          onCancel={() => {
            setDeleting(false)
            setConfirmText('')
          }}
          onConfirm={async () => {
            setBusy(true)
            try {
              await api.del('/api/v1/orgs/{org}/fleets/{fleet}', { path: { org, fleet: fl.slug } })
              nav('/fleets')
            } catch (e) {
              setDelError(e)
            } finally {
              setBusy(false)
            }
          }}
        >
          <p>Its {count(fl.node_count)} nodes stop being able to fetch policy or report. Items already towed on those machines stay in their local lot.</p>
          <Field id="del-confirm" label={`Type ${fl.slug} to confirm`}>
            <input id="del-confirm" autoComplete="off" value={confirmText} onChange={(e) => setConfirmText(e.target.value)} />
          </Field>
          <ErrorBox error={delError} />
        </ConfirmDialog>
      )}
    </>
  )
}
