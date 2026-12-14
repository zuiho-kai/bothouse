// #2404: the no-DSH channel page's locale — browser language picks the dictionary, {name} fills, a missing key never throws.
import { describe, expect, it } from 'vitest'
import { pickDict, translator } from '../src/standalone/app.tsx'
import { en, zh } from '../src/client/locales.ts'

describe('standalone translate', () => {
  it('picks zh for Chinese browsers and en otherwise', () => {
    expect(pickDict('zh-CN')).toBe(zh)
    expect(pickDict('zh')).toBe(zh)
    expect(pickDict('ZH-tw')).toBe(zh)
    expect(pickDict('en-US')).toBe(en)
    expect(pickDict('ja')).toBe(en)
    expect(pickDict(undefined)).toBe(en)
  })

  it('returns the dictionary text and fills only the placeholders it was given', () => {
    const t = translator({ hello: '你好 {name}，{count} 条', plain: '纯文本' })
    expect(t('plain')).toBe('纯文本')
    expect(t('hello', { name: '橘', count: 3 })).toBe('你好 橘，3 条')
    expect(t('hello', { name: '橘' })).toBe('你好 橘，{count} 条')
  })

  it('shows a missing key as the key and does not throw on undefined or prototype names', () => {
    const t = translator(zh)
    expect(t('noSuchKey')).toBe('noSuchKey')
    expect(t('toString')).toBe('toString')
    expect(() => t(undefined as unknown as string)).not.toThrow()
    expect(t(undefined as unknown as string)).toBe('')
  })
})
