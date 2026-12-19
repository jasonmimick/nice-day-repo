// SPDX-License-Identifier: Apache-2.0
import { Link } from 'react-router-dom'
import type { Schemas } from '../api'
import { ago, bytes, count } from '../lib/format'
import { ModePair, StatusBadge } from './ui'

export function NodeRows({ nodes, showFleet }: { nodes: Schemas['Node'][]; showFleet?: boolean }) {
  return (
    <div className="table-wrap">
      <table className="table nodes-table">
        <thead>
          <tr>
            <th scope="col">Node</th>
            <th scope="col">Status</th>
            <th scope="col">Policy vs node mode</th>
            <th scope="col">Last report</th>
            <th scope="col" className="num">
              Review
            </th>
            <th scope="col" className="num">
              In the lot
            </th>
          </tr>
        </thead>
        <tbody>
          {nodes.map((n) => (
            <tr key={n.id}>
              <th scope="row" data-label="Node">
                <Link to={`/fleets/${n.fleet}/nodes/${encodeURIComponent(n.name)}`} className="mono">
                  {n.name}
                </Link>
                {showFleet && <span className="muted small block">{n.fleet}</span>}
              </th>
              <td data-label="Status">
                <StatusBadge status={n.status} />
              </td>
              <td data-label="Mode">
                <ModePair policy={n.policy_mode} reported={n.reported_mode} />
              </td>
              <td data-label="Last report">{ago(n.last_report_at)}</td>
              <td data-label="Review" className="num">
                {count(n.totals?.review?.count)}
              </td>
              <td data-label="In the lot" className="num">
                {bytes(n.totals?.lot?.bytes)}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
