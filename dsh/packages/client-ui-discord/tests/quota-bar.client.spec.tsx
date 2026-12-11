// @vitest-environment jsdom
// #3116: the bottom quota bar no longer shrugs 「未知」 at everyone — a member whose CLI
// needs login says so, one that simply has not been measured yet says 用过后显示, and the
// internal cli type never poses as the model name.
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, it } from 'vitest'
import { QuotaBar } from '../src/shared/QuotaBar.tsx'
import { zh } from '../src/client/locales.ts'

afterEach(cleanup)

const t = (key: keyof typeof zh, values?: Record<string, unknown>): string => Object.entries(values ?? {})
  .reduce((text, [name, value]) => text.replaceAll('{' + name + '}', String(value)), String(zh[key]))

it('#3116 a member whose CLI is not logged in reads 登录后显示, not 未知', () => {
  render(<QuotaBar t={t} entries={[{ id: 'ju', name: '橘', needsLogin: true }]} />)
  expect(screen.getByText(zh.quotaNeedLogin)).toBeTruthy()
  expect(screen.queryByText(zh.quotaUnknown)).toBeNull()
})

it('#3116 a logged-in member without measurements yet reads 用过后显示, not 未知', () => {
  render(<QuotaBar t={t} entries={[{ id: 'ju', name: '橘' }]} />)
  expect(screen.getByText(zh.quotaAfterUse)).toBeTruthy()
  expect(screen.queryByText(zh.quotaUnknown)).toBeNull()
})

it('#3116 the standing 悬停查看详情 hint is gone and a measured quota still shows its percent', () => {
  render(<QuotaBar t={t} entries={[{ id: 'ju', name: '橘', quota: { windows: [{ used_percent: 40 }] } as never, tightest: { used_percent: 40 }, left: 60 }]} />)
  expect(screen.getByText('60%')).toBeTruthy()
  expect(screen.queryByText((zh as Record<string, string>).quotaHoverHint ?? 'absent-key')).toBeNull()
})
