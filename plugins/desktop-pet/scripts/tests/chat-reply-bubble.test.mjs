import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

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
