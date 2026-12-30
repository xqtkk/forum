// The interface language comes from <html lang>; tr picks the text.
const RU=document.documentElement.lang==='ru';
const tr=(en,ru)=>RU?ru:en;
document.querySelectorAll('[data-password-toggle]').forEach(button => {
 button.addEventListener('click', () => {
  const input = document.getElementById(button.dataset.passwordToggle);
  const show = input.type === 'password';
  input.type = show ? 'text' : 'password';
  button.textContent = show ? tr('Hide','Скрыть') : tr('Show','Показать');
  button.setAttribute('aria-label', show ? tr('Hide password','Скрыть пароль') : tr('Show password','Показать пароль'));
  button.setAttribute('aria-pressed', String(show));
 });
});
const error = document.querySelector('.form-error');
if (error) error.focus({preventScroll: true});
document.querySelectorAll('.site-nav a').forEach(link => {
 if (link.pathname === location.pathname) link.setAttribute('aria-current', 'page');
});
const notificationBadge=document.querySelector('[data-notification-count]');
if(notificationBadge){
 const notificationLink=document.querySelector('[data-notification-link]');
 const messageLink=document.querySelector('[data-message-link]');
 // The tab shows the unread total: "(3) Forum" and a dot on the icon.
 let unreadN=0,unreadM=0,baseIcon=null;
 const iconLink=document.querySelector('link[rel=icon]');const baseTitle=document.title.replace(/^\(\d+\+?\)\s*/,'');const iconHref=iconLink?.href;
 const updateTab=()=>{
  const total=unreadN+unreadM;
  document.title=total?`(${total>99?'99+':total}) ${baseTitle}`:baseTitle;
  if(!iconLink||!iconHref)return;
  if(!total){iconLink.href=iconHref;return;}
  const draw=()=>{const c=document.createElement('canvas');c.width=c.height=64;const g=c.getContext('2d');g.drawImage(baseIcon,0,0,64,64);
   g.beginPath();g.arc(46,18,17,0,Math.PI*2);g.fillStyle='#d93a32';g.fill();g.lineWidth=4;g.strokeStyle='#fff';g.stroke();
   g.fillStyle='#fff';g.font='bold 22px system-ui,sans-serif';g.textAlign='center';g.textBaseline='middle';g.fillText(total>9?'9+':String(total),46,19);
   try{iconLink.href=c.toDataURL('image/png');}catch{}};
  if(baseIcon?.complete&&baseIcon.naturalWidth)draw();else{baseIcon=new Image();baseIcon.onload=draw;baseIcon.src=iconHref;}
 };
 const showMessages=count=>{unreadM=count;updateTab();document.querySelectorAll('[data-message-count]').forEach(badge=>{badge.hidden=count===0;badge.textContent=count>99?'99+':String(count);});if(messageLink){messageLink.classList.toggle('has-unread',count>0);messageLink.setAttribute('aria-label',count?tr(`Messages, ${count} unread`,`Сообщения, непрочитанных: ${count}`):tr('Messages','Сообщения'));messageLink.title=count?tr(`${count} unread messages`,`Непрочитанных сообщений: ${count}`):tr('Messages','Сообщения');}};
 const show=count=>{unreadN=count;updateTab();document.querySelectorAll('[data-notification-count]').forEach(badge=>{badge.hidden=count===0;badge.textContent=count>99?'99+':String(count);});if(notificationLink){notificationLink.classList.toggle('has-unread',count>0);notificationLink.setAttribute('aria-label',count?tr(`Notifications, ${count} unread`,`Уведомления, непрочитанных: ${count}`):tr('Notifications','Уведомления'));notificationLink.title=count?tr(`${count} unread`,`Непрочитанных: ${count}`):tr('Notifications','Уведомления');}};
 const refreshNotifications=async()=>{
  if(document.hidden)return;
  try{const response=await fetch('/notifications/count',{headers:{Accept:'application/json'},credentials:'same-origin'});if(!response.ok)return;const data=await response.json();show(Number(data.count)||0);showMessages(Number(data.messages)||0);}catch{}
 };
 // New notifications arrive over a server-sent event stream; polling is the
 // fallback where streams are not available.
 let stream=null,polling=null;
 const startPolling=()=>{if(polling)return;refreshNotifications();polling=window.setInterval(()=>{if(!document.hidden)refreshNotifications();},15000);};
 const openStream=()=>{
  if(!('EventSource' in window)){startPolling();return;}
  stream=new EventSource('/notifications/stream');
  stream.onmessage=event=>{try{const data=JSON.parse(event.data);show(Number(data.count)||0);showMessages(Number(data.messages)||0);document.dispatchEvent(new CustomEvent('forum:counts',{detail:data}));}catch{}};
  stream.addEventListener('signedout',()=>{stream.close();stream=null;});
  stream.onerror=()=>{if(stream&&stream.readyState===EventSource.CLOSED){stream=null;startPolling();}};
 };
 openStream();
 document.addEventListener('visibilitychange',()=>{if(!document.hidden&&!stream)refreshNotifications();});
}
// A form's address. form.action is not used: a field named "action" hides it.
const formURL=form=>new URL(form.getAttribute('action')||'',window.location.href);
document.querySelectorAll('form').forEach(form => {
 if (formURL(form).searchParams.get('action') === 'delete') {
  if (!form.dataset.confirm) form.dataset.confirm = tr('Delete this item? This cannot be undone.','Удалить? Это нельзя отменить.');
 }
});


