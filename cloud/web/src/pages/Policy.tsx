// SPDX-License-Identifier: Apache-2.0
import { useState } from 'react'
import { Link, useParams } from 'react-router-dom'
import { api } from '../api'
import { useMe, useSession } from '../lib/session'
import { can } from '../lib/rbac'
import { useQuery } from '../lib/useQuery'
import { PolicyEditor } from '../components/PolicyEditor'
import { ConfirmDialog } from '../components/Modal'
import { ErrorBox, Loading, ModeBadge, PageHeader } from '../components/ui'
import { NUMBER_FIELDS, FIELD_INFO, type Policy } from '../lib/policy'

export function OrgPolicy() {
  const me = useMe()
  const org = me.org.slug
  const q = useQuery(() => api.get('/api/v1/orgs/{org}/policy', { path: { org } }), [org])
  const canEdit = can(me.role, 'policy.edit')
  return (
    <>
      <PageHeader title="Policy" kicker="Org default, used by every fleet without its own" />
      <EmergencyBrake />
      <p className="muted">
        Policy is six settings and nothing else. It never names paths or patterns, and the cloud never tells a node to tow something: each node decides
        locally, and only tows if it was started with <code>--allow-tow</code>.
      </p>
      <ErrorBox error={q.error} onRetry={q.reload} />
      {q.loading && !q.data ? (
        <Loading />
      ) : q.data ? (
        <div className="card">
          <PolicyEditor
            kind="org"
            scope="the org default"
            saved={q.data}
            forceObserve={me.org.force_observe}
            canEdit={canEdit}
            onSave={async (next) => {
              const p = await api.put('/api/v1/orgs/{org}/policy', { path: { org }, body: next as Policy })
              q.setData(p)
            }}
          />
        </div>
      ) : null}
    </>
  )
}

/** The org kill switch (force_observe): lowers every node to observe, never raises. */
function EmergencyBrake() {
  const me = useMe()
  const { reload } = useSession()
  const [confirm, setConfirm] = useState<boolean>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const on = me.org.force_observe
  const canEdit = can(me.role, 'policy.edit')

  async function set(v: boolean) {
    setBusy(true)
    setError(undefined)
    try {
      await api.patch('/api/v1/orgs/{org}', { path: { org: me.org.slug }, body: { force_observe: v } })
      setConfirm(undefined)
      reload()
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className={`brake card ${on ? 'brake-on' : ''}`} aria-labelledby="h-brake">
      <div>
        <h2 id="h-brake">Emergency brake</h2>
        <p>
          {on
            ? 'On. Every fleet is held to observe, whatever its policy says. Nothing is being towed.'
            : 'Off. Fleets follow their policy. Pull it to hold every node in the org to observe at once.'}
        </p>
      </div>
      {canEdit && (
        <button type="button" className={on ? 'btn btn-big' : 'btn btn-danger btn-big'} onClick={() => (on ? setConfirm(false) : void set(true))} disabled={busy}>
          {on ? 'Release brake' : 'Pull the brake: observe everywhere'}
        </button>
      )}
      <ErrorBox error={error} />
      {confirm === false && (
        <ConfirmDialog title="Release the emergency brake?" confirmLabel="Release brake" busy={busy} onCancel={() => setConfirm(undefined)} onConfirm={() => void set(false)}>
          <p>Fleets whose policy says tow start towing again on each node&apos;s next run (only nodes started with --allow-tow).</p>
        </ConfirmDialog>
      )}
    </section>
  )
}

export function FleetPolicy() {
  const me = useMe()
  const org = me.org.slug
  const { fleet = '' } = useParams()
  const q = useQuery(() => api.get('/api/v1/orgs/{org}/fleets/{fleet}/policy', { path: { org, fleet } }), [org, fleet])
  const canEdit = can(me.role, 'policy.edit')
  const [resetBusy, setResetBusy] = useState(false)
  const [resetError, setResetError] = useState<unknown>()
  const [resets, setResets] = useState(0)
  const d = q.data
  const hasOverride = d ? Object.values(d.override).some((v) => v !== null && v !== undefined) : false

  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumb">
        <Link to="/fleets">Fleets</Link> <span aria-hidden="true">/</span> <Link to={`/fleets/${fleet}`}>{fleet}</Link> <span aria-hidden="true">/</span>{' '}
        <span aria-current="page">Policy</span>
      </nav>
      <PageHeader title="Fleet policy" kicker={`Fleet ${fleet}`} />
      <ErrorBox error={q.error} onRetry={q.reload} />
      {q.loading && !d ? (
        <Loading />
      ) : d ? (
        <>
          <section className="card section" aria-labelledby="h-eff">
            <h2 id="h-eff">What nodes get</h2>
            <p className="muted small">The org default, with this fleet&apos;s overrides on top{d.force_observe ? ', held to observe by the emergency brake' : ''}.</p>
            <div className="table-wrap">
              <table className="table compare">
                <thead>
                  <tr>
                    <th scope="col">Setting</th>
                    <th scope="col">Org default</th>
                    <th scope="col">Override</th>
                    <th scope="col">Effective</th>
                  </tr>
                </thead>
                <tbody>
                  <tr>
                    <th scope="row" data-label="Setting">
                      Mode
                    </th>
                    <td data-label="Org default">
                      <ModeBadge mode={d.org_default.mode} />
                    </td>
                    <td data-label="Override">{d.override.mode ? <ModeBadge mode={d.override.mode} /> : <span className="muted">inherit</span>}</td>
                    <td data-label="Effective">
                      <ModeBadge mode={d.effective.mode} />
                    </td>
                  </tr>
                  {NUMBER_FIELDS.map((f) => (
                    <tr key={f}>
                      <th scope="row" data-label="Setting">
                        {FIELD_INFO[f].label}
                      </th>
                      <td data-label="Org default">{d.org_default[f]}</td>
                      <td data-label="Override">{typeof d.override[f] === 'number' ? d.override[f] : <span className="muted">inherit</span>}</td>
                      <td data-label="Effective">
                        <strong>{d.effective[f]}</strong> <span className="muted small">{FIELD_INFO[f].unit}</span>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </section>
          <section className="card section" aria-labelledby="h-ovr">
            <h2 id="h-ovr">Override</h2>
            <PolicyEditor
              key={resets}
              kind="fleet"
              scope={`fleet ${fleet}`}
              saved={d.override}
              orgDefault={d.org_default}
              forceObserve={d.force_observe}
              canEdit={canEdit}
              onSave={async (next) => {
                q.setData(await api.put('/api/v1/orgs/{org}/fleets/{fleet}/policy', { path: { org, fleet }, body: next }))
              }}
            />
            {canEdit && hasOverride && (
              <div className="form-actions">
                <button
                  type="button"
                  className="btn"
                  disabled={resetBusy}
                  onClick={async () => {
                    setResetBusy(true)
                    setResetError(undefined)
                    try {
                      await api.del('/api/v1/orgs/{org}/fleets/{fleet}/policy', { path: { org, fleet } })
                      q.setData({ ...d, override: {}, effective: { ...d.org_default, mode: d.force_observe ? 'observe' : d.org_default.mode } })
                      setResets((n) => n + 1)
                      q.reload()
                    } catch (e) {
                      setResetError(e)
                    } finally {
                      setResetBusy(false)
                    }
                  }}
                >
                  Remove override (inherit everything)
                </button>
                <ErrorBox error={resetError} />
              </div>
            )}
          </section>
        </>
      ) : null}
    </>
  )
}
