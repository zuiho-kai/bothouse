// @vitest-environment jsdom
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

const sharedCss = readFileSync(resolve(import.meta.dirname, '../../../../shared/interaction-feedback.css'), 'utf8')
const clientIndex = readFileSync(resolve(import.meta.dirname, '../src/client/index.ts'), 'utf8')
const standaloneApp = readFileSync(resolve(import.meta.dirname, '../src/standalone/app.tsx'), 'utf8')
const guideCss = readFileSync(resolve(import.meta.dirname, '../src/client/guide/Guide.module.css'), 'utf8')
const cliRow = readFileSync(resolve(import.meta.dirname, '../src/client/guide/CliRow.tsx'), 'utf8')
const guideViews = readFileSync(resolve(import.meta.dirname, '../src/client/guide/GuideViews.tsx'), 'utf8')

describe('shared interaction feedback layer', () => {
  it('defines control states, transitions and async feedback in one stylesheet', () => {
    for (const marker of [
      '--bh-control-hover-overlay',
      '--bh-control-active-overlay',
      ':focus-visible',
      '[aria-disabled',
      '.bh-motion-popover',
      '.bh-motion-modal',
      '.bh-motion-sheet',
      '.bh-motion-collapse',
      '.bh-spinner',
      '.bh-feedback',
      'prefers-reduced-motion',
    ]) expect(sharedCss).toContain(marker)
  })

  it('is loaded by both the DSH plugin entry and the standalone channel page', () => {
    expect(clientIndex).toContain('shared/interaction-feedback.css')
    expect(standaloneApp).toContain('shared/interaction-feedback.css')
  })

  it('guide buttons reuse the channel buttons instead of a second primary/secondary family', () => {
    expect(cliRow).toContain('pageCss.primaryButton')
    expect(cliRow).toContain('pageCss.secondaryButton')
    expect(guideViews).toContain('pageCss.secondaryButton')
    expect(cliRow).not.toMatch(/css\.(?:primary|secondary)\b/)
    expect(guideViews).not.toMatch(/css\.(?:primary|secondary)\b/)
    expect(guideCss).not.toMatch(/\.primary\s*,|\.primary\s*\{|\.secondary\s*,|\.secondary\s*\{/)
  })
})
