/**
 * 窗口落位测试：本体贴屏幕边时，窗口被窗口管理器钳回工作区后，本体如何靠窗口内偏移补回来。
 *
 * 尺寸取 issue #274 的实测配置：宠物 size 440（本体 440×247.5），窗口 = 本体 + 左右下各 220、
 * 上 294（气泡/待办面板高度），工作区 1920×1040（1920×1080 减 40px 任务栏）。
 */
import { describe, test } from 'node:test';
import assert from 'node:assert/strict';
import { anchorPixel, fitWindowInArea } from './motion.ts';
import { createMouseGestures, mouseReactionAnim, petHitRegion } from './mouse-gestures.ts';

function mouseHarness(playPokeSound = () => {}) {
  const clips: string[] = [];
  const mouse = createMouseGestures({
    reactionAnim: (reaction) => reaction,
    playReaction: (name) => clips.push(name),
    playSingle: () => clips.push('single'),
    playPokeSound,
  });
  return { mouse, clips };
}

describe('鼠标分区互动', () => {
  test('橘的发顶、刘海、眼睛与衣领在不同尺寸都命中对应部位', () => {
    for (const size of [260, 350, 520]) {
      const scale = size / 640;
      // assets/roles/maomao/idle.webm 的 640×360 原画坐标；身体框从 (200, 50) 开始。
      const region = (x: number, y: number) =>
        petHitRegion((x - 200) * scale, (y - 50) * scale, 240 * scale, 285 * scale);
      assert.equal(region(320, 46), 'head');
      assert.equal(region(320, 99), 'head');
      assert.equal(region(294, 126), 'body');
      assert.equal(region(320, 175), 'body');
      assert.equal(region(222, 46), null);
      assert.equal(region(320, 12), null);
    }
  });

  test('头顶悬停一次只回应一次，离开或按下可取消，静止也能触发', (t) => {
    t.mock.timers.enable({ apis: ['setTimeout'] });
    const { mouse, clips } = mouseHarness();
    mouse.hover(true);
    t.mock.timers.tick(300);
    mouse.hover(false);
    t.mock.timers.tick(200);
    assert.deepEqual(clips, []);
    mouse.hover(true);
    t.mock.timers.tick(250);
    mouse.hover(true);
    t.mock.timers.tick(150);
    mouse.hover(true);
    t.mock.timers.tick(1000);
    assert.deepEqual(clips, ['pat']);
    mouse.hover(false);
    mouse.hover(true);
    mouse.press('head', 25, 10, 0);
    mouse.tap('head', 80);
    mouse.hover(true);
    t.mock.timers.tick(500);
    assert.deepEqual(clips, ['pat', 'pat']);
  });

  test('戳脸只计算完成的轻点，长按与跨区松手仍是普通点击', (t) => {
    t.mock.timers.enable({ apis: ['setTimeout'] });
    const { mouse, clips } = mouseHarness();
    mouse.press('head', 0, 0, 0);
    mouse.tap('body', 40);
    assert.deepEqual(clips, ['single']);
    mouse.press('body', 0, 0, 70);
    mouse.tap('body', 120);
    mouse.press('body', 0, 0, 190);
    mouse.tap('body', 260);
    assert.deepEqual(clips, ['single', 'poke']);
    mouse.press('body', 0, 0, 300);
    mouse.tap('body', 710);
    mouse.press('body', 0, 0, 730);
    mouse.tap('body', 770);
    t.mock.timers.tick(300);
    assert.deepEqual(clips, ['single', 'poke', 'single', 'single']);
    mouse.press('body', 0, 0, 1200);
    mouse.tap('body', 1210);
    mouse.cancel();
    t.mock.timers.tick(300);
    assert.equal(clips.length, 4);
  });

  test('单点静音，每串连点的第二下同步触发一次受惊和音效', (t) => {
    t.mock.timers.enable({ apis: ['setTimeout'] });
    const sound = t.mock.fn();
    const { mouse, clips } = mouseHarness(sound);
    const tap = (time: number) => {
      mouse.press('body', 25, 30, time);
      mouse.tap('body', time + 20);
    };
    tap(0);
    t.mock.timers.tick(300);
    assert.deepEqual(clips, ['single']);
    assert.equal(sound.mock.callCount(), 0);
    tap(600);
    tap(720);
    assert.deepEqual(clips, ['single', 'poke']);
    assert.equal(sound.mock.callCount(), 1);
    mouse.finish('poke');
    tap(850);
    assert.deepEqual(clips, ['single', 'poke']);
    assert.equal(sound.mock.callCount(), 1);
    tap(1300);
    tap(1400);
    assert.deepEqual(clips, ['single', 'poke', 'poke']);
    assert.equal(sound.mock.callCount(), 2);
  });

  test('快甩按近期速度判定，一次拖动只触发一次；另一次也要等本宠物冷却', () => {
    const { mouse: a } = mouseHarness();
    const { mouse: b } = mouseHarness();
    const sample = (x: number, t: number) => ({ x, y: 0, t });
    a.press('body', 0, 0, 0);
    assert.equal(a.fling([sample(20, 200)], false), false);
    assert.equal(a.fling([sample(20, 200), sample(55, 220)], false), true);
    assert.equal(a.fling([sample(400, 2000), sample(500, 2020)], false), false);
    a.press('body', 0, 0, 2040);
    assert.equal(a.fling([sample(50, 2060)], true), false, '弹弓只按拉距结算');
    a.press('body', 0, 0, 2100);
    assert.equal(a.fling([sample(50, 2120)], false), true);
    a.press('body', 0, 0, 2200);
    b.press('body', 0, 0, 2200);
    assert.equal(a.fling([sample(50, 2220)], false), false);
    assert.equal(b.fling([sample(50, 2220)], false), true);
  });

  test('按宠物的动作清单选片，兼容自定义八态名字和没有对应素材的老包', () => {
    const animations = {
      clicks: ['点击回应-开心跃动'],
      categories: [{ id: '小动作', weight: 1, actions: ['被吓一跳'] }],
    };
    assert.equal(mouseReactionAnim(animations, 'pat'), '点击回应-开心跃动');
    assert.equal(mouseReactionAnim(animations, 'poke'), '被吓一跳');
    assert.equal(mouseReactionAnim({ clicks: ['happy', 'surprise'], categories: [] }, 'poke'), 'surprise');
    assert.equal(mouseReactionAnim({ clicks: ['挥手'], categories: [] }, 'poke'), undefined);
  });
});

