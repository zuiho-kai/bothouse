import assert from 'node:assert/strict';
import childProcess from 'node:child_process';
import { writeFileSync } from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import { test, type TestContext } from 'node:test';
import { liveVoice } from './live-voice.ts';

function mockSpeech(t: TestContext, errors: Record<string, string>) {
  const calls: string[] = [];
  const mock = t.mock.method(
    childProcess,
    'execFile',
    (command: string, args: string[], _options: unknown, done: (error: Error | null) => void) => {
      calls.push(command);
      const code = errors[command];
      if (code) {
        done(Object.assign(new Error(code), { code }));
      } else {
        assert.equal(args[0], '-w');
        assert.deepEqual(args.slice(2), ['-v', 'en', '--stdin']);
        writeFileSync(args[1], Buffer.concat([Buffer.from('RIFF'), Buffer.alloc(44)]));
        done(null);
      }
      return {};
    },
  );
  syncBuiltinESMExports();
  t.after(() => {
    mock.mock.restore();
    syncBuiltinESMExports();
  });
  return calls;
}

const mac = process.platform === 'darwin';

test('livestream speech works with only eSpeak NG on PATH', { skip: mac }, async (t) => {
  const calls = mockSpeech(t, { espeak: 'ENOENT' });
  const wav = await liveVoice('Hi', new AbortController().signal);
  assert.equal(wav.toString('ascii', 0, 4), 'RIFF');
  assert.deepEqual(calls, ['espeak', 'espeak-ng']);
});

test('an existing eSpeak installation keeps its voice', { skip: mac }, async (t) => {
  const calls = mockSpeech(t, {});
  await liveVoice('Hi', new AbortController().signal);
  assert.deepEqual(calls, ['espeak']);
});

test('a denied speech process does not trigger an engine switch', { skip: mac }, async (t) => {
  const calls = mockSpeech(t, { espeak: 'EACCES' });
  await assert.rejects(liveVoice('Hi', new AbortController().signal), { code: 'EACCES' });
  assert.deepEqual(calls, ['espeak']);
});

test('missing speech engines surface the lookup failure', { skip: mac }, async (t) => {
  const calls = mockSpeech(t, { espeak: 'ENOENT', 'espeak-ng': 'ENOENT' });
  await assert.rejects(liveVoice('Hi', new AbortController().signal), { code: 'ENOENT' });
  assert.deepEqual(calls, ['espeak', 'espeak-ng']);
});
