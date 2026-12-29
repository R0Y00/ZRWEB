'use strict';
const $=id=>document.getElementById(id);
const names={received:'已收到',verified:'电脑已校验',failed:'下载失败',review:'待核对',downloading:'电脑下载中',cleaned:'附件已清理',main:'主店',branch02:'分店02',resolve:'已核对',retry:'重新同步',enable:'恢复入口',pause:'暂停入口',rotate:'更换链接'};
const fmt=t=>t.slice(0,19).replace('T',' '),size=n=>n>=1073741824?(n/1073741824).toFixed(2)+' GB':n>=1048576?(n/1048576).toFixed(1)+' MB':Math.ceil(n/1024)+' KB';
let page=0, dashboard;
function el(tag,text='',cls=''){const x=document.createElement(tag);x.textContent=text;x.className=cls;return x}
function link(text,url,download){const a=el('a',text);a.href=url;if(download)a.download=download;return a}
function btn(text,fn){const b=el('button',text);b.onclick=fn;return b}
function modal(s){$('heading').textContent=s;$('detail').replaceChildren();if(!$('drawer').open)$('drawer').showModal();$('drawer').scrollTop=0;return $('detail')}
function logged(on){$('login').hidden=on;$('panel').hidden=!on;if(!on)$('drawer').close()}
async function api(path,body,extra={}){
 const r=await fetch('/manage/'+path,body?{method:'POST',headers:{'X-Inbox':'1','Content-Type':'application/json',...extra},body:JSON.stringify(body)}:{});
 const data=await r.json();
 if(r.status===401)logged(false);
 if(!r.ok)throw Error(data.error.message);return data
}
window.onunhandledrejection=e=>{if(!$('login').hidden)$('err').textContent=e.reason.message==='请登录'?'':e.reason.message;else alert(e.reason.message)};
$('login').onsubmit=async e=>{e.preventDefault();await api('login',{password:$('pass').value});$('pass').value='';await load()};
$('logout').onclick=async()=>{await api('logout',{});for(const k of Object.keys(sessionStorage))if(k.startsWith('zr-reply-'))sessionStorage.removeItem(k);location.reload()};
$('close').onclick=()=>$('drawer').close();
$('events').onclick=()=>{
 const box=modal('最近操作');
 if(!dashboard.events.length)box.append(el('p','暂无操作记录'));
 for(const v of dashboard.events){const [k,...rest]=v.action.split(' ');box.append(el('p',fmt(v.time)+' · '+(names[k]||k)+' '+rest.join(' ')+' · '+(names[v.id]||v.id),'log'))}
};
function showShop(s){
 const box=modal(s.name+'收件入口');
 const img=el('img','','qr');img.src='/manage/qr?shop='+s.id;
 const url=link(s.url,s.url);url.target='_blank';url.rel='noreferrer';
 const controls=el('div','','controls');
 controls.append(link('下载二维码',img.src,s.id+'.png'),btn('复制链接',async()=>{await navigator.clipboard.writeText(s.url);alert('链接已复制')}));
 box.append(img,url,controls,el('hr'));
 for(const op of [s.active?'pause':'enable','rotate'])box.append(btn(names[op],async()=>{
 if(confirm(names[op]+'？'+(op==='rotate'?'旧链接和二维码将永久失效。':''))){await api('action',{id:s.id,action:op});await load();showShop(dashboard.shops.find(x=>x.id===s.id))}
 }))
}
async function load(){
 dashboard=await api('dashboard');logged(true);$('centers').hidden=!dashboard.delivery&&!dashboard.support;$('deliveryTab').hidden=!dashboard.delivery;$('supportTab').hidden=!dashboard.support;const stats=$('stats');stats.replaceChildren();
 $('events').hidden=$('inboxTab').hidden=!!dashboard.staff_only;
 if(dashboard.staff_only){
  $('inboxPanel').hidden=true;
  if(document.readyState==='complete')$('supportTab').click();
  else window.addEventListener('load',()=>$('supportTab').click(),{once:true});
  return
 }
 for(const s of dashboard.shops){
 const card=el('div','','paper stat'),top=el('div','','top');
 top.append(el('strong',s.name+(s.active?'':' · 已暂停')),btn('链接与二维码',()=>showShop(s)));
 card.append(top,el('p','今日新增 '+s.orders+' 单　提交 '+s.today+' 次'));stats.append(card)
 }
 const disk=el('div','','paper stat');disk.append(el('strong',dashboard.warning?'存储预警':'收件容量',dashboard.warning?'error':''),el('p',size(dashboard.used)+' / '+size(dashboard.quota)+'　磁盘剩余 '+size(dashboard.free)));stats.append(disk);
 await orders()
}
async function orders(){
 const q=new URLSearchParams(new FormData($('filters')));q.set('page',page);
 const result=await api('orders?'+q);const box=$('orders');box.replaceChildren();
 if(!result.items.length)box.append(el('p','暂无符合条件的订单','empty'));
 for(const d of result.items){
 const b=btn('',()=>details(d.key));b.className='order';
 const title=el('div');title.append(el('small',names[d.shop]),el('strong',d.key));
 const time=el('div');time.append(el('small',fmt(d.stamp)),el('span','第 '+d.batch+' 批 · 共 '+d.count+' 次'));
 const state=el('div');for(const s of d.states)state.append(el('span',names[s],'tag '+s));if(d.review)state.append(el('span','待核对','tag review'));
 b.append(title,time,el('span',d.files+' 件 · '+size(d.size)),state);box.append(b)
 }
 $('page').textContent=page+1;$('prev').disabled=!page;$('next').disabled=!result.has_more
}
async function details(key){
 const path='details?key='+encodeURIComponent(key);const {items}=await api(path);
 const box=modal(key);box.append(link('导出原文及清单 JSON','/manage/'+path,key+'.json'));
 for(const d of items){
 const part=el('section','','entry');
 part.append(el('strong','第 '+d.batch+' 批 · '+fmt(d.submitted_at)),el('small',names[d.shop_id]+' · 原单号 '+d.order_no+' · 原批次 '+d.batch_raw),el('small',d.submission_id),el('p',names[d.state]+' · '+fmt(d.updated_at)+' '+d.reason,d.state==='failed'?'error':''));
 if(d.flags.length||d.review)part.append(el('p',d.flags.join(' · ')+(d.review?'（待核对）':'（已核对）'),'warn'));
 part.append(el('pre',d.requirements),el('strong','附件 '+d.file_count+' 个'));
 for(const f of d.files){
 const file=el('p');file.append(f.state==='available'?link(f.original_name,'/manage/files/'+f.file_id,f.original_name):el('span',f.original_name+' · '+(f.state==='cleaned'?'已清理':'缺件'),'error'),el('small',size(f.size)+' · SHA-256 '+f.sha256));part.append(file)
 }
 const controls=el('div','','controls');
 for(const action of [d.review?'resolve':'review','retry'])controls.append(btn(action==='review'?'标为待核对':names[action],async()=>{
 if(action==='retry'&&!confirm('重新加入电脑待同步队列？'))return;
 await api('action',{action,id:d.submission_id});await load();await details(key)
 }));
 part.append(controls);box.append(part)
 }
}
$('prev').onclick=()=>{page--;orders()};$('next').onclick=()=>{page++;orders()};
$('filters').onsubmit=e=>{e.preventDefault();page=0;orders()};$('filters').onreset=()=>{page=0;setTimeout(orders)};
$('refresh').onclick=load;load()
