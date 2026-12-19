// SPDX-License-Identifier: Apache-2.0
import { Link } from 'react-router-dom'
import { PageHeader } from '../components/ui'

export function NotFound() {
  return (
    <>
      <PageHeader title="Wrong turn" kicker="404" />
      <p>This page got towed, or never existed.</p>
      <p>
        <Link to="/">Back to the overview</Link>
      </p>
    </>
  )
}
