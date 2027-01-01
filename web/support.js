'use strict';
(()=>{
 const {uid,node,button,send,fmt,shop,bubble,pull,displayed}=Chat,$=id=>document.getElementById(id);
 const historyList=[],files=[];let cid,base,view,reply,pending,refreshing=false,posting=false,formalPending;
 const err=msg=>$('alert').textContent=msg||'';
 const draft=()=> 'zr-draft-'+cid;
 const recent=()=>JSON.parse(localStorage.getItem('zr-chats')||'[]');
 function remember(items){localStorage.setItem('zr-chats',JSON.stringify(items.slice(0,25)))}
 function visit(d,tail=''){
  remember([{id:d.conversation_id,shop:d.shop_id,tail},...recent().filter(x=>x.id!==d.conversation_id)]);
  location.replace('/help#'+d.conversation_id);location.reload()
 }
 $('home').onclick=()=>{history.replaceState(null,'','/help');location.reload()};
 $('redeem').onsubmit=async e=>{e.preventDefault();const [conversation_id,invite]=$('invite').value.trim().split('.');
 try{visit(await send('/help/redeem',{conversation_id,invite}))}catch(x){err(x.message)}};
 $('logout').onclick=async()=>{if(!await Panels.confirm('退出后需要商家重新邀请。','退出对话',true))return;
 await send(base+'logout',{});remember(recent().filter(x=>x.id!==cid));sessionStorage.removeItem(draft());sessionStorage.removeItem(draft()+'-formal');history.replaceState(null,'','/help');location.reload()};
 const mark=displayed($('feed'),async n=>{if(view&&BigInt(n)>BigInt(view.customer_read_seq))await send(base+'read',{through_seq:n})});
 function quote(m){
  reply=m;$('quote').replaceChildren();
  if(m)$('quote').append(button('引用 #'+m.seq+' · 取消',()=>quote(null)))
 }
 async function refresh(){
  if(refreshing)return;refreshing=true;
  try{
   const box=$('feed'),bottom=box.scrollHeight-box.scrollTop-box.clientHeight<85;
   view=await pull(base,historyList);
   $('brand').textContent=shop(view.shop)+' · 人工客服'+(view.test?'（测试）':'');
   const number=view.order_no||view.entered_no;
   if(number&&recent().find(v=>v.id===cid)?.tail!==number.slice(-4))remember(recent().map(v=>v.id===cid?{...v,tail:number.slice(-4)}:v));
   $('tip').textContent=(number?'订单 '+number+(view.entered_no?' · 待核实':'')+' · ':'')+(view.display_label?'咨询版本 '+view.display_label+' · ':'')+'收藏本页回访 · 回执与访问设置';
   $('formal').hidden=!view.supplement;
   $('receipts').replaceChildren(...view.receipts.map(r=>node('p','第 '+r.batch+' 批 · '+fmt(r.at)+' · 回执 '+r.id)));
   box.replaceChildren();
   if(!historyList.length){
    const welcome=node('div','','empty');
    welcome.append(node('h2','你好，有什么需要帮忙的？'),node('p','在下方留言，稍后回到这里查看人工回复。'),node('small','聊天附件仅供咨询，补交资料需单独确认。'));box.append(welcome)
   }
   for(const m of historyList)box.append(bubble(m,false,base+'content/',view.merchant_read_seq,quote,historyList));
   if(bottom)box.scrollTop=box.scrollHeight;
   mark()
  }finally{refreshing=false}
 }
 async function watch(){
  let retry=1500;
  while(true){
   if(document.hidden){await new Promise(r=>setTimeout(r,3000));continue}
   try{
    if(!view)await refresh();
    const data=await send(base+'thread?wait=23&since='+view.cursor);
    if($('status').textContent==='网络异常，正在重连')$('status').textContent='已重新连接';
    if(data.cursor!==view.cursor)await refresh();
    retry=1500
   }catch(e){
    if([401,403,404,410].includes(e.status)){$('room').hidden=true;$('home').hidden=true;$('start').hidden=false;$('brand').textContent='人工客服';$('supplement').close();err('当前访问已失效，请重新核实。');return}
    $('status').textContent='网络异常，正在重连';await new Promise(r=>setTimeout(r,retry));retry=Math.min(30000,retry*2)
   }
  }
 }
 function progress(it){
  const row=it.row;row.replaceChildren(node('strong',it.f.name),node('small',it.state));row.classList.toggle('bad',!!it.failed);row.classList.toggle('complete',!!it.ready);
  if(it.failed)row.append(button('重试',()=>upload(it)));
  row.append(button('移除',async()=>{
   if(posting||pending)return;
   it.removed=true;it.controller?.abort();files.splice(files.indexOf(it),1);row.remove();
   if(it.id)await send(base+'cancel/'+it.id,{})
  }))
 }
 async function upload(it){
  if(it.removed)return;
  it.failed=false;it.controller=new AbortController();const signal=it.controller.signal;
  it.state='准备上传';progress(it);
  try{
   if(it.f.size>20971520||!it.f.size)throw Error('空文件或超过 20 MiB');
   const result=await send(base+'attach',{client_id:it.client,original_name:it.f.name,size_bytes:it.f.size},uid(),signal);
   it.id=result.attachment_id;let offset=result.offset;
   while(offset<it.f.size){
    it.state='上传中 '+Math.floor(offset*100/it.f.size)+'%';progress(it);
    const r=await fetch(base+'part/'+it.id+'?offset='+offset,{method:'POST',signal,headers:{'X-Inbox':'1','Idempotency-Key':uid()},body:it.f.slice(offset,offset+2097152)});
    const d=await r.json();if(!r.ok)throw Error(d.error.message);offset=d.offset
   }
   it.state='校验中';progress(it);
   const hash=await crypto.subtle.digest('SHA-256',await it.f.arrayBuffer());
   const sha256=[...new Uint8Array(hash)].map(x=>x.toString(16).padStart(2,'0')).join('');
   await send(base+'finish/'+it.id,{sha256},uid(),signal);
   it.state='已就绪 · '+Math.ceil(it.f.size/1024)+' KB';it.ready=true
  }catch(e){it.failed=true;it.state=e.message}
  if(!it.removed)progress(it)
 }
 let queue=Promise.resolve();
 $('pick').onchange=e=>{
  for(const f of e.target.files){
   if(files.length>=5||files.reduce((s,x)=>s+x.f.size,0)+f.size>50*1048576){err('未加入 '+f.name+'，每条限 5 件、合计 50 MiB');continue}
   const it={f,client:uid(),row:node('div','','chat-upload')};files.push(it);$('files').append(it.row);it.state='排队中';progress(it);queue=queue.then(()=>upload(it))
  }e.target.value=''
 };
 function lock(){
  $('sendText').textContent=posting?'发送中':pending?'重试发送':'发送';$('send').disabled=posting;$('send').setAttribute('aria-busy',String(posting));$('pick').disabled=$('text').disabled=!!pending;
  for(const b of document.querySelectorAll('.quick button'))b.disabled=!!pending
 }
 async function post(extra={}){
  if(posting)return;
  if(!pending){
   const textOnly=files.some(x=>!x.ready);
   if(textOnly&&(!$('text').value.trim()&&!extra.text||!await Panels.confirm('部分附件未就绪。全部附件会留在本页，稍后可单独发送。','只发文字')))return err('附件未就绪，请先重试或移除。');
   const text=$('text').value||extra.text||'';if(!text.trim()&&!files.length)return err('请填写留言');
   const client_message_id=uid();
   pending={...extra,text:extra.text&&$('text').value?extra.text+'\n'+text:text,client_message_id,reply_to:reply?.message_id,attachments:textOnly?[]:files.map(x=>x.id)};
   sessionStorage.setItem(draft(),JSON.stringify(pending))
  }
  posting=true;lock();err();$('status').textContent='发送中';
  try{
   await send(base+'messages',pending,pending.client_message_id);
   if(pending.attachments.length){files.splice(0);$('files').replaceChildren()}
   sessionStorage.removeItem(draft());pending=null;$('text').value='';quote(null);$('status').textContent=files.length?'文字已收，附件未发':'已接收';await refresh()
  }catch(e){
   $('status').textContent=pending?'未确认送达':'重新加载中';err(e.message);
   if([400,410,422].includes(e.status)&&pending){pending=null;sessionStorage.removeItem(draft());files.splice(0);$('files').replaceChildren();err(e.message+'。请重新选择附件后再发送。')}
  }finally{posting=false;lock()}
 }
 $('send').onclick=()=>post();
 $('human').onclick=()=>post({human:true,text:'请转人工处理。'});
 $('urgent').onclick=()=>post({urgent:true,human:true,text:'请人工优先查看，事情紧急。'});
 $('aftercare').onclick=()=>post({aftercare:true,text:'申请售后修改，请核对本轮内容。'});
 $('done').onclick=()=>post({aftercare:true,text:'已补充完，提交本轮修改供核对。'});
 $('cancel').onclick=()=>$('supplement').close();
 $('formal').onclick=async()=>{
  if(formalPending){
   if(await Panels.confirm('上次正式补交尚未确认送达。按原内容重试第 '+formalPending.batch+' 批？','重试补交'))$('submit').click();
   return
  }
  $('order').textContent=shop(view.shop)+' · '+view.order_no;
  $('supplement').dataset.revision=view.binding_revision;
  $('batch').value=view.suggested;$('requirements').value='';$('sources').replaceChildren();
  for(const m of historyList.filter(m=>m.sender==='customer').reverse()){
   for(const f of [null,...m.files]){
    const row=node('div','','source'),label=node('label','#'+m.seq+' '+(f?.original_name||m.text||'附件消息'));
    const box=node('input');box.type='checkbox';label.prepend(box);
    const purpose=node('select');purpose.setAttribute('aria-label','补交用途');for(const x of ['追加','参考','替换'])purpose.append(new Option(x,x));
    const old=node('input');old.placeholder='替换哪份文件';old.hidden=true;purpose.onchange=()=>old.hidden=purpose.value!=='替换';
    row.append(label,purpose,old);row.source=()=>box.checked?{message_id:m.message_id,attachment_id:f?.attachment_id,purpose:purpose.value,replace:old.hidden?'':old.value}:null;
    $('sources').append(row)
   }
  }
  $('supplement').showModal()
 };
 $('submit').onclick=async()=>{
  const sources=[...$('sources').children].map(x=>x.source()).filter(Boolean);
  if(!formalPending){
   if(!sources.length||!$('requirements').value.trim())return Panels.notice('请填写要求，并勾选原消息或附件。');
   const binding_revision=Number($('supplement').dataset.revision);
   if(!await Panels.confirm($('order').textContent+' · 第 '+$('batch').value+' 批\n将提交 '+sources.length+' 项来源，并保留所选文字、原始时间和用途。','正式补交'))return;
   if(!$('supplement').open||binding_revision!==view.binding_revision)return Panels.notice('订单信息已更新，请重新核对。');
   formalPending={client_id:uid(),confirmed:true,binding_revision,batch:$('batch').value,requirements:$('requirements').value,sources};
   sessionStorage.setItem(draft()+'-formal',JSON.stringify(formalPending));
  }
  $('submit').disabled=true;
  try{const d=await send(base+'supplement',formalPending,formalPending.client_id);formalPending=null;$('supplement').close();Panels.notice('第 '+d.batch+' 批 · '+d.file_count+' 件\n回执 '+d.submission_id,'补交已收到');await refresh()}
  catch(e){if(e.status&&e.status<500&&e.status!==429)formalPending=null;Panels.notice(e.message+(formalPending?'，请原样重试':' '))}
  finally{if(!formalPending)sessionStorage.removeItem(draft()+'-formal');else $('supplement').close();$('submit').disabled=false}
 };
 function chooseEntry(data){
  const form=$('orderConsult'),no=$('consultNo'),buttons=[$('withOrder'),$('noOrder')];
  $('start').classList.add('consulting');
  document.querySelector('#start h1').textContent='咨询店铺';
  document.querySelector('#start .hero p').textContent='填单号或继续本机的对话。';
  if(data.shop_id)$('brand').textContent=shop(data.shop_id)+' · 人工客服';
  form.hidden=false;no.value=data.orderDraft||'';
  let busy=false;
  async function begin(number){
   if(busy)return;
   const error=$('entryError');error.textContent='';
   if(number!==null&&(!number||/^0[123]$/.test(number))){
    error.textContent='请填原订单号，01、02、03 是提交批次。';no.focus();return
   }
   busy=true;buttons.forEach(b=>b.disabled=true);no.readOnly=true;
   try{
    // Only a valid device cookie can resume a conversation. A matching
    // suffix is a local lookup shortcut, never sufficient to open a thread.
    if(number&&data.shop_id){
     for(const v of recent().filter(v=>v.shop===data.shop_id&&v.tail===number.slice(-4)&&/^conv_[a-f0-9]{32}$/.test(v.id))){
      let old;
      try{old=await send('/help/'+v.id+'/thread')}catch(e){
       if([401,403,404,410].includes(e.status))continue;
       throw e
      }
      if(old.shop===data.shop_id&&old.state!=='closed'&&(old.order_no||old.entered_no||'').trim().toUpperCase()===number){
       sessionStorage.removeItem('zr-entry');visit({conversation_id:v.id,shop_id:v.shop},v.tail);return
      }
     }
    }
    const d=await send('/help/start',{entry:data.entry,...(number?{order_no:number}:{})});
    sessionStorage.removeItem('zr-entry');visit(d,number?number.slice(-4):'')
   }catch(e){error.textContent=e.message;busy=false;buttons.forEach(b=>b.disabled=false);no.readOnly=false}
  }
  form.onsubmit=e=>{e.preventDefault();begin(no.value.trim().toUpperCase())};
  $('noOrder').onclick=()=>begin(null)
 }
 async function boot(){
  const entry=location.hash==='#new'?JSON.parse(sessionStorage.getItem('zr-entry')||'null'):null;
  for(const v of recent()){
   if(entry?.shop_id&&entry.shop_id!==v.shop)continue;
   $('recent').append(button(shop(v.shop)+(v.tail?' · 订单尾号 '+v.tail:'')+' · 咨询 '+v.id.slice(-6),()=>{sessionStorage.removeItem('zr-entry');location.hash=v.id;location.reload()},'light'))
  }
  cid=location.hash.slice(1);
  if(cid==='new'){
   const data=entry;if(!data)return;
   if(data.entry&&!data.submission_id&&!data.pickup){chooseEntry(data);return}
   const d=await send('/help/start',data);sessionStorage.removeItem('zr-entry');visit(d);return
  }
  if(!/^conv_[a-f0-9]{32}$/.test(cid))return;
  base='/help/'+cid+'/';$('start').hidden=true;$('room').hidden=false;$('home').hidden=false;
  pending=JSON.parse(sessionStorage.getItem(draft())||'null');
  formalPending=JSON.parse(sessionStorage.getItem(draft()+'-formal')||'null');
  if(formalPending)err('有补交待确认，请点击正式补交核对回执。');
  if(pending){$('text').value=pending.text;$('status').textContent='待确认 · '+pending.attachments.length+' 件';lock()}
  await watch()
 }
 window.onunhandledrejection=e=>err(e.reason.message);
 boot()
})();