// Reaction forms retain their server fallback; JS avoids a document navigation.
document.querySelectorAll('[data-reactions] form').forEach(form => {
 const action = formURL(form).searchParams.get('action');
 if (!['like','dislike'].includes(action)) return;
 form.addEventListener('submit', async event => {
  event.preventDefault();
  const group = form.closest('[data-reactions]');
  if (group.dataset.pending) return;
  group.dataset.pending = 'true';
  const buttons = [...group.querySelectorAll('form')].filter(f => ['like','dislike'].includes(formURL(f).searchParams.get('action'))).map(f=>f.querySelector('button'));
  buttons.forEach(button=>button.disabled=true);
  let status = group.querySelector('[data-reaction-status]');
  if (!status) {status=document.createElement('span');status.dataset.reactionStatus='';status.className='reaction-status';status.setAttribute('role','status');group.append(status);}
  status.textContent='';
  try {
   const response = await fetch(formURL(form).href,{method:'POST',body:new URLSearchParams(new FormData(form)),headers:{Accept:'application/json'},credentials:'same-origin'});
   if (!response.ok) throw new Error(response.status===429?tr('Please wait before reacting again.','Подождите немного перед следующей реакцией.'):response.status===401?tr('Your session expired. Sign in again to react.','Сессия истекла. Войдите снова.'):tr('Unable to save reaction. Please retry.','Не удалось сохранить реакцию. Попробуйте ещё раз.'));
   const state = await response.json();
   buttons.forEach(button=>{const kind=formURL(button.form).searchParams.get('action');const count=kind==='like'?state.likes:state.dislikes;const slot=button.querySelector('[data-reaction-count]');if(slot){slot.textContent=count;}else{button.textContent=(kind==='like'?tr('Like (','Нравится ('):tr('Dislike (','Не нравится ('))+count+')';}button.setAttribute('aria-pressed',String(state.reaction===kind));});
  } catch(error) {status.textContent=error.message;}
  finally {delete group.dataset.pending;buttons.forEach(button=>button.disabled=false);}
 });
});
const confirmation = document.createElement('dialog');
confirmation.className='confirmation-dialog';confirmation.setAttribute('aria-labelledby','confirmation-title');
confirmation.innerHTML=`<h2 id="confirmation-title">${tr('Confirm action','Подтвердите действие')}</h2><p data-confirmation-message></p><div class="editor-actions"><button type="button" data-confirmation-cancel>${tr('Cancel','Отмена')}</button><button type="button" class="primary" data-confirmation-accept>${tr('Confirm','Подтвердить')}</button></div>`;
document.body.append(confirmation);
let pendingConfirmation;
confirmation.querySelector('[data-confirmation-cancel]').addEventListener('click',()=>{pendingConfirmation=null;confirmation.close();});
confirmation.addEventListener('cancel',()=>{pendingConfirmation=null;});
confirmation.querySelector('[data-confirmation-accept]').addEventListener('click',()=>{const pending=pendingConfirmation;pendingConfirmation=null;confirmation.close();if(pending){pending.form.dataset.confirmed='yes';pending.form.requestSubmit(pending.submitter);}});
document.querySelectorAll('[data-confirm]').forEach(form=>form.addEventListener('submit',event=>{
 if(form.dataset.confirmed==='yes'){delete form.dataset.confirmed;return;}
 event.preventDefault();pendingConfirmation={form,submitter:event.submitter};confirmation.querySelector('[data-confirmation-message]').textContent=form.dataset.confirm;confirmation.showModal();
}));
document.querySelectorAll('[data-cancel-editor]').forEach(button=>button.addEventListener('click',()=>{const editor=button.closest('details');editor.querySelector('form').reset();editor.open=false;}));
document.querySelectorAll('[data-image-input]').forEach(input=>{
 const form=input.form,preview=form.querySelector('[data-image-preview]'),image=form.querySelector('[data-preview-image]'),name=form.querySelector('[data-preview-name]'),error=form.querySelector('[data-image-error]');
 let objectURL;
 const clear=()=>{if(objectURL)URL.revokeObjectURL(objectURL);objectURL=null;input.value='';image.removeAttribute('src');preview.hidden=true;name.textContent='';error.textContent='';};
 input.addEventListener('change',()=>{
  if(objectURL)URL.revokeObjectURL(objectURL);preview.hidden=true;error.textContent='';
  const files=[...input.files];if(!files.length)return;
  const kept=form.querySelectorAll('input[name="remove_image"]').length-form.querySelectorAll('input[name="remove_image"]:checked').length;
  if(files.length+kept>4){clear();error.textContent=tr(`A post can have at most 4 images${kept?` (it has ${kept} already)`:''}.`,`В посте может быть не больше 4 изображений${kept?` (уже есть ${kept})`:''}.`);return;}
  if(files.some(file=>file.size>20*1024*1024||!['image/jpeg','image/png','image/gif'].includes(file.type))){clear();error.textContent=tr('Choose PNG, JPEG, or GIF images of at most 20 MiB each.','Выберите PNG, JPEG или GIF, каждое не больше 20 МБ.');return;}
  const file=files[0];objectURL=URL.createObjectURL(file);image.src=objectURL;
  const total=files.reduce((sum,f)=>sum+f.size,0);
  name.textContent=files.length===1?file.name+' · '+(file.size/1024).toFixed(0)+' KB':tr(`${files.length} images · ${(total/1024/1024).toFixed(1)} MB (first one shown)`,`Изображений: ${files.length} · ${(total/1024/1024).toFixed(1)} МБ (показано первое)`);preview.hidden=false;
 });
 form.querySelector('[data-clear-image]').addEventListener('click',clear);
 image.addEventListener('error',()=>{clear();error.textContent=tr('This file could not be previewed. Choose a valid image.','Этот файл не открывается. Выберите изображение.');});
});
// Non-JS-style POST redirects, including updates, restore the reader's position.
const scrollKey='forum-scroll:'+location.pathname+location.search;
try {const saved=sessionStorage.getItem(scrollKey);if(location.hash){sessionStorage.removeItem(scrollKey);}else if(saved!==null){sessionStorage.removeItem(scrollKey);requestAnimationFrame(()=>window.scrollTo(0,Number(saved)));}}catch{}
// Keep the profile activity tabs at the reader's current position across navigation.
const profileTabScrollKey='forum-profile-tab-scroll';
if(location.pathname==='/profile'){
 try{const saved=sessionStorage.getItem(profileTabScrollKey);if(saved!==null){sessionStorage.removeItem(profileTabScrollKey);requestAnimationFrame(()=>window.scrollTo(0,Number(saved)));}}catch{}
 document.querySelectorAll('.profile-tabs a').forEach(link=>link.addEventListener('click',()=>{try{sessionStorage.setItem(profileTabScrollKey,String(window.scrollY));}catch{}}));
}
document.querySelectorAll('form').forEach(form=>form.addEventListener('submit',event=>{if(!event.defaultPrevented&&form.method.toLowerCase()==='post'){try{sessionStorage.setItem(scrollKey,String(window.scrollY));}catch{}}}));
document.querySelectorAll('[data-avatar-input]').forEach(input=>input.addEventListener('change',()=>{if(input.files&&input.files.length){const f=input.files[0];if(f.size>5*1024*1024){alert(tr('Avatar must be at most 5 MB','Аватар — не больше 5 МБ'));input.value='';return;}input.form.submit();}}));
document.querySelectorAll('.reply-editor').forEach(d=>d.addEventListener('toggle',()=>{if(d.open){const t=d.querySelector('textarea');t.focus();t.setSelectionRange(t.value.length,t.value.length);}}));
document.querySelectorAll('[data-theme-toggle]').forEach(button=>{
 const sync=()=>{const dark=document.documentElement.getAttribute('data-theme')==='dark';button.setAttribute('aria-label',dark?tr('Switch to light theme','Светлая тема'):tr('Switch to dark theme','Тёмная тема'));button.title=dark?tr('Light theme','Светлая тема'):tr('Dark theme','Тёмная тема');button.setAttribute('aria-pressed',String(dark));};
 sync();
 button.addEventListener('click',()=>{const next=document.documentElement.getAttribute('data-theme')==='dark'?'light':'dark';document.documentElement.setAttribute('data-theme',next);try{localStorage.setItem('forum-theme',next);}catch{}sync();});
});
document.querySelectorAll('form').forEach(form=>{
 const chips=form.querySelector('.category-chips');
 if(!chips)return;
 let note=null;
 form.addEventListener('submit',event=>{
  if(chips.querySelector('input:checked'))return;
  event.preventDefault();
  if(!note){note=document.createElement('p');note.className='field-error';note.setAttribute('role','alert');note.textContent=tr('Choose at least one category.','Выберите хотя бы одну категорию.');chips.after(note);}
  chips.querySelector('input')?.focus();
 });
 chips.addEventListener('change',()=>{if(note&&chips.querySelector('input:checked')){note.remove();note=null;}});
});
// Times come from the server in UTC: show the exact time in the reader's own
// time zone on hover and keep "5 minutes ago" texts fresh.
(function(){
 const times=document.querySelectorAll('time.when[datetime]');
 if(!times.length)return;
 const locale=document.documentElement.lang||undefined;
 const exact=new Intl.DateTimeFormat(locale,{dateStyle:'medium',timeStyle:'short'});
 const day=new Intl.DateTimeFormat(locale,{day:'numeric',month:'long'});
 const full=new Intl.DateTimeFormat(locale,{day:'numeric',month:'long',year:'numeric'});
 const rel=new Intl.RelativeTimeFormat(locale,{numeric:'auto'});
 const ago=(date)=>{const s=Math.max(0,(Date.now()-date)/1000);
  if(s<60)return tr('just now','только что');const m=Math.floor(s/60);if(m<60)return rel.format(-m,'minute');
  const h=Math.floor(m/60);if(h<24)return rel.format(-h,'hour');if(h<48)return rel.format(-1,'day');
  const d=Math.floor(h/24);if(d<30)return rel.format(-d,'day');
  return(date.getFullYear()===new Date().getFullYear()?day:full).format(date);};
 const update=()=>times.forEach(t=>{const date=new Date(t.getAttribute('datetime'));if(isNaN(date))return;t.textContent=ago(date);t.title=exact.format(date);});
 update();setInterval(update,60000);
})();

