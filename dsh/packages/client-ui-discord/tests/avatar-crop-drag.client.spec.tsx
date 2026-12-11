// @vitest-environment jsdom
// #3226: the avatar crop dialog moves by its title bar, stays inside the window, and never mixes that
// drag up with dragging the picture inside the crop frame.
import { cleanup, fireEvent, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { openPicker, renderCard } from './helpers/member-card.tsx'
import { zh } from '../src/client/locales.ts'
import { resetAvatarStyleForTest } from '../src/client/avatar-style.ts'

const member = { id: 'coder', name: 'Coder', kind: 'dsh' as const, online: true, avatar: 'upload:coder.png' }
// jsdom has no layout: the dialog is a 460×400 box centered in the window, moved by its translate.
const DIALOG_W = 460 // 沿用 .dialog 的 width: min(460px, 100%)
const DIALOG_H = 400 // 测试假定的框高，只用来算夹边
const FRAME = 256 // 沿用 .avatarCropFrame 的 width: min(256px, 100%)
const view = { width: window.innerWidth, height: window.innerHeight }

function resizeTo(width: number, height: number) {
  Object.defineProperty(window, 'innerWidth', { value: width, configurable: true })
  Object.defineProperty(window, 'innerHeight', { value: height, configurable: true })
  fireEvent(window, new Event('resize'))
}

beforeEach(() => {
  for (const name of ['setPointerCapture', 'releasePointerCapture'] as const) {
    Object.defineProperty(HTMLElement.prototype, name, { value: vi.fn(), configurable: true, writable: true })
  }
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
    let left = 0, top = 0, width = FRAME, height = FRAME
    if (this.getAttribute('role') === 'dialog') {
      const [, x = '0', y = '0'] = /translate\((-?[\d.]+)px, (-?[\d.]+)px\)/.exec(this.style.transform) ?? []
      width = DIALOG_W; height = DIALOG_H
      left = (window.innerWidth - width) / 2 + Number(x); top = (window.innerHeight - height) / 2 + Number(y)
    }
    return { left, top, width, height, right: left + width, bottom: top + height, x: left, y: top, toJSON() {} } as DOMRect
  })
})
afterEach(() => {
  cleanup(); resetAvatarStyleForTest(); vi.restoreAllMocks(); vi.unstubAllGlobals()
  Object.defineProperty(window, 'innerWidth', { value: view.width, configurable: true })
  Object.defineProperty(window, 'innerHeight', { value: view.height, configurable: true })
})

async function openCrop() {
  vi.stubGlobal('fetch', () => Promise.resolve({ ok: true, json: async () => ({ data: { avatar_style: 'brand' }, member }) }))
  vi.stubGlobal('Image', class {
    naturalWidth = 800; naturalHeight = 400; onload?: () => void; url = ''
    get src() { return this.url }
    set src(value: string) { this.url = value; queueMicrotask(() => this.onload?.()) }
  })
  vi.stubGlobal('URL', { createObjectURL: vi.fn(() => 'blob:crop'), revokeObjectURL: vi.fn() })
  const { container } = renderCard(member)
  fireEvent.change(openPicker(container), { target: { files: [new File([new Uint8Array(16)], 'source', { type: 'image/png' })] } })
  const dialog = await screen.findByRole('dialog', { name: zh.memberAvatarCrop })
  return {
    dialog,
    title: screen.getByRole('heading', { name: zh.memberAvatarCrop }),
    frame: dialog.querySelector<HTMLElement>('[aria-label]')!,
    picture: () => dialog.querySelector('img')!.style,
  }
}

function drag(element: HTMLElement, from: [number, number], to: [number, number]) {
  const at = ([clientX, clientY]: [number, number]) => ({ button: 0, isPrimary: true, pointerId: 1, clientX, clientY })
  fireEvent.pointerDown(element, at(from))
  fireEvent.pointerMove(element, at(to))
  fireEvent.pointerUp(element, at(to))
}

it('#3226 drags the dialog by its title bar without moving the picture', async () => {
  const { dialog, title, picture } = await openCrop()
  expect(dialog.style.transform).toBe('translate(0px, 0px)')
  const before = { left: picture().left, top: picture().top }
  drag(title, [300, 200], [400, 250])
  expect(dialog.style.transform).toBe('translate(100px, 50px)')
  expect({ left: picture().left, top: picture().top }).toEqual(before)
})

it('#3226 keeps the dragged dialog inside the window, 16px from each edge', async () => {
  const { dialog, title } = await openCrop()
  // 1024×768 (jsdom): centered at left 282, top 184; right edge stops at 1024-16, top edge at 16.
  drag(title, [300, 200], [5300, -4800])
  expect(dialog.style.transform).toBe('translate(266px, -168px)')
  drag(title, [300, 200], [-4700, 5200])
  expect(dialog.style.transform).toBe('translate(-266px, 168px)')
})

it('#3226 dragging the picture pans the crop and leaves the dialog where it is', async () => {
  const { dialog, frame, picture } = await openCrop()
  expect(picture().left).toBe('-50%')
  // 400px of source in a 256px frame: 64px right is 100 source px.
  drag(frame, [100, 100], [164, 100])
  expect(picture().left).toBe('-25%')
  expect(dialog.style.transform).toBe('translate(0px, 0px)')
})

it('#3226 pulls the dialog back inside after the window shrinks, and centers it when the window is narrower', async () => {
  const { dialog, title } = await openCrop()
  drag(title, [300, 200], [5300, -4800])
  expect(dialog.style.transform).toBe('translate(266px, -168px)')
  // 700×500 (验收标准 4：800×600 以下): centered at left 120, top 50.
  resizeTo(700, 500)
  expect(dialog.style.transform).toBe('translate(104px, -34px)')
  // Narrower than the dialog: no position keeps both edges in, so it centers.
  resizeTo(400, 500)
  expect(dialog.style.transform).toBe('translate(0px, -34px)')
})
