// SPDX-License-Identifier: Apache-2.0
import { useState, type FormEvent } from 'react'
import { api, type Schemas } from '../api'
import { useMe } from '../lib/session'
import { can } from '../lib/rbac'
import { useQuery } from '../lib/useQuery'
import { ago, count, dateTime } from '../lib/format'
import { ConfirmDialog, Modal } from '../components/Modal'
import { CopyButton, Empty, ErrorBox, Field, Loading, PageHeader } from '../components/ui'

type Filters = { action: string; fleet: string; actor_type: string; from: string; to: string }
const EMPTY: Filters = { action: '', fleet: '', actor_type: '', from: '', to: '' }

function toQuery(f: Filters) {
  return {
    action: f.action || undefined,
    fleet: f.fleet || undefined,
    actor_type: f.actor_type || undefined,
    from: f.from ? new Date(f.from + 'T00:00:00').toISOString() : undefined,
    to: f.to ? new Date(f.to + 'T23:59:59.999').toISOString() : undefined,
  }
}

export function Audit() {
  const me = useMe()
  const org = me.org.slug
  const [draft, setDraft] = useState<Filters>(EMPTY)
  const [filters, setFilters] = useState<Filters>(EMPTY)
  const [more, setMore] = useState<Schemas['AuditEvent'][]>([])
  const [cursor, setCursor] = useState<string>()
  const [open, setOpen] = useState<number>()
  const fleets = useQuery(() => api.get('/api/v1/orgs/{org}/fleets', { path: { org }, query: { limit: 200 } }), [org])
  const q = useQuery(async () => {
    const r = await api.get('/api/v1/orgs/{org}/audit', { path: { org }, query: { ...toQuery(filters), limit: 50 } })
    setMore([])
    setCursor(r.next_cursor)
    return r
  }, [org, filters])
  const [moreError, setMoreError] = useState<unknown>()

  async function loadMore() {
    if (!cursor) return
    try {
      const r = await api.get('/api/v1/orgs/{org}/audit', { path: { org }, query: { ...toQuery(filters), limit: 50, cursor } })
      setMore((m) => [...m, ...r.items])
      setCursor(r.next_cursor)
    } catch (e) {
      setMoreError(e)
    }
  }

  function apply(e: FormEvent) {
    e.preventDefault()
    setFilters(draft)
  }

  const csvUrl = api.url('/api/v1/orgs/{org}/audit', { org }, { ...toQuery(filters), format: 'csv' })
  const items = [...(q.data?.items ?? []), ...more]

  return (
    <>
      <PageHeader title="Audit log" kicker="Every tow, crush and change, hash-chained">
        <a className="btn" href={csvUrl} download="niceday-audit.csv">
          Export CSV
        </a>
      </PageHeader>
      <Verify />

      <form className="filters card" onSubmit={apply} aria-label="Filter audit events">
        <div className="field inline">
          <label htmlFor="au-action">Action</label>
          <input id="au-action" list="au-actions" placeholder="e.g. policy.update" value={draft.action} onChange={(e) => setDraft({ ...draft, action: e.target.value })} />
          <datalist id="au-actions">
            {['node.tow', 'node.crush', 'policy.update', 'org.force_observe', 'node.enroll', 'node.rotate', 'node.revoke', 'api_key.create', 'member.role', 'sso.update', 'login.success', 'login.failure'].map((a) => (
              <option key={a} value={a} />
            ))}
          </datalist>
        </div>
        <div className="field inline">
          <label htmlFor="au-fleet">Fleet</label>
          <select id="au-fleet" value={draft.fleet} onChange={(e) => setDraft({ ...draft, fleet: e.target.value })}>
            <option value="">Any</option>
            {fleets.data?.items.map((f) => (
              <option key={f.slug} value={f.slug}>
                {f.name}
              </option>
            ))}
          </select>
        </div>
        <div className="field inline">
          <label htmlFor="au-actor">Actor</label>
          <select id="au-actor" value={draft.actor_type} onChange={(e) => setDraft({ ...draft, actor_type: e.target.value })}>
            <option value="">Any</option>
            <option value="user">User</option>
            <option value="api_key">API key</option>
            <option value="node">Node</option>
            <option value="scim">SCIM</option>
            <option value="system">System</option>
            <option value="staff">Staff</option>
          </select>
        </div>
        <div className="field inline">
          <label htmlFor="au-from">From</label>
          <input id="au-from" type="date" value={draft.from} onChange={(e) => setDraft({ ...draft, from: e.target.value })} />
        </div>
        <div className="field inline">
          <label htmlFor="au-to">To</label>
          <input id="au-to" type="date" value={draft.to} onChange={(e) => setDraft({ ...draft, to: e.target.value })} />
        </div>
        <div className="filter-actions">
          <button type="submit" className="btn btn-primary">
            Apply
          </button>
          <button
            type="button"
            className="btn"
            onClick={() => {
              setDraft(EMPTY)
              setFilters(EMPTY)
            }}
          >
            Clear
          </button>
        </div>
      </form>

      <ErrorBox error={q.error} onRetry={q.reload} />
      {q.loading && !q.data ? (
        <Loading />
      ) : items.length ? (
        <ol className="rows card audit-list">
          {items.map((ev) => (
            <li key={ev.id} className="row audit-row">
              <button type="button" className="row-main row-button" aria-expanded={open === ev.seq} onClick={() => setOpen(open === ev.seq ? undefined : ev.seq)}>
                <span className="row-title">
                  <code>{ev.action}</code> {ev.target?.id && <span className="muted small">{ev.target.type} {ev.target.id}</span>}
                </span>
                <span className="small muted">
                  #{ev.seq} · {ev.actor.label} ({ev.actor.type}) {ev.fleet ? `· ${ev.fleet}` : ''} · <time dateTime={ev.time}>{dateTime(ev.time)}</time>
                </span>
              </button>
              {open === ev.seq && (
                <div className="audit-detail">
                  <dl className="kv">
                    <dt>Hash</dt>
                    <dd className="mono break">{ev.hash}</dd>
                    <dt>Previous</dt>
                    <dd className="mono break">{ev.prev_hash}</dd>
                    {ev.ip && (
                      <>
                        <dt>IP</dt>
                        <dd className="mono">{ev.ip}</dd>
                      </>
                    )}
                    {ev.user_agent && (
                      <>
                        <dt>User agent</dt>
                        <dd className="break">{ev.user_agent}</dd>
                      </>
                    )}
                  </dl>
                  {ev.data && Object.keys(ev.data).length > 0 && <pre className="code">{JSON.stringify(ev.data, null, 2)}</pre>}
                </div>
              )}
            </li>
          ))}
        </ol>
      ) : (
        <Empty title="No events match">Try a wider date range or fewer filters.</Empty>
      )}
      <ErrorBox error={moreError} />
      {cursor && (
        <button type="button" className="btn btn-block" onClick={() => void loadMore()}>
          Load older events
        </button>
      )}

      <Sinks />
    </>
  )
}