// Browser storage can be missing or full; drafts are a convenience, so every
// access is guarded.
const store={
 get(key){try{return window.localStorage.getItem('forum-draft:'+key);}catch{return null;}},
 set(key,value){try{if(value)window.localStorage.setItem('forum-draft:'+key,value);else window.localStorage.removeItem('forum-draft:'+key);}catch{}},
};
// Drafts: text typed into a field with data-draft is kept until the form is sent.
document.querySelectorAll('[data-draft]').forEach(field=>{
 const key=field.dataset.draft;
 const saved=store.get(key);
 let hint=null;
 if(saved&&!field.value){
  field.value=saved;
  if(field.tagName==='TEXTAREA'){hint=document.createElement('p');hint.className='field-hint draft-hint';hint.textContent=tr('Restored your unsent draft.','Восстановлен неотправленный черновик.');field.after(hint);}
 }
 let timer=0;
 field.addEventListener('input',()=>{window.clearTimeout(timer);timer=window.setTimeout(()=>store.set(key,field.value.trim()?field.value:''),400);});
 field.form?.addEventListener('submit',()=>store.set(key,''));
});
// Preview: a Write / Preview switch above every field with data-preview. The
// server renders the text exactly as it will appear once published.
document.querySelectorAll('textarea[data-preview]').forEach((field,index)=>{
 const bar=document.createElement('div');bar.className='editor-tabs';bar.setAttribute('role','tablist');
 const pane=document.createElement('div');pane.className='preview-pane';pane.hidden=true;pane.id='preview-'+index;pane.setAttribute('role','tabpanel');pane.setAttribute('aria-live','polite');
 const tab=(label,active)=>{const b=document.createElement('button');b.type='button';b.className='editor-tab';b.textContent=label;b.setAttribute('role','tab');b.setAttribute('aria-selected',String(active));return b;};
 const write=tab(tr('Write','Текст'),true),preview=tab(tr('Preview','Предпросмотр'),false);
 preview.setAttribute('aria-controls',pane.id);
 const help=document.createElement('span');help.className='editor-help';help.textContent=tr('**bold** *italic* `code` ```go … ``` > quote @name','**жирный** *курсив* `код` ```go … ``` > цитата @имя');
 bar.append(write,preview,help);field.before(bar);field.after(pane);
 const select=showPreview=>{write.setAttribute('aria-selected',String(!showPreview));preview.setAttribute('aria-selected',String(showPreview));field.hidden=showPreview;pane.hidden=!showPreview;};
 write.addEventListener('click',()=>{select(false);field.focus();});
 preview.addEventListener('click',async()=>{
  select(true);pane.innerHTML='<p class="muted">Loading preview…</p>';
  try{
   const response=await fetch('/preview',{method:'POST',credentials:'same-origin',headers:{'Content-Type':'application/x-www-form-urlencoded'},body:new URLSearchParams({content:field.value})});
   if(!response.ok)throw new Error(String(response.status));
   pane.innerHTML=await response.text();
  }catch{pane.innerHTML='<p class="form-error">The preview could not be loaded. Your text is safe in the Write tab.</p>';}
 });
 field.form?.addEventListener('submit',()=>select(false));
});
// A select with data-autosubmit sends its form when changed (journal filter).
document.querySelectorAll('select[data-autosubmit]').forEach(select=>select.addEventListener('change',()=>select.form.submit()));
// Copy a link to a comment.
document.addEventListener('click',async event=>{
 const button=event.target.closest('[data-copy-link],[data-copy-text]');
 if(!button)return;
 const url=button.dataset.copyText!==undefined?button.dataset.copyText.trim():new URL(button.dataset.copyLink,window.location.origin).href;
 let done=false;
 try{await navigator.clipboard.writeText(url);done=true;}catch{
  const area=document.createElement('textarea');area.value=url;area.setAttribute('readonly','');area.style.position='fixed';area.style.opacity='0';document.body.append(area);area.select();
  try{done=document.execCommand('copy');}catch{}area.remove();
 }
 const original=button.title;button.classList.toggle('copied',done);button.title=done?tr('Copied','Скопировано'):tr('Press Ctrl+C to copy','Нажмите Ctrl+C, чтобы скопировать');
 if(!done)window.prompt(tr('Copy this','Скопируйте'),url);
 window.setTimeout(()=>{button.classList.remove('copied');button.title=original;},1800);
});
// Character counters under fields with a maximum length.
document.querySelectorAll('textarea[maxlength], input[data-draft][maxlength]').forEach(field=>{
 const max=Number(field.maxLength);if(!max||max<0)return;
 const counter=document.createElement('span');counter.className='char-counter';counter.setAttribute('aria-live','polite');
 const update=()=>{const n=field.value.length;counter.textContent=n?`${n.toLocaleString()} / ${max.toLocaleString()}`:'';counter.classList.toggle('near-limit',n>max*0.9);};
 (field.closest('.form-group')||field.parentElement).append(counter);
 field.addEventListener('input',update);update();
});
document.querySelectorAll('[data-history-back]').forEach(link=>link.addEventListener('click',event=>{if(window.history.length>1){event.preventDefault();window.history.back();}}));

