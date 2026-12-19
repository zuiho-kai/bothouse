import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import test from 'node:test'
import { fileReview } from '../examples/file-review.mjs'

test('paired workers review a matching file and reject an equal-size change before review', { timeout:60000 }, async () => {
  const report = await fileReview()
  const { match, mismatch, models, checks } = report
  const sha256 = n => createHash('sha256').update('function seats(n) { return n + ' + n + ' }\n').digest('hex')
  assert.deepEqual(match.files, [
    { file:'entry.js', bytes:35, sha256:sha256(1) },
    { file:'copy.js', bytes:35, sha256:sha256(1) },
  ])
  assert.deepEqual(mismatch.files, [match.files[0], { ...match.files[1], sha256:sha256(2) }])
  assert.deepEqual(match.events, ['draft claim','draft deliver','review-0 claim','review-0 deliver'])
  assert.deepEqual(mismatch.events, ['draft claim','draft deliver','review-0 claim','review-0 fail'])
  for (const [round, count] of [[match,2], [mismatch,1]]) {
    assert.deepEqual(round.tasks.map(t => t.id), ['draft','review-0'])
    for (const [i, task] of round.tasks.slice(0, count).entries()) {
      assert.equal(task.status, 'done', task.error)
      assert.equal(task.progress, 100)
      assert.equal(task.results.length, 1)
      assert.match(task.results[0], /本机固定检查通过。/)
      assert.ok(task.results[0].includes(round.files[i].file + ' · 35 字节 · SHA-256 ' + sha256(1)))
      assert.equal(task.error, '')
    }
  }
  assert.match(match.notice, /已收到 2\/2 项回复，待你核对[\s\S]*与初稿一致/)
  const failed = mismatch.tasks[1]
  assert.equal(failed.status, 'failed')
  assert.equal(failed.progress, 0)
  assert.deepEqual(failed.results, [])
  assert.match(failed.error, /与初稿不一致/)
  for (const { sha256 } of mismatch.files) assert.ok(failed.error.includes(sha256))
  assert.ok(mismatch.notice.includes(failed.error))
  assert.match(mismatch.notice, /执行失败.*#review-0 v2/)
  assert.doesNotMatch(mismatch.notice, /已收到 2\/2 项回复|已交付|检查通过/)
  assert.deepEqual(models, ['draft','review','draft'])
  assert.deepEqual(checks, [
    { file:'entry.js', code:0 }, { file:'copy.js', code:0 }, { file:'entry.js', code:0 },
  ])
  assert.doesNotMatch(JSON.stringify(report), /bothouse-review-|function seats|token|Bearer|workspace/i)
})