function Verify() {
  const me = useMe()
  const [busy, setBusy] = useState(false)
  const [res, setRes] = useState<{ ok: boolean; from_seq: number; to_seq: number; head_hash: string; first_bad_seq?: number }>()
  const [error, setError] = useState<unknown>()
  return (
    <section className="card section verify" aria-labelledby="h-verify">
      <div>
        <h2 id="h-verify">Chain check</h2>
        <p className="muted small">Each event carries the hash of the one before it. A check recomputes the chain and finds the first broken link, if any.</p>
      </div>
      <button
        type="button"
        className="btn"
        disabled={busy}
        onClick={async () => {
          setBusy(true)
          setError(undefined)
          try {
            setRes(await api.get('/api/v1/orgs/{org}/audit/verify', { path: { org: me.org.slug } }))
          } catch (e) {
            setError(e)
          } finally {
            setBusy(false)
          }
        }}
      >
        {busy ? 'Checking...' : 'Verify chain'}
      </button>
      <ErrorBox error={error} />
      {res && (
        <div className={`alert ${res.ok ? 'alert-ok' : 'alert-error'}`} role="status">
          {res.ok ? (
            <p>
              <strong>Chain intact</strong> from #{res.from_seq} to #{res.to_seq}.
            </p>
          ) : (
            <p>
              <strong>Chain broken</strong> at #{res.first_bad_seq}. Contact support with this result.
            </p>
          )}
          <p className="small mono break">
            head {res.head_hash} <CopyButton text={res.head_hash} label="Copy hash" />
          </p>
        </div>
      )}
    </section>
  )
}