/** 实测窗口尺寸：左右余量 0.5×size，上余量取气泡/待办面板高度的最大值。 */
const WINDOW = { width: 880, height: 782 };
/** 本体盒：宽 = 视频盒宽，高不含脚底透明垫（那截允许出窗口）。 */
const BODY = { width: 440, height: 247.5 };
/** 期望余量 = 窗口原点到本体原点。 */
const INSET = { x: 220, y: 294 };
/** 1920×1080 减去 40px 任务栏。 */
const AREA = { x: 0, y: 0, width: 1920, height: 1040 };

/** 与调用方一致的入参：本体位置取配置的右下角 + 边距。 */
const fitOf = (bodyX: number, bodyY: number, extra: Partial<Parameters<typeof fitWindowInArea>[0]> = {}) =>
  fitWindowInArea({
    bodyX,
    bodyY,
    width: WINDOW.width,
    height: WINDOW.height,
    bodyWidth: BODY.width,
    bodyHeight: BODY.height,
    insetX: INSET.x,
    insetY: INSET.y,
    ...extra,
  });

describe('fitWindowInArea —— 不钳窗口的平台（Windows / macOS）', () => {
  test('没有工作区：窗口原样探出屏幕 → 本体偏移就是余量', () => {
    const fit = fitOf(1456, 782.5);
    assert.deepEqual(fit, { x: 1236, y: 488.5, offsetX: 220, offsetY: 294 });
  });

  test('窗口本该探出屏幕：不钳制 → 探出屏幕是两端一致的老行为', () => {
    const fit = fitOf(1456, 782.5, { area: undefined });
    assert.equal(fit.x + fit.offsetX, 1456, '窗口原点 + 偏移 = 本体位置');
    assert.equal(fit.y + fit.offsetY, 782.5);
  });
});

