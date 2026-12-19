// SPDX-License-Identifier: Apache-2.0
// Render tests: the whole console against the in-memory mock API.
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { App } from './App'
import { SessionProvider } from './lib/session'
import { api } from './api'
import { mockFetch } from './test/mockFetch'

function renderAt(path: string, opts: { signedIn?: boolean } = {}) {
  const m = mockFetch(opts)
  vi.stubGlobal('fetch', m.fetch)
  const user = userEvent.setup()
  render(
    <MemoryRouter initialEntries={[path]}>
      <SessionProvider>
        <App />
      </SessionProvider>
    </MemoryRouter>,
  )
  return { ...m, user }
}

afterEach(() => {
  vi.unstubAllGlobals()
  api.setCsrf(undefined)
})

describe('console', () => {
  it('signed out goes to sign in; the magic-link path says check your email', async () => {
    const { user, calls } = renderAt('/fleets', { signedIn: false })
    await user.type(await screen.findByLabelText('Work email'), 'jamie@acme.example')
    await user.click(screen.getByRole('button', { name: 'Continue' }))
    expect(await screen.findByText(/sign-in link is on its way/)).toBeInTheDocument()
    expect(calls.at(-1)).toMatchObject({ method: 'POST', url: '/auth/login' })
  })

  it('overview shows reclaimed disk with the crush caveat and the review backlog by agent', async () => {
    renderAt('/')
    expect(await screen.findByText('Disk reclaimed')).toBeInTheDocument()
    expect(screen.getByText('Freed at crush, not tow.')).toBeInTheDocument()
    const bars = await screen.findByRole('list', { name: 'Review backlog by agent' })
    expect(within(bars).getByText('Claude Code')).toBeInTheDocument()
    expect(within(bars).getByText('Cursor')).toBeInTheDocument()
  })

  it('nodes show policy and reported mode side by side, flagging not towing', async () => {
    renderAt('/nodes')
    const row = (await screen.findByRole('link', { name: 'ci-linux-03' })).closest('tr')!
    expect(within(row).getByText('not towing')).toBeInTheDocument()
    expect(within(row).getAllByText('policy')).toHaveLength(1)
    expect(within(row).getByText('node')).toBeInTheDocument()
  })

  it('enrollment shows the token once with the niceday node command, then forgets it', async () => {
    const { user, calls } = renderAt('/fleets/laptops/enroll')
    await user.type(await screen.findByLabelText('Node name'), 'new-box')
    await user.click(screen.getByRole('button', { name: 'Enroll and show token' }))
    const ticket = await screen.findByRole('region', { name: /Node token for new-box/ })
    const token = within(ticket).getByLabelText(/Node token for new-box/).textContent!
    expect(token).toMatch(/^ndt_[0-9a-f]{16}_/)
    const cmds = within(ticket).getByLabelText('Enrollment commands').textContent!
    expect(cmds).toContain(`export NICEDAY_TOKEN=${token}`)
    expect(cmds).toContain('niceday node --server')
    expect(cmds).toContain('--name new-box')
    const post = calls.find((c) => c.method === 'POST')!
    expect(post.headers['x-niceday-csrf']).toBeTruthy()
    await user.click(within(ticket).getByRole('button', { name: 'I saved it, done' }))
    expect(screen.queryByText(token)).not.toBeInTheDocument()
    expect(document.body.textContent).not.toContain(token)
  })

  it('API key secret is shown once', async () => {
    const { user } = renderAt('/api-keys')
    await user.click(await screen.findByRole('button', { name: 'New key' }))
    await user.type(screen.getByLabelText('Name'), 'scripts')
    await user.click(screen.getByRole('button', { name: 'Create and show key' }))
    const ticket = await screen.findByRole('region', { name: /API key scripts/ })
    const secret = within(ticket).getByLabelText(/API key scripts/).textContent!
    expect(secret).toMatch(/^ndk_/)
    await user.click(within(ticket).getByRole('button', { name: 'I saved it, done' }))
    expect(document.body.textContent).not.toContain(secret)
    expect(await screen.findByText('scripts')).toBeInTheDocument()
  })

  it('fleet policy: turning tow on goes through the confirmation and calls PUT', async () => {
    const { user, calls } = renderAt('/fleets/laptops/policy')
    await user.click(await screen.findByRole('radio', { name: /^Tow/ }))
    await user.click(screen.getByRole('button', { name: 'Save policy' }))
    expect(calls.some((c) => c.method === 'PUT')).toBe(false)
    await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Yes, turn on tow' }))
    expect(await screen.findByText(/Tow is on for fleet laptops\. Nodes started/)).toBeInTheDocument()
    const put = calls.find((c) => c.method === 'PUT')!
    expect(put.url).toBe('/api/v1/orgs/acme/fleets/laptops/policy')
    expect(Object.keys(JSON.parse(put.body!)).sort()).toEqual(['branch_idle_hours', 'junk_idle_hours', 'lot_days', 'mode', 'temp_idle_hours', 'worktree_idle_hours'])
  })

  it('audit log lists events and offers a CSV export link', async () => {
    renderAt('/audit')
    expect(await screen.findByRole('link', { name: 'Export CSV' })).toHaveAttribute('href', '/api/v1/orgs/acme/audit?format=csv')
    expect((await screen.findAllByText('policy.update')).length).toBeGreaterThan(0)
    expect(await screen.findByText(/HTTP 503/)).toBeInTheDocument()
  })

  it('renders untrusted report strings as text, never HTML', async () => {
    const m = renderAt('/review')
    m.mock.state.reviewItems[0]!.path = '<img src=x onerror="window.__pwned=1">'
    m.mock.state.reviewItems[0]!.reason = '<script>window.__pwned=1</script>'
    expect(await screen.findByText(/<script>window.__pwned=1<\/script>/)).toBeInTheDocument()
    expect(screen.getByText('<img src=x onerror="window.__pwned=1">')).toBeInTheDocument()
    expect(document.querySelector('img[src="x"]')).toBeNull()
    expect(document.querySelector('main script')).toBeNull()
    expect((window as unknown as { __pwned?: number }).__pwned).toBeUndefined()
  })

  it('deleting a fleet needs its id typed first', async () => {
    const { user, calls } = renderAt('/fleets/laptops')
    await user.click(await screen.findByRole('button', { name: 'Delete fleet' }))
    const dialog = screen.getByRole('dialog')
    const confirm = within(dialog).getByRole('button', { name: 'Delete fleet' })
    expect(confirm).toBeDisabled()
    await user.type(within(dialog).getByLabelText('Type laptops to confirm'), 'laptops')
    expect(confirm).toBeEnabled()
    await user.click(confirm)
    expect(await screen.findByRole('heading', { name: 'Fleets', level: 1 })).toBeInTheDocument()
    expect(calls.some((c) => c.method === 'DELETE' && c.url === '/api/v1/orgs/acme/fleets/laptops')).toBe(true)
  })

  it('members, SSO and billing pages render', async () => {
    renderAt('/members')
    expect(await screen.findByText('Sam Okafor')).toBeInTheDocument()
    expect(screen.getByText('from your IdP (SCIM)', { exact: false })).toBeInTheDocument()
  })

  it('sso page', async () => {
    renderAt('/settings/sso')
    expect(await screen.findByText('acme-labs.example')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Create SCIM token' })).toBeInTheDocument()
  })

  it('billing page', async () => {
    renderAt('/billing')
    expect(await screen.findByText('Active nodes this month')).toBeInTheDocument()
    expect(screen.getByRole('meter')).toHaveAttribute('aria-valuemax', '25')
  })
})
