// @vitest-environment jsdom
// #3207 C: the approval card says in plain words what the tool will do (browser URL, app name).
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { PermissionCard, type PermissionCardData } from '../src/client/PermissionCard.tsx'
import { zh } from '../src/client/locales.ts'

afterEach(() => { cleanup() })

const t = (key: keyof typeof zh, values?: Record<string, unknown>) =>
  Object.entries(values ?? {}).reduce((text, [name, value]) => text.replaceAll(`{${name}}`, String(value)), String(zh[key]))

const browserText = '⚠️ **权限请求**\n\nAgent 请求使用 **bothouse_browser_open**：\n\n```\n要用浏览器打开 https://example.com\n```'
const bashText = '⚠️ **权限请求**\n\nAgent 请求使用 **Bash**：\n\n```\nrm -rf /tmp/x\n```'
const card = (over: Partial<PermissionCardData> = {}): PermissionCardData => ({
  kind: 'permission', state: 'pending', actions: [{ decision: 'allow', label: '允许' }], ...over,
})

describe('permission card purpose (#3207 C)', () => {
  it('shows the purpose sentence of a bridge tool instead of a command block', () => {
    render(<PermissionCard messageId={1} name="DSH" text={browserText} card={card({ purpose: '要用浏览器打开 https://example.com' })} t={t} onDecide={async () => {}} fallback={<div />} />)
    expect(screen.getByText('要用浏览器打开 https://example.com')).toBeTruthy()
    expect(document.querySelector('pre')).toBeNull()
  })

  it('keeps the command block for a native CLI tool', () => {
    render(<PermissionCard messageId={1} name="Claude" text={bashText} card={card()} t={t} onDecide={async () => {}} fallback={<div />} />)
    expect(screen.getByText('rm -rf /tmp/x')).toBeTruthy()
  })

  it('still shows the purpose after the decision', () => {
    render(<PermissionCard messageId={1} name="DSH" text={browserText} card={card({ state: 'denied', purpose: '要操作「访达」' })} t={t} onDecide={async () => {}} fallback={<div />} />)
    expect(screen.getByText('要操作「访达」')).toBeTruthy()
    expect(screen.getByText(zh.permDenied)).toBeTruthy()
  })
})