describe('fitWindowInArea —— 钳窗口的平台（X11 等把窗口关在工作区里的 WM）', () => {
  test('本体贴右下角：窗口被钳进工作区 → 钳掉的量转成本体偏移，本体落脚点不变', () => {
    const fit = fitOf(1456, 782.5, { area: AREA });
    assert.deepEqual(fit, { x: 1040, y: 258, offsetX: 416, offsetY: 524.5 }, 'x/y = 工作区右下减窗口尺寸');
    assert.equal(fit.x + fit.offsetX, 1456, '本体仍在配置的 x');
    assert.equal(fit.y + fit.offsetY, 782.5, '本体仍在配置的 y');
    assert.ok(fit.offsetX > INSET.x && fit.offsetY > INSET.y, '偏移必须被钳制放大，否则本体退回来一个余量');
  });

  test('窗口在工作区内：偏移保持余量 → 与不钳制的平台逐位一致', () => {
    const fit = fitOf(600, 400, { area: AREA });
    assert.deepEqual(fit, { x: 380, y: 106, offsetX: 220, offsetY: 294 });
  });

  test('贴顶：窗口停在工区顶边 → 本体偏移压到 0（四边都钳，漏一边就能把本体拖出屏幕）', () => {
    const body = anchorPixel({
      corner: 'top-left',
      marginX: 24,
      marginY: 0,
      size: BODY.width,
      W: AREA.width,
      H: AREA.height,
      area: AREA,
    });
    const fit = fitOf(body.x, body.y, { area: AREA });
    assert.equal(fit.x, AREA.x, '左边界照钳');
    assert.equal(fit.y, AREA.y, '窗口顶边贴在工区顶边');
    assert.equal(fit.offsetY, 0, '本体顶边与窗口顶边重合，宠物才真的贴到屏幕顶');
    assert.equal(fit.x + fit.offsetX, 24, '本体离左边 24px，靠窗口内偏移 24 实现');
  });

  test('工作区比窗口还小：本体被夹进工作区 → 窗口贴住起点', () => {
    // 工作区只剩 600×400（窗口 880×782 装不下）：窗口贴住起点，本体按工作区夹到能站的位置
    const narrow = { x: 0, y: 0, width: 600, height: 400 };
    const fit = fitOf(560, 700, { area: narrow });
    assert.equal(fit.x, 0, '窗口比工作区宽时贴住起点');
    assert.equal(fit.x + fit.offsetX, 160, '本体左边最多到 600 − 440');
    assert.equal(fit.y + fit.offsetY, 152.5, '本体上边最多到 400 − 247.5');
  });

  test('越界允许量 reach：本体可以挂出工作区 → 越界那截由窗口裁掉', () => {
    const reach = { left: 144, right: 144, top: 0, bottom: 0 };
    const right = fitOf(1920, 782.5, { area: AREA, reach });
    assert.equal(right.x + right.offsetX, 1624, '本体右边可以挂到 1920 + 144 − 440');
    assert.equal(right.x + right.offsetX + BODY.width, AREA.width + reach.right, '盒右缘正好超出 reach');
    const left = fitOf(-100, 782.5, { area: AREA, reach });
    assert.equal(left.offsetX, -100, '左侧同样允许挂出，偏移转负');
  });

  test('不给 reach：本体完全留在工作区内（缺省不放宽）', () => {
    const fit = fitOf(5000, 5000, { area: AREA });
    assert.equal(fit.x + fit.offsetX, AREA.width - BODY.width);
    assert.equal(fit.y + fit.offsetY, AREA.height - BODY.height);
  });

  test('本体落在工作区外（空洞里） → 偏移夹到 0，不会把本体摆到窗口左边/上边去', () => {
    const right = { x: 1000, y: 500, width: 800, height: 600 };
    const fit = fitOf(0, 0, { area: right });
    assert.equal(fit.x, 1000, '窗口被拉回工作区');
    assert.equal(fit.offsetX, 0);
    assert.equal(fit.offsetY, 0);
  });
});

describe('fitWindowInArea —— 与角落定位拼起来的端到端落点', () => {
  test('配置 bottom-right + marginX24 + marginY10：不给 reach → 本体落在离右 24、离底 10', () => {
    const body = anchorPixel({
      corner: 'bottom-right',
      marginX: 24,
      marginY: 10,
      size: BODY.width,
      W: AREA.width,
      H: AREA.height,
      area: AREA,
    });
    const fit = fitOf(body.x, body.y, { area: AREA });
    assert.equal(fit.x + fit.offsetX, 1456, '右：1920 − 440 − 24 = 1456');
    assert.equal(fit.y + fit.offsetY, 782.5, '底：1040 − 247.5 − 10 = 782.5');
  });
});
