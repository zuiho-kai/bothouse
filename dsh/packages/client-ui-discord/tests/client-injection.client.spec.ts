// @vitest-environment jsdom
import { expect, it, vi } from 'vitest'
import * as channelSource from '../src/client/channel-source.ts'
import { apply, type ChannelsInjected } from '../src/client/index.ts'
import { fakePanelInfo } from './helpers/fake-panel-info.ts'

vi.mock('../src/client/ChannelsIcon.tsx', () => ({ ChannelsIcon: () => null }))

it.each([true, false])('injects channel actions and uses the settings shell when available=%s', (available) => {
  const createSource = vi.spyOn(channelSource, 'createChannelSource')
  let injectMain: ((actions?: { openSection: (id: string) => void }) => ChannelsInjected) | undefined
  const shellStore = { spec: {}, create: vi.fn() }
  const openSection = vi.fn()
  const cleanups: (() => void)[] = []
  const sidebarIds: string[] = []
  const mainKeys: string[] = []
  const ctx = {
    effect: (effect: () => (() => void)) => { cleanups.push(effect()) },
    locale: { register: () => () => {}, bind: () => (key: string) => key },
    slots: {
      entriesOfSlot: () => available ? [{ store: shellStore }] : [],
      subscribe: () => () => {},
      inject: (_slot: string, register: () => (() => void)) => { cleanups.push(register()) },
      register: (definition: { name: string; key?: string; id?: string; inject?: () => ChannelsInjected }) => {
        if (definition.name === 'main') mainKeys.push(definition.key!)
        if (definition.name === 'main' && definition.key === 'channels') injectMain = definition.inject
        if (definition.name === 'sidebar.panellist') sidebarIds.push(definition.id!)
        return () => {}
      },
    },
    layout: { selectPanel: vi.fn(), panelInfo: fakePanelInfo() },
  }
  try {
    apply(ctx as unknown as Parameters<typeof apply>[0])
    const channels = createSource.mock.results[0].value as ReturnType<typeof channelSource.createChannelSource>
    expect(injectMain).toBeTypeOf('function')
    // #1044: desk, bothouse panel (with the wiki galaxy) and other computers are packages of their
    // own now (dsh/packages/bothouse-embeds), each a row on the DSH Plugins page; this one is channels only.
    expect(sidebarIds).toEqual(['channels'])
    expect(mainKeys).toEqual(['channels'])
    const injected = injectMain!({ openSection })
    expect(injected.openModelSettings !== undefined).toBe(available)
    injected.openModelSettings?.()
    if (available) expect(openSection).toHaveBeenCalledWith('models')
    else expect(openSection).not.toHaveBeenCalled()
    expect(shellStore.create).not.toHaveBeenCalled()
    expect(injected.hooks.channels).toBe(channels.source)
    expect(Object.keys(injected).filter(key => key !== 'hooks' && key !== 'openModelSettings').sort())
      .toEqual(Object.keys(channels.actions).sort())
    for (const [name, action] of Object.entries(channels.actions)) {
      // #2404: `guide` is the 新手引导 / 安装 action group (an object of functions).
      expect(injected[name as keyof typeof channels.actions], name).toBeTypeOf(name === 'guide' ? 'object' : 'function')
      expect(injected[name as keyof typeof channels.actions], name).toBe(action)
    }
  } finally {
    for (const cleanup of cleanups.reverse()) cleanup()
    createSource.mockRestore()
  }
})
