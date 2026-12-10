'use strict';

// Android Web Desktop browser client. One script serves both the login page
// and the console; the console part only runs when #loginForm is absent.

const byId = id => document.getElementById(id);
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));

class ApiError extends Error {
  constructor(message, status = 0, retryAfter = 0) {
    super(message);
    this.status = status;
    this.retryAfter = retryAfter;
  }
}

function describeStatus(status) {
  if (status === 0) return '无法连接设备，请检查网络或设备是否在线';
  if (status === 403) return '请求被拒绝，请刷新页面后重试';
  if (status === 409) return '设备正在维护，请稍后重试';
  if (status === 429) return '请求过于频繁，请稍后重试';
  if (status >= 500) return '设备服务暂时不可用（HTTP ' + status + '）';
  return '请求失败（HTTP ' + status + '）';
}

// api() performs one request against the device and always throws ApiError
// with a readable Chinese message. A raw body (file upload) is passed through
// unchanged with its own content type.
async function api(path, method = 'GET', data = null, { raw = null, contentType = '' } = {}) {
  const options = { method, credentials: 'same-origin', cache: 'no-store' };
  if (method === 'POST') {
    options.headers = { 'X-Desktop-Action': '1', 'Content-Type': contentType || 'application/json' };
    options.body = raw ?? JSON.stringify(data || {});
  }
  let response;
  try {
    response = await fetch(path, options);
  } catch {
    throw new ApiError(describeStatus(0), 0);
  }
  let result = null;
  try { result = await response.json(); } catch { result = null; }
  if (response.status === 401 && !byId('loginForm')) {
    location.reload();
    throw new ApiError('登录已过期，请重新登录', 401);
  }
  if (!response.ok) {
    const retryAfter = Number(response.headers.get('Retry-After')) || 0;
    throw new ApiError(result?.error || describeStatus(response.status), response.status, retryAfter);
  }
  return result ?? {};
}

// ---- login page -------------------------------------------------------------

const loginForm = byId('loginForm');
if (loginForm) {
  const submit = loginForm.querySelector('button[type=submit]');
  const error = byId('loginError');
  let lockTimer = 0;
  const lockFor = seconds => {
    clearInterval(lockTimer);
    let left = Math.max(1, Math.ceil(seconds));
    submit.disabled = true;
    const tick = () => {
      if (left <= 0) {
        clearInterval(lockTimer);
        submit.disabled = false;
        submit.textContent = '进入控制台';
        return;
      }
      submit.textContent = '请等待 ' + left + ' 秒';
      left -= 1;
    };
    tick();
    lockTimer = setInterval(tick, 1000);
  };
  loginForm.addEventListener('submit', async event => {
    event.preventDefault();
    if (submit.disabled) return;
    error.textContent = '';
    submit.disabled = true;
    submit.setAttribute('aria-busy', 'true');
    try {
      await api('/api/login', 'POST', { password: byId('password').value });
      location.replace('/');
      return;
    } catch (err) {
      error.textContent = err.message;
      if (err.status === 429 && err.retryAfter > 0) {
        submit.removeAttribute('aria-busy');
        lockFor(err.retryAfter);
        return;
      }
    }
    submit.removeAttribute('aria-busy');
    submit.disabled = false;
  });
} else {
  startConsole();
}

// ---- console ----------------------------------------------------------------

