import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

test('the desktop queued reply keeps its bubble until speech completes and blocks automatic replacement', async () => {
  class PetSprite {}
  const shown = [];
  let cleared = 0;
  let finishVoice;
  const sprite = {
    pet: { id: 'main' },
    animations: { events: { whisper: ['talk'] } },
    showWhisper: (...args) => shown.push(args),
    clearWhisper: () => {
      cleared++;
    },
  };
  const context = {
    PetSprite,
    sprites: [sprite],
    BUBBLE_DURATION_MS: 10000,
    S: {
      isVoiceInputActive: () => false,
      readSay: (leaf) => leaf,
      playSayVoice: (_cue, onSpeech, signal) =>
        new Promise((resolve) => {
          assert.equal(typeof onSpeech, 'function');
          finishVoice = resolve;
          signal?.addEventListener('abort', () => resolve(false), { once: true });
        }),
      waitForReplyDisplay: async () => {},
    },
  };
  const script = new URL('../../runtime/electron-helper/events.js', import.meta.url);
  runInNewContext(readFileSync(script, 'utf8'), context);
  const first = new AbortController();
  const playback = context.playDesktopQueuedReply(
    {
      text: 'The entire answer',
      presentation: { voiceTo: 'desktop', replyDetails: 'model', replyTo: 'What happened?' },
    },
    first.signal,
  );
  assert.deepEqual(shown[0], [
    'The entire answer',
    undefined,
    undefined,
    10000,
    false,
    true,
    'model',
    'What happened?',
  ]);
  context.applySayLeaf('main', { kind: 'say', text: 'automatic whisper' });
  assert.equal(shown.length, 1);
  finishVoice(true);
  assert.equal(await playback, true);
  const second = new AbortController();
  const interrupted = context.playDesktopQueuedReply(
    {
      text: 'Second queued reply',
      presentation: { voiceTo: 'desktop' },
    },
    second.signal,
  );
  second.abort();
  assert.equal(await interrupted, false);
  assert.equal(cleared, 1);
});

test('the desktop pet shows its chat reply ahead of the completion bubble', () => {
  class PetSprite {}
  const desktopRenderer = new URL('../../runtime/electron-helper/sprite/bubble.js', import.meta.url);
  runInNewContext(readFileSync(desktopRenderer, 'utf8'), {
    PetSprite,
    BASE: '',
    S: { createMemeImage: () => null, getVoiceState: () => 'idle' },
    window: { __dshPetDebug: {} },
    document: { createElement: () => ({}) },
  });
  const displayed = [];
  const pet = Object.assign(new PetSprite(), {
    pet: {},
    bubble: {
      classList: { toggle() {}, add() {} },
      set innerHTML(_) {
        displayed.length = 0;
      },
      get textContent() {
        return displayed.map((line) => line.textContent).join('');
      },
      appendChild(line) {
        displayed.push(line);
      },
    },
    syncBubbleWindow() {},
    syncInputBusy() {},
    workClickable: () => false,
    workOn: true,
    workState: 'success',
    workText: 'Task complete',
    whisperOn: true,
    whisperView: [{ text: '2' }],
    whisperIsChatReply: true,
  });

  pet.renderBubble();
  assert.deepEqual(displayed, [{ className: 'pet-bub-text', textContent: '2' }]);

  pet.whisperReplyTo = 'What is one plus one?';
  pet.whisperReplyDetails = 'model · out 12';
  pet.renderBubble();
  assert.deepEqual(displayed, [
    { className: 'pet-bub-question-preview', textContent: 'What is one plus one?' },
    { className: 'pet-bub-text', textContent: '2' },
    { className: 'pet-bub-reply-details', textContent: 'model · out 12' },
  ]);
  pet.pet.questionPreviewEnabled = false;
  pet.renderBubble();
  assert.deepEqual(
    displayed.map((line) => line.className),
    ['pet-bub-text', 'pet-bub-reply-details'],
  );

  pet.pet.questionPreviewEnabled = true;
  pet.pet.replyDetailsEnabled = false;
  pet.renderBubble();
  assert.deepEqual(
    displayed.map((line) => line.className),
    ['pet-bub-question-preview', 'pet-bub-text'],
  );

  pet.whisperIsChatReply = false;
  pet.renderBubble();
  assert.deepEqual(displayed, [{ className: 'pet-bub-text', textContent: 'Task complete' }]);
});

