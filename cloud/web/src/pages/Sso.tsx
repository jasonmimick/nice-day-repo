// SPDX-License-Identifier: Apache-2.0
// SSO, verified domains and SCIM (builder D's endpoints). Owner only.
import { useState, type FormEvent } from 'react'
import { api, type Schemas } from '../api'
import { useMe, useSession } from '../lib/session'
import { useQuery } from '../lib/useQuery'
import { ConfirmDialog } from '../components/Modal'
import { CopyButton, ErrorBox, Field, Loading, PageHeader, SecretOnce } from '../components/ui'

type Settings = Schemas['SsoSettings']

export function Sso() {
  const me = useMe()
  const org = me.org.slug
  const q = useQuery(() => api.get('/api/v1/orgs/{org}/sso', { path: { org } }), [org])
  return (
    <>
      <PageHeader title="SSO & SCIM" kicker="Who gets in, and how" />
      {me.org.plan !== 'enterprise' && (
        <p className="alert alert-warn">SAML, enforced SSO and SCIM are on the Enterprise plan. You can set them up now; they turn on with the plan.</p>
      )}
      <ErrorBox error={q.error} onRetry={q.reload} />
      {q.loading && !q.data ? (
        <Loading />
      ) : q.data ? (
        <>
          <Connection org={org} settings={q.data} onChange={q.setData} onReload={q.reload} />
          <Domains org={org} settings={q.data} onReload={q.reload} />
          <Enforce org={org} settings={q.data} onChange={q.setData} />
          <Scim org={org} settings={q.data} onReload={q.reload} />
        </>
      ) : null}
    </>
  )
}

