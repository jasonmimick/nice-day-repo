// SPDX-License-Identifier: Apache-2.0
// Every node across the org's fleets. The API lists nodes per fleet, so this
// fans out one request per fleet (fine at console scale; see CONTRACT-ISSUES.md).
import { useState } from 'react'
import { api, type Schemas } from '../api'
import { useMe } from '../lib/session'
import { useQuery } from '../lib/useQuery'
import { NodeRows } from '../components/NodeRows'
import { Empty, ErrorBox, Loading, PageHeader } from '../components/ui'

type Status = '' | 'active' | 'stale' | 'never_reported' | 'revoked'

export function Nodes() {
  const me = useMe()
  const org = me.org.slug
  const [status, setStatus] = useState<Status>('')
  const [mismatchOnly, setMismatchOnly] = useState(false)
  const q = useQuery(async () => {
    const fleets = await api.get('/api/v1/orgs/{org}/fleets', { path: { org }, query: { limit: 200 } })
    const lists = await Promise.all(
      fleets.items.map((f) =>
        api.get('/api/v1/orgs/{org}/fleets/{fleet}/nodes', { path: { org, fleet: f.slug }, query: { limit: 200, status: status || undefined } }),
      ),
    )
    return lists.flatMap((l) => l.items)
  }, [org, status])

  const nodes: Schemas['Node'][] = (q.data ?? []).filter((n) => !mismatchOnly || (n.policy_mode === 'tow' && n.reported_mode !== 'tow'))

  return (
    <>
      <PageHeader title="Nodes" kicker="Every machine that reports in" />
      <div className="filters" role="group" aria-label="Filter nodes">
        <div className="field inline">
          <label htmlFor="node-status">Status</label>
          <select id="node-status" value={status} onChange={(e) => setStatus(e.target.value as Status)}>
            <option value="">Any</option>
            <option value="active">Active</option>
            <option value="stale">Stale</option>
            <option value="never_reported">Never reported</option>
            <option value="revoked">Revoked</option>
          </select>
        </div>
        <label className="check">
          <input type="checkbox" checked={mismatchOnly} onChange={(e) => setMismatchOnly(e.target.checked)} /> Only nodes not towing when policy says tow
        </label>
      </div>
      <p className="muted small">
        <strong>Policy</strong> is what the cloud tells the node. <strong>Node</strong> is what the node last reported running. A node tows only when
        both say tow (it needs <code>--allow-tow</code>).
      </p>
      <ErrorBox error={q.error} onRetry={q.reload} />
      {q.loading && !q.data ? <Loading /> : nodes.length ? <NodeRows nodes={nodes} showFleet /> : <Empty title="No nodes match">Try another filter, or enroll a node from a fleet page.</Empty>}
    </>
  )
}
