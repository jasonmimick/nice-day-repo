// SPDX-License-Identifier: Apache-2.0
// Edits only the six OSS policy fields. There is no field for paths, globs or
// patterns, by design (invariant I1): those live on the node.
import { useId, useState, type FormEvent } from 'react'
import { ConfirmDialog } from './Modal'
import { ErrorBox } from './ui'
import { FIELD_INFO, NUMBER_FIELDS, needsTowConfirm, parseField, type Mode, type NumberField, type Override, type Policy } from '../lib/policy'

export interface PolicyEditorProps {
  /** org: every field required. fleet: empty = inherit the org default. */
  kind: 'org' | 'fleet'
  /** Where this policy applies, for copy ("the org default", "fleet ci-linux"). */
  scope: string
  saved: Override
  orgDefault?: Policy
  forceObserve: boolean
  canEdit: boolean
  onSave: (next: Override) => Promise<void>
}

type Texts = Record<NumberField, string>

function toTexts(o: Override): Texts {
  const t = {} as Texts
  for (const f of NUMBER_FIELDS) {
    const v = o[f]
    t[f] = typeof v === 'number' ? String(v) : ''
  }
  return t
}

export function PolicyEditor({ kind, scope, saved, orgDefault, forceObserve, canEdit, onSave }: PolicyEditorProps) {
  const uid = useId()
  const inherit = kind === 'fleet'
  const [mode, setMode] = useState<Mode | null>(saved.mode ?? null)
  const [texts, setTexts] = useState<Texts>(() => toTexts(saved))
  const [errors, setErrors] = useState<Partial<Record<NumberField, string>>>({})
  const [pending, setPending] = useState<Override>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const [notice, setNotice] = useState('')

  const savedMode = saved.mode ?? null
  const configuredTow = (savedMode ?? (inherit ? orgDefault?.mode : undefined)) === 'tow'

  async function commit(next: Override) {
    setBusy(true)
    setError(undefined)
    setNotice('')
    try {
      await onSave(next)
      setNotice(next.mode === 'tow' ? `Tow is on for ${scope}. Nodes started with --allow-tow will tow on their next run.` : `Saved for ${scope}.`)
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
      setPending(undefined)
    }
  }

  function submit(e: FormEvent) {
    e.preventDefault()
    const next: Override = { mode: mode ?? null }
    const errs: Partial<Record<NumberField, string>> = {}
    for (const f of NUMBER_FIELDS) {
      const r = parseField(f, texts[f], inherit)
      if (r.error) errs[f] = r.error
      else next[f] = r.value ?? null
    }
    setErrors(errs)
    if (Object.keys(errs).length) return
    if (!inherit && !next.mode) next.mode = 'observe'
    const effectiveNext = next.mode ?? (inherit ? orgDefault?.mode : undefined)
    const effectiveSaved = savedMode ?? (inherit ? orgDefault?.mode : undefined)
    if (needsTowConfirm(effectiveSaved, effectiveNext)) {
      setPending(next)
      return
    }
    void commit(next)
  }

  function switchToObserve() {
    setMode('observe')
    void commit({ ...saved, mode: 'observe' })
  }

  const modes: { value: Mode | null; title: string; body: string }[] = [
    { value: 'observe', title: 'Observe', body: 'Look, do not touch. Nodes report what they would tow. The safe default and the off switch.' },
    { value: 'tow', title: 'Tow', body: 'Nodes started with --allow-tow move leftovers to their impound lot. Releasable until crushed.' },
  ]
  if (inherit) {
    modes.unshift({ value: null, title: 'Inherit', body: `Use the org default (${orgDefault?.mode ?? 'observe'}).` })
  }

  const lotDays = parseField('lot_days', texts.lot_days, inherit).value ?? orgDefault?.lot_days

  return (
    <form className="policy" onSubmit={submit} noValidate aria-describedby={`${uid}-scope`}>
      <p id={`${uid}-scope`} className="sr-only">
        Policy for {scope}
      </p>

      {configuredTow && (
        <div className={`offswitch ${forceObserve ? 'offswitch-braked' : ''}`} role="status">
          <p>
            <strong>Tow is on for {scope}{savedMode === 'tow' ? '' : ' (inherited from the org default)'}.</strong>{' '}
            {forceObserve
              ? 'The org emergency brake is on, so every node is held to observe anyway.'
              : 'Nodes with --allow-tow are towing.'}
          </p>
          {canEdit && (
            <button type="button" className="btn btn-danger btn-big" onClick={switchToObserve} disabled={busy}>
              Switch to observe now
            </button>
          )}
        </div>
      )}

      <fieldset className="mode-switch" disabled={!canEdit || busy}>
        <legend>Mode</legend>
        <div className="mode-options">
          {modes.map((m) => {
            const id = `${uid}-mode-${m.value ?? 'inherit'}`
            return (
              <label key={id} htmlFor={id} className={`mode-option ${mode === m.value ? 'checked' : ''} opt-${m.value ?? 'inherit'}`}>
                <input
                  type="radio"
                  id={id}
                  name={`${uid}-mode`}
                  checked={mode === m.value}
                  onChange={() => setMode(m.value)}
                />
                <span className="mode-title">{m.title}</span>
                <span className="mode-body">{m.body}</span>
              </label>
            )
          })}
        </div>
      </fieldset>

      <fieldset className="thresholds" disabled={!canEdit || busy}>
        <legend>When does something get a ticket?</legend>
        {inherit && <p className="hint">Leave a field empty to inherit the org default.</p>}
        <div className="grid-fields">
          {NUMBER_FIELDS.map((f) => {
            const info = FIELD_INFO[f]
            const id = `${uid}-${f}`
            const err = errors[f]
            return (
              <div className="field" key={f}>
                <label htmlFor={id}>
                  {info.label} <span className="unit">({info.unit})</span>
                </label>
                <input
                  id={id}
                  inputMode="numeric"
                  autoComplete="off"
                  value={texts[f]}
                  placeholder={inherit && orgDefault ? `inherits ${orgDefault[f]}` : undefined}
                  aria-invalid={err ? true : undefined}
                  aria-describedby={`${id}-hint${err ? ` ${id}-err` : ''}`}
                  onChange={(e) => setTexts({ ...texts, [f]: e.target.value })}
                />
                <p className="hint" id={`${id}-hint`}>
                  {info.hint}
                </p>
                {err && (
                  <p className="field-error" id={`${id}-err`}>
                    {err}
                  </p>
                )}
              </div>
            )
          })}
        </div>
      </fieldset>

      <ErrorBox error={error} />
      {notice && (
        <p className="alert alert-ok" role="status">
          {notice}
        </p>
      )}

      {canEdit ? (
        <div className="form-actions">
          <button type="submit" className="btn btn-primary" disabled={busy}>
            {busy ? 'Saving...' : 'Save policy'}
          </button>
        </div>
      ) : (
        <p className="muted">You can view this policy. Owners and admins can change it.</p>
      )}

      {pending && (
        <ConfirmDialog
          title={`Turn on tow for ${scope}?`}
          confirmLabel="Yes, turn on tow"
          busy={busy}
          onCancel={() => setPending(undefined)}
          onConfirm={() => void commit(pending)}
        >
          <ul className="confirm-list">
            <li>
              Nodes running with <code>--allow-tow</code> will move idle worktrees, merged branches, temp folders and junk to their impound lot on
              their next run.
            </li>
            <li>
              Nothing is deleted at tow. Anything towed can be released with <code>niceday release</code> for {lotDays ?? 'the lot'} days, then it is
              crushed and the disk is freed.
            </li>
            <li>Nodes without --allow-tow keep observing; the console shows them as "not towing".</li>
            {forceObserve && <li>The org emergency brake is on: nodes stay in observe until it is released.</li>}
          </ul>
        </ConfirmDialog>
      )}
    </form>
  )
}
