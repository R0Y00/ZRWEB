'use strict';
const Chat=(()=>{
 const uid=()=>Array.from(crypto.getRandomValues(new Uint8Array(16)),b=>b.toString(16).padStart(2,'0')).join('');
 const node=(tag,t='',cls='')=>{const e=document.createElement(tag);e.textContent=t;e.className=cls;return e};
 const button=(text,fn,cls='')=>{const b=node('button',text,cls);b.type='button';b.onclick=async()=>{if(b.disabled)return;b.disabled=true;try{await fn()}catch(e){alert(e.message)}finally{b.disabled=false}};return b};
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
  const own=(m.sender==='merchant')===staff,box=node('section','',own?'bubble mine':'bubble');
  box.dataset.seq=m.seq;
  const by=m.sender==='customer'?'客户':'人工客服';
  box.append(node('small',(own?'我':by)+' · '+fmt(m.received_at)+' · #'+m.seq));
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
  box.append(button('引用',()=>quote(m)));if(own)box.append(node('span',BigInt(read)>=BigInt(m.seq)?'对方已读':'已接收','muted'));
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
    if(document.hidden||!container.clientHeight||!document.hasFocus())return;
    const rect=container.getBoundingClientRect();
    const visible=[...container.querySelectorAll('[data-seq]')].filter(el=>{const b=el.getBoundingClientRect();return b.bottom>Math.max(0,rect.top)+4&&b.top<Math.min(innerHeight,rect.bottom)-4});
    const n=visible.at(-1)?.dataset.seq;
    const key=container.dataset.chat+'-'+n;
    if(n&&key!==last){last=key;mark(n).catch(()=>{last=''})}
   },450)
  }
  container.addEventListener('scroll',check);window.addEventListener('focus',check);document.addEventListener('visibilitychange',check);
  return check
 }
 return {uid,node,button,send,fmt,shop,bubble,pull,displayed}
})();
