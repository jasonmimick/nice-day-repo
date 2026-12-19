// SPDX-License-Identifier: Apache-2.0
import { useState } from 'react'
import { api, isSafeRedirect } from '../api'
import { useMe } from '../lib/session'
import { useQuery } from '../lib/useQuery'
import { count } from '../lib/format'
import { ErrorBox, Loading, PageHeader, Stat } from '../components/ui'

const PROVIDER: Record<string, string> = {
  none: 'Self-managed (no billing)',
  stripe: 'Card',
  aws_marketplace: 'AWS Marketplace',
  gcp_marketplace: 'Google Cloud Marketplace',
  azure_marketplace: 'Azure Marketplace',
  invoice: 'Invoice',
}

function monthLabel(d: string | undefined) {
  if (!d) return '-'
  const t = new Date(d + 'T00:00:00Z')
  return Number.isNaN(t.getTime()) ? d : t.toLocaleString('en-US', { month: 'short', year: 'numeric', timeZone: 'UTC' })
}

export function Billing() {
  const me = useMe()
  const org = me.org.slug
  const q = useQuery(() => api.get('/api/v1/orgs/{org}/billing', { path: { org } }), [org])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const b = q.data
  const active = b?.current_period?.active_nodes ?? 0
  const limit = b?.node_limit ?? null
  const pct = limit ? Math.min(100, Math.round((active / limit) * 100)) : 0

  return (
    <>
      <PageHeader title="Billing" kicker="Per active node, per month" />
      <ErrorBox error={q.error} onRetry={q.reload} />
      {q.loading && !b ? (
        <Loading />
      ) : b ? (
        <>
          <div className="stats">
            <Stat label="Plan" value={<span className="cap">{b.plan}</span>} note={b.status} />
            <Stat label="Billed through" value={PROVIDER[b.provider] ?? b.provider} />
            <Stat label="Active nodes this month" value={count(active)} note={limit ? `of ${count(limit)} on your plan` : 'no node limit'} />
          </div>
          {limit !== null && (
            <section className="card section" aria-labelledby="h-usage">
              <h2 id="h-usage">Node limit</h2>
              <div className="meter" role="meter" aria-valuemin={0} aria-valuemax={limit} aria-valuenow={active} aria-label="Active nodes against plan limit">
                <span className={`meter-fill ${pct >= 90 ? 'meter-hot' : ''}`} style={{ width: `${pct}%` }} />
              </div>
              <p className="small muted">
                {count(active)} of {count(limit)} nodes. At the limit, new enrollments are refused. Reports from enrolled nodes are never refused, since
                they carry the record of what was towed.
              </p>
            </section>
          )}
          <section className="card section" aria-labelledby="h-hist">
            <h2 id="h-hist">History</h2>
            <p className="muted small">A node counts once a month if it reported at least once. Name CI runners per slot so they are not counted twice.</p>
            {b.history?.length ? (
              <div className="table-wrap">
                <table className="table">
                  <thead>
                    <tr>
                      <th scope="col">Month</th>
                      <th scope="col" className="num">
                        Active nodes
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {b.history.map((h) => (
                      <tr key={h.period}>
                        <th scope="row" data-label="Month">
                          {monthLabel(h.period)}
                        </th>
                        <td className="num" data-label="Active nodes">
                          {count(h.active_nodes)}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : (
              <p className="muted">No history yet.</p>
            )}
          </section>
          {b.provider !== 'none' && (
            <div className="form-actions">
              <button
                type="button"
                className="btn btn-primary"
                disabled={busy}
                onClick={async () => {
                  setBusy(true)
                  setError(undefined)
                  try {
                    const r = await api.post('/api/v1/orgs/{org}/billing/portal', { path: { org } })
                    if (r.url && isSafeRedirect(r.url, window.location.origin)) window.location.assign(r.url)
                    else throw new Error('No billing portal for this plan.')
                  } catch (e) {
                    setError(e)
                  } finally {
                    setBusy(false)
                  }
                }}
              >
                {b.provider === 'stripe' ? 'Manage card and invoices' : 'Open billing portal'}
              </button>
            </div>
          )}
          <ErrorBox error={error} />
        </>
      ) : null}
    </>
  )
}
