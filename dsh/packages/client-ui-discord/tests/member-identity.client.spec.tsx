// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { MemberDialog } from '../src/client/MemberDialog.tsx'
import { zh } from '../src/client/locales.ts'

const t = (key: keyof typeof zh) => String(zh[key])
const clis = async () => ['claude', 'codex', 'gemini'].map(cli => ({ cli, path: '/fixture/' + cli }))
const models = async () => []
afterEach(cleanup)
it('fills Codex-2 and saves without a persona or avatar when only the role is picked (#1798)', async () => {
 const submit = vi.fn(async () => {})
 render(<MemberDialog member={undefined} members={[{id:'codex',name:'Codex',kind:'dsh',online:true,cli:'codex'}]} listModels={models} listClis={clis} onSubmit={submit} onClose={() => {}} t={t} />)
 await waitFor(() => expect((screen.getByRole('radio',{name:'Codex'}) as HTMLInputElement).disabled).toBe(false))
 fireEvent.click(screen.getByRole('radio',{name:'Codex'}))
 fireEvent.click(screen.getByRole('button',{name:zh.memberAddConfirm}))
 await waitFor(() => expect(submit).toHaveBeenCalledWith(expect.objectContaining({name:'Codex-2', nameCustomized:false, persona:'', avatar:'', cli:'codex'})))
})
it('#3184 skips the id of a Codex renamed to Coder, so the second Codex is not refused as taken', async () => {
 const submit = vi.fn(async () => {})
 render(<MemberDialog member={undefined} members={[{id:'codex',name:'Coder',kind:'dsh',online:true,cli:'codex'}]} listModels={models} listClis={clis} onSubmit={submit} onClose={() => {}} t={t} />)
 await waitFor(() => expect((screen.getByRole('radio',{name:'Codex'}) as HTMLInputElement).disabled).toBe(false))
 fireEvent.click(screen.getByRole('radio',{name:'Codex'}))
 fireEvent.click(screen.getByRole('button',{name:zh.memberAddConfirm}))
 await waitFor(() => expect(submit).toHaveBeenCalledWith(expect.objectContaining({name:'Codex-2', nameCustomized:false, cli:'codex'})))
})
it('applies a library persona only when selected and rewrites its identity when keeping the name', async () => {
 const submit = vi.fn(async () => {})
 const listPersonas = async () => [{slug:'dragon',name:'龙娘',text:'你是「龙娘」。负责写代码。',avatar:'dragon'}]
 render(<MemberDialog member={{id:'x',name:'DSH',kind:'dsh',online:true,editable:true}} listPersonas={listPersonas} listModels={models} listClis={clis} onSubmit={submit} onClose={() => {}} t={t} />)
 fireEvent.change(screen.getByLabelText(zh.memberName),{target:{value:'小码'}})
 await waitFor(() => expect(screen.getByRole('option',{name:'龙娘'})).toBeTruthy())
 fireEvent.change(screen.getByRole('combobox',{name:zh.memberPersonaLibrary}),{target:{value:'dragon'}})
 fireEvent.change(screen.getByLabelText(zh.memberName),{target:{value:'小工'}})
 fireEvent.click(screen.getByRole('button',{name:zh.save}))
 await waitFor(() => expect(submit).toHaveBeenCalledWith(expect.objectContaining({name:'小工',persona:'你是「小工」。负责写代码。'})))
})
