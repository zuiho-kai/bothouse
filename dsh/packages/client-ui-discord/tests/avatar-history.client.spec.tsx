// @vitest-environment jsdom
// #3062: earlier uploads stay pickable in the member dialog's avatar picker.
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { MemberDialog } from '../src/client/MemberDialog.tsx'
import { listUploadedAvatars } from '../src/client/avatar-upload.ts'
import { zh } from '../src/client/locales.ts'
import type { MemberInput } from '../src/client/channel-source.ts'

const t = (key: keyof typeof zh) => String(zh[key])
const models = async () => []
const clis = async () => []
const member = { id: 'coder', name: 'Coder', kind: 'dsh' as const, online: true, avatar: 'orange' }
afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.unstubAllGlobals() })

const uploadOptions = () => screen.getAllByRole('radio').filter(r => r.getAttribute('title') === zh.memberAvatarCustom)

it('lists earlier uploads after the built-in avatars and saves a picked one', async () => {
  const listed = vi.fn(async () => ['upload:u-aaaaaaaaaaaaaaaaaaaa.png', 'upload:old-member.png'])
  let saved: MemberInput | undefined
  render(<MemberDialog member={member} listModels={models} listClis={clis} listUploadedAvatars={listed}
    onSubmit={async input => { saved = input }} onClose={() => {}} t={t} />)
  fireEvent.click(screen.getByText(zh.memberOptional))
  await waitFor(() => expect(uploadOptions()).toHaveLength(2))
  expect(listed).toHaveBeenCalledOnce()
  fireEvent.click(uploadOptions()[1]!)
  expect(uploadOptions()[1]!.getAttribute('aria-checked')).toBe('true')
  fireEvent.click(screen.getByRole('button', { name: zh.save }))
  await waitFor(() => expect(saved?.avatar).toBe('upload:old-member.png'))
})

it('shows no upload list without the action (a friend\'s page) and asks for nothing', () => {
  const fetcher = vi.fn()
  vi.stubGlobal('fetch', fetcher)
  render(<MemberDialog member={{ ...member, avatar: 'upload:coder.png' }} listModels={models} listClis={clis} onSubmit={async () => {}} onClose={() => {}} t={t} />)
  fireEvent.click(screen.getByText(zh.memberOptional))
  expect(uploadOptions()).toHaveLength(0)
  expect(fetcher).not.toHaveBeenCalled()
})

it('reads the owner list from the collab api and drops unsafe values', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => ({ avatars: ['upload:u-1.png', 'upload:../x.png', 3] }) }))
  expect(await listUploadedAvatars()).toEqual(['upload:u-1.png'])
  expect(fetch).toHaveBeenCalledWith('collab/api/avatars/uploads')
})

const drawn = (file: string) => Array.from(document.querySelectorAll('img')).filter(i => i.getAttribute('src') === `collab/avatars/uploads/${file}`)

it('draws the member\'s own upload once: as its picker option, not again as a preview beside it', async () => {
  const listed = vi.fn(async () => ['upload:u-aaaaaaaaaaaaaaaaaaaa.png'])
  render(<MemberDialog member={{ ...member, avatar: 'upload:u-aaaaaaaaaaaaaaaaaaaa.png' }} listModels={models} listClis={clis} listUploadedAvatars={listed}
    onSubmit={async () => {}} onClose={() => {}} t={t} />)
  fireEvent.click(screen.getByText(zh.memberOptional))
  await waitFor(() => expect(listed).toHaveBeenCalledOnce())
  expect(uploadOptions()).toHaveLength(1)
  expect(uploadOptions()[0]!.getAttribute('aria-checked')).toBe('true')
  expect(drawn('u-aaaaaaaaaaaaaaaaaaaa.png')).toHaveLength(1)
})

it('offers a new upload in the picker right away, checked, next to the earlier ones and without a duplicate', async () => {
  const fresh = { ...member, avatar: 'upload:u-bbbbbbbbbbbbbbbbbbbb.png' }
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => ({ member: fresh }) }))
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({ drawImage: vi.fn() } as unknown as CanvasRenderingContext2D)
  vi.spyOn(HTMLCanvasElement.prototype, 'toDataURL').mockReturnValue('data:image/png;base64,AQID')
  vi.stubGlobal('Image', class { naturalWidth = 256; naturalHeight = 256; onload?: () => void; url = ''; get src() { return this.url } set src(value: string) { this.url = value; queueMicrotask(() => this.onload?.()) } })
  vi.stubGlobal('URL', { createObjectURL: vi.fn(() => 'blob:avatar'), revokeObjectURL: vi.fn() })
  const listed = vi.fn(async () => ['upload:u-aaaaaaaaaaaaaaaaaaaa.png'])
  render(<MemberDialog member={member} listModels={models} listClis={clis} listUploadedAvatars={listed} onSubmit={async () => {}} onClose={() => {}} t={t} />)
  fireEvent.click(screen.getByText(zh.memberOptional))
  await waitFor(() => expect(uploadOptions()).toHaveLength(1))
  const file = new File(['png'], 'avatar.png', { type: 'image/png' })
  vi.spyOn(file, 'slice').mockReturnValue({ arrayBuffer: async () => Uint8Array.from([137, 80, 78, 71, 13, 10, 26, 10]).buffer } as Blob)
  fireEvent.change(screen.getByLabelText(zh.memberAvatarUpload), { target: { files: [file] } })
  await screen.findByRole('dialog', { name: zh.memberAvatarCrop })
  fireEvent.click(screen.getByRole('button', { name: zh.memberAvatarConfirm }))
  await waitFor(() => expect(uploadOptions()).toHaveLength(2))
  expect(uploadOptions()[0]!.getAttribute('aria-checked')).toBe('true')
  expect(drawn('u-bbbbbbbbbbbbbbbbbbbb.png')).toHaveLength(1)
  expect(screen.queryByAltText(zh.memberAvatarCustom)).toBeNull()
})
