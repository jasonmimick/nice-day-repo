// SPDX-License-Identifier: Apache-2.0
import { useState, type FormEvent } from 'react'
import { Link, useParams } from 'react-router-dom'
import { api, type Schemas } from '../api'
import { useMe } from '../lib/session'
import { EnrollResult } from '../components/EnrollResult'
import { ErrorBox, Field, PageHeader } from '../components/ui'

const NODE_NAME = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/

export function Enroll() {
  const me = useMe()
  const org = me.org.slug
  const { fleet = '' } = useParams()
  const [name, setName] = useState('')
  const [expires, setExpires] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const [result, setResult] = useState<Schemas['NodeWithToken']>()

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(undefined)
    try {
      const body: Schemas['NodeCreate'] = { name: name.trim() }
      if (expires) body.expires_in_seconds = Number(expires)
      setResult(await api.post('/api/v1/orgs/{org}/fleets/{fleet}/nodes', { path: { org, fleet }, body }))
      setName('')
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }

  const valid = NODE_NAME.test(name.trim())
  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumb">
        <Link to="/fleets">Fleets</Link> <span aria-hidden="true">/</span> <Link to={`/fleets/${fleet}`}>{fleet}</Link> <span aria-hidden="true">/</span>{' '}
        <span aria-current="page">Enroll</span>
      </nav>
      <PageHeader title="Enroll a node" kicker={`Fleet ${fleet}`} />
      {result ? (
        <EnrollResult node={result} onDone={() => setResult(undefined)} />
      ) : (
        <form className="card narrow" onSubmit={submit}>
          <p className="muted">
            One node is one machine running <code>niceday node</code>. You get a token (shown once) and a command to paste on it.
          </p>
          <Field id="node-name" label="Node name" hint="Unique in this fleet, e.g. build-07 or alex-laptop. CI runners: reuse one name per runner slot.">
            <input
              id="node-name"
              required
              autoComplete="off"
              spellCheck={false}
              value={name}
              aria-invalid={name && !valid ? true : undefined}
              aria-describedby="node-name-hint"
              onChange={(e) => setName(e.target.value)}
            />
          </Field>
          <Field id="node-exp" label="Token expires">
            <select id="node-exp" value={expires} onChange={(e) => setExpires(e.target.value)}>
              <option value="">Never (rotate or revoke any time)</option>
              <option value="86400">In 1 day</option>
              <option value="604800">In 7 days (ephemeral runners)</option>
              <option value="2592000">In 30 days</option>
              <option value="31536000">In 1 year</option>
            </select>
          </Field>
          <ErrorBox error={error} />
          <button type="submit" className="btn btn-primary btn-block" disabled={busy || !valid}>
            {busy ? 'Enrolling...' : 'Enroll and show token'}
          </button>
          <p className="small muted">
            Enrolling a fleet of CI runners? Create an <Link to="/api-keys">API key</Link> with the <code>enroller</code> role and call the API from your runner
            bootstrap.
          </p>
        </form>
      )}
    </>
  )
}
