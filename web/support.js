'use strict';
(()=>{
 const {uid,node,button,send,fmt,shop,bubble,pull,displayed}=Chat,$=id=>document.getElementById(id);
 const historyList=[],files=[];let cid,base,view,reply,pending,refreshing=false,posting=false,formalPending;
 const err=msg=>$('alert').textContent=msg||'';
 const draft=()=> 'zr-draft-'+cid;
 const recent=()=>JSON.parse(localStorage.getItem('zr-chats')||'[]');
 function remember(items){localStorage.setItem('zr-chats',JSON.stringify(items.slice(0,25)))}
 function visit(d){
  remember([{id:d.conversation_id,shop:d.shop_id},...recent().filter(x=>x.id!==d.conversation_id)]);
  location.replace('/help#'+d.conversation_id);location.reload()
 }
 $('home').onclick=()=>{history.replaceState(null,'','/help');location.reload()};
 $('redeem').onsubmit=async e=>{e.preventDefault();const [conversation_id,invite]=$('invite').value.trim().split('.');
 try{visit(await send('/help/redeem',{conversation_id,invite}))}catch(x){err(x.message)}};
 $('logout').onclick=async()=>{if(!confirm('退出后需要商家重新邀请，确定退出？'))return;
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
   $('tip').textContent=(view.display_label?'咨询版本 '+view.display_label+' · ':'')+'人工处理，请收藏本页回访 · 查看回执与退出';
   $('formal').hidden=!view.supplement;
   $('receipts').replaceChildren(...view.receipts.map(r=>node('p','第 '+r.batch+' 批 · '+fmt(r.at)+' · 回执 '+r.id)));
   box.replaceChildren();
   if(!historyList.length)box.append(node('p','你好，有什么需要帮忙的？留言后可在这里查看回复。','empty'));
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
    if([401,403,404,410].includes(e.status)){$('room').hidden=true;$('start').hidden=false;err('当前访问已失效，请重新核实。');return}
    $('status').textContent='网络异常，正在重连';await new Promise(r=>setTimeout(r,retry));retry=Math.min(30000,retry*2)
   }
  }
 }
 function progress(it){
  const row=it.row;row.replaceChildren(node('strong',it.f.name),node('small',it.state));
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
  $('send').textContent=pending?'重试发送':'发送';$('pick').disabled=$('text').disabled=!!pending;
  for(const b of document.querySelectorAll('.quick button'))b.disabled=!!pending
 }
 async function post(extra={}){
  if(posting)return;
  if(!pending){
   const textOnly=files.some(x=>!x.ready);
   if(textOnly&&(!$('text').value.trim()&&!extra.text||!confirm('部分附件未就绪。只发文字并保留全部附件稍后再发？')))return err('附件未就绪，请先重试或移除。');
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
 $('formal').onclick=()=>{
  if(formalPending){
   if(confirm('上次正式补交尚未确认送达。按原内容重试第 '+formalPending.batch+' 批？'))$('submit').click();
   return
  }
  $('order').textContent=shop(view.shop)+' · '+view.order_no;
  $('batch').value=view.suggested;$('requirements').value='';$('sources').replaceChildren();
  for(const m of historyList.filter(m=>m.sender==='customer').reverse()){
   for(const f of [null,...m.files]){
    const row=node('div','','source'),label=node('label','#'+m.seq+' '+(f?.original_name||m.text||'附件消息'));
    const box=node('input');box.type='checkbox';label.prepend(box);
    const purpose=node('select');for(const x of ['追加','参考','替换'])purpose.append(new Option(x,x));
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
   if(!sources.length||!$('requirements').value.trim())return alert('请填写要求，并勾选原消息或附件。');
   if(!confirm('确认将 '+sources.length+' 项来源、原消息所选文字、原始时间和用途转为第 '+$('batch').value+' 批正式资料？'))return;
   formalPending={client_id:uid(),confirmed:true,binding_revision:view.binding_revision,batch:$('batch').value,requirements:$('requirements').value,sources};
   sessionStorage.setItem(draft()+'-formal',JSON.stringify(formalPending));
  }
  $('submit').disabled=true;
  try{const d=await send(base+'supplement',formalPending,formalPending.client_id);formalPending=null;$('supplement').close();alert('补交已收到 · 第 '+d.batch+' 批 · '+d.file_count+' 件\n回执 '+d.submission_id);await refresh()}
  catch(e){if(e.status&&e.status<500&&e.status!==429)formalPending=null;alert(e.message+(formalPending?'，请原样重试':' '))}
  finally{if(!formalPending)sessionStorage.removeItem(draft()+'-formal');else $('supplement').close();$('submit').disabled=false}
 };
 async function boot(){
  for(const v of recent())$('recent').append(button(shop(v.shop)+' · 咨询 '+v.id.slice(-6),()=>{location.hash=v.id;location.reload()},'light'));
  cid=location.hash.slice(1);
  if(cid==='new'){
   const data=JSON.parse(sessionStorage.getItem('zr-entry')||'null');if(!data)return;
   const d=await send('/help/start',data);sessionStorage.removeItem('zr-entry');visit(d);return
  }
  if(!/^conv_[a-f0-9]{32}$/.test(cid))return;
  base='/help/'+cid+'/';$('start').hidden=true;$('room').hidden=false;
  pending=JSON.parse(sessionStorage.getItem(draft())||'null');
  formalPending=JSON.parse(sessionStorage.getItem(draft()+'-formal')||'null');
  if(formalPending)err('有补交待确认，请点击正式补交核对回执。');
  if(pending){$('text').value=pending.text;$('status').textContent='待确认 · '+pending.attachments.length+' 件';lock()}
  await watch()
 }
 window.onunhandledrejection=e=>err(e.reason.message);
 boot()
})();
