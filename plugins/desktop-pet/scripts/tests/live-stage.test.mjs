import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright';
import { rolldown } from 'rolldown';

const asset = (path) => new URL('../../assets/' + path, import.meta.url);

test('only the selected stage pet renders the thinking WebM, then resumes idle', { timeout: 20000 }, async (t) => {
  const bundle = await rolldown({
    input: fileURLToPath(new URL('../../src/client/overlay.ts', import.meta.url)),
    platform: 'browser',
  });
  t.after(() => bundle.close());
  const { output } = await bundle.generate({ format: 'iife' });
  const executablePath = process.env.BOTHOUSE_TEST_CHROMIUM_PATH;
  const browser = await chromium.launch(executablePath ? { executablePath } : {});
  t.after(() => browser.close());
  const page = await browser.newPage();
  page.setDefaultTimeout(5000);
  const clips = {
    idle: readFileSync(asset('roles/jingyu/idle.webm')),
    think: readFileSync(asset('roles/jingyu/think.webm')),
  };
  await page.route('**/*', (route) => {
    const path = new URL(route.request().url()).pathname;
    if (path === '/live') return route.fulfill({ path: fileURLToPath(asset('overlay/index.html')) });
    if (path === '/overlay.css') return route.fulfill({ path: fileURLToPath(asset('overlay/style.css')) });
    if (path === '/overlay.js') return route.fulfill({ body: output[0].code, contentType: 'text/javascript' });
    const clip = path.split('/').pop().split('.')[0];
    return Object.hasOwn(clips, clip) ? route.fulfill({ body: clips[clip], contentType: 'video/webm' }) : route.abort();
  });
  // Drive the built player with deterministic cues and let Chromium decode the real assets.
  await page.addInitScript(() => {
    window.streams = new Map();
    window.EventSource = class {
      constructor(url) {
        window.streams.set(new URL(url, location.href).searchParams.get('pet'), this);
      }
      close() {}
    };
    window.send = (pet, cue) => window.streams.get(pet).onmessage({ data: JSON.stringify(cue) });
  });
  await page.goto('http://localhost/live?pets=main,other');
  await page.evaluate(() => {
    for (const id of ['main', 'other'])
      window.send(id, {
        type: 'start',
        actor: { id, assetRoot: id, animations: { idle: ['idle'], events: { workStatus: ['think'] } } },
      });
  });
  const front = async (index) => {
    const video = page.locator('.live-actor').nth(index).locator('video.is-front');
    await video.waitFor();
    return video.evaluate((el) => el.currentSrc);
  };
  const main = await front(0);
  const other = await front(1);
  let previous = main;
  for (const active of [true, false]) {
    await page.evaluate((active) => window.send('main', { type: 'thinking', active }), active);
    await page.waitForFunction((prev) => {
      const v = document.querySelector('.live-actor video.is-front');
      return v && v.currentSrc !== prev && v.videoWidth > 0 && v.currentTime > 0 && !v.paused;
    }, previous);
    previous = await front(0);
    const bytes = await page.evaluate(async (url) => (await (await fetch(url)).blob()).size, previous);
    assert.equal(bytes, clips[active ? 'think' : 'idle'].length);
    assert.equal(await front(1), other);
  }
});
