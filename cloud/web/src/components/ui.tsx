// SPDX-License-Identifier: Apache-2.0
import { cloneElement, isValidElement, useEffect, useId, useRef, useState, type ReactElement, type ReactNode } from 'react'
import { ApiError } from '../api'

export function Logo({ size = 30 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 120 120" aria-hidden="true" focusable="false">
      <g fill="none" stroke="currentColor" strokeWidth="9" strokeLinecap="round">
        <path d="M60 8v20" />
        <circle cx="60" cy="36" r="8" />
        <path d="M60 46v14M22 66a38 38 0 0 0 76 0l-10 8" />
      </g>
      <g fill="currentColor">
        <circle cx="44" cy="64" r="5" />
        <circle cx="76" cy="64" r="5" />
      </g>
    </svg>
  )
}

export function PageHeader({ title, kicker, children }: { title: string; kicker?: string; children?: ReactNode }) {
  return (
    <header className="page-head">
      <div>
        {kicker && <p className="kicker">{kicker}</p>}
        <h1 tabIndex={-1} id="page-title">
          {title}
        </h1>
      </div>
      {children && <div className="page-actions">{children}</div>}
    </header>
  )
}

export function Loading({ label = 'Loading' }: { label?: string }) {
  return (
    <p className="loading" role="status" aria-live="polite">
      <span className="spinner" aria-hidden="true" /> {label}...
    </p>
  )
}

export function errorText(e: unknown): string {
  if (e instanceof ApiError) {
    switch (e.status) {
      case 403:
        return 'Your role cannot do that. Ask an owner or admin.'
      case 404:
        return 'Not found. It may have been deleted, or it belongs to another org.'
      case 402:
        return e.message || 'Your plan node limit is reached. Upgrade on the billing page.'
      case 429:
        return 'Too many requests. Wait a moment and try again.'
      default:
        return e.message || e.code
    }
  }
  if (e instanceof Error) return e.message
  return 'Something went wrong.'
}

export function ErrorBox({ error, onRetry }: { error: unknown; onRetry?: () => void }) {
  if (!error) return null
  const rid = error instanceof ApiError ? error.requestId : undefined
  return (
    <div className="alert alert-error" role="alert">
      <p>
        <strong>Flat tire.</strong> {errorText(error)}
      </p>
      {rid && (
        <p className="muted small">
          Request id <code>{rid}</code>
        </p>
      )}
      {onRetry && (
        <button type="button" className="btn btn-small" onClick={onRetry}>
          Try again
        </button>
      )}
    </div>
  )
}

export function Empty({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="empty">
      <p className="empty-title">{title}</p>
      {children && <div className="muted">{children}</div>}
    </div>
  )
}

export function ModeBadge({ mode, label }: { mode: string | undefined; label?: string }) {
  const m = mode ?? 'unknown'
  return (
    <span className={`badge mode-${m}`}>
      {label && <span className="badge-label">{label}</span>}
      {m === 'tow' ? 'tow' : m === 'observe' ? 'observe' : 'no report'}
    </span>
  )
}

const STATUS_TEXT: Record<string, string> = {
  active: 'active',
  stale: 'stale',
  never_reported: 'never reported',
  revoked: 'revoked',
  token_expired: 'token expired',
}

export function StatusBadge({ status }: { status: string }) {
  return <span className={`badge status-${status}`}>{STATUS_TEXT[status] ?? status}</span>
}

/**
 * Policy mode and reported mode side by side (invariant I3): the console never
 * claims a node tows when it reports observe.
 */
export function ModePair({ policy, reported }: { policy?: string; reported?: string }) {
  const mismatch = policy === 'tow' && reported !== 'tow'
  return (
    <span className="mode-pair">
      <ModeBadge mode={policy} label="policy" />
      <ModeBadge mode={reported} label="node" />
      {mismatch && (
        <span className="mismatch" title="Policy says tow, but the node reports observe. It needs --allow-tow, or has not picked up the policy yet.">
          not towing
        </span>
      )}
    </span>
  )
}

export function CopyButton({ text, label = 'Copy' }: { text: string; label?: string }) {
  const [state, setState] = useState<'idle' | 'ok' | 'fail'>('idle')
  useEffect(() => {
    if (state === 'idle') return
    const t = setTimeout(() => setState('idle'), 2000)
    return () => clearTimeout(t)
  }, [state])
  return (
    <button
      type="button"
      className="btn btn-small"
      onClick={() => {
        navigator.clipboard?.writeText(text).then(
          () => setState('ok'),
          () => setState('fail'),
        )
      }}
    >
      <span aria-live="polite">{state === 'ok' ? 'Copied' : state === 'fail' ? 'Copy failed: select and copy' : label}</span>
    </button>
  )
}

/**
 * A secret shown exactly once. It lives only in this component's props; nothing
 * stores it. Unmounting (navigating away, Done) forgets it.
 */
export function SecretOnce({ label, value, onDone, children }: { label: string; value: string; onDone: () => void; children?: ReactNode }) {
  const id = useId()
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    ref.current?.focus()
  }, [])
  return (
    <div className="ticket secret" ref={ref} tabIndex={-1} role="region" aria-labelledby={id}>
      <h2 id={id}>{label}</h2>
      <p className="ticket-warn">
        <strong>Shown once.</strong> Copy it now. We keep only a hash, so nobody (us included) can show it again.
      </p>
      <div className="secret-row">
        <code className="secret-value" aria-label={label}>
          {value}
        </code>
        <CopyButton text={value} />
      </div>
      {children}
      <button type="button" className="btn btn-primary" onClick={onDone}>
        I saved it, done
      </button>
    </div>
  )
}

export function Field({ label, hint, children, id }: { label: string; hint?: ReactNode; children: ReactNode; id: string }) {
  // Tie the hint to the control for screen readers unless the caller already did.
  let control = children
  if (hint && isValidElement(children)) {
    const el = children as ReactElement<{ 'aria-describedby'?: string }>
    if (!el.props['aria-describedby']) control = cloneElement(el, { 'aria-describedby': id + '-hint' })
  }
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      {control}
      {hint && (
        <p className="hint" id={id + '-hint'}>
          {hint}
        </p>
      )}
    </div>
  )
}

export function Stat({ label, value, note }: { label: string; value: ReactNode; note?: ReactNode }) {
  return (
    <div className="stat">
      <p className="stat-label">{label}</p>
      <p className="stat-value">{value}</p>
      {note && <p className="stat-note">{note}</p>}
    </div>
  )
}
