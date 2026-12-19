// SPDX-License-Identifier: Apache-2.0
import { useState } from 'react'
import { api, type Schemas } from '../api'
import { useMe } from '../lib/session'
import { useQuery } from '../lib/useQuery'
import { agentLabel, ago, bytes, count } from '../lib/format'
import { AgentBars } from '../components/AgentBars'
import { Empty, ErrorBox, Loading, PageHeader } from '../components/ui'

export function Review() {
  const me = useMe()
  const org = me.org.slug
  const [fleet, setFleet] = useState('')
  const [agent, setAgent] = useState('')
  const [sort, setSort] = useState<'bytes' | 'age'>('bytes')
  const [more, setMore] = useState<Schemas['ReviewItem'][]>([])
  const [cursor, setCursor] = useState<string>()
  const [moreError, setMoreError] = useState<unknown>()
  const fleets = useQuery(() => api.get('/api/v1/orgs/{org}/fleets', { path: { org }, query: { limit: 200 } }), [org])
  const query = { fleet: fleet || undefined, agent: agent || undefined, sort, limit: 50 }
  const q = useQuery(async () => {
    const r = await api.get('/api/v1/orgs/{org}/review-items', { path: { org }, query })
    setMore([])
    setCursor(r.next_cursor)
    return r
  }, [org, fleet, agent, sort])

  async function loadMore() {
    if (!cursor) return
    try {
      const r = await api.get('/api/v1/orgs/{org}/review-items', { path: { org }, query: { ...query, cursor } })
      setMore((m) => [...m, ...r.items])
      setCursor(r.next_cursor)
    } catch (e) {
      setMoreError(e)
    }
  }

  const items = [...(q.data?.items ?? []), ...more]
  return (
    <>
      <PageHeader title="Review backlog" kicker="Left for a human to decide" />
      <p className="muted">
        niceday never tows these on its own: unsaved changes, unpushed commits, or anything it is not sure about. When unsure, the verdict is review.
        Losing work is worse than leaving clutter.
      </p>
      <div className="filters" role="group" aria-label="Filter review items">
        <div className="field inline">
          <label htmlFor="rv-fleet">Fleet</label>
          <select id="rv-fleet" value={fleet} onChange={(e) => setFleet(e.target.value)}>
            <option value="">All fleets</option>
            {fleets.data?.items.map((f) => (
              <option key={f.slug} value={f.slug}>
                {f.name}
              </option>
            ))}
          </select>
        </div>
        <div className="field inline">
          <label htmlFor="rv-agent">Agent</label>
          <select id="rv-agent" value={agent} onChange={(e) => setAgent(e.target.value)}>
            <option value="">All agents</option>
            <option value="claude-code">Claude Code</option>
            <option value="cursor">Cursor</option>
            <option value="codex">Codex</option>
            <option value="unknown">Unknown</option>
          </select>
        </div>
        <div className="field inline">
          <label htmlFor="rv-sort">Sort</label>
          <select id="rv-sort" value={sort} onChange={(e) => setSort(e.target.value as 'bytes' | 'age')}>
            <option value="bytes">Biggest first</option>
            <option value="age">Oldest first</option>
          </select>
        </div>
      </div>
      <ErrorBox error={q.error} onRetry={q.reload} />
      {q.loading && !q.data ? (
        <Loading />
      ) : q.data ? (
        <>
          <section className="card section" aria-labelledby="h-by-agent">
            <h2 id="h-by-agent">
              {count(q.data.total.count)} items <span className="muted">· {bytes(q.data.total.bytes)}</span>
            </h2>
            <AgentBars byAgent={q.data.by_agent ?? {}} />
          </section>
          {items.length ? (
            <ul className="rows card">
              {items.map((r, i) => (
                <li key={i} className="row">
                  <div className="row-main">
                    <span className="row-title">
                      {r.kind} {r.repo ? `in ${r.repo}` : ''} {r.branch ? <span className="mono small">({r.branch})</span> : null}
                    </span>
                    <span className="muted small break mono">{r.path ?? (r.path_hash ? `hashed ${r.path_hash.slice(0, 12)}` : 'path hidden by org setting')}</span>
                    <span className="small">
                      {r.node} · {r.fleet} · {agentLabel(r.agent)} · {r.reason} · seen {ago(r.first_seen_at)}
                    </span>
                  </div>
                  <span className="num">{bytes(r.bytes)}</span>
                </li>
              ))}
            </ul>
          ) : (
            <Empty title="Nothing to review. Nice day." />
          )}
          <ErrorBox error={moreError} />
          {cursor && (
            <button type="button" className="btn btn-block" onClick={() => void loadMore()}>
              Load more
            </button>
          )}
        </>
      ) : null}
    </>
  )
}