function Connection({ org, settings, onChange, onReload }: { org: string; settings: Settings; onChange: (s: Settings) => void; onReload: () => void }) {
  const c = settings.connection
  const [kind, setKind] = useState<'oidc' | 'saml'>(c?.kind === 'saml' ? 'saml' : 'oidc')
  const [issuer, setIssuer] = useState(c?.oidc?.issuer ?? '')
  const [clientId, setClientId] = useState(c?.oidc?.client_id ?? '')
  const [clientSecret, setClientSecret] = useState('')
  const [metaUrl, setMetaUrl] = useState('')
  const [metaXml, setMetaXml] = useState('')
  const [jit, setJit] = useState<'' | 'viewer' | 'auditor'>(c?.jit_role === 'viewer' || c?.jit_role === 'auditor' ? c.jit_role : '')
  const [enabled, setEnabled] = useState(c?.enabled ?? false)
  const [groups, setGroups] = useState<{ group: string; role: 'admin' | 'viewer' | 'auditor' }[]>(() =>
    Object.entries(c?.group_roles ?? {}).map(([group, role]) => ({ group, role })),
  )
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const [notice, setNotice] = useState('')
  const [removing, setRemoving] = useState(false)

  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(undefined)
    setNotice('')
    try {
      const body: Schemas['SsoConnectionInput'] = { kind, enabled, jit_role: jit || null }
      if (kind === 'oidc') body.oidc = { issuer: issuer.trim(), client_id: clientId.trim(), ...(clientSecret ? { client_secret: clientSecret } : {}) }
      else if (metaXml.trim()) body.saml = { idp_metadata_xml: metaXml.trim() }
      else if (metaUrl.trim() || c?.kind !== 'saml') body.saml = { idp_metadata_url: metaUrl.trim() }
      // else: no new metadata; the server keeps the stored IdP settings (C-4).
      // The whole mapping is sent, so removing every row clears it (C-5).
      body.group_roles = Object.fromEntries(groups.filter((g) => g.group.trim()).map((g) => [g.group.trim(), g.role]))
      onChange(await api.put('/api/v1/orgs/{org}/sso', { path: { org }, body }))
      setClientSecret('')
      setNotice('Saved. Test it from a private window before you enforce it.')
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="card section" aria-labelledby="h-conn">
      <h2 id="h-conn">Identity provider</h2>
      {c ? (
        <p>
          <span className={`badge ${c.enabled ? 'status-active' : ''}`}>{c.enabled ? 'enabled' : 'disabled'}</span> {c.kind?.toUpperCase()} connection
        </p>
      ) : (
        <p className="muted">No connection yet. Members sign in with email links.</p>
      )}
      {c && (c.oidc?.redirect_uri || c.saml?.acs_url) && (
        <div className="sp-info">
          <p className="small muted">Give these to your IdP:</p>
          <dl className="kv">
            {c.oidc?.redirect_uri && <CopyRow label="Redirect URI" value={c.oidc.redirect_uri} />}
            {c.saml?.sp_entity_id && <CopyRow label="SP entity ID" value={c.saml.sp_entity_id} />}
            {c.saml?.acs_url && <CopyRow label="ACS URL" value={c.saml.acs_url} />}
            {c.saml?.metadata_url && <CopyRow label="SP metadata" value={c.saml.metadata_url} />}
          </dl>
        </div>
      )}
      <form onSubmit={submit}>
        <fieldset>
          <legend>Protocol</legend>
          <label className="check">
            <input type="radio" name="sso-kind" checked={kind === 'oidc'} onChange={() => setKind('oidc')} /> OpenID Connect
          </label>
          <label className="check">
            <input type="radio" name="sso-kind" checked={kind === 'saml'} onChange={() => setKind('saml')} /> SAML 2.0
          </label>
        </fieldset>
        {kind === 'oidc' ? (
          <>
            <Field id="oidc-issuer" label="Issuer URL">
              <input id="oidc-issuer" type="url" spellCheck={false} value={issuer} onChange={(e) => setIssuer(e.target.value)} placeholder="https://login.example.com" />
            </Field>
            <Field id="oidc-client" label="Client ID">
              <input id="oidc-client" spellCheck={false} autoComplete="off" value={clientId} onChange={(e) => setClientId(e.target.value)} />
            </Field>
            <Field id="oidc-secret" label="Client secret" hint={c ? 'Stored encrypted and never shown. Leave empty to keep the current one.' : 'Stored encrypted and never shown.'}>
              <input id="oidc-secret" type="password" autoComplete="off" value={clientSecret} onChange={(e) => setClientSecret(e.target.value)} aria-describedby="oidc-secret-hint" />
            </Field>
          </>
        ) : (
          <>
            <Field id="saml-url" label="IdP metadata URL">
              <input id="saml-url" type="url" spellCheck={false} value={metaUrl} onChange={(e) => setMetaUrl(e.target.value)} />
            </Field>
            <Field id="saml-xml" label="or paste IdP metadata XML">
              <textarea id="saml-xml" rows={4} spellCheck={false} value={metaXml} onChange={(e) => setMetaXml(e.target.value)} />
            </Field>
          </>
        )}
        <Field id="jit" label="New people who sign in through SSO" hint="Only emails in your verified domains. Others need an invite.">
          <select id="jit" value={jit} onChange={(e) => setJit(e.target.value as typeof jit)} aria-describedby="jit-hint">
            <option value="">Need an invite first</option>
            <option value="viewer">Join as viewer</option>
            <option value="auditor">Join as auditor</option>
          </select>
        </Field>
        <fieldset>
          <legend>IdP group to role</legend>
          {groups.map((g, i) => (
            <div className="group-row" key={i}>
              <label className="sr-only" htmlFor={`grp-${i}`}>
                Group name
              </label>
              <input id={`grp-${i}`} placeholder="Group name" value={g.group} onChange={(e) => setGroups(groups.map((x, j) => (j === i ? { ...x, group: e.target.value } : x)))} />
              <label className="sr-only" htmlFor={`grp-role-${i}`}>
                Role
              </label>
              <select id={`grp-role-${i}`} value={g.role} onChange={(e) => setGroups(groups.map((x, j) => (j === i ? { ...x, role: e.target.value as typeof g.role } : x)))}>
                <option value="viewer">viewer</option>
                <option value="auditor">auditor</option>
                <option value="admin">admin</option>
              </select>
              <button type="button" className="btn btn-small" onClick={() => setGroups(groups.filter((_, j) => j !== i))} aria-label={`Remove group ${g.group || i + 1}`}>
                Remove
              </button>
            </div>
          ))}
          <button type="button" className="btn btn-small" onClick={() => setGroups([...groups, { group: '', role: 'viewer' }])}>
            Add group mapping
          </button>
        </fieldset>
        <label className="check">
          <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} /> Enabled
        </label>
        <ErrorBox error={error} />
        {notice && (
          <p className="alert alert-ok" role="status">
            {notice}
          </p>
        )}
        <div className="form-actions">
          <button type="submit" className="btn btn-primary" disabled={busy}>
            {busy ? 'Saving...' : 'Save connection'}
          </button>
          {c && (
            <button type="button" className="btn btn-danger" onClick={() => setRemoving(true)}>
              Remove connection
            </button>
          )}
        </div>
      </form>
      {removing && (
        <ConfirmDialog
          title="Remove the SSO connection?"
          confirmLabel="Remove"
          danger
          onCancel={() => setRemoving(false)}
          onConfirm={async () => {
            try {
              await api.del('/api/v1/orgs/{org}/sso', { path: { org } })
              onReload()
            } catch (e) {
              setError(e)
            } finally {
              setRemoving(false)
            }
          }}
        >
          <p>Enforced SSO turns off, and members sign in with email links again.</p>
        </ConfirmDialog>
      )}
    </section>
  )
}

