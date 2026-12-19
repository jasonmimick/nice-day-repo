// SPDX-License-Identifier: Apache-2.0
// The six OSS policy fields (invariant I1) and the client-side mirror of the
// server clamp. The server is authoritative; this only drives the form.
import type { Schemas } from '../api'

export type Policy = Schemas['Policy']
export type Override = Schemas['PolicyOverride']
export type Mode = Schemas['Mode']

export const NUMBER_FIELDS = ['worktree_idle_hours', 'temp_idle_hours', 'branch_idle_hours', 'junk_idle_hours', 'lot_days'] as const
export type NumberField = (typeof NUMBER_FIELDS)[number]

export const FIELD_INFO: Record<NumberField, { label: string; unit: string; max: number; hint: string }> = {
  worktree_idle_hours: {
    label: 'Worktree idle time',
    unit: 'hours',
    max: 87600,
    hint: 'An agent worktree untouched this long, with nothing unsaved, gets a ticket.',
  },
  branch_idle_hours: {
    label: 'Merged branch idle time',
    unit: 'hours',
    max: 87600,
    hint: 'Local branches already merged and idle this long.',
  },
  temp_idle_hours: {
    label: 'Temp folder idle time',
    unit: 'hours',
    max: 87600,
    hint: 'Agent temp and scratch folders idle this long.',
  },
  junk_idle_hours: {
    label: 'Junk idle time',
    unit: 'hours',
    max: 87600,
    hint: 'Regenerable junk (build output, caches) idle this long.',
  },
  lot_days: {
    label: 'Days in the impound lot',
    unit: 'days',
    max: 3650,
    hint: 'Towed items wait here, releasable, before they are crushed. Disk is freed at crush, not tow.',
  },
}

export const OSS_DEFAULT: Policy = {
  mode: 'observe',
  worktree_idle_hours: 72,
  temp_idle_hours: 24,
  branch_idle_hours: 168,
  junk_idle_hours: 72,
  lot_days: 7,
}

/** Effective policy, as the server computes it (policy.Effective). */
export function effective(orgDefault: Policy, o: Override | undefined, forceObserve: boolean): Policy {
  const p: Policy = { ...orgDefault }
  if (o) {
    if (o.mode !== undefined && o.mode !== null) p.mode = o.mode
    for (const f of NUMBER_FIELDS) {
      const v = o[f]
      if (typeof v === 'number') p[f] = v
    }
  }
  if (p.mode !== 'tow' || forceObserve) p.mode = 'observe'
  return p
}

/**
 * Turning tow on needs an explicit confirmation: true when the configured mode
 * (before the kill switch) goes from anything but tow to tow.
 */
export function needsTowConfirm(savedMode: Mode | null | undefined, nextMode: Mode | null | undefined): boolean {
  return nextMode === 'tow' && savedMode !== 'tow'
}

/** Parse a number input. '' means inherit (null) when allowed. */
export function parseField(f: NumberField, raw: string, allowInherit: boolean): { value?: number | null; error?: string } {
  const s = raw.trim()
  if (s === '') return allowInherit ? { value: null } : { error: 'Required.' }
  if (!/^\d+$/.test(s)) return { error: 'Whole number, please.' }
  const n = Number(s)
  const max = FIELD_INFO[f].max
  if (n < 1 || n > max) return { error: `Between 1 and ${max.toLocaleString('en-US')}.` }
  return { value: n }
}
