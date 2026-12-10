import test from 'node:test';
import assert from 'node:assert/strict';
import {
  baseSnapshot,
  bootUIApp,
  createDeferred,
  createFetchStub,
  flushMicrotasks,
  makeJSONResponse,
  readUIFiles,
} from './test_helpers.mjs';

test('静态安全与结构约束：无危险 DOM 注入、无外联脚本、无多余持久存储', async () => {
  const { html, js, css } = await readUIFiles();
  for (const forbidden of [
    'innerHTML',
    'outerHTML',
    'insertAdjacentHTML',
    'document.write',
    'eval(',
    'new Function',
    'sessionStorage',
    'indexedDB',
    'document.cookie',
    'target_device_id',
  ]) {
    assert.equal(js.includes(forbidden), false, `app.js 不得包含 ${forbidden}`);
  }
  assert.equal(/async\s+function\s+\w*\([^)]*\b(token|payload)\b/.test(js), false, '等待响应的 async 函数不得在参数中持有 token 或含 token 的 payload');
  assert.equal(/<script\b[^>]*>[\s\S]*\S[\s\S]*<\/script>/i.test(html), false, '禁止内联 script');
  assert.equal(/\son[a-z]+\s*=/i.test(html), false, '禁止内联事件处理器');
  assert.match(html, /href="\/theme\.css"/);
  assert.match(html, /src="\/app\.js"/);

  for (const stateClass of [
    '.status-pill.is-connected',
    '.status-pill.is-connecting',
    '.status-pill.is-unpaired',
    '.status-pill.is-pending',
    '.status-pill.is-retry',
    '.status-pill.is-revoked',
    '.status-pill.is-protocol',
    '.status-pill.is-error',
    '.status-pill.is-unknown',
  ]) {
    assert.equal(css.includes(stateClass), true, `theme.css 必须定义 ${stateClass}`);
  }
});

test('无 bootstrap 时页面保持只读可用，禁止动作按钮且不请求 /api/session', async () => {
  const app = await bootUIApp({
    fetchImpl: createFetchStub({ capabilities: null }),
  });

  assert.equal(app.fetchCalls.filter((c) => c.url === '/api/session').length, 0);
  assert.equal(app.el('connLabel').textContent, '在线 · 已连接');
  assert.equal(app.el('refreshStatusBtn').disabled, false);
  assert.equal(app.el('syncAllBtn').disabled, true);
  assert.match(app.el('syncActionNote').textContent, /桌面窗口|只读/);
  assert.equal(app.el('shutdownSection').hidden, false);
  assert.equal(app.el('shutdownBtn').disabled, true);
  assert.equal(app.storageWrites.length, 0);
});

test('Origin 不匹配或非法 bootstrap 被立即丢弃，不发送 /api/session', async () => {
  for (const badOrigin of [
    'http://localhost:43210',
    'http://127.0.0.1:9999',
    'https://127.0.0.1:43210',
    'http://127.0.0.1:43210/',
  ]) {
    const injected = { origin: badOrigin, token: 'secret-token-never-send' };
    const app = await bootUIApp({
      origin: 'http://127.0.0.1:43210',
      bootstrap: injected,
      fetchImpl: createFetchStub({ capabilities: null }),
    });
    assert.equal('__LABEX_UI_BOOTSTRAP__' in app.sandbox, false);
    assert.equal(app.fetchCalls.filter((c) => c.url === '/api/session').length, 0);
    assert.equal(app.el('syncAllBtn').disabled, true);
    assert.match(app.el('syncActionNote').textContent, /来源|Origin|验证/);
  }
});

