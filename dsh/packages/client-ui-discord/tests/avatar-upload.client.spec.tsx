// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { avatarSrc } from '../src/client/avatars.ts'
import { Avatar } from '../src/client/Avatar.tsx'
import { MemberPopout } from '../src/client/MemberPopout.tsx'
import { openPicker, renderCard } from './helpers/member-card.tsx'
import { zh } from '../src/client/locales.ts'

const member = { id: 'coder', name: 'Coder', kind: 'dsh' as const, online: true, avatar: 'upload:coder.png' }
afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.unstubAllGlobals() })

it('resolves only safe upload filenames and refreshes an existing portrait on replacement', () => {
  expect(avatarSrc('upload:coder.png')).toBe('collab/avatars/uploads/coder.png')
  for (const value of ['upload:../coder.png', 'upload:a/b.png', 'upload:a.png?x', 'upload:a_png.png']) expect(avatarSrc(value)).toBeUndefined()
  const view = render(<Avatar id="coder" name="Coder" avatar={member.avatar} avatarVersion="one" />)
  expect(view.container.querySelector('img')?.src).toContain('?v=one')
  view.rerender(<Avatar id="coder" name="Coder" avatar={member.avatar} avatarVersion="two" />)
  expect(view.container.querySelector('img')?.src).toContain('?v=two')
})

function picker() {
  const { container, props } = renderCard(member)
  return { input: openPicker(container), props }
}

it('saving a persona on the member card preserves a newly uploaded avatar', async () => {
  const original = { ...member, avatar: 'orange' }
  const { rerender, props } = renderCard(original)
  const anchor = props.anchor as HTMLButtonElement
  rerender(<MemberPopout {...{ ...props, anchor, member: { ...member, avatarVersion: 'two' } } as never} />)
  const persona = screen.getByLabelText(zh.memberPersonaShort) as HTMLTextAreaElement
  fireEvent.change(persona, { target: { value: 'updated persona' } })
  fireEvent.blur(persona)
  await waitFor(() => expect(props.updateMember).toHaveBeenCalledWith('coder', { persona: 'updated persona' }))
  expect(props.updateMember.mock.calls[0][1]).not.toHaveProperty('avatar')
})

function stubAvatarRequests(upload: (path: string, init?: RequestInit) => unknown) {
  vi.stubGlobal('fetch', (path: string, init?: RequestInit) => {
    if (path === 'collab/api/members/coder/model') return Promise.resolve({ ok: false })
    return upload(path, init)
  })
}

it('opens the file picker, resizes PNG to 256 square, uploads and restores default', async () => {
  const fetcher = vi.fn().mockResolvedValue({ ok: true, json: async () => ({ member }) })
  stubAvatarRequests(fetcher)
  const drawImage = vi.fn()
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({ drawImage } as unknown as CanvasRenderingContext2D)
  vi.spyOn(HTMLCanvasElement.prototype, 'toDataURL').mockReturnValue('data:image/png;base64,AQID')
  vi.stubGlobal('Image', class { naturalWidth = 512; naturalHeight = 256; onload?: () => void; url = ''; get src() { return this.url } set src(value: string) { this.url = value; queueMicrotask(() => this.onload?.()) } })
  vi.stubGlobal('URL', { createObjectURL: vi.fn(() => 'blob:avatar'), revokeObjectURL: vi.fn() })
  const { input, props } = picker()
  const click = vi.spyOn(input, 'click')
  fireEvent.click(screen.getByRole('button', { name: zh.memberAvatarUpload }))
  expect(click).toHaveBeenCalledOnce()
  const file = new File(['png'], 'avatar.png', { type: 'image/png' })
  vi.spyOn(file, 'slice').mockReturnValue({ arrayBuffer: async () => Uint8Array.from([137,80,78,71,13,10,26,10]).buffer } as Blob)
  fireEvent.change(input, { target: { files: [file] } })
  await screen.findByRole('dialog', { name: zh.memberAvatarCrop })
  expect(fetcher).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: zh.memberAvatarConfirm }))
  await waitFor(() => expect(fetcher).toHaveBeenCalledWith('collab/api/members/coder/avatar', expect.objectContaining({ method: 'POST', body: '{"png":"AQID"}' })))
  expect(drawImage).toHaveBeenCalledWith(expect.anything(), 128, 0, 256, 256, 0, 0, 256, 256)
  // Saved, the picker closes; the first choice in it clears the upload.
  await waitFor(() => expect(screen.queryByRole('radiogroup')).toBeNull())
  fireEvent.click(screen.getByRole('button', { expanded: false }))
  fireEvent.click(screen.getByTitle(zh.memberAvatarNone))
  await waitFor(() => expect(props.updateMember).toHaveBeenLastCalledWith('coder', { avatar: '' }))
})

it('shows visible errors for non-PNG and oversized files before sending a request', async () => {
  const fetcher = vi.fn()
  stubAvatarRequests(fetcher)
  const { input } = picker()
  fireEvent.change(input, { target: { files: [new File(['gif'], 'image.gif', { type: 'image/gif' })] } })
  await waitFor(() => expect(screen.getByRole('alert').textContent).toBe(zh.memberAvatarPngError))
  fireEvent.change(input, { target: { files: [new File([new Uint8Array(10 * 1024 * 1024 + 1)], 'huge.png', { type: 'image/png' })] } })
  await waitFor(() => expect(screen.getByRole('alert').textContent).toBe(zh.memberAvatarSizeError))
  expect(fetcher).not.toHaveBeenCalled()
})

it('shows a refused avatar without closing the picker', async () => {
  const { container } = renderCard(member, { updateMember: vi.fn(async () => { throw new Error('头像不能超过 256KB') }) })
  openPicker(container)
  fireEvent.click(screen.getByTitle(zh.memberAvatarNone))
  await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('头像不能超过 256KB'))
  expect(screen.getByRole('radiogroup')).toBeTruthy()
})
