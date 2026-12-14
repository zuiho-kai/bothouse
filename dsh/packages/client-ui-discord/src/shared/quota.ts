import type { ChannelsKey } from '../client/locales.ts'
export type QuotaTranslate = (key: ChannelsKey, values?: Record<string, unknown>) => string
export interface QuotaWindow {
  readonly name?: string
  readonly label?: string
  readonly remaining_percent?: number
  readonly used_percent?: number
  readonly reset_after_seconds?: number
}
export interface Quota {
  readonly kind?: 'api'
  readonly balance?: { readonly amount: number; readonly currency: string } | null
  readonly windows?: readonly QuotaWindow[]
}
export function balanceText(quota: Quota, t: QuotaTranslate): string {
  return quota.balance ? quota.balance.currency + ' ' + quota.balance.amount.toFixed(2) : t('balanceUnknown')
}
const MINUTE = 60 // 来源：沿用 MemberQuota 的秒/分钟换算
const HOUR = 3600 // 来源：沿用 MemberQuota 的秒/小时换算
const DAY = 86400 // 来源：沿用 MemberQuota 的秒/天换算
export const LOW = 20 // 来源：沿用 MemberQuota 的低额度阈值
export const MID = 50 // 来源：沿用 MemberQuota 的中额度阈值

/** page.html fmtLeft: minutes under an hour, hours (and minutes) under a day, else days (and hours). */
export function fmtLeft(sec: number, t: QuotaTranslate): string {
  if (sec < HOUR) return t('quotaMinutes', { m: Math.max(1, Math.ceil(sec / MINUTE)) })
  if (sec < DAY) {
    const h = Math.floor(sec / HOUR)
    const m = Math.round((sec % HOUR) / MINUTE)
    return m ? t('quotaHoursMinutes', { h, m }) : t('quotaHours', { h })
  }
  const d = Math.floor(sec / DAY)
  const h = Math.round((sec % DAY) / HOUR)
  return h ? t('quotaDaysHours', { d, h }) : t('quotaDays', { d })
}

/** Percent left of one window, 0–100 (remaining_percent, else 100 − used_percent). */
export function quotaLeft(w: QuotaWindow): number {
  return Math.max(0, Math.min(100, Math.round(w.remaining_percent ?? 100 - w.used_percent!)))
}

export function measuredWindows(quota: Quota | null | undefined): readonly QuotaWindow[] {
  return (quota?.kind === 'api' ? [] : quota?.windows ?? []).filter(w => Number.isFinite(w.remaining_percent) || Number.isFinite(w.used_percent))
}

export function tightestWindow(quota: Quota | null | undefined): QuotaWindow | undefined {
  return measuredWindows(quota).reduce<QuotaWindow | undefined>((a, b) => !a || quotaLeft(b) < quotaLeft(a) ? b : a, undefined)
}
