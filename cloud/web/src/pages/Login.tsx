// SPDX-License-Identifier: Apache-2.0
import { useState, type FormEvent } from 'react'
import { Link, Navigate } from 'react-router-dom'
import { api, isSafeRedirect } from '../api'
import { useSession } from '../lib/session'
import { ErrorBox, Field, Logo } from '../components/ui'

const SLUG = /^[a-z0-9][a-z0-9-]{0,62}$/

export function Login() {
  const { status } = useSession()
  const [tab, setTab] = useState<'signin' | 'signup'>('signin')
  if (status === 'signed_in') return <Navigate to="/" replace />
  return (
    <div className="auth">
      <div className="auth-card">
        <p className="brand auth-brand">
          <Logo size={40} />
          <span className="brand-text">
            Nice Day <span className="brand-cloud">Cloud</span>
          </span>
        </p>
        <div className="ticket auth-ticket" aria-hidden="true">
          <p className="ticket-h">Notice of no session</p>
          <dl>
            <dt>Vehicle</dt>
            <dd>this browser</dd>
            <dt>Violation</dt>
            <dd>not signed in</dd>
            <dt>Fine</dt>
            <dd>none. Sign in below.</dd>
          </dl>
        </div>
        <div className="tabs" role="tablist" aria-label="Sign in or create an org">
          <button type="button" role="tab" id="tab-signin" aria-selected={tab === 'signin'} aria-controls="panel-signin" onClick={() => setTab('signin')}>
            Sign in
          </button>
          <button type="button" role="tab" id="tab-signup" aria-selected={tab === 'signup'} aria-controls="panel-signup" onClick={() => setTab('signup')}>
            New org
          </button>
        </div>
        {tab === 'signin' ? <SignIn /> : <SignUp />}
        <p className="small muted auth-foot">
          Self-managed install, first run? <Link to="/setup">Run setup</Link>.
        </p>
      </div>
    </div>
  )
}

function SignIn() {
  const [email, setEmail] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const [sent, setSent] = useState(false)

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(undefined)
    try {
      const r = await api.post('/auth/login', { body: { email: email.trim() } })
      if (r.next === 'redirect') {
        if (r.redirect_url && isSafeRedirect(r.redirect_url, window.location.origin)) {
          window.location.assign(r.redirect_url)
          return
        }
        throw new Error('The sign-in server sent an unexpected redirect. Ask your admin.')
      }
      setSent(true)
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }

  if (sent) {
    return (
      <div id="panel-signin" role="tabpanel" aria-labelledby="tab-signin" className="auth-panel">
        <h1 tabIndex={-1} id="page-title">
          Check your email
        </h1>
        <p role="status">
          If <strong>{email}</strong> has an account, a sign-in link is on its way. It works once and expires soon.
        </p>
        <button type="button" className="btn" onClick={() => setSent(false)}>
          Use a different email
        </button>
      </div>
    )
  }

  return (
    <form id="panel-signin" role="tabpanel" aria-labelledby="tab-signin" className="auth-panel" onSubmit={submit}>
      <h1 tabIndex={-1} id="page-title">
        Sign in
      </h1>
      <Field id="login-email" label="Work email" hint="If your company uses SSO (Okta, Entra ID, Google), we send you there. Otherwise we email you a link.">
        <input
          id="login-email"
          type="email"
          autoComplete="email"
          required
          value={email}
          onChange={(e) => setEmail(e.target.value)}
          aria-describedby="login-email-hint"
        />
      </Field>
      <ErrorBox error={error} />
      <button type="submit" className="btn btn-primary btn-block" disabled={busy || !email.includes('@')}>
        {busy ? 'Working...' : 'Continue'}
      </button>
    </form>
  )
}

function SignUp() {
  const [email, setEmail] = useState('')
  const [name, setName] = useState('')
  const [slug, setSlug] = useState('')
  const [slugTouched, setSlugTouched] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const [sent, setSent] = useState(false)
  const autoSlug = name
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 63)
  const effSlug = slugTouched ? slug : autoSlug
  const slugOk = SLUG.test(effSlug)

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(undefined)
    try {
      await api.post('/auth/signup', { body: { email: email.trim(), org_name: name.trim(), org_slug: effSlug } })
      setSent(true)
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }

  if (sent) {
    return (
      <div id="panel-signup" role="tabpanel" aria-labelledby="tab-signup" className="auth-panel">
        <h1 tabIndex={-1} id="page-title">
          Check your email
        </h1>
        <p role="status">Follow the link we sent to {email} to create {name}. If the org name is taken, we tell you there.</p>
      </div>
    )
  }

  return (
    <form id="panel-signup" role="tabpanel" aria-labelledby="tab-signup" className="auth-panel" onSubmit={submit}>
      <h1 tabIndex={-1} id="page-title">
        Create an org
      </h1>
      <p className="muted small">Free for up to 10 nodes. No card.</p>
      <Field id="su-email" label="Work email">
        <input id="su-email" type="email" autoComplete="email" required value={email} onChange={(e) => setEmail(e.target.value)} />
      </Field>
      <Field id="su-name" label="Org name">
        <input id="su-name" autoComplete="organization" required value={name} onChange={(e) => setName(e.target.value)} />
      </Field>
      <Field id="su-slug" label="Org id" hint="Lowercase letters, digits and dashes. Shows up in URLs.">
        <input
          id="su-slug"
          required
          value={effSlug}
          aria-invalid={effSlug !== '' && !slugOk ? true : undefined}
          aria-describedby="su-slug-hint"
          onChange={(e) => {
            setSlugTouched(true)
            setSlug(e.target.value)
          }}
        />
      </Field>
      <ErrorBox error={error} />
      <button type="submit" className="btn btn-primary btn-block" disabled={busy || !slugOk || !email.includes('@') || !name.trim()}>
        {busy ? 'Working...' : 'Email me a link'}
      </button>
    </form>
  )
}
