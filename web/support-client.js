'use strict';
// Keep the browser's dialog focus trap and Escape handling, including in a drawer.
const Panels=(()=>{
 function show(title,description,accept,options={}){
  const {notice,danger,initial,choices,readonly}=options;
  const make=(tag,text='',cls='')=>{const el=document.createElement(tag);el.textContent=text;el.className=cls;return el};
  const panel=make('dialog','','question'),bar=make('div','','questionActions');
  panel.setAttribute('aria-label',title);panel.append(make('h2',title));
  if(description)panel.append(make('p',description));
  let field;
  if(choices){
   field=make('select');
   for(const [id,text] of Object.entries(choices))field.append(new Option(text,id))
  }else if(initial!==undefined){
   field=make(options.multi?'textarea':'input');field.value=initial;field.readOnly=!!readonly;field.autocomplete='off';
   if(options.number){field.type='number';field.min='1';if(options.max)field.max=options.max}
   if(readonly)field.onfocus=()=>field.select()
  }
  if(field){field.setAttribute('aria-label',title);field.required=!readonly;panel.append(field)}
  const back=make('button','取消','outline'),ok=make('button',accept,danger?'filterAction danger':'filterAction');
  if(!notice)bar.append(back);
  bar.append(ok);panel.append(bar);
  (field||(!notice?back:ok)).autofocus=true;
  document.body.append(panel);
  return new Promise(resolve=>{
   let value=null;
   panel.onclose=()=>{panel.remove();resolve(value)};
   back.onclick=()=>panel.close();
   ok.onclick=()=>{
    if(field&&!field.reportValidity())return;
    value=field?field.value:true;
    panel.close()
   };
   panel.showModal()
  })
 }
 return {
  notice:(message,title='提示')=>show(title,message,'知道了',{notice:true}),
  confirm:(message,action='确认',danger=false)=>show('确认'+action,message,action,{danger}),
  input:(title,initial='',opts={})=>show(title,opts.help,opts.accept||'确定',{initial,...opts}),
  choose:(title,choices)=>show(title,'','下一步',{choices})
 }
})();
const Chat=(()=>{
 const uid=()=>Array.from(crypto.getRandomValues(new Uint8Array(16)),b=>b.toString(16).padStart(2,'0')).join('');
 const node=(tag,t='',cls='')=>{const e=document.createElement(tag);e.textContent=t;e.className=cls;return e};
 const button=(text,fn,cls='')=>{const b=node('button',text,cls);b.type='button';b.onclick=async()=>{if(b.disabled)return;b.disabled=true;try{await fn()}catch(e){await Panels.notice(e.message)}finally{b.disabled=false}};return b};
 const send=async(path,body,key=uid(),signal)=>{
  const opts={signal,cache:'no-store'};
  if(body!==undefined)Object.assign(opts,{method:'POST',headers:{'Content-Type':'application/json','X-Inbox':'1','Idempotency-Key':key},body:JSON.stringify(body)});
  const r=await fetch(path,opts);
  let data;try{data=await r.json()}catch{throw Error('连接中断，请重试')}
  if(!r.ok){const e=Error(data.error?.message||'操作失败');e.status=r.status;throw e}
  return data
 };
 const fmt=t=>t?t.slice(0,19).replace('T',' '):'待核';
 const shop=s=>s==='main'?'主店':'分店02';
 function bubble(m,staff,base,read,quote,all){
  const own=staff?['merchant','assistant'].includes(m.sender):m.sender==='customer',box=node('section','',own?'bubble mine':'bubble');
  box.dataset.seq=m.seq;
  const by=({customer:'客户',merchant:'人工客服',assistant:'AI 客服',system:'系统'})[m.sender]||'系统';
  const meta=node('div','','bubbleMeta');
  meta.append(node('strong',own&&!staff?'我':by),node('small',fmt(m.received_at)),node('small','#'+m.seq));box.append(meta);
  if(m.reply_to){const ref=all.find(x=>x.message_id===m.reply_to);box.append(node('blockquote',ref?'#'+ref.seq+' '+ref.text.slice(0,80):'引用历史消息'))}
  if(m.text)box.append(node('p',m.text));
  for(const f of m.files){
   const a=node('a',f.original_name+' · '+Math.ceil(f.size_bytes/1024)+' KB','chatfile');
   a.href=base+f.attachment_id+(staff?'/content':'');a.download=f.original_name;
   if(/\.(png|jpe?g|webp)$/i.test(f.original_name)){
    const b=button('查看图片',()=>{const img=node('img');img.src=a.href;img.alt=f.original_name;img.className='thumb';b.replaceWith(img)});
    box.append(b)
   }
   box.append(a)
  }
  box.append(button('引用',()=>quote(m)));if(own)box.append(node('span',BigInt(read)>=BigInt(m.seq)?'对方已读':'已接收','readState'));
  return box
 }
 async function pull(base,history,signal){
  let end=history.at(-1)?.seq||'0',result,more;
  do{
   result=await send(base+'thread?limit=100&after_seq='+end,undefined,undefined,signal);
   history.push(...result.items);end=result.next_after_seq;more=result.has_more
  }while(more);
  return result
 }
 function displayed(container,mark){
  let last='',timer;
  function check(){
   clearTimeout(timer);
   timer=setTimeout(()=>{
    if(document.hidden||!container.clientHeight||!document.hasFocus()||document.querySelector('dialog[open]'))return;
    const rect=container.getBoundingClientRect();
    const visible=[...container.querySelectorAll('[data-seq]')].filter(el=>{const b=el.getBoundingClientRect();return b.bottom>Math.max(0,rect.top)+4&&b.top<Math.min(innerHeight,rect.bottom)-4});
    const n=visible.at(-1)?.dataset.seq;
    const key=container.dataset.chat+'-'+n;
    if(n&&key!==last){last=key;mark(n).catch(()=>{last=''})}
   },450)
  }
  container.addEventListener('scroll',check);window.addEventListener('focus',check);document.addEventListener('visibilitychange',check);document.addEventListener('close',check,true);
  return check
 }
 return {uid,node,button,send,fmt,shop,bubble,pull,displayed}
})();
