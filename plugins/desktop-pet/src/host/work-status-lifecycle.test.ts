/** 回归 bothouse 桌宠的工作状态入口：桥按宠物写 /work-status，客户端从 /state 读回。 */
import assert from 'node:assert/strict';
import { test, type TestContext } from 'node:test';

import { ROUTE_SEGMENT } from '../shared/constants.ts';
import { readWorkStatus } from '../shared/state.ts';
import type { WorkStatusState } from '../shared/work-status.ts';
import { createHttpRoute } from './plugin/http-route.ts';
import { createWorkStatusBridge } from './plugin/work-status-bridge.ts';
import type { PetRouteDeps } from './routes/types.ts';
import { PollStateStore, type PollState } from './state.ts';
import { WorkStatusStore } from './work-status.ts';

function setup(t: TestContext) {
  const stores = { state: new PollStateStore(), workStatus: new WorkStatusStore(), EXTERNAL_WORK_SESSION: 'api' };
  const { publishWorkStatus, stopWorkStatusFlush } = createWorkStatusBridge(stores);
  t.after(stopWorkStatusFlush);
  let seq = 0;
  // 只装配这两条路由的依赖，实际走桌面和网页共用的请求处理器。
  const { handlePetRoute } = createHttpRoute({
    ...stores,
    publishWorkStatus,
    nextExternalWorkSeq: () => ++seq,
  } as PetRouteDeps);

  return {
    async write(pet: string | null, state: WorkStatusState | null, task?: string | null) {
      const path = ROUTE_SEGMENT + '/work-status' + (pet === null ? '' : '?pet=' + encodeURIComponent(pet));
      if (state === null) {
        const reply = await handlePetRoute(path, 'DELETE');
        assert.equal(reply.kind, 'text');
        assert.equal(reply.status, 204);
      } else {
        const reply = await handlePetRoute(path, 'POST', JSON.stringify({ state, task }));
        assert.equal(reply.kind, 'json');
        assert.equal(reply.status, 200);
        assert.equal((reply.obj as { state: string }).state, state);
      }
    },
    async read() {
      const reply = await handlePetRoute(ROUTE_SEGMENT + '/state', 'GET');
      assert.equal(reply.kind, 'json');
      assert.equal(reply.status, 200);
      const leaf = (reply.obj as PollState).sections.workStatus;
      return { counter: leaf.counter, status: readWorkStatus(leaf) };
    },
  };
}

test('角色开始工作、更新任务、完成、回到空闲，再开工时不会带回旧文案', async (t) => {
  const host = setup(t);
  const pet = 'bh-a';
  await host.write(pet, 'thinking', null);
  assert.deepEqual((await host.read()).status?.pets?.[pet], { state: 'thinking', task: null });
  await host.write(pet, 'working', '检查文件');
  await host.write(pet, 'working', '运行测试');
  assert.deepEqual((await host.read()).status?.pets?.[pet], { state: 'working', task: '运行测试' });
  await host.write(pet, 'success');
  assert.deepEqual((await host.read()).status?.pets?.[pet], { state: 'success', task: '运行测试' });

  await host.write(pet, null);
  assert.deepEqual((await host.read()).status?.pets?.[pet], { state: null, task: null });
  await host.write(pet, 'working');
  assert.deepEqual((await host.read()).status?.pets?.[pet], { state: 'working', task: null });
});

test('桥显式发 task: null 时清掉旧角色留下的文案', async (t) => {
  const host = setup(t);
  await host.write('bh-a', 'working', '旧角色');
  await host.write('bh-a', 'working', null);
  assert.deepEqual((await host.read()).status?.pets?.['bh-a'], { state: 'working', task: null });
});

test('两只宠物交错更新，清空一只时另一只和全局状态仍可读', async (t) => {
  const host = setup(t);
  await host.write(null, 'waiting', '等待确认');
  await host.write('bh-a', 'working', '检查文件');
  await host.write('bh-b', 'thinking', '分析问题');
  await host.write('bh-a', 'error');
  await host.write('bh-b', 'result');
  await host.write('bh-a', null);
  assert.deepEqual((await host.read()).status, {
    state: 'waiting',
    task: '等待确认',
    sessionId: null,
    pets: { 'bh-a': { state: null, task: null }, 'bh-b': { state: 'result', task: '分析问题' } },
  });
});

test('首次绑定空闲角色时，桌宠在全局任务结束前后都显示自己的状态', async (t) => {
  const host = setup(t);
  await host.write(null, 'working', '全局任务');
  await host.write('bh-idle', null);
  assert.deepEqual((await host.read()).status?.pets?.['bh-idle'], { state: null, task: null });
  await host.write(null, null);
  assert.deepEqual((await host.read()).status, {
    state: null,
    task: null,
    sessionId: null,
    pets: { 'bh-idle': { state: null, task: null } },
  });
});

test('全局状态限频期间，角色自己的更新仍会立即显示', async (t) => {
  t.mock.timers.enable({ apis: ['Date', 'setTimeout'], now: 10_000 });
  const host = setup(t);
  await host.write(null, 'working');
  await host.write(null, 'result');
  assert.equal((await host.read()).status?.state, 'working');

  await host.write('bh-a', 'error', null);
  assert.deepEqual((await host.read()).status?.pets?.['bh-a'], { state: 'error', task: null });
});

test('重复推送相同状态或重复清空不会让客户端重播动作', async (t) => {
  const host = setup(t);
  await host.write('bh-a', 'working', null);
  const working = await host.read();
  await host.write('bh-a', 'working', null);
  assert.deepEqual(await host.read(), working);

  await host.write('bh-a', null);
  const idle = await host.read();
  assert.ok(idle.counter > working.counter);
  await host.write('bh-a', null);
  assert.deepEqual(await host.read(), idle);
});
