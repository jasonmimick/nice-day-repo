// SPDX-License-Identifier: Apache-2.0
import { useEffect, useId, useState } from 'react'
import { NavLink, Outlet, useLocation } from 'react-router-dom'
import { api, isSafeRedirect } from '../api'
import { useMe, useSession } from '../lib/session'
import { can, type Permission } from '../lib/rbac'
import { ConfirmDialog } from './Modal'
import { ErrorBox, Logo } from './ui'

const NAV: { to: string; label: string; perm?: Permission; end?: boolean }[] = [
  { to: '/', label: 'Overview', end: true },
  { to: '/fleets', label: 'Fleets' },
  { to: '/nodes', label: 'Nodes' },
  { to: '/review', label: 'Review backlog' },
  { to: '/policy', label: 'Policy' },
  { to: '/audit', label: 'Audit log', perm: 'audit.view' },
  { to: '/members', label: 'Members' },
  { to: '/api-keys', label: 'API keys', perm: 'keys.manage' },
  { to: '/settings/sso', label: 'SSO & SCIM', perm: 'sso.manage' },
  { to: '/billing', label: 'Billing', perm: 'billing.view' },
]

export function Layout() {
  const me = useMe()
  const { signOut } = useSession()
  const [open, setOpen] = useState(false)
  const loc = useLocation()
  const navId = useId()

  // Close the mobile menu and move focus to the page title on navigation.
  useEffect(() => {
    setOpen(false)
    const h = document.getElementById('page-title')
    h?.focus({ preventScroll: true })
    window.scrollTo(0, 0)
  }, [loc.pathname])

  return (
    <div className="shell">
      <a className="skip" href="#main">
        Skip to content
      </a>
      <header className="topbar">
        <NavLink to="/" className="brand" aria-label="Nice Day Cloud, overview">
          <Logo />
          <span className="brand-text">
            Nice Day <span className="brand-cloud">Cloud</span>
          </span>
        </NavLink>
        <OrgSwitcher />
        <button
          type="button"
          className="btn menu-btn"
          aria-expanded={open}
          aria-controls={navId}
          onClick={() => setOpen((o) => !o)}
        >
          {open ? 'Close' : 'Menu'}
        </button>
      </header>
      {me.org.force_observe && (
        <div className="brake-banner" role="status">
          <strong>Emergency brake is on.</strong> Every node in {me.org.name} is held to observe. Nothing is being towed.{' '}
          {can(me.role, 'policy.edit') && <NavLink to="/policy">Manage</NavLink>}
        </div>
      )}
      <div className="body">
        <nav id={navId} className={`sidenav ${open ? 'open' : ''}`} aria-label="Main">
          <ul>
            {NAV.filter((n) => !n.perm || can(me.role, n.perm)).map((n) => (
              <li key={n.to}>
                <NavLink to={n.to} end={n.end}>
                  {n.label}
                </NavLink>
              </li>
            ))}
          </ul>
          <div className="whoami">
            <p className="small">
              <span className="muted">Signed in as</span>
              <br />
              <span className="email">{me.user.email}</span>
              <br />
              <span className="muted">Role:</span> {me.role}
            </p>
            <button type="button" className="btn btn-small" onClick={() => void signOut()}>
              Sign out
            </button>
          </div>
        </nav>
        <main id="main" className="main" tabIndex={-1}>
          <Outlet />
        </main>
      </div>
    </div>
  )
}

/**
 * A session belongs to one org. Switching starts a login for the target org and
 * runs that org's rules (enforced SSO); it never reuses this session.
 */
function OrgSwitcher() {
  const me = useMe()
  const id = useId()
  const [target, setTarget] = useState<string>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>()
  const [sent, setSent] = useState(false)
  const orgs = me.orgs.length ? me.orgs : [{ slug: me.org.slug, name: me.org.name, role: me.role }]
  const targetName = orgs.find((o) => o.slug === target)?.name ?? target

  async function go() {
    if (!target) return
    setBusy(true)
    setError(undefined)
    try {
      const r = await api.post('/auth/login', { body: { email: me.user.email, org: target } })
      if (r.next === 'redirect' && r.redirect_url && isSafeRedirect(r.redirect_url, window.location.origin)) {
        window.location.assign(r.redirect_url)
        return
      }
      setSent(true)
    } catch (e) {
      setError(e)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="org-switch">
      <label htmlFor={id} className="sr-only">
        Organization
      </label>
      <select
        id={id}
        value={me.org.slug}
        onChange={(e) => {
          if (e.target.value !== me.org.slug) {
            setSent(false)
            setTarget(e.target.value)
          }
        }}
        disabled={orgs.length < 2}
      >
        {orgs.map((o) => (
          <option key={o.slug} value={o.slug}>
            {o.name ?? o.slug}
          </option>
        ))}
      </select>
      {target && (
        <ConfirmDialog
          title={sent ? 'Check your email' : `Switch to ${targetName}?`}
          confirmLabel={sent ? 'OK' : 'Sign in to ' + targetName}
          busy={busy}
          onCancel={() => setTarget(undefined)}
          onConfirm={() => (sent ? setTarget(undefined) : void go())}
        >
          {sent ? (
            <p>
              We sent a sign-in link for {targetName} to {me.user.email}. Open it on this device.
            </p>
          ) : (
            <p>Each org has its own sign-in rules (for example, required SSO), so switching signs you in again. This session stays in {me.org.name}.</p>
          )}
          <ErrorBox error={error} />
        </ConfirmDialog>
      )}
    </div>
  )
}
