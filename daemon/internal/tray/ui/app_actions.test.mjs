import test from 'node:test';
import assert from 'node:assert/strict';
import {
  baseSnapshot,
  bootUIApp,
  createDeferred,
  createFetchStub,
  flushMicrotasks,
  makeJSONResponse,
} from './test_helpers.mjs';

test('同步触发防连点、不伪造活动，且 202 只提示已接受等待后台投影', async () => {
  const syncDeferred = createDeferred();
  let currentSnap = baseSnapshot();
  let syncPosts = 0;

  const app = await bootUIApp({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'tok-sync' },
    fetchImpl: createFetchStub({
      status: () => makeJSONResponse(200, currentSnap),
      sync: (_url, init) => {
        syncPosts += 1;
        assert.equal(init.method, 'POST');
        assert.equal(init.credentials, 'same-origin');
        assert.equal(init.headers['Content-Type'], 'application/json');
        assert.equal(init.body, '{}');
        return syncDeferred.promise;
      },
    }),
  });

  // 触发一次同步；请求尚未返回时按钮应禁用并拒绝重复提交，同时不伪造 activeSyncs
  const syncActionPromise = app.el('syncAllBtn').click();
  assert.equal(typeof syncActionPromise?.then, 'function');
  await flushMicrotasks();
  assert.equal(syncPosts, 1);
  assert.equal(app.el('syncAllBtn').disabled, true);
  await app.el('syncAllBtn').click();
  assert.equal(syncPosts, 1);
  assert.equal(app.el('activeSyncsList').collectText().includes('pull_sent'), false);

  // 服务端返回 202：仅代表请求已接受，绝不能显示“同步完成”
  syncDeferred.resolve(makeJSONResponse(202, {
    accepted: true,
    completed: false,
    status: 'accepted',
    message: '同步请求已接受，正在向云端发起拉取',
  }));
  await syncActionPromise;
  await flushMicrotasks();
  assert.equal(app.el('syncFeedback').hidden, false);
  assert.match(app.el('syncFeedback').textContent, /已接受/);
  assert.equal(app.el('syncFeedback').textContent.includes('已完成'), false);
  assert.equal(app.el('syncStateTag').textContent, '空闲');

  // 下一轮 status 投影进入 pull_sent/applying，按钮因真实同步活动而禁用
  currentSnap = baseSnapshot({
    syncing: true,
    activeSyncs: [{ operationId: 9, workspaceId: '42', phase: 'applying', page: 1, files: 3, appliedFiles: 2, cursor: 8 }],
  });
  await app.tickPoll();
  assert.equal(app.el('syncAllBtn').disabled, true);
  assert.match(app.el('activeSyncsList').collectText(), /写盘应用/);

  // 最终页完成：出现真实 recentSyncs 完成记录并恢复空闲
  currentSnap = baseSnapshot({
    syncing: false,
    activeSyncs: [],
    lastSyncMessage: '最近同步：project 42',
    recentSyncs: [{ workspaceId: '42', operationId: 9, state: 'completed', files: 3, appliedFiles: 3, cursor: 10, recordedAt: '2026-12-08T08:10:00Z' }],
  });
  await app.tickPoll();
  assert.equal(app.el('syncAllBtn').disabled, false);
  assert.match(app.el('recentSyncsList').collectText(), /完成/);
});

test('POST /api/sync 错误映射（busy / 离线 / 无绑定 / 未配对）与 401 会话撤销恢复行为', async () => {
  let nextSyncResp = makeJSONResponse(409, { code: 'sync_busy', message: '同步正在进行中，请稍候' });
  const app = await bootUIApp({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'tok-errors' },
    fetchImpl: createFetchStub({ sync: () => nextSyncResp }),
  });

  for (const [status, code, message] of [
    [409, 'sync_busy', '同步正在进行中，请稍候'],
    [409, 'no_bindings', '尚未绑定本地目录，无法同步'],
    [409, 'not_paired', '本机尚未配对，请先运行 labex-daemon pair'],
    [503, 'device_offline', '设备当前离线，无法向云端拉取变更'],
  ]) {
    nextSyncResp = makeJSONResponse(status, { code, message });
    await app.el('syncAllBtn').click();
    await flushMicrotasks();
    assert.equal(app.el('syncFeedback').hidden, false);
    assert.match(app.el('syncFeedback').className, /is-danger/);
    assert.match(app.el('syncFeedback').textContent, new RegExp(message.slice(0, 6)));
    assert.equal(app.el('syncFeedback').textContent.includes('已完成'), false);
  }

  // 会话过期/撤销返回 401 后：禁用相关动作并提示重新打开窗口，不得重试兑换 bootstrap
  nextSyncResp = makeJSONResponse(401, { code: 'session_revoked', message: 'session revoked' });
  await app.el('syncAllBtn').click();
  await flushMicrotasks();
  assert.equal(app.el('syncAllBtn').disabled, true);
  assert.equal(app.el('shutdownBtn').disabled, true);
  assert.match(app.el('syncActionNote').textContent, /重新打开/);
  assert.equal(app.fetchCalls.filter((c) => c.url === '/api/session').length, 1);
});

