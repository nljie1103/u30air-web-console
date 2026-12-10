import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { readFileSync, existsSync } from 'node:fs';
import { join, dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright-core';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../web');
const browserPaths = [
  process.env.AWD_BROWSER_PATH,
  'C:\\Program Files (x86)\\Microsoft\\Edge\\Application\\msedge.exe',
  'C:\\Program Files\\Microsoft\\Edge\\Application\\msedge.exe',
  '/usr/bin/chromium',
];
const executablePath = browserPaths.find(path => path && existsSync(path));
if (!executablePath) throw new Error('No Chrome/Edge browser for website E2E');

const packages = [
  'com.v2ray.ang',
  'com.topjohnwu.magisk',
  'com.example.hidden',
];
const labels = new Map([
  ['com.v2ray.ang', { label: 'v2rayNG', hasIcon: true }],
  ['com.topjohnwu.magisk', { label: 'Magisk', hasIcon: true }],
  ['com.example.hidden', { label: 'com.example.hidden', hasIcon: false }],
]);
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScL/nwAAAABJRU5ErkJggg==', 'base64');
const calls = [];
// Same policy as the Go server; inline style attributes are blocked by it.
const CSP = "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' blob:; connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'";
let screenRequests = 0;
let healthVersion = '3.0.9';
let maintenanceAction = '';
let tapDelay = 0;
let apkEnabled = false;
let authEnabled=false;
let bootState={enabled:false,prepared:false,restored:false,pending:false};
let udpState={supported:false,installed:false,root_available:false,root_enabled:false,reason:'Permission denied',offload:'待流量验证',interface:'br0',targets:[],peers:[{ip:'192.168.0.2',mac:'02:11:22:33:44:55',interface:'br0'}],counts:{}};
let listMode="normal";