const SINK_FIELDS: Record<string, { key: string; label: string; hint?: string }[]> = {
  s3: [
    { key: 'bucket', label: 'Bucket' },
    { key: 'prefix', label: 'Prefix' },
    { key: 'region', label: 'Region' },
    { key: 'role_arn', label: 'Role ARN', hint: 'We return an external ID for the role trust policy.' },
  ],
  gcs: [
    { key: 'bucket', label: 'Bucket' },
    { key: 'prefix', label: 'Prefix' },
  ],
  azblob: [
    { key: 'account', label: 'Storage account' },
    { key: 'container', label: 'Container' },
    { key: 'prefix', label: 'Prefix' },
  ],
  webhook: [{ key: 'url', label: 'HTTPS URL' }],
}

function Sinks() {
  const me = useMe()
  const org = me.org.slug
  const q = useQuery(() => api.get('/api/v1/orgs/{org}/audit-sinks', { path: { org } }), [org])
  const canEdit = can(me.role, 'sinks.edit')
  const [adding, setAdding] = useState(false)
  const [del, setDel] = useState<Schemas['AuditSink']>()
  const [test, setTest] = useState<Record<string, string>>({})
  const [error, setError] = useState<unknown>()

  return (
    <section className="card section" aria-labelledby="h-sinks">
      <div className="section-head">
        <h2 id="h-sinks">Export</h2>
        {canEdit && (
          <button type="button" className="btn btn-small" onClick={() => setAdding(true)}>
            Add destination
          </button>
        )}
      </div>
      <p className="muted small">Copies of the log in your own bucket or SIEM, written every 5 minutes.</p>
      <ErrorBox error={q.error ?? error} onRetry={q.reload} />
      {q.loading && !q.data ? (
        <Loading />
      ) : q.data?.items?.length ? (
        <ul className="rows">
          {q.data.items.map((s) => (
            <li key={s.id} className="row sink-row">
              <div className="row-main">
                <span className="row-title">
                  {s.kind.toUpperCase()} {String((s.config as Record<string, unknown>).bucket ?? (s.config as Record<string, unknown>).url ?? (s.config as Record<string, unknown>).container ?? '')}
                </span>
                <span className="small">
                  {!s.enabled ? (
                    <span className="badge">disabled</span>
                  ) : s.verified === false ? (
                    <span className="badge status-stale">waiting for verification</span>
                  ) : s.last_error ? (
                    <span className="badge status-revoked">failing</span>
                  ) : (
                    <span className="badge status-active">exporting</span>
                  )}{' '}
                  through #{count(s.exported_seq ?? 0)} · last success {ago(s.last_success_at)}
                </span>
                {s.last_error && <span className="small field-error break">{s.last_error}</span>}
                {s.verify_token && s.verified === false && (
                  <span className="small">
                    Write <code className="break">{s.verify_token}</code> to <code>niceday-verify.txt</code> under the prefix.
                  </span>
                )}
                {s.external_id && (
                  <span className="small">
                    External ID <code>{s.external_id}</code>
                  </span>
                )}
                {test[s.id] && (
                  <span className="small" role="status">
                    {test[s.id]}
                  </span>
                )}
              </div>
              {canEdit && (
                <div className="row-actions">
                  <button
                    type="button"
                    className="btn btn-small"
                    onClick={async () => {
                      setError(undefined)
                      try {
                        const r = await api.post('/api/v1/orgs/{org}/audit-sinks/{sink}/test', { path: { org, sink: s.id } })
                        setTest((t) => ({ ...t, [s.id]: r.ok ? 'Test write worked.' : `Test failed: ${r.error ?? 'unknown error'}` }))
                      } catch (e) {
                        setError(e)
                      }
                    }}
                  >
                    Test
                  </button>
                  <button type="button" className="btn btn-small btn-danger" onClick={() => setDel(s)}>
                    Remove
                  </button>
                </div>
              )}
            </li>
          ))}
        </ul>
      ) : (
        <Empty title="No export destinations">The log is still kept here and in our locked copy.</Empty>
      )}
      {adding && <AddSink org={org} onClose={() => setAdding(false)} onAdded={() => (setAdding(false), q.reload())} />}
      {del && (
        <ConfirmDialog
          title="Remove this destination?"
          confirmLabel="Remove"
          danger
          onCancel={() => setDel(undefined)}
          onConfirm={async () => {
            try {
              await api.del('/api/v1/orgs/{org}/audit-sinks/{sink}', { path: { org, sink: del.id } })
              setDel(undefined)
              q.reload()
            } catch (e) {
              setError(e)
              setDel(undefined)
            }
          }}
        >
          <p>Files already written stay in your bucket. New events stop going there.</p>
        </ConfirmDialog>
      )}
    </section>
  )
}

