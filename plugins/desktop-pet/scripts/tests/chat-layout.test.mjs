import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright';
import { rolldown } from 'rolldown';

const dialogPath = fileURLToPath(new URL('../../src/shared/chat/dialog.ts', import.meta.url));
let browser;
let script;

before(async () => {
  const bundle = await rolldown({ input: dialogPath, platform: 'browser' });
  try {
    const { output } = await bundle.generate({ format: 'iife', name: 'Chat' });
    script = output[0].code;
  } finally {
    await bundle.close();
  }
  const executablePath = process.env.BOTHOUSE_TEST_CHROMIUM_PATH;
  browser = await chromium.launch(executablePath ? { executablePath } : {});
});

after(async () => {
  await browser?.close();
});

async function mount(t, clampSize, animation, y = 170) {
  const page = await browser.newPage({ viewport: { width: 510, height: 360 } });
  t.after(() => page.close());
  await page.addScriptTag({ content: script });
  await page.evaluate(
    ({ size, animation, y }) => {
      window.Chat.mountChatDialog({
        petId: 'main',
        text: { chatFailed: 'Send failed. ', chatError: 'Error. ' },
        surface: 'desktop',
        x: 265,
        y,
        clamp: { x: 26, y: 18, ...size },
        ...(animation ? { desktopAnchor: () => animation } : {}),
      });
    },
    { size: clampSize, animation, y },
  );
  return { page, dialog: page.locator('.dsh-pet-chat'), input: page.locator('.dsh-pet-chat-input') };
}

