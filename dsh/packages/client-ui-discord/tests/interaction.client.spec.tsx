// @vitest-environment jsdom
import { readdirSync, readFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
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

  // #3087: the overlay is a background-image, and a component `background` shorthand resets it.
  // The hover/active rules must outweigh one-class component rules, and no control may bring its
  // own copy of the generic hover fill back.
  it('hover and active overlays outrank component background shorthands', () => {
    for (const state of ['hover', 'active']) {
      const block = sharedCss.split(/\n\n/).find(rule => rule.includes(`button:not(:disabled):not([aria-disabled='true']):${state}`))
      expect(block, state).toBeDefined()
      expect(block).toMatch(/^:is\(\.bh-interaction-scope, \[data-dc-scheme\]\) :is\(/)
      expect(block).toContain('background-image')
    }
  })

  it('no control repeats the generic hover fill in its own stylesheet', () => {
    const root = resolve(import.meta.dirname, '../src/client')
    const sheets = (readdirSync(root, { recursive: true }) as string[]).filter(name => name.endsWith('.module.css'))
    expect(sheets.length).toBeGreaterThan(2)
    // Not controls, so the shared control overlay does not reach them: message rows and the devices link.
    const rows = /^\.message:hover$|^\.devices:hover$/
    const repeats: string[] = []
    for (const name of sheets) {
      const css = readFileSync(join(root, name), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')
      for (const rule of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
        if (!/background(?:-color)?:[^;]*--dsw-alias-interactive-bg-hover\b(?!-)/.test(rule[2]!)) continue
        for (const selector of rule[1]!.split(',').map(part => part.trim())) {
          if (selector.includes(':hover') && !rows.test(selector)) repeats.push(`${name}: ${selector}`)
        }
      }
    }
    expect(repeats).toEqual([])
  })
})
