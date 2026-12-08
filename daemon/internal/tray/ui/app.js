(() => {
  const POLL_INTERVAL_MS = 2000;
  const THEME_STORAGE_KEY = 'labex-tray-ui-theme';

  const els = {
    connPill: document.getElementById('connPill'),
    connLabel: document.getElementById('connLabel'),
    versionPill: document.getElementById('versionPill'),
    webDevicesLink: document.getElementById('webDevicesLink'),
    themeToggleBtn: document.getElementById('themeToggleBtn'),
    alertBox: document.getElementById('alertBox'),
    platformBadge: document.getElementById('platformBadge'),
    deviceName: document.getElementById('deviceName'),
    deviceId: document.getElementById('deviceId'),
    serverUrl: document.getElementById('serverUrl'),
    credLocation: document.getElementById('credLocation'),
    pendingInfo: document.getElementById('pendingInfo'),
    stateDir: document.getElementById('stateDir'),
    bindingCount: document.getElementById('bindingCount'),
    bindingsList: document.getElementById('bindingsList'),
    syncStateTag: document.getElementById('syncStateTag'),
    capSync: document.getElementById('capSync'),
    capRuleset: document.getElementById('capRuleset'),
    capExec: document.getElementById('capExec'),
    recentSyncsList: document.getElementById('recentSyncsList')
  };

  function applyTheme(mode) {
    if (mode === 'dark' || mode === 'light') {
      document.documentElement.setAttribute('data-theme', mode);
    } else {
      document.documentElement.removeAttribute('data-theme');
    }
  }

  function initTheme() {
    const saved = localStorage.getItem(THEME_STORAGE_KEY);
    if (saved) applyTheme(saved);
    els.themeToggleBtn.addEventListener('click', () => {
      const current = document.documentElement.getAttribute('data-theme');
      const prefersDark = window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches;
      const isDark = current ? current === 'dark' : prefersDark;
      const next = isDark ? 'light' : 'dark';
      applyTheme(next);
      localStorage.setItem(THEME_STORAGE_KEY, next);
    });
  }

  function clearChildren(node) {
    while (node.firstChild) node.removeChild(node.firstChild);
  }

  function appendListNote(listEl, text) {
    const li = document.createElement('li');
    li.className = 'empty-note';
    li.textContent = text;
    listEl.appendChild(li);
  }

  function renderBindings(bindings) {
    clearChildren(els.bindingsList);
    const items = Array.isArray(bindings) ? bindings : [];
    els.bindingCount.textContent = items.length + ' 条';
    if (items.length === 0) {
      appendListNote(els.bindingsList, '尚未绑定本地目录；请通过 --bind 或 config.json 配置映射。');
      return;
    }
    for (const item of items) {
      const li = document.createElement('li');
      li.className = 'list-row';
      const left = document.createElement('div');
      const title = document.createElement('strong');
      title.textContent = 'project ' + item.projectId;
      const pathSpan = document.createElement('div');
      pathSpan.className = 'mono';
      pathSpan.textContent = item.localPath || '-';
      left.appendChild(title);
      left.appendChild(pathSpan);

      const right = document.createElement('span');
      right.className = 'tag-pill mono';
      right.textContent = item.cursorError ? ('游标异常: ' + item.cursorError) : ('cursor ' + (item.cursor ?? 0));
      li.appendChild(left);
      li.appendChild(right);
      els.bindingsList.appendChild(li);
    }
  }

  function renderRecentSyncs(records, syncing, lastSyncMessage) {
    clearChildren(els.recentSyncsList);
    els.syncStateTag.textContent = syncing ? '同步中…' : (lastSyncMessage || '空闲');
    const items = Array.isArray(records) ? records : [];
    if (items.length === 0) {
      appendListNote(els.recentSyncsList, '本次运行尚未收到同步记录。');
      return;
    }
    for (const rec of items) {
      const li = document.createElement('li');
      li.className = 'list-row';
      const left = document.createElement('div');
      const title = document.createElement('strong');
      title.textContent = rec.workspaceId ? ('project ' + rec.workspaceId) : '同步事件';
      const detail = document.createElement('div');
      detail.className = 'mono';
      detail.textContent = rec.error
        ? ('失败: ' + rec.error)
        : (rec.files + ' 文件 · total ' + rec.totalMs + 'ms (pull ' + rec.pullingMs + ' / verify ' + rec.verifyingMs + ' / apply ' + rec.applyingMs + ' / journal ' + rec.journalMs + ')');
      left.appendChild(title);
      left.appendChild(detail);

      const timeTag = document.createElement('span');
      timeTag.className = 'tag-pill mono';
      timeTag.textContent = rec.recordedAt ? new Date(rec.recordedAt).toLocaleTimeString() : '-';
      li.appendChild(left);
      li.appendChild(timeTag);
      els.recentSyncsList.appendChild(li);
    }
  }

  function renderStatus(snap) {
    const state = snap.connectionState || 'connecting';
    els.connPill.className = 'status-pill is-' + state;
    els.connLabel.textContent = snap.connectionLabel || state;
    els.versionPill.textContent = snap.daemonVersion || 'dev';
    els.platformBadge.textContent = (snap.os || '-') + '/' + (snap.arch || '-') + (snap.traySupported ? ' · 原生托盘' : ' · 仅本地UI');

    els.deviceName.textContent = snap.deviceName || '-';
    // 空的 deviceId 不等于「未配对」：只有确认无凭据（pairedKnown &&
    // !paired）才是未配对；从未读到过凭据库时是「状态未知」。
    if (snap.deviceId) {
      els.deviceId.textContent = snap.deviceId;
    } else if (snap.pairedKnown === false) {
      els.deviceId.textContent = '状态未知';
    } else if (snap.paired === false) {
      els.deviceId.textContent = '未配对';
    } else {
      els.deviceId.textContent = '-';
    }
    els.serverUrl.textContent = snap.serverUrl || '-';
    els.credLocation.textContent = snap.credentialLocation || '-';
    els.stateDir.textContent = snap.stateDir || '-';

    const pendingWS = Array.isArray(snap.pendingWorkspaces) ? snap.pendingWorkspaces : [];
    els.pendingInfo.textContent = pendingWS.length > 0
      ? snap.pendingCount + ' 条（项目 ' + pendingWS.join(', ') + '）'
      : String(snap.pendingCount || 0);

    if (snap.serverUrl && /^https?:\/\//i.test(snap.serverUrl)) {
      els.webDevicesLink.href = snap.serverUrl.replace(/\/+$/, '') + '/devices';
      els.webDevicesLink.hidden = false;
    } else {
      els.webDevicesLink.hidden = true;
    }

    const alertMsg = snap.credentialError || (state !== 'connected' ? snap.connectionDetail : '');
    if (alertMsg) {
      els.alertBox.textContent = alertMsg;
      els.alertBox.className = (state === 'revoked' || state === 'protocol' || state === 'error')
        ? 'alert is-danger'
        : 'alert';
      els.alertBox.hidden = false;
    } else {
      els.alertBox.hidden = true;
    }

    const caps = snap.capabilities || {};
    els.capSync.textContent = caps.sync ? '已启用' : '未启用';
    els.capRuleset.textContent = caps.ruleset ? '已启用' : '尚未启用（D2 未落地）';
    els.capExec.textContent = caps.exec ? '已启用' : '尚未启用（D3 未落地）';

    renderBindings(snap.bindings);
    renderRecentSyncs(snap.recentSyncs, Boolean(snap.syncing), snap.lastSyncMessage);
  }

  async function refresh() {
    try {
      const resp = await fetch('/api/status', { cache: 'no-store' });
      if (!resp.ok) throw new Error('HTTP ' + resp.status);
      const data = await resp.json();
      renderStatus(data);
    } catch (err) {
      els.connPill.className = 'status-pill is-error';
      els.connLabel.textContent = '本地状态服务不可达';
      els.alertBox.textContent = '无法读取本地状态接口（daemon 可能已停止）：' + err.message;
      els.alertBox.className = 'alert is-danger';
      els.alertBox.hidden = false;
    }
  }

  initTheme();
  refresh();
  setInterval(refresh, POLL_INTERVAL_MS);
})();