test('一次性 bootstrap 兑换只发送一次、立即清理内存与全局，且不泄漏 token', async () => {
  const secret = 'boot-once-token-xyz';
  const app = await bootUIApp({
    origin: 'http://127.0.0.1:43210',
    bootstrap: { origin: 'http://127.0.0.1:43210', token: secret },
    fetchImpl: createFetchStub({
      session: (_url, init) => {
        assert.equal(init.method, 'POST');
        assert.equal(init.credentials, 'same-origin');
        assert.equal(init.headers['Content-Type'], 'application/json');
        assert.deepEqual(JSON.parse(init.body), { bootstrap: secret });
        return makeJSONResponse(200, { authenticated: true, capabilities: ['sync', 'shutdown'], expiresAt: '2026-12-09T00:00:00Z' });
      },
    }),
  });

  assert.equal('__LABEX_UI_BOOTSTRAP__' in app.sandbox, false);
  assert.equal(app.fetchCalls.filter((c) => c.url === '/api/session').length, 1);
  assert.equal(app.el('syncAllBtn').disabled, false);
  assert.equal(app.el('shutdownBtn').disabled, false);
  assert.equal(app.storageWrites.length, 0);
  const allText = Array.from(app.elements.values()).map((n) => n.collectText()).join('\n');
  assert.equal(allText.includes(secret), false);
  assert.equal(app.consoleLogs.join('\n').includes(secret), false);

  // 兑换失败场景同样不能重复兑换
  const failedApp = await bootUIApp({
    origin: 'http://127.0.0.1:43210',
    bootstrap: Object.freeze({ origin: 'http://127.0.0.1:43210', token: 'used-token' }),
    fetchImpl: createFetchStub({
      session: () => makeJSONResponse(401, { code: 'invalid_bootstrap', message: '无效或已使用的凭证' }),
    }),
  });
  await failedApp.tickPoll();
  assert.equal(failedApp.fetchCalls.filter((c) => c.url === '/api/session').length, 1);
  assert.equal(failedApp.el('syncAllBtn').disabled, true);
  assert.equal(failedApp.el('shutdownBtn').disabled, true);
});

test('bootstrap 慢响应挂起期间已清除全局与注入字段，动作保持禁用且只请求一次', async () => {
  const sessionDef = createDeferred();
  const injected = { origin: 'http://127.0.0.1:43210', token: 'slow-secret-token' };
  let sessionPosts = 0;

  const app = await bootUIApp({
    origin: 'http://127.0.0.1:43210',
    bootstrap: injected,
    fetchImpl: createFetchStub({
      session: () => {
        sessionPosts += 1;
        return sessionDef.promise;
      },
    }),
  });

  assert.equal(sessionPosts, 1);
  assert.equal('__LABEX_UI_BOOTSTRAP__' in app.sandbox, false);
  assert.equal(injected.token, '');
  assert.equal(app.el('syncAllBtn').disabled, true);
  assert.equal(app.el('shutdownBtn').disabled, true);
  await app.tickPoll();
  assert.equal(sessionPosts, 1);
  assert.equal(app.el('syncAllBtn').disabled, true);

  sessionDef.resolve(makeJSONResponse(200, { authenticated: true, capabilities: ['sync', 'shutdown'] }));
  await flushMicrotasks();
  assert.equal(sessionPosts, 1);
  assert.equal(app.el('syncAllBtn').disabled, false);
  assert.equal(app.el('shutdownBtn').disabled, false);
  const allText = Array.from(app.elements.values()).map((n) => n.collectText()).join('\n');
  assert.equal(allText.includes('slow-secret-token'), false);
});

test('权限不足时只禁用缺少权限的动作按钮', async () => {
  const onlySyncApp = await bootUIApp({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'tok-sync' },
    fetchImpl: createFetchStub({ capabilities: ['sync'], status: () => makeJSONResponse(200, baseSnapshot({ os: 'linux' })) }),
  });
  assert.equal(onlySyncApp.el('syncAllBtn').disabled, false);
  assert.equal(onlySyncApp.el('shutdownBtn').disabled, true);
  assert.match(onlySyncApp.el('shutdownNote').textContent, /权限|shutdown/);

  const onlyShutdownApp = await bootUIApp({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'tok-sd' },
    fetchImpl: createFetchStub({ capabilities: ['shutdown'], status: () => makeJSONResponse(200, baseSnapshot({ os: 'linux' })) }),
  });
  assert.equal(onlyShutdownApp.el('syncAllBtn').disabled, true);
  assert.match(onlyShutdownApp.el('syncActionNote').textContent, /权限|sync/);
  assert.equal(onlyShutdownApp.el('shutdownBtn').disabled, false);
});