// Direct messages: Enter sends, Shift+Enter adds a line; the newest message is in view.
document.querySelectorAll('textarea[data-submit-on-enter]').forEach(area=>{area.addEventListener('keydown',event=>{if(event.key==='Enter'&&!event.shiftKey&&!event.isComposing){event.preventDefault();if(area.value.trim())area.form.requestSubmit();}});});
const thread=document.querySelector('.message-thread');if(thread){const last=thread.lastElementChild;if(last)last.scrollIntoView({block:'end'});}

// Installable app: the service worker keeps the design files for offline use.
if('serviceWorker' in navigator&&window.isSecureContext){window.addEventListener('load',()=>{navigator.serviceWorker.register('/sw.js').catch(()=>{});});}
document.querySelectorAll('[data-reload]').forEach(link=>link.addEventListener('click',event=>{event.preventDefault();location.reload();}));
// Header menus close when clicking elsewhere or pressing Escape.
document.addEventListener('click',event=>{document.querySelectorAll('details.nav-more[open],details.account-menu[open]').forEach(menu=>{if(!menu.contains(event.target))menu.open=false;});});
document.addEventListener('keydown',event=>{if(event.key==='Escape')document.querySelectorAll('details.nav-more[open],details.account-menu[open]').forEach(menu=>{menu.open=false;});});

