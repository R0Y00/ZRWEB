'use strict';
(()=>{
 const tags={active:'有效',draft:'未发布',expired:'已过期',revoked:'已撤销',final:'定稿',preview:'水印预览',ready:'已就绪',uploading:'上传中',published:'已发布'};
 const labels={create:'创建交付',historical:'历史单建档',upload:'创建上传',ready:'校验通过',publish:'发布',rollback:'回退',info:'获取话术',link:'获取链接',copied:'复制话术',sent:'人工标记已发出',received:'人工确认收货',revoke:'撤销',rotate:'换链接和提取码',recode:'重置提取码',extend:'延期',qr:'查看二维码',visit:'访问页面',verified:'提取码通过',start:'请求下载',complete:'服务端完整传输',range:'分段传输',interrupted:'中断或范围无效',expired_upload:'临时上传过期'};
 const write=(d,op,args={})=>api('deliveries/'+d.delivery_id+'/'+op,{revision:d.revision,...args},{'Idempotency-Key':crypto.randomUUID()});
 const title=d=>(d.test?'[测试] ':'')+names[d.shop_id]+' · '+d.order_key+' · '+d.package_key+' · '+tags[d.kind];
 const time=s=>s?fmt(s):'—';
 function toggle(out){
  $('inboxTab').classList.toggle('light',!out);$('deliveryTab').classList.toggle('light',out);
  $('inboxPanel').hidden=out;$('outbox').hidden=!out;
  if(out)list()
 }
 $('deliveryTab').onclick=()=>toggle(true);$('inboxTab').onclick=()=>toggle(false);
 $('refreshDelivery').onclick=()=>list();$('deliveryFilters').onsubmit=e=>{e.preventDefault();list()};
 async function list(){
  const q=new URLSearchParams(new FormData($('deliveryFilters')));
  const r=await api('deliveries?'+q),s=r.storage;
  $('summary').textContent=(r.mode==='test'?'隔离测试模式':'当前筛选 · 正式交付数')+'　主店 '+r.stats.main+'　分店02 '+r.stats.branch02+'　'+(s.available<=s.quota*.2?'空间预警 · ':'')+size(s.used)+' / '+size(s.quota);
  $('storage').replaceChildren();
  for(const [k,name] of Object.entries({inbox:'收件占用及预留',current:'当前版本',history:'历史版本',ready:'待发布',temporary:'临时分片',reserved:'待写入预留',merge:'合并额外占用',free:'磁盘可用',available:'可新增交付',daily_reserved:'今日下载及传输预留'}))$('storage').append(el('p',name+'　'+size(Math.max(0,s[k]))));
  $('storage').append(el('p','已发布和历史文件均保留。各单详情可查看历史版本。'));
  const box=$('deliveries');box.replaceChildren();
  if(!r.items.length)box.append(el('p','没有符合条件的交付记录','empty'));
  for(const d of r.items.reverse()){
   const b=btn('',()=>show(d.delivery_id));b.className='order';
   const head=el('div');head.append(el('strong',title(d)),el('small',(d.version||'等待发布')+' · '+size(d.size_bytes)));
   const dates=el('div');dates.append(el('small','发布 '+time(d.published_at)),el('small','到期 '+time(d.expires_at)));
   const state=el('div');state.append(el('span',tags[d.state],'tag '+(d.state==='active'?'verified':'review')));
   b.append(head,dates,state,el('span','请求 '+d.requests+' 次 · 完整传输 '+d.downloads+' 次'));box.append(b)
  }
 }
 async function show(id){
  const d=await api('deliveries/'+id),box=modal(title(d));
  box.append(el('strong',(d.version||'未发布')+' · '+tags[d.state]),el('p',d.filename),el('small','到期 '+time(d.expires_at)+' 北京时间'));
  const controls=el('div','','controls'),info=el('div');
  box.append(controls,info);
  async function act(op,effect,args={}){
   if(!await Panels.confirm(title(d)+'\n当前版本 '+d.version+'\n'+effect,labels[op],['revoke','rotate','recode','rollback'].includes(op)))return;
   await write(d,op,args);await list();await show(id)
  }
  if(d.state==='active'){
   controls.append(btn('交付话术',async()=>{
    const data=await write(d,'info'),field=el('textarea');
    field.value='你的资料整理好啦，打开下面的链接就能下载。\n'+data.url+'\n提取码 '+data.code+'\n有效期到 '+time(data.expires_at)+'（北京时间），记得及时保存哦。';
    const copy=btn('复制话术',async()=>{await navigator.clipboard.writeText(field.value);copy.textContent='已复制';await write(d,'copied')});
    const only=btn('复制链接',async()=>{await navigator.clipboard.writeText(data.url);only.textContent='已复制链接';await write(d,'link')});
    const qr=el('img','','qr');qr.src='/manage/deliveries/'+id+'/qr';qr.alt='仅含取件链接';
    info.replaceChildren(field,copy,only,qr)
   }),btn('撤销',()=>act('revoke','立即禁止新请求，已下载副本无法收回。')),btn('重置提取码',()=>act('recode','旧码与旧授权失效，链接保留。')))
  }
  if(d.version_id){
   if(d.state!=='revoked')controls.append(btn('延期',async()=>{const days=Number(await Panels.input('延长天数','7',{number:true,help:'已过期的从今天起算。'}));if(days>0)await act('extend','延长 '+days+' 天，已过期链接将恢复。',{days})}));
   controls.append(btn('换链接',()=>act('rotate','旧链接和提取码失效，解除撤销，原到期时间不变。')),btn('标记发出',()=>act('sent','仅追加记录，不发送消息。')),btn('记录收货',()=>act('received','请确认客户已收货。仅追加记录。')))
  }
  box.append(el('h3','版本记录'));
  const map={};
  for(const v of d.versions){
   map[v.version_id]=v.version;
   const line=el('div','','entry');line.append(el('strong',v.version+' · '+(v.version_id===d.version_id?'当前':tags[v.state])),el('p',v.filename+' · '+size(v.size_bytes)),el('small','上传 '+time(v.created_at)+' · 首发 '+time(v.published_at)),el('small','SHA-256 '+v.sha256));
   if(v.state==='published'&&v.version_id!==d.version_id)line.append(btn('回退至此版本',()=>act('rollback','将当前交付切换到 '+v.version+'，保留有效期和撤销状态。',{version_id:v.version_id})));
   box.append(line)
  }
  box.append(el('h3','交付日志'),el('small','传输记录仅表示服务器向下游写出数据，不能证明客户身份、打开文件或收货。'));
  const more=btn('更早记录',async()=>render((await api('deliveries/'+id+'?before='+more.dataset.before)).events));
  box.append(more);
  function render(events){
   for(const e of events)more.before(el('p',time(e.at)+' · '+(map[e.version_id]||'—')+' · '+(labels[e.action]||e.action)+(e.bytes?' · '+size(e.bytes):''),'log'));
   more.hidden=events.length<100;if(events.length)more.dataset.before=events[events.length-1].seq
  }
  render(d.events)
 }
 window.openDelivery=show;
 $('drawer').addEventListener('close',()=>{$('detail').replaceChildren()})
})();
