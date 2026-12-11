import { fireEvent, render } from '@testing-library/react'
import { vi } from 'vitest'
import { MemberPopout } from '../../src/client/MemberPopout.tsx'
import type { ChannelMember } from '../../src/client/channel-source.ts'
import { zh } from '../../src/client/locales.ts'

const t = (key: keyof typeof zh, values?: Record<string, unknown>): string => Object.entries(values ?? {})
  .reduce((text, [name, value]) => text.replaceAll(`{${name}}`, String(value)), String(zh[key]))

/** The member card of an editable member, beside an anchor on the page. */
export function renderCard(member: ChannelMember, over: Record<string, unknown> = {}) {
  const props = {
    member, anchor: document.body.appendChild(document.createElement('button')), placement: 'side' as const, guest: false, editable: true,
    updateMember: vi.fn(async () => {}), listModels: async () => [], onMention: vi.fn(), onClose: vi.fn(), t, ...over,
  }
  return { ...render(<MemberPopout {...props as never} />), props }
}

/** Opens the card's avatar picker; returns its hidden file input. */
export function openPicker(container: HTMLElement): HTMLInputElement {
  fireEvent.click(container.querySelector('button[aria-expanded]')!)
  return container.querySelector<HTMLInputElement>('input[type="file"]')!
}
