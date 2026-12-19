// SPDX-License-Identifier: Apache-2.0
// First run of a self-managed install (CLOUD.md: open ConsoleURL/setup and paste
// the setup token from the secret manager). The token goes in one request header
// and is dropped from state right after.
import { useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router-dom'
import { api, ApiError } from '../api'
import { useSession } from '../lib/session'
import { ErrorBox, Field, Logo } from '../components/ui'

export function Setup() {
  const { reload } = useSession()
  const nav = useNavigate()
  const [token, setToken] = useState('')
  const [orgName, setOrgName] = useState('')
  const [slug, setSlug] = useState('')
  const [email, setEmail] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(undefined)
    try {
      await api.post('/setup', {
        body: { org_name: orgName.trim(), org_slug: slug.trim(), admin_email: email.trim() },
        headers: { Authorization: `Bearer ${token.trim()}` },
      })
      setToken('')
      reload()
      nav('/', { replace: true })
    } catch (err) {
      setToken('')
      if (err instanceof ApiError && err.status === 409) setError(new Error('Setup is already done. Sign in instead.'))
      else if (err instanceof ApiError && err.status === 401) setError(new Error('That setup token was not accepted. Copy it again from your secret manager.'))
      else setError(err)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="auth">
      <form className="auth-card auth-panel" onSubmit={submit}>
        <p className="brand auth-brand">
          <Logo size={40} />
          <span className="brand-text">
            Nice Day <span className="brand-cloud">Cloud</span>
          </span>
        </p>
        <h1 tabIndex={-1} id="page-title">
          First-run setup
        </h1>
        <p className="muted">Paste the setup token from your secret manager (the stack output <code>SetupTokenSecret</code> links to it), then create the first org and owner.</p>
        <Field id="setup-token" label="Setup token">
          <input id="setup-token" type="password" autoComplete="off" spellCheck={false} required value={token} onChange={(e) => setToken(e.target.value)} />
        </Field>
        <Field id="setup-org" label="Org name">
          <input id="setup-org" required value={orgName} onChange={(e) => setOrgName(e.target.value)} />
        </Field>
        <Field id="setup-slug" label="Org id" hint="Lowercase letters, digits and dashes.">
          <input id="setup-slug" required pattern="[a-z0-9][a-z0-9\-]{0,62}" value={slug} onChange={(e) => setSlug(e.target.value)} aria-describedby="setup-slug-hint" />
        </Field>
        <Field id="setup-email" label="Owner email">
          <input id="setup-email" type="email" autoComplete="email" required value={email} onChange={(e) => setEmail(e.target.value)} />
        </Field>
        <ErrorBox error={error} />
        <button type="submit" className="btn btn-primary btn-block" disabled={busy}>
          {busy ? 'Setting up...' : 'Create org'}
        </button>
      </form>
    </div>
  )
}