const server = createServer(async (req, res) => {
  const path = new URL(req.url, 'http://localhost');
  const respond = (code, body, mime = 'application/json', extra = {}) => {
    res.writeHead(code, { 'Content-Type': mime, 'Cache-Control': 'no-store', 'Content-Security-Policy': CSP, ...extra });
    res.end(Buffer.isBuffer(body) ? body : (typeof body === 'string' ? body : JSON.stringify(body)));
  };
  if (path.pathname === '/assets/app.css') return respond(200, readFileSync(join(root, 'app.css')), 'text/css');
  if (path.pathname === '/assets/app-icon.svg') return respond(200, readFileSync(join(root, 'app-icon.svg')), 'image/svg+xml');
  if (path.pathname === '/api/udp/config') {
    if(req.method==='POST'){let body='';for await(const c of req)body+=c;const config=JSON.parse(body);calls.push({action:'udp-config',config});if(config.action==='add')udpState.targets.push({mac:config.mac,note:config.note,interface:'br0'});if(config.action==='remove'||config.action==='clear')udpState.targets=udpState.targets.filter(t=>config.action!=='clear'&&t.mac!==config.mac);}
    return respond(200,udpState);
  }
  if (path.pathname === '/api/boot/config') {
    if(req.method==='POST'){let body='';for await(const c of req)body+=c;const config=JSON.parse(body);calls.push({action:'boot-config',...config});if(config.enabled){bootState.method=bootState.rootAvailable?"magisk":"adb";bootState.fallback=!bootState.rootAvailable;if(bootState.rootAvailable)bootState.prepared=true;}bootState.pending=config.enabled&&!bootState.prepared;bootState.enabled=config.enabled&&bootState.prepared;}
    return respond(200,bootState);
  }
  if (path.pathname === '/api/apk/config') {
    if (req.method === 'POST') {let body='';for await(const c of req)body+=c;apkEnabled=JSON.parse(body).enabled;}
    return respond(200,{enabled:apkEnabled});
  }
  if (path.pathname === '/api/apk/progress') return respond(200,{stage:'传输 APK',received:1024,total:2048});
  if (path.pathname === '/api/apk/install') {
    const chunks=[];for await(const c of req)chunks.push(c);
    calls.push({action:'apk-install',kind:req.headers['content-type'],body:Buffer.concat(chunks).toString()});
    return respond(200,{status:'installed'});
  }
  if (path.pathname === '/assets/app.js') return respond(200, readFileSync(join(root, 'app.js')), 'text/javascript');
  if (path.pathname === '/') return respond(200, readFileSync(join(root, 'index.html')), 'text/html');
  if (path.pathname === '/api/status') return respond(200, { version: '3.0.9', manufacturer: 'ZTE', model: 'U30 Air', android: '13', abi: 'arm64-v8a' });
  if (path.pathname === '/api/metrics') return respond(200, {
    cpuPercent: 28.5, cpuCores: 8,
    memoryTotal: 4294967296, memoryUsed: 2147483648,
    storageTotal: 17179869184, storageUsed: 4294967296,
    uptimeSeconds: 176400,
  });
  if (path.pathname === '/api/auth/config' && req.method === 'GET')
    return respond(200, { enabled: authEnabled });
  if (path.pathname === '/api/auth/config' && req.method === 'POST') {
    let body = '';
    for await (const chunk of req) body += chunk;
    const config = JSON.parse(body);
    calls.push({ action: 'set-auth', ...config });
    authEnabled=config.enabled;
    return respond(200, { enabled: config.enabled, status: 'saved' });
  }
  if (path.pathname === '/api/apps') {
    if(listMode==="failure")return respond(502,{error:"包管理器不可用"});
    if(listMode==="empty")return respond(200,{packages:[],truncated:false});
    return respond(200,{packages,truncated:listMode==="truncated"});
  }
  if (path.pathname === '/api/app-info') {
    const pkg = path.searchParams.get('package');
    return respond(200, { package: pkg, ...(labels.get(pkg) || { label: pkg, hasIcon: false }) });
  }
  if (path.pathname === '/api/app-icon') return respond(200, png, 'image/png');
  if (path.pathname === '/api/screen') { screenRequests++; return respond(200, png, 'image/png'); }
  if (path.pathname === '/healthz') return respond(200, { status: 'ok', version: healthVersion });
  if (path.pathname === '/login-preview') return respond(200, readFileSync(join(root, 'login.html')), 'text/html');
  if (path.pathname === '/api/login') return respond(429, { error: '登录尝试过多，请 2 秒后重试' }, 'application/json', { 'Retry-After': '2' });
  if (path.pathname === '/api/novnc/status') return respond(200, {
    available: false, url: '', reason: '5800 端口未提供 noVNC 服务，设备上尚未部署独立 VNC 服务与网页代理'
  });
  if (path.pathname === '/api/update/check') return respond(200,{available:true,latest:'3.0.10',notes:'测试更新'});
  if (path.pathname === '/api/update/apply') {
    let body = '';
    for await (const chunk of req) body += chunk;
    calls.push({ action: 'update-apply', ...JSON.parse(body || '{}') });
    healthVersion = '3.0.10';
    return respond(200, { status: 'restarting', version: '3.0.10' });
  }
  if (path.pathname === '/api/control') {
    let body = '';
    for await (const chunk of req) body += chunk;
    const command = JSON.parse(body);
    if (command.action === maintenanceAction) return respond(409, { error: '设备正在维护，请稍后重试' });
    if (command.action === 'tap' && tapDelay) await new Promise(r => setTimeout(r, tapDelay));
    calls.push(command);
    if ((command.action === 'reboot' && command.confirm !== '重启') ||
        (command.action === 'shutdown' && command.confirm !== '关机')) {
      return respond(400, { error: '必须输入确认内容' });
    }
    if (command.action === 'launch' && command.package === 'com.example.hidden') {
      return respond(503, { error: '应用没有可用的桌面启动入口（后台组件）' });
    }
    return respond(200, { status: 'sent' });
  }
  return respond(404, { error: 'not found' });
});
await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
let browser;
try {
  browser = await chromium.launch({ executablePath, headless: true, args: ['--no-sandbox'] });
  const page = await browser.newPage({ viewport: { width: 1300, height: 900 } });
  const view=async name=>page.locator(`.view-nav button[data-view='${name}']`).click();
  const exceptions = [];
  const nativeDialogs=[];
  page.on('dialog',async d=>{nativeDialogs.push(d.type());await d.dismiss()});
  const modal=page.locator('#actionDialog');
  const accept=async title=>{await page.getByRole('dialog',{name:title,exact:true}).waitFor();await page.locator('#actionDialogConfirm').click();await modal.waitFor({state:'hidden'})};
  const cancel=async()=>{await page.locator('#actionDialogCancel').click();await modal.waitFor({state:'hidden'})};

  page.on('pageerror', error => exceptions.push(error.message));
  const consoleErrors = [];
  page.on('console', msg => { if (msg.type() === 'error' && /Content Security Policy/i.test(msg.text())) consoleErrors.push(msg.text()); });
  await page.goto('http://127.0.0.1:' + server.address().port + '/', { waitUntil: 'domcontentloaded' });
  await page.getByText('v2rayNG', { exact: true }).waitFor({ timeout: 10000 });
  await page.getByText('Magisk', { exact: true }).waitFor();
  assert.equal(await page.locator('.app-item').count(), 3, 'All installed packages remain visible');
  assert.equal(await page.locator('.app-item .app-icon').count(), 2, 'Real icon images should be rendered');
  await page.getByText('com.v2ray.ang', { exact: true }).waitFor();
  console.log('PASS labels, icons, package identifiers and fallback render');

  await page.locator('#searchApps').fill('v2rayNG');
  assert.equal(await page.locator('.app-item').count(), 1, 'Search should match app labels');
  await page.locator('.app-item').click();
  await page.waitForFunction(() => document.querySelector('#toast')?.textContent?.includes('v2rayNG'));
  assert(calls.some(c => c.action === 'launch' && c.package === 'com.v2ray.ang'), 'Launch must send correct package');
  console.log('PASS label search and application launch action');

  await page.locator('#searchApps').fill('com.example.hidden');
  assert.equal(await page.locator('.app-item').count(), 1);
  await page.locator('.app-item').click();
  await page.waitForFunction(() => document.querySelector('#toast')?.textContent?.includes('没有可用的桌面启动入口'));
  assert.deepEqual(exceptions, [], 'Frontend script must remain stable on application launch errors');
  console.log('PASS backend permission/launcher errors remain readable and do not break UI');
  await view('settings');
  await page.locator('#vncStatus').getByText('5800 端口未提供 noVNC 服务', { exact: false }).waitFor();
  assert.equal(await page.locator('#vncLink').isVisible(), false,
    'noVNC link must be hidden when no server is installed');
  console.log('PASS optional noVNC correctly reports missing 5800 server, no dead link');

  await view('desktop');
  const wakeResponse=page.waitForResponse(r=>r.url().endsWith('/api/control')&&r.request().postDataJSON().action==='wake');
  await page.locator('button[data-action="wake"]').click();
  await wakeResponse;
  const screenoffResponse=page.waitForResponse(r=>r.url().endsWith('/api/control')&&r.request().postDataJSON().action==='screenoff');
  await page.locator('button[data-action="screenoff"]').click();
  await screenoffResponse;
  assert(calls.some(c => c.action === 'wake'));
  assert(calls.some(c => c.action === 'screenoff'));
  for(const dir of ['up','down','left','right']){
    await page.waitForFunction(()=>{const img=document.querySelector('#screen');return img.complete&&img.naturalWidth>0&&img.naturalHeight>0});
    const swipeResponse=page.waitForResponse(r=>r.url().endsWith('/api/control')&&r.request().postDataJSON().action==='swipe');
    await page.locator('button[data-swipe="'+dir+'"]').click();
    await swipeResponse;
  }
  const swipes = calls.filter(c => c.action === 'swipe');
  assert.equal(swipes.length, 4);
  assert(swipes[0].y > swipes[0].y2, 'up swipe should move toward top');
  assert(swipes[1].y < swipes[1].y2, 'down swipe should move toward bottom');
  assert(swipes[2].x > swipes[2].x2, 'left swipe should move toward left');
  assert(swipes[3].x < swipes[3].x2, 'right swipe should move toward right');
  console.log('PASS wake, screen sleep, all directional swipe button actions');

  await view('settings');
  // Browser confirmation is required even if the backend also validates
  // the exact requested word. The mock never reboots real hardware.
  await page.locator('#shutdownDevice').click();
  await page.getByRole('dialog',{name:'关闭设备电源'}).waitFor();
  const confirmButton=page.locator('#actionDialogConfirm');
  assert(await confirmButton.isDisabled());
  await page.locator('#actionDialogInput').fill('wrong');
  assert(await confirmButton.isDisabled());
  await page.locator('#actionDialogInput').press('Enter');
  assert(await modal.isVisible());
  await page.keyboard.press('Escape');await modal.waitFor({state:'hidden'});
  assert.equal(calls.filter(c=>c.action==='shutdown').length,0);
  await page.locator('#rebootDevice').click();
  await page.locator('#actionDialogInput').fill('重启');
  await accept('重启设备');
  await page.waitForFunction(() => document.querySelector('#toast')?.textContent?.includes('已发送重启'));
  assert(calls.some(c => c.action === 'reboot' && c.confirm === '重启'));
  console.log('PASS power controls require explicit Chinese confirmation text');

  await view('status');
  await page.getByText('28.5% · 8 核', { exact: true }).waitFor();
  assert((await page.locator('#ramText').textContent()).includes('2.0 GB'));
  assert((await page.locator('#storageText').textContent()).includes('4.0 GB'));
  await page.waitForFunction(()=>document.querySelector('.brand-mark')?.naturalWidth>0);
  await view('apps');
  await page.locator('#apkMode').getByText('已关闭').waitFor();
  await page.locator('#apkToggle').click();
  await cancel();
  await page.waitForFunction(()=>!document.querySelector('#apkToggle').checked&&!document.querySelector('#apkToggle').disabled);
  await page.locator('#apkToggle').click();
  await accept('启用 APK 安装');
  await page.locator('#apkMode').getByText('已启用').waitFor();
  await page.locator('#apkURL').fill('https://example.com/app.apk');
  await page.locator('#apkDownload').click();
  await accept('安装 APK');
  await page.getByText('安装完成',{exact:true}).waitFor();
  assert(calls.some(c=>c.action==='apk-install'&&JSON.parse(c.body).url==='https://example.com/app.apk'));
  await page.waitForFunction(()=>!document.querySelector('#apkToggle').disabled);
  await page.locator('#apkFile').setInputFiles({name:'test.apk',mimeType:'application/vnd.android.package-archive',buffer:Buffer.from('fixture')});
  await accept('安装 APK');
  await page.waitForFunction(()=>document.querySelector('#apkProgress')?.textContent==='安装完成'&&!document.querySelector('#apkToggle').disabled);
  assert(calls.some(c=>c.action==='apk-install'&&c.kind==='application/vnd.android.package-archive'));
  console.log('PASS web APK enable, direct download and file upload');
  await view('settings');
  await page.locator('#bootMode').getByText('已关闭').waitFor();
  assert(!(await page.locator('#bootToggle').isDisabled()));
  await page.locator('#bootToggle').click();
  await page.getByRole('dialog',{name:'启用设备开机自启'}).getByRole('button',{name:'确认开启'}).click();
  await page.locator('#bootMode').getByText('等待首次连接检测').waitFor();
  assert(!bootState.enabled&&bootState.pending);
  assert(await page.locator('#bootPanel').isVisible());
  bootState.prepared=true;bootState.enabled=true;bootState.pending=false;
  await page.locator('#bootRefresh').click();
  await page.waitForFunction(()=>document.querySelector('#bootMode')?.textContent.includes('待重启验证'));
  assert(calls.some(c=>c.action==='boot-config'&&c.enabled===true));
  await page.locator('#bootToggle').uncheck();
  await page.locator('#bootMode').getByText('已关闭').waitFor();
  assert(calls.some(c=>c.action==='boot-config'&&c.enabled===false));
  console.log('PASS web boot toggle, setup gating and honest pending status');
  assert.equal(await page.locator('#bootMagisk').count(),0);
  bootState.rootAvailable=true;bootState.prepared=false;
  await page.locator('#bootToggle').click();
  await page.getByRole('dialog',{name:'启用设备开机自启'}).getByRole('button',{name:'取消'}).click();
  await page.waitForFunction(()=>!document.querySelector('#bootToggle').disabled);
  assert(!(await page.locator('#bootToggle').isChecked()));
  await page.locator('#bootToggle').click();
  await page.getByRole('dialog',{name:'启用设备开机自启'}).getByRole('button',{name:'确认开启'}).click();
  await page.locator('#bootMethod').getByText('当前方式：Root 自启（无需辅助 APK）').waitFor();
  assert(calls.filter(c=>c.action==='boot-config').every(c=>!Object.hasOwn(c,'method')));
  await page.locator('#bootToggle').uncheck();
  await page.locator('#bootMode').getByText('已关闭').waitFor();
  console.log('PASS web unified automatic Root/ADB toggle');

  await view('network');
  assert(!(await page.locator('#udpActions').isVisible()));
  await page.locator('#udpRefresh').click();
  await page.locator('#udpHint').getByText('Permission denied').waitFor();
  assert(!(await page.locator('#udpFields').isVisible()));
  udpState.supported=true;udpState.installed=true;udpState.reason='MAC 匹配检查通过';
  await page.locator('#udpRefresh').click();
  await page.locator('#udpMAC').waitFor();
  await page.locator('#udpPeer').selectOption('02:11:22:33:44:55');
  await page.locator('#udpNote').fill('<iPhone>');
  await page.locator('#udpAdd').click();
  await accept('限制客户端 UDP');
  await page.locator('#udpMode').getByText('规则一致 · 待流量验证').waitFor();
  assert(calls.some(c=>c.action==='udp-config'&&c.config.action==='add'&&c.config.mac==='02:11:22:33:44:55'));
  await page.locator('#udpTargets').getByText('<iPhone> · 02:11:22:33:44:55 · br0',{exact:true}).waitFor();
  await page.getByRole('button',{name:'解除 02:11:22:33:44:55'}).click();
  await accept('解除 UDP 限制');
  await page.locator('#udpMode').getByText('未配置限制').waitFor();
  console.log('PASS web UDP permission gate, target selection, literal note and remove');

  await view('settings');
  await page.locator('#authMode').getByText('无需登录').waitFor();
  await page.locator('#authToggle').check();
  await page.locator('#authPassword').fill('1');
  const authReload=page.waitForEvent('framenavigated',{predicate:f=>f===page.mainFrame()});
  await page.locator('#authSave').click();
  await page.waitForFunction(() => document.querySelector('#toast')?.textContent?.includes('登录设置已保存'));
  assert(calls.some(c => c.action === 'set-auth' && c.enabled === true && c.password === '1'));
  await authReload;
  await page.getByText('v2rayNG',{exact:true}).waitFor();
  console.log('PASS live CPU/RAM/storage telemetry and one-character password setting');
  await view('settings');
  await page.locator('#authMode').getByText('已启用').waitFor();
  await page.locator('#authToggle').uncheck();
  await page.locator('#authSave').click();
  await cancel();
  assert(authEnabled);
  await page.locator('#authSave').click();
  const disableReload=page.waitForEvent('framenavigated',{predicate:f=>f===page.mainFrame()});
  await accept('关闭网页登录密码');
  await disableReload;
  await page.getByText('v2rayNG',{exact:true}).waitFor();
  assert(!authEnabled);
  console.log('PASS custom password-off dialog and cancellation');


  await view('apps');
  await page.locator('#searchApps').fill('v2rayNG');
  // A second click must toggle the same menu closed. Escape, outside
  // click, navigation and another app must also close the previous menu.
  const more=page.getByRole('button',{name:'管理 v2rayNG',exact:true});
  const remove=page.getByRole('button',{name:'卸载 v2rayNG',exact:true});
  const commandsBefore=calls.length;
  await more.click();
  await remove.waitFor();
  assert.equal(await more.getAttribute('aria-expanded'),'true');
  await more.click();
  await remove.waitFor({state:'hidden'});
  assert.equal(await more.getAttribute('aria-expanded'),'false');
  await more.click();
  await remove.waitFor();
  await page.keyboard.press('Escape');
  await remove.waitFor({state:'hidden'});
  assert.equal(await more.getAttribute('aria-expanded'),'false');
  await more.click();
  await page.locator('#searchApps').click();
  await remove.waitFor({state:'hidden'});
  await page.locator('#searchApps').fill('');
  await more.click();
  await page.getByRole('button',{name:'管理 Magisk',exact:true}).click();
  await remove.waitFor({state:'hidden'});
  await page.getByRole('button',{name:'卸载 Magisk',exact:true}).waitFor();
  await view('settings');await view('apps');
  await page.getByRole('button',{name:'卸载 Magisk',exact:true}).waitFor({state:'hidden'});
  assert(!calls.slice(commandsBefore).some(c=>['launch','uninstall'].includes(c.action)));
  await page.setViewportSize({width:390,height:844});
  await more.click();await remove.waitFor();
  await more.click();await remove.waitFor({state:'hidden'});
  await page.setViewportSize({width:1300,height:900});
  await page.locator('#searchApps').fill('v2rayNG');
  console.log('PASS app menu toggling, outside click, Escape, navigation and mobile');
  // Long-press must reveal actions without launching the app.
  const launchCount=calls.filter(c=>c.action==='launch').length;
  const app=page.locator('.app-item');
  await app.hover();
  await page.mouse.down();
  await page.waitForTimeout(650);
  await page.mouse.up();
  await page.getByRole('button',{name:'卸载 v2rayNG',exact:true}).waitFor();
  assert.equal(calls.filter(c=>c.action==='launch').length,launchCount);
  await app.click({button:'right'});
  await page.getByRole('button',{name:'卸载 v2rayNG',exact:true}).click();
  await accept('卸载应用');
  await page.waitForFunction(()=>document.querySelector('#toast')?.textContent.includes('应用已卸载'));
  assert(calls.some(c=>c.action==='uninstall'&&c.package==='com.v2ray.ang'&&c.confirm==='com.v2ray.ang'));
  // Mobile navigation must hide the long card stack.
  await page.setViewportSize({width:390,height:844});
  await view('desktop');
  assert(await page.locator('#desktopCol').isVisible());
  assert(!(await page.locator('#appList').isVisible()));
  await view('apps');
  assert(!(await page.locator('#desktopCol').isVisible()));
  assert(await page.locator('#appList').isVisible());
  await page.setViewportSize({width:1300,height:900});
  console.log('PASS web uninstall confirmation and responsive navigation');
  await page.locator('#searchApps').fill('');
  listMode="failure";
  await page.locator('#refreshApps').click();
  await page.getByText('应用列表不可用：包管理器不可用',{exact:true}).waitFor();
  listMode="empty";
  await page.locator('#refreshApps').click();
  await page.getByText('未检测到用户安装的应用',{exact:true}).waitFor();
  listMode="truncated";
  labels.set('com.v2ray.ang',{label:'v2rayNG updated',hasIcon:true});
  await page.locator('#refreshApps').click();
  await page.getByText('v2rayNG updated',{exact:true}).waitFor();
  assert((await page.locator('#appCount').textContent()).includes('仅前 300 个'));
  console.log('PASS package errors, true empty list, truncation and label refresh');

  // Quick taps are queued and all reach the device in order, even when the
  // device answers slowly (v3.0.x dropped overlapping taps as "forbidden").
  await view('desktop');
  await page.waitForFunction(()=>{const img=document.querySelector('#screen');return img.complete&&img.naturalWidth>0});
  tapDelay = 150;
  const tapsBefore = calls.filter(c=>c.action==='tap').length;
  await page.evaluate(()=>{
    const img=document.querySelector('#screen'), r=img.getBoundingClientRect();
    for (const f of [0.2,0.4,0.6,0.8]) {
      const x=r.left+r.width*f, y=r.top+r.height/2, o={clientX:x,clientY:y,isPrimary:true,pointerId:1,bubbles:true};
      img.dispatchEvent(new PointerEvent('pointerdown',o));
      img.dispatchEvent(new PointerEvent('pointerup',o));
    }
  });
  const deadline = Date.now()+5000;
  while (calls.filter(c=>c.action==='tap').length < tapsBefore+4 && Date.now()<deadline) await new Promise(r=>setTimeout(r,50));
  const taps = calls.filter(c=>c.action==='tap').slice(tapsBefore);
  assert.equal(taps.length, 4, 'every queued tap must be delivered');
  assert(taps.every((t,i)=>i===0||t.x===taps[i-1].x||t.x>=taps[i-1].x), 'taps must arrive in order');
  tapDelay = 0;
  console.log('PASS queued remote taps are delivered in order');

  // A maintenance conflict shows a clear message instead of "forbidden".
  maintenanceAction = 'home';
  await page.locator('button[data-action="home"]').click();
  await page.waitForFunction(()=>document.querySelector('#toast')?.textContent.includes('设备正在维护'));
  maintenanceAction = '';
  console.log('PASS maintenance conflict message');

  // A hidden tab stops polling the screen.
  await page.evaluate(()=>{Object.defineProperty(document,'hidden',{configurable:true,get:()=>true});document.dispatchEvent(new Event('visibilitychange'));});
  await page.waitForTimeout(400);
  const hiddenStart = screenRequests;
  await page.waitForTimeout(3600);
  assert.equal(screenRequests, hiddenStart, 'hidden tab must not poll screenshots');
  await page.evaluate(()=>{Object.defineProperty(document,'hidden',{configurable:true,get:()=>false});document.dispatchEvent(new Event('visibilitychange'));});
  const visibleDeadline = Date.now()+3000;
  while (screenRequests === hiddenStart && Date.now()<visibleDeadline) await new Promise(r=>setTimeout(r,50));
  assert(screenRequests > hiddenStart, 'screen polling resumes when visible');
  console.log('PASS screen polling pauses in hidden tabs and resumes');

  await page.setViewportSize({width:390,height:600});
  await view('settings');
  await page.locator('#checkUpdate').click();
  await page.locator('#applyUpdate').click();
  await page.getByRole('dialog',{name:'安装更新'}).waitFor();
  const bounds=await modal.boundingBox();
  assert(bounds.x>=0&&bounds.y>=0&&bounds.x+bounds.width<=390&&bounds.y+bounds.height<=600);
  await cancel();
  assert(!calls.some(c=>c.action==='update-apply'));
  await page.locator('#applyUpdate').click();
  const updateReload=page.waitForEvent('framenavigated',{predicate:f=>f===page.mainFrame(),timeout:20000});
  await accept('安装更新');
  await page.waitForFunction(()=>document.querySelector('#toast')?.textContent.includes('更新已准备就绪'));
  assert(calls.some(c=>c.action==='update-apply'&&c.version==='3.0.10'), 'apply must name the version the user confirmed');
  await updateReload;
  console.log('PASS update applies the confirmed version and reloads once the new version answers');
  assert.deepEqual(nativeDialogs,[],'No project operation may use browser-native dialogs');
  assert.deepEqual(exceptions, [], 'Frontend script must stay error-free');

  // Login lockout: the server's Retry-After disables the button with a countdown.
  await page.goto('http://127.0.0.1:' + server.address().port + '/login-preview');
  await page.locator('#password').fill('wrong');
  await page.locator('button[type=submit]').click();
  await page.locator('#loginError').getByText('登录尝试过多').waitFor();
  assert(await page.locator('button[type=submit]').isDisabled());
  assert((await page.locator('button[type=submit]').textContent()).includes('请等待'));
  await page.waitForFunction(()=>!document.querySelector('button[type=submit]').disabled,null,{timeout:5000});
  console.log('PASS login lockout countdown follows Retry-After');
  assert.deepEqual(consoleErrors, [], 'No Content-Security-Policy violations');
  console.log('ANDROID_WEB_APPS_E2E_OK');
} finally {
  if (browser) await browser.close();
  await new Promise(resolve => server.close(resolve));
}
