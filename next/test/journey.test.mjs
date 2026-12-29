import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { join } from 'node:path'
import test from 'node:test'
import { journey } from '../examples/journey.mjs'

test('a late CLI result loses to the client revision and only the checked tea list reaches the original IM', async () => {
  const { result } = await journey()
  assert.equal(result, '共 2 项：绿茶、乌龙茶')
})

test('the menu CLI treats new search terms and patterns as plain text', () => {
  const cli = join(import.meta.dirname, '../examples/journey-tea.mjs')
  const search = input => execFileSync(process.execPath, [cli], { input, encoding: 'utf8', windowsHide: true }).trim()
  assert.equal(search('水'), '共 1 项：热水')
  assert.equal(search('.*'), '共 0 项：')
})