function AddSink({ org, onClose, onAdded }: { org: string; onClose: () => void; onAdded: () => void }) {
  const [kind, setKind] = useState<'s3' | 'gcs' | 'azblob' | 'webhook'>('s3')
  const [config, setConfig] = useState<Record<string, string>>({})
  const [format, setFormat] = useState('json')
  const [secret, setSecret] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  async function submit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(undefined)
    try {
      const cfg: Record<string, string> = {}
      for (const f of SINK_FIELDS[kind] ?? []) if (config[f.key]) cfg[f.key] = config[f.key]!.trim()
      if (kind === 'webhook') cfg.format = format
      await api.post('/api/v1/orgs/{org}/audit-sinks', { path: { org }, body: { kind, config: cfg, ...(kind === 'webhook' && secret ? { secret } : {}) } })
      setSecret('')
      onAdded()
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
    }
  }
  return (
    <Modal title="Add export destination" onClose={onClose}>
      <form onSubmit={submit}>
        <Field id="sink-kind" label="Where">
          <select id="sink-kind" data-autofocus value={kind} onChange={(e) => setKind(e.target.value as typeof kind)}>
            <option value="s3">Amazon S3</option>
            <option value="gcs">Google Cloud Storage</option>
            <option value="azblob">Azure Blob Storage</option>
            <option value="webhook">SIEM webhook (Splunk HEC, Datadog, JSON)</option>
          </select>
        </Field>
        {(SINK_FIELDS[kind] ?? []).map((f) => (
          <Field key={kind + f.key} id={`sink-${f.key}`} label={f.label} hint={f.hint}>
            <input
              id={`sink-${f.key}`}
              type={f.key === 'url' ? 'url' : 'text'}
              autoComplete="off"
              spellCheck={false}
              value={config[f.key] ?? ''}
              onChange={(e) => setConfig({ ...config, [f.key]: e.target.value })}
            />
          </Field>
        ))}
        {kind === 'webhook' && (
          <>
            <Field id="sink-format" label="Format">
              <select id="sink-format" value={format} onChange={(e) => setFormat(e.target.value)}>
                <option value="json">JSON</option>
                <option value="splunk_hec">Splunk HEC</option>
                <option value="datadog">Datadog</option>
              </select>
            </Field>
            <Field id="sink-secret" label="HMAC secret or HEC token" hint="Stored encrypted. Never shown again.">
              <input id="sink-secret" type="password" autoComplete="off" value={secret} onChange={(e) => setSecret(e.target.value)} />
            </Field>
          </>
        )}
        <ErrorBox error={error} />
        <div className="modal-actions">
          <button type="button" className="btn" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className="btn btn-primary" disabled={busy}>
            {busy ? 'Adding...' : 'Add'}
          </button>
        </div>
      </form>
    </Modal>
  )
}
