// @vitest-environment jsdom
// #2352: plain-http phone pages have no navigator.clipboard; copy must still work.
import { afterEach, expect, it, vi } from 'vitest'
import { copyText } from '../src/client/clipboard.ts'

afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks() })

it('falls back to selecting a non-readonly textarea when the page has no clipboard API', async () => {
  vi.stubGlobal('navigator', {})
  let copied = ''
  const exec = vi.fn(() => { const ta = document.activeElement as HTMLTextAreaElement; copied = ta.value.slice(ta.selectionStart, ta.selectionEnd); expect(ta.readOnly).toBe(false); return true })
  Object.defineProperty(document, 'execCommand', { value: exec, configurable: true })
  await expect(copyText('手机上复制')).resolves.toBe(true)
  expect(exec).toHaveBeenCalledWith('copy')
  expect(copied).toBe('手机上复制')
  expect(document.querySelector('textarea')).toBeNull()
})

it('uses the clipboard API when the page has one', async () => {
  const writeText = vi.fn(async () => {})
  vi.stubGlobal('navigator', { clipboard: { writeText } })
  await expect(copyText('x')).resolves.toBe(true)
  expect(writeText).toHaveBeenCalledWith('x')
})