function startConsole() {
  const VIEWS = ['desktop', 'apps', 'network', 'status', 'settings'];
  const SCREEN_INTERVAL = 1500;
  const ICONLESS_TTL = 5 * 60 * 1000; // matches the server-side metadata cache
  const ICON_TTL = 10 * 60 * 1000;
  let activeView = 'desktop';
  const firstVisit = new Set();

  // -- shared helpers ---------------------------------------------------------

  const toast = message => {
    const el = byId('toast');
    el.textContent = message;
    el.classList.add('show');
    clearTimeout(toast.timer);
    toast.timer = setTimeout(() => el.classList.remove('show'), message.length > 40 ? 6500 : 4500);
  };

  // Runs task while button shows a busy state; restores it afterwards.
  async function withBusy(button, busyLabel, task) {
    const label = button.textContent;
    button.disabled = true;
    button.setAttribute('aria-busy', 'true');
    if (busyLabel) button.textContent = busyLabel;
    try {
      return await task();
    } finally {
      button.removeAttribute('aria-busy');
      if (busyLabel) button.textContent = label;
      button.disabled = false;
    }
  }

  // poll() runs task repeatedly with setTimeout chaining, so a slow device
  // never accumulates overlapping requests. It skips work while the tab is
  // hidden or the condition is false.
  function poll(task, interval, when = () => true) {
    let timer = 0;
    let running = false;
    const schedule = () => {
      clearTimeout(timer);
      timer = setTimeout(tick, typeof interval === 'function' ? interval() : interval);
    };
    async function tick() {
      if (!running && !document.hidden && when()) {
        running = true;
        try { await task(); } catch { /* each task reports its own errors */ }
        running = false;
      }
      schedule();
    }
    schedule();
    return { now() { clearTimeout(timer); void tick(); } };
  }

  // -- confirmation dialog ------------------------------------------------------
  // One modal for every project-owned confirmation. A concurrent request is
  // rejected rather than replacing the target of an outstanding confirmation.

  const actionDialog = byId('actionDialog');
  const dialogForm = byId('actionDialogForm');
  const dialogInput = byId('actionDialogInput');
  const dialogConfirm = byId('actionDialogConfirm');
  let pendingDialog = null;

  function askAction({ title, message, target = '', confirmText = '确认', danger = false, expected = '' }) {
    if (pendingDialog || actionDialog.open) return Promise.resolve(false);
    const previous = document.activeElement;
    byId('actionDialogTitle').textContent = title;
    byId('actionDialogText').textContent = message;
    byId('actionDialogTarget').textContent = target;
    byId('actionDialogTarget').hidden = !target;
    actionDialog.classList.toggle('destructive', danger);
    byId('actionDialogInputGroup').hidden = !expected;
    byId('actionDialogLabel').textContent = expected ? '请输入「' + expected + '」确认' : '';
    dialogInput.value = '';
    dialogInput.disabled = !expected;
    dialogInput.placeholder = expected;
    dialogConfirm.textContent = confirmText;
    dialogConfirm.disabled = Boolean(expected);
    actionDialog.returnValue = 'cancel';
    return new Promise(resolve => {
      pendingDialog = { resolve, expected, previous };
      actionDialog.showModal();
      (expected ? dialogInput : byId('actionDialogCancel')).focus();
    });
  }
  dialogInput.addEventListener('input', () => {
    if (pendingDialog) dialogConfirm.disabled = Boolean(pendingDialog.expected) && dialogInput.value !== pendingDialog.expected;
  });
  dialogForm.addEventListener('submit', event => {
    event.preventDefault();
    if (!pendingDialog || dialogConfirm.disabled) return;
    if (pendingDialog.expected && dialogInput.value !== pendingDialog.expected) return;
    actionDialog.close('confirm');
  });
  for (const id of ['actionDialogCancel', 'actionDialogClose']) {
    byId(id).addEventListener('click', () => actionDialog.close('cancel'));
  }
  actionDialog.addEventListener('cancel', event => { event.preventDefault(); actionDialog.close('cancel'); });
  actionDialog.addEventListener('close', () => {
    const current = pendingDialog;
    pendingDialog = null;
    if (!current) return;
    const accepted = actionDialog.returnValue === 'confirm';
    dialogInput.value = '';
    dialogConfirm.disabled = true;
    const prev = current.previous;
    if (prev instanceof HTMLElement && prev.isConnected && !prev.hidden && !prev.disabled) prev.focus();
    current.resolve(accepted);
  });

  // -- navigation ---------------------------------------------------------------

  const viewHandlers = {};
  function showView(view) {
    if (!VIEWS.includes(view)) return;
    closeAppMenu();
    activeView = view;
    byId('workspace').className = 'workspace view-' + view;
    for (const b of document.querySelectorAll('.view-nav button')) {
      if (b.dataset.view === view) b.setAttribute('aria-current', 'page');
      else b.removeAttribute('aria-current');
    }
    const first = !firstVisit.has(view);
    firstVisit.add(view);
    viewHandlers[view]?.(first);
    window.scrollTo(0, 0);
  }
  for (const button of document.querySelectorAll('.view-nav button')) {
    button.addEventListener('click', () => showView(button.dataset.view));
  }

  // -- device status and metrics --------------------------------------------------

  async function refreshStatus() {
    try {
      const s = await api('/api/status');
      byId('deviceName').textContent = [s.manufacturer, s.model].filter(Boolean).join(' ') || 'Android 设备';
      byId('deviceInfo').textContent = '已连接 · Android ' + (s.android || '—');
      byId('androidVersion').textContent = s.android || '—';
      byId('architecture').textContent = s.abi || '—';
      byId('hostName').textContent = location.host;
      byId('version').textContent = 'v' + s.version;
      byId('online').textContent = '设备在线';
      byId('liveDot').classList.add('ok');
    } catch {
      byId('online').textContent = '连接中断';
      byId('liveDot').classList.remove('ok');
    }
  }

  const formatSize = value => typeof value === 'number' && value >= 0
    ? (value / 1073741824).toFixed(value >= 1073741824 ? 1 : 2) + ' GB' : '—';
  function setMeter(id, value) {
    byId(id).style.width = Number.isFinite(value) ? Math.max(0, Math.min(100, value)).toFixed(1) + '%' : '0%';
  }
  async function refreshMetrics() {
    try {
      const r = await api('/api/metrics');
      const cpu = typeof r.cpuPercent === 'number' ? r.cpuPercent : null;
      byId('cpuText').textContent = cpu === null ? '不可用' : cpu.toFixed(1) + '% · ' + (r.cpuCores || '—') + ' 核';
      setMeter('cpuFill', cpu);
      for (const [fill, totalKey, usedKey, labelId] of [
        ['ramFill', 'memoryTotal', 'memoryUsed', 'ramText'],
        ['storageFill', 'storageTotal', 'storageUsed', 'storageText'],
      ]) {
        const total = r[totalKey], used = r[usedKey];
        const percent = typeof total === 'number' && total > 0 && typeof used === 'number' ? used / total * 100 : null;
        byId(labelId).textContent = percent === null ? '不可用'
          : formatSize(used) + ' / ' + formatSize(total) + ' · ' + percent.toFixed(1) + '%';
        setMeter(fill, percent);
      }
      const uptime = typeof r.uptimeSeconds === 'number' ? r.uptimeSeconds : null;
      const hours = uptime === null ? 0 : Math.floor(uptime / 3600);
      byId('uptimeText').textContent = uptime === null ? '运行时间：不可用'
        : '运行时间：' + Math.floor(hours / 24) + ' 天 ' + (hours % 24) + ' 小时';
      byId('metricsNote').textContent = '实时';
    } catch {
      byId('metricsNote').textContent = '读取失败';
    }
  }

  // -- remote screen ----------------------------------------------------------------

  const screen = byId('screen');
  const empty = byId('emptyState');
  const say = message => { byId('frameStatus').textContent = message; };
  let frameUrl = '';
  let screenFailures = 0;
  let capturing = false;

  function showScreenError(message) {
    say(screenFailures > 1 ? '画面不可用 · 稍后自动重试' : '画面不可用');
    empty.style.display = 'flex';
    empty.querySelector('strong').textContent = message;
    empty.querySelector('span:last-child').textContent = '可尝试唤醒设备或检查系统显示权限';
    screen.style.display = 'none';
  }

  async function capture() {
    if (capturing || document.hidden) return;
    capturing = true;
    try {
      let response;
      try {
        response = await fetch('/api/screen?at=' + Date.now(), { cache: 'no-store', credentials: 'same-origin' });
      } catch {
        throw new Error(describeStatus(0));
      }
      if (response.status === 401) { location.reload(); return; }
      if (!response.ok) throw new Error('当前无法获取屏幕，请确认设备支持截图');
      const url = URL.createObjectURL(await response.blob());
      await new Promise(resolve => {
        screen.onload = () => {
          const previous = frameUrl;
          frameUrl = url;
          screen.style.display = 'block';
          empty.style.display = 'none';
          if (previous) URL.revokeObjectURL(previous);
          resolve();
        };
        screen.onerror = () => { URL.revokeObjectURL(url); resolve(); };
        screen.src = url;
      });
      screenFailures = 0;
      say('自动刷新 · 1.5 秒');
    } catch (err) {
      screenFailures += 1;
      showScreenError(err.message);
    } finally {
      capturing = false;
    }
  }
  // Failures back off up to 15 seconds so an unreachable device is not
  // hammered with screenshot requests.
  const screenPoll = poll(capture,
    () => Math.min(SCREEN_INTERVAL * 2 ** Math.min(screenFailures, 4), 15000),
    () => activeView === 'desktop');

  // Input actions are queued so quick taps reach the device in order and none
  // is dropped while an earlier one is still being injected.
  let controlChain = Promise.resolve();
  let refreshSoon = 0;
  function control(action, extra = {}) {
    const run = async () => {
      try {
        await api('/api/control', 'POST', { action, ...extra });
        clearTimeout(refreshSoon);
        refreshSoon = setTimeout(() => screenPoll.now(), 350);
        return true;
      } catch (err) {
        toast(err.message);
        return false;
      }
    };
    const result = controlChain.then(run);
    controlChain = result.catch(() => {});
    return result;
  }

  for (const b of document.querySelectorAll('[data-action]')) {
    b.addEventListener('click', () => void control(b.dataset.action));
  }
  for (const button of document.querySelectorAll('[data-swipe]')) {
    button.addEventListener('click', () => {
      if (!screen.naturalWidth || !screen.naturalHeight) {
        toast('屏幕画面尚未加载，请先刷新画面');
        return;
      }
      const w = screen.naturalWidth, h = screen.naturalHeight;
      const pt = (x, y) => ({ x: Math.round(w * x), y: Math.round(h * y) });
      const swipe = (from, to) => ({ ...from, x2: to.x, y2: to.y });
      const commands = {
        up: swipe(pt(0.5, 0.82), pt(0.5, 0.21)),
        down: swipe(pt(0.5, 0.20), pt(0.5, 0.82)),
        left: swipe(pt(0.82, 0.52), pt(0.18, 0.52)),
        right: swipe(pt(0.18, 0.52), pt(0.82, 0.52)),
      };
      const command = commands[button.dataset.swipe];
      if (command) void control('swipe', command);
    });
  }

  const expandButton = byId('expandDesktop');
  expandButton.addEventListener('click', async () => {
    const el = byId('desktopCol');
    try {
      if (document.fullscreenElement) await document.exitFullscreen();
      else if (el.requestFullscreen) await el.requestFullscreen();
      else throw Error('当前浏览器不支持全屏模式');
    } catch (err) {
      toast('无法进入全屏：' + err.message);
    }
  });
  document.addEventListener('fullscreenchange', () => {
    expandButton.textContent = document.fullscreenElement ? '退出全屏' : '全屏控制';
  });
  byId('refresh').addEventListener('click', () => screenPoll.now());

  function coordinates(event) {
    const rect = screen.getBoundingClientRect();
    return {
      x: Math.max(0, Math.min(screen.naturalWidth - 1, Math.round((event.clientX - rect.left) * screen.naturalWidth / rect.width))),
      y: Math.max(0, Math.min(screen.naturalHeight - 1, Math.round((event.clientY - rect.top) * screen.naturalHeight / rect.height))),
    };
  }
  let startPoint = null;
  screen.addEventListener('pointerdown', event => {
    if (!event.isPrimary) return;
    startPoint = coordinates(event);
    screen.setPointerCapture(event.pointerId);
  });
  screen.addEventListener('pointerup', event => {
    if (!startPoint) return;
    const end = coordinates(event), start = startPoint;
    startPoint = null;
    if (Math.hypot(end.x - start.x, end.y - start.y) < 20) void control('tap', start);
    else void control('swipe', { ...start, x2: end.x, y2: end.y });
  });
  screen.addEventListener('pointercancel', () => { startPoint = null; });

  // -- applications -------------------------------------------------------------------

  let apps = [];
  const appDetails = new Map();
  let detailsGeneration = 0, appListGeneration = 0;
  let renderQueued = false, appsTruncated = false, appsError = '';
  let appMenuPackage = '', appPress = null, appRenderDeferred = false, suppressLaunchPackage = '';
  let appsLoaded = false;

  function setAppMenu(pkg) {
    appMenuPackage = pkg;
    for (const row of byId('appList').querySelectorAll('.app-row')) {
      const open = row.dataset.package === pkg;
      row.querySelector('.app-menu').hidden = !open;
      row.querySelector('.app-more').setAttribute('aria-expanded', String(open));
    }
  }
  function closeAppMenu() { setAppMenu(''); }
  document.addEventListener('pointerdown', event => {
    if (appMenuPackage && !event.target.closest('.app-more,.app-menu')) closeAppMenu();
  }, true);
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && appMenuPackage) {
      const row = Array.from(byId('appList').querySelectorAll('.app-row')).find(r => r.dataset.package === appMenuPackage);
      closeAppMenu();
      row?.querySelector('.app-more')?.focus();
      event.preventDefault();
    }
  });
  function endAppPress() {
    if (appPress) { clearTimeout(appPress.timer); appPress = null; }
    if (appRenderDeferred) { appRenderDeferred = false; scheduleAppsRender(); }
  }
  window.addEventListener('pointerup', endAppPress, true);
  window.addEventListener('pointercancel', endAppPress, true);
  window.addEventListener('pointermove', e => {
    if (appPress && (Math.abs(e.clientX - appPress.x) > 12 || Math.abs(e.clientY - appPress.y) > 12)) endAppPress();
  }, true);
  function scheduleAppsRender() {
    if (renderQueued) return;
    renderQueued = true;
    setTimeout(() => { renderQueued = false; renderApps(); }, 180);
  }

  function appRow(pkg) {
    const meta = appDetails.get(pkg);
    const label = meta?.label || pkg;
    const item = document.createElement('button');
    item.className = 'app-item';
    item.type = 'button';
    item.title = '打开 ' + label;
    item.setAttribute('aria-label', '打开 ' + label);
    const icon = document.createElement('span');
    icon.className = 'app-avatar';
    icon.textContent = label.slice(0, 1).toUpperCase();
    if (meta?.hasIcon) {
      const img = document.createElement('img');
      img.className = 'app-icon';
      img.alt = '';
      img.loading = 'lazy';
      img.decoding = 'async';
      img.src = '/api/app-icon?package=' + encodeURIComponent(pkg) + '&v=' + meta.generation;
      img.onerror = () => { img.remove(); icon.textContent = label.slice(0, 1).toUpperCase(); };
      icon.replaceChildren(img);
    }
    const copy = document.createElement('span');
    copy.className = 'app-copy';
    const title = document.createElement('strong');
    title.className = 'app-title';
    title.textContent = label;
    copy.append(title);
    if (label !== pkg) {
      const sub = document.createElement('small');
      sub.className = 'app-package';
      sub.textContent = pkg;
      copy.append(sub);
    }
    item.append(icon, copy);

    const row = document.createElement('div');
    row.className = 'app-row';
    row.dataset.package = pkg;
    const more = document.createElement('button');
    more.type = 'button';
    more.className = 'app-more';
    more.textContent = '⋯';
    more.setAttribute('aria-label', '管理 ' + label);
    more.setAttribute('aria-expanded', String(appMenuPackage === pkg));
    const menu = document.createElement('div');
    menu.className = 'app-menu';
    menu.hidden = appMenuPackage !== pkg;
    const remove = document.createElement('button');
    remove.type = 'button';
    remove.className = 'danger';
    remove.textContent = '卸载 ' + label;
    remove.addEventListener('click', async () => {
      closeAppMenu();
      if (!await askAction({ title: '卸载应用', message: '卸载可能删除此应用的数据，请确认操作。', target: label + ' · ' + pkg, confirmText: '确认卸载', danger: true })) return;
      if (await control('uninstall', { package: pkg, confirm: pkg })) {
        toast('应用已卸载：' + label);
        await loadApps(true);
      }
    });
    menu.append(remove);
    item.addEventListener('pointerdown', e => {
      if (e.button !== 0) return;
      endAppPress();
      suppressLaunchPackage = '';
      appPress = { x: e.clientX, y: e.clientY, timer: setTimeout(() => { suppressLaunchPackage = pkg; setAppMenu(pkg); }, 550) };
    });
    item.addEventListener('contextmenu', e => { e.preventDefault(); endAppPress(); suppressLaunchPackage = pkg; setAppMenu(pkg); });
    more.addEventListener('click', () => setAppMenu(appMenuPackage === pkg ? '' : pkg));
    item.addEventListener('click', async () => {
      if (suppressLaunchPackage === pkg) { suppressLaunchPackage = ''; return; }
      if (await control('launch', { package: pkg })) toast('已发送启动命令：' + label);
    });
    row.append(item, more, menu);
    return row;
  }

  function renderApps() {
    if (appPress) { appRenderDeferred = true; return; }
    const container = byId('appList');
    const match = byId('searchApps').value.trim().toLowerCase();
    const visible = apps.filter(pkg => {
      const label = appDetails.get(pkg)?.label || pkg;
      return pkg.toLowerCase().includes(match) || label.toLowerCase().includes(match);
    });
    if (appsError || !visible.includes(appMenuPackage)) appMenuPackage = '';
    byId('appCount').textContent = appsError ? '读取失败' : apps.length + ' 个' + (appsTruncated ? '（仅前 300 个）' : '');
    const notice = text => { const el = document.createElement('div'); el.className = 'muted'; el.textContent = text; return el; };
    if (appsError) { container.replaceChildren(notice(appsError)); return; }
    if (!visible.length) {
      container.replaceChildren(notice(apps.length ? '没有匹配的应用' : '未检测到用户安装的应用'));
      return;
    }
    container.replaceChildren(...visible.map(appRow));
  }

  async function enrichApps(list) {
    const generation = ++detailsGeneration;
    let next = 0;
    // Three parallel workers, matching the server's metadata concurrency.
    await Promise.all(Array.from({ length: 3 }, async () => {
      while (generation === detailsGeneration) {
        const pkg = list[next++];
        if (!pkg) return;
        if (appDetails.has(pkg)) continue;
        try {
          const meta = await api('/api/app-info?package=' + encodeURIComponent(pkg));
          if (generation !== detailsGeneration) return;
          if (meta.package === pkg) {
            appDetails.set(pkg, { ...meta, checked: Date.now(), generation });
            scheduleAppsRender();
          }
        } catch {
          // Some APK files or labels are not readable by the shell user; the
          // package-name listing stays as a safe fallback.
        }
      }
    }));
  }

  async function loadApps(force = false) {
    const generation = ++appListGeneration;
    ++detailsGeneration;
    const button = byId('refreshApps');
    button.setAttribute('aria-busy', 'true');
    try {
      const r = await api('/api/apps' + (force ? '?refresh=1' : ''));
      if (generation !== appListGeneration) return;
      apps = (r.packages || []).filter(pkg => typeof pkg === 'string');
      if (!apps.includes(appMenuPackage)) appMenuPackage = '';
      appsTruncated = Boolean(r.truncated);
      appsError = '';
      appsLoaded = true;
      const now = Date.now();
      for (const [pkg, meta] of appDetails) {
        if (force || !apps.includes(pkg) || now - meta.checked >= (meta.hasIcon ? ICON_TTL : ICONLESS_TTL)) appDetails.delete(pkg);
      }
      renderApps();
      void enrichApps(apps);
    } catch (err) {
      if (generation !== appListGeneration) return;
      appsError = '应用列表不可用：' + err.message;
      renderApps();
    } finally {
      if (generation === appListGeneration) button.removeAttribute('aria-busy');
    }
  }
  byId('searchApps').addEventListener('input', () => { closeAppMenu(); renderApps(); });
  byId('refreshApps').addEventListener('click', () => { closeAppMenu(); void loadApps(true); });
  const appListVisible = () => byId('appList').offsetParent !== null;
  poll(loadApps, 60000, appListVisible);

  // -- APK installer --------------------------------------------------------------------

  const apkToggle = byId('apkToggle'), apkFields = byId('apkFields');
  let apkBusy = false;
  function apkMode(enabled) {
    apkToggle.checked = enabled;
    apkFields.hidden = !enabled;
    byId('apkMode').textContent = enabled ? '已启用' : '已关闭';
  }
  async function loadAPKConfig() {
    try {
      apkMode((await api('/api/apk/config')).enabled);
      apkToggle.disabled = false;
    } catch {
      byId('apkMode').textContent = '不可用';
    }
  }
  apkToggle.addEventListener('change', async () => {
    const enabled = apkToggle.checked;
    apkToggle.disabled = true;
    if (enabled && !await askAction({ title: '启用 APK 安装', message: '仅在可信局域网启用此功能，请确认允许通过网页安装应用。', confirmText: '确认开启' })) {
      apkMode(false);
      apkToggle.disabled = false;
      return;
    }
    try { apkMode((await api('/api/apk/config', 'POST', { enabled })).enabled); }
    catch (e) { apkMode(!enabled); toast(e.message); }
    finally { apkToggle.disabled = false; }
  });
  async function installAPK(source, file = false) {
    if (apkBusy || !apkToggle.checked) return;
    if (file && (!source.name.toLowerCase().endsWith('.apk') || source.size > 128 * 1048576 || !source.size)) {
      toast('请选择 128 MiB 以内的 APK 文件');
      return;
    }
    apkBusy = true;
    apkToggle.disabled = true;
    if (!await askAction({ title: '安装 APK', message: '请确认 APK 来源可信，不会自动卸载旧应用。', target: file ? source.name : source, confirmText: '确认安装' })) {
      apkBusy = false;
      apkToggle.disabled = false;
      return;
    }
    const buttons = ['apkDownload', 'apkChoose'].map(byId);
    buttons.forEach(b => { b.disabled = true; });
    const progress = byId('apkProgress');
    progress.textContent = '正在准备安装…';
    const progressTimer = setInterval(async () => {
      try {
        const p = await api('/api/apk/progress');
        if (apkBusy && p.stage) {
          const mib = n => (n / 1048576).toFixed(1) + ' MiB';
          progress.textContent = p.stage + (p.received ? ' · ' + mib(p.received) + (p.total > 0 ? ' / ' + mib(p.total) : '') : '');
        }
      } catch { /* progress is best effort */ }
    }, 800);
    try {
      if (file) await api('/api/apk/install', 'POST', null, { raw: source, contentType: 'application/vnd.android.package-archive' });
      else await api('/api/apk/install', 'POST', { url: source });
      apkBusy = false;
      progress.textContent = '安装完成';
      toast('APK 安装成功');
      appDetails.clear();
      await loadApps(true);
    } catch (e) {
      progress.textContent = e.message;
      toast(e.message);
    } finally {
      clearInterval(progressTimer);
      apkBusy = false;
      apkToggle.disabled = false;
      buttons.forEach(b => { b.disabled = false; });
    }
  }
  byId('apkDownload').addEventListener('click', () => {
    const url = byId('apkURL').value.trim();
    if (!url.startsWith('https://')) { toast('请输入 HTTPS APK 下载链接'); return; }
    void installAPK(url);
  });
  byId('apkChoose').addEventListener('click', () => byId('apkFile').click());
  byId('apkFile').addEventListener('change', e => {
    const file = e.target.files[0];
    e.target.value = '';
    if (file) void installAPK(file, true);
  });

  // -- UDP policy ------------------------------------------------------------------------

  let udpBusy = false, udpState = null;
  function renderUDP(s) {
    udpState = s;
    byId('udpMode').textContent = s.targets.length ? (s.installed ? '规则一致 · 待流量验证' : '规则不一致') : '未配置限制';
    byId('udpHint').textContent = s.reason + (!s.root_enabled && !s.supported ? '；如设备已 Root，可在 Windows 管理器尝试授权已有 Root。' : '');
    byId('udpOffload').textContent = s.offload;
    byId('udpFields').hidden = !s.supported;
    byId('udpActions').hidden = false;
    byId('udpApply').disabled = udpBusy || !s.supported;
    byId('udpClear').disabled = udpBusy;
    byId('udpAdd').disabled = udpBusy;
    const peers = byId('udpPeer');
    peers.replaceChildren(new Option('手动输入', ''));
    for (const p of s.peers) peers.add(new Option(p.ip + ' · ' + p.mac, p.mac));
    const targets = byId('udpTargets');
    targets.replaceChildren();
    for (const t of s.targets) {
      const row = document.createElement('div'), name = document.createElement('p'), count = document.createElement('p'), button = document.createElement('button');
      row.className = 'udp-target';
      name.textContent = (t.note ? t.note + ' · ' : '') + t.mac + ' · ' + t.interface;
      count.textContent = '命中：IPv4 ' + (s.counts['iptables/' + t.mac] ?? '未知') + ' / IPv6 ' + (s.counts['ip6tables/' + t.mac] ?? '未知');
      button.type = 'button';
      button.className = 'light';
      button.textContent = '解除 ' + t.mac;
      button.disabled = udpBusy;
      button.addEventListener('click', () => void changeUDP('remove', t.mac));
      row.append(name, count, button);
      targets.append(row);
    }
  }
  async function refreshUDP() {
    if (udpBusy) return;
    udpBusy = true;
    const button = byId('udpRefresh');
    await withBusy(button, '正在检测…', async () => {
      try {
        const s = await api('/api/udp/config');
        udpBusy = false;
        renderUDP(s);
      } catch (e) {
        udpState = null;
        byId('udpMode').textContent = '检测失败';
        byId('udpHint').textContent = e.message;
        byId('udpFields').hidden = true;
        byId('udpActions').hidden = true;
        byId('udpTargets').replaceChildren();
      } finally {
        udpBusy = false;
      }
    });
  }
  async function changeUDP(action, mac = '', note = '') {
    if (udpBusy || !udpState) return;
    if (action === 'add' && !/^[0-9a-f]{2}(:[0-9a-f]{2}){5}$/i.test(mac)) { toast('请输入有效 MAC 地址'); return; }
    udpBusy = true;
    byId('udpRefresh').disabled = true;
    renderUDP(udpState);
    const labels = { add: '限制客户端 UDP', remove: '解除 UDP 限制', clear: '清除 UDP 规则', apply: '重新应用 UDP 规则' };
    const confirmed = await askAction({
      title: labels[action],
      message: action === 'add' ? '可能影响正常应用，实际防泄露需验证。' : '仅修改本项目管理的 UDP 规则。',
      target: mac, confirmText: action === 'clear' ? '确认清除' : '确认设置', danger: action === 'clear',
    });
    if (!confirmed) {
      udpBusy = false;
      byId('udpRefresh').disabled = false;
      renderUDP(udpState);
      return;
    }
    try {
      const s = await api('/api/udp/config', 'POST', { action, mac, note });
      udpBusy = false;
      renderUDP(s);
      toast('规则操作完成，请验证客户端流量');
    } catch (e) {
      toast(e.message);
    } finally {
      udpBusy = false;
      byId('udpRefresh').disabled = false;
      await refreshUDP();
    }
  }
  byId('udpRefresh').addEventListener('click', () => void refreshUDP());
  byId('udpPeer').addEventListener('change', e => { byId('udpMAC').value = e.target.value; });
  byId('udpAdd').addEventListener('click', () => void changeUDP('add', byId('udpMAC').value.trim(), byId('udpNote').value.trim()));
  byId('udpApply').addEventListener('click', () => void changeUDP('apply'));
  byId('udpClear').addEventListener('click', () => void changeUDP('clear'));

  // -- boot autostart -------------------------------------------------------------------

  const bootToggle = byId('bootToggle');
  let bootBusy = false, bootState = null, bootGeneration = 0;
  function renderBoot(state) {
    bootState = state;
    bootToggle.checked = state.enabled || state.pending;
    bootToggle.disabled = bootBusy;
    byId('bootMode').textContent = state.pending ? '等待首次连接检测'
      : state.enabled ? (state.prepared ? (state.restored ? '本次开机恢复成功' : '已设置 · 待重启验证') : '已设置 · 启动组件未就绪')
        : '已关闭';
    byId('bootMethod').textContent = state.enabled || state.pending
      ? '当前方式：' + (state.method === 'magisk' ? 'Root 自启（无需辅助 APK）' : '普通 ADB 自启')
      : '自动选择启动方式';
    byId('bootRootReason').textContent = state.fallback && state.root_reason ? state.root_reason : '';
    byId('bootRetry').hidden = !(state.pending || (state.enabled && (!state.prepared || state.fallback)));
    byId('bootRetry').disabled = bootBusy;
    byId('bootHint').textContent = state.pending ? '正在自动检测本机 ADB；如系统要求，请确认授权。'
      : state.enabled && !state.prepared ? '自启配置未就绪，请重试。'
        : state.method === 'magisk' && state.enabled ? 'Root 自启配置已记录；实际效果需重启验证。'
          : state.fallback && state.enabled ? 'Root 不可用或不支持，已自动采用普通自启；实际效果需重启验证。'
            : '自动检测设备支持的启动方式。';
  }
  async function refreshBoot() {
    if (bootBusy) return;
    const gen = ++bootGeneration;
    try {
      const state = await api('/api/boot/config');
      if (gen === bootGeneration && !bootBusy) renderBoot(state);
    } catch (e) {
      if (gen === bootGeneration && !bootBusy) {
        bootState = null;
        bootToggle.disabled = true;
        byId('bootMode').textContent = '读取失败';
        byId('bootHint').textContent = String(e.message || e);
      }
    }
  }
  async function changeBootMode(enabled) {
    if (!bootState || bootBusy) return;
    bootBusy = true;
    ++bootGeneration;
    bootToggle.disabled = true;
    if (enabled) {
      bootToggle.checked = Boolean(bootState.enabled || bootState.pending);
      if (!await askAction({ title: '启用设备开机自启', message: '优先检测已有 Root；不可用时自动准备 ADB 辅助组件。系统要求授权时，请在设备桌面确认。', confirmText: '确认开启' })) {
        bootBusy = false;
        renderBoot(bootState);
        return;
      }
    }
    byId('bootMode').textContent = enabled ? '正在检测 Root / ADB…' : '正在关闭…';
    byId('bootRetry').disabled = true;
    try {
      const result = await api('/api/boot/config', 'POST', { enabled });
      renderBoot(result);
      toast(result.pending ? '正在检测本机 ADB；如系统要求，请在设备桌面确认授权'
        : enabled ? '已保存自启设置，实际效果需重启验证' : '已关闭开机自启');
    } catch (e) {
      toast(e.message);
    } finally {
      bootBusy = false;
      await refreshBoot();
    }
  }
  bootToggle.addEventListener('change', () => void changeBootMode(bootToggle.checked));
  byId('bootRetry').addEventListener('click', () => void changeBootMode(true));
  byId('bootRefresh').addEventListener('click', () => void refreshBoot());

  // -- access password --------------------------------------------------------------------

  let passwordWasEnabled = false;
  const authToggle = byId('authToggle'), authPassword = byId('authPassword');
  const syncAuthVisibility = () => {
    byId('authPasswordGroup').hidden = !authToggle.checked;
    byId('authWarning').hidden = authToggle.checked;
    byId('authHint').textContent = passwordWasEnabled
      ? '已有密码时，留空表示保持原密码'
      : '请输入要使用的密码（例如单个数字也可以）';
  };
  async function refreshAuth() {
    try {
      const config = await api('/api/auth/config');
      passwordWasEnabled = Boolean(config.enabled);
      authToggle.checked = passwordWasEnabled;
      byId('authMode').textContent = passwordWasEnabled ? '已启用' : '无需登录';
      byId('logout').hidden = !passwordWasEnabled;
      syncAuthVisibility();
    } catch {
      byId('authMode').textContent = '读取失败';
    }
  }
  authToggle.addEventListener('change', syncAuthVisibility);
  byId('authSave').addEventListener('click', async () => {
    const enabled = authToggle.checked, password = authPassword.value;
    if (enabled && !password && !passwordWasEnabled) {
      toast('开启登录时请填写一个密码，任意长度均可');
      return;
    }
    const button = byId('authSave');
    button.disabled = true;
    if (!enabled && !await askAction({ title: '关闭网页登录密码', message: '关闭后，同一个局域网的设备可以访问并控制本设备。', confirmText: '确认关闭' })) {
      button.disabled = false;
      return;
    }
    try {
      await api('/api/auth/config', 'POST', { enabled, password });
      toast('登录设置已保存，正在重新进入控制台…');
      setTimeout(() => location.replace('/'), 600);
    } catch (err) {
      toast(err.message);
      button.disabled = false;
    }
  });
  byId('logout').addEventListener('click', async () => {
    try {
      await api('/api/logout', 'POST');
      location.replace('/');
    } catch (err) {
      toast(err.message);
    }
  });

  // -- noVNC ------------------------------------------------------------------------------

  async function probeVnc() {
    const button = byId('probeVnc'), link = byId('vncLink'), status = byId('vncStatus');
    status.textContent = '正在检查独立 noVNC 是否可用…';
    link.hidden = true;
    link.removeAttribute('href');
    await withBusy(button, '', async () => {
      try {
        const result = await api('/api/novnc/status');
        if (result.available && typeof result.url === 'string' && result.url === 'http://' + location.hostname + ':5800/vnc.html') {
          link.href = result.url;
          link.hidden = false;
          status.textContent = '检测到可访问的 noVNC 页面，可在新标签打开。';
        } else {
          status.textContent = result.reason || '未检测到独立 noVNC 服务；请继续使用上方的内置远程控制。';
        }
      } catch (err) {
        status.textContent = 'noVNC 检测不可用：' + err.message;
      }
    });
  }
  byId('probeVnc').addEventListener('click', () => void probeVnc());

  // -- power ----------------------------------------------------------------------------------

  async function powerAction(action, label) {
    if (!await askAction({ title: label === '重启' ? '重启设备' : '关闭设备电源', message: label + '设备会中断当前远程连接。Android 可能要求 Root 或特殊权限。', expected: label, confirmText: '确认' + label, danger: true })) return;
    try {
      await api('/api/control', 'POST', { action, confirm: label });
      toast('已发送' + label + '命令，请观察设备是否响应');
    } catch (err) {
      toast(err.status === 0 ? '与设备连接已断开，无法确认' + label + '是否成功执行' : err.message);
    }
  }
  byId('rebootDevice').addEventListener('click', () => void powerAction('reboot', '重启'));
  byId('shutdownDevice').addEventListener('click', () => void powerAction('shutdown', '关机'));

  // -- online update -----------------------------------------------------------------------------

  let availableVersion = '';
  const updatePill = byId('updatePill');
  byId('checkUpdate').addEventListener('click', async () => {
    const button = byId('checkUpdate');
    updatePill.textContent = '查询中';
    await withBusy(button, '正在检查…', async () => {
      try {
        const r = await api('/api/update/check');
        updatePill.textContent = r.available ? '发现 v' + r.latest : '当前已最新';
        availableVersion = r.available ? r.latest : '';
        byId('applyUpdate').disabled = !r.available;
        const note = byId('releaseNote');
        note.hidden = false;
        note.textContent = r.notes || '此版本没有更新说明';
        const meta = [];
        if (r.stale && r.checkedAt) {
          meta.push('GitHub 暂时无法访问，以下为 ' + new Date(r.checkedAt * 1000).toLocaleTimeString() + ' 的检查结果');
        }
        if (r.available && r.signatureRequired) meta.push('安装前将验证发布签名与 SHA256');
        else if (r.available) meta.push('安装前将验证 SHA256 摘要');
        byId('updateMeta').textContent = meta.join('；');
        byId('updateMeta').hidden = meta.length === 0;
      } catch (err) {
        updatePill.textContent = '检查失败';
        toast(err.message);
      }
    });
    byId('applyUpdate').disabled = !availableVersion;
  });

  // After the device switches binaries, wait until the new version answers
  // before reloading, instead of reloading after a fixed delay.
  async function waitForVersion(target) {
    updatePill.textContent = '正在重启服务…';
    const deadline = Date.now() + 120000;
    while (Date.now() < deadline) {
      await sleep(3000);
      try {
        const response = await fetch('/healthz', { cache: 'no-store' });
        const health = await response.json();
        if (response.ok && health.version === target) {
          updatePill.textContent = '已更新至 v' + target;
          toast('已更新至 v' + target + '，正在重新载入…');
          setTimeout(() => location.reload(), 800);
          return;
        }
      } catch { /* the service is restarting */ }
    }
    updatePill.textContent = '未能确认';
    toast('未能确认新版本已启动。请稍后刷新页面；若仍是旧版本，更新已自动回滚，可在设备 update.log 查看原因');
  }

  byId('applyUpdate').addEventListener('click', async () => {
    if (!availableVersion) return;
    const version = availableVersion, button = byId('applyUpdate');
    button.disabled = true;
    if (!await askAction({ title: '安装更新', message: '设备服务将短暂重启，更新前将验证安装包。', target: 'v' + version, confirmText: '确认更新' })) {
      button.disabled = false;
      return;
    }
    if (availableVersion !== version) {
      toast('可用版本已变化，请重新确认');
      button.disabled = !availableVersion;
      return;
    }
    toast('正在下载并校验更新包');
    updatePill.textContent = '正在下载…';
    button.setAttribute('aria-busy', 'true');
    try {
      const result = await api('/api/update/apply', 'POST', { version });
      toast('更新已准备就绪，服务即将重启');
      await waitForVersion(result.version || version);
    } catch (err) {
      toast(err.message);
      updatePill.textContent = err.status === 409 ? '请重新检查' : '更新失败';
      if (err.status === 409) availableVersion = '';
      button.disabled = !availableVersion;
    } finally {
      button.removeAttribute('aria-busy');
    }
  });

  // -- start ----------------------------------------------------------------------------------

  viewHandlers.desktop = () => screenPoll.now();
  viewHandlers.apps = () => { if (!appsLoaded) void loadApps(); };
  viewHandlers.status = first => { if (first) void refreshMetrics(); };
  viewHandlers.settings = first => {
    if (!first) return;
    void refreshBoot();
    void probeVnc();
  };

  firstVisit.add('desktop');
  screenPoll.now();
  void refreshStatus();
  void loadApps();
  void loadAPKConfig();
  void refreshAuth();
  poll(refreshStatus, 12000);
  poll(refreshMetrics, 5000, () => activeView === 'status');
  poll(refreshBoot, 15000, () => activeView === 'settings');
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) return;
    screenPoll.now();
    void refreshStatus();
  });
}
