// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { MemberDialog } from '../src/client/MemberDialog.tsx'
import { renderCard } from './helpers/member-card.tsx'
import { zh } from '../src/client/locales.ts'

const t = (key: keyof typeof zh) => String(zh[key])
const clis = async () => ['claude', 'codex', 'gemini'].map(cli => ({ cli, path: '/fixture/' + cli }))
afterEach(cleanup)
it('fills Codex-2 and saves without a persona or avatar when only the role is picked (#1798)', async () => {
 const submit = vi.fn(async () => {})
 render(<MemberDialog members={[{id:'codex',name:'Codex',kind:'dsh',online:true,cli:'codex'}]} listClis={clis} onSubmit={submit} onClose={() => {}} t={t} />)
 await waitFor(() => expect((screen.getByRole('radio',{name:'Codex'}) as HTMLInputElement).disabled).toBe(false))
 fireEvent.click(screen.getByRole('radio',{name:'Codex'}))
 fireEvent.click(screen.getByRole('button',{name:zh.memberAddConfirm}))
 await waitFor(() => expect(submit).toHaveBeenCalledWith(expect.objectContaining({name:'Codex-2', nameCustomized:false, persona:'', avatar:'', cli:'codex'})))
})
it('skips another member\'s id: a renamed Codex keeps the id codex, so the new one is Codex-2 (#3184)', async () => {
 const submit = vi.fn(async () => {})
 render(<MemberDialog members={[{id:'codex',name:'Coder',kind:'dsh',online:true,cli:'codex'}]} listClis={clis} onSubmit={submit} onClose={() => {}} t={t} />)
 await waitFor(() => expect((screen.getByRole('radio',{name:'Codex'}) as HTMLInputElement).disabled).toBe(false))
 fireEvent.click(screen.getByRole('radio',{name:'Codex'}))
 fireEvent.click(screen.getByRole('button',{name:zh.memberAddConfirm}))
 await waitFor(() => expect(submit).toHaveBeenCalledWith(expect.objectContaining({name:'Codex-2', nameCustomized:false, cli:'codex'})))
})
it('a library persona takes the member\'s own name and saves on the pick', async () => {
 const update = vi.fn(async () => {})
 const listPersonas = async () => [{slug:'dragon',name:'龙娘',text:'你是「龙娘」。负责写代码。',avatar:'dragon'}]
 renderCard({id:'x',name:'小工',kind:'dsh',online:true,editable:true}, { listPersonas, updateMember: update })
 await waitFor(() => expect(screen.getByRole('option',{name:'龙娘'})).toBeTruthy())
 fireEvent.change(screen.getByRole('combobox',{name:zh.memberPersonaLibrary}),{target:{value:'dragon'}})
 await waitFor(() => expect(update).toHaveBeenCalledWith('x', {persona:'你是「小工」。负责写代码。'}))
})
