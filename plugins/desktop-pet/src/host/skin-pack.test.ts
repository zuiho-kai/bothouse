/**
 * Skin pack unit tests: action parsing, animation selection, ffmpeg args, cache/fallback,
 * and neutral alias invariants in skins.json.
 *
 * Run: node --experimental-strip-types --test src/host/skin-pack.test.ts
 */
import { test, describe } from 'node:test';
import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { tmpdir } from 'node:os';
import { fileURLToPath } from 'node:url';

import { mouseReactionAnim } from '../shared/mouse-gestures.ts';
import type { Animations } from '../shared/types.ts';
import { readJsonc } from './config/jsonc.ts';
import { ffmpegArgs, packAnimationFile, pickPackAnimation, readPackAnimations } from './skin-pack.ts';
import { matchSkinForRole, stateForAnimation } from './skins.ts';

test('默认动作池里的摸头、戳脸和快甩分别落到形象包里的三个独立视频', () => {
  const assets = fileURLToPath(new URL('../../assets/', import.meta.url));
  const animations = readJsonc(join(assets, 'config.jsonc'))!.animations as Animations;
  const pat = mouseReactionAnim(animations, 'pat');
  const poke = mouseReactionAnim(animations, 'poke');
  assert.ok(pat && poke);
  const states = [pat, poke, animations.drag[0]].map(stateForAnimation);
  assert.deepEqual(states, ['happy', 'surprise', 'drag']);
  const skins = JSON.parse(readFileSync(join(assets, 'roles/skins.json'), 'utf8')) as { builtin: { id: string }[] };
  for (const { id } of skins.builtin) {
    const [happy, surprise, drag] = states.map((state) => readFileSync(join(assets, 'roles', id, state + '.webm')));
    assert.ok(!happy.equals(surprise) && !happy.equals(drag) && !surprise.equals(drag), id);
  }
});

const sheet = { frameWidth: 640, frameHeight: 360, columns: 8, frameCount: 120, fps: 12 };
const anim = (id: string): Record<string, unknown> => ({
  id,
  name: id,
  sources: { webp: 'spritesheet/' + id + '.webp' },
  spritesheet: sheet,
});

function withPack(ids: string[], run: (packDir: string, cacheRoot: string) => Promise<void> | void): Promise<void> {
  const root = mkdtempSync(join(tmpdir(), 'dsh-pet-skinpack-test-'));
  const packDir = join(root, 'dsh1');
  mkdirSync(join(packDir, 'spritesheet'), { recursive: true });
  writeFileSync(join(packDir, 'actions.json'), JSON.stringify({ animations: ids.map(anim) }));
  for (const id of ids) writeFileSync(join(packDir, 'spritesheet', id + '.webp'), 'x');
  return Promise.resolve(run(packDir, join(root, 'cache'))).finally(() =>
    rmSync(root, { recursive: true, force: true }),
  );
}

