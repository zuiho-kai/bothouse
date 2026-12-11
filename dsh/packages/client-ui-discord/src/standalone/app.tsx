/**
 * #2404: the channel page bothouse opens without DSH (GET /collab, dsh/collab/plugin.mjs); main.tsx
 * is the browser entry that calls mount(). It mounts
 * the same ChannelsPage the DSH plugin registers (src/client/index.ts apply), wired the way that entry wires
 * it, but with no DSH host: locale, theme and the markdown renderer are this package's own
 * (tsdown.config.ts aliases @deepseek-ai/dsh-client-ui-primitives to ./primitives.tsx for this build).
 */
import '../../../../../shared/interaction-feedback.css'
import { createElement, useSyncExternalStore } from 'react'
import { createRoot } from 'react-dom/client'
import { browserTransport, createChannelSource, type ChannelSnapshot } from '../client/channel-source.ts'
import { ChannelsPage, type ChannelsPageProps } from '../client/ChannelsPage.tsx'
import { withDesktopRail } from '../client/DesktopRailShell.tsx'
import { injectedFor } from '../client/injected.ts'
import { en, zh } from '../client/locales.ts'

type Dict = Readonly<Record<string, string>>

/** zh for a Chinese browser, en otherwise (the two dictionaries the DSH plugin registers). */
export function pickDict(language: string | undefined): Dict {
  return /^zh\b/i.test(language ?? '') ? zh : en
}

/**
 * The page's translate function: the key's text with each `{name}` filled from `values`.
 * A key the dictionary lacks shows as the key itself; a placeholder without a value stays as written.
 */
export function translator(dict: Dict): (key: string, values?: Record<string, unknown>) => string {
  return (key, values) => {
    const text = (typeof key === 'string' && Object.hasOwn(dict, key) ? dict[key] : undefined) ?? String(key ?? '')
    return text.replace(/\{(\w+)\}/g, (whole, name: string) =>
      values !== undefined && Object.hasOwn(values, name) ? String(values[name]) : whole)
  }
}

/** Mount the channel page into `root`; returns the unmount. */
export function mount(root: Element, language = globalThis.navigator?.language): () => void {
  const channels = createChannelSource(browserTransport())
  const seats = injectedFor(channels, () => false)
  const t = translator(pickDict(language))
  const { subscribe, getSnapshot } = channels.source
  const useChannels = (select: (s: ChannelSnapshot) => unknown) => select(useSyncExternalStore(subscribe, getSnapshot))
  const props = { ...seats, useChannels, t } as unknown as ChannelsPageProps
  const BotHousePage = withDesktopRail(ChannelsPage)
  const app = createRoot(root)
  app.render(createElement(BotHousePage, props))
  return () => { app.unmount(); channels.dispose() }
}
