'use strict';
const $=s=>document.querySelector(s), esc=x=>String(x??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const mono=v=>'<span class="mono">'+esc(v||'—')+'</span>', flag=(v,s='ok')=>'<span class="flag '+s+'">'+esc(v)+'</span>';
const bt=(op,text,t='',cls='',ds=false)=>'<button class="'+cls+'" data-act="'+op+'" data-t="'+esc(t)+'" '+(ds?'disabled':'')+'>'+esc(text)+'</button>';
const box=(title,actions,body,foot='')=>'<section class="box"><div class="heading"><h2>'+esc(title)+'</h2><div class="actions">'+actions+'</div></div>'+body+(foot?'<div class="boxfoot">'+foot+'</div>':'')+'</section>';
const grid=(a,b)=>'<div class="grid">'+a+b+'</div>', block=b=>'<div class="block">'+b+'</div>';
const list=(...rows)=>'<dl class="list">'+rows.map(r=>'<div class="item">'+r.map(x=>'<div class="pair"><dt>'+x[0]+'</dt><dd>'+x[1]+'</dd></div>').join('')+'</div>').join('')+'</dl>';
const table=(h,b,cl)=>'<table class="'+cl+'"><thead><tr>'+h.map(x=>'<th'+(Array.isArray(x)?' class="'+x[1]+'">'+x[0]:'>'+x)+'</th>').join('')+'</tr></thead><tbody>'+b+'</tbody></table>';
const fmt=v=>Math.round(v/1024), pct=(v,t)=>t?Math.round(v*100/t):0, size=v=>v>=1073741824?(v/1073741824).toFixed(2)+' GiB':v>=1048576?(v/1048576).toFixed(1)+' MiB':Math.round(v/1024)+' KiB';
const clock=v=>new Date(v*1000).toLocaleTimeString('zh-CN',{hour12:false});
function span(v){v=Math.max(0,v);return (v>=86400?Math.floor(v/86400)+'d ':'')+[Math.floor(v/3600)%24,Math.floor(v/60)%60,v%60].map(n=>('0'+n).slice(-2)).join(':')}
function bars(v){return '<span class="signal" aria-hidden="true">'+[4,7,10,13].map((h,i)=>'<i style="height:'+h+'px" class="'+(v>i*25?'lit':'')+'"></i>').join('')+'</span>'}
const bar=p=>'<div class="track"><i style="width:'+Math.max(0,Math.min(100,p))+'%"></i></div>';
function spark(a,lim){
 if(a.length<2)return '';
 const max=Math.max(lim,...a),pts=a.map((v,i)=>[100*i/(a.length-1),31-29*v/max].map(x=>x.toFixed(2)).join(',')).join(' ');
 return '<svg class="spark" viewBox="0 0 100 33" preserveAspectRatio="none"><polygon fill="#f0f4f8" points="0,33 '+pts+' 100,33"/><polyline points="'+pts+'" fill="none" stroke="#467ea9" stroke-width="1.3" vector-effect="non-scaling-stroke"/></svg>'
}
const metric=(n,v,u,c,more,meta)=>'<div class="metric"><div class="row">'+n+'<span class="tag">'+meta+'</span></div><div class="readout"><span class="value">'+v+'<span class="unit">'+u+'</span></span>'+c+'</div><div class="mini">'+more+'</div></div>';
const stages={queued:'排队',card_busy:'卡忙',sim:'读卡',switching:'切卡',attach:'正在驻网',bearer:'建立 IMS 通道',ike:'连接 ePDG',ike_auth:'ePDG 认证',register:'注册中',registered:'已注册',leaving:'注销中',retry:'重试中'};
const tsstate={Running:'在线',Stopped:'已停止',NeedsLogin:'待登录',NeedsMachineAuth:'待批准',Starting:'连接中',Unavailable:'不可用',NoState:'未就绪'};
const issue={dns:'DNS 解析失败',timeout:'连接超时',refused:'连接被拒绝',radio:'蜂窝已关闭',denied:'注册被拒绝',ike:'隧道连接失败',retry:'注册重试中'};
const esimStages={authenticating:'认证中',downloading:'下载中',writing:'写入中'};
const labels={'telrio-hub':'Telrio Hub','telrio-node':'Telrio Node',tailscaled:'Tailscale','ufi-bridge':'事件桥','ufi-led':'指示灯','ufi-bark':'短信推送','ufi-web':'管理台'};
const powers={reboot:'重启设备',poweroff:'关闭设备'};
const ops={add:'新增网络',edit:'保存配置',forget:'删除网络',connect:'切换网络',restart:'重启服务',cell:'蜂窝设置',led:'指示灯',tail:'登录 Tailscale',...powers};
const radioOps={on:'开启蜂窝',off:'关闭蜂窝',volte:'优先 VoLTE',vowifi:'优先 VoWiFi'};
let d=null,tab='overview',selected=null,nearby=null,events=[],toastTimer,staleTimer,busy=false,loading=false,active=false,gen=0,settings=null,keyDraft=null;
function metrics(){
 const v=d.graph||[],now=v.at(-1)||{},ram=d.mem||{},used=(ram.total||0)-(ram.avail||0),root=d.root||{},cpu=v.map(x=>x.CPU),c=now.CPU;
 return '<div class="metrics">'+
 metric('CPU',c==null?'—':c.toFixed(1),'%',spark(cpu,10),'峰值 '+(v.length?Math.max(...cpu).toFixed(1)+'%':'—'),'4 核')+
 metric('内存',pct(used,ram.total),'%','<div class="meter">'+bar(pct(used,ram.total))+'</div>',ram.total?fmt(used)+' / '+fmt(ram.total)+' MiB':'—','RAM')+
 metric('系统盘',pct(root.used,root.total),'%','<div class="meter">'+bar(pct(root.used,root.total))+'</div>','可用 '+size(root.avail),'eMMC')+
 metric('CPU 温度',d.temp?.cpu||'—','°C',spark(v.map(x=>x.Temp),60),'基带 '+(d.temp?.modem||'—')+' °C','SoC')+'</div>'
}
function simBox(detail=false){
 const s=d.sim||{},r=d.rf||{},has=s.slot==='physical'||s.slot==='euicc',on=s.online&&!s.flight&&r.power!=='0'&&r.power!=='4',roam=s.roaming||r.reg==='5',srv=on&&(s.service||r.reg==='1'||r.reg==='5');
 const rat=({'7':'LTE','0':'GSM','2':'UMTS','11':'5G'})[r.rat]||'—',carrier=r.carrier||'';
 const net=!s.online?'节点离线':!has?'未就绪':!on?'已关闭':srv?(roam?'漫游':'已驻网'):r.reg==='3'?'驻网被拒':'搜索中';
 const stat=!s.online?'离线':!has?'未就绪':s.registered?'已注册':stages[s.stage]||'未注册';
 const label=has?(s.operator||'实体卡'):'未识别';
 let rows=[
 [['SIM 卡',esc(label)],['蜂窝网络',flag(net,srv?'ok':'warn')]],
 [['接入运营商',srv?esc(carrier||'—'):'—'],['网络制式',mono(srv?rat:'—')]],
 [['信号 RSSI',r.rssi!=null&&srv?bars(Math.min(100,Math.max(1,(r.rssi+113)*100/62)))+mono((r.rssi===-51?'≥ ':'')+r.rssi+' dBm'):'—'],['IMS 注册',flag(stat,s.registered?'ok':'warn')]],
 [['当前接入',mono(({volte:'VoLTE',vowifi:'VoWiFi'})[s.access]||'—')],['蜂窝上网',d.guard?flag('已阻止','muted'):flag('待检查','warn')]]
 ];
 if(detail)rows.push([['归属 PLMN',mono(s.operator)],['电话',s.calls?'通话活动中':'空闲']],[['接入偏好',mono(({volte:'VoLTE',vowifi:'VoWiFi'})[s.mode])],['无线电',on?'开启':'关闭']]);
 if(s.issue&&!s.registered)rows.push([['线路状态',esc(issue[s.issue]||s.issue)]]);
 return box('蜂窝线路',detail?bt('cell',on?'关闭蜂窝':'开启蜂窝',on?'off':'on','',!s.online||s.calls):bt('page','管理','cell'),list(...rows),detail?bt('cell','优先 VoLTE','volte','',!has||s.calls||s.mode==='volte')+bt('cell','优先 VoWiFi','vowifi','',!has||s.calls||s.mode==='vowifi'):'')
}
function tsFlag(){let t=d.ts||{};return flag(t.online?'在线':t.state==='Running'?'离线':tsstate[t.state]||'未连接',t.online?'ok':'warn')}
function networks(detail=false){
 const w=d.wifi||{}, latest=d.graph?.at(-1);
 return box('网络接口',tab==='wifi'?'':bt('page','Wi-Fi 管理','wifi'),
 list([['Wi-Fi',esc(w.name||'未连接')],['信号',w.signal?bars(w.signal)+mono(w.signal+'%'):'—']],
 [['局域网 IP',mono(d.ip)],['网关',mono(w.gateway)]],
 [['Tailscale',tsFlag()],['Tailnet IP',mono(d.tip)]],
 [['下载',mono(latest?size(latest.Rx)+'/s':'—')],['上传',mono(latest?size(latest.Tx)+'/s':'—')]]))
}
function tsBox(){
 const t=d.ts||{};
 return box('Tailscale',tsFlag(),list([['地址',mono(d.tip)],['网络',esc(t.net||'—')]],[['设备',esc(t.name||'—')],['版本',mono(d.tsVersion)]],[['DNS',mono(t.dns)]]),!t.online?(t.state==='NeedsLogin'||t.state==='Stopped'?bt('tail',t.state==='Stopped'?'连接':'授权登录','','primary'):''):'')
}
function svcTable(){
 let vers={'telrio-hub':d.hub,'telrio-node':d.node,'tailscaled':d.tsVersion,'ufi-bridge':'1.1','ufi-led':'1.1','ufi-bark':'1.0','ufi-web':'1.1'};
 const svcs=d.svc||{};
 const rows=Object.entries(labels).map(([key,l])=>{let a=svcs[key]||{},ok=a.state==='active';
 return '<tr><td>'+l+'</td><td>'+flag(ok?'运行中':a.state==='activating'?'启动中':a.state==='inactive'?'停止':'异常',ok?'ok':'warn')+'</td><td class="less mono">'+esc(vers[key])+'</td><td class="optional mono">'+(a.rss?(a.rss/1024).toFixed(1)+' MiB':'—')+'</td><td class="less mono">'+(ok?span(d.up-a.since):'—')+'</td><td class="less">'+(a.enabled==='enabled'?'启用':'关闭')+'</td><td><div class="actions">'+(key!=='ufi-web'?bt('restart','重启',key,'',!!(d.sim||{}).calls):'—')+'</div></td></tr>'}).join('');
 return box('系统服务','<span class="tag">'+Object.keys(labels).filter(x=>svcs[x]?.state==='active').length+' / '+Object.keys(labels).length+'</span>',table(['服务','状态',['版本','less'],['内存','optional'],['运行时长','less'],['自启','less'],'操作'],rows,'service-table'))
}
function unitState(key){
 const a=(d.svc||{})[key]||{};
 return a.state==='active'?flag('运行中','ok'):flag(a.state==='activating'?'启动中':a.state==='inactive'?'已停止':'异常','warn');
}
function settingsPage(){
 if(!settings)return box('设置','','<div class="empty">正在读取配置…</div>');
 const s=settings,b=s.bark||{},g=s.bridge||{},w=s.web||{},sys=s.system||{},led=s.led||{},fixed=sys.fixed||{};
 const night=(d.led||{}).night==='true'||!!led.dark;
 const keyItems=Array.isArray(b.key_items)?b.key_items:[];
 const keyView=!b.configured?flag('未配置','warn'):keyItems.length===1?mono(keyItems[0].masked):flag((b.keys||keyItems.length)+' 个已配置','ok');
 const barkCard=box('Bark 推送',bt('settings-bark','编辑','','primary'),
  list(
   [['状态',unitState('ufi-bark')],['设备 Key',keyView]],
   [['服务器',mono(b.server)],['分组',esc(b.group||'—')]],
   [['级别 / 标题',esc((b.level||'—')+' · '+(b.title||'—'))],['待发',mono(((d.bark||{}).pending||0)+' 条')]],
   [['桥接套接字',mono(b.bridge_socket)],['轮询',mono((b.poll_ms||1000)+' ms')]]
  ));
 const bridgeCard=box('事件桥',bt('settings-bridge','编辑','','primary'),
  list(
   [['状态',unitState('ufi-bridge')],['客户端',esc(g.client_name)]],
   [['Hub',mono(g.hub_addr)],['套接字',mono(g.socket)]],
   [['目标节点',mono(g.target)],['客户端 ID',mono(g.client_id)]],
   [['重连',mono((g.reconnect_secs||3)+' s')],['令牌文件',mono(g.hub_env)]]
  ));
 const webCard=box('管理台 / Tailscale',bt('settings-web','编辑','','primary')+bt('password','修改密码'),
  list(
   [['Serve 域名',mono(w.serve_name||'—')],['登录主机名',mono(w.tailnet_hostname||'—')]],
   [['账号',mono('admin')],['地址',mono('127.0.0.1:8180 · :8443')]]
  ));
 const sysCard=box('系统时间',bt('settings-system','编辑','','primary'),
  list(
   [['时区',mono(sys.timezone||'—')],['NTP',sys.ntp?flag('开启','ok'):flag('关闭','warn')]],
   [['同步',sys.time_sync?flag('正常','ok'):flag('待同步','warn')],['主机名',mono(sys.hostname||'—')]]
  ));
 const ledCard=box('指示灯',bt('led',night?'恢复指示灯':'夜间熄灯',night?'on':'off'),
  list(
   [['夜间模式',night?flag('已开启','muted'):flag('关闭','ok')],['目标节点',mono(sys.hostname||'—')]],
   [['主题',mono('state · sms_notice · call_notice')],['套接字',mono(fixed.bridge_socket)]]
  ));
 const fixedCard=box('固定配置','',
  list(
   [['Telrio Hub',mono(fixed.hub_addr)],['数据目录',mono(fixed.data_dir)]],
   [['令牌文件',mono(fixed.hub_env)],['看门狗',esc(fixed.watchdog)]],
   [['状态文件',mono(fixed.led_status)],['面板状态',mono(fixed.led_live)]],
   [['安全策略',d.guard?flag('已生效','ok'):flag('待检查','warn')]]
  ));
 return grid(barkCard,bridgeCard)+grid(webCard,sysCard)+grid(ledCard,fixedCard);
}
async function loadSettings(){settings=await api('settings')}
function barkMask(v){
 const a=[...String(v||'')];
 if(!a.length)return '';
 if(a.length<=4)return '•'.repeat(a.length);
 const keep=a.length<10?2:4;
 if(a.length<=keep*2)return a.slice(0,keep).join('')+'•'.repeat(a.length-keep);
 return a.slice(0,keep).join('')+'••••••••'+a.slice(-keep).join('');
}
function renderBarkKeyList(){
 const box=$('#barkKeys');if(!box||!keyDraft)return;
 const rows=[];
 for(const k of keyDraft.existing){
  if(keyDraft.removed.has(k.id))continue;
  rows.push('<div class="key-row"><label><input type="checkbox" name="key_select" data-kind="existing" data-id="'+esc(k.id)+'"><span class="mono">'+esc(k.masked)+'</span></label></div>');
 }
 keyDraft.added.forEach((key,i)=>{
  rows.push('<div class="key-row"><label><input type="checkbox" name="key_select" data-kind="new" data-idx="'+i+'"><span class="mono">'+esc(barkMask(key))+'</span></label></div>');
 });
 box.innerHTML=rows.length?rows.join(''):'<div class="key-row"><span class="muted">—</span></div>';
}
function barkKeyAction(op){
 if(!keyDraft)return;
 if(op==='bark-key-del'){
  const rmNew=new Set();
  for(const el of document.querySelectorAll('#barkKeys input[name="key_select"]:checked')){
   if(el.dataset.kind==='existing')keyDraft.removed.add(el.dataset.id);
   else if(el.dataset.kind==='new')rmNew.add(Number(el.dataset.idx));
  }
  if(rmNew.size)keyDraft.added=keyDraft.added.filter((_,i)=>!rmNew.has(i));
 }else if(op==='bark-key-clear'){
  for(const k of keyDraft.existing)keyDraft.removed.add(k.id);
  keyDraft.added=[];
 }else if(op==='bark-key-add'){
  const ta=$('#barkAddKeys');if(!ta)return;
  for(const key of ta.value.split(/\r?\n/).map(x=>x.trim()).filter(Boolean)){
   if(!keyDraft.added.includes(key))keyDraft.added.push(key);
  }
  ta.value='';
 }
 renderBarkKeyList();
}
async function openSettings(kind){
 try{if(!settings)await loadSettings()}catch(e){notify(e.message);return}
 const s=settings||{},b=s.bark||{},g=s.bridge||{},w=s.web||{},sys=s.system||{};
 if(kind==='bark'){
  const levels=[['','默认'],['active','active'],['timeSensitive','timeSensitive'],['passive','passive'],['critical','critical']].map(x=>'<option value="'+x[0]+'"'+((b.level||'')===x[0]?' selected':'')+'>'+x[1]+'</option>').join('');
  const items=Array.isArray(b.key_items)?b.key_items:[];
  keyDraft={existing:items.map(k=>({id:k.id,masked:k.masked})),added:[],removed:new Set()};
  const html='<label>Bark 服务器<input name="server" required value="'+esc(b.server||'')+'"></label>'+
   '<div id="barkKeys" class="key-list"></div>'+
   '<div class="key-actions"><button type="button" data-act="bark-key-del">删除所选</button><button type="button" data-act="bark-key-clear">清空全部</button></div>'+
   '<label>添加 Key<textarea id="barkAddKeys" rows="2" placeholder="每行一个"></textarea></label>'+
   '<div class="key-actions"><button type="button" data-act="bark-key-add">添加</button></div>'+
   '<label>分组<input name="group" value="'+esc(b.group||'')+'"></label>'+
   '<label>标题<input name="title" value="'+esc(b.title||'')+'"></label>'+
   '<label>级别<select name="level">'+levels+'</select></label>'+
   '<label>铃声<input name="sound" value="'+esc(b.sound||'')+'"></label>'+
   '<label><input type="checkbox" name="include_sender" '+(b.include_sender?'checked':'')+'>标题含发送号码</label>'+
   '<label><input type="checkbox" name="include_line" '+(b.include_line?'checked':'')+'>副标题显示线路</label>'+
   '<label>桥接套接字<input name="bridge_socket" value="'+esc(b.bridge_socket||'')+'"></label>'+
   '<label>短信文件<input name="sms_file" value="'+esc(b.sms_file||'')+'"></label>'+
   '<label>状态文件<input name="state_file" value="'+esc(b.state_file||'')+'"></label>'+
   '<label>轮询 (ms)<input name="poll_ms" type="number" min="100" value="'+esc(b.poll_ms??1000)+'"></label>'+
   '<label>超时 (s)<input name="timeout_sec" type="number" min="1" value="'+esc(b.timeout_sec??10)+'"></label>'+
   '<label>重试上限 (s)<input name="retry_max_sec" type="number" min="1" value="'+esc(b.retry_max_sec??60)+'"></label>'+
   '<label>待发上限<input name="max_pending" type="number" min="1" value="'+esc(b.max_pending??100)+'"></label>'+
   '<label>去重上限<input name="max_seen" type="number" min="1" value="'+esc(b.max_seen??2000)+'"></label>';
  selected={op:'settings-bark'};modal('编辑 Bark 推送',html,'保存');renderBarkKeyList();
 }else if(kind==='bridge'){
  const html='<label>客户端名称<input name="client_name" required maxlength="64" value="'+esc(g.client_name||'')+'"></label>'+
   '<label>重连间隔 (s)<input name="reconnect_secs" type="number" min="1" max="3600" value="'+esc(g.reconnect_secs??3)+'"></label>';
  selected={op:'settings-bridge'};modal('编辑事件桥',html,'保存');
 }else if(kind==='web'){
  const html='<label>Tailscale Serve 域名<input name="serve_name" value="'+esc(w.serve_name||'')+'"></label>'+
   '<label>Tailscale 登录主机名<input name="tailnet_hostname" value="'+esc(w.tailnet_hostname||'')+'"></label>';
  selected={op:'settings-web'};modal('管理台 / Tailscale',html,'保存');
 }else if(kind==='system'){
  const zones=Array.isArray(sys.timezones)?sys.timezones.slice():[];
  if(sys.timezone&&!zones.includes(sys.timezone))zones.unshift(sys.timezone);
  if(!zones.length)zones.push('Etc/UTC');
  const options=zones.map(z=>'<option value="'+esc(z)+'"'+(z===sys.timezone?' selected':'')+'>'+esc(z)+'</option>').join('');
  const html='<label>时区<select name="timezone" required>'+options+'</select></label>'+
   '<label><input type="checkbox" name="ntp" '+(sys.ntp?'checked':'')+'>NTP 自动对时</label>';
  selected={op:'settings-system'};modal('系统时间',html,'保存');
 }
}
function ledBox(){
 const {network:n,line:l,night:nt}=d.led||{},off=nt==='true';
 let col=({Ready:'green',Attached:'green',Active:'green',Ringing:'amber'})[l]||'red';
 let lamp=(c,name,x)=>'<div class="band"><div class="indicator"><i class="led '+(off?'':c)+'"></i>'+name+'</div><span>'+esc(off?'已熄灭':x||'—')+'</span></div>';
 return box('指示灯',flag(off?'夜间模式':'自动',off?'muted':'ok'),
 lamp('blue','网络灯',({NoWifi:'慢闪 · Wi-Fi 未连',NoTailnet:'双闪 · Tailnet 离线',Boot:'快闪 · 正在启动',Online:'常亮 · 在线'})[n])+
 lamp(col,'通信灯',({NoSim:'红常亮 · 未读到卡',Searching:'红慢闪 · 搜网',Probing:'红慢闪 · 读卡',Attached:'绿慢闪 · 已驻网',Retry:'红快闪 · 重试',Offline:'红快闪 · 会话离线',Ready:'绿常亮 · 已注册',Active:'绿快闪 · 通话',Ringing:'红绿交替 · 来电'})[l]),
 bt('led',off?'恢复指示灯':'夜间熄灯',off?'on':'off'))
}
function barkBox(){
 const b=d.bark||{},a=(d.svc||{})['ufi-bark']||{},ok=a.state==='active';
 const state=ok?flag('运行中','ok'):flag(a.state==='activating'?'启动中':a.state==='inactive'?'已停止':'异常','warn');
 const cfg=b.configured?flag('已配置','ok'):flag('未配置','warn');
 const keys=b.keys?mono(String(b.keys)+' 个'):mono('—');
 return box('短信 Bark 推送',state,list(
  [['设备 Key',cfg],['通知设备',keys]],
  [['待发',mono((b.pending||0)+' 条')],['分组',esc(b.group||'短信')]],
  [['服务器',mono(b.server||'api.day.app')]]
 ))
}
function composeCode(smdp,code){
 const s=String(smdp||'').trim(),c=String(code||'').trim();
 const strip=x=>x.trim().replace(/^https?:\/\//i,'').replace(/\/+$/,'');
 const isLpa=x=>/^lpa:/i.test(x)||x.startsWith('1$');
 const smdpOf=x=>{let t=x.trim();if(/^lpa:/i.test(t))t=t.slice(4).trim();if(!t.startsWith('1$'))return '';const r=t.slice(2),i=r.indexOf('$');return i<0?'':strip(r.slice(0,i))};
 if(isLpa(s))return s;
 if(isLpa(c)){if(!s)return c;const m=smdpOf(c);if(m&&strip(s).toLowerCase()===m.toLowerCase())return c}
 const host=strip(s);if(!host||!c)return '';
 return 'LPA:1$'+host+'$'+c
}
function esimSlotLabel(slot){return ({physical:'实体 SIM',euicc:'eUICC',empty:'卡槽为空',no_hardware:'未检测到卡槽',probing:'识别中',fault:'卡故障'})[slot]||slot||'未识别'}
function esimPage(){
 const e=d.esim||{},profiles=Array.isArray(e.profiles)?e.profiles:[],online=!!e.online;
 const state=e.connected?flag(online?'节点在线':'节点离线',online?'ok':'bad'):flag('未连接','warn');
 if(e.slot!=='euicc')return block(box('eSIM',state,list([['卡槽',esc(esimSlotLabel(e.slot))],['EID',mono('—')]])));
 const inst=e.install,busyInstall=!!inst;
 const rows=profiles.map(p=>{
  const active=!!p.enabled||p.iccid===e.active_iccid,name=p.name||p.nickname||p.default_name||'—';
  return '<tr><td>'+esc(name)+'</td><td data-label="运营商">'+esc(p.provider||'—')+'</td><td data-label="ICCID" class="mono">'+esc(p.iccid)+'</td><td>'+(active?flag('使用中','ok'):flag('未启用','muted'))+'</td><td class="actionCell"><div class="actions">'+bt('esim-switch','切换',p.iccid,'',active||busyInstall)+bt('esim-rename','重命名',p.iccid,'',busyInstall)+bt('esim-delete','删除',p.iccid,'danger',busyInstall)+'</div></td></tr>'}).join('');
 const stage=inst?esimStages[inst.stage]||inst.stage||'—':'';
 const total=inst?Number(inst.step_total)||0:0,done=inst?Number(inst.step_done)||0:0;
 const progress=inst?block(box('正在安装 eSIM',mono(stage),'<div class="band"><div style="width:100%"><div class="row"><span>'+esc(stage)+'</span><span class="spacer"></span>'+mono(done+' / '+total)+'</div>'+bar(total?pct(done,total):0)+'</div></div>'+list([['SM-DP+',mono(inst.smdp)],['ICCID',mono(inst.iccid)]]))):'';
 return progress+
  block(box('eUICC',state,list([['EID',mono(e.eid||'—')],['当前激活',mono(e.active_iccid||'—')]],[['配置文件',mono(profiles.length+' 个')],['卡槽',esc(esimSlotLabel(e.slot))]])))+
  block(box('eSIM 配置',bt('esim-add','添加 eSIM','','primary',busyInstall||!!e.calls),rows?table(['名称','运营商','ICCID','状态','操作'],rows,'mobile'):'<div class="empty">暂无 eSIM 配置</div>'))
}
function wifiPage(){
 const w=d.wifi||{},profiles=w.profiles||[];
 const rows=[...profiles].sort((a,b)=>b.Priority-a.Priority).map(x=>'<tr><td>'+esc(x.Name)+'</td><td>'+(x.Active?flag('已连接'):flag('未连接','muted'))+'</td><td data-label="优先级" class="mono">'+x.Priority+'</td><td data-label="自动连接">'+(x.Auto?'开启':'关闭')+'</td><td class="actionCell"><div class="actions">'+bt('edit','编辑',x.ID)+bt('connect','连接',x.ID,'',x.Active)+bt('forget','删除',x.ID,'danger',x.Active)+'</div></td></tr>').join('');
 const nets=(nearby||[]).map((x,i)=>'<tr><td>'+esc(x.name)+'</td><td>'+bars(x.signal)+x.signal+'%</td><td class="mono">'+esc(x.freq)+'</td><td>'+esc(x.security||'开放')+'</td><td class="actionCell"><div class="actions">'+(profiles.some(y=>y.Name===x.name)?flag('已保存','muted'):bt('nearby','添加',i,'',!x.security.includes('WPA')))+'</div></td></tr>').join('');
 return block(box('已保存网络',bt('add','添加网络','','primary'),rows?table(['SSID','状态','优先级','自动连接','操作'],rows,'mobile'):'<div class="empty">无已保存网络</div>'))+
 block(box('附近网络',bt('scan','扫描'),nets?table(['SSID','信号','频率','安全','操作'],nets,'mobile'):'<div class="empty">'+(nearby===null?'未扫描':'未发现网络')+'</div>'))+grid(networks(),box('无线接口',mono('wlan0'),list([['频率',mono(w.freq)],['安全',esc(w.security||'—')]],[['网络',esc(w.name||'—')],['默认出口',mono(w.gateway?'wlan0':'—')]])))
}
function telrio(){let s=d.sim||{};return box('Telrio',flag(s.online?'节点在线':'节点离线',s.online?'ok':'bad'),list([['节点',mono('本机')],['Hub 端口',mono('9472')]],[['Hub',mono(d.hub)],['Node',mono(d.node)]],[['局域网',mono(d.ip)],['Tailnet',mono(d.tip)]],[['数据目录',mono('/srv/node-data/telrio')]]),bt('page','管理服务','services'))}
function storage(){
 const disk=(n,v)=>'<div class="band"><div style="width:100%"><div class="row"><span>'+n+'</span><span class="spacer"></span>'+mono(size(v.used)+' / '+size(v.total))+'</div>'+bar(pct(v.used,v.total))+'<div class="mini">可用 '+size(v.avail)+'</div></div></div>';
 return box('存储',mono('eMMC'),disk('系统 /',d.root)+(d.data?disk('数据 /srv/node-data',d.data):flag('数据分区未挂载','bad'))+list([['寿命代码',mono(d.wear)],['预警',d.eol==='0x01'?flag('正常'):flag(d.eol||'未知','warn')]]))
}
function systemPage(){return metrics()+grid(box('设备',bt('password','修改密码'),list([['系统',mono('Debian '+d.version)],['架构',mono('ARM64')]],[['内核',mono(d.kernel)]],[['运行时长',mono(span(d.up))],['时钟同步',d.timeSync?flag('正常'):flag('待同步','warn')]],[['USB',mono(d.usb)],['ZRAM 已用',mono(fmt(d.mem?.swap||0)+' MiB')]]),bt('reboot','重启设备')+bt('poweroff','关机','','danger')),storage())+grid(ledBox(),box('本次管理操作',bt('events','刷新'),events.length?events.slice(0,6).map(e=>'<div class="band event"><span><time class="mono">'+clock(e.time)+'</time>'+esc(ops[e.op.split('.')[0]]||e.op)+' '+esc(labels[e.op.split('.')[1]]||'')+'</span>'+flag(e.ok?'已提交':'失败',e.ok?'ok':'bad')+'</div>').join(''):'<div class="empty">暂无操作</div>'))}
function render(){
 if(!active||!d)return
 $('#clock').textContent=clock(d.now);$('#uptime').textContent='运行 '+span(d.up);
 document.querySelectorAll('[data-page]').forEach(el=>{el.classList.toggle('selected',el.dataset.page===tab);el.setAttribute('aria-current',el.dataset.page===tab?'page':'false')});
 const parts={overview:()=>metrics()+grid(simBox(),networks())+block(svcTable())+block(tsBox())+grid(barkBox(),ledBox()),wifi:wifiPage,cell:()=>grid(simBox(true),telrio())+block(networks()),esim:esimPage,services:()=>block(svcTable())+grid(telrio(),tsBox())+block(barkBox()),system:systemPage,settings:settingsPage};
 const focused=document.activeElement.closest('#content button');
 const pos=focused?[...document.querySelectorAll('#content button')].indexOf(focused):-1;
 const html=parts[tab]();const root=$('#content');const tmp=document.createElement('div');tmp.innerHTML=html;
 if(root.childElementCount!==tmp.childElementCount||root.dataset.tab!==tab){root.replaceChildren(...tmp.childNodes);root.dataset.tab=tab}
 else{Array.from(tmp.children).forEach((child,i)=>{if(!root.children[i].isEqualNode(child))root.children[i].replaceWith(child)})}
 if(pos>=0)document.querySelectorAll('#content button')[pos]?.focus({preventScroll:true})
}
function viewAuth(){active=false;d=null;nearby=null;events=[];gen++;clearTimeout(staleTimer);$('#app').hidden=true;$('#tools').hidden=true;$('#auth').hidden=false;$('#content').replaceChildren();$('#modal').close();$('#fields').replaceChildren();$('#signin').password.value=''}
async function api(path,data,wait=40000){
 const ctl=new AbortController(),timer=setTimeout(()=>ctl.abort(),wait)
 try{
  let resp=await fetch('/api/'+path,{method:data?'POST':'GET',signal:ctl.signal,headers:{'X-UFI':'1','Content-Type':'application/json'},body:data?JSON.stringify(data):undefined,cache:'no-store'});
  if(resp.status===401&&path!=='login'){viewAuth();throw Error('请重新登录')}
  let result=await resp.json();if(!resp.ok)throw Error(result.error||'操作失败');return result
 }catch(e){if(e instanceof TypeError||e.name==='AbortError')throw Error('设备连接中断');throw e}finally{clearTimeout(timer)}
}
function notify(t){let el=$('#toast');clearTimeout(toastTimer);el.textContent=t;el.hidden=false;toastTimer=setTimeout(()=>el.hidden=true,3400)}
async function refresh(force=false){
 if(loading||!force&&(!active||busy||document.hidden||$('#modal').open))return
 let g=gen;loading=true
 try{let s=await api('status',null,15000);if(g!==gen)return;d=s;active=true;$('#auth').hidden=true;$('#app').hidden=false;$('#tools').hidden=false;$('#alert').hidden=true;render()
  clearTimeout(staleTimer)
  if(s.stale&&!busy&&!document.hidden)staleTimer=setTimeout(()=>refresh(true),500)
 }
 catch(e){if(active){$('#alert').hidden=false;$('#alert').textContent=e.message+' · 上次更新 '+clock(d.now)}else viewAuth()}
 finally{loading=false}
}
const action=a=>api('action',a);
async function historyList(){events=(await action({op:'events'})).items||[];render()}
async function go(name){if(!['overview','wifi','cell','esim','services','system','settings'].includes(name))return;tab=name;window.scrollTo(0,0);if(tab==='system')await historyList();if(tab==='settings')await loadSettings();render();await refresh()}
$('#signin').addEventListener('submit',async e=>{
 e.preventDefault();const f=e.target;btypes(f,true);$('#err').textContent=''
 try{await api('login',{user:f.user.value,password:f.password.value});f.password.value='';await refresh(true)}
 catch(x){$('#err').textContent=x.message;f.password.value=''}finally{btypes(f,false)}
})
function btypes(f,b){f.querySelectorAll('button').forEach(el=>el.disabled=b)}
function modal(title,body,button='确认',danger=false){
 $('#title').textContent=title;$('#fields').innerHTML=body;$('#commit').textContent=button;$('#commit').className=danger?'primary danger':'primary';$('#dialogError').textContent='';$('#modal').showModal()
}
function profileForm(kind,id){
 let x=kind==='edit'?(d.wifi?.profiles||[]).find(p=>p.ID===id):null;
 selected={op:x?'edit':'add',target:x?id:''};
 const ssid=x?.Name||nearby?.[kind==='nearby'?Number(id):-1]?.name||'';
 modal(x?'编辑 Wi-Fi':'添加 Wi-Fi','<label>SSID<input name="ssid" autocomplete="off" maxlength="32" required value="'+esc(ssid)+'" '+(x?'readonly':'')+'></label><label>'+(x?'新密码（留空保留）':'WPA 密码')+'<input name="psk" type="password" autocomplete="new-password" minlength="8" maxlength="63" '+(x?'':'required')+'></label><label>优先级<input type="number" min="-999" max="999" name="priority" required value="'+(x?.Priority??50)+'"></label><label><input name="auto" type="checkbox" '+(!x||x.Auto?'checked':'')+'>自动连接</label>','保存')
}
async function execute(a){
 const ans=await action(a);
 if(a.op==='tail'&&ans.url){selected=null;$('#modal').close();modal('Tailscale 授权','<a href="'+esc(ans.url)+'" target="_blank" rel="noopener noreferrer">打开 Tailscale 登录页 ↗</a>','完成');return}
 $('#modal').close();$('#fields').replaceChildren()
 if(a.op==='scan'){nearby=ans.nets||[];render();return}
 notify(({reboot:'设备正在重启',poweroff:'设备正在关机',restart:'重启已提交',connect:'已提交切换，地址可能变化',led:'灯控已更新',tail:'连接已提交',cell:'线路设置已提交'})[a.op]||'配置已保存')
 if(tab==='system')await historyList()
 setTimeout(()=>refresh(true),750)
}
$('#editor').addEventListener('submit',async e=>{
 e.preventDefault();if(!selected){$('#modal').close();return}if(busy)return;let a={...selected,confirm:'yes'}
 if(['edit','add'].includes(a.op)){const f=e.target.elements;Object.assign(a,{ssid:f.ssid.value,psk:f.psk.value,priority:Number(f.priority.value),auto:f.auto.checked})}
 busy=true;btypes(e.target,true);$('#dialogError').textContent='处理中…'
 try{
 if(String(a.op).startsWith('settings-')){
  const f=e.target.elements;let payload={};
  if(a.op==='settings-bark'){payload={section:'bark',server:f.server.value,add_keys:keyDraft?keyDraft.added:[],remove_keys:keyDraft?[...keyDraft.removed]:[],clear_keys:false,group:f.group.value,sound:f.sound.value,level:f.level.value,title:f.title.value,include_sender:f.include_sender.checked,include_line:f.include_line.checked,bridge_socket:f.bridge_socket.value,sms_file:f.sms_file.value,state_file:f.state_file.value,poll_ms:Number(f.poll_ms.value),timeout_sec:Number(f.timeout_sec.value),retry_max_sec:Number(f.retry_max_sec.value),max_pending:Number(f.max_pending.value),max_seen:Number(f.max_seen.value)}}
  else if(a.op==='settings-bridge'){payload={section:'bridge',client_name:f.client_name.value,reconnect_secs:Number(f.reconnect_secs.value)}}
  else if(a.op==='settings-web'){payload={section:'web',serve_name:f.serve_name.value,tailnet_hostname:f.tailnet_hostname.value}}
  else if(a.op==='settings-system'){payload={section:'system',timezone:f.timezone.value,ntp:f.ntp.checked}}
  await api('settings',payload);
  $('#modal').close();$('#fields').replaceChildren();keyDraft=null;notify('设置已保存');
  try{await loadSettings()}catch(_){}
  render();setTimeout(()=>refresh(true),800);return;
 }
 if(String(a.op).startsWith('esim-')){
  const f=e.target.elements;
  if(a.op==='esim-preview'){
   const ac=composeCode(f.smdp.value,f.code.value);
   if(!ac)throw Error('请输入 SM-DP+ 与激活码');
   const res=await api('esim',{action:'preview',activation_code:ac},340000);
   const p=res.preview||{},eid=(d.esim||{}).eid||'';
   if(!eid)throw Error('EID 无效');
   if(!p.iccid)throw Error('预览结果无效');
   selected={op:'esim-install',activation_code:ac,preview:p};
   modal('安装 eSIM',list([['运营商',esc(p.provider||'—')],['配置文件',esc(p.profile_name||'—')]],[['ICCID',mono(p.iccid)],['EID',mono(eid)]])+'<label>确认码'+(p.confirmation_code_required?'':'（可选）')+'<input name="confirmation_code" autocomplete="off" '+(p.confirmation_code_required?'required':'')+'></label>','安装');
   return;
  }
  if(a.op==='esim-install'){
   const p=a.preview||{};
   const payload={action:'install',activation_code:a.activation_code,expected_eid:(d.esim||{}).eid||'',expected_iccid:p.iccid||'',confirmation_code:(f.confirmation_code?.value||'').trim()};
   const poll=setInterval(async()=>{try{const cur=await api('esim'),i=cur.install;if(i)$('#dialogError').textContent='安装中 · '+(esimStages[i.stage]||i.stage)+' '+i.step_done+' / '+i.step_total}catch(_){}} ,800);
   try{await api('esim',payload,340000)}finally{clearInterval(poll)}
   $('#modal').close();$('#fields').replaceChildren();notify('eSIM 安装完成');await refresh(true);return;
  }
  if(a.op==='esim-rename'){
   await api('esim',{action:'rename',iccid:a.iccid,nickname:f.nickname.value},340000);
   $('#modal').close();$('#fields').replaceChildren();notify('备注已更新');await refresh(true);return;
  }
  if(a.op==='esim-switch'){
   await api('esim',{action:'switch',iccid:a.iccid},340000);
   $('#modal').close();$('#fields').replaceChildren();notify('已提交切换');await refresh(true);return;
  }
  if(a.op==='esim-delete'){
   await api('esim',{action:'delete',iccid:a.iccid},340000);
   $('#modal').close();$('#fields').replaceChildren();notify('eSIM 已删除');await refresh(true);return;
  }
  return;
 }
 if(a.op==='password'){
  const f=e.target.elements,current=f.current.value,next=f.next.value,repeat=f.repeat.value;
  if([...next].length<12||[...next].length>128||!next.trim())throw Error('新密码须为 12–128 个字符')
  if(next!==repeat)throw Error('两次输入的新密码不一致')
  await api('password',{current,next,repeat});tab='overview';viewAuth();notify('密码已修改，请重新登录');return
 }
 await execute(a)
 }catch(x){$('#dialogError').textContent=x.message}
 finally{busy=false;btypes(e.target,false)}
})
$('#modal').addEventListener('cancel',e=>{if(busy)e.preventDefault();else $('#fields').replaceChildren()})
document.addEventListener('click',async e=>{
 const el=e.target.closest('button');if(!el||busy)return;
 const op=el.dataset.act,id=el.dataset.t||'';
 try{
 if(el.dataset.page)return await go(el.dataset.page)
 if(!op)return
 if(op==='cancel'){$('#modal').close();$('#fields').replaceChildren();return}
 if(op==='password'){
 selected={op}
 modal('修改管理密码','<input type="hidden" name="username" autocomplete="username" value="admin"><label>当前密码<input type="password" name="current" autocomplete="current-password" required autofocus></label><label>新密码<input type="password" name="next" autocomplete="new-password" placeholder="12–128 个字符" required></label><label>确认新密码<input type="password" name="repeat" autocomplete="new-password" required></label>','保存并重新登录')
 return
 }
 if(op==='logout'){await api('logout',{});viewAuth();tab='overview';return}
 if(op==='reload'){await refresh(true);return}
 if(op==='page')return await go(id)
 if(['settings-bark','settings-bridge','settings-web','settings-system'].includes(op))return await openSettings(op.slice('settings-'.length))
 if(op==='esim-add'){selected={op:'esim-preview'};modal('添加 eSIM','<label>SM-DP+ 地址<input name="smdp" autocomplete="off" placeholder="smdp.example.com"></label><label>激活码<input name="code" autocomplete="off" placeholder="LPA:1$... 或匹配 ID" required></label>','预览');return}
 if(['esim-switch','esim-rename','esim-delete'].includes(op)){const p=(d.esim?.profiles||[]).find(x=>x.iccid===id)||{},name=p.name||p.nickname||p.default_name||'—';if(op==='esim-rename'){selected={op:'esim-rename',iccid:id};modal('重命名 eSIM','<label>备注名称<input name="nickname" autocomplete="off" maxlength="64" value="'+esc(p.nickname||'')+'"></label>','保存');return}selected={op,iccid:id};if(op==='esim-switch')modal('切换 eSIM',esc('切换到 '+name+'？线路将重新注册。'),'切换');else modal('删除 eSIM',esc('删除 '+name+'？'),'删除',true);return}
 if(op==='bark-key-del'||op==='bark-key-clear'||op==='bark-key-add'){barkKeyAction(op);return}
 if(op==='events')return await historyList()
 if(['add','edit','nearby'].includes(op))return profileForm(op,id)
 if(op==='led'||op==='scan'){
   busy=true;el.disabled=true;let old=el.textContent;el.textContent=op==='scan'?'扫描中…':'处理中…'
   try{await execute({op,target:id})}finally{busy=false;el.disabled=false;el.textContent=old}
   return
 }
 let title=ops[op]||'',q='',danger=false
 if(op==='restart'){q='重启 '+labels[id]+'？连接可能短暂中断。'}
 if(op==='connect'||op==='forget'){let p=(d.wifi?.profiles||[]).find(w=>w.ID===id),n=p?.Name||'';q=op==='forget'?'删除 '+n+' 的连接配置？':'切换到 '+n+'？当前网页连接可能中断。';danger=op==='forget'}
 if(op==='reboot'||op==='poweroff'){danger=true;q=op==='poweroff'?'关闭设备？再次开机需要断电重接。':'重启设备？所有服务将暂时中断。'}
 if(op==='cell'){title=radioOps[id];q=({on:'开启蜂窝并尝试驻网？漫游可能产生费用。普通蜂窝上网仍受限。',off:'关闭蜂窝无线电？VoLTE 和蜂窝短信可能中断。',volte:'切换为优先 VoLTE？线路会重新注册。',vowifi:'切换为优先 VoWiFi？线路会重新注册。'})[id]}
 if(op==='tail')q='连接当前 Tailnet？如需登录，将打开授权入口。'
 if(!q)return;selected={op,target:id};modal(title,esc(q),'确认',danger)
 }catch(x){notify(x.message)}
})
document.addEventListener('visibilitychange',()=>{if(!document.hidden)refresh()})
setInterval(()=>refresh(),5000);refresh(true)
