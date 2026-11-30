// Run after npm run build: DSH_PET_ELECTRON=/path/to/Electron npm run test:ui
// Uses an isolated mock host: no DSH credentials, conversations or user config are read/written.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { readFileSync, existsSync, createReadStream } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { join, basename } from 'node:path';
import { _electron } from 'playwright';

const root = fileURLToPath(new URL('../../', import.meta.url));
const executablePath = process.env.DSH_PET_ELECTRON;

test(
  'macOS desktop: native geometry, HiDPI menu and click-through recovery',
  {
    skip: process.platform !== 'darwin' || !executablePath,
    timeout: 30000,
  },
  async (t) => {
    const source = readFileSync(join(root, 'assets/config.jsonc'), 'utf8');
    const config = JSON.parse(source.replace(/\/\*[\s\S]*?\*\//g, '').replace(/(^|[^\\:])\/\/.*$/gm, '$1'));
    config.pets = [
      {
        ...config.pets[0],
        size: 150,
        fixedEnabled: true,
        balanceEnabled: false,
        whisperEnabled: false,
        workStatusEnabled: false,
        display: 'desktop',
        position: { corner: 'top-left', marginX: 200, marginY: 0 },
      },
    ];
    const server = createServer((req, res) => {
      const path = decodeURIComponent(new URL(req.url, 'http://localhost').pathname);
      if (path.endsWith('/config')) {
        res.setHeader('content-type', 'application/json');
        res.end(JSON.stringify({ main: config }));
      } else if (path.includes('/thumb/')) {
        // bothouse fork：包里不带上游 assets/webm，拖拽和待机用默认形象对应的片段。
        const up = join(root, 'assets/webm', basename(path));
        const state = config.animations.drag.includes(basename(path, '.webm')) ? 'drag' : 'idle';
        const file = existsSync(up) ? up : join(root, 'assets/roles/maomao', state + '.webm');
        if (!existsSync(file)) {
          res.writeHead(404);
          res.end();
          return;
        }
        res.setHeader('content-type', 'video/webm');
        createReadStream(file).pipe(res);
      } else if (path.endsWith('/sound/click-duck.wav')) {
        res.setHeader('content-type', 'audio/wav');
        createReadStream(join(root, 'assets/sound/click-duck.wav')).pipe(res);
      } else if (path.endsWith('/cursor-grab.png') || path.endsWith('/cursor-grabbing.png')) {
        res.setHeader('content-type', 'image/png');
        createReadStream(join(root, 'assets/pic', basename(path))).pipe(res);
      } else {
        res.setHeader('content-type', 'application/json');
        res.end('{}');
      }
    });
    await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
    let app;
    try {
      const env = {
        ...process.env,
        DSH_PET_BRIDGE: '0',
        DSH_PET_SMOKE: '0',
        DSH_PET_CONFIG_URL: `http://127.0.0.1:${server.address().port}/dsh-pet-7340/config`,
        DSH_PET_PETS: JSON.stringify([{ id: 'main', size: 150 }]),
        DSH_PET_SCALE: '1',
      };
      delete env.ELECTRON_RUN_AS_NODE;
      app = await _electron.launch({ executablePath, args: [join(root, 'runtime/electron-helper/main.js')], env });
      const page = await app.firstWindow();
      await page.waitForFunction(() => window.__dshPetDebug?.configOk);
      await page.waitForFunction(() => document.visibilityState === 'visible');
      const rootBox = await page.locator('#root').boundingBox();
      assert.equal(rootBox.y, 0, 'the filter SVG must not offset the painted pet from native pointer coordinates');
      await app.evaluate(({ BrowserWindow, screen }) => {
        const win = BrowserWindow.getAllWindows()[0];
        const original = win.setIgnoreMouseEvents.bind(win);
        win.testIgnoring = true;
        win.setIgnoreMouseEvents = (value, options) => {
          win.testIgnoring = value;
          original(value, options);
        };
        // Control the fallback cursor deterministically without moving the user's physical pointer.
        screen.getCursorScreenPoint = () => ({ x: -9999, y: -9999 });
      });

      await t.test('Retina uses native point coordinates, menu scale remains 1x, head reaches panel top', async () => {
        const actual = await app.evaluate(({ BrowserWindow, screen }) => ({
          bounds: BrowserWindow.getAllWindows()[0].getContentBounds(),
          zoom: BrowserWindow.getAllWindows()[0].webContents.getZoomFactor(),
          focused: BrowserWindow.getAllWindows()[0].isFocused(),
          display: screen.getPrimaryDisplay().bounds,
          scale: screen.getPrimaryDisplay().scaleFactor,
        }));
        const hit = await page.locator('.pet-hit').boundingBox();
        t.diagnostic(JSON.stringify({ ...actual, hit }));
        assert.equal(actual.zoom, 1);
        assert.equal(actual.bounds.width, 300);
        assert.ok(Math.abs(actual.bounds.y + hit.y - actual.display.y) <= 1);
        assert.equal(actual.focused, false, 'starting the pet must not activate its window');
      });

      await t.test('switching idle clips keeps a decoded frame fully visible', async () => {
        await page.emulateMedia({ reducedMotion: 'no-preference' });
        await page.waitForFunction(() => {
          const front = document.querySelector('video.is-front');
          return front?.readyState >= 2 && getComputedStyle(front).opacity === '1';
        });
        const visible = await page.evaluate(`(async () => {
          const pet = sprites[0];
          const videos = [pet.videoA, pet.videoB];
          const next = videos[1 - pet.front];
          const ready = new Promise(resolve => next.addEventListener('loadeddata', resolve, { once: true }));
          pet.playOnce(pet.animations.idle[0]);
          await ready;
          for (let i = 0; i < 12; i++) {
            await new Promise(requestAnimationFrame);
            if (!videos.some(el => {
              const style = getComputedStyle(el);
              return el.readyState >= 2 && style.visibility === 'visible' && style.opacity === '1';
            })) return false;
          }
          return videos[pet.front] === next;
        })()`);
        assert.ok(visible, 'the new clip should take over with a decoded frame fully visible throughout');
      });

      await t.test('an idle pet stays painted between clips', async () => {
        await page.evaluate(() => (document.documentElement.style.backgroundColor = 'lime'));
        const painted = await app.evaluate(async ({ BrowserWindow }) => {
          const contents = BrowserWindow.getAllWindows()[0].webContents;
          const samples = [];
          contents.beginFrameSubscription((image) => {
            const bitmap = image.resize({ width: 96 }).toBitmap();
            let bodyPixels = 0;
            for (let i = 0; i < bitmap.length; i += 4) {
              if (bitmap[i + 3] > 128 && (bitmap[i] > 48 || bitmap[i + 2] > 48 || bitmap[i + 1] < 180)) bodyPixels++;
            }
            samples.push(bodyPixels);
          });
          try {
            await contents.executeJavaScript(`(async () => {
              const pet = sprites[0], videos = [pet.videoA, pet.videoB];
              const weights = pet.weights;
              let swaps = 0;
              const speedUp = (event) => { event.target.playbackRate = 8; swaps++; };
              try {
                pet.weights = { idle: 100, turn: 0, move: 0 };
                for (const video of videos) video.addEventListener('loadeddata', speedUp);
                videos[pet.front].playbackRate = 8;
                const deadline = performance.now() + 7000;
                while (swaps < 6 && performance.now() < deadline) await new Promise(requestAnimationFrame);
                if (swaps < 6) throw new Error('idle clips did not advance');
              } finally {
                pet.weights = weights;
                for (const video of videos) {
                  video.removeEventListener('loadeddata', speedUp);
                  video.playbackRate = 1;
                }
              }
            })()`);
          } finally {
            contents.endFrameSubscription();
          }
          return samples;
        });
        await page.evaluate(() => document.documentElement.style.removeProperty('background-color'));
        assert.ok(painted.length > 8 && Math.max(...painted) > 20, 'expected to capture the moving pet');
        assert.ok(Math.min(...painted) > Math.max(...painted) / 2, 'an idle frame lost the character');
      });

      await t.test('throw ceiling and negative margin retain the physical top coordinate', async () => {
        const geometry = await page.evaluate(`(() => {
        const s = sprites[0];
        const head = s.hitRect.y;
        const ceiling = s.throwSpaceOf().bounds[0].minY + head + VIEW.y;
        s.pet.position.marginY = -20;
        s.position();
        const negative = s.pos.y + head + VIEW.y;
        s.pet.position.marginY = 0;
        s.position();
        return { ceiling, negative };
      })()`);
        assert.equal(geometry.ceiling, 0);
        assert.ok(Math.abs(geometry.negative + 20) <= 1);
      });

      await t.test('the first hover activates the pet only when it reaches the character', async () => {
        const target = page.locator('.pet-hit');
        const hit = await target.boundingBox();
        const y = hit.y + hit.height / 2;
        await page.mouse.move(hit.x - 8, y);
        assert.equal(await app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].isFocused()), false);
        assert.equal(await target.evaluate((el) => getComputedStyle(el).cursor), 'default');
        await page.mouse.move(hit.x + hit.width / 2, y);
        await assertEventually(
          () => app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].isFocused()),
          'hover did not activate the native window',
        );
        await assertEventually(
          () => target.evaluate((el) => getComputedStyle(el).cursor.includes('cursor-grab.png')),
          'first hover did not switch to the hand cursor',
        );
      });

      await t.test('one body tap is silent and a burst of three plays one sound with surprise', async () => {
        await app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].webContents.setAudioMuted(true));
        const hit = await page.locator('.pet-hit').boundingBox();
        const x = hit.x + hit.width / 2;
        const y = hit.y + hit.height / 2;
        await page.mouse.click(x, y);
        await page.waitForTimeout(350);
        assert.equal(await page.evaluate('clickAudio === null'), true);
        await page.mouse.click(x, y);
        assert.equal(await page.evaluate('clickAudio === null'), true);
        await page.mouse.click(x, y);
        const startedAt = await page.evaluate('lastClickSoundAt');
        assert.ok(startedAt > 0);
        assert.equal(await page.evaluate('sprites[0].anim'), '被吓一跳');
        await page.waitForTimeout(125);
        await page.mouse.click(x, y);
        assert.equal(await page.evaluate('lastClickSoundAt'), startedAt);
        await assertEventually(() => page.evaluate('clickAudio.currentTime > 0'), 'poke sound did not play');
      });

      await t.test('body hover shows the name while head hover and a head tap keep it hidden', async () => {
        const stage = await page.locator('.pet-stage').boundingBox();
        const x = stage.x + stage.width / 2;
        const head = stage.y + stage.height / 4;
        const body = stage.y + stage.height * 0.6;
        const tip = page.locator('.pet-tooltip');
        const nameVisible = () => tip.evaluate((el) => el.classList.contains('is-on'));
        await page.mouse.move(x, body);
        assert.equal(await nameVisible(), true);
        assert.equal(await tip.textContent(), config.pets[0].name);
        await page.mouse.move(x, head);
        assert.equal(await nameVisible(), false);
        assert.equal(await page.evaluate('sprites[0].hoverBody'), true, 'head still accepts hover shortcuts');
        await page.mouse.click(x, head);
        assert.equal(await nameVisible(), false);
        await page.mouse.move(x, body);
        assert.equal(await nameVisible(), true);
        await page.mouse.move(stage.x + 2, body);
        assert.equal(await nameVisible(), false);
      });

      await t.test('menu stays below the system menu bar and closes with immediate click-through', async () => {
        // Use a larger pet so the menu fits; unlike zoom, size must not enlarge menu typography.
        await page.evaluate(`(() => {
        config.pets[0].size = 462;
        config.pets[0].position.marginY = 100;
        sprites[0].dispose();
        sprites = [new PetSprite(config.pets[0])];
        const s = sprites[0], r = s.hit.getBoundingClientRect();
        s.onContextMenu(new MouseEvent('contextmenu', {clientX:r.x+r.width/2, clientY:r.y+r.height/2}));
      })()`);
        await page.waitForSelector('.dsh-pet-menu-column');
        const metrics = await page.evaluate(`(() => {
        const s = sprites[0], menu = document.querySelector('.dsh-pet-menu-column');
        const rect = menu.getBoundingClientRect();
        return { y: s.pos.y + VIEW.y - s.margin.t + rect.y,
          font: parseFloat(getComputedStyle(menu).fontSize) };
      })()`);
        const workTop = await app.evaluate(({ screen }) => screen.getPrimaryDisplay().workArea.y);
        assert.ok(metrics.y >= workTop);
        assert.ok(metrics.font <= 16, `menu font unexpectedly doubled: ${metrics.font}`);
        const menu = await page.locator('.dsh-pet-menu-column').first().boundingBox();
        const win = await app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].getContentBounds());
        await app.evaluate(
          ({ screen }, point) => {
            screen.getCursorScreenPoint = () => point;
          },
          {
            x: win.x + menu.x + 10,
            y: win.y + menu.y + 10,
          },
        );
        await assertEventually(async () =>
          app.evaluate(({ BrowserWindow }) => !BrowserWindow.getAllWindows()[0].testIgnoring),
        );
        await app.evaluate(
          ({ screen }, point) => {
            screen.getCursorScreenPoint = () => point;
          },
          {
            x: win.x + 2,
            y: win.y + win.height - 2,
          },
        );
        await assertEventually(async () =>
          app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].testIgnoring),
        );
        assert.equal(
          await page.evaluate('sprites[0].menuOpen'),
          true,
          'transparent margin must pass through even while menu stays open',
        );
        await page.evaluate('sprites[0].closeMenu()');
        await page.waitForFunction(
          () => window.__dshPetDebug.inputBusy === false && window.__dshPetDebug.interactive === false,
        );
        await assertEventually(async () =>
          app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].testIgnoring),
        );
      });

      await t.test('chat input stays usable while its surrounding transparent area passes through', async () => {
        await page.evaluate('sprites[0].showChatFromMenu()');
        await page.waitForSelector('.dsh-pet-chat');
        const bounds = await app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].getContentBounds());
        const chat = await page.locator('.dsh-pet-chat').boundingBox();
        await app.evaluate(
          ({ screen }, p) => {
            screen.getCursorScreenPoint = () => p;
          },
          {
            x: bounds.x + chat.x + chat.width / 2,
            y: bounds.y + chat.y + chat.height / 2,
          },
        );
        await assertEventually(async () =>
          app.evaluate(({ BrowserWindow }) => !BrowserWindow.getAllWindows()[0].testIgnoring),
        );
        await page
          .locator('.dsh-pet-chat-input')
          .fill('测试输入：长文本增长后仍然可以点击聊天框，旁边的应用保持可点击。'.repeat(4));
        const expanded = await page.locator('.dsh-pet-chat').boundingBox();
        assert.ok(expanded.height > chat.height);
        await app.evaluate(
          ({ screen }, p) => {
            screen.getCursorScreenPoint = () => p;
          },
          {
            x: bounds.x + expanded.x + expanded.width / 2,
            y: bounds.y + expanded.y + expanded.height - 5,
          },
        );
        await assertEventually(async () =>
          app.evaluate(({ BrowserWindow }) => !BrowserWindow.getAllWindows()[0].testIgnoring),
        );
        await app.evaluate(
          ({ screen }, p) => {
            screen.getCursorScreenPoint = () => p;
          },
          {
            x: bounds.x + 2,
            y: bounds.y + bounds.height - 2,
          },
        );
        await assertEventually(async () =>
          app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].testIgnoring),
        );
        assert.equal(await page.evaluate('sprites[0].chatOpen'), true);
        await page.keyboard.press('Escape');
        assert.equal(await page.evaluate('sprites[0].inputBusy()'), false);
      });

      await t.test('missing pointerup and switching apps release stuck dragging/menu input', async () => {
        await page.evaluate(`(() => {
        const s = sprites[0];
        s.dragState.active = true;
        s.syncInputBusy();
        s.setInteractive(true);
        s.onMouseMove(new MouseEvent('mousemove', { buttons: 0, clientX: 0, clientY: 0 }));
      })()`);
        assert.equal(await page.evaluate('sprites[0].dragState.active'), false);
        await page.evaluate(`(() => {
        const s = sprites[0];
        s.menuOpen = true;
        s.syncInputBusy();
        s.setInteractive(true);
        window.dispatchEvent(new Event('blur'));
      })()`);
        assert.equal(await page.evaluate('sprites[0].inputBusy()'), false);
        await assertEventually(async () =>
          app.evaluate(({ BrowserWindow }) => BrowserWindow.getAllWindows()[0].testIgnoring),
        );
      });

      await t.test('an interrupted walk starts its next step from the visible position', async () => {
        const start = await page.evaluate(`(() => {
          const pet = sprites[0];
          const area = PRIMARY_AREA;
          pet.moveToCenter((area.x + area.width / 2) / VIEW.w, (area.y + area.height / 2) / VIEW.h, 'instant');
          pet.facing = 'right';
          pet.tryMove(pet.animations.moves.actions[0].name);
          return pet.pos.x;
        })()`);
        await page.waitForFunction((x) => window.__dshPetDebug.dragPos.x >= x + 8, start, { timeout: 6000 });
        const offset = await page.evaluate(`(() => {
          const pet = sprites[0];
          pet.stopMove();
          pet.tryMove(pet.animations.moves.actions[0].name);
          return pet.pendingMove.startRatio * VIEW.w - pet.halfW - pet.pos.x;
        })()`);
        assert.ok(Math.abs(offset) <= 1, `the next walk jumped back by ${offset}px`);
      });

      await t.test('holding through a drag loop and moving again keeps the clip until release', async () => {
        const result = await page.evaluate(`(async () => {
          const pet = sprites[0], videos = [pet.videoA, pet.videoB];
          const pointer = (type, x) => {
            const hit = pet.hit.getBoundingClientRect();
            pet.hit.dispatchEvent(new PointerEvent(type, {
              bubbles: true, pointerType: 'mouse', pointerId: 7, button: 0, buttons: type === 'pointerup' ? 0 : 1,
              clientX: hit.x + hit.width / 2, clientY: hit.y + hit.height * 0.75, screenX: x, screenY: 400,
            }));
          };
          pointer('pointerdown', 400);
          pointer('pointermove', 480);
          while (pet.pending) await new Promise(requestAnimationFrame);
          const clip = videos[pet.front];
          const wrapped = new Promise(resolve => {
            clip.addEventListener('seeked', () => resolve(true), { once: true });
            clip.addEventListener('ended', () => resolve(false), { once: true });
          });
          clip.playbackRate = 8;
          const looped = await wrapped;
          clip.playbackRate = 1;
          pointer('pointermove', 520);
          const sameClip = !pet.pending && videos[pet.front] === clip && !clip.ended;
          pointer('pointerup', 520);
          const idle = pet.animations.idle.includes(pet.anim);
          return { looped, sameClip, idle };
        })()`);
        assert.deepEqual(result, { looped: true, sameClip: true, idle: true });
      });
    } finally {
      if (app) await app.close();
      server.closeAllConnections();
      await new Promise((resolve) => server.close(resolve));
    }
  },
);

async function assertEventually(check, message = 'native window did not restore click-through') {
  for (let i = 0; i < 20; i++) {
    if (await check()) return;
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  assert.fail(message);
}
