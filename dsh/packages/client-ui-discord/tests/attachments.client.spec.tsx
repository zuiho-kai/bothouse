// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { AttachmentList } from '../src/client/Attachments.tsx'
import { attachmentUrl } from '../src/client/channel-source.ts'
import { zh } from '../src/client/locales.ts'

const t = (key: keyof typeof zh) => String(zh[key])
const image = { id: 'photo', name: '照片.png', mime: 'image/png', size: 42 }
const copyLabel = '复制图片'
const downloadLabel = '下载'
const failure = '复制失败，请下载图片后保存或复制。'
afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.unstubAllGlobals(); vi.useRealTimers() })

function setupClipboard() {
  const write = vi.fn().mockResolvedValue(undefined)
  vi.stubGlobal('navigator', { clipboard: { write } })
  const Item = vi.fn(class { constructor(public data: Record<string, Blob | Promise<Blob>>) {} })
  vi.stubGlobal('ClipboardItem', Item)
  return { write, Item }
}
function show(attachment = image) { return render(<AttachmentList attachments={[attachment]} t={t} />) }

it('offers a named download link with new-tab fallback and keeps the image preview', () => {
  show()
  const link = screen.getByRole('link', { name: downloadLabel })
  expect(link.getAttribute('href')).toBe(attachmentUrl(image.id))
  expect(link.getAttribute('download')).toBe(image.name)
  expect(link.getAttribute('target')).toBe('_blank')
  expect(link.textContent).toBe(downloadLabel)
  const preview = screen.getByRole('button', { name: image.name })
  expect(preview.getAttribute('aria-haspopup')).toBe('dialog')
  expect(screen.getByRole('img', { name: image.name }).getAttribute('src')).toBe(attachmentUrl(image.id))
})

it('writes the fetched image blob to the clipboard and briefly announces success', async () => {
  vi.useFakeTimers()
  const { write, Item } = setupClipboard()
  const blob = new Blob(['image'], { type: image.mime })
  const fetcher = vi.fn().mockResolvedValue({ ok: true, blob: async () => blob })
  vi.stubGlobal('fetch', fetcher)
  show()
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: copyLabel })) })
  expect(fetcher).toHaveBeenCalledWith(attachmentUrl(image.id))
  expect(Item).toHaveBeenCalledWith({ [image.mime]: expect.any(Promise) })
  expect(write).toHaveBeenCalledWith([Item.mock.instances[0]])
  await expect(Item.mock.calls[0]![0][image.mime]).resolves.toBe(blob)
  expect(screen.getByRole('button', { name: '已复制' }).textContent).toBe('已复制')
  act(() => { vi.advanceTimersByTime(2000) })
  expect(screen.getByRole('button', { name: copyLabel })).toBeTruthy()
})

it.each(['jpeg', 'gif', 'webp'])('copies %s as PNG to a clipboard that only accepts PNG', async format => {
  const { write } = setupClipboard()
  const original = new Blob(['original'], { type: `image/${format}` })
  const png = new Blob(['converted'], { type: 'image/png' })
  const bitmap = { width: 24, height: 12, close: vi.fn() }
  const decode = vi.fn().mockResolvedValue(bitmap)
  const drawImage = vi.fn()
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, blob: async () => original }))
  vi.stubGlobal('createImageBitmap', decode)
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue({ drawImage } as unknown as CanvasRenderingContext2D)
  const encode = vi.spyOn(HTMLCanvasElement.prototype, 'toBlob').mockImplementation(function (this: HTMLCanvasElement, callback) {
    expect([this.width, this.height]).toEqual([bitmap.width, bitmap.height])
    callback(png)
  })
  write.mockImplementation(async ([item]) => {
    if (await item.data['image/png'] !== png) throw new Error('Only PNG is supported')
  })
  const attachment = { ...image, name: `photo.${format}`, mime: original.type }
  show(attachment)
  fireEvent.click(screen.getByRole('button', { name: copyLabel }))
  await screen.findByRole('button', { name: '已复制' })
  expect(decode).toHaveBeenCalledExactlyOnceWith(original)
  expect(drawImage).toHaveBeenCalledExactlyOnceWith(bitmap, 0, 0)
  expect(encode).toHaveBeenCalledExactlyOnceWith(expect.any(Function), 'image/png')
  expect(bitmap.close).toHaveBeenCalledOnce()
  expect(screen.getByRole('link', { name: downloadLabel }).getAttribute('download')).toBe(attachment.name)
})

