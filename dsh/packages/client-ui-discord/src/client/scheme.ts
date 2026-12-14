// 体检 #11 (11-05「都修一下」) & #2461: syncs with host theme, ?scheme= query parameter, and DesktopShell
// postMessage/storage broadcasts so the 44px desktop rail and framed pages share Warm Stone / Obsidian Dark.
import { useSyncExternalStore } from 'react'
import './scheme.css'

export type Scheme = 'light' | 'dark'
export const SCHEME_KEY = 'dsh-channels-scheme'
export const DEFAULT_SCHEME: Scheme = 'dark'

const listeners = new Set<() => void>()
let current: Scheme | undefined
let globalsBound = false

function readQueryScheme(): Scheme | undefined {
  try {
    const q = new URLSearchParams(globalThis.location?.search ?? '').get('scheme')
    return q === 'light' || q === 'dark' ? q : undefined
  } catch {
    return undefined
  }
}

export function isDesktopEmbed(): boolean {
  try {
    return new URLSearchParams(globalThis.location?.search ?? '').get('embed') === 'desktop'
  } catch {
    return false
  }
}

function readStored(): Scheme {
  const fromQuery = readQueryScheme()
  if (fromQuery !== undefined) return fromQuery
  try {
    const raw = globalThis.localStorage?.getItem(SCHEME_KEY)
    return raw === 'dark' || raw === 'light' ? raw : DEFAULT_SCHEME
  } catch {
    return DEFAULT_SCHEME
  }
}

function ensureGlobalSync(): void {
  if (globalsBound || typeof globalThis.addEventListener !== 'function') return
  globalsBound = true
  globalThis.addEventListener('storage', (event: StorageEvent) => {
    if (event.key === SCHEME_KEY && (event.newValue === 'light' || event.newValue === 'dark')) {
      current = event.newValue
      notify()
    }
  })
  globalThis.addEventListener('message', (event: MessageEvent) => {
    const data = event.data as { type?: unknown; scheme?: unknown } | null
    if (data?.type === 'bothouse:scheme' && (data.scheme === 'light' || data.scheme === 'dark')) {
      current = data.scheme
      try { globalThis.localStorage?.setItem(SCHEME_KEY, data.scheme) } catch { /* ignore */ }
      notify()
    }
  })
}

/** The DSH host theme, when the theme service is there. */
export interface HostTheme {
  scheme(): Scheme
  set(next: Scheme): void
  subscribe(fn: () => void): () => void
}
let host: HostTheme | undefined

function notify(): void { for (const fn of listeners) fn() }

/** Follow the host theme from now on; the returned function lets go of it. */
export function bindHostTheme(next: HostTheme): () => void {
  host = next
  current = next.scheme()
  notify()
  const off = next.subscribe(() => {
    if (host !== next) return
    current = next.scheme()
    notify()
  })
  return () => {
    off()
    if (host !== next) return
    host = undefined
    current = undefined
    notify()
  }
}

export function getScheme(): Scheme {
  ensureGlobalSync()
  return current ??= readStored()
}

export function setScheme(next: Scheme): void {
  current = next
  if (host !== undefined) {
    try { host.set(next) } catch { /* host refused: keep the page's own choice */ }
  }
  try { globalThis.localStorage?.setItem(SCHEME_KEY, next) } catch { /* storage unavailable */ }
  for (const fn of listeners) fn()
}

/** Test hook: forget the cached choice so the next read goes back to storage. */
export function resetSchemeCache(): void { current = undefined }

function subscribe(fn: () => void): () => void {
  ensureGlobalSync()
  listeners.add(fn)
  return () => { listeners.delete(fn) }
}

/** Current plugin scheme; put it on every plugin root as data-dc-scheme (page and body portals). */
export function useScheme(): Scheme { return useSyncExternalStore(subscribe, getScheme, getScheme) }
