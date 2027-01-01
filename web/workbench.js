'use strict';
(()=>{
 const {uid,node,button,send,fmt,shop,bubble,pull,displayed}=Chat, root=$('workbench'),base='/manage/support/';
 root.innerHTML=`<div class="top"><strong id="supportStats">正在加载会话…</strong><button id="deskRefresh" class="outline"><svg class="icon" aria-hidden="true" viewBox="0 0 24 24"><use href="/icons.svg#refresh"/></svg>刷新</button></div>
 <details><summary>客服附件与流量</summary><p id="supportUsage"></p></details>
 <div class="deskTabs"><button data-pane="list">会话列表</button><button data-pane="talk">聊天</button><button data-pane="facts">订单与售后</button></div>
 <div class="panes" data-show="list">
 <section class="paper list"><form id="chatFilter">
 <select name="shop" aria-label="店铺"><option value="">全部店铺</option><option value="main">主店</option><option value="branch02">分店02</option></select>
 <select name="filter" aria-label="筛选"><option value="">全部会话</option><option value="unread">未读</option><option value="queue">待人工</option><option value="pending">待核归属</option><option value="review">新要求待核</option><option value="waiting">等客户</option><option value="aftercare">售后</option><option value="urgent">紧急</option><option value="closed">已关闭</option></select>
 <input name="q" type="search" aria-label="查询会话" placeholder="单号、尾号或回执"><button class="light"><svg class="icon" aria-hidden="true" viewBox="0 0 24 24"><use href="/icons.svg#search"/></svg>查询</button></form><div id="contacts"></div></section>
 <section class="paper talk"><div id="target">请选择一条会话</div><div id="transcript" class="feed"></div>
 <div id="answer" hidden class="composer"><div id="assign"></div><div id="replyRef"></div>
 <textarea id="publicReply" rows="3" maxlength="4000" aria-label="对客回复" placeholder="输入给客户的回复，内部备注请在订单详情中填写"></textarea>
 <div class="top"><button id="copyReply"><svg class="icon" aria-hidden="true" viewBox="0 0 24 24"><use href="/icons.svg#copy"/></svg>复制草稿</button><button id="replySend" class="send">发送给客户</button></div></div></section>
 <section class="paper facts" id="facts">核实客户后再关联订单</section></div>`;
 const panes=root.querySelector('.panes'),feed=$('transcript'),filter=$('chatFilter');
 let current=null,watcher,deskStamp='',serial=0;
 const labels={visitor:'访客',pending:'待核',verified:'已核',frozen:'已冻结',collecting:'整理中',waiting_customer:'等客户',pending_review:'待审核',closed:'已关闭',open:'处理中',not_started:'尚未开工',unknown:'待核',started:'已开工',checking:'核对中',received:'已收到',queued:'排队中',making:'制作中',reviewing:'复核中',fixing:'修改中',packed:'已打包',held:'暂停'};
 const pane=name=>{
  panes.dataset.show=name;
  for(const button of root.querySelectorAll('[data-pane]'))button.setAttribute('aria-pressed',String(button.dataset.pane===name))
 };
 root.querySelectorAll('[data-pane]').forEach(b=>b.onclick=()=>{pane(b.dataset.pane);mark()});
 const mark=displayed(feed,async seq=>{
  const t=current;
  if(!dashboard.order_desk?.length&&t?.data&&t.data.chat.binding!=='frozen'&&BigInt(seq)>BigInt(t.data.merchant_read_seq))await send(t.url+'read',{through_seq:seq})
 });
 function hide(){
  root.hidden=true;watcher?.abort();current?.abort.abort();current=null;
  document.querySelector('.desk').classList.remove('wide');$('supportTab').classList.remove('light')
 }
 for(const id of ['inboxTab','deliveryTab','orderDeskTab'])$(id).addEventListener('click',hide);
 window.openSupportChat=async(id,binding)=>{
  filter.reset();filter.elements.q.value=id;
  $('supportTab').click();await open(id,binding)
 };
 $('supportTab').onclick=()=>{
  if(!root.hidden)return;
  $('inboxPanel').hidden=$('outbox').hidden=true;root.hidden=false;
  $('inboxTab').classList.remove('light');$('deliveryTab').classList.remove('light');$('supportTab').classList.add('light');
  document.querySelector('.desk').classList.add('wide');pane('list');$('answer').hidden=true;
  feed.replaceChildren(node('div','选择一条会话，查看留言并回复','empty'));
  $('facts').replaceChildren(node('h3','订单与售后'),node('p','选择会话后，在这里核实订单、查看版本和整理工单。'));$('target').textContent='会话记录';
  watcher=new AbortController();deskStamp='';watch(watcher.signal)
 };
 async function desk(wait=false,signal=watcher.signal){
  const q=new URLSearchParams(new FormData(filter)),version=serial;
  if(wait&&deskStamp){q.set('since',deskStamp);q.set('wait',23)}
  const d=await send(base+'desk?'+q,undefined,undefined,signal);
  if(version!==serial||signal.aborted||!d.items)return;
  deskStamp=d.cursor;
  $('supportStats').textContent=(d.test?'隔离测试 · ':'')+'待处理 '+d.waiting+' 条'+(d.oldest?'　最早 '+fmt(d.oldest):'');
  $('supportUsage').textContent=Object.entries(d.stats).map(([k,v])=>shop(k)+' · 占用及预留 '+size(v.reserved)+' · 今日 '+size(v.today)+' · 未完成 '+v.incomplete+' · 累计出站 '+size(v.outbound)).join(' ｜ ')+'　总配额 '+size(d.quota);
  const list=$('contacts');list.replaceChildren();
  if(!d.items.length)list.append(node('p','暂无匹配会话','empty'));
  for(const m of d.items){
   const b=button('',()=>open(m.id),'contact'+(m.id===current?.id?' light':''));
   b.dataset.id=m.id;
   const who=node('div','','contactTitle');
   who.append(node('span',shop(m.shop),m.shop==='main'?'store':'store branch'),node('strong',m.key||m.hint||'未绑定'));
   b.append(who,node('small',(m.typed_order&&m.binding==='pending'?'客户填号 · 待核本人':labels[m.binding])+' · '+(m.unit||m.id.slice(-6))+' · '+labels[m.state]),node('small',fmt(m.updated)));
   if(m.unread)b.append(node('span',m.unread+' 未读','tag verified'));
   if(m.pending||m.requested||m.urgent)b.append(node('span',m.urgent?'紧急':m.requested?'申请修改':'待核变化',m.urgent?'tag failed':'tag review'));
   list.append(b)
  }
  if(current)await sync(current)
 }
 async function watch(signal){
  while(!signal.aborted){
   try{if(!document.hidden)await desk(true,signal);else await new Promise(r=>setTimeout(r,3500))}
   catch(e){if(signal.aborted)return;if(e.status===401){location.reload();return}
    $('supportStats').textContent='客服连接中断，正在重连…';await new Promise(r=>setTimeout(r,5000))}
  }
 }
 function refresh(){serial++;deskStamp='';return desk()}
 filter.onsubmit=e=>{e.preventDefault();refresh()};filter.onchange=refresh;$('deskRefresh').onclick=refresh;
 const store=t=>'zr-reply-'+t.id;
 async function open(id,binding){
  current?.abort.abort();
  feed.dataset.chat=id;
  const t=current={id,binding,url:base+'conversations/'+id+'/',msgs:[],abort:new AbortController(),selected:new Set(),pending:JSON.parse(sessionStorage.getItem(store({id}))||'null')};
  for(const el of root.querySelectorAll('.contact'))el.classList.toggle('light',el.dataset.id===id);
  $('publicReply').value=t.pending?.text||'';$('replyRef').replaceChildren();feed.replaceChildren();$('answer').hidden=true;$('facts').replaceChildren();$('target').textContent='正在核对发送对象…';pane('talk');
  await sync(t)
 }
 function quote(t,m){
  t.quote=m?.message_id;$('replyRef').replaceChildren();
  if(m)$('replyRef').append(button('引用 #'+m.seq+' · 取消',()=>quote(t)))
 }
 function title(t){const v=t.data.chat;return shop(v.shop_id)+' · '+(v.order_key||v.legacy_ref||'未绑定')+' · '+(v.unit||'单元待核')+' · 访客 '+t.id.slice(-6)}
 async function sync(t){
  if(t!==current)return;
  if(t.loading){t.again=true;return}
  t.loading=true;
  try{
   const data=await pull(t.url,t.msgs,t.abort.signal);if(t!==current)return;
   if(t.binding!==undefined&&data.chat.binding_revision!==t.binding){current=null;t.abort.abort();feed.replaceChildren();$('answer').hidden=true;$('facts').replaceChildren();$('target').textContent='归属已变化，请重新选择会话';return}
   if(dashboard.order_desk?.length)t.binding=data.chat.binding_revision;
   const bottom=feed.scrollHeight-feed.scrollTop-feed.clientHeight<90;
   t.data=data;const v=data.chat;
   $('target').textContent=title(t);$('answer').hidden=v.binding==='frozen';
   feed.replaceChildren();
   if(!t.msgs.length)feed.append(node('div','这条会话还没有留言','empty'));
   for(const m of t.msgs){
    const b=bubble(m,true,base+'files/',v.customer_read_seq,x=>quote(t,x),t.msgs);
    const select=button(t.selected.has(m.message_id)?'已选':'选作依据',()=>{
     if(t.selected.has(m.message_id))t.selected.delete(m.message_id);else t.selected.add(m.message_id);
     select.textContent=t.selected.has(m.message_id)?'已选':'选作依据';
     select.setAttribute('aria-pressed',String(t.selected.has(m.message_id)));facts(t)
    });select.setAttribute('aria-pressed',String(t.selected.has(m.message_id)));b.append(select);
    if(m.sender==='customer'&&v.context?.start_state==='started'){
     const delta=Date.parse(m.received_at)-Date.parse(v.context.first_started_at);
     b.append(node('small',delta<0?'开工前收到 · 并入首稿，核对影响':delta===0?'与开工同秒 · 待核':'开工后收到 · 待判断范围'))
    }
    feed.append(b)
   }
   if(bottom)feed.scrollTop=feed.scrollHeight;
   assign(t);facts(t);mark()
  }catch(e){if(!t.abort.signal.aborted)throw e}
  finally{t.loading=false;if(t.again){t.again=false;sync(t)}}
 }
 const action=async(t,op,extra={})=>{
  if(t!==current)throw Error('会话已切换');
  const result=await send(t.url+op,{expected_revision:t.data.chat.revision,...extra});
  await sync(t);return result
 };
 function assign(t){
  const d=t.data,box=$('assign');box.replaceChildren();
  if(dashboard.order_desk?.length&&BigInt(d.chat.last_inbound_seq)>BigInt(d.merchant_read_seq)){
   box.append(button('确认已读',async()=>{
    const rect=feed.getBoundingClientRect();
    const shown=[...feed.querySelectorAll('[data-seq]')].filter(e=>{const b=e.getBoundingClientRect();return b.top<rect.bottom&&b.bottom>rect.top});
    const through=t.msgs.filter(m=>m.sender==='customer'&&shown.some(e=>e.dataset.seq===m.seq)).at(-1)?.seq;
    if(!through||t!==current)return Panels.notice('请先滚动到要确认的客户留言。');
    await send(t.url+'read',{through_seq:through});await sync(t)
   },'light'))
  }
  $('replySend').disabled=!d.lease||!!t.busy;$('replySend').textContent=t.pending?'重试原回复':'发送给客户';
  $('publicReply').disabled=!!t.pending;
  if(d.lease)box.append(node('small','你已认领 · 到 '+d.expires.slice(11,19)),button('释放',()=>action(t,'claim',{action:'release',operator_ref:'web_staff',lease_id:d.lease})));
  else if(d.holder)box.append(node('small','已有人工处理'),button('接管',async()=>await Panels.confirm('接管后，原处理人立即失去发送权限。','接管',true)&&action(t,'takeover',{expected_revision:d.chat.revision})));
  else box.append(button('认领并回复',()=>action(t,'claim',{action:'acquire',operator_ref:'web_staff'}),'light'));
  if(t.pending)box.append(button('撤销本机重试',async()=>{if(await Panels.confirm('请先核对是否已经送达。清除重试不会撤回已发送消息。','清除重试')){sessionStorage.removeItem(store(t));t.pending=null;assign(t)}}))
 }
 setInterval(async()=>{
  const t=current;if(!t?.data||document.hidden||root.hidden)return;
  const d=t.data;
  if(d.lease&&Date.parse(d.expires)-Date.now()<55000){
   try{await action(t,'claim',{action:'renew',operator_ref:'web_staff',lease_id:d.lease})}catch{await sync(t)}
  }
  if(t===current&&d.chat.context&&Date.now()-Date.parse(d.chat.context.as_of)>d.fresh_seconds*1000&&d.fresh){d.fresh=false;facts(t)}
  if(t===current&&d.available&&Date.now()>=Date.parse(d.available.expires)){delete d.available;facts(t)}
 },15000);
 $('copyReply').onclick=()=>navigator.clipboard.writeText($('publicReply').value);
 $('replySend').onclick=async()=>{
  const t=current;if(!t?.data?.lease||t.busy)return;
  const d=t.data,v=d.chat,text=$('publicReply').value;
  if(!text.trim())return;
  if(!t.pending&&t.baseRev!==undefined&&t.baseRev!==v.revision){t.baseRev=v.revision;return Panels.notice('起草后会话已更新，请阅读后重新确认。')}
  if(!await Panels.confirm(title(t)+'\n\n'+text,'发送给客户'))return;
  t.pending??={operator_ref:'web_staff',lease_id:d.lease,client_message_id:uid(),expected_revision:v.revision,seen_inbound_seq:v.last_inbound_seq,text,reply_to:t.quote,based_on_context_seq:t.contextSeq};
  sessionStorage.setItem(store(t),JSON.stringify(t.pending));t.busy=true;assign(t);
  try{await send(t.url+'messages',t.pending,t.pending.client_message_id);sessionStorage.removeItem(store(t));t.pending=null;t.baseRev=undefined;t.contextSeq=undefined;
   if(t===current){$('publicReply').value='';quote(t);await sync(t)}
  }catch(e){Panels.notice(e.message+'。先核对送达状态，重试将沿用原请求。');await sync(t)}
  finally{t.busy=false;if(t===current)assign(t)}
 };
 $('publicReply').oninput=()=>{if(current){if(!$('publicReply').value){current.baseRev=undefined;current.contextSeq=undefined}else current.baseRev??=current.data.chat.revision}};
 const sources={customer_statement:'客户说明',merchant_confirmed:'商家确认',display_record:'页面记录',pc_verified:'电脑已验',delivery_center:'交付中心'};
 const operations={start:'发起咨询',redeem:'兑换邀请',verify:'核实归属',invite:'换机邀请',replace:'换绑',restore:'重新绑定',logout:'退出',binding:'绑定变更',takeover:'接管',acquire:'认领',renew:'续期',release:'释放',timeout:'认领到期',queue:'转人工队列',message:'新消息',human_requested:'请求人工',download:'下载附件',supplement:'正式补交',supplement_needs_review:'补交待核',projection:'同步订单状态',note:'内部备注',resolve:'核对完成',review:'标记待核',state:'更改会话状态',create_case:'创建工单',update:'更新清单',submit:'提交审核',request_info:'等待客户补充',resume:'继续整理',freeze:'冻结',close:'关闭工单',closed:'关闭咨询',reopen:'重开工单',snapshot_export:'导出快照',lab:'隔离样例'};
 const classifications={unknown:'待核',consultation:'咨询',original_omission:'原需求遗漏',quality_correction:'质量修正',changed_scope:'客户改口',new_scope:'新增范围',conflict:'资料冲突'};
 const changes={confirm:'待确认',remove:'删除',add:'增加',replace:'替换',keep:'保留',correct:'修正',explain:'解释'};
 const priorities={normal:'普通',urgent:'紧急',promised:'已有承诺'};
 function factRow(label,value){
  const row=node('div','','factRow');
  row.append(node('span',label),node('span',value||'待核',value?'':'unknown'));return row
 }
 function caseSummary(box,k){
  const section=node('section','','caseSummary'),x=k.detail;
  section.append(node('h3','第 '+k.revision+' 版 · '+labels[k.state]),factRow('更新时间',fmt(k.updated_at)));
  if(x){
   section.append(factRow('分类',classifications[x.classification]),factRow('核对底本',x.baseline),
    factRow('紧急程度',[priorities[x.urgency],x.urgency_reason].filter(Boolean).join(' · ')));
   if(x.requested_due)section.append(factRow('期望时间',fmt(x.requested_due)));
   if(x.customer_seen)section.append(factRow('客户所见',x.customer_seen.label));
   for(const [index,change] of x.changes.entries()){
    const part=node('div','','change');
    part.append(node('strong',(index+1)+' · '+changes[change.action]+' · '+change.position));
    if(change.previous)part.append(factRow('原值',change.previous));
    part.append(factRow('本次要求',change.requested),factRow('关联影响',change.impact),factRow('核实依据',change.evidence));
    section.append(part)
   }
   section.append(factRow('保持不变',x.unchanged.join('、')),factRow('交付格式',x.format.join('、')),
    factRow('选中证据',k.selected_message_ids.length+' 条消息 · '+x.attachments.length+' 个附件'));
   for(const conflict of x.conflicts)section.append(node('p','待核冲突 · '+conflict,'warn'))
  }
  if(k.frozen_at)section.append(factRow('锁定时间',fmt(k.frozen_at)));
  if(k.close_reason)section.append(factRow('关闭原因',({explained:'仅解释',duplicate:'重复',withdrawn:'撤回',handed_over:'已交还',other:'其他'})[k.close_reason]));
  const raw=node('details');raw.append(node('summary','查看完整记录与证据编号'),node('pre',JSON.stringify(k,null,2)));
  section.append(raw);box.append(section)
 }
 function facts(t){
  const box=$('facts'),d=t.data,v=d.chat,c=v.context;
  box.replaceChildren();
  const line=(k,x)=>box.append(factRow(k,x)),add=(name,fn,cls='')=>box.append(button(name,fn,cls));
  if(d.typed_order&&v.binding==='pending')box.append(node('p','单号由客户填写，请核对下单渠道或原回执后再绑定。'));
  box.append(node('h3',labels[v.binding]+' · '+(v.order_key||v.legacy_ref||d.hint||'未绑定')));
  if(d.needs_review)box.append(node('p','有未核新要求，锁定的范围保持不变。','warn'));
  if(d.requested)box.append(node('strong','客户已申请修改'));
  if(v.binding==='frozen'){add('换绑到空白会话',()=>invite(t,'restore'))}
  else{
   if(v.binding!=='verified')add('核实归属',()=>verify(t),'emphasis');
   add('换机邀请',()=>invite(t,'invite'));
   add('冻结并撤权',()=>reason(t,'freeze','立即停止本会话客户访问。请输入原因'),'danger');
   add('转人工队列',()=>action(t,'queue'));
   add('标记待核',()=>reason(t,'review','请记录待核事项'));
   add('记录核对结果',()=>reason(t,'resolve','请输入核对依据，不会改变订单状态'));
   add('等待客户',()=>action(t,'state',{state:'waiting_customer'}));
   add('关闭咨询',()=>action(t,'state',{state:'closed'}))
  }
  for(const r of d.receipts)line('第 '+r.batch+' 批',r.id+' · '+fmt(r.at));
  box.append(node('h3','版本核对'),button('重新查取件状态',()=>sync(t)));
  if(d.displayed)line('取件页曾显示',d.display_label+' · '+fmt(d.displayed));
  for(const [key,label] of Object.entries({customer_seen:'客户所见',verified_version:'已验',owner_version:'已交商家',sent_version:'已发客户'})){
   const f=c?.[key];line(label,f&&f.label+' · '+(sources[f.source]||f.source)+' · '+fmt(f.at))
  }
  line('查询时可取',d.available?.label);
  if(d.available&&dashboard.delivery)add('查看对应交付',()=>window.openDelivery(d.available.id));
  line('生产进度',d.fresh?labels[c.progress]: '待更新');line('核实于',fmt(c?.as_of));line('首次开工',c?.start_state==='started'?fmt(c.first_started_at):labels[c?.start_state]);
  const history=c?.history==='complete'?'此前已交还 '+c.recorded_count+' 次':c?.history==='at_least'?'至少 '+c.recorded_count+' 次，总次数待核':'历史次数待核';
  box.append(node('h3','内部售后提醒'),node('p',history+'。咨询不增次。','warn'));
  if(c?.last_handover_at){
   line('上次交还',fmt(c.last_handover_at));line('改动',c.last_change);
   if(c.handover_ref)line('交还别名',c.handover_ref);
   if(Date.now()-Date.parse(c.last_handover_at)<c.repeat_minutes*60000)line('短期再反馈','错漏优先，普通新增可汇总，不强制等待');
   if(c.last_change)add('复制已核改动说明',async()=>{const text=await Panels.input('核对改动说明',c.last_change,{multi:true,accept:'复制',help:'仅保留已核实且可对客的改动，复制不会发送。'});if(text)await navigator.clipboard.writeText(text)})
  }
  if(c&&d.fresh)add('起草版本核对回复',()=>{if(!t.pending){$('publicReply').value='收到，我先核对您手上的版本和本次提到的问题。';t.contextSeq=c.context_seq;t.baseRev=v.revision;pane('talk')}});
  box.append(node('h3','售后工单 · '+d.cases.length));
  if(v.binding!=='frozen')add('整理选中消息（'+t.selected.size+'）',()=>create(t),'emphasis');
  for(const k of d.cases)add(k.title+' · '+labels[k.state]+' · R'+k.revision,()=>ticket(t,k),'caseLink');
  box.append(node('h3','内部备注与记录'));
  add('新增内部备注',()=>reason(t,'note','仅内部可见，绝不会发给客户'));
  for(const e of d.history){
   const item=node('details');
   item.append(node('summary',fmt(e.at)+' · '+(operations[e.op]||e.op)),node('small','操作人 '+e.actor));
   if(e.detail!=null)item.append(node('pre',typeof e.detail==='string'?e.detail:JSON.stringify(e.detail,null,2)));
   box.append(item)
  }
 }
 async function reason(t,op,label){
  const expected_revision=t.data.chat.revision;
  const reason=await Panels.input(op==='freeze'?'冻结并撤权':operations[op],'',{help:label,multi:true,danger:op==='freeze',accept:op==='freeze'?'冻结并撤权':'保存'});
  if(reason)return action(t,op,{reason,expected_revision})
 }
 async function invite(t,op){
  const expected_revision=t.data.chat.revision;
  const reason=await Panels.input('核实客户身份','',{help:op==='restore'?'新会话不继承历史，请写明核实依据。':'原设备立即失效。仅同一客户可恢复全部历史，请记录核实依据。',accept:'生成邀请',multi:true});
  if(!reason)return;
  const x=await action(t,op,{reason,expected_revision});await Panels.input('一次性邀请码',x.invite,{help:'仅经已核渠道发给本人。让客户打开 /help 输入，15 分钟有效。',readonly:true,multi:true,notice:true,accept:'完成'})
 }
 function field(box,label,value='',options){
  const l=node('label',label),e=node(options?'select':'input');
  if(options)for(const [key,text] of Object.entries(options))e.append(new Option(text,key));
  e.value=value||'';l.append(e);box.append(l);return e
 }
 function verify(t){
  const box=modal('核实归属 · '+shop(t.data.shop));
  box.append(node('p','须通过原可信渠道核实本人。相同单号不会合并历史。'));
  const no=field(box,'原始订单号',t.data.hint),legacy=field(box,'老单外部标识（与订单号二选一）'),unit=field(box,'设计单元'),pkg=field(box,'分包',t.data.package||'bundle'),why=field(box,'本人及来源核实依据');
  box.append(button('确认当前范围',async()=>{
   const correct_hint=!!t.data.typed_order&&no.value.trim().toUpperCase()!==t.data.hint;
   if(correct_hint&&!await Panels.confirm('原填 '+t.data.hint+'，改为 '+no.value.trim()+'。请先核对原单和本人。','更正客户填号'))return;
   await action(t,'verify',{correct_hint,order_no:no.value.trim(),legacy_ref:legacy.value,unit:unit.value,package_key:pkg.value,reason:why.value});$('drawer').close()},'primary'))
 }
 async function create(t){
  const selected_message_ids=[...t.selected];if(!selected_message_ids.length)return Panels.notice('请先在聊天中选作依据。');
  const expected_revision=t.data.chat.revision;
  const title=await Panels.input('本轮问题标题','',{help:'已选择 '+selected_message_ids.length+' 条消息作为工单依据。'});if(!title)return;
  const unit=t.data.chat.unit||await Panels.input('设计单元');if(!unit)return;
  const k=await action(t,'cases',{expected_revision,selected_message_ids,title,unit,client_case_id:uid()});t.selected.clear();facts(t);ticket(t,k)
 }
 const lines=x=>x.split('\n').map(y=>y.trim()).filter(Boolean);
 function ticket(t,k){
  const box=modal(k.title+' · '+labels[k.state]+' R'+k.revision);
  const x=k.detail||{},v=t.data.chat;
  const perform=async(action,args={})=>{
   if(t!==current)throw Error('会话已切换');
   const updated=await send(base+'cases/'+k.case_id+'/actions',{expected_revision:k.revision,action,...args});
   await sync(t);ticket(t,updated)
  };
  const control=(name,op,fn=()=>({}))=>box.append(button(name,async()=>{const args=await fn();if(args)return perform(op,args)},'light'));
  box.append(node('p',title(t)+' · '+k.unit));
  if(k.state==='collecting'){
   const classification=field(box,'分类',x.classification||'unknown',classifications);
   const baseline=field(box,'已核底本与文件',x.baseline);
   const urgency=field(box,'紧急程度',x.urgency||'normal',priorities),why=field(box,'紧急原因',x.urgency_reason);
   const due=field(box,'客户期望时间（北京时间）',x.requested_due?.slice(0,16));due.type='datetime-local';
   function area(name,values=[]){const l=node('label',name),a=node('textarea');a.value=values.join('\n');a.rows=2;l.append(a);box.append(l);return a}
   const keeps=area('保持不变项（每行一项）',x.unchanged),conflicts=area('未解决冲突（核实并记录依据后清空）',x.conflicts),format=field(box,'格式（逗号分隔）',x.format?.join(','));
   const selected=new Set([...k.selected_message_ids,...t.selected]),collect=[];
   for(const m of t.msgs.filter(m=>selected.has(m.message_id))){
    const section=node('section','','entry');box.append(section);section.append(node('strong','#'+m.seq+' '+m.text));
    const include=node('input');include.type='checkbox';include.checked=true;section.prepend(include);
    const pending=(x.changes||[]).filter(a=>a.message_id===m.message_id);
    const edits=[];
    function edit(old={}){
     const group=node('div','','source');section.append(group);
     const act=field(group,'动作',old.action||'confirm',changes);
     const pos=field(group,'图名 / 位置',old.position),previous=field(group,'原值',old.previous),requested=field(group,'本次要求',old.requested||m.text.slice(0,160)),impact=field(group,'关联影响（图签、尺寸、索引等）',old.impact),evidence=field(group,'变更 / 冲突核实依据',old.evidence);
     edits.push(()=>({message_id:m.message_id,position:pos.value,action:act.value,previous:previous.value||undefined,requested:requested.value,impact:impact.value,evidence:evidence.value||undefined,attachment_ids:m.files.map(f=>f.attachment_id)}))
    }
    if(pending.length)pending.forEach(edit);else edit();
    section.append(button('再加一处改动',()=>edit()));
    collect.push(()=>include.checked?{m,changes:edits.map(fn=>fn())}:null)
   }
   control('保存清单','update',()=>{
    const rows=collect.map(fn=>fn()).filter(Boolean);
    return {detail:{...x,classification:classification.value,baseline:baseline.value,urgency:urgency.value,urgency_reason:why.value||undefined,requested_due:due.value?due.value+':00+08:00':undefined,unchanged:lines(keeps.value),conflicts:lines(conflicts.value),format:format.value.split(/[,，]/).map(s=>s.trim()).filter(Boolean),selected_message_ids:rows.map(y=>y.m.message_id),changes:rows.flatMap(y=>y.changes),attachments:rows.flatMap(y=>y.m.files.map(f=>f.attachment_id)),package_key:v.package_key,submission_ids:v.submission_ids,customer_seen:x.customer_seen||v.context?.customer_seen}}
   });
   if(k.detail)control('提交已保存清单','submit',async()=>await Panels.confirm('仅提交上次保存的内容，请确认已保存。','提交审核')&&{})
  }else caseSummary(box,k);
  const why=async()=>{const reason=await Panels.input('请记录原因','',{multi:true});return reason&&{reason}};
  if(['collecting','pending_review'].includes(k.state))control('等待客户','request_info',why);
  if(['waiting_customer','pending_review'].includes(k.state))control('恢复整理','resume');
  if(k.state==='pending_review')control('锁定范围','freeze',async()=>await Panels.confirm('已核实全部改动、关联与不变项？锁定不授权开工。','锁定范围')&&{seen_inbound_seq:v.last_inbound_seq});
  if(['closed','frozen'].includes(k.state))control('重开','reopen',why);
  if(k.state!=='closed')control('关闭工单','close',async()=>{
   const close_reason=await Panels.choose('关闭工单的原因',{explained:'仅解释',duplicate:'重复',withdrawn:'撤回',handed_over:'已交还',other:'其他'});
   if(!close_reason)return;
   const reason=await why();if(!reason)return;
   const handover_ref=close_reason==='handed_over'?await Panels.input('本机交还别名'):undefined;
   if(close_reason==='handed_over'&&!handover_ref)return;
   return {close_reason,...reason,handover_ref}
  });
  box.append(button('查看历史版本',async()=>{const n=await Panels.input('查看历史版本',String(k.revision),{help:'版本序号 1 至 '+k.revision,number:true,max:k.revision,accept:'查看'});if(!n)return;
   const m=await send(base+'cases/'+k.case_id+'?revision='+encodeURIComponent(n));caseSummary(box,m);
   if(m.state==='frozen'){
    const url=t.url+'snapshot?case='+m.case_id+'&revision='+m.revision;
    box.append(link('下载封存原件 · SHA-256 '+m.snapshot_sha256,url+'&raw=1',m.case_id+'-r'+m.revision+'.json'),node('pre',JSON.stringify(await send(url),null,2)))
   }
  }))
 }
})();