// A conversation updates by itself: new messages appear as they arrive, and
// sending does not reload the page. Without this script the form still works.
(function(){
 const thread=document.querySelector('.message-thread[data-thread]');
 if(!thread)return;
 const other=thread.dataset.thread;
 let last=Math.max(0,...[...thread.querySelectorAll('[data-message-id]')].map(li=>Number(li.dataset.messageId)));
 let busy=false;
 const add=messages=>{
  for(const m of messages){
   if(m.id<=last||thread.querySelector(`[data-message-id="${m.id}"]`))continue;
   thread.querySelector('.empty-state')?.remove();
   const li=document.createElement('li');li.className='message-bubble'+(m.mine?' mine':'');li.dataset.messageId=m.id;
   const body=document.createElement('p');body.className='message-body';body.textContent=m.body;
   const meta=document.createElement('span');meta.className='message-meta';const time=document.createElement('time');time.className='when';time.dateTime=m.at;time.textContent=m.when;meta.append(time);
   li.append(body,meta);thread.append(li);last=Math.max(last,m.id);
  }
  thread.lastElementChild?.scrollIntoView({block:'end'});
 };
 const poll=async()=>{
  if(busy||document.hidden)return;busy=true;
  try{const r=await fetch(`/messages?with=${other}&after=${last}`,{headers:{Accept:'application/json'},credentials:'same-origin'});if(r.ok)add((await r.json()).messages);}catch{}
  finally{busy=false;}
 };
 document.addEventListener('forum:counts',poll);
 document.addEventListener('visibilitychange',poll);
 setInterval(poll,20000);
 const form=document.querySelector('form[data-live-message]');
 if(!form)return;
 const status=document.createElement('p');status.className='field-hint message-status';status.setAttribute('role','status');form.after(status);
 form.addEventListener('submit',async event=>{
  event.preventDefault();
  const area=form.querySelector('textarea');if(!area.value.trim())return;
  const button=form.querySelector('button[type=submit]');button.disabled=true;status.textContent='';
  const data=new URLSearchParams(new FormData(form));data.set('after',String(last));
  try{
   const r=await fetch(formURL(form).href,{method:'POST',body:data,headers:{Accept:'application/json'},credentials:'same-origin'});
   const answer=await r.json().catch(()=>({}));
   if(r.ok){area.value='';area.dispatchEvent(new Event('input'));add(answer.messages||[]);}
   else status.textContent=answer.error||tr('The message was not sent. Try again.','Сообщение не отправлено. Попробуйте ещё раз.');
  }catch{status.textContent=tr('No connection. The message was not sent.','Нет связи. Сообщение не отправлено.');}
  finally{button.disabled=false;area.focus();}
 });
})();

