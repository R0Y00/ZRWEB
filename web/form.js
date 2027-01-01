'use strict';
const $=id=>document.getElementById(id), form=$('form'), fields=form.elements;
const base=location.pathname+'/', MiB=1048576;
function askShop(){consult({shop_id:cfg.shop_id,orderDraft:fields.order_no.value.trim()})}
function consult(data){sessionStorage.setItem('zr-entry',JSON.stringify({entry:location.pathname.split('/')[2],...data}));location.assign('/help#new')}
let cfg, busy=false, files=[], nonce, pending;
const size=n=>n>=MiB?(n/MiB).toFixed(1)+' MB':Math.ceil(n/1024)+' KB';
function error(msg=''){$('error').textContent=msg}
function token(){return Array.from(crypto.getRandomValues(new Uint8Array(16)),x=>x.toString(16).padStart(2,'0')).join('')}
function call(path,body,task,progress){
 return new Promise((resolve,reject)=>{
 const x=new XMLHttpRequest();
 if(task) task.req=x;
 x.open(body===undefined?'GET':'POST',base+path);
 x.timeout=150000;
 if(progress)x.upload.onprogress=e=>progress(e.loaded);
 x.onload=()=>{
 let d;try{d=JSON.parse(x.responseText)}catch{}
 if(x.status===200&&d)return resolve(d);
 const err=new Error(d?.error?.message||'服务暂时不可用，请重试');
 err.status=x.status;reject(err)
 };
 x.onabort=x.onerror=x.ontimeout=()=>reject(new Error('网络中断，请检查网络后重试'));
 if(body instanceof Blob)x.send(body);else{x.setRequestHeader('Content-Type','application/json');x.send(JSON.stringify(body))}
 })
}
function node(tag,text){const e=document.createElement(tag);e.textContent=text;return e}
function refresh(){
 $('counts').textContent=files.length?files.length+' 个 · '+size(files.reduce((n,it)=>n+it.f.size,0)):'';
 $('send').disabled=busy;
 $('submitLabel').textContent=busy?'正在提交…':pending?'重新获取回执':'提交资料';
 $('send').setAttribute('aria-busy',String(busy));
 for(const e of form.querySelectorAll('input,textarea,#list button'))e.disabled=busy||!!pending;
 $('drop').classList.toggle('disabled',busy||!!pending)
}
function render(it){
 const row=node('div','');row.className='item';it.row=row;
 const text=node('div',''),name=node('strong',it.f.name),state=node('small','等待上传'),bar=node('progress','');
 text.append(name,state,bar);bar.max=it.f.size;bar.value=0;bar.setAttribute('aria-label',it.f.name+' 上传进度');
 it.progress=(n,msg)=>{bar.value=n;state.textContent=size(it.f.size)+' · '+(msg||'上传中 '+Math.min(99,Math.floor(100*n/it.f.size))+'%')};
 const retry=node('button','重试'),remove=node('button','移除');retry.hidden=true;retry.type=remove.type='button';
 retry.onclick=()=>{error();start(it)};it.retry=retry;
 remove.onclick=()=>{
 it.removed=true;it.req?.abort();files=files.filter(x=>x!==it);row.remove();error();refresh();
 if(it.id)call('remove?id='+it.id,{}).catch(()=>{})
 };
 row.append(text,retry,remove);$('list').append(row)
}
let queue=Promise.resolve();
function start(it){
 it.retry.hidden=true;it.done=false;it.row.classList.remove('bad','complete');it.progress(0,'等待上传');
 queue=queue.then(async()=>{
 if(it.removed)return;
 try{
 if(!it.id)it.id=(await call('new',{original_name:it.f.name,size_bytes:it.f.size},it)).file_id;
 let {offset,complete}=await call('offset?id='+it.id,{},it);
 while(!complete&&!it.removed){
 const begin=offset;
 ({offset,complete}=await call('chunk?id='+it.id+'&offset='+begin,it.f.slice(begin,begin+cfg.chunk),it,n=>it.progress(begin+n)))
 }
 it.done=complete;it.progress(offset,'上传完成');it.row.classList.toggle('complete',complete)
 }catch(e){
 if(it.removed)return;
 if(e.status===410)it.id=null;
 it.progress(it.row.querySelector('progress').value,e.message);it.retry.hidden=false;it.row.classList.add('bad')
 }
 })
}
function add(group){
 if(!cfg||busy||pending)return;
 error();
 for(const f of group){const it={f};files.push(it);render(it);
 if(files.length>cfg.count||files.reduce((n,x)=>n+x.f.size,0)>cfg.total*MiB||!f.size||f.size>cfg.file*MiB){
 it.row.classList.add('bad');it.progress(0,'空文件或超过限制，请移除后重新选择')
 }else start(it)}
 refresh()
}
$('pick').onchange=e=>{add(e.target.files);e.target.value=''};
const dropArea=$('drop');
dropArea.ondragover=e=>{e.preventDefault();if(!busy&&!pending)dropArea.classList.add('dragging')};
dropArea.ondragleave=()=>dropArea.classList.remove('dragging');
dropArea.ondrop=e=>{e.preventDefault();dropArea.classList.remove('dragging');add(e.dataTransfer.files)};
fields.requirements.oninput=()=>{$('counter').textContent=fields.requirements.value.length+' / 10000'};
form.onsubmit=async e=>{
 e.preventDefault();if(busy)return;
 if(!fields.requirements.value.trim())return error('请填写本次要求');
 if(!Number(fields.batch.value))return error('批次请填 1 至 9999');
 busy=true;refresh();error();
 try{
 await queue;
 if(files.some(f=>!f.done))return error('有附件尚未上传成功，请重试或移除后再提交。');
 pending=pending||{nonce,order_no:fields.order_no.value,batch:fields.batch.value,requirements:fields.requirements.value,files:files.map(x=>x.id)};
 const d=await call('submit',pending);
 form.hidden=true;$('receipt').hidden=false;$('stage').textContent='提交成功';$('title').textContent='资料已收到';$('guide').textContent='本次资料已完整保存。';
 const ticket=$('ticket');ticket.replaceChildren();
 for(const [k,v] of [['订单编号',d.order_no],['提交批次',d.batch],['北京时间',d.submitted_at.slice(0,19).replace('T',' ')],['附件数量',d.file_count+' 个'],['回执号',d.submission_id]]){
 const line=node('div','');line.append(node('span',k),node('strong',v));ticket.append(line)
 }
 if(+d.batch>=9999)$('more').hidden=true;
 if(cfg.support){
 const next=node('button','继续咨询 / 补充资料');next.className='primary';
 const ref={submission_id:d.submission_id,nonce:pending.nonce};next.onclick=()=>consult(ref);ticket.append(next);$('ask').onclick=next.onclick
 }
 $('more').onclick=()=>{
 $('ask').onclick=askShop;pending=null;nonce=token();files=[];$('list').replaceChildren();fields.batch.value=String(+d.batch+1).padStart(2,'0');
 fields.requirements.value='';fields.requirements.oninput();form.hidden=false;$('receipt').hidden=true;$('stage').textContent='资料收件';$('title').textContent='补充订单资料';$('guide').textContent='只需说明本次新增或修改的内容。';refresh();window.scrollTo(0,0)
 };
 window.scrollTo(0,0)
 }catch(err){
 if([400,403,404,409,410,413,507].includes(err.status))pending=null;
 error(err.message+(pending?'。请留在本页，点击下方按钮核对回执。':''))
 }finally{busy=false;refresh()}
};
call('info').then(d=>{
 cfg=d;nonce=token();$('shop').textContent=d.shop;
 if(d.support){$('ask').hidden=false;$('ask').onclick=askShop}
 $('limits').textContent='最多 '+d.count+' 个，单个 '+d.file+' MB，合计 '+d.total+' MB';
 $('formats').textContent='支持格式：'+d.formats.toUpperCase().split(' ').join('、');
 $('privacy').textContent=d.retention+d.contact;form.hidden=false
}).catch(e=>{$('shop').textContent='连接失败';$('guide').textContent=e.message+'，请刷新页面或联系店铺。'})