function CopyRow({ label, value }: { label: string; value: string }) {
  return (
    <div className="kv-row">
      <dt>{label}</dt>
      <dd className="copy-row">
        <code className="break">{value}</code> <CopyButton text={value} />
      </dd>
    </div>
  )
}

function Domains({ org, settings, onReload }: { org: string; settings: Settings; onReload: () => void }) {
  const [domain, setDomain] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const [result, setResult] = useState<Record<string, string>>({})
  async function add(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(undefined)
    try {
      await api.post('/api/v1/orgs/{org}/domains', { path: { org }, body: { domain: domain.trim().toLowerCase() } })
      setDomain('')
      onReload()
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <section className="card section" aria-labelledby="h-domains">
      <h2 id="h-domains">Verified domains</h2>
      <p className="muted small">People with these email domains are routed to your identity provider. Prove you own a domain with a DNS TXT record.</p>
      <ul className="rows">
        {(settings.domains ?? []).map((d) => (
          <li key={d.domain} className="row domain-row">
            <div className="row-main">
              <span className="row-title">
                {d.domain} <span className={`badge ${d.verified ? 'status-active' : 'status-stale'}`}>{d.verified ? 'verified' : 'not verified'}</span>
              </span>
              {!d.verified && (
                <dl className="kv small">
                  <CopyRow label="TXT name" value={d.txt_name} />
                  <CopyRow label="TXT value" value={d.txt_value} />
                </dl>
              )}
              {result[d.domain] && (
                <span className="small" role="status">
                  {result[d.domain]}
                </span>
              )}
            </div>
            {!d.verified && (
              <button
                type="button"
                className="btn btn-small"
                onClick={async () => {
                  setError(undefined)
                  try {
                    const r = await api.post('/api/v1/orgs/{org}/domains/{domain}/verify', { path: { org, domain: d.domain } })
                    setResult((x) => ({ ...x, [d.domain]: r.verified ? 'Verified.' : 'Record not found yet. DNS can take a while; try again soon.' }))
                    if (r.verified) onReload()
                  } catch (e) {
                    setError(e)
                  }
                }}
              >
                Check now
              </button>
            )}
          </li>
        ))}
      </ul>
      <form className="inline-form" onSubmit={add}>
        <Field id="new-domain" label="Add a domain">
          <input id="new-domain" placeholder="example.com" spellCheck={false} value={domain} onChange={(e) => setDomain(e.target.value)} />
        </Field>
        <button type="submit" className="btn" disabled={busy || !/^[a-z0-9.-]+\.[a-z]{2,}$/i.test(domain.trim())}>
          Add
        </button>
      </form>
      <ErrorBox error={error} />
    </section>
  )
}

function Enforce({ org, settings, onChange }: { org: string; settings: Settings; onChange: (s: Settings) => void }) {
  const { reload } = useSession()
  const [confirm, setConfirm] = useState<boolean>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const c = settings.connection
  const verified = (settings.domains ?? []).some((d) => d.verified)
  const ready = !!c?.enabled && verified
  const on = !!settings.sso_enforced
  async function set(v: boolean) {
    if (!c?.kind) return
    setBusy(true)
    setError(undefined)
    try {
      onChange(await api.put('/api/v1/orgs/{org}/sso', { path: { org }, body: { kind: c.kind as 'oidc' | 'saml', enabled: c.enabled, sso_enforced: v } }))
      reload()
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
      setConfirm(undefined)
    }
  }
  return (
    <section className="card section" aria-labelledby="h-enforce">
      <h2 id="h-enforce">Require SSO</h2>
      <p>
        {on ? 'On. ' : 'Off. '}
        When on, members can sign in only through your identity provider. Owners keep an emergency email link, and every use is audited.
      </p>
      {!ready && !on && <p className="muted small">Needs an enabled connection and at least one verified domain.</p>}
      <button type="button" className={on ? 'btn' : 'btn btn-primary'} disabled={busy || (!on && !ready)} onClick={() => setConfirm(!on)}>
        {on ? 'Stop requiring SSO' : 'Require SSO'}
      </button>
      <ErrorBox error={error} />
      {confirm !== undefined && (
        <ConfirmDialog
          title={confirm ? 'Require SSO for everyone?' : 'Stop requiring SSO?'}
          confirmLabel={confirm ? 'Require SSO' : 'Stop requiring'}
          busy={busy}
          onCancel={() => setConfirm(undefined)}
          onConfirm={() => void set(confirm)}
        >
          <p>{confirm ? 'Members signed in with email links are signed out at their next request and must use SSO.' : 'Members can use email links again.'}</p>
        </ConfirmDialog>
      )}
    </section>
  )
}

function Scim({ org, settings, onReload }: { org: string; settings: Settings; onReload: () => void }) {
  const [grace, setGrace] = useState('3600')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const [token, setToken] = useState<{ token: string; scim_base_url: string }>()
  return (
    <section className="card section" aria-labelledby="h-scim">
      <h2 id="h-scim">SCIM provisioning</h2>
      <p className="muted small">Your IdP creates, updates and removes members. Removing someone there signs them out here within one request.</p>
      <p>
        <span className={`badge ${settings.scim_enabled ? 'status-active' : ''}`}>{settings.scim_enabled ? 'token active' : 'no token'}</span>
      </p>
      {token ? (
        <SecretOnce
          label="SCIM token"
          value={token.token}
          onDone={() => {
            setToken(undefined)
            onReload()
          }}
        >
          <dl className="kv small">
            <CopyRow label="SCIM base URL" value={token.scim_base_url} />
          </dl>
        </SecretOnce>
      ) : (
        <div className="inline-form">
          {settings.scim_enabled && (
            <Field id="scim-grace" label="Keep the old token working for">
              <select id="scim-grace" value={grace} onChange={(e) => setGrace(e.target.value)}>
                <option value="0">No grace</option>
                <option value="3600">1 hour</option>
                <option value="86400">24 hours</option>
              </select>
            </Field>
          )}
          <button
            type="button"
            className="btn btn-primary"
            disabled={busy}
            onClick={async () => {
              setBusy(true)
              setError(undefined)
              try {
                setToken(await api.post('/api/v1/orgs/{org}/scim-tokens', { path: { org }, body: { grace_seconds: settings.scim_enabled ? Number(grace) : 0 } }))
              } catch (e) {
                setError(e)
              } finally {
                setBusy(false)
              }
            }}
          >
            {settings.scim_enabled ? 'Replace SCIM token' : 'Create SCIM token'}
          </button>
        </div>
      )}
      <ErrorBox error={error} />
    </section>
  )
}
