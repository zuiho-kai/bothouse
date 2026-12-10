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
  let displayed;
  const pet = Object.assign(new PetSprite(), {
    pet: {},
    bubble: {
      classList: { toggle() {}, add() {} },
      get textContent() {
        return displayed?.textContent ?? '';
      },
      appendChild(line) {
        displayed = line;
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
  assert.equal(displayed.textContent, '2');
  assert.equal(displayed.className, 'pet-bub-text');

  pet.whisperReplyDetails = 'model · out 12';
  pet.renderBubble();
  assert.equal(displayed.className, 'pet-bub-reply-details');
  assert.equal(displayed.textContent, 'model · out 12');
  pet.pet.replyDetailsEnabled = false;
  pet.renderBubble();
  assert.equal(displayed.className, 'pet-bub-text');
  assert.equal(displayed.textContent, '2');

  pet.whisperIsChatReply = false;
  pet.renderBubble();
  assert.equal(displayed.textContent, 'Task complete');
});
