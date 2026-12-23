// @vitest-environment jsdom
import { createElement } from 'react'
import { act, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '../src/standalone/app.tsx'
import { en, zh } from '../src/client/locales.ts'

vi.mock('../src/client/channel-source.ts', () => ({
  browserTransport: () => ({}),
  createChannelSource: () => ({ source: {}, dispose: vi.fn() }),
}))
vi.mock('../src/client/injected.ts', () => ({ injectedFor: () => ({}) }))
vi.mock('../src/client/DesktopRailShell.tsx', () => ({ withDesktopRail: (Page: unknown) => Page }))
vi.mock('../src/client/ChannelsPage.tsx', () => ({
  ChannelsPage: ({ t }: { t: (key: string) => string }) =>
    createElement('label', null, t('channelSettings'), createElement('input')),
}))

afterEach(() => window.localStorage.removeItem('cc_lang'))

describe('standalone interface language', () => {
  it('honors saved language on mount and updates copy without losing a draft', async () => {
    const root = document.createElement('div')
    window.localStorage.setItem('cc_lang', 'en')
    const unmount = mount(root, 'zh-CN')
    try {
      await waitFor(() => expect(root.textContent).toBe(en.channelSettings))
      expect(document.title).toBe('bothouse · ' + en.desktopChannels)
      const draft = root.querySelector('input')!
      draft.value = 'draft'

      await act(async () => {
        window.localStorage.setItem('cc_lang', 'zh-TW')
        window.dispatchEvent(new StorageEvent('storage', { key: 'cc_lang', newValue: 'zh-TW', storageArea: window.localStorage }))
      })
      expect(root.textContent).toBe(zh.channelSettings)
      expect(document.title).toBe('bothouse · ' + zh.desktopChannels)
      expect(document.documentElement.lang).toBe('zh')
      expect(root.querySelector('input')).toBe(draft)
      expect(draft.value).toBe('draft')
    } finally {
      await act(async () => unmount())
    }
  })
})