test('连接状态、未配对引导、无绑定、activeSyncs 阶段与 recentSyncs 真实结果渲染', async () => {
  let snap = baseSnapshot({
    paired: false,
    pairedKnown: false,
    deviceId: '',
    connectionState: 'unknown',
    connectionLabel: '状态未知',
    connectionDetail: '正在读取本机凭据状态',
    bindings: [],
  });
  const app = await bootUIApp({
    bootstrap: { origin: 'http://127.0.0.1:43210', token: 'tok-states' },
    fetchImpl: createFetchStub({ status: () => makeJSONResponse(200, snap) }),
  });

  // 1. 状态未知：不得误显示未配对
  assert.equal(app.el('connLabel').textContent, '状态未知');
  assert.equal(app.el('deviceId').textContent, '状态未知');
  assert.equal(app.el('pairingGuide').hidden, true);
  assert.equal(app.el('syncAllBtn').disabled, true);

  // 2. 确认未配对：展示配对命令行指引但无配对输入框
  snap = baseSnapshot({
    paired: false,
    pairedKnown: true,
    deviceId: '',
    connectionState: 'unpaired',
    connectionLabel: '未配对',
    connectionDetail: '请使用 labex-daemon pair 配对',
    bindings: [],
  });
  await app.el('refreshStatusBtn').click();
  assert.equal(app.el('connLabel').textContent, '未配对');
  assert.equal(app.el('pairingGuide').hidden, false);
  assert.match(app.el('pairingCommand').textContent, /labex-daemon pair --server/);
  assert.equal(app.el('syncAllBtn').disabled, true);

  // 3. 离线 / 待确认 / 吊销 / 协议错误 / 凭据库错误均禁用同步并更新状态类名
  for (const [st, label] of [
    ['connecting', '连接中'],
    ['pending', '待确认'],
    ['retry', '离线 · 重连中'],
    ['revoked', '已吊销'],
    ['protocol', '协议不兼容'],
    ['error', '凭据库不可用'],
  ]) {
    snap = baseSnapshot({ connectionState: st, connectionLabel: label, connectionDetail: label });
    await app.tickPoll();
    assert.equal(app.el('connPill').className, 'status-pill is-' + st);
    assert.equal(app.el('syncAllBtn').disabled, true);
  }

  // 4. 在线但无绑定禁用同步
  snap = baseSnapshot({ bindings: [] });
  await app.tickPoll();
  assert.equal(app.el('syncAllBtn').disabled, true);
  assert.match(app.el('bindingsList').collectText(), /尚未绑定本地目录/);

  // 5. 活动同步（含超时收尾中）与混合最近结果：不把部分成功合并伪报完成
  snap = baseSnapshot({
    syncing: true,
    activeSyncs: [
      { operationId: 3, workspaceId: '42', phase: 'pull_sent', page: 1, files: 0, appliedFiles: 0, cursor: 7 },
      { operationId: 4, workspaceId: '73', phase: 'applying', page: 2, hasMore: true, files: 5, appliedFiles: 3, cursor: 11 },
      { operationId: 5, workspaceId: '99', phase: 'timed_out', errorKind: 'timeout', error: '同步响应超时' },
    ],
    recentSyncs: [
      { workspaceId: '10', state: 'completed', files: 4, appliedFiles: 4, cursor: 20, totalMs: 120, recordedAt: '2026-12-08T08:00:00Z' },
      { workspaceId: '11', state: 'failed', errorKind: 'apply', error: 'disk full', files: 2, appliedFiles: 0, recordedAt: '2026-12-08T07:59:00Z' },
      { workspaceId: '12', state: 'timed_out', errorKind: 'timeout', error: '响应超时', recordedAt: '2026-12-08T07:58:00Z' },
    ],
  });
  await app.tickPoll();
  assert.equal(app.el('syncAllBtn').disabled, true);
  const activeText = app.el('activeSyncsList').collectText();
  assert.match(activeText, /等待云端/);
  assert.match(activeText, /写盘应用/);
  assert.match(activeText, /响应超时/);
  const recentRows = app.el('recentSyncsList').children.map((li) => li.collectText());
  assert.match(recentRows[0], /完成/);
  assert.match(recentRows[1], /失败.*disk full/);
  assert.match(recentRows[2], /超时/);
});

