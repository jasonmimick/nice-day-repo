// SPDX-License-Identifier: Apache-2.0
import { useMemo, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { api, ApiError, type Schemas } from '../api'
import { useMe } from '../lib/session'
import { can } from '../lib/rbac'
import { useQuery } from '../lib/useQuery'
import { agentLabel, ago, bytes, count, dateTime } from '../lib/format'
import { EnrollResult } from '../components/EnrollResult'
import { ConfirmDialog, Modal } from '../components/Modal'
import { Empty, ErrorBox, Field, Loading, ModeBadge, PageHeader, StatusBadge } from '../components/ui'

type Item = Schemas['Item']

function byAgent(items: Item[] | null | undefined) {
  const m = new Map<string, Record<string, { count: number; bytes: number }>>()
  for (const it of items ?? []) {
    const a = it.agent || 'unknown'
    const row = m.get(a) ?? {}
    const t = row[it.verdict] ?? { count: 0, bytes: 0 }
    t.count++
    t.bytes += it.bytes
    row[it.verdict] = t
    m.set(a, row)
  }
  return [...m.entries()].sort((x, y) => (y[1].review?.bytes ?? 0) + (y[1].tow?.bytes ?? 0) - ((x[1].review?.bytes ?? 0) + (x[1].tow?.bytes ?? 0)))
}

export function NodeDetail() {
  const me = useMe()
  const org = me.org.slug
  const { fleet = '', node = '' } = useParams()
  const nav = useNavigate()
  const n = useQuery(() => api.get('/api/v1/orgs/{org}/fleets/{fleet}/nodes/{node}', { path: { org, fleet, node } }), [org, fleet, node])
  const r = useQuery(
    () =>
      api.get('/api/v1/orgs/{org}/fleets/{fleet}/nodes/{node}/report', { path: { org, fleet, node } }).catch((e: unknown) => {
        if (e instanceof ApiError && e.status === 404) return null
        throw e
      }),
    [org, fleet, node],
  )
  const [dialog, setDialog] = useState<'rotate' | 'revoke' | 'delete'>()
  const [grace, setGrace] = useState('3600')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const [newToken, setNewToken] = useState<Schemas['NodeWithToken']>()
  const agents = useMemo(() => byAgent(r.data?.items), [r.data])
  const canManage = can(me.role, 'nodes.manage')

  if (n.error) return <ErrorBox error={n.error} onRetry={n.reload} />
  if (!n.data) return <Loading />
  const nd = n.data

  async function act(kind: 'rotate' | 'revoke' | 'delete') {
    setBusy(true)
    setError(undefined)
    const path = { org, fleet, node }
    try {
      if (kind === 'rotate') {
        const res = await api.post('/api/v1/orgs/{org}/fleets/{fleet}/nodes/{node}/rotate', { path, body: { grace_seconds: Number(grace) } })
        setNewToken(res)
      } else if (kind === 'revoke') {
        await api.post('/api/v1/orgs/{org}/fleets/{fleet}/nodes/{node}/revoke', { path })
      } else {
        await api.del('/api/v1/orgs/{org}/fleets/{fleet}/nodes/{node}', { path })
        nav(`/fleets/${fleet}`)
        return
      }
      setDialog(undefined)
      n.reload()
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }

  const mismatch = nd.policy_mode === 'tow' && nd.reported_mode !== 'tow'

  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumb">
        <Link to="/fleets">Fleets</Link> <span aria-hidden="true">/</span> <Link to={`/fleets/${fleet}`}>{fleet}</Link> <span aria-hidden="true">/</span>{' '}
        <span aria-current="page">{nd.name}</span>
      </nav>
      <PageHeader title={nd.name} kicker="Node" />

      {newToken && (
        <EnrollResult
          node={newToken}
          onDone={() => {
            setNewToken(undefined)
          }}
        />
      )}

      <section className="section card" aria-labelledby="h-mode">
        <h2 id="h-mode">Mode</h2>
        <div className="mode-compare">
          <div>
            <p className="stat-label">Policy says</p>
            <ModeBadge mode={nd.policy_mode} />
          </div>
          <div>
            <p className="stat-label">Node reports</p>
            <ModeBadge mode={nd.reported_mode} />
          </div>
          <div>
            <p className="stat-label">Towing?</p>
            <p className={nd.towing ? 'towing-yes' : 'towing-no'}>{nd.towing ? 'Yes' : 'No'}</p>
          </div>
        </div>
        {mismatch && (
          <p className="alert alert-warn">
            Policy says tow, but this node last reported observe, so it is <strong>not towing</strong>. Either it runs without <code>--allow-tow</code>,
            or it has not run since the policy changed.
          </p>
        )}
        <dl className="kv">
          <dt>Status</dt>
          <dd>
            <StatusBadge status={nd.status} />
          </dd>
          <dt>Last report</dt>
          <dd>
            {ago(nd.last_report_at)} <span className="muted small">{nd.last_report_at ? dateTime(nd.last_report_at) : ''}</span>
          </dd>
          <dt>Token expires</dt>
          <dd>{nd.token_expires_at ? dateTime(nd.token_expires_at) : 'never'}</dd>
          <dt>Enrolled</dt>
          <dd>{dateTime(nd.created_at)}</dd>
        </dl>
      </section>

      <section className="section card" aria-labelledby="h-report">
        <h2 id="h-report">Latest report</h2>
        <ErrorBox error={r.error} onRetry={r.reload} />
        {r.loading && r.data === undefined ? (
          <Loading />
        ) : !r.data ? (
          <Empty title="No report yet">Run the enrollment command on the machine. The first report shows up here.</Empty>
        ) : (
          <>
            <dl className="totals">
              {(['tow', 'review', 'keep', 'lot'] as const).map((k) => (
                <div key={k}>
                  <dt>{k === 'tow' ? 'Ready to tow' : k === 'lot' ? 'In the lot' : k === 'review' ? 'Review' : 'Keep'}</dt>
                  <dd>
                    {count(r.data?.totals[k]?.count ?? 0)} <span className="muted small">{bytes(r.data?.totals[k]?.bytes ?? 0)}</span>
                  </dd>
                </div>
              ))}
            </dl>

            <h3>By agent</h3>
            {agents.length ? (
              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th scope="col">Agent</th>
                      <th scope="col" className="num">
                        Ready to tow
                      </th>
                      <th scope="col" className="num">
                        Review
                      </th>
                      <th scope="col" className="num">
                        Keep
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {agents.map(([a, t]) => (
                      <tr key={a}>
                        <th scope="row" data-label="Agent">
                          {agentLabel(a)}
                        </th>
                        <td className="num" data-label="Ready to tow">
                          {count(t.tow?.count ?? 0)} · {bytes(t.tow?.bytes ?? 0)}
                        </td>
                        <td className="num" data-label="Review">
                          {count(t.review?.count ?? 0)} · {bytes(t.review?.bytes ?? 0)}
                        </td>
                        <td className="num" data-label="Keep">
                          {count(t.keep?.count ?? 0)} · {bytes(t.keep?.bytes ?? 0)}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : (
              <p className="muted">Nothing to tow or review on this node. Nice day.</p>
            )}

            {r.data.actions && r.data.actions.length > 0 && (
              <>
                <h3>Recent tows and crushes</h3>
                <ul className="rows">
                  {r.data.actions.map((a) => (
                    <li key={a.id + a.action + a.time} className="row">
                      <div className="row-main">
                        <span className="row-title">
                          <span className={`badge act-${a.action}`}>{a.action === 'crush' ? 'crushed' : 'towed'}</span> {a.repo || a.kind}
                        </span>
                        <span className="muted small break">{a.path}</span>
                      </div>
                      <span className="num">
                        {bytes(a.bytes)}
                        <span className="muted small block">{ago(a.time)}</span>
                      </span>
                    </li>
                  ))}
                </ul>
              </>
            )}

            {r.data.items && r.data.items.length > 0 && (
              <>
                <h3>Items</h3>
                <ul className="rows">
                  {r.data.items.map((it, i) => (
                    <li key={i} className="row">
                      <div className="row-main">
                        <span className="row-title">
                          <span className={`badge verdict-${it.verdict}`}>{it.verdict}</span> {it.kind} {it.repo ? `in ${it.repo}` : ''}
                        </span>
                        <span className="muted small break">{it.path}</span>
                        <span className="small">
                          {agentLabel(it.agent)} · {it.reason}
                        </span>
                      </div>
                      <span className="num">{bytes(it.bytes)}</span>
                    </li>
                  ))}
                </ul>
              </>
            )}
          </>
        )}
      </section>

      {canManage && (
        <section className="section card" aria-labelledby="h-token">
          <h2 id="h-token">Token</h2>
          <p className="muted small">The cloud cannot command a node. These only change whether its token is accepted.</p>
          <div className="row-actions">
            <button type="button" className="btn" onClick={() => setDialog('rotate')} disabled={nd.status === 'revoked'}>
              Rotate token
            </button>
            <button type="button" className="btn btn-danger" onClick={() => setDialog('revoke')} disabled={nd.status === 'revoked'}>
              Revoke token
            </button>
            <button type="button" className="btn btn-danger" onClick={() => setDialog('delete')}>
              Delete node
            </button>
          </div>
        </section>
      )}

      {dialog === 'rotate' && (
        <Modal title={`Rotate token for ${nd.name}`} onClose={() => setDialog(undefined)}>
          <Field id="grace" label="Keep the old token working for">
            <select id="grace" value={grace} onChange={(e) => setGrace(e.target.value)} data-autofocus>
              <option value="0">No grace: reject it now</option>
              <option value="900">15 minutes</option>
              <option value="3600">1 hour</option>
              <option value="86400">24 hours</option>
            </select>
          </Field>
          <ErrorBox error={error} />
          <div className="modal-actions">
            <button type="button" className="btn" onClick={() => setDialog(undefined)}>
              Cancel
            </button>
            <button type="button" className="btn btn-primary" disabled={busy} onClick={() => void act('rotate')}>
              {busy ? 'Rotating...' : 'Rotate'}
            </button>
          </div>
        </Modal>
      )}
      {dialog === 'revoke' && (
        <ConfirmDialog title={`Revoke ${nd.name}'s token?`} confirmLabel="Revoke" danger busy={busy} onCancel={() => setDialog(undefined)} onConfirm={() => void act('revoke')}>
          <p>Its next policy fetch or report is rejected. Anything already in its local lot stays there and can still be released on the machine.</p>
          <ErrorBox error={error} />
        </ConfirmDialog>
      )}
      {dialog === 'delete' && (
        <ConfirmDialog title={`Delete ${nd.name}?`} confirmLabel="Delete node" danger busy={busy} onCancel={() => setDialog(undefined)} onConfirm={() => void act('delete')}>
          <p>Revokes its tokens and removes it from the list. History and audit stay.</p>
          <ErrorBox error={error} />
        </ConfirmDialog>
      )}
    </>
  )
}
