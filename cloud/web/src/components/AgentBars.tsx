// SPDX-License-Identifier: Apache-2.0
// One series, so no legend: each bar is labeled with the agent name and its value
// in text ink. A plain list underneath doubles as the table view.
import type { Schemas } from '../api'
import { agentLabel, bytes, count } from '../lib/format'

export function AgentBars({ byAgent, metric = 'bytes' }: { byAgent: Record<string, Schemas['Tally']>; metric?: 'bytes' | 'count' }) {
  const rows = Object.entries(byAgent).sort((a, b) => b[1][metric] - a[1][metric])
  const max = Math.max(1, ...rows.map(([, t]) => t[metric]))
  if (!rows.length) return null
  return (
    <ul className="bars" aria-label="Review backlog by agent">
      {rows.map(([agent, t]) => (
        <li key={agent} className="bar-row" title={`${agentLabel(agent)}: ${count(t.count)} items, ${bytes(t.bytes)}`}>
          <span className="bar-label">{agentLabel(agent)}</span>
          <span className="bar-track" aria-hidden="true">
            <span className="bar-fill" style={{ width: `${Math.max(2, (t[metric] / max) * 100)}%` }} />
          </span>
          <span className="bar-value">
            {count(t.count)} · {bytes(t.bytes)}
          </span>
        </li>
      ))}
    </ul>
  )
}
