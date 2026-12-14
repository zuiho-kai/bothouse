// @vitest-environment jsdom
import { cleanup, fireEvent, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { renderCard } from './helpers/member-card.tsx'

afterEach(cleanup)
const member = { id: 'm1', name: 'Codex', kind: 'dsh', online: true, editable: true } as const

it('shows the heartbeat on the member card and saves a pick', async () => {
  const save = vi.fn(async (_id: string, mins: number) => ({ enabled: mins > 0, interval_mins: mins }))
  renderCard(member, { memberHeartbeat: async () => ({ enabled: false, interval_mins: 0 }), setMemberHeartbeat: save })
  const select = await screen.findByLabelText<HTMLSelectElement>('心跳间隔')
  expect(select.value).toBe('0')
  fireEvent.change(select, { target: { value: '60' } })
  await waitFor(() => { expect(select.disabled).toBe(false) })
  expect(save).toHaveBeenCalledWith('m1', 60)
  expect(select.value).toBe('60')
})

it('goes back and says why when the save is refused', async () => {
  renderCard(member, { memberHeartbeat: async () => ({ enabled: false, interval_mins: 0 }), setMemberHeartbeat: async () => { throw new Error('boom') } })
  const select = await screen.findByLabelText<HTMLSelectElement>('心跳间隔')
  fireEvent.change(select, { target: { value: '60' } })
  expect((await screen.findByRole('alert')).textContent).toContain('boom')
  expect(select.value).toBe('0')
})

it('shows no row for a member that cannot have one', async () => {
  renderCard(member, { memberHeartbeat: async () => null, setMemberHeartbeat: vi.fn() })
  await Promise.resolve()
  expect(screen.queryByLabelText('心跳间隔')).toBeNull()
})
