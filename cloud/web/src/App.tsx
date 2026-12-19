// SPDX-License-Identifier: Apache-2.0
import type { ReactNode } from 'react'
import { Navigate, Route, Routes, useLocation } from 'react-router-dom'
import { useSession } from './lib/session'
import { can, type Permission } from './lib/rbac'
import { Layout } from './components/Layout'
import { ErrorBox, Loading, PageHeader } from './components/ui'
import { Login } from './pages/Login'
import { Setup } from './pages/Setup'
import { Overview } from './pages/Overview'
import { FleetDetail, Fleets } from './pages/Fleets'
import { Nodes } from './pages/Nodes'
import { NodeDetail } from './pages/NodeDetail'
import { Enroll } from './pages/Enroll'
import { FleetPolicy, OrgPolicy } from './pages/Policy'
import { Review } from './pages/Review'
import { Audit } from './pages/Audit'
import { Members } from './pages/Members'
import { ApiKeys } from './pages/ApiKeys'
import { Sso } from './pages/Sso'
import { Billing } from './pages/Billing'
import { NotFound } from './pages/NotFound'

function RequireSession({ children }: { children: ReactNode }) {
  const { status, error, reload } = useSession()
  const loc = useLocation()
  if (status === 'loading')
    return (
      <div className="auth">
        <Loading label="Warming up the tow truck" />
      </div>
    )
  if (status === 'signed_out') return <Navigate to="/login" replace state={{ from: loc.pathname }} />
  if (status === 'error')
    return (
      <div className="auth">
        <ErrorBox error={error} onRetry={reload} />
      </div>
    )
  return <>{children}</>
}

function RequirePerm({ perm, children }: { perm: Permission; children: ReactNode }) {
  const { me } = useSession()
  if (!can(me?.role, perm))
    return (
      <>
        <PageHeader title="No parking" kicker="403" />
        <p>Your role ({me?.role}) cannot open this page. Ask an owner.</p>
      </>
    )
  return <>{children}</>
}

export function App() {
  return (
    <Routes>
      <Route path="/login" element={<Login />} />
      <Route path="/setup" element={<Setup />} />
      <Route
        element={
          <RequireSession>
            <Layout />
          </RequireSession>
        }
      >
        <Route index element={<Overview />} />
        <Route path="fleets" element={<Fleets />} />
        <Route path="fleets/:fleet" element={<FleetDetail />} />
        <Route path="fleets/:fleet/policy" element={<FleetPolicy />} />
        <Route
          path="fleets/:fleet/enroll"
          element={
            <RequirePerm perm="nodes.manage">
              <Enroll />
            </RequirePerm>
          }
        />
        <Route path="fleets/:fleet/nodes/:node" element={<NodeDetail />} />
        <Route path="nodes" element={<Nodes />} />
        <Route path="review" element={<Review />} />
        <Route path="policy" element={<OrgPolicy />} />
        <Route
          path="audit"
          element={
            <RequirePerm perm="audit.view">
              <Audit />
            </RequirePerm>
          }
        />
        <Route path="members" element={<Members />} />
        <Route
          path="api-keys"
          element={
            <RequirePerm perm="keys.manage">
              <ApiKeys />
            </RequirePerm>
          }
        />
        <Route
          path="settings/sso"
          element={
            <RequirePerm perm="sso.manage">
              <Sso />
            </RequirePerm>
          }
        />
        <Route
          path="billing"
          element={
            <RequirePerm perm="billing.view">
              <Billing />
            </RequirePerm>
          }
        />
        <Route path="*" element={<NotFound />} />
      </Route>
    </Routes>
  )
}
