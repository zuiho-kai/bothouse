import assert from 'node:assert/strict';
import { test } from 'node:test';
import { createSpeechActivity } from './speech-activity.ts';

const silence = Float32Array.of(0, 0, 0, 0);
const speech = Float32Array.of(0.03, -0.03, 0.03, -0.03);
const quietSpeech = Float32Array.of(0.015, -0.015, 0.015, -0.015);

test('silence and low-level noise do not start the talking animation', () => {
  const isSpeaking = createSpeechActivity();

  assert.equal(isSpeaking(silence, 0), false);
  assert.equal(isSpeaking(quietSpeech, 200), false);
  assert.equal(isSpeaking(silence, 400), false);
});

test('speech opens the mouth, brief gaps hold it, and sustained silence closes it', () => {
  const isSpeaking = createSpeechActivity();

  assert.equal(isSpeaking(speech, 0), true);
  assert.equal(isSpeaking(silence, 80), true);
  assert.equal(isSpeaking(speech, 95), true);
  assert.equal(isSpeaking(silence, 195), true);
  assert.equal(isSpeaking(silence, 215), false);
  assert.equal(isSpeaking(speech, 400), true);
});

test('quieter speech can sustain talking without reopening the mouth on its own', () => {
  const isSpeaking = createSpeechActivity();

  assert.equal(isSpeaking(speech, 0), true);
  assert.equal(isSpeaking(quietSpeech, 100), true);
  assert.equal(isSpeaking(quietSpeech, 200), true);
  assert.equal(isSpeaking(silence, 320), false);
  assert.equal(isSpeaking(quietSpeech, 340), false);
  assert.equal(createSpeechActivity()(silence, 340), false);
});