test('automatic chat speech animates this desktop pet and releases the talking clip', () => {
  class PetSprite {}
  const calls = [];
  let notify;
  const pet = Object.assign(new PetSprite(), {
    pet: { id: 'main' },
    animations: { idle: ['idle'], events: { whisper: ['talk'] } },
    dragState: { active: false },
    anim: 'idle',
    showWhisper() {},
    stopMove() {},
    switchTo(name, once) {
      calls.push([name, once]);
      this.anim = name;
    },
    playOnce(name) {
      this.switchTo(name, true);
    },
    resumeWorkStatusAnim: () => false,
  });
  const renderer = new URL('../../runtime/electron-helper/events.js', import.meta.url);
  const apply = runInNewContext(readFileSync(renderer, 'utf8') + '\napplySayLeaf;', {
    PetSprite,
    sprites: [pet],
    S: {
      pick: (values) => values[0],
      pickSlot: (slot) => slot,
      readSay: (leaf) => leaf,
      playSayVoice(_cue, onSpeech) {
        notify = onSpeech;
      },
    },
  });
  apply('main', { kind: 'say', text: 'Hello', chatReply: true, voiceTo: 'desktop', anim: false });
  assert.deepEqual(calls, []);
  assert.equal(typeof notify, 'function');
  notify(true);
  notify(false);
  notify(true);
  assert.deepEqual(calls, [
    ['talk', false],
    ['idle', true],
    ['talk', false],
  ]);
  pet.anim = 'user-action';
  notify(false);
  assert.equal(pet.anim, 'user-action');
  pet.dragState.active = true;
  notify(true);
  assert.equal(pet.anim, 'user-action');
});

test('speech outranks work changes and silent desktop replies get one reaction', async () => {
  class PetSprite {}
  const clips = [];
  const pet = Object.assign(new PetSprite(), {
    pet: { id: 'main', workStatusEnabled: true },
    dragState: { active: false },
    anim: 'idle',
    workTimer: null,
    animations: { events: { whisper: ['talk'], workStatus: ['think', 'work'] }, idle: ['idle'] },
    stopMove() {},
    renderBubble() {},
    applyWhisperHold() {},
    switchTo(name) {
      this.anim = name;
      clips.push(name);
    },
    playOnce(name) {
      this.switchTo(name);
    },
    resumeWorkStatusAnim() {
      this.switchTo(this.workState === 'working' ? 'work' : 'idle');
      return true;
    },
  });
  const ctx = {
    PetSprite,
    sprites: [pet],
    BUBBLE_DURATION_MS: 1000,
    S: {
      WORK_STATUS_INDEX: { thinking: 0, working: 1 },
      pick: (v) => v[0],
      pickSlot: (v) => v,
      whisperBubbleView: () => ({}),
      isVoiceInputActive: () => false,
      playSayVoice: async () => false,
      waitForReplyDisplay: async () => {},
    },
  };
  runInNewContext(readFileSync(new URL('../../runtime/electron-helper/events.js', import.meta.url), 'utf8'), ctx);
  const speech = ctx.replySpeechAnimation(pet);
  pet.onWorkTick({ state: 'thinking' }, 1);
  speech(true);
  pet.onWorkTick({ state: 'working' }, 2);
  assert.deepEqual(clips, ['think', 'talk']);
  speech(false);
  assert.equal(pet.anim, 'work');
  for (const voiceTo of [undefined, 'desktop']) {
    await ctx.playDesktopQueuedReply(
      { text: 'sample', presentation: { anim: true, voiceTo } },
      new AbortController().signal,
    );
  }
  assert.deepEqual(clips, ['think', 'talk', 'work', 'talk', 'talk']);
});
