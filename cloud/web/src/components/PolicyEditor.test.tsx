// SPDX-License-Identifier: Apache-2.0
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { PolicyEditor } from './PolicyEditor'
import { effective, needsTowConfirm, parseField, OSS_DEFAULT } from '../lib/policy'

const observe = { ...OSS_DEFAULT }
const tow = { ...OSS_DEFAULT, mode: 'tow' as const }

function setup(props: Partial<Parameters<typeof PolicyEditor>[0]> = {}) {
  const onSave = vi.fn().mockResolvedValue(undefined)
  const user = userEvent.setup()
  render(<PolicyEditor kind="org" scope="the org default" saved={observe} forceObserve={false} canEdit onSave={onSave} {...props} />)
  return { onSave, user }
}

describe('PolicyEditor tow confirmation', () => {
  it('asks before turning tow on and saves nothing until confirmed', async () => {
    const { onSave, user } = setup()
    await user.click(screen.getByRole('radio', { name: /^Tow/ }))
    await user.click(screen.getByRole('button', { name: 'Save policy' }))
    const dialog = screen.getByRole('dialog', { name: /Turn on tow for the org default/ })
    expect(onSave).not.toHaveBeenCalled()
    expect(within(dialog).getByText(/Nothing is deleted at tow/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Yes, turn on tow' }))
    expect(onSave).toHaveBeenCalledOnce()
    expect(onSave.mock.calls[0]![0]).toMatchObject({ mode: 'tow', worktree_idle_hours: 72, lot_days: 7 })
  })

  it('cancel (button or Escape) keeps tow off', async () => {
    const { onSave, user } = setup()
    await user.click(screen.getByRole('radio', { name: /^Tow/ }))
    await user.click(screen.getByRole('button', { name: 'Save policy' }))
    await user.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Save policy' }))
    await user.keyboard('{Escape}')
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(onSave).not.toHaveBeenCalled()
  })

  it('saving observe, or a threshold while already towing, needs no confirmation', async () => {
    const { onSave, user } = setup({ saved: tow })
    const field = screen.getByLabelText(/Worktree idle time/)
    await user.clear(field)
    await user.type(field, '24')
    await user.click(screen.getByRole('button', { name: 'Save policy' }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ mode: 'tow', worktree_idle_hours: 24 }))
  })

  it('shows a prominent off switch when tow is on, which saves observe at once', async () => {
    const { onSave, user } = setup({ saved: tow })
    expect(screen.getByText(/Tow is on for the org default/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Switch to observe now' }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ mode: 'observe' }))
  })

  it('fleet inheriting tow from the org still gets the off switch, which overrides to observe', async () => {
    const { onSave, user } = setup({ kind: 'fleet', scope: 'fleet ci', saved: {}, orgDefault: tow })
    expect(screen.getByText(/inherited from the org default/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Switch to observe now' }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(onSave).toHaveBeenCalledWith(expect.objectContaining({ mode: 'observe' }))
  })

  it('fleet: switching from inherit to tow when the org default is observe asks first', async () => {
    const { onSave, user } = setup({ kind: 'fleet', scope: 'fleet ci', saved: {}, orgDefault: observe })
    expect(screen.getByRole('radio', { name: /^Inherit/ })).toBeChecked()
    await user.click(screen.getByRole('radio', { name: /^Tow/ }))
    await user.click(screen.getByRole('button', { name: 'Save policy' }))
    expect(screen.getByRole('dialog', { name: /fleet ci/ })).toBeInTheDocument()
    expect(onSave).not.toHaveBeenCalled()
  })

  it('fleet: inherit from an org default of tow needs no confirmation (already towing)', async () => {
    const { onSave, user } = setup({ kind: 'fleet', scope: 'fleet ci', saved: {}, orgDefault: tow })
    await user.click(screen.getByRole('button', { name: 'Save policy' }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(onSave).toHaveBeenCalledWith({ mode: null, worktree_idle_hours: null, temp_idle_hours: null, branch_idle_hours: null, junk_idle_hours: null, lot_days: null })
  })

  it('validates numbers and blocks save', async () => {
    const { onSave, user } = setup()
    const lot = screen.getByLabelText(/Days in the impound lot/)
    await user.clear(lot)
    await user.type(lot, '0')
    await user.click(screen.getByRole('button', { name: 'Save policy' }))
    expect(screen.getByText('Between 1 and 3,650.')).toBeInTheDocument()
    expect(lot).toHaveAttribute('aria-invalid', 'true')
    expect(onSave).not.toHaveBeenCalled()
  })

  it('is read-only for roles that cannot edit', () => {
    setup({ canEdit: false, saved: tow })
    expect(screen.queryByRole('button', { name: 'Save policy' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Switch to observe now' })).not.toBeInTheDocument()
    expect(screen.getByRole('radio', { name: /^Tow/ })).toBeDisabled()
  })

  it('has only the six OSS fields', () => {
    setup()
    expect(screen.getAllByRole('textbox')).toHaveLength(5)
    expect(screen.getAllByRole('radio')).toHaveLength(2)
  })
})

describe('policy helpers', () => {
  it('needsTowConfirm only for a change to tow', () => {
    expect(needsTowConfirm('observe', 'tow')).toBe(true)
    expect(needsTowConfirm(null, 'tow')).toBe(true)
    expect(needsTowConfirm('tow', 'tow')).toBe(false)
    expect(needsTowConfirm('tow', 'observe')).toBe(false)
  })
  it('effective: override wins, kill switch only lowers', () => {
    expect(effective(observe, { mode: 'tow', lot_days: 3 }, false)).toMatchObject({ mode: 'tow', lot_days: 3, worktree_idle_hours: 72 })
    expect(effective(tow, {}, true).mode).toBe('observe')
    expect(effective(observe, { mode: null }, false).mode).toBe('observe')
  })
  it('parseField', () => {
    expect(parseField('lot_days', '', true)).toEqual({ value: null })
    expect(parseField('lot_days', '', false).error).toBeDefined()
    expect(parseField('lot_days', '1.5', false).error).toBeDefined()
    expect(parseField('worktree_idle_hours', '87600', false)).toEqual({ value: 87600 })
  })
})
