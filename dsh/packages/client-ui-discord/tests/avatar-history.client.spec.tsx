// @vitest-environment jsdom
// #3062: earlier uploads stay pickable in the member card's avatar picker.
import { cleanup, fireEvent, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { openPicker, renderCard } from './helpers/member-card.tsx'
import { listUploadedAvatars } from '../src/client/avatar-upload.ts'
import { zh } from '../src/client/locales.ts'

const member = { id: 'coder', name: 'Coder', kind: 'dsh' as const, online: true, avatar: 'orange' }
afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.unstubAllGlobals() })

const uploadOptions = () => screen.getAllByRole('radio').filter(r => r.getAttribute('title') === zh.memberAvatarCustom)

it('lists earlier uploads after the built-in avatars and saves a picked one', async () => {
  const listed = vi.fn(async () => ['upload:u-aaaaaaaaaaaaaaaaaaaa.png', 'upload:old-member.png'])
  const { container, props } = renderCard(member, { listUploadedAvatars: listed })
  openPicker(container)
  await waitFor(() => expect(uploadOptions()).toHaveLength(2))
  expect(listed).toHaveBeenCalledOnce()
  fireEvent.click(uploadOptions()[1]!)
  await waitFor(() => expect(props.updateMember).toHaveBeenCalledWith('coder', { avatar: 'upload:old-member.png' }))
})

it('shows no upload list or avatar request without the action (a friend\'s page)', () => {
  const fetcher = vi.fn(async () => ({ ok: false }))
  vi.stubGlobal('fetch', fetcher)
  openPicker(renderCard({ ...member, avatar: 'upload:coder.png' }).container)
  expect(uploadOptions()).toHaveLength(0)
  expect(fetcher).toHaveBeenCalledExactlyOnceWith('collab/api/members/coder/model', expect.anything())
})

it('reads the owner list from the collab api and drops unsafe values', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => ({ avatars: ['upload:u-1.png', 'upload:../x.png', 3] }) }))
  expect(await listUploadedAvatars()).toEqual(['upload:u-1.png'])
  expect(fetch).toHaveBeenCalledWith('collab/api/avatars/uploads')
})

it('offers the member\'s own upload once, checked, when the list also has it', async () => {
  const listed = vi.fn(async () => ['upload:u-aaaaaaaaaaaaaaaaaaaa.png'])
  const { container } = renderCard({ ...member, avatar: 'upload:u-aaaaaaaaaaaaaaaaaaaa.png' }, { listUploadedAvatars: listed })
  openPicker(container)
  await waitFor(() => expect(listed).toHaveBeenCalledOnce())
  expect(uploadOptions()).toHaveLength(1)
  expect(uploadOptions()[0]!.getAttribute('aria-checked')).toBe('true')
})
