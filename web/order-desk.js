'use strict';
(()=>{
 const {node,button,send,shop,fmt,uid}=Chat, root=$('orderDesk'),base='/manage/support/';
 const filters={all:'全部',follow:'待跟进',active:'在办',care:'售后',verify:'交还待核',closed:'历史',unread:'未读'};
 const views={all:'全部动态',talk:'沟通',care:'售后',work:'制作与交还'};
 const titles={received:'已收件',queued:'排队中',making:'制作中',reviewing:'复核中',fixing:'修改中',held:'暂停待核',verified:'已复核',packed:'已验包',owner_returned:'已交还商家',sent_confirmed:'已发客户',aftercare:'售后回合',closed:'已结单','message.created':'新消息','case.changed':'售后工单更新','submission.linked':'客户提交资料',first_started_at:'历史开工记录',last_handover_at:'历史交还记录',collecting:'整理中',pending_review:'待审核',waiting_customer:'等待客户',frozen:'已锁定',visitor:'访客',pending:'待核身份'};
 const people={customer:'客户',merchant:'人工客服',assistant:'AI 客服',system:'系统'};
 const readTime=x=>x?fmt(x):'待同步';
 const div=(c,text)=>node('div',text||'',c),small=t=>node('small',t);
 const query=p=>new URLSearchParams(p).toString();
 root.innerHTML=`<aside class="od-list">
  <div class="od-tools"><div class="od-line"><h2>订单会话</h2><span id="odEnv"></span><button id="odAdd" class="od-primary">＋ 登记订单</button></div>
  <div class="od-line"><input id="odSearch" type="search" placeholder="搜索完整号、尾号或已核旧编号" aria-label="查询订单"><select id="odShop" aria-label="门店"></select></div>
  <div id="odFilters" class="od-chips"></div><button id="odPending"></button></div>
  <div id="odList"></div><div class="od-foot"><button id="odPrev">上一页</button><small id="odPage"></small><button id="odNext">下一页</button><button id="odReload">刷新</button></div>
  <div id="odHealth" role="status"></div></aside>
 <section class="od-talk">
  <div class="od-bar"><div class="od-line"><button class="od-mobile" id="odBack">‹ 列表</button><div class="od-heading"><h2 id="odNo">选择订单</h2><small id="odSub">核实归属后，在这里查看沟通与进度</small></div><button class="od-sideToggle" id="odInfo">订单</button></div>
   <select hidden id="odChat" aria-label="回复会话"></select><div class="od-chips" id="odViews"></div></div>
  <div id="odLog" tabindex="0" aria-label="活动时间线"></div><button id="odNew" hidden>有新动态 · 查看最新</button>
  <div id="odStatus" role="status"></div>
  <div class="od-compose" id="odCompose" hidden><div class="od-line" id="odClaim"></div><div id="odQuote"></div>
   <textarea rows="2" maxlength="4000" id="odText" placeholder="输入给当前会话客户的回复" aria-label="网站回复"></textarea>
   <div class="od-line"><small id="odTarget"></small><button id="odSend" class="od-primary">发送给客户</button></div>
  </div>
 </section>
 <aside class="od-side"><div class="od-line"><h2>订单概况</h2><button class="od-sideToggle" id="odSideBack">返回会话</button></div><div id="odFacts"></div></aside>`;
 const log=$('odLog'),text=$('odText'),list=$('odList'),search=$('odSearch'),store=$('odShop');
 let tab='all',page=0,version=0,selection=null,listAbort,timer,delay,updated='',offline=false;
 const drafts=new Map();
 const pane=key=>root.dataset.pane=key;
 const health=(ok)=>{
  offline=!ok;
  if(ok)updated=new Date().toLocaleTimeString('zh-CN',{hour12:false});
  $('odHealth').textContent=(ok?'已刷新 ':'待同步 · 上次成功 ')+(updated||'暂无');
  $('odHealth').classList.toggle('od-warn',!ok)
 };
 function clear(){
  selection?.controller?.abort();selection=null;
  $('odNo').textContent='选择订单';$('odSub').textContent='仅显示已核实归属的会话';
  $('odChat').hidden=$('odCompose').hidden=$('odNew').hidden=true;
  $('odChat').replaceChildren();$('odQuote').replaceChildren();$('odClaim').replaceChildren();$('odTarget').textContent='';
  text.value='';$('odFacts').replaceChildren(div('od-empty','选中订单后查看版本、售后和原资料'));
  $('odViews').replaceChildren();$('odStatus').textContent='';
  log.replaceChildren(div('od-empty','从列表选择订单，查看客户原话与业务动态'))
 }
 function stopped(){
  clearInterval(timer);clearTimeout(delay);listAbort?.abort();version++;clear();
  root.hidden=true;$('orderDeskTab').classList.remove('light');
  if($('workbench').hidden)document.querySelector('.desk').classList.remove('wide')
 }
 for(const id of ['inboxTab','supportTab','deliveryTab'])$(id).addEventListener('click',stopped);
 window.clearOrderDesk=()=>{stopped();drafts.clear();list.replaceChildren()};
 function problem(e,s){
  if(e.name==='AbortError'||root.hidden||(s&&s!==selection))return;
  if(e.status===401||e.status===403){window.clearOrderDesk();location.reload();return}
  if(e.status===404||e.status===409){
   clear();list.replaceChildren();pane('list');$('odHealth').textContent='归属或权限已变化，请刷新';return
  }
  health(false);$('odStatus').textContent='待同步 · 请检查连接再刷新';$('odSend').disabled=true
 }
 function buttons(box,labels,active,select,counts){
  box.replaceChildren();
  for(const [key,value] of Object.entries(labels)){
   const b=btn(value+(counts?' '+counts[key]:''),()=>select(key));
   b.setAttribute('aria-pressed',String(key===active));box.append(b)
  }
 }
 function filter(k){
  tab=k;page=0;search.placeholder=k==='pending'?'搜索客户填写的单号或尾号':'搜索完整号、尾号或已核旧编号';clear();pane('list');list.replaceChildren();loadList()
 }
 function orderRow(item){
  const pending=tab==='pending',b=btn('',()=>pending?review(item):choose(item));
  b.className='od-order';b.dataset.store=item.shop;b.dataset.number=item.number;
  const avatar=div('od-avatar',pending?'待核':item.number.slice(-4));
  if(item.unread)avatar.append(node('b',String(item.unread)));
  const body=div('od-body'),head=div('od-line');
  head.append(node('strong',pending?item.alias||item.key||item.number||item.hint||'咨询 '+item.id.slice(-6):item.key),small(item.stamp?fmt(item.stamp).slice(5,16):''));
  const match={exact:'同店单号匹配 · 待核本人',multiple:'同店多次首交 · 核对回执',partial:'仅有补充资料 · 核对来源',unknown:'同店未匹配 · 核对单号'}[item.match];
  const summary=pending?(match?match: item.hint?'带来源凭据 · 待核本人':item.status==='verified'?'已核身份 · 正式订单待登记':titles[item.status]||'请核对来源'):item.preview||titles[item.kind]||'暂无业务动态';
  const tags=div('od-tags');
  tags.append(node('span',shop(item.shop)));
  if(!pending){
   tags.append(node('span',titles[item.progress]||'制作待同步','od-stage'));
   if(item.follow)tags.append(node('span','待跟进','od-red'));
   if(item.open||item.requested)tags.append(node('span',item.open?'售后 '+item.open:'申请修改','od-amber'));
   if(item.verify)tags.append(node('span','交还待核','od-amber'))
  }
  body.append(head,div('od-preview',summary),tags);b.append(avatar,body);return b
 }
 function highlight(){
  for(const b of list.children)b.classList.toggle('od-selected',!!selection&&b.dataset.number===selection.number&&b.dataset.store===selection.shop)
 }
 async function loadList(){
  if(root.hidden)return;
  listAbort?.abort();listAbort=new AbortController();const id=++version;
  try{
   const r=await send(base+'order-desk/orders?'+query({page,shop:store.value,q:search.value.trim(),filter:tab}),undefined,undefined,listAbort.signal);
   if(id!==version||root.hidden)return;
   const top=list.scrollTop;
   $('odEnv').textContent=r.test?'隔离测试':'';
   buttons($('odFilters'),filters,tab,filter,r.counts);
   $('odPending').textContent='待核归属  '+r.counts.pending+(tab==='pending'?'  ·  返回正式订单':'  ›');
   $('odPending').classList.toggle('od-current',tab==='pending');
   list.replaceChildren(...r.items.map(orderRow));highlight();list.scrollTop=top;
   if(!r.items.length)list.append(div('od-empty',tab==='pending'?'暂无待核咨询':'暂无匹配订单'));
   $('odPage').textContent='第 '+(page+1)+' 页 · '+r.counts[tab]+' 条';
   $('odPrev').disabled=!page;$('odNext').disabled=!r.more;health(true)
  }catch(e){if(id===version)problem(e)}
 }
 async function register(item){
  const shops=dashboard.order_desk;
  const who=item?.shop||store.value||(shops.length===1?shops[0]:await Panels.choose('选择店铺',Object.fromEntries(shops.map(k=>[k,shop(k)]))));
  if(!who)return;
  const number=item?.number||await Panels.input(shop(who)+' · 完整原始单号','',{help:'保留前导零，分店无需填写前缀。仅登记已核实的正式订单。'});
  if(!number)return;
  const source=await Panels.input('登记依据','',{help:shop(who)+' · '+number+(item?.alias?' · 旧编号 '+item.alias:'')+'。请填写已核实的来源。登记不代表开工或发货。'});
  if(!source)return;
  await send(base+'order-desk/register',{shop:who,number:number.trim().toUpperCase(),source,chat:item?.id,binding:item?.binding});
  store.value=who;search.value=number.trim();filter('all')
 }
 async function review(item){
  if(item.status==='verified'){
   const choice=await Panels.choose('正式订单尚未关联',{open:'查看原会话',register:'已核对正式单据，登记关联'});
   if(!choice)return;
   if(choice==='register')return register(item)
  }
  await window.openSupportChat(item.id,item.binding)
 }
 $('odAdd').onclick=()=>register();
 $('odPending').onclick=()=>{search.value='';filter(tab==='pending'?'all':'pending')};
 $('odPrev').onclick=()=>{if(page){page--;list.scrollTop=0;loadList()}};
 $('odNext').onclick=()=>{page++;list.scrollTop=0;loadList()};
 store.onchange=()=>filter(tab);search.oninput=()=>{clearTimeout(delay);delay=setTimeout(()=>filter(tab),250)};
 $('odBack').onclick=()=>pane('list');$('odInfo').onclick=()=>pane('facts');$('odSideBack').onclick=()=>pane('talk');
 $('orderDeskTab').onclick=()=>{
  if(!root.hidden||!dashboard.order_desk?.length)return;
  $('inboxPanel').hidden=$('outbox').hidden=true;
  for(const id of ['inboxTab','deliveryTab'])$(id).classList.remove('light');
  document.querySelector('.desk').classList.add('wide');$('orderDeskTab').classList.add('light');
  root.hidden=false;store.replaceChildren(new Option('全部店铺',''),...dashboard.order_desk.map(k=>new Option(shop(k),k)));
  search.value='';filter('all');
  timer=setInterval(()=>{if(!document.hidden&&!document.querySelector('dialog[open]'))refresh(true)},15000)
 };
 async function refresh(poll=false){
  const s=selection;await loadList();if(s&&selection===s&&!s.loading&&!s.busy)await loadDetail(s,poll?'poll':'reload')
 }
 $('odReload').onclick=()=>refresh();
 $('odChat').onchange=()=>{const s=selection;choose(s,$('odChat').value,s.view)};
 function choose(item,chat='',view='all'){
  clear();pane('talk');
  const s=selection={shop:item.shop,number:item.number,chat,view,seen:new Set(),serial:0};
  $('odNo').textContent=item.key||item.number;$('odSub').textContent=shop(item.shop)+' · 正在核实归属';
  log.replaceChildren(div('od-empty','正在读取会话…'));highlight();loadDetail(s,'new')
 }
 function guard(s,cid=s.chat){
  const c=s.data.chats.find(t=>t.id===cid);
  return '?'+query({desk:1,shop:s.shop,number:s.number,binding:c.binding})
 }
 function trackSeen(){
  const s=selection;if(!s?.data||!s.chat||document.hidden||!document.hasFocus()||!log.clientHeight||document.querySelector('dialog[open]'))return;
  const rect=log.getBoundingClientRect();
  for(const row of log.querySelectorAll('[data-inbound]')){
   const r=row.getBoundingClientRect();
   if(r.top<Math.min(rect.bottom,innerHeight)-8&&r.bottom>Math.max(rect.top,0)+8)s.seen.add(row.dataset.inbound)
  }
 }
 log.addEventListener('scroll',trackSeen);window.addEventListener('focus',trackSeen);
 function renderRow(s,item){
  const m=item.message;
  if(!m){
   const row=div('od-event');
   const title=item.kind==='case.changed'?'售后 · '+item.title+' · '+(titles[item.state]||item.state):titles[item.kind]||'系统记录';
   row.append(small('系统 · '+(item.recorded?'记录于 ':'')+readTime(item.at)),node('span',[title,item.batch?'第 '+item.batch+' 批':'',item.unit,item.version,item.part].filter(Boolean).join(' · ')));
   return row
  }
  const incoming=m.sender==='customer',row=div('od-message '+(incoming?'od-in':m.sender==='system'?'od-system':'od-out'));
  if(incoming&&s.chat===item.chat)row.dataset.inbound=m.seq;
  row.append(small([people[m.sender]||'系统',item.actor?'席位 '+item.actor:'',!s.chat?'会话 '+item.chat.slice(-6):'',readTime(m.received_at),'#'+m.seq].filter(Boolean).join(' · ')));
  const body=div('od-bubble');
  if(m.reply_to)body.append(node('blockquote',item.quote?'引用 #'+item.quote.seq+'  '+(item.quote.text||'附件'):'引用历史消息'));
  if(m.text)body.append(node('p',m.text));
  for(const f of m.files||[]){
   const a=link(f.original_name+'  ·  '+size(f.size_bytes),base+'files/'+f.attachment_id+'/content'+guard(s,item.chat),f.original_name);
   a.className='od-file';body.append(a)
  }
  row.append(body);
  if(s.chat&&!s.data.readonly&&m.sender!=='system'){
   const q=btn('引用',()=>{if(selection!==s||s.draft.pending)return;s.draft.quote=m;showQuote(s);text.focus()});q.className='od-ref';row.append(q)
  }
  return row
 }
 function showQuote(s){
  const box=$('odQuote');box.replaceChildren();
  if(s.draft.quote)box.append(button('引用 #'+s.draft.quote.seq+' · 取消',()=>{if(!s.draft.pending){s.draft.quote=null;showQuote(s)}}))
 }
 function drawLog(s,items,prepend=false){
  const old=log.scrollHeight,top=log.scrollTop,fragment=document.createDocumentFragment();
  if(s.before){
   const more=button('查看更早动态',()=>loadDetail(s,'older'),'od-more');fragment.append(more)
  }
  for(const item of [...items].reverse())fragment.append(renderRow(s,item));
  if(prepend){log.querySelector('.od-more')?.remove();log.prepend(fragment);log.scrollTop=top+log.scrollHeight-old}
  else{
   log.replaceChildren(fragment);if(!items.length)log.append(div('od-empty','此分类暂无动态'));
   log.scrollTop=log.scrollHeight
  }
  requestAnimationFrame(trackSeen)
 }
 async function loadDetail(s,mode){
  if(selection!==s)return;
  s.controller?.abort();s.controller=new AbortController();s.loading=true;const serial=++s.serial;
  const params={shop:s.shop,number:s.number,chat:s.chat,view:s.view};
  if(s.data?.binding)params.binding=s.data.binding;
  if(mode==='older')params.before=s.before;
  if(mode==='poll'&&s.data)params.since=s.data.tag;
  try{
   const d=await send(base+'order-desk/detail?'+query(params),undefined,undefined,s.controller.signal);
   if(selection!==s||s.serial!==serial)return;
   health(true);$('odStatus').textContent='';
   if(d.idle){controls(s);return}
   if(d.shop!==s.shop||d.number!==s.number||(s.chat&&s.chat!==d.chat))throw Error('会话不匹配');
   if(s.data&&s.data.chats.some(c=>!d.chats.some(next=>next.id===c.id&&next.binding===c.binding))){
    clear();pane('list');loadList();return
   }
   if(mode==='older'){s.before=d.before;drawLog(s,d.items,true);return}
   if(s.data&&mode==='poll'&&(log.scrollHeight-log.clientHeight-log.scrollTop>64||document.activeElement===text||!log.clientHeight)){
    $('odNew').hidden=false;$('odSend').disabled=true;return
   }
   $('odNew').hidden=true;s.data=d;s.chat=d.chat;s.before=d.before;
   const key=JSON.stringify([s.shop,s.number,s.chat,d.binding,d.unit]);
   if(!drafts.has(key))drafts.set(key,{text:''});
   s.draft=drafts.get(key);
   $('odNo').textContent=d.key;$('odSub').textContent=shop(s.shop)+' · '+(d.unit||d.chats.length+' 条会话')+(d.chat?' · '+d.chat.slice(-6):'');
   const target=$('odChat');target.hidden=d.chats.length<2;
   target.replaceChildren(new Option('合看全部会话 · 请选择单一回复对象',''),...d.chats.map(c=>new Option((c.unit||'整单')+' · '+c.id.slice(-6)+(c.unread?' · '+c.unread+' 未读':''),c.id)));
   target.value=d.chat;
   buttons($('odViews'),views,s.view,v=>{s.view=v;loadDetail(s,'new')});
   if(text.value!==s.draft.text)text.value=s.draft.text;
   drawLog(s,d.items);facts(s);controls(s)
  }catch(e){if(s.serial===serial)problem(e,s)}
  finally{if(s.serial===serial)s.loading=false}
 }
 $('odNew').onclick=()=>loadDetail(selection,'reload');
 function facts(s){
  const d=s.data,state=d.state,box=$('odFacts');box.replaceChildren();
  const line=(k,v)=>{const row=div('od-pair');row.append(node('span',k),node('strong',v||'待同步'));box.append(row)};
  const group=t=>box.append(node('h3',t));
  const note=t=>box.append(div('od-note',t));
  line('店铺',shop(s.shop));line('完整单号',s.number);
  if(d.delivery_review)note('旧交付已变更或暂不可核验。历史交还与发客记录均待核对。');
  if(d.urgent||d.needs_review||d.requested||d.cases.some(c=>c.changed))note('有新要求或补充资料待核，原锁定范围保持不变。');
  if(d.chats.some(c=>c.alias))line('已核旧编号',d.chats.map(c=>c.alias).filter(Boolean).join('、'));
  group('制作与交还');
  const stages=state.stages||[];
  if(stages.length){
   const selector=node('select');selector.setAttribute('aria-label','单元、版本与改件');
   stages.forEach((v,i)=>selector.add(new Option([v.current?'当前':'历史',v.unit_id,v.version_id||'未立版',v.part_id||'整套'].join(' · '),String(i))));
   const idx=stages.findIndex(v=>JSON.stringify([v.unit_id,v.version_id,v.part_id])===s.stage);
   const preferred=stages.findIndex(v=>v.current&&v.unit_id===d.unit);
   selector.selectedIndex=idx>=0?idx:preferred>=0?preferred:Math.max(0,stages.findIndex(v=>v.current));
   selector.onchange=()=>{const v=stages[selector.selectedIndex];s.stage=JSON.stringify([v.unit_id,v.version_id,v.part_id]);facts(s)};
   box.append(selector);
   const v=stages[selector.selectedIndex];
   if(stages.some(x=>x.current&&x.held))note('有单元处于暂停状态，请核对冲突。');
   line('制作',v.closed?'已结单':titles[v.progress]||'待同步');
   for(const [key,label,status] of [['verified','复核','已复核'],['packed','验包','已验包'],['owner_returned','交还商家','已交给我'],['sent_confirmed','发给客户','已发客户']]){
    line(label,d.delivery_review&&v[key]?'交付变更 · 待核':v[key]?status+' · '+fmt(v[key]).slice(5,16):key==='sent_confirmed'?'发客待确认':'待核')
   }
   line('最近交还',readTime(state.last_return));line('生产同步',readTime(state.last_sync))
  }else note('制作、复核、验包、交还和发客记录待同步。');
  group('沟通与售后');
  line('站内会话',d.chats.length+' 条');line('在办工单',d.cases.length+' 件');
  line('已同步售后回合',state.revision?state.rounds+' 次':'待同步');
  for(const c of d.cases)box.append(button(c.title+' · '+(titles[c.state]||c.state)+(c.changed?' · 新材料待核':''),()=>window.openSupportChat(c.chat,d.chats.find(t=>t.id===c.chat).binding),'od-case'));
  if(d.context){
   const c=d.context;group('原会话记录 · '+(d.fresh?'已同步':'待更新'));
   line('记录时间',readTime(c.as_of));line('历史交还',c.history==='unknown'?'次数待核':(c.history==='at_least'?'至少 ':'')+c.recorded_count+' 次');
   if(c.last_handover_at)line('上次交还',fmt(c.last_handover_at));
   for(const [k,label] of Object.entries({customer_seen:'客户所述',verified_version:'复核记录',owner_version:'交还记录',sent_version:'发客记录'}))if(c[k])line(label,c[k].label);
   if(c.last_handover_at&&Date.now()-Date.parse(c.last_handover_at)<c.repeat_minutes*60000)note('短期内再次反馈，优先核对质量问题。')
  }
  group('相关操作');
  if(!dashboard.staff_only)box.append(button('查看原收件资料',()=>details(d.key),'outline'));
  if(d.chat)box.append(button('处理售后与归属',()=>window.openSupportChat(d.chat,d.binding),'outline'));
  if(!d.chat)note(d.chats.length?'请选择一条会话再回复。':'暂无已核会话。请在客服工作台核实客户身份。')
 }
 function controls(s){
  const d=s.data,v=s.draft,box=$('odClaim');
  $('odCompose').hidden=!d.chat||d.readonly;
  if(!d.chat||d.readonly)return;
  box.replaceChildren();
  if(d.lease)box.append(small('已认领至 '+d.expires.slice(11,19)),button('续期',()=>act(s,'claim',{action:'renew',operator_ref:'web_staff',lease_id:d.lease})),button('释放',()=>act(s,'claim',{action:'release',operator_ref:'web_staff',lease_id:d.lease})));
  else if(d.holder)box.append(button('人工接管',async()=>{if(await Panels.confirm('原处理人会失去发送权限。','接管',true))await act(s,'takeover',{})},'light'));
  else box.append(button('认领会话',()=>act(s,'claim',{action:'acquire',operator_ref:'web_staff'}),'light'));
  if(BigInt(d.read)<BigInt(d.inbound)){
   box.append(button('确认已读',async()=>{
    trackSeen();
    const through=[...s.seen].filter(x=>BigInt(x)>BigInt(d.read)).sort((a,b)=>Number(BigInt(b)-BigInt(a)))[0];
    if(!through)return Panels.notice('请先查看客户留言，再确认已读。');
    if(await Panels.confirm('只推进本会话截至客户消息 #'+through+' 的已读位置。','确认已读'))await act(s,'read',{through_seq:through})
   },'od-amber'))
  }
  if(v.pending)box.append(button('放弃重试',async()=>{if(await Panels.confirm('请先核对是否已送达。放弃重试不会撤回已发送的消息。','放弃重试')&&s===selection){delete v.pending;controls(s)}}));
  $('odTarget').textContent=shop(d.shop)+' · '+d.chat.slice(-6)+(d.lease?'':' · 认领后可发送');
  $('odSend').disabled=s.busy||offline||(!v.pending&&(!d.lease||BigInt(d.read)<BigInt(d.inbound)));
  $('odSend').textContent=v.pending?'重试原回复':'发送给客户';
  text.disabled=!!v.pending;showQuote(s)
 }
 async function act(s,op,args){
  if(s!==selection||s.busy)return;
  const d=s.data;s.busy=true;
  try{
   await send(base+'conversations/'+s.chat+'/'+op+guard(s),op==='read'?args:{...args,expected_revision:d.revision});
  }finally{
   s.busy=false;if(s===selection){await loadDetail(s,'reload');loadList()}
  }
 }
 text.oninput=()=>{const s=selection;if(s?.draft){s.draft.text=text.value;if(!text.value)s.draft.inbound=null;else s.draft.inbound??=s.data.inbound}};
 $('odSend').onclick=async()=>{
  const s=selection;if(!s?.data||s.busy||s.loading)return;
  const d=s.data,v=s.draft;if(!v.text.trim())return;
  if(!v.pending&&v.inbound&&v.inbound!==d.inbound){v.inbound=d.inbound;return Panels.notice('起草后收到新留言，请核对内容再发送。')}
  if(!await Panels.confirm(shop(s.shop)+' · '+d.key+' · '+d.unit+' · 会话 '+s.chat.slice(-6)+'\n\n'+v.text,'发送给客户')||s!==selection||d!==s.data||s.busy)return;
  v.pending??={operator_ref:'web_staff',lease_id:d.lease,expected_revision:d.revision,seen_inbound_seq:d.inbound,client_message_id:uid(),text:v.text,reply_to:v.quote?.message_id};
  s.busy=true;controls(s);
  try{
   await send(base+'conversations/'+s.chat+'/messages'+guard(s),v.pending,v.pending.client_message_id);
   v.text='';v.quote=null;v.inbound=null;delete v.pending
  }catch(e){
   if(e.status===401||e.status===403||e.status===404)return problem(e,s);
   if(e.status===409)delete v.pending;
   if(s===selection)await Panels.notice(e.message+'。请核对已送达消息后再操作。')
  }finally{s.busy=false;if(s===selection){await loadDetail(s,'reload');loadList()}}
 }
})();
