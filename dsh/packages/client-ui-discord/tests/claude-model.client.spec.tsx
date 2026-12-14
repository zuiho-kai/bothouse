// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { MemberDialog } from '../src/client/MemberDialog.tsx'
import { renderCard } from './helpers/member-card.tsx'
import type { ChannelMember, MemberInput } from '../src/client/channel-source.ts'
import { zh } from '../src/client/locales.ts'

const t = (key: keyof typeof zh) => String(zh[key])
const clis = async () => ['claude', 'codex', 'gemini'].map(cli => ({ cli, path: '/fixture/' + cli }))
const member: ChannelMember = { id: 'claude', name: 'Claude', kind: 'dsh', online: true, cli: 'claude', persona: 'Keep this persona', permissionPreset: 'read-only', avatar: 'dragon' }
afterEach(cleanup)

it('edits a Claude model in place, sending nothing else', async () => {
  const { props } = renderCard(member)
  const input = screen.getByLabelText(zh.memberModelLabel)
  fireEvent.change(input, { target: { value: '  claude-custom-model[1M]  ' } })
  fireEvent.blur(input)
  await waitFor(() => expect(props.updateMember).toHaveBeenCalledWith('claude', { model: 'claude-custom-model[1M]' }))
})

it('reopens the saved Claude model and clears it to the CLI default; an untouched one saves nothing', async () => {
  const { props } = renderCard({ ...member, model: 'sonnet' })
  const input = screen.getByLabelText(zh.memberModelLabel) as HTMLInputElement
  expect(input.value).toBe('sonnet')
  fireEvent.blur(input)
  expect(props.updateMember).not.toHaveBeenCalled()
  fireEvent.change(input, { target: { value: ' ' } })
  fireEvent.blur(input)
  await waitFor(() => expect(props.updateMember).toHaveBeenCalledWith('claude', { model: null }))
})

it('creates a Claude member on the CLI default model and never sends a model to another CLI', async () => {
  const submit = vi.fn(async (_input: MemberInput) => {})
  render(<MemberDialog listClis={clis} onSubmit={submit} onClose={() => {}} t={t} />)
  await waitFor(() => expect((screen.getByRole('radio', { name: 'Claude Code' }) as HTMLInputElement).disabled).toBe(false))
  fireEvent.click(screen.getByRole('radio', { name: 'Claude Code' }))
  fireEvent.click(screen.getByRole('button', { name: zh.memberAddConfirm }))
  await waitFor(() => expect(submit).toHaveBeenCalledWith(expect.objectContaining({ cli: 'claude', name: 'Claude Code', model: null })))
  await waitFor(() => expect((screen.getByRole('button', { name: zh.memberAddConfirm }) as HTMLButtonElement).disabled).toBe(false))
  fireEvent.click(screen.getByRole('radio', { name: 'Codex' }))
  fireEvent.click(screen.getByRole('button', { name: zh.memberAddConfirm }))
  await waitFor(() => expect(submit).toHaveBeenCalledTimes(2))
  expect(submit.mock.calls[1][0]).not.toHaveProperty('model')
})

it('lets a DSH CLI member pick a model route and displays route errors on the member card', async () => {
  const routes = [
    { provider: 'relay', name: 'Relay', models: [{ id: 'm1', name: 'Model 1' }] },
    { provider: 'dsh', name: 'DSH', models: [], error: 'dsh probe timed out' },
  ]
  const { props } = renderCard(
    { id: 'dsh-cli', name: 'DSH CLI', kind: 'dsh', online: true, cli: 'dsh', editable: true },
    { listModels: vi.fn(async () => routes) },
  )
  const select = await screen.findByLabelText(zh.memberModelLabel) as HTMLSelectElement
  await waitFor(() => expect(select.disabled).toBe(false))
  expect(select.querySelector('optgroup')?.getAttribute('label')).toBe('Relay')
  expect(select.querySelectorAll('optgroup')[1]?.getAttribute('label')).toContain('dsh probe timed out')
  fireEvent.change(select, { target: { value: 'relay\u0000m1' } })
  await waitFor(() => expect(props.updateMember).toHaveBeenCalledWith('dsh-cli', { model: { provider: 'relay', model: 'm1' } }))
})