it('starts the clipboard write before the image arrives and reports a failed decode', async () => {
  const { write } = setupClipboard()
  const original = new Blob(['broken image'], { type: 'image/jpeg' })
  let receive!: () => void
  const pendingResponse = new Promise(resolve => {
    receive = () => resolve({ ok: true, blob: async () => original })
  })
  vi.stubGlobal('fetch', vi.fn().mockReturnValue(pendingResponse))
  vi.stubGlobal('createImageBitmap', vi.fn().mockRejectedValue(new Error('Invalid image')))
  show({ ...image, mime: original.type })
  fireEvent.click(screen.getByRole('button', { name: copyLabel }))
  expect(write).toHaveBeenCalledOnce()
  receive()
  expect((await screen.findByRole('alert')).textContent).toBe(failure)
  expect(screen.getByRole('link', { name: downloadLabel })).toBeTruthy()
})

it.each(['permission', 'network', 'http', 'format'])('shows a visible error and keeps download available after %s failure', async reason => {
  const { write, Item } = setupClipboard()
  const fetcher = vi.fn().mockResolvedValue({ ok: reason !== 'http', blob: async () => new Blob(['image'], { type: image.mime }) })
  if (reason === 'permission' || reason === 'format') write.mockRejectedValue(new Error(reason))
  if (reason === 'network') fetcher.mockRejectedValue(new Error('offline'))
  vi.stubGlobal('fetch', fetcher)
  show()
  fireEvent.click(screen.getByRole('button', { name: copyLabel }))
  expect((await screen.findByRole('alert')).textContent).toBe(failure)
  const download = screen.getByRole('link', { name: downloadLabel })
  expect(download.getAttribute('download')).toBe(image.name)
  expect(download.closest('[data-copy-state]')?.getAttribute('data-copy-state')).toBe('error')
  if (reason === 'http') await expect(Item.mock.calls[0]![0]['image/png']).rejects.toThrow('Image download failed')
})

it.each(['clipboard', 'ClipboardItem'])('explains missing %s support without fetching', async missing => {
  setupClipboard()
  if (missing === 'clipboard') vi.stubGlobal('navigator', {})
  else vi.stubGlobal('ClipboardItem', undefined)
  const fetcher = vi.fn()
  vi.stubGlobal('fetch', fetcher)
  show()
  fireEvent.click(screen.getByRole('button', { name: copyLabel }))
  expect((await screen.findByRole('alert')).textContent).toBe(failure)
  expect(fetcher).not.toHaveBeenCalled()
})

it('prevents duplicate copies while pending and allows retry after failure', async () => {
  const { write } = setupClipboard()
  let reject!: (error: Error) => void
  write.mockImplementationOnce(() => new Promise((_, no) => { reject = no }))
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, blob: async () => new Blob(['image'], { type: image.mime }) }))
  show()
  fireEvent.click(screen.getByRole('button', { name: copyLabel }))
  await waitFor(() => expect(write).toHaveBeenCalledOnce())
  expect((screen.getByRole('button', { name: '复制中…' }) as HTMLButtonElement).disabled).toBe(true)
  await act(async () => { reject(new Error('denied')) })
  expect(screen.getByRole('alert')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: copyLabel }))
  await screen.findByRole('button', { name: '已复制' })
  expect(screen.queryByRole('alert')).toBeNull()
  expect(write).toHaveBeenCalledTimes(2)
})

it('keeps download and copy in native keyboard focus order', () => {
  show()
  const download = screen.getByRole('link', { name: downloadLabel })
  const copy = screen.getByRole('button', { name: copyLabel })
  expect(download.tabIndex).toBe(0)
  expect(copy.tabIndex).toBe(0)
  download.focus()
  expect(document.activeElement).toBe(download)
  copy.focus()
  expect(document.activeElement).toBe(copy)
  expect(download.compareDocumentPosition(copy) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
})

it('leaves audio and file attachments without image action buttons', () => {
  render(<AttachmentList attachments={[{ ...image, id: 'pdf', name: 'note.pdf', mime: 'application/pdf' }, { ...image, id: 'audio', name: 'voice.mp3', mime: 'audio/mpeg' }]} t={t} />)
  expect(screen.queryByRole('button', { name: copyLabel })).toBeNull()
  expect(screen.queryByRole('link', { name: downloadLabel })).toBeNull()
  expect(screen.getAllByRole('link')).toHaveLength(2)
})
