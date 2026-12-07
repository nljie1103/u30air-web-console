const byId=id=>document.getElementById(id);
async function api(path,method='GET',data=null){
 const opt={method,credentials:'same-origin',cache:'no-store'};
 if(method==='POST'){opt.headers={'Content-Type':'application/json','X-Desktop-Action':'1'};opt.body=JSON.stringify(data||{});}
 const response=await fetch(path,opt);
 let result;
 try{result=await response.json();}catch{result={error:'服务返回异常'};}
 if(response.status===401&&!byId('loginForm')){location.reload();throw Error('登录已过期');}
 if(!response.ok)throw Error(result.error||'请求失败');
 return result;
}
const login=byId('loginForm');
if(login){
 login.addEventListener('submit',async event=>{
  event.preventDefault();
  byId('loginError').textContent='';
  const submit=login.querySelector('button[type=submit]');
  submit.disabled=true;
  try{
   await api('/api/login','POST',{password:byId('password').value});
   location.replace('/');
  }catch(err){byId('loginError').textContent=err.message;submit.disabled=false;}
 });
}else{
 let activeView='desktop';
 document.querySelectorAll('.view-nav button').forEach(button=>button.addEventListener('click',()=>{
  const view=button.dataset.view;if(!['desktop','apps','network','status','settings'].includes(view))return;
  closeAppMenu();
  activeView=view;byId('workspace').className='workspace view-'+view;
  document.querySelectorAll('.view-nav button').forEach(b=>{if(b===button)b.setAttribute('aria-current','page');else b.removeAttribute('aria-current')});
  if(view==='desktop')void capture();
  window.scrollTo(0,0);
 }));
 const toast=message=>{
  const el=byId('toast');el.textContent=message;el.classList.add('show');
  clearTimeout(window._toastTimeout);window._toastTimeout=setTimeout(()=>el.classList.remove('show'),4500);
 };
 // One modal for every project-owned confirmation. A concurrent request is
 // rejected rather than replacing the target of an outstanding confirmation.
 const actionDialog=byId('actionDialog'),dialogForm=byId('actionDialogForm'),
  dialogInput=byId('actionDialogInput'),dialogConfirm=byId('actionDialogConfirm');
 let pendingDialog=null;
 function askAction({title,message,target='',confirmText='确认',danger=false,expected=''}) {
  if(pendingDialog||actionDialog.open)return Promise.resolve(false);
  const previous=document.activeElement;
  byId('actionDialogTitle').textContent=title;
  byId('actionDialogText').textContent=message;
  byId('actionDialogTarget').textContent=target;
  byId('actionDialogTarget').hidden=!target;
  actionDialog.classList.toggle('destructive',danger);
  byId('actionDialogInputGroup').hidden=!expected;
  byId('actionDialogLabel').textContent=expected?'请输入「'+expected+'」确认':'';
  dialogInput.value='';dialogInput.disabled=!expected;
  dialogInput.placeholder=expected;
  dialogConfirm.textContent=confirmText;
  dialogConfirm.disabled=Boolean(expected);
  actionDialog.returnValue='cancel';
  return new Promise(resolve=>{
   pendingDialog={resolve,expected,previous};
   actionDialog.showModal();
   (expected?dialogInput:byId('actionDialogCancel')).focus();
  });
 }
 dialogInput.addEventListener('input',()=>{
  if(pendingDialog)dialogConfirm.disabled=Boolean(pendingDialog.expected)&&dialogInput.value!==pendingDialog.expected;
 });
 dialogForm.addEventListener('submit',event=>{
  event.preventDefault();
  if(!pendingDialog||dialogConfirm.disabled)return;
  if(pendingDialog.expected&&dialogInput.value!==pendingDialog.expected)return;
  actionDialog.close('confirm');
 });
 for(const id of ['actionDialogCancel','actionDialogClose'])byId(id).addEventListener('click',()=>actionDialog.close('cancel'));
 actionDialog.addEventListener('cancel',event=>{event.preventDefault();actionDialog.close('cancel')});
 actionDialog.addEventListener('close',()=>{
  const current=pendingDialog;pendingDialog=null;
  if(!current)return;
  const accepted=actionDialog.returnValue==='confirm';
  dialogInput.value='';dialogConfirm.disabled=true;
  if(current.previous instanceof HTMLElement&&current.previous.isConnected&&!current.previous.hidden&&!current.previous.disabled)current.previous.focus();
  current.resolve(accepted);
 });
 const screen=byId('screen'),empty=byId('emptyState');
 let refreshing=false,frameUrl='',startPoint=null,apps=[],availableVersion='';
 const appDetails=new Map();
 let detailsGeneration=0, renderQueued=false, appListGeneration=0, appsTruncated=false, appsError="";
 let appMenuPackage='',appPress=null,appRenderDeferred=false,suppressLaunchPackage='';
 function setAppMenu(pkg){
  appMenuPackage=pkg;
  for(const row of byId('appList').querySelectorAll('.app-row')){
   const open=row.dataset.package===pkg;
   row.querySelector('.app-menu').hidden=!open;
   row.querySelector('.app-more').setAttribute('aria-expanded',String(open));
  }
 }
 function closeAppMenu(){setAppMenu('')}
 document.addEventListener('pointerdown',event=>{
  if(appMenuPackage&&!event.target.closest('.app-more,.app-menu'))closeAppMenu();
 },true);
 document.addEventListener('keydown',event=>{
  if(event.key==='Escape'&&appMenuPackage){
   const button=Array.from(byId('appList').querySelectorAll('.app-row')).find(row=>row.dataset.package===appMenuPackage)?.querySelector('.app-more');
   closeAppMenu();button?.focus();event.preventDefault();
  }
 });
 function endAppPress(){
  if(appPress){clearTimeout(appPress.timer);appPress=null}
  if(appRenderDeferred){appRenderDeferred=false;scheduleAppsRender()}
 }
 window.addEventListener('pointerup',endAppPress,true);
 window.addEventListener('pointercancel',endAppPress,true);
 window.addEventListener('pointermove',e=>{
  if(appPress&&(Math.abs(e.clientX-appPress.x)>12||Math.abs(e.clientY-appPress.y)>12))endAppPress()
 },true);
 function scheduleAppsRender(){
  if(renderQueued)return;
  renderQueued=true;
  setTimeout(()=>{renderQueued=false;renderApps()},180);
 }
 const formatSize=value=>typeof value==='number'&&value>=0
   ?(value/1073741824).toFixed(value>=1073741824?1:2)+' GB':'—';
 function setMeter(id,value){
  const bar=byId(id);
  bar.style.width=Number.isFinite(value)?Math.max(0,Math.min(100,value)).toFixed(1)+'%':'0%';
 }
 async function refreshMetrics(){
  try{
   const r=await api('/api/metrics');
   const cpu=typeof r.cpuPercent==='number'?r.cpuPercent:null;
   byId('cpuText').textContent=cpu===null?'不可用':cpu.toFixed(1)+'% · '+(r.cpuCores||'—')+' 核';
   setMeter('cpuFill',cpu);
   for(const [prefix,totalKey,usedKey,labelId] of [
    ['ram','memoryTotal','memoryUsed','ramText'],
    ['storage','storageTotal','storageUsed','storageText']
   ]){
    const total=r[totalKey],used=r[usedKey];
    const percent=typeof total==='number'&&total>0&&typeof used==='number'?used/total*100:null;
    byId(labelId).textContent=percent===null?'不可用':
      formatSize(used)+' / '+formatSize(total)+' · '+percent.toFixed(1)+'%';
    setMeter(prefix==='ram'?'ramFill':'storageFill',percent);
   }
   const uptime=typeof r.uptimeSeconds==='number'?r.uptimeSeconds:null;
   const hours=uptime===null?0:Math.floor(uptime/3600);
   byId('uptimeText').textContent=uptime===null?'运行时间：不可用':
      '运行时间：'+Math.floor(hours/24)+' 天 '+hours%24+' 小时';
   byId('metricsNote').textContent='实时';
  }catch(err){byId('metricsNote').textContent='读取失败'}
 }
 const apkToggle=byId('apkToggle'),apkFields=byId('apkFields');
 let apkBusy=false;
 function apkMode(enabled){
  apkToggle.checked=enabled;apkFields.hidden=!enabled;
  byId('apkMode').textContent=enabled?'已启用':'已关闭';
 }
 async function loadAPKConfig(){
  try{apkMode((await api('/api/apk/config')).enabled);apkToggle.disabled=false}
  catch{byId('apkMode').textContent='不可用'}
 }
 apkToggle.addEventListener('change',async()=>{
  const enabled=apkToggle.checked;
  apkToggle.disabled=true;
  if(enabled&&!await askAction({title:'启用 APK 安装',message:'仅在可信局域网启用此功能，请确认允许通过网页安装应用。',confirmText:'确认开启'})){apkMode(false);apkToggle.disabled=false;return}
  try{apkMode((await api('/api/apk/config','POST',{enabled})).enabled)}
  catch(e){apkMode(!enabled);toast(e.message)}
  finally{apkToggle.disabled=false}
 });
 async function installAPK(source,file=false){
  if(apkBusy||!apkToggle.checked)return;
  apkBusy=true;apkToggle.disabled=true;
  if(!await askAction({title:'安装 APK',message:'请确认 APK 来源可信，不会自动卸载旧应用。',target:file?source.name:source,confirmText:'确认安装'})){apkBusy=false;apkToggle.disabled=false;return}
  const buttons=['apkDownload','apkChoose'].map(byId);
  buttons.forEach(b=>b.disabled=true);
  const progress=byId('apkProgress');
  progress.textContent='正在准备安装…';
  const poll=setInterval(async()=>{
   try{
    const p=await api('/api/apk/progress');
    if(apkBusy&&p.stage)progress.textContent=p.stage+(p.received?' · '+(p.received/1048576).toFixed(1)+' MiB'+(p.total>0?' / '+(p.total/1048576).toFixed(1)+' MiB':''):'');
   }catch{}
  },800);
  try{
   if(file){
    if(!source.name.toLowerCase().endsWith('.apk')||source.size>128*1048576||!source.size)throw Error('请选择 128 MiB 以内的 APK');
    const response=await fetch('/api/apk/install',{method:'POST',headers:{'Content-Type':'application/vnd.android.package-archive','X-Desktop-Action':'1'},body:source});
    const result=await response.json();if(!response.ok)throw Error(result.error||'安装失败');
   }else await api('/api/apk/install','POST',{url:source});
   progress.textContent='安装完成';toast('APK 安装成功');appDetails.clear();await loadApps(true);
  }catch(e){progress.textContent=e.message;toast(e.message)}
  finally{clearInterval(poll);apkBusy=false;apkToggle.disabled=false;buttons.forEach(b=>b.disabled=false)}
 }
 byId('apkDownload').addEventListener('click',()=>{
  const url=byId('apkURL').value.trim();
  if(!url.startsWith('https://')){toast('请输入 HTTPS APK 下载链接');return}
  void installAPK(url);
 });
 byId('apkChoose').addEventListener('click',()=>byId('apkFile').click());
 byId('apkFile').addEventListener('change',e=>{const file=e.target.files[0];e.target.value='';if(file)void installAPK(file,true)});
 void loadAPKConfig();
 let udpBusy=false,udpState=null;
 function renderUDP(s){
  udpState=s;
  byId('udpMode').textContent=s.targets.length?(s.installed?'规则一致 · 待流量验证':'规则不一致'):'未配置限制';
  byId('udpHint').textContent=s.reason+(!s.root_enabled&&!s.supported?'；如设备已 Root，可在 Windows 管理器尝试授权已有 Root。':'');
  byId('udpOffload').textContent=s.offload;
  byId('udpFields').hidden=!s.supported;
  byId('udpActions').hidden=false;
  byId('udpApply').disabled=udpBusy||!s.supported;
  byId('udpClear').disabled=udpBusy;
  byId('udpAdd').disabled=udpBusy;
  const peers=byId('udpPeer');peers.replaceChildren(new Option('手动输入',''));
  for(const p of s.peers)peers.add(new Option(p.ip+' · '+p.mac,p.mac));
  const targets=byId('udpTargets');targets.replaceChildren();
  for(const t of s.targets){
   const row=document.createElement('div'),name=document.createElement('p'),count=document.createElement('p'),button=document.createElement('button');
   name.textContent=(t.note?t.note+' · ':'')+t.mac+' · '+t.interface;
   count.textContent='命中：IPv4 '+(s.counts['iptables/'+t.mac]??'未知')+' / IPv6 '+(s.counts['ip6tables/'+t.mac]??'未知');
   button.type='button';button.className='light';button.textContent='解除 '+t.mac;button.disabled=udpBusy;
   button.addEventListener('click',()=>void changeUDP('remove',t.mac));row.append(name,count,button);targets.append(row);
  }
 }
 async function refreshUDP(){
  if(udpBusy)return;udpBusy=true;byId('udpRefresh').disabled=true;
  try{const s=await api('/api/udp/config');udpBusy=false;renderUDP(s)}
  catch(e){udpState=null;byId('udpMode').textContent='检测失败';byId('udpHint').textContent=e.message;byId('udpFields').hidden=true;byId('udpActions').hidden=true;byId('udpTargets').replaceChildren()}
  finally{udpBusy=false;byId('udpRefresh').disabled=false}
 }
 async function changeUDP(action,mac='',note=''){
  if(udpBusy||!udpState)return;
  if(action==='add'&&!/^[0-9a-f]{2}(:[0-9a-f]{2}){5}$/i.test(mac)){toast('请输入有效 MAC 地址');return}
  udpBusy=true;byId('udpRefresh').disabled=true;renderUDP(udpState);
  const labels={add:'限制客户端 UDP',remove:'解除 UDP 限制',clear:'清除 UDP 规则',apply:'重新应用 UDP 规则'};
  if(!await askAction({title:labels[action],message:action==='add'?'可能影响正常应用，实际防泄露需验证。':'仅修改本项目管理的 UDP 规则。',target:mac,confirmText:action==='clear'?'确认清除':'确认设置',danger:action==='clear'})){
   udpBusy=false;byId('udpRefresh').disabled=false;renderUDP(udpState);return
  }
  try{const s=await api('/api/udp/config','POST',{action,mac,note});udpBusy=false;renderUDP(s);toast('规则操作完成，请验证客户端流量')}
  catch(e){toast(e.message)}
  finally{udpBusy=false;await refreshUDP()}
 }
 byId('udpRefresh').addEventListener('click',()=>void refreshUDP());
 byId('udpPeer').addEventListener('change',e=>{byId('udpMAC').value=e.target.value});
 byId('udpAdd').addEventListener('click',()=>void changeUDP('add',byId('udpMAC').value.trim(),byId('udpNote').value.trim()));
 byId('udpApply').addEventListener('click',()=>void changeUDP('apply'));
 byId('udpClear').addEventListener('click',()=>void changeUDP('clear'));
 const bootToggle=byId('bootToggle');
 let bootBusy=false,bootState=null,bootGeneration=0;
 function renderBoot(state){
  bootState=state;
  bootToggle.checked=state.enabled||state.pending;
  bootToggle.disabled=bootBusy;
  byId('bootMode').textContent=state.pending?'等待首次连接检测':state.enabled?(state.prepared?(state.restored?'本次开机恢复成功':'已设置 · 待重启验证'):'已设置 · 启动组件未就绪'):'已关闭';
  byId('bootMethod').textContent=state.enabled||state.pending?'当前方式：'+(state.method==='magisk'?'Root 自启（无需辅助 APK）':'普通 ADB 自启'):'自动选择启动方式';
  byId('bootRootReason').textContent=state.fallback&&state.root_reason?state.root_reason:'';
  byId('bootRetry').hidden=!(state.pending||(state.enabled&&(!state.prepared||state.fallback)));
  byId('bootRetry').disabled=bootBusy;
  byId('bootHint').textContent=state.pending?'正在自动检测本机 ADB；如系统要求，请确认授权。':state.enabled&&!state.prepared?'自启配置未就绪，请重试。':state.method==='magisk'&&state.enabled?'Root 自启配置已记录；实际效果需重启验证。':state.fallback&&state.enabled?'Root 不可用或不支持，已自动采用普通自启；实际效果需重启验证。':'自动检测设备支持的启动方式。';

 }
 async function refreshBoot(){
  if(bootBusy)return;
  const gen=++bootGeneration;
  try{const state=await api('/api/boot/config');if(gen===bootGeneration&&!bootBusy)renderBoot(state)}
  catch(e){if(gen===bootGeneration&&!bootBusy){bootState=null;bootToggle.disabled=true;byId('bootMode').textContent='读取失败';byId('bootHint').textContent=String(e.message||e)}}
 }
 async function changeBootMode(enabled){
  if(!bootState||bootBusy)return;
  bootBusy=true;++bootGeneration;bootToggle.disabled=true;
  if(enabled){
   bootToggle.checked=Boolean(bootState.enabled||bootState.pending);
   if(!await askAction({title:'启用设备开机自启',message:'优先检测已有 Root；不可用时自动准备 ADB 辅助组件。系统要求授权时，请在设备桌面确认。',confirmText:'确认开启'})){bootBusy=false;renderBoot(bootState);return}
  }
  byId('bootMode').textContent=enabled?'正在检测 Root / ADB…':'正在关闭…';
  byId('bootRetry').disabled=true;
  try{
   const result=await api('/api/boot/config','POST',{enabled});
   renderBoot(result);
   // Keep the status visible instead of automatically hiding the settings panel.
   // Users can open the remote desktop themselves if Android requests consent.
   toast(result.pending?'正在检测本机 ADB；如系统要求，请在设备桌面确认授权':enabled?'已保存自启设置，实际效果需重启验证':'已关闭开机自启');
  }
  catch(e){toast(e.message)}
  finally{bootBusy=false;await refreshBoot()}
 }
 bootToggle.addEventListener('change',()=>void changeBootMode(bootToggle.checked));
 byId('bootRetry').addEventListener('click',()=>void changeBootMode(true));
 byId('bootRefresh').addEventListener('click',()=>void refreshBoot());
 void refreshBoot();setInterval(()=>void refreshBoot(),15000);
 let passwordWasEnabled=false;
 const authToggle=byId('authToggle'),authPassword=byId('authPassword');
 const syncAuthVisibility=()=>{
  byId('authPasswordGroup').hidden=!authToggle.checked;
  byId('authWarning').hidden=authToggle.checked;
  byId('authHint').textContent=passwordWasEnabled
    ?'已有密码时，留空表示保持原密码'
    :'请输入要使用的密码（例如单个数字也可以）';
 };
 async function refreshAuth(){
  try{
   const config=await api('/api/auth/config');
   passwordWasEnabled=Boolean(config.enabled);
   authToggle.checked=passwordWasEnabled;
   byId('authMode').textContent=passwordWasEnabled?'已启用':'无需登录';
   byId('logout').hidden=!passwordWasEnabled;
   syncAuthVisibility();
  }catch(err){byId('authMode').textContent='读取失败'}
 }
 authToggle.addEventListener('change',syncAuthVisibility);
 byId('authSave').addEventListener('click',async()=>{
  const enabled=authToggle.checked,password=authPassword.value;
  if(enabled&&!password&&!passwordWasEnabled){
   toast('开启登录时请填写一个密码，任意长度均可');
   return;
  }
  const button=byId('authSave');button.disabled=true;
  if(!enabled&&!await askAction({title:'关闭网页登录密码',message:'关闭后，同一个局域网的设备可以访问并控制本设备。',confirmText:'确认关闭'})){button.disabled=false;return}
  try{
   await api('/api/auth/config','POST',{enabled,password});
   toast('登录设置已保存，正在重新进入控制台…');
   setTimeout(()=>location.replace('/'),600);
  }catch(err){toast(err.message);button.disabled=false}
 });
 const say=(msg)=>{byId('frameStatus').textContent=msg};
 async function status(){
  try{
   const s=await api('/api/status');
   byId('deviceName').textContent=[s.manufacturer,s.model].filter(Boolean).join(' ')||'Android 设备';
   byId('deviceInfo').textContent='已连接 · Android '+(s.android||'—');
   byId('androidVersion').textContent=s.android||'—';
   byId('architecture').textContent=s.abi||'—';
   byId('hostName').textContent=location.host;
   byId('version').textContent='v'+s.version;
   byId('online').textContent='设备在线';
   byId('liveDot').classList.add('ok');
  }catch(err){
   byId('online').textContent='连接中断';
   byId('liveDot').classList.remove('ok');
  }
 }
 async function capture(){
  if(refreshing||document.hidden)return;
  refreshing=true;
  try{
   const r=await fetch('/api/screen?at='+Date.now(),{cache:'no-store'});
   if(!r.ok)throw Error('当前无法获取屏幕，请确认设备支持截图');
   const blob=await r.blob();
   const u=URL.createObjectURL(blob);
   screen.onload=()=>{
    const prev=frameUrl;frameUrl=u;screen.style.display='block';empty.style.display='none';
    if(prev)URL.revokeObjectURL(prev);
   };
   screen.onerror=()=>{URL.revokeObjectURL(u);};
   screen.src=u;
   say('自动刷新 · 1.5 秒');
  }catch(err){say('画面不可用');empty.style.display='flex';empty.querySelector('strong').textContent=err.message;empty.querySelector('span:last-child').textContent='可尝试唤醒设备或检查系统显示权限';screen.style.display='none';}
  finally{refreshing=false;}
 }
 async function control(action,extra={}){
  try{await api('/api/control','POST',{action,...extra});setTimeout(capture,350);return true;}
  catch(err){toast(err.message);return false;}
 }
 document.querySelectorAll('[data-action]').forEach(b=>b.addEventListener('click',()=>control(b.dataset.action)));
 document.querySelectorAll('[data-swipe]').forEach(button=>button.addEventListener('click',()=>{
  if(!screen.naturalWidth||!screen.naturalHeight){
   toast('屏幕画面尚未加载，请先刷新画面');
   return;
  }
  const w=screen.naturalWidth,h=screen.naturalHeight;
  const pt=(x,y)=>({x:Math.round(w*x),y:Math.round(h*y)});
  const commands={
   up:{...pt(.5,.82),x2:pt(.5,.21).x,y2:pt(.5,.21).y},
   down:{...pt(.5,.20),x2:pt(.5,.82).x,y2:pt(.5,.82).y},
   left:{...pt(.82,.52),x2:pt(.18,.52).x,y2:pt(.18,.52).y},
   right:{...pt(.18,.52),x2:pt(.82,.52).x,y2:pt(.82,.52).y},
  };
  const swipe=commands[button.dataset.swipe];
  if(swipe)void control('swipe',swipe);
 }));
 const expandButton=byId('expandDesktop');
 expandButton.addEventListener('click',async()=>{
  const el=byId('desktopCol');
  try{
   if(document.fullscreenElement)await document.exitFullscreen();
   else if(el.requestFullscreen)await el.requestFullscreen();
   else throw Error('当前浏览器不支持全屏模式');
  }catch(err){toast('无法进入全屏：'+err.message)}
 });
 document.addEventListener('fullscreenchange',()=>{
  expandButton.textContent=document.fullscreenElement?'退出全屏':'全屏控制';
 });
 byId('refresh').addEventListener('click',capture);
 byId('logout').addEventListener('click',async()=>{try{await api('/api/logout','POST');location.replace('/');}catch(err){toast(err.message)}});
 function coordinates(event){
  const rect=screen.getBoundingClientRect();
  return {x:Math.max(0,Math.min(screen.naturalWidth-1,Math.round((event.clientX-rect.left)*screen.naturalWidth/rect.width))),
          y:Math.max(0,Math.min(screen.naturalHeight-1,Math.round((event.clientY-rect.top)*screen.naturalHeight/rect.height)))};
 }
 screen.addEventListener('pointerdown',event=>{
  if(!event.isPrimary)return;
  startPoint=coordinates(event);
  screen.setPointerCapture(event.pointerId);
 });
 screen.addEventListener('pointerup',event=>{
  if(!startPoint)return;
  const end=coordinates(event),start=startPoint;startPoint=null;
  if(Math.hypot(end.x-start.x,end.y-start.y)<20)control('tap',start);
  else control('swipe',{...start,x2:end.x,y2:end.y});
 });
 screen.addEventListener('pointercancel',()=>{startPoint=null;});
 function renderApps(){
  if(appPress){appRenderDeferred=true;return}
  const container=byId('appList');container.replaceChildren();
  const match=byId('searchApps').value.trim().toLowerCase();
  const visible=apps.filter(pkg=>{
   const label=appDetails.get(pkg)?.label||pkg;
   return pkg.toLowerCase().includes(match)||label.toLowerCase().includes(match);
  });
  if(appsError||!visible.includes(appMenuPackage))appMenuPackage='';
  byId('appCount').textContent=appsError?'读取失败':apps.length+' 个'+(appsTruncated?'（仅前 300 个）':'');
  if(appsError){const el=document.createElement('div');el.className='muted';el.textContent=appsError;container.append(el);return;}
  if(!visible.length){
   const el=document.createElement('div');el.className='muted';
   el.textContent=apps.length?'没有匹配的应用':'未检测到用户安装的应用';
   container.append(el);return;
  }
  for(const pkg of visible){
   const meta=appDetails.get(pkg);
   const label=meta?.label||pkg;
   const b=document.createElement('button');b.className='app-item';
   b.type='button';b.title='打开 '+label;b.setAttribute('aria-label','打开 '+label);
   const icon=document.createElement('span');icon.className='app-avatar';
   icon.textContent=label.slice(0,1).toUpperCase();
   if(meta?.hasIcon){
    const img=document.createElement('img');
    img.className='app-icon';img.alt='';img.loading='lazy';
    img.src='/api/app-icon?package='+encodeURIComponent(pkg)+'&v='+detailsGeneration;
    img.onerror=()=>{img.remove();icon.textContent=label.slice(0,1).toUpperCase();};
    icon.replaceChildren(img);
   }
   const copy=document.createElement('span');copy.className='app-copy';
   const title=document.createElement('strong');title.className='app-title';title.textContent=label;
   copy.append(title);
   if(label!==pkg){
    const sub=document.createElement('small');sub.className='app-package';sub.textContent=pkg;
    copy.append(sub);
   }
   b.append(icon,copy);
   const row=document.createElement('div');row.className='app-row';row.dataset.package=pkg;
   const more=document.createElement('button');more.type='button';more.className='app-more';more.textContent='⋯';more.setAttribute('aria-label','管理 '+label);more.setAttribute('aria-expanded',String(appMenuPackage===pkg));
   const menu=document.createElement('div');menu.className='app-menu';menu.hidden=appMenuPackage!==pkg;
   const remove=document.createElement('button');remove.type='button';remove.className='light';remove.textContent='卸载 '+label;
   remove.addEventListener('click',async()=>{
    closeAppMenu();
    if(!await askAction({title:'卸载应用',message:'卸载可能删除此应用的数据，请确认操作。',target:label+' · '+pkg,confirmText:'确认卸载',danger:true}))return;
    if(await control('uninstall',{package:pkg,confirm:pkg})){toast('应用已卸载：'+label);await loadApps(true)}
   });
   menu.append(remove);
   const openMenu=()=>setAppMenu(pkg);
   b.addEventListener('pointerdown',e=>{
    if(e.button!==0)return;
    endAppPress();suppressLaunchPackage='';
    appPress={x:e.clientX,y:e.clientY,timer:setTimeout(()=>{suppressLaunchPackage=pkg;openMenu()},550)};
   });
   b.addEventListener('contextmenu',e=>{e.preventDefault();endAppPress();suppressLaunchPackage=pkg;openMenu()});
   more.addEventListener('click',()=>setAppMenu(appMenuPackage===pkg?'':pkg));
   b.addEventListener('click',async()=>{
    if(suppressLaunchPackage===pkg){suppressLaunchPackage='';return}
    if(await control('launch',{package:pkg}))toast('已发送启动命令：'+label);
   });
   row.append(b,more,menu);container.append(row);
  }
 }
 async function enrichApps(list){
  const generation=++detailsGeneration;
  let pos=0;
  await Promise.all(Array.from({length:3},async()=>{
   while(generation===detailsGeneration){
    const pkg=list[pos++];
    if(!pkg)return;
    if(appDetails.has(pkg))continue;
    try{
     const meta=await api('/api/app-info?package='+encodeURIComponent(pkg));
     if(generation!==detailsGeneration)return;
     if(meta.package===pkg){
      appDetails.set(pkg,{...meta,checked:Date.now()});
      scheduleAppsRender();
     }
    }catch{
     // Some APK files or labels may not be accessible as the shell user.
     // Preserve the existing package-name listing as a safe fallback.
    }
   }
  }));
 }
 async function loadApps(force=false){
  const generation=++appListGeneration;
  ++detailsGeneration;
  try{
   const r=await api('/api/apps'+(force?'?refresh=1':''));
   if(generation!==appListGeneration)return;
   apps=(r.packages||[]).filter(pkg=>typeof pkg==='string');
   if(!apps.includes(appMenuPackage))appMenuPackage='';
   appsTruncated=Boolean(r.truncated);appsError='';
   for(const [pkg,meta] of appDetails)if(force||!apps.includes(pkg)||Date.now()-meta.checked>=(meta.hasIcon?600000:30000))appDetails.delete(pkg);
   renderApps();void enrichApps(apps);
  }catch(err){
   if(generation!==appListGeneration)return;
   appsError='应用列表不可用：'+err.message;renderApps();
  }
 }
 byId('searchApps').addEventListener('input',()=>{closeAppMenu();renderApps()});
 byId('refreshApps').addEventListener('click',()=>{closeAppMenu();void loadApps(true)});
 async function probeVnc(){
  const button=byId('probeVnc'),link=byId('vncLink'),status=byId('vncStatus');
  button.disabled=true;
  status.textContent='正在检查独立 noVNC 是否可用…';
  link.hidden=true;link.removeAttribute('href');
  try{
   const result=await api('/api/novnc/status');
   if(result.available && typeof result.url==='string' &&
      result.url === 'http://'+location.hostname+':5800/vnc.html'){
    link.href=result.url;link.hidden=false;
    status.textContent='检测到可访问的 noVNC 页面，可在新标签打开。';
   }else{
    status.textContent=result.reason||'未检测到独立 noVNC 服务；请继续使用上方的内置远程控制。';
   }
  }catch(err){
   status.textContent='noVNC 检测不可用：'+err.message;
  }finally{button.disabled=false}
 }
 byId('probeVnc').addEventListener('click',()=>{void probeVnc()});
 async function powerAction(action,label){
  if(!await askAction({title:label==='重启'?'重启设备':'关闭设备电源',message:label+'设备会中断当前远程连接。Android 可能要求 Root 或特殊权限。',expected:label,confirmText:'确认'+label,danger:true}))return;
  try{
   await api('/api/control','POST',{action,confirm:label});
   toast('已发送'+label+'命令，请观察设备是否响应');
  }catch(err){
   if(err instanceof TypeError){
    toast('与设备连接已断开，无法确认'+label+'是否成功执行');
   }else toast(err.message);
  }
 }
 byId('rebootDevice').addEventListener('click',()=>{void powerAction('reboot','重启')});
 byId('shutdownDevice').addEventListener('click',()=>{void powerAction('shutdown','关机')});
 byId('checkUpdate').addEventListener('click',async()=>{
  const button=byId('checkUpdate');button.disabled=true;byId('updatePill').textContent='查询中';
  try{
   const r=await api('/api/update/check');
   byId('updatePill').textContent=r.available?'发现 v'+r.latest:'当前已最新';
   availableVersion=r.available?r.latest:'';
   byId('applyUpdate').disabled=!r.available;
   byId('releaseNote').hidden=false;
   byId('releaseNote').textContent=r.notes||'此版本没有更新说明';
  }catch(err){byId('updatePill').textContent='检查失败';toast(err.message)}
  finally{button.disabled=false;}
 });
 byId('applyUpdate').addEventListener('click',async()=>{
  if(!availableVersion)return;
  const version=availableVersion,button=byId('applyUpdate');button.disabled=true;
  if(!await askAction({title:'安装更新',message:'设备服务将短暂重启，更新前将验证安装包。',target:'v'+version,confirmText:'确认更新'})){button.disabled=false;return}
  if(availableVersion!==version){toast('可用版本已变化，请重新确认');button.disabled=!availableVersion;return}
  toast('正在下载并校验更新包');
  try{await api('/api/update/apply','POST');toast('更新已准备就绪，服务即将重启');setTimeout(()=>location.reload(),14000);}
  catch(err){toast(err.message);button.disabled=false;}
 });
 status();loadApps();setInterval(()=>void loadApps(),60000);capture();void probeVnc();void refreshAuth();void refreshMetrics();
 setInterval(()=>{if(activeView==='desktop')void capture()},1500);setInterval(status,12000);setInterval(refreshMetrics,5000);
 document.addEventListener('visibilitychange',()=>{if(!document.hidden)capture()});
}
