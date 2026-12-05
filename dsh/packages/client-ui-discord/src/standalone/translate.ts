/**
 * #2404: the standalone channel page has no DSH locale service. It picks the panel's own
 * dictionaries (client/locales.ts) by the browser language and fills `{name}` placeholders the way
 * the DSH locale does; a missing key shows the key, never throws.
 */
import { en, zh } from '../client/locales.ts'

/** zh for a Chinese browser, en otherwise. */
export function pickDictionary(language: string | undefined): Record<string, string> {
  return /^zh\b/i.test(language ?? '') ? zh : en
}

/** Translate function for ChannelsPage's `t` prop. */
export function translator(dict: Record<string, string>): (key: string, params?: Record<string, unknown>) => string {
  return (key, params) => String(dict[key] ?? key ?? '')
    .replace(/\{(\w+)\}/g, (whole, name: string) => (params !== undefined && name in params ? String(params[name]) : whole))
}
