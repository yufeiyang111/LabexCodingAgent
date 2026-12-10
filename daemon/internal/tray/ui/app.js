(() => {
  const POLL_INTERVAL_MS = 2000;
  const THEME_KEY = 'labex-tray-ui-theme';
  const SYNC_STATE_LABELS = {
    notify_received: '收到云端通知', notify_deferred: '排队等待补充对账', pull_sent: '等待云端响应',
    batch_started: '开始接收同步批次', chunk_received: '接收分片中', batch_complete: '分片收齐待校验',
    applying: '正在写盘应用', page_applied: '本页已写盘（等待确认）', journal_committed: '已提交同步日志',
    completed: '完成', failed: '失败', timed_out: '响应超时', detached: '连接已断开',
  };
  const labelOf = (table, key, fallback) => (Object.prototype.hasOwnProperty.call(table, key) ? table[key] : fallback);
  const SOURCE_LABELS = { manual: '手动触发', notify: '云端通知', pull_all: '全量拉取' };
  const SESSION_REASONS = {
    exchanging: '正在验证桌面窗口会话…',
    readonly: '当前通过浏览器只读打开；如需执行操作请从桌面窗口打开',
    rejected: '窗口来源验证未通过，当前只读',
    failed: '一次性凭证已使用或过期，请重新从桌面窗口打开',
    revoked: '当前窗口会话已过期或被撤销，请重新打开桌面窗口获取新会话',
  };
  const ELEMENT_IDS = [
    'connPill', 'connLabel', 'versionPill', 'refreshStatusBtn', 'webDevicesLink', 'themeToggleBtn',
    'alertBox', 'pairingGuide', 'pairingCommand', 'platformBadge', 'deviceName', 'deviceId',
    'serverUrl', 'credLocation', 'pendingInfo', 'stateDir', 'bindingCount', 'bindingsList',
    'syncStateTag', 'syncAllBtn', 'syncActionNote', 'syncFeedback', 'capSync', 'capRuleset',
    'capExec', 'activeSyncsCount', 'activeSyncsList', 'recentSyncsList', 'shutdownSection',
    'shutdownBtn', 'shutdownNote', 'shutdownConfirmBox', 'confirmShutdownBtn',
    'cancelShutdownBtn', 'shutdownStatusBox',
  ];
  const els = Object.fromEntries(ELEMENT_IDS.map((id) => [id, document.getElementById(id)]));
  const session = { mode: 'readonly', capabilities: [], reason: '' };
  const state = {
    snapshot: null, statusUnreachable: false, statusSeq: 0, latestAppliedSeq: 0, statusInFlight: 0,
    manualRefreshPending: false, pollTimer: null, syncSubmitting: false, syncFeedback: null,
    acceptedBaselineKey: '', sawActiveSinceAccepted: false, shutdownConfirmOpen: false,
    shutdownSubmitting: false, shuttingDown: false, shutdownFeedback: null,
  };

  const hasCap = (name) => session.mode === 'ready' && session.capabilities.includes(name);
  const getActiveSyncs = (snap) => (snap && Array.isArray(snap.activeSyncs) ? snap.activeSyncs : []);
  const isSyncActive = (snap) => Boolean(snap && (snap.syncing || getActiveSyncs(snap).length > 0));
  const formatErr = (x) => (x && x.error ? ((x.errorKind ? ('[' + x.errorKind + '] ') : '') + x.error) : '');
  const formatSyncMetrics = (rec) => [
    '写盘 ' + (rec.appliedFiles ?? rec.files ?? 0) + ' / 包内 ' + (rec.files ?? 0) + ' 文件',
    rec.cursor ? ('cursor ' + rec.cursor) : '',
    rec.totalMs > 0 ? ('total ' + rec.totalMs + 'ms') : '',
  ].filter(Boolean).join(' · ');
  const setSessionState = (mode, caps = [], reason = '') => {
    session.mode = mode; session.capabilities = caps; session.reason = reason;
  };
  const recentKey = (recs) => (!Array.isArray(recs) || recs.length === 0)
    ? '' : [recs[0].workspaceId || '', recs[0].operationId || '', recs[0].state || '', recs[0].recordedAt || ''].join(':');
  const formatTime = (iso) => {
    if (!iso) return '-';
    const d = new Date(iso);
    return Number.isNaN(d.getTime()) ? '-' : d.toLocaleTimeString();
  };
  const makeNode = (tag, cls, text) => {
    const node = document.createElement(tag);
    if (cls) node.className = cls;
    if (text !== undefined) node.textContent = text;
    return node;
  };

  function initTheme() {
    const apply = (m) => (m === 'dark' || m === 'light') ? document.documentElement.setAttribute('data-theme', m) : document.documentElement.removeAttribute('data-theme');
    const saved = localStorage.getItem(THEME_KEY);
    if (saved) apply(saved);
    els.themeToggleBtn.addEventListener('click', () => {
      const cur = document.documentElement.getAttribute('data-theme');
      const next = (cur ? cur === 'dark' : Boolean(window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches)) ? 'light' : 'dark';
      apply(next); localStorage.setItem(THEME_KEY, next);
    });
  }

  function renderRowList(listEl, emptyText, items, mapItem) {
    while (listEl.firstChild) listEl.removeChild(listEl.firstChild);
    if (!Array.isArray(items) || items.length === 0) {
      listEl.appendChild(makeNode('li', 'empty-note', emptyText));
      return;
    }
    for (const item of items) {
      const m = mapItem(item);
      const li = makeNode('li', 'list-row');
      const left = makeNode('div');
      left.appendChild(makeNode('strong', '', m.title));
      left.appendChild(makeNode('div', 'mono', m.detail));
      li.appendChild(left);
      li.appendChild(makeNode('span', 'tag-pill mono', m.tag));
      listEl.appendChild(li);
    }
  }

  function sessionUnavailableReason(cap) {
    if (session.mode !== 'ready') return session.reason || SESSION_REASONS[session.mode] || SESSION_REASONS.readonly;
    return hasCap(cap) ? '' : ('当前窗口会话缺少 ' + cap + ' 权限');
  }

  function syncDisableReason(snap) {
    if (state.shuttingDown) return '后台服务正在退出…';
    if (state.syncSubmitting) return '正在发送同步请求…';
    if (state.statusUnreachable || !snap) return '本地状态服务不可达，暂无法同步';
    const sReason = sessionUnavailableReason('sync');
    if (sReason) return sReason;
    if (snap.pairedKnown === false) return '凭据状态未知，暂无法同步';
    if (!snap.paired) return '本机尚未配对，请先运行 labex-daemon pair';
    if (!Array.isArray(snap.bindings) || snap.bindings.length === 0) return '尚未绑定本地目录，请先配置 --bind 或 config.json';
    if (snap.capabilities && snap.capabilities.sync === false) return '当前设备未启用文件同步能力';
    if (snap.connectionState !== 'connected') return '设备尚未在线（当前：' + (snap.connectionLabel || snap.connectionState) + '）';
    if (isSyncActive(snap)) return '已有同步活动正在进行，请等待当前任务完成';
    return '';
  }

  function renderFeedback(boxEl, fb) {
    boxEl.hidden = !fb || !fb.message;
    boxEl.textContent = boxEl.hidden ? '' : fb.message;
    boxEl.className = (!boxEl.hidden && fb.kind === 'danger') ? 'feedback is-danger'
      : (!boxEl.hidden && fb.kind === 'info' ? 'feedback is-info' : 'feedback');
  }

  function renderControls() {
    const snap = state.snapshot;
    els.refreshStatusBtn.disabled = state.shuttingDown || state.manualRefreshPending;
    els.refreshStatusBtn.textContent = state.manualRefreshPending ? '刷新中…' : '刷新状态';
    const syncReason = syncDisableReason(snap);
    els.syncAllBtn.disabled = Boolean(syncReason);
    els.syncActionNote.textContent = syncReason || '点击将同步本机所有已绑定本地目录。';
    renderFeedback(els.syncFeedback, state.syncFeedback);

    const isLinux = Boolean(snap && snap.os === 'linux');
    els.shutdownSection.hidden = !isLinux;
    if (!isLinux) { state.shutdownConfirmOpen = false; els.shutdownConfirmBox.hidden = true; return; }
    const sdReason = state.shuttingDown ? '正在退出后台服务…' : sessionUnavailableReason('shutdown');
    els.shutdownBtn.disabled = Boolean(sdReason) || state.shutdownSubmitting;
    els.shutdownNote.textContent = sdReason || '仅停止后台服务与同步；直接关闭窗口仍保持后台运行。';
    els.shutdownConfirmBox.hidden = !state.shutdownConfirmOpen || state.shuttingDown;
    els.confirmShutdownBtn.disabled = state.shutdownSubmitting || state.shuttingDown;
    els.cancelShutdownBtn.disabled = state.shutdownSubmitting || state.shuttingDown;
    renderFeedback(els.shutdownStatusBox, state.shutdownFeedback);
  }

  function renderSyncSections(snap) {
    const bindings = Array.isArray(snap.bindings) ? snap.bindings : [];
    els.bindingCount.textContent = bindings.length + ' 条';
    renderRowList(els.bindingsList, '尚未绑定本地目录；请通过 --bind 或 config.json 配置映射。', bindings, (b) => ({
      title: 'project ' + b.projectId,
      detail: b.localPath || '-',
      tag: b.cursorError ? ('游标异常: ' + b.cursorError) : ('cursor ' + (b.cursor ?? 0)),
    }));

    const actives = getActiveSyncs(snap);
    els.activeSyncsCount.textContent = actives.length + ' 项';
    renderRowList(els.activeSyncsList, '当前无进行中的同步活动。', actives, (act) => {
      const phase = labelOf(SYNC_STATE_LABELS, act.phase, act.phase || '进行中');
      const src = labelOf(SOURCE_LABELS, act.source, act.source || '');
      const detail = formatErr(act) || [
        act.page ? ('第 ' + act.page + ' 页' + (act.hasMore ? '（仍有续页）' : '')) : '',
        '包内 ' + (act.files ?? 0) + ' / 写盘 ' + (act.appliedFiles ?? 0) + ' 文件',
        act.cursor ? ('cursor ' + act.cursor) : '',
      ].filter(Boolean).join(' · ');
      return { title: 'project ' + act.workspaceId + ' · ' + phase + (src ? ('（' + src + '）') : ''), detail, tag: act.phase || '-' };
    });

    els.syncStateTag.textContent = isSyncActive(snap)
      ? ('同步中（' + (actives.length || 1) + ' 项活动）') : (snap.lastSyncMessage || '空闲');
    renderRowList(els.recentSyncsList, '本次运行尚未收到同步记录。', snap.recentSyncs, (rec) => {
      const knownTerminal = rec.state === 'completed' || rec.state === 'failed' || rec.state === 'timed_out';
      const outcome = knownTerminal ? SYNC_STATE_LABELS[rec.state] : (rec.state ? '状态未知' : '状态未标注');
      const errText = formatErr(rec);
      const detail = errText
        ? (outcome + ': ' + errText)
        : ((rec.state === 'failed' || rec.state === 'timed_out') ? (outcome + ': 同步未正常结束') : formatSyncMetrics(rec));
      return { title: (rec.workspaceId ? ('project ' + rec.workspaceId) : '同步事件') + ' · ' + outcome, detail, tag: formatTime(rec.recordedAt) };
    });
  }

  function renderStatus(snap) {
    state.snapshot = snap;
    state.statusUnreachable = false;
    if (state.syncFeedback && state.syncFeedback.kind === 'accepted') {
      if (isSyncActive(snap)) {
        state.sawActiveSinceAccepted = true;
      } else if (state.sawActiveSinceAccepted || recentKey(snap.recentSyncs) !== state.acceptedBaselineKey) {
        state.syncFeedback = null;
      }
    }

    const connState = snap.connectionState || 'connecting';
    els.connPill.className = 'status-pill is-' + connState;
    els.connLabel.textContent = snap.connectionLabel || connState;
    els.versionPill.textContent = snap.daemonVersion || 'dev';
    els.platformBadge.textContent = (snap.os || '-') + '/' + (snap.arch || '-') + (snap.traySupported ? ' · 原生托盘' : ' · 仅本地UI');
    els.deviceName.textContent = snap.deviceName || '-';
    // 空的 deviceId 不等于「未配对」：只有确认无凭据（pairedKnown && !paired）才是未配对。
    els.deviceId.textContent = snap.deviceId ? snap.deviceId
      : (snap.pairedKnown === false ? '状态未知' : (snap.paired === false ? '未配对' : '-'));
    els.serverUrl.textContent = snap.serverUrl || '-';
    els.credLocation.textContent = snap.credentialLocation || '-';
    els.stateDir.textContent = snap.stateDir || '-';

    const pending = Array.isArray(snap.pendingWorkspaces) ? snap.pendingWorkspaces : [];
    els.pendingInfo.textContent = pending.length > 0 ? (snap.pendingCount + ' 条（项目 ' + pending.join(', ') + '）') : String(snap.pendingCount || 0);

    const hasServerURL = Boolean(snap.serverUrl && /^https?:\/\//i.test(snap.serverUrl));
    els.webDevicesLink.hidden = !hasServerURL;
    if (hasServerURL) els.webDevicesLink.href = snap.serverUrl.replace(/\/+$/, '') + '/devices';

    const unpaired = Boolean(snap.pairedKnown && !snap.paired && connState === 'unpaired');
    els.pairingGuide.hidden = !unpaired;
    if (unpaired) els.pairingCommand.textContent = 'labex-daemon pair --server ' + (hasServerURL ? snap.serverUrl.replace(/\/+$/, '') : '<URL>') + ' --code <CODE>';

    const alertMsg = snap.credentialError || (connState !== 'connected' ? snap.connectionDetail : '');
    els.alertBox.hidden = !alertMsg;
    if (alertMsg) {
      els.alertBox.textContent = alertMsg;
      els.alertBox.className = (connState === 'revoked' || connState === 'protocol' || connState === 'error') ? 'alert is-danger' : 'alert';
    }

    const caps = snap.capabilities || {};
    els.capSync.textContent = caps.sync ? '已启用' : '未启用';
    els.capRuleset.textContent = caps.ruleset ? '已启用' : '尚未启用（D2 未落地）';
    els.capExec.textContent = caps.exec ? '已启用' : '尚未启用（D3 未落地）';
    renderSyncSections(snap);
    renderControls();
  }

  const readJSONSafe = async (resp) => { try { return await resp.json(); } catch (_) { return null; } };

  function enterShuttingDownState() {
    state.shuttingDown = true; state.shutdownSubmitting = false; state.shutdownConfirmOpen = false;
    if (state.pollTimer !== null) { clearInterval(state.pollTimer); state.pollTimer = null; }
    els.connPill.className = 'status-pill is-unknown';
    els.connLabel.textContent = '正在退出后台服务';
    els.alertBox.textContent = '正在退出：后台服务正在完成在途写盘并安全释放锁。';
    els.alertBox.className = 'alert'; els.alertBox.hidden = false;
    state.shutdownFeedback = { kind: 'info', message: '正在退出：后台服务正在清理并停止运行，本窗口可关闭。' };
    renderControls();
  }

  async function refreshStatus({ manual = false } = {}) {
    if (state.shuttingDown || (!manual && state.statusInFlight > 0) || (manual && state.manualRefreshPending)) return;
    const seq = ++state.statusSeq;
    state.statusInFlight += 1;
    if (manual) { state.manualRefreshPending = true; renderControls(); }
    try {
      const resp = await fetch('/api/status', { cache: 'no-store' });
      const data = await readJSONSafe(resp);
      if (!resp.ok) {
        if (resp.status === 503 && data && data.code === 'service_stopping') { enterShuttingDownState(); return; }
        throw new Error((data && data.message) || ('HTTP ' + resp.status));
      }
      if (!data) throw new Error('无效状态响应');
      if (state.shuttingDown || seq < state.latestAppliedSeq) return;
      state.latestAppliedSeq = seq;
      renderStatus(data);
    } catch (err) {
      if (state.shuttingDown || seq < state.latestAppliedSeq) return;
      state.latestAppliedSeq = seq;
      state.statusUnreachable = true;
      els.connPill.className = 'status-pill is-error';
      els.connLabel.textContent = '本地状态服务不可达';
      els.alertBox.textContent = '无法读取本地状态接口（daemon 可能已停止）：' + err.message;
      els.alertBox.className = 'alert is-danger';
      els.alertBox.hidden = false;
      renderControls();
    } finally {
      state.statusInFlight = Math.max(0, state.statusInFlight - 1);
      if (manual) state.manualRefreshPending = false;
      if (!state.shuttingDown) renderControls();
    }
  }

  function startJSONPost(path, payload) {
    let body = JSON.stringify(payload);
    payload = null;
    try {
      return fetch(path, {
        method: 'POST', credentials: 'same-origin', cache: 'no-store',
        headers: { 'Content-Type': 'application/json' }, body,
      });
    } finally { body = ''; }
  }

  async function readJSONResponse(respPromise) {
    const resp = await respPromise;
    const data = await readJSONSafe(resp);
    return { resp, data, code: data && data.code ? String(data.code) : '', message: data && data.message ? String(data.message) : ('HTTP ' + resp.status) };
  }

  function startBootstrapExchange(token) {
    let payload = { bootstrap: token };
    token = '';
    try { return startJSONPost('/api/session', payload); }
    catch (err) { return Promise.reject(err); }
    finally { payload.bootstrap = ''; payload = null; }
  }

  async function awaitSessionExchange(respPromise) {
    try {
      const { resp, data, code, message } = await readJSONResponse(respPromise);
      if (!resp.ok) {
        if (resp.status === 503 && code === 'service_stopping') { enterShuttingDownState(); return; }
        setSessionState('failed', [], message + '；请关闭后重新从桌面窗口打开');
      } else if (!data || data.authenticated !== true) {
        setSessionState('failed', [], '会话建立失败，当前保持只读');
      } else {
        setSessionState('ready', Array.isArray(data.capabilities) ? data.capabilities.slice() : [], '');
      }
    } catch (_) {
      if (state.shuttingDown) return;
      setSessionState('failed', [], '无法兑换桌面窗口会话，当前保持只读');
    }
    renderControls();
  }

  const isExactLoopbackOrigin = (o) => {
    const m = /^http:\/\/127\.0\.0\.1:([1-9][0-9]{0,4})$/.exec(o);
    return Boolean(m && Number(m[1]) <= 65535);
  };

  function consumeBootstrapOnce() {
    const pageOrigin = window.location ? String(window.location.origin || '') : '';
    let injected = window.__LABEX_UI_BOOTSTRAP__;
    try { delete window.__LABEX_UI_BOOTSTRAP__; } catch (_) {}
    try { if ('__LABEX_UI_BOOTSTRAP__' in window) window.__LABEX_UI_BOOTSTRAP__ = undefined; } catch (_) {}
    if (injected == null) { setSessionState('readonly'); renderControls(); return; }
    const injectedOrigin = typeof injected === 'object' && !Array.isArray(injected) ? injected.origin : '';
    let token = typeof injected === 'object' && !Array.isArray(injected) && typeof injected.token === 'string' ? injected.token : '';
    try { if (typeof injected === 'object' && injected !== null && 'token' in injected) injected.token = ''; } catch (_) {}
    injected = null;
    if (!isExactLoopbackOrigin(pageOrigin) || injectedOrigin !== pageOrigin || token.length === 0 || /\s/.test(token)) {
      token = ''; setSessionState('rejected', [], '窗口来源 Origin 校验未通过，已忽略本次本地凭证（保持只读）'); renderControls(); return;
    }
    setSessionState('exchanging'); renderControls();
    const respPromise = startBootstrapExchange(token);
    token = '';
    awaitSessionExchange(respPromise);
  }

  async function runProtectedAction(path, { flagKey, feedbackKey, pendingMsg, prefix, onSuccess }) {
    state[flagKey] = true;
    state[feedbackKey] = { kind: 'info', message: pendingMsg };
    renderControls();
    try {
      const { resp, code, message } = await readJSONResponse(startJSONPost(path, {}));
      if (resp.status === 202 || (path === '/api/shutdown' && resp.status === 503 && code === 'service_stopping')) {
        onSuccess();
      } else {
        const unauth = resp.status === 401 || code === 'session_expired' || code === 'session_revoked' || code === 'unauthorized';
        if (unauth) {
          setSessionState('revoked', [], SESSION_REASONS.revoked);
          state.shutdownConfirmOpen = false;
        }
        state[feedbackKey] = { kind: 'danger', message: unauth ? SESSION_REASONS.revoked : (message || (prefix + '（HTTP ' + resp.status + '）')) };
        if (path === '/api/sync' && (resp.status === 409 || resp.status === 503)) refreshStatus({ manual: false });
      }
    } catch (err) {
      state[feedbackKey] = { kind: 'danger', message: prefix + '：' + err.message };
    } finally {
      state[flagKey] = false;
      renderControls();
    }
  }

  els.refreshStatusBtn.addEventListener('click', () => refreshStatus({ manual: true }));
  els.syncAllBtn.addEventListener('click', () => {
    if (syncDisableReason(state.snapshot)) return;
    return runProtectedAction('/api/sync', {
      flagKey: 'syncSubmitting', feedbackKey: 'syncFeedback',
      pendingMsg: '正在向后台发送同步请求…', prefix: '发送同步请求失败',
      onSuccess: () => {
        state.acceptedBaselineKey = recentKey(state.snapshot && state.snapshot.recentSyncs);
        state.sawActiveSinceAccepted = false;
        state.syncFeedback = { kind: 'accepted', message: '同步请求已接受，正在等待同步状态更新（结果以下方同步活动与最近记录为准）。' };
        refreshStatus({ manual: false });
      },
    });
  });
  els.shutdownBtn.addEventListener('click', () => {
    if (!hasCap('shutdown') || state.shuttingDown) return;
    state.shutdownConfirmOpen = true;
    state.shutdownFeedback = null;
    renderControls();
  });
  els.cancelShutdownBtn.addEventListener('click', () => { state.shutdownConfirmOpen = false; renderControls(); });
  els.confirmShutdownBtn.addEventListener('click', () => {
    if (state.shuttingDown || state.shutdownSubmitting || !hasCap('shutdown')) return;
    return runProtectedAction('/api/shutdown', {
      flagKey: 'shutdownSubmitting', feedbackKey: 'shutdownFeedback',
      pendingMsg: '正在请求停止后台服务…', prefix: '发送退出请求失败',
      onSuccess: enterShuttingDownState,
    });
  });

  initTheme();
  consumeBootstrapOnce();
  refreshStatus({ manual: false });
  state.pollTimer = setInterval(() => refreshStatus({ manual: false }), POLL_INTERVAL_MS);
})();
