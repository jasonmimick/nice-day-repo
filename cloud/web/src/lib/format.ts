// SPDX-License-Identifier: Apache-2.0
const UNITS = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']

export function bytes(n: number | undefined | null): string {
  if (n === undefined || n === null || !Number.isFinite(n)) return '-'
  let v = n
  let i = 0
  while (Math.abs(v) >= 1024 && i < UNITS.length - 1) {
    v /= 1024
    i++
  }
  return `${v >= 100 || i === 0 ? Math.round(v) : v.toFixed(1)} ${UNITS[i]}`
}

export function count(n: number | undefined | null): string {
  if (n === undefined || n === null) return '-'
  return n.toLocaleString('en-US')
}

export function ago(iso: string | undefined, now: Date = new Date()): string {
  if (!iso) return 'never'
  const t = Date.parse(iso)
  if (Number.isNaN(t)) return '-'
  const s = Math.round((now.getTime() - t) / 1000)
  if (s < 0) return 'in ' + span(-s)
  if (s < 45) return 'just now'
  return span(s) + ' ago'
}

function span(s: number): string {
  if (s < 3600) return `${Math.max(1, Math.round(s / 60))} min`
  if (s < 86400) return `${Math.round(s / 3600)} h`
  return `${Math.round(s / 86400)} d`
}

export function dateTime(iso: string | undefined): string {
  if (!iso) return '-'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '-'
  return d.toLocaleString('en-US', { dateStyle: 'medium', timeStyle: 'short' })
}

export function isoDate(d: Date): string {
  return d.toISOString().slice(0, 10)
}

export function agentLabel(a: string | undefined): string {
  switch (a) {
    case 'claude-code':
      return 'Claude Code'
    case 'cursor':
      return 'Cursor'
    case 'codex':
      return 'Codex'
    case '':
    case undefined:
    case 'unknown':
      return 'Unknown agent'
    default:
      return a
  }
}