// "Publish later": the server needs the author's offset from UTC, and an
// exact time like the scheduled date is shown in the reader's own zone.
document.querySelectorAll('[data-tz-offset]').forEach(field=>{field.value=String(new Date().getTimezoneOffset());});
document.querySelectorAll('time.local-time[datetime]').forEach(t=>{const d=new Date(t.getAttribute('datetime').replace(' ','T')+'Z');if(!isNaN(d))t.textContent=new Intl.DateTimeFormat(document.documentElement.lang||undefined,{dateStyle:'long',timeStyle:'short'}).format(d);});
// Keyboard shortcuts: / search, n new post, g h feed, g m messages,
// g n notifications, ? the list. Ignored while typing.
(function(){
 const typing=t=>t&&(t.isContentEditable||['INPUT','TEXTAREA','SELECT'].includes(t.tagName));
 const keys=[['/',tr('Search','Поиск')],['n',tr('New post','Новый пост')],['g h',tr('Feed','Лента')],['g m',tr('Messages','Сообщения')],['g n',tr('Notifications','Уведомления')],['?',tr('This list','Этот список')],['Esc',tr('Close','Закрыть')]];
 let help=null,pendingG=0;
 const showHelp=()=>{
  if(!help){help=document.createElement('dialog');help.className='confirmation-dialog shortcuts-dialog';help.setAttribute('aria-labelledby','shortcuts-title');
   help.innerHTML=`<h2 id="shortcuts-title">${tr('Keyboard shortcuts','Горячие клавиши')}</h2><dl class="shortcut-list"></dl><div class="editor-actions"><button type="button" class="primary">${tr('Close','Закрыть')}</button></div>`;
   const list=help.querySelector('dl');for(const [k,label] of keys){const dt=document.createElement('dt');k.split(' ').forEach(part=>{const kbd=document.createElement('kbd');kbd.textContent=part;dt.append(kbd,' ');});const dd=document.createElement('dd');dd.textContent=label;list.append(dt,dd);}
   help.querySelector('button').addEventListener('click',()=>help.close());document.body.append(help);}
  if(!help.open)help.showModal();
 };
 const go=url=>{window.location.href=url;};
 document.addEventListener('keydown',event=>{
  if(event.defaultPrevented||event.ctrlKey||event.metaKey||event.altKey||typing(event.target))return;
  const k=event.key;
  if(pendingG&&Date.now()-pendingG<1200){pendingG=0;const target={h:'/',m:'/messages',n:'/notifications'}[k];if(target){event.preventDefault();go(target);}return;}
  if(k==='g'){pendingG=Date.now();return;}
  if(k==='/'){const field=document.querySelector('.feed-search input[name=q], input[name=q]');event.preventDefault();if(field){field.focus();field.select();}else go('/?q=');return;}
  if(k==='n'&&document.querySelector('a[href="/create-post"]')){event.preventDefault();go('/create-post');return;}
  if(k==='?'){event.preventDefault();showHelp();}
 });
})();
// "Back to top" on long pages.
(function(){
 const button=document.createElement('button');button.type='button';button.className='back-to-top';button.hidden=true;
 button.setAttribute('aria-label',tr('Back to top','Наверх'));button.title=tr('Back to top','Наверх');button.textContent='↑';
 button.addEventListener('click',()=>{window.scrollTo({top:0,behavior:matchMedia('(prefers-reduced-motion: reduce)').matches?'auto':'smooth'});document.querySelector('main')?.focus?.();});
 document.body.append(button);
 let ticking=false;
 window.addEventListener('scroll',()=>{if(ticking)return;ticking=true;requestAnimationFrame(()=>{button.hidden=window.scrollY<900;ticking=false;});},{passive:true});
})();
// Stickers: the picker opens under a comment or reply form. With an empty
// text box a tapped sticker is sent at once (as in Telegram); otherwise it is
// attached below the text and sent with it.
(function(){
 const tpl=document.getElementById('sticker-picker');
 if(!tpl)return;
 const close=form=>{const p=form.querySelector('.sticker-picker');if(p)p.hidden=true;form.querySelector('[data-sticker-toggle]')?.setAttribute('aria-expanded','false');};
 const choose=(form,key,src,label)=>{
  const input=form.querySelector('[data-sticker-input]'),preview=form.querySelector('[data-sticker-preview]'),text=form.querySelector('textarea[name=content]');
  input.value=key;
  if(text)text.required=!key;
  if(!key){preview.hidden=true;return;}
  const img=preview.querySelector('img');img.src=src;img.alt=label;preview.hidden=false;
 };
 document.addEventListener('click',event=>{
  const toggle=event.target.closest('[data-sticker-toggle]');
  if(toggle){
   const form=toggle.closest('form');let picker=form.querySelector('.sticker-picker');
   if(!picker){picker=tpl.content.firstElementChild.cloneNode(true);form.querySelector('[data-sticker-preview]').after(picker);picker.hidden=true;}
   picker.hidden=!picker.hidden;toggle.setAttribute('aria-expanded',String(!picker.hidden));
   if(!picker.hidden)picker.querySelector('.sticker-choice')?.focus();
   return;
  }
  const tab=event.target.closest('[data-sticker-tab]');
  if(tab){
   const picker=tab.closest('.sticker-picker');
   picker.querySelectorAll('[data-sticker-tab]').forEach(t=>t.setAttribute('aria-selected',String(t===tab)));
   picker.querySelectorAll('[data-sticker-pack]').forEach(g=>{g.hidden=g.dataset.stickerPack!==tab.dataset.stickerTab;});
   return;
  }
  const pick=event.target.closest('.sticker-choice');
  if(pick){
   const form=pick.closest('form');
   choose(form,pick.dataset.sticker,pick.dataset.src,pick.getAttribute('aria-label'));
   close(form);
   const text=form.querySelector('textarea[name=content]');
   if(text&&!text.value.trim())form.requestSubmit();
   return;
  }
  const clear=event.target.closest('[data-sticker-clear]');
  if(clear){choose(clear.closest('form'),'');}
 });
 document.addEventListener('keydown',event=>{
  if(event.key!=='Escape')return;
  const picker=event.target.closest?.('.sticker-picker');
  if(picker&&!picker.hidden){event.stopPropagation();const form=picker.closest('form');close(form);form.querySelector('[data-sticker-toggle]')?.focus();}
 });
})();
// Code blocks get a copy button.
document.querySelectorAll('pre.code-block').forEach(pre=>{
 const button=document.createElement('button');button.type='button';button.className='code-copy';button.textContent=tr('Copy','Копировать');
 button.addEventListener('click',async()=>{const text=pre.querySelector('code')?.innerText??pre.innerText;try{await navigator.clipboard.writeText(text);button.textContent=tr('Copied','Скопировано');}catch{button.textContent=tr('Select and copy','Выделите и скопируйте');}setTimeout(()=>{button.textContent=tr('Copy','Копировать');},1600);});
 pre.append(button);
});
// Quote: select text in the post or a comment, press "Quote", and it goes
// into the reply box as "> …" lines.
(function(){
 const main=document.getElementById('comment-content');
 if(!main)return;
 const button=document.createElement('button');button.type='button';button.className='quote-button';button.hidden=true;button.textContent=tr('Quote','Цитировать');
 document.body.append(button);
 let picked=null;
 const hide=()=>{button.hidden=true;picked=null;};
 const check=()=>{
  const sel=window.getSelection();
  if(!sel||sel.isCollapsed||!sel.rangeCount){hide();return;}
  const range=sel.getRangeAt(0);
  const node=range.commonAncestorContainer.nodeType===1?range.commonAncestorContainer:range.commonAncestorContainer.parentElement;
  const box=node?.closest('.post-content,.comment-content');
  const text=sel.toString().trim();
  if(!box||!text){hide();return;}
  picked={text,comment:box.closest('.comment-item')};
  const rect=range.getBoundingClientRect();
  button.style.top=`${window.scrollY+rect.top-44}px`;button.style.left=`${Math.max(8,window.scrollX+rect.left+rect.width/2-45)}px`;button.hidden=false;
 };
 document.addEventListener('mouseup',()=>setTimeout(check,0));
 document.addEventListener('keyup',event=>{if(event.shiftKey||event.key==='Shift')check();});
 document.addEventListener('selectionchange',()=>{if(window.getSelection()?.isCollapsed)setTimeout(()=>{if(window.getSelection()?.isCollapsed)hide();},150);});
 button.addEventListener('mousedown',event=>event.preventDefault());
 button.addEventListener('click',()=>{
  if(!picked)return;
  let field=main;
  // A quote from a comment goes into that comment's reply box when there is one.
  const editor=picked.comment?.querySelector('details.reply-editor');
  if(editor){editor.open=true;field=editor.querySelector('textarea')||main;}
  const quoted=picked.text.split(/\r?\n/).map(line=>'> '+line).join('\n')+'\n\n';
  field.value=(field.value&&!field.value.endsWith('\n')?field.value+'\n':field.value)+quoted;
  field.dispatchEvent(new Event('input',{bubbles:true}));
  field.focus();field.setSelectionRange(field.value.length,field.value.length);
  field.scrollIntoView({block:'center',behavior:'smooth'});
  window.getSelection()?.removeAllRanges();hide();
 });
})();
// Passkeys (WebAuthn). The server sends options with base64url strings;
// the browser API wants bytes, and its answer goes back as base64url.
(function(){
 const supported=!!(window.PublicKeyCredential&&navigator.credentials);
 const toBytes=s=>{s=s.replace(/-/g,'+').replace(/_/g,'/');while(s.length%4)s+='=';return Uint8Array.from(atob(s),c=>c.charCodeAt(0));};
 const toText=buf=>btoa(String.fromCharCode(...new Uint8Array(buf))).replace(/\+/g,'-').replace(/\//g,'_').replace(/=+$/,'');
 const post=async(url,body)=>{const response=await fetch(url,{method:'POST',headers:{'Content-Type':'application/json',Accept:'application/json'},credentials:'same-origin',body:JSON.stringify(body||{})});let data={};try{data=await response.json();}catch{}if(!response.ok)throw new Error(data.error||tr('Something went wrong. Try again.','Что-то пошло не так. Попробуйте ещё раз.'));return data;};
 const showError=(box,err)=>{if(!box)return;const cancelled=err&&(err.name==='NotAllowedError'||err.name==='AbortError');box.textContent=cancelled?tr('Cancelled, or the time ran out.','Отменено или время вышло.'):(err&&err.message)||String(err);box.hidden=false;};
 // Sign in.
 const loginBox=document.querySelector('[data-passkey-login-box]');
 if(loginBox&&supported){
  loginBox.hidden=false;
  const button=loginBox.querySelector('[data-passkey-login]'),errorBox=loginBox.querySelector('[data-passkey-error]');
  button.addEventListener('click',async()=>{
   errorBox.hidden=true;button.disabled=true;
   try{
    const {publicKey}=await post('/passkeys/login/begin');
    publicKey.challenge=toBytes(publicKey.challenge);
    const cred=await navigator.credentials.get({publicKey});
    const r=cred.response;
    const done=await post('/passkeys/login/finish',{id:cred.id,clientDataJSON:toText(r.clientDataJSON),authenticatorData:toText(r.authenticatorData),signature:toText(r.signature),userHandle:r.userHandle?toText(r.userHandle):''});
    window.location.href=done.redirect||'/';
   }catch(err){showError(errorBox,err);}finally{button.disabled=false;}
  });
 }
 // Add a passkey in Settings.
 const form=document.querySelector('[data-passkey-register]');
 if(form){
  if(!supported){form.hidden=true;form.parentElement.querySelector('[data-passkey-unsupported]').hidden=false;return;}
  const errorBox=form.querySelector('[data-passkey-error]');
  form.addEventListener('submit',async event=>{
   event.preventDefault();errorBox.hidden=true;
   const submit=form.querySelector('button[type=submit]');submit.disabled=true;
   try{
    const begin=await post('/passkeys/register/begin',{password:form.elements['password'].value});
    const pk=begin.publicKey;
    pk.challenge=toBytes(pk.challenge);pk.user.id=toBytes(pk.user.id);
    pk.excludeCredentials=(pk.excludeCredentials||[]).map(c=>({...c,id:toBytes(c.id)}));
    const cred=await navigator.credentials.create({publicKey:pk});
    const done=await post('/passkeys/register/finish?token='+encodeURIComponent(begin.token),{id:cred.id,clientDataJSON:toText(cred.response.clientDataJSON),attestationObject:toText(cred.response.attestationObject),name:form.elements['name'].value});
    window.location.href=done.redirect;
   }catch(err){if(err&&err.name==='InvalidStateError')err=new Error(tr('This device already has a passkey for your account.','На этом устройстве уже есть passkey для вашего аккаунта.'));showError(errorBox,err);}finally{submit.disabled=false;}
  });
 }
})();
