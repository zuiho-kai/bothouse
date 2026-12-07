// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { MemberDialog } from '../src/client/MemberDialog.tsx'
import { zh } from '../src/client/locales.ts'

const t = (key: keyof typeof zh) => String(zh[key])
const clis = async () => ['claude', 'codex', 'gemini'].map(cli => ({ cli, path: '/fixture/' + cli }))
const models = async () => []
afterEach(cleanup)
it.each([
 ['dsh', 'DSH CLI'],
 ['gemini', 'Gemini'],
 ['kimi', 'kimi'],
])('keeps the existing %s backend visible and selected when editing', async (cli, label) => {
 const submit = vi.fn(async () => {})
 const member = { id: 'existing', name: 'Existing member', kind: 'dsh' as const, online: true, editable: true, cli }
 render(<MemberDialog member={member} listModels={models} listClis={async () => [{ cli, path: '/fixture/' + cli }]} onSubmit={submit} onClose={() => {}} t={t} />)
 expect(screen.getByText('Existing member·' + label)).toBeTruthy()
 const choice = screen.getByRole('radio', { name: label }) as HTMLInputElement
 await waitFor(() => expect(choice.disabled).toBe(false))
 expect(choice.checked).toBe(true)
 fireEvent.click(screen.getByRole('button', { name: zh.save }))
 await waitFor(() => expect(submit).toHaveBeenCalledWith(expect.objectContaining({ cli })))
})
it('preserves the automatic name and persona of an existing dynamically supported CLI', async () => {
 const submit = vi.fn(async () => {})
 const member = { id: 'kimi', name: 'Kimi', kind: 'dsh' as const, online: true, editable: true, cli: 'kimi', nameCustomized: false, persona: 'You are Kimi.' }
 render(<MemberDialog member={member} listModels={models} listClis={async () => [{ cli: 'kimi', path: '/fixture/kimi' }]} onSubmit={submit} onClose={() => {}} t={t} />)
 await waitFor(() => expect((screen.getByRole('radio', { name: 'kimi' }) as HTMLInputElement).disabled).toBe(false))
 fireEvent.click(screen.getByRole('button', { name: zh.save }))
 await waitFor(() => expect(submit).toHaveBeenCalledWith(expect.objectContaining({ name: 'Kimi', persona: 'You are Kimi.', cli: 'kimi', nameCustomized: false })))
})
it('restores a dynamic CLI automatic name after switching away and back', async () => {
 const submit = vi.fn(async () => {})
 const member = { id: 'kimi', name: 'Kimi', kind: 'dsh' as const, online: true, editable: true, cli: 'kimi', nameCustomized: false }
 render(<MemberDialog member={member} listModels={models} listClis={async () => ['kimi', 'claude'].map(cli => ({ cli, path: '/fixture/' + cli }))} onSubmit={submit} onClose={() => {}} t={t} />)
 await waitFor(() => expect((screen.getByRole('radio', { name: 'Claude Code' }) as HTMLInputElement).disabled).toBe(false))
 fireEvent.click(screen.getByRole('radio', { name: 'Claude Code' }))
 expect(screen.getByText('Claude Code', { selector: 'p' })).toBeTruthy()
 fireEvent.click(screen.getByRole('radio', { name: 'kimi' }))
 fireEvent.click(screen.getByRole('button', { name: zh.save }))
 await waitFor(() => expect(submit).toHaveBeenCalledWith(expect.objectContaining({ name: 'Kimi', cli: 'kimi', nameCustomized: false })))
})
it('fills Codex-2 and saves without a persona or avatar when only the role is picked (#1798)', async () => {
 const submit = vi.fn(async () => {})
 render(<MemberDialog member={undefined} members={[{id:'codex',name:'Codex',kind:'dsh',online:true,cli:'codex'}]} listModels={models} listClis={clis} onSubmit={submit} onClose={() => {}} t={t} />)
 await waitFor(() => expect((screen.getByRole('radio',{name:'Codex'}) as HTMLInputElement).disabled).toBe(false))
 fireEvent.click(screen.getByRole('radio',{name:'Codex'}))
 fireEvent.click(screen.getByRole('button',{name:zh.memberAddConfirm}))
 await waitFor(() => expect(submit).toHaveBeenCalledWith(expect.objectContaining({name:'Codex-2', nameCustomized:false, persona:'', avatar:'', cli:'codex'})))
})
it('applies a library persona only when selected and rewrites its identity when keeping the name', async () => {
 const submit = vi.fn(async () => {})
 const listPersonas = async () => [{slug:'dragon',name:'龙娘',text:'你是「龙娘」。负责写代码。',avatar:'dragon'}]
 render(<MemberDialog member={{id:'x',name:'DSH',kind:'dsh',online:true,editable:true}} listPersonas={listPersonas} listModels={models} listClis={clis} onSubmit={submit} onClose={() => {}} t={t} />)
 fireEvent.click(screen.getByText(zh.memberOptional))
 fireEvent.change(screen.getByLabelText(zh.memberName),{target:{value:'小码'}})
 await waitFor(() => expect(screen.getByRole('option',{name:'龙娘'})).toBeTruthy())
 fireEvent.change(screen.getByRole('combobox',{name:zh.memberPersonaLibrary}),{target:{value:'dragon'}})
 fireEvent.change(screen.getByLabelText(zh.memberName),{target:{value:'小工'}})
 fireEvent.click(screen.getByRole('button',{name:zh.save}))
 await waitFor(() => expect(submit).toHaveBeenCalledWith(expect.objectContaining({name:'小工',persona:'你是「小工」。负责写代码。'})))
})
