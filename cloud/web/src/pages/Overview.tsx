// SPDX-License-Identifier: Apache-2.0
import { Link } from 'react-router-dom'
import { api } from '../api'
import { useMe } from '../lib/session'
import { useQuery } from '../lib/useQuery'
import { agentLabel, bytes, count, isoDate } from '../lib/format'
import { AgentBars } from '../components/AgentBars'
import { Empty, ErrorBox, Loading, ModeBadge, PageHeader, Stat } from '../components/ui'

export function Overview() {
  const me = useMe()
  const org = me.org.slug
  const to = new Date()
  const from = new Date(to.getTime() - 30 * 86400_000)
  const range = { from: isoDate(from), to: isoDate(to) }

  const metrics = useQuery(() => api.get('/api/v1/orgs/{org}/metrics', { path: { org }, query: range }), [org, range.from])
  const review = useQuery(() => api.get('/api/v1/orgs/{org}/review-items', { path: { org }, query: { limit: 5, sort: 'bytes' } }), [org])
  const fleets = useQuery(() => api.get('/api/v1/orgs/{org}/fleets', { path: { org }, query: { limit: 200 } }), [org])

  const s = metrics.data?.summary
  return (
    <>
      <PageHeader title="Overview" kicker={`${me.org.name} · last 30 days`} />

      <section aria-labelledby="h-lot" className="section">
        <h2 id="h-lot" className="sr-only">
          Totals
        </h2>
        <ErrorBox error={metrics.error} onRetry={metrics.reload} />
        {metrics.loading && !s ? (
          <Loading label="Counting tickets" />
        ) : s ? (
          <div className="stats">
            <Stat
              label="Active nodes"
              value={count(s.active_nodes)}
              note={
                <>
                  {count(s.towing_nodes)} towing, the rest observing
                </>
              }
            />
            <Stat label="Disk reclaimed" value={bytes(s.reclaimed_bytes)} note="Freed at crush, not tow." />
            <Stat label="In the impound lot" value={bytes(s.impounded_bytes)} note="Towed, still releasable." />
            <Stat label="Towed" value={count(s.towed?.count)} note={bytes(s.towed?.bytes)} />
            <Stat label="Crushed" value={count(s.crushed?.count)} note={bytes(s.crushed?.bytes)} />
            <Stat label="Ready to tow" value={count(s.ready_to_tow?.count)} note={bytes(s.ready_to_tow?.bytes) + ' waiting on a tow policy'} />
          </div>
        ) : null}
      </section>

      <section aria-labelledby="h-review" className="section card">
        <div className="section-head">
          <h2 id="h-review">Review backlog by agent</h2>
          <Link to="/review">See all</Link>
        </div>
        <p className="muted small">Things niceday will not touch on its own: unsaved work, unmerged branches, anything it is unsure about. A human decides.</p>
        <ErrorBox error={review.error} onRetry={review.reload} />
        {review.loading && !review.data ? (
          <Loading />
        ) : review.data ? (
          review.data.total.count ? (
            <>
              <p className="big-number">
                {count(review.data.total.count)} <span className="muted">items, {bytes(review.data.total.bytes)}</span>
              </p>
              <AgentBars byAgent={review.data.by_agent ?? {}} />
            </>
          ) : (
            <Empty title="Nothing to review. Nice day.">No node reports anything it is unsure about.</Empty>
          )
        ) : null}
      </section>

      <section aria-labelledby="h-fleets" className="section card">
        <div className="section-head">
          <h2 id="h-fleets">Fleets</h2>
          <Link to="/fleets">Manage</Link>
        </div>
        <ErrorBox error={fleets.error} onRetry={fleets.reload} />
        {fleets.loading && !fleets.data ? (
          <Loading />
        ) : fleets.data?.items.length ? (
          <ul className="rows">
            {fleets.data.items.map((f) => (
              <li key={f.id} className="row">
                <Link to={`/fleets/${f.slug}`} className="row-main">
                  <span className="row-title">{f.name}</span>
                  <span className="muted small">{count(f.node_count)} nodes</span>
                </Link>
                <ModeBadge mode={f.effective_mode} />
              </li>
            ))}
          </ul>
        ) : (
          <Empty title="No fleets yet">
            <Link to="/fleets">Create a fleet</Link>, then enroll your first node.
          </Empty>
        )}
      </section>

      {review.data && review.data.items.length > 0 && (
        <section aria-labelledby="h-biggest" className="section card">
          <h2 id="h-biggest">Biggest items waiting for review</h2>
          <ul className="rows">
            {review.data.items.map((r, i) => (
              <li key={i} className="row">
                <div className="row-main">
                  <span className="row-title">{r.repo || r.path || r.path_hash || r.kind}</span>
                  <span className="muted small">
                    {r.kind} on {r.node} · {agentLabel(r.agent)} · {r.reason}
                  </span>
                </div>
                <span className="num">{bytes(r.bytes)}</span>
              </li>
            ))}
          </ul>
        </section>
      )}
    </>
  )
}
