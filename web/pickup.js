'use strict';
const $=id=>document.getElementById(id);
let seen='';
if(document.body.hasAttribute('data-support')){
 const b=document.createElement('button');b.className='light';b.textContent='咨询店铺 / 申请售后';
 b.onclick=()=>{sessionStorage.setItem('zr-entry',JSON.stringify({pickup:location.pathname.split('/')[2],file:seen}));location.assign('/help#new')};
 $('message').after(b)
}
$('unlock').onsubmit=async e=>{
 e.preventDefault();
 const form=e.target, button=form.querySelector('button');
 if(button.disabled)return;
 button.disabled=true;$('message').textContent='';
 try{
 const r=await fetch(location.pathname+'/verify',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({code:form.elements.code.value})});
 const d=await r.json();if(!r.ok)throw Error(d.error.message);
 seen=d.file;form.reset();form.hidden=true;$('package').hidden=false;
 $('title').textContent=(d.test?'测试 · ':'')+(d.kind==='final'?'定稿资料':'水印预览');
 $('desc').textContent=d.shop+' · 订单 '+d.order;
 for(const [name,value] of [['文件',d.filename],['版本',d.version],['大小',d.size_bytes<1048576?Math.ceil(d.size_bytes/1024)+' KB':(d.size_bytes/1048576).toFixed(2)+' MB'],['更新于',d.updated.slice(0,19).replace('T',' ')],['有效期至',d.expires.slice(0,19).replace('T',' ')+' 北京时间']]){
 const row=document.createElement('div'),label=document.createElement('span'),b=document.createElement('strong');label.textContent=name;b.textContent=value;row.append(label,b);$('ticket').append(row)
 }
 $('download').href=location.pathname+'/'+d.file;$('download').download=d.filename
 }catch(ex){$('message').textContent=ex.message||'无法连接，请重试'}finally{button.disabled=false}
};