test('recentSyncs 缺失或未知 state 绝不误报完成，并如实展示已有错误', async () => {
  const snap = baseSnapshot({
    recentSyncs: [
      { workspaceId: '10', state: 'completed', files: 1, appliedFiles: 1, recordedAt: '2026-12-08T08:01:00Z' },
      { workspaceId: '13', files: 2, appliedFiles: 2, cursor: 9, recordedAt: '2026-12-08T07:57:00Z' },
      { workspaceId: '14', state: 'partial_pending', files: 3, appliedFiles: 1, recordedAt: '2026-12-08T07:56:00Z' },
      { workspaceId: '15', state: 'weird_state', errorKind: 'transport', error: 'broken pipe', recordedAt: '2026-12-08T07:55:00Z' },
      { workspaceId: '16', error: 'write failed', recordedAt: '2026-12-08T07:54:00Z' },
    ],
  });
  const app = await bootUIApp({ fetchImpl: createFetchStub({ capabilities: null, status: () => makeJSONResponse(200, snap) }) });
  const rows = app.el('recentSyncsList').children.map((li) => li.collectText());
  assert.equal(rows.length, 5);
  assert.match(rows[0], /完成/);
  assert.equal(rows[1].includes('完成'), false);
  assert.match(rows[1], /状态未标注|状态未知/);
  assert.equal(rows[2].includes('完成'), false);
  assert.match(rows[2], /状态未知/);
  assert.equal(rows[3].includes('完成'), false);
  assert.match(rows[3], /状态未知.*broken pipe/);
  assert.equal(rows[4].includes('完成'), false);
  assert.match(rows[4], /状态未标注.*write failed/);
});

test('状态刷新防重入，且慢返回旧响应绝不覆盖较新响应', async () => {
  const firstDef = createDeferred();
  const secondDef = createDeferred();
  let statusCall = 0;

  const app = await bootUIApp({
    fetchImpl: createFetchStub({
      capabilities: null,
      status: () => {
        statusCall += 1;
        if (statusCall === 1) return firstDef.promise;
        if (statusCall === 2) return secondDef.promise;
        return makeJSONResponse(200, baseSnapshot());
      },
    }),
  });

  // 第一次自动轮询还在等待，再次定时 tick 必须跳过（防重入）
  assert.equal(statusCall, 1);
  await app.tickPoll();
  assert.equal(statusCall, 1);

  // 用户手动点击“刷新状态”立即发起第二次请求
  const manualRefreshPromise = app.el('refreshStatusBtn').click();
  assert.equal(statusCall, 2);

  // 第二次更新先回来：已连接
  secondDef.resolve(makeJSONResponse(200, baseSnapshot({
    connectionState: 'connected',
    connectionLabel: '在线 · 已连接',
    bindings: [{ projectId: 88, localPath: '/new', cursor: 99 }],
  })));
  await manualRefreshPromise;
  assert.equal(app.el('connLabel').textContent, '在线 · 已连接');
  assert.match(app.el('bindingsList').collectText(), /project 88/);

  // 第一次慢请求随后才返回旧状态（离线重连）：不得覆盖较新画面
  firstDef.resolve(makeJSONResponse(200, baseSnapshot({
    connectionState: 'retry',
    connectionLabel: '离线 · 重连中',
    bindings: [{ projectId: 1, localPath: '/old', cursor: 1 }],
  })));
  await flushMicrotasks();
  assert.equal(app.el('connLabel').textContent, '在线 · 已连接');
  assert.match(app.el('bindingsList').collectText(), /project 88/);
  assert.equal(app.el('bindingsList').collectText().includes('project 1 '), false);
});