describe('skin-pack', () => {
  test('读 actions.json 的精灵图动画，缺字段的段丢掉', () =>
    withPack(['待机呼吸休闲'], (packDir) => {
      writeFileSync(
        join(packDir, 'actions.json'),
        JSON.stringify({ animations: [anim('待机呼吸休闲'), { id: '坏的', sources: { webp: 'a.webp' } }] }),
      );
      const list = readPackAnimations(packDir);
      assert.deepEqual(
        list.map((a) => a.id),
        ['待机呼吸休闲'],
      );
      assert.equal(list[0]?.columns, 8);
    }));

  test('挑段：同名 → 同一状态 → 待机', () => {
    const anims = ['写代码', '待机呼吸休闲', '工作状态-思考冒泡'].map((id) => ({ id, name: id, sheet: id, ...sheet }));
    assert.equal(pickPackAnimation(anims, '写代码', stateForAnimation)?.id, '写代码');
    assert.equal(pickPackAnimation(anims, '原地专心玩魔方', stateForAnimation)?.id, '工作状态-思考冒泡'); // think
    assert.equal(pickPackAnimation(anims, '不认识的动作', stateForAnimation)?.id, '待机呼吸休闲');
    assert.equal(pickPackAnimation([], '写代码', stateForAnimation), undefined);
  });

  test('ffmpeg 参数按行列切帧并带透明', () => {
    const args = ffmpegArgs('/p/a.webp', { id: 'a', name: 'a', sheet: 'a', ...sheet }, '/o.webm').join(' ');
    assert.match(args, /crop=5120:5400:0:0,untile=8x15,setpts=N\/12\/TB/);
    assert.match(args, /-frames:v 120/);
    assert.match(args, /-pix_fmt yuva420p/);
  });

  test('首次转换后走缓存；同时要同一段只转一次', () =>
    withPack(['待机呼吸休闲'], async (packDir, cacheRoot) => {
      let calls = 0;
      const run = async (_file: string, args: string[]): Promise<void> => {
        calls += 1;
        writeFileSync(args[args.length - 1] as string, 'webm');
      };
      const [a, b] = await Promise.all([
        packAnimationFile(packDir, '待机呼吸休闲', cacheRoot, stateForAnimation, run),
        packAnimationFile(packDir, '待机呼吸休闲', cacheRoot, stateForAnimation, run),
      ]);
      assert.ok(a !== undefined && a === b);
      assert.equal(readFileSync(a, 'utf8'), 'webm');
      await packAnimationFile(packDir, '待机呼吸休闲', cacheRoot, stateForAnimation, run);
      assert.equal(calls, 1);
    }));

  test('转换失败返回 undefined（调用方退回内置形象），不留半个文件', () =>
    withPack(['待机呼吸休闲'], async (packDir, cacheRoot) => {
      const out = await packAnimationFile(packDir, '待机呼吸休闲', cacheRoot, stateForAnimation, async () => {
        throw new Error('ffmpeg: not found');
      });
      assert.equal(out, undefined);
    }));
});

describe('skins.json neutral defaults and alias uniqueness', () => {
  const m = JSON.parse(
    readFileSync(join(import.meta.dirname, '..', '..', 'assets', 'roles', 'skins.json'), 'utf8'),
  ) as {
    default: string;
    builtin: { id: string; aliases?: string[] }[];
  };
  const owner = (alias: string): string[] =>
    m.builtin.filter((s) => (s.aliases ?? []).some((a) => a.toLowerCase() === alias.toLowerCase())).map((s) => s.id);

  test('uses neutral model default and maps model aliases cleanly', () => {
    assert.equal(m.default, 'claude');
    assert.deepEqual(owner('Claude'), ['claude']);
    assert.deepEqual(owner('Codex'), ['gpt']);
    assert.deepEqual(owner('DeepSeek'), ['deepseek']);
    assert.deepEqual(owner('Gemini'), ['gemini']);
    assert.deepEqual(owner('Grok'), ['grok-ai']);
    assert.ok(m.builtin.some((s) => s.id === 'maomao-q'));
  });

  test('shipped aliases are neutral ASCII identifiers without personal nicknames', () => {
    assert.deepEqual(owner('custom-bot'), []);
    for (const s of m.builtin) {
      for (const a of s.aliases ?? []) {
        assert.match(a, /^[a-z0-9._-]+$/i, a + ' should be a neutral model/CLI identifier');
      }
    }
  });

  test('exact skin id takes precedence over aliases regardless of manifest order', () => {
    assert.equal(matchSkinForRole('grok', m.builtin), 'grok');
    assert.equal(matchSkinForRole('Grok', m.builtin), 'grok-ai');
    assert.equal(matchSkinForRole('Codex', m.builtin), 'gpt');
    assert.equal(matchSkinForRole('maomao-q', m.builtin), 'maomao-q');
  });

  test('every alias appears in at most one skin', () => {
    const seen = new Map<string, string>();
    for (const s of m.builtin) {
      for (const a of s.aliases ?? []) {
        const k = a.toLowerCase();
        assert.equal(seen.get(k), undefined, a + ' appears in both ' + seen.get(k) + ' and ' + s.id);
        seen.set(k, s.id);
      }
    }
  });
});
