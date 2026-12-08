import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { runInNewContext } from 'node:vm';

test('the desktop pet shows its chat reply ahead of the completion bubble', () => {
  class PetSprite {}
  const desktopRenderer = new URL('../../runtime/electron-helper/sprite/bubble.js', import.meta.url);
  const desktopInput = new URL('../../runtime/electron-helper/sprite/input.js', import.meta.url);
  const opened = [];
  const clickHandlers = new Map();
  runInNewContext(readFileSync(desktopRenderer, 'utf8') + '\n' + readFileSync(desktopInput, 'utf8'), {
    PetSprite,
    BASE: '',
    OPEN_TARGET: 'standalone',
    ORIGIN: 'http://127.0.0.1:3080',
    URL,
    config: { menuText: { viewWorkspaceReport: 'View full report' } },
    S: { createMemeImage: () => null, getVoiceState: () => 'idle' },
    window: { __dshPetDebug: {}, petBridge: { openDshSite: (...args) => opened.push(args) } },
    document: { createElement: () => ({ addEventListener: (type, callback) => clickHandlers.set(type, callback) }) },
  });
  let displayed;
  const pet = Object.assign(new PetSprite(), {
    pet: { id: 'second-pet' },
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

  pet.whisperHasWorkspaceReport = true;
  pet.renderBubble();
  assert.equal(displayed.className, 'pet-bub-report');
  assert.equal(displayed.textContent, 'View full report');
  clickHandlers.get('click')({ stopPropagation() {} });
  assert.deepEqual(opened, [['http://127.0.0.1:3080/?chatPet=second-pet', 'chat']]);

  pet.whisperIsChatReply = false;
  pet.renderBubble();
  assert.equal(displayed.textContent, 'Task complete');
});