async function settled(page) {
  await page.evaluate(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
}

test('a growing desktop composer stays inside the visible window', async (t) => {
  const { page, dialog, input } = await mount(t, { w: 430, h: 270 });
  const end = 26 + 430 - 4;
  const before = await dialog.boundingBox();
  assert.ok(before.x + before.width <= end);
  await input.fill('What is that going on about? Please tell me everything you found.');
  await settled(page);
  const after = await dialog.boundingBox();
  assert.ok(after.width > before.width);
  assert.ok(after.x + after.width <= end, 'typing must not move the right edge out of view');
});

test('a narrow desktop work area wraps the draft and keeps the controls reachable', async (t) => {
  const { page, dialog, input } = await mount(t, { w: 194, h: 155 });
  await input.fill('Keep all of this message available. '.repeat(45));
  await settled(page);
  const box = await dialog.boundingBox();
  assert.ok(box.x >= 30 && box.x + box.width <= 216, 'fits the narrower width');
  assert.ok(box.y >= 22 && box.y + box.height <= 169, 'fits the shorter height');
  const actions = await page.locator('.dsh-pet-chat-actions').boundingBox();
  assert.ok(actions.y + actions.height <= box.y + box.height, 'controls remain within the panel');
  assert.ok(await input.evaluate((el) => el.scrollHeight > el.clientHeight), 'the whole draft can be scrolled');
});

test('desktop chat uses a fixed width beside the animation and scrolls long drafts', async (t) => {
  const animation = { left: 66, top: 139, right: 247, bottom: 261 };
  const { page, dialog, input } = await mount(t, { w: 430, h: 270 }, animation);
  const before = await dialog.boundingBox();
  assert.ok(before.x >= animation.right + 4, 'opens clear of the animation');
  assert.ok(before.x + before.width <= 452, 'width is capped by the visible space on the right');

  const draft = 'Long draft with no spaces: ' + 'j'.repeat(1700);
  await input.fill(draft);
  await settled(page);
  const after = await dialog.boundingBox();
  assert.deepEqual([after.x, after.y, after.width], [before.x, before.y, before.width]);
  assert.ok(after.y + after.height <= 284);
  assert.equal(await input.inputValue(), draft);
  assert.ok(await input.evaluate((el) => el.scrollHeight > el.clientHeight));
  const actions = await page.locator('.dsh-pet-chat-actions').boundingBox();
  assert.ok(actions.y + actions.height <= after.y + after.height);
});

test('desktop chat opens on the left when the pet is near the right edge', async (t) => {
  const animation = { left: 236, top: 139, right: 431, bottom: 261 };
  const { page, dialog, input } = await mount(t, { w: 430, h: 270 }, animation);
  const before = await dialog.boundingBox();
  assert.ok(before.x >= 30 && before.x + before.width <= animation.left - 4);
  await input.fill('The composer stays where it opened. '.repeat(20));
  await settled(page);
  const after = await dialog.boundingBox();
  assert.deepEqual([after.x, after.y, after.width], [before.x, before.y, before.width]);
});

test('desktop chat keeps its opening height beside a wide animation near the bottom', async (t) => {
  const animation = { left: 155, top: 155, right: 409, bottom: 282 };
  const y = 230;
  const { page, dialog, input } = await mount(t, { w: 430, h: 270 }, animation, y);
  const before = await dialog.boundingBox();
  await input.fill('Keep every word visible by scrolling. '.repeat(45));
  await settled(page);
  const after = await dialog.boundingBox();
  assert.deepEqual([after.x, after.y, after.width], [before.x, before.y, before.width]);
  assert.equal(after.y, y);
  assert.ok(after.x + after.width <= animation.left - 4);
  assert.ok(after.y + after.height <= 284);
  assert.ok(await input.evaluate((el) => el.scrollHeight > el.clientHeight));
});

test('the desktop composer scrolls after three lines even when the window is tall', async (t) => {
  const { page, dialog, input } = await mount(
    t,
    { w: 430, h: 330 },
    {
      left: 66,
      top: 139,
      right: 247,
      bottom: 261,
    },
  );
  const before = await dialog.boundingBox();
  const draft = 'j'.repeat(160);
  await input.fill(draft);
  await settled(page);
  const after = await dialog.boundingBox();
  assert.deepEqual([after.x, after.y, after.width], [before.x, before.y, before.width]);
  const height = await input.evaluate((el) => {
    const css = getComputedStyle(el);
    return {
      actual: el.clientHeight,
      max: 3 * parseFloat(css.lineHeight) + parseFloat(css.paddingTop) + parseFloat(css.paddingBottom),
      scroll: el.scrollHeight,
    };
  });
  assert.ok(height.actual <= Math.ceil(height.max), 'the input is capped at three lines');
  assert.ok(height.scroll > height.actual, 'the rest of the draft scrolls');
  await input.press('Control+End');
  assert.equal(await input.evaluate((el) => el.selectionEnd), draft.length);
  assert.equal(await input.inputValue(), draft);
  const actions = await page.locator('.dsh-pet-chat-actions').boundingBox();
  assert.ok(actions.y + actions.height <= after.y + after.height);
});

test('the desktop menu opens a wider composer close to the visible pet body', async (t) => {
  const page = await browser.newPage({ viewport: { width: 980, height: 400 }, deviceScaleFactor: 2 });
  t.after(() => page.close());
  await page.addScriptTag({ content: script });
  await page.evaluate(() => {
    window.PetSprite = class {};
    window.S = { ...window.Chat, setVoiceBase() {} };
    window.BASE = '';
    window.config = { menuText: { chatFailed: 'Send failed. ', chatError: 'Error. ' } };
    window.__dshPetDebug = {};
  });
  await page.addScriptTag({
    path: fileURLToPath(new URL('../../runtime/electron-helper/sprite/menu.js', import.meta.url)),
  });
  await page.evaluate(() => {
    const pet = Object.assign(new window.PetSprite(), {
      pet: { id: 'main' },
      hit: { getBoundingClientRect: () => ({ left: 90, right: 220, top: 120, bottom: 280 }) },
      videoA: { getBoundingClientRect: () => ({ left: 0, right: 370, top: 62, bottom: 287 }) },
      visibleClampRect: () => ({ x: 0, y: 0, w: 900, h: 390 }),
      syncInputBusy() {},
      setInteractive() {},
    });
    pet.showChatFromMenu();
  });
  const dialog = page.locator('.dsh-pet-chat');
  const before = await dialog.boundingBox();
  assert.equal(before.x, 226, 'allow six CSS pixels beyond the pet body');
  assert.equal(before.y, 126);
  assert.equal(before.width, 420);
  await dialog.locator('textarea').fill('j'.repeat(900));
  await settled(page);
  const after = await dialog.boundingBox();
  assert.deepEqual([after.x, after.y, after.width], [before.x, before.y, before.width]);
});

test('desktop drafts show a scrollbar only when they overflow and hide it when cleared', async (t) => {
  const { page, input } = await mount(t, { w: 430, h: 330 }, { left: 66, right: 247 });
  await page.evaluate(() => {
    document.documentElement.style.zoom = '1.25';
  });
  await settled(page);
  const overflow = () =>
    input.evaluate((el) => ({
      scrollbar: getComputedStyle(el).overflowY,
      height: el.clientHeight,
      content: el.scrollHeight,
    }));
  assert.equal((await overflow()).scrollbar, 'hidden', 'empty input has no scrollbar');
  await input.fill('Short draft');
  assert.equal((await overflow()).scrollbar, 'hidden', 'one line has no scrollbar');
  await input.fill('Long draft '.repeat(130));
  const long = await overflow();
  assert.equal(long.scrollbar, 'auto');
  assert.ok(long.content > long.height);
  await input.fill('');
  assert.equal((await overflow()).scrollbar, 'hidden', 'clearing the input hides the scrollbar again');
});