test('Windows 不显示退出后台；Linux 仅在确认后调用 /api/shutdown 且进入正在退出防误报连接错误', async () => {
  // Windows 隐藏退出区
  const winApp = await bootUIApp({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'tok-win' },
    fetchImpl: createFetchStub({ status: () => makeJSONResponse(200, baseSnapshot({ os: 'windows', traySupported: true })) }),
  });
  assert.equal(winApp.el('shutdownSection').hidden, true);

  // Linux 显示退出区与确认流，且退出中不被挂起轮询失败覆盖
  const pendingStatusAfterShutdown = createDeferred();
  let statusCounter = 0;
  let shutdownPosts = 0;
  const linuxApp = await bootUIApp({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'tok-lin' },
    fetchImpl: createFetchStub({
      shutdown: (_url, init) => {
        shutdownPosts += 1;
        assert.equal(init.method, 'POST');
        assert.equal(init.credentials, 'same-origin');
        assert.equal(init.headers['Content-Type'], 'application/json');
        assert.equal(init.body, '{}');
        return makeJSONResponse(202, { stopping: true, status: 'stopping', message: '正在停止后台服务' });
      },
      status: () => {
        statusCounter += 1;
        if (statusCounter === 2) return pendingStatusAfterShutdown.promise;
        return makeJSONResponse(200, baseSnapshot({ os: 'linux', traySupported: false }));
      },
    }),
  });

  assert.equal(linuxApp.el('shutdownSection').hidden, false);
  assert.equal(linuxApp.el('shutdownConfirmBox').hidden, true);

  // 点“退出后台”先展开确认告知会停止后台同步，取消后不调用接口
  await linuxApp.el('shutdownBtn').click();
  assert.equal(linuxApp.el('shutdownConfirmBox').hidden, false);
  assert.match(linuxApp.el('shutdownConfirmBox').collectText(), /停止后台/);
  assert.equal(shutdownPosts, 0);
  await linuxApp.el('cancelShutdownBtn').click();
  assert.equal(linuxApp.el('shutdownConfirmBox').hidden, true);
  assert.equal(shutdownPosts, 0);

  // 先发起一次未决状态轮询模拟退出瞬间的并发请求
  const inFlightPoll = linuxApp.tickPoll();
  // 再点退出并确认
  await linuxApp.el('shutdownBtn').click();
  await linuxApp.el('confirmShutdownBtn').click();

  assert.equal(shutdownPosts, 1);
  assert.match(linuxApp.el('connLabel').textContent, /正在退出/);
  assert.match(linuxApp.el('shutdownStatusBox').textContent, /正在退出/);
  assert.equal(linuxApp.activeTimerCount(), 0);
  assert.equal(linuxApp.el('syncAllBtn').disabled, true);
  assert.equal(linuxApp.el('refreshStatusBtn').disabled, true);

  // 之前在途的轮询随后因后台关闭连接而 reject，不得覆盖“正在退出”或弹出连接错误
  pendingStatusAfterShutdown.reject(new Error('Failed to fetch'));
  await inFlightPoll;
  await flushMicrotasks();
  assert.match(linuxApp.el('connLabel').textContent, /正在退出/);
  assert.equal(linuxApp.el('connLabel').textContent.includes('不可达'), false);
  assert.equal(linuxApp.el('alertBox').textContent.includes('Failed to fetch'), false);
});
