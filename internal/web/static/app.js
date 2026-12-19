
'use strict'

const $ = id => document.getElementById(id)
const panel=document.querySelector('.panel-title')
const media=window.matchMedia('(max-width:820px)')
function mobilePanel(){
  if(media.matches){
    panel.setAttribute('role','button')
    panel.setAttribute('aria-expanded',panel.parentElement.classList.contains('visible'))
    panel.tabIndex=0
  }else{
    for(const attr of ['role','aria-expanded','tabindex'])panel.removeAttribute(attr)
  }
}
panel.onclick=()=>{
  if(!media.matches)return
  panel.parentElement.classList.toggle('visible')
  mobilePanel()
}
panel.onkeydown=e=>{
  if([' ','Enter'].includes(e.key)){e.preventDefault();panel.click()}
}
media.addEventListener('change',mobilePanel)
mobilePanel()
const html = value => String(value).replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;').replaceAll('"','&quot;')
const money = new Intl.NumberFormat('en-US',{style:'currency',currency:'USD',maximumFractionDigits:0})
const exact = new Intl.NumberFormat('en-US',{style:'currency',currency:'USD'})
const usd = cents => money.format(cents/100)
const full = cents => exact.format(cents/100)
const glyphs = {
  moon:'M20 14A9 9 0 0 1 10 3a9 9 0 1 0 10 11Z',
  sun:'M17 12a5 5 0 1 1-10 0 5 5 0 1 1 10 0M12 1v2m0 18v2M1 12h2m18 0h2M4 4l2 2m12 12 2 2M4 20l2-2M18 6l2-2',
  plus:'M5 12h14M12 5v14',
  more:'M5 12h.4m6.5 0h.4m6.5 0h.4',
  sliders:'M3 5h4m4 0h10M9 3v4M3 12h11m4 0h3M16 10v4M3 19h4m4 0h10M9 17v4',
  down:'m6 9 6 6 6-6', check:'m4 12 5 5L20 6',
  close:'M6 6l12 12M18 6 6 18', home:'M3 11l9-8 9 8M5 10v11h14V10M10 21v-7h4v7',
  trend:'M3 18 10 11l4 4 7-9m-6 0h6v6',
  flag:'M5 21V4c5-4 9 4 15 0v10c-6 4-10-4-15 0',
  palm:'M11 21c5-6 1-12 1-12m0 0c-4-2-6 4-9 2 1-4 5-6 9-2Zm0 0c3-4 8-2 9 2-4-1-5 2-9-2ZM12 9c-4-2-4-5-8-6 6-2 9 1 8 6Zm0 0c2-6 4-7 8-6-4 2-3 4-8 6ZM4 21h16',
  wallet:'M21 8H6a3 3 0 0 1-3-3v13a2 2 0 0 0 2 2h16ZM3 5q0-2 3-2h12v5M21 12h-6v4h6',
  debt:'M3 5h18v14H3ZM3 10h18M6 15h4',
  gear:'M20 12a8 8 0 1 1-16 0 8 8 0 1 1 16 0ZM12 7v5l4 2',
  target:'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0ZM16 12a4 4 0 1 1-8 0 4 4 0 1 1 8 0Z'
}
function icon(name){
  return `<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" stroke-width="${name==='more'?3.5:1.8}" aria-hidden="true"><path d="${glyphs[name]}"/></svg>`
}
document.querySelectorAll('[data-icon]').forEach(el=>el.innerHTML=icon(el.dataset.icon))

let plan, prefs, result, view='wealth', changed=0, saved=0, timer, busy=false, saving, previewID=0
const assets = {equity:'Equities',cash:'Cash',property:'Real estate',crypto:'Cryptocurrency',bonds:'Bonds',retirement:'Retirement',inheritance:'Inheritance',pension:'Social Security / pension'}
const returns = {cash:300,equity:800,property:400,crypto:1000,bonds:450,retirement:700,inheritance:600,pension:0}
const liabilities = {loan:'Loan',mortgage:'Mortgage',expense:'Large expense',transfer:'Wealth transfer'}
const states = 'AL AK AZ AR CA CO CT DE DC FL GA HI ID IL IN IA KS KY LA ME MD MA MI MN MS MO MT NE NV NH NJ NM NY NC ND OH OK OR PA RI SC SD TN TX UT VT VA WA WV WI WY'.split(' ')
// Track expanded sections across edits and plan changes.
const sectionOpen = new Set(['Household','Accumulation'])
const expanded = new Set()
function section(name, symbol, content, badge=''){
  return `<details class="group" data-group="${name}" ${sectionOpen.has(name)?'open':''}><summary>${icon(symbol)}${name}<span>${badge}</span>${icon('down')}</summary><div class="fields">${content}</div></details>`
}
function ownerOf(path){
  let keys=path.split('.'), key=keys.pop()
  return [keys.reduce((obj,k)=>obj[k],plan),key]
}
// Every year or age editor shares one list, even for plans with many accounts.
let yearFieldID=0
function yearField(label,value,attr){
  const id='year-input-'+(++yearFieldID)
  return `<div class="year"><label for="${id}">${label}</label>
    <span class="control"><input id="${id}" ${attr} value="${html(value)}" inputmode="numeric" autocomplete="off"
      role="combobox" aria-autocomplete="list" aria-expanded="false" aria-controls="years" aria-describedby="${id}-error">
      <button type="button" tabindex="-1" aria-label="Show choices" data-choices>${icon('down')}</button></span>
    <span class="danger" id="${id}-error" hidden></span></div>`
}
function personField(person,key){
  const i=plan.People.indexOf(person)
  return $('inputs').querySelector(`[data-path="People.${i}.${key}"]`)
}
function ageValue(input){
  const text=input.value.trim(), age=Number(text)
  return /^\d+$/.test(text)&&age>=18&&age<=120?age:null
}
function yearLimits(input){
  const {path,kind}=input.dataset
  if(kind==='worked')return [0,80]
  if(kind==='claim')return [62,70]
  const [obj,key]=ownerOf(path)
  const primary=plan.People[0]
  switch(key){
    case 'Year': return [1900,9999]
    case 'Age': return [18,obj===primary?plan.LifeAge-1:120]
    case 'LifeAge': return [primary.Age+1,120]
    case 'FIAge': return [18,(ageValue(personField(obj,'RetirementAge'))??120)-1]
    case 'RetirementAge': return [plan.FIEnabled?(ageValue(personField(obj,'FIAge'))??18)+1:18,120]
    case 'Duration': return [1,150]
    case 'Start': return kind==='age'?[primary.Age,primary.Age+9999-plan.Year]:[plan.Year,9999]
  }
}
function validYear(input){
  const [min,max]=yearLimits(input)
  const value=input.value.trim()
  const valid=/^\d+$/.test(value)&&Number(value)>=min&&Number(value)<=max
  const hint=$(input.id+'-error')
  hint.hidden=valid
  hint.textContent=valid?'':min>max?'FI age must be earlier than retirement age.':
    `Enter a whole number from ${min} to ${max} for ${input.labels[0].textContent.toLowerCase()}.`
  input.setCustomValidity(hint.textContent)
  if(valid)input.removeAttribute('aria-invalid')
  else input.setAttribute('aria-invalid','true')
  return valid
}

const years=$('years')
let editor,active,anchor
function closeYears(){
  if(!editor)return
  editor.setAttribute('aria-expanded','false')
  editor.removeAttribute('aria-activedescendant')
  editor=null
  active=null
  years.hidden=true
  years.replaceChildren()
}
function highlightYear(index){
  active?.removeAttribute('aria-selected')
  active=years.children[Math.max(0,Math.min(index,years.childElementCount-1))]
  active.setAttribute('aria-selected','true')
  editor.setAttribute('aria-activedescendant',active.id)
  active.scrollIntoView({block:'nearest'})
}
function openYears(input,filter=false){
  closeYears()
  const [min,max]=yearLimits(input)
  const value=input.value.trim()
  const options=[]
  for(let n=min;n<=max;n++){
    if(!filter||String(n).startsWith(value))options.push(n)
  }
  if(!options.length)return
  editor=input
  editor.setAttribute('aria-expanded','true')
  years.innerHTML=options.map(n=>`<div role="option" id="year-${n}">${n}</div>`).join('')
  const box=input.parentElement.getBoundingClientRect()
  anchor=box
  const above=innerHeight-box.bottom<200&&box.top>innerHeight-box.bottom
  Object.assign(years.style,{left:box.left+'px',width:box.width+'px',
    top:above?'auto':box.bottom+3+'px',bottom:above?innerHeight-box.top+3+'px':'auto'})
  years.hidden=false
  highlightYear(options.indexOf(Number(value)))
  active.scrollIntoView({block:'center'})
}
function chooseYear(option){
  const input=editor
  input.value=option.textContent
  closeYears()
  input.dispatchEvent(new Event('input',{bubbles:true}))
}
years.onmousedown=e=>e.preventDefault()
years.onclick=e=>{
  if(e.target.role==='option')chooseYear(e.target)
}
$('inputs').addEventListener('keydown',e=>{
  const input=e.target
  if(input.role!=='combobox')return
  if(e.key==='Escape'||e.key==='Tab'){closeYears();return}
  if(e.key==='Enter'&&editor){
    e.preventDefault()
    chooseYear(active)
    return
  }
  if(!editor&&!['ArrowUp','ArrowDown'].includes(e.key))return
  const steps={ArrowDown:1,ArrowUp:-1,PageDown:5,PageUp:-5,Home:-Infinity,End:Infinity}
  if(!Object.hasOwn(steps,e.key))return
  e.preventDefault()
  if(!editor)return openYears(input)
  const index=Array.prototype.indexOf.call(years.children,active)
  highlightYear(index+steps[e.key])
})
document.addEventListener('pointerdown',e=>{
  if(editor&&!years.contains(e.target)&&!editor.parentElement.contains(e.target))closeYears()
})
document.addEventListener('scroll',e=>{
  if(!editor||e.target===years)return
  // A queued scroll from focusing an invalid field can arrive after opening.
  const box=editor.parentElement.getBoundingClientRect()
  if(box.top!==anchor.top||box.left!==anchor.left)closeYears()
},true)
window.addEventListener('resize',closeYears)

function field(path,label,kind='int',options){
  const [obj,k]=ownerOf(path)
  const money=kind==='usd', rate=kind==='rate'
  const attr=`data-path="${path}" data-kind="${kind}"`
  if(kind==='toggle')return `<label class="toggle">${label}<input type="checkbox" ${attr} ${obj[k]?'checked':''}></label>`
  if(kind==='select')return `<label>${label}<select ${attr}>${Object.entries(options).map(([id,text])=>`<option value="${id}" ${obj[k]===id?'selected':''}>${text}</option>`).join('')}</select></label>`
  const v=kind==='age'?obj[k]-plan.Year+plan.People[0].Age:rate||money?obj[k]/100:obj[k]
  if(kind==='int'||kind==='age')return yearField(label,v,attr)
  return `<label>${label}<span class="control">${money?'<b>$</b>':''}<input ${attr} ${kind==='text'?'maxlength="100"':'inputmode="decimal"'} value="${html(money?v.toLocaleString('en-US',{maximumFractionDigits:2}):v)}">${rate?'<b>%</b>':''}</span></label>`
}
const pair=(a,b)=>`<div class="pair">${a}${b}</div>`
const hint=t=>`<small>${t}</small>`
// Key by object identity so removal never shifts expansion to another account.
const editingAssets=new WeakSet()
// Preserve in-progress benefit estimates when another change rebuilds the form.
const estimators=new WeakMap()
const pendingEstimates=new Set()
function assetSummary(item){
  const pension=item.Type==='pension'
  const amount=usd(item.Amount)+(pension?'/yr':'')
  const timing=item.Start===plan.Year?'':String(item.Start)
  const rate=pension?'':`${item.Return/100}%`
  const detail=[timing,rate].filter(Boolean).join(' · ')
  return `<span class="asset-name">${html(item.Name.trim()||'Unnamed asset')}</span>
    <span class="asset-type">${assets[item.Type]}</span>${detail?`<span class="asset-info">${html(detail)}</span>`:''}<strong>${amount}</strong>${icon('down')}`
}
function toggleAsset(button,open){
  const item=plan.Assets[button.dataset.asset]
  editingAssets[open?'add':'delete'](item)
  button.setAttribute('aria-expanded',String(open))
  button.nextElementSibling.hidden=!open
}
function showAsset(index){
  const button=$('inputs').querySelector(`[data-asset="${index}"]`)
  if(!button)return
  button.closest('.group').open=true
  toggleAsset(button,true)
}
function items(key){
  const asset=key==='Assets', label=asset?'asset':'liability'
  const contents=plan[key].map((item,i)=>{
    const path=key+'.'+i+'.'
    const f=(k,...args)=>field(path+k,...args)
    const loan=['loan','mortgage'].includes(item.Type)
    const pension=item.Type==='pension'
    const editor=`<article>
      <div class="row"><strong>${asset?'Asset':'Liability'} ${i+1}</strong><button class="icon" data-remove="${key}" data-index="${i}" aria-label="Remove ${label} ${i+1}">${icon('close')}</button></div>
      ${f('Type','Type','select',asset?assets:liabilities)}${f('Name','Name','text')}
      ${pair(f('Start','Start year'),f('Start','At age','age'))}
      ${asset?pair(f('Amount',pension?'Annual income':'Amount','usd'),pension?'':f('Return','Annual return','rate')):pair(f('Amount',loan?'Principal':'Annual amount','usd'),f('Rate',loan?'Interest':'Annual growth','rate'))+f('Duration','Duration in years')+hint(`Through ${item.Start+item.Duration-1}, inclusive`)}
      ${pension?`<details><summary>Estimate Social Security</summary>
       <label>Average annual earnings ($)<input type="number" required value="0" min="0" step="0.01"></label>
       ${pair(yearField('Years worked',35,'data-kind="worked"'),yearField('Claim age',67,'data-kind="claim"'))}
       <button data-estimate="${i}">Use estimate</button>
       ${hint('Approximate annual benefit in today’s dollars. Check the start year after applying.')}</details>`:''}
      ${item.Type==='inheritance'?hint('Inflation-adjusted from today’s dollars at the start year.'):''}
    </article>`
    if(!asset)return editor
    const open=editingAssets.has(item)
    return `<div class="asset-row">
      <button class="asset-summary" data-asset="${i}" aria-controls="asset-${i}" aria-expanded="${open}">${assetSummary(item)}</button>
      <div id="asset-${i}" ${open?'':'hidden'}>${editor}</div>
    </div>`
  }).join('')
  return contents+`<button class="add" data-add="${key}">${icon('plus')}Add ${label}</button>`
}
function renderInputs(){
  closeYears()
  // A type change can rebuild the section before its toggle event fires.
  $('inputs').querySelectorAll('.group').forEach(group=>{
    const name=group.dataset.group
    sectionOpen[group.open?'add':'delete'](name)
  })
  const top=document.querySelector("aside").scrollTop
  const joint=plan.People.length===2
  const people=fn=>plan.People.map((_,i)=>(joint?`<strong>${i?'Partner':'You'}</strong>`:'')+fn((k,...args)=>field('People.'+i+'.'+k,...args))).join('')
  const current=field('People.0.Age',joint?'Your age':'Current age')
  const year=field('Year','Start year')
  $('inputs').innerHTML=
    section('Household','home',`<label class="toggle">Joint planning<input type="checkbox" data-joint ${joint?'checked':''}></label>`+
      (joint?pair(current,field('People.1.Age','Partner age')):pair(current,field('LifeAge','Life expectancy')))+
      (joint?pair(year,field('LifeAge','Life expectancy')):pair(year,field('Inflation','Inflation','rate')))+
      (joint?field('Inflation','Inflation','rate'):'')+
      field('Gross','Use gross income','toggle')+
      (plan.Gross?field('State','US state','select',{'':'Default (5%)',...Object.fromEntries(states.map(s=>[s,s]))})+hint(`Estimated federal, state and payroll taxes · ${joint?'Married filing jointly':'Single'}`):hint('Enter income after taxes.'))) +
    section('Accumulation','trend',people(f=>pair(f('Income','Annual income','usd'),f('Growth','Income growth','rate')))+field('Spending','Annual spending','usd'))+
    section('Financial independence','flag',field('FIEnabled','Include FI phase','toggle')+
      (plan.FIEnabled?people(f=>pair(f('FIAge','FI age'),f('FIIncome','Annual income','usd')))+field('FISpending','Annual spending','usd'):hint('Go straight to retirement. FI readiness is still calculated.')),plan.FIEnabled?'On':'Off')+
    section('Retirement','palm',people(f=>pair(f('RetirementAge','Retire at age'),f('RetirementIncome','Annual income','usd')))+field('RetirementSpending','Annual spending','usd')+hint('Enter income and spending in today’s dollars.'))+
    section('Assets','wallet',hint('Enter the value at the start year. Add purchases and loans separately.')+items('Assets'),plan.Assets.length)+
    section('Liabilities','debt',items('Liabilities'),plan.Liabilities.length)+
    section('Assumptions','gear',field('WithdrawalRate','Safe withdrawal rate','rate')+field('DebtRate','Shortfall interest','rate')+hint('Shortfalls draw from cash first, then other assets including real estate, then retirement accounts. Any uncovered amount becomes debt.'))
  $('inputs').querySelectorAll('[data-estimate]').forEach(button=>{
    const item=plan.Assets[button.dataset.estimate]
    const previous=estimators.get(item)
    if(previous)button.parentElement.replaceWith(previous)
    else estimators.set(item,button.parentElement)
    estimators.get(item).querySelector('button[data-estimate]').dataset.estimate=button.dataset.estimate
  })
  $('inputs').querySelectorAll('.year input').forEach(validYear)
  document.querySelector('aside').scrollTop=top
}

let session, leaving=false
function leave(){
  if(leaving)return
  leaving=true
  $('secret').textContent=''
  clearTimeout(timer)
  document.documentElement.hidden=true
  location.replace('/')
}
function showAccount(){
  if(!session.View)return
  $('identity').textContent=session.Label
  $('account').hidden=false
  const refreshKeys=session.APIKeys?setupKeys():null
  const refreshApps=session.MCP?setupApps():null
  const channel=new BroadcastChannel('finplan-session')
  $('logout').onclick=async()=>{
    if(changed!==saved&&!confirm('Sign out and discard unsaved edits?'))return
    try{
      await api('logout','POST')
      channel.postMessage('')
      leave()
    }catch(e){error(e)}
  }
  channel.onmessage=e=>{if(e.data!==session.View)leave()}
  channel.postMessage(session.View)
  let expiry=setTimeout(leave,session.RemainingMS), check=0
  // A suspended tab may have missed both expiry and an account change.
  document.addEventListener('visibilitychange',async()=>{
    const request=++check
    document.documentElement.hidden=true
    if(document.hidden||leaving)return
    try{
      const current=await api('session')
      if(request!==check||leaving)return
      if(current.View!==session.View||!current.RemainingMS)return leave()
      clearTimeout(expiry)
      expiry=setTimeout(leave,current.RemainingMS)
      document.documentElement.hidden=false
      refreshKeys?.()
      refreshApps?.()
    }catch{leave()}
  })
  // Never restore an old account's DOM from the back/forward cache.
  window.addEventListener('pagehide',()=>{document.documentElement.hidden=true})
  window.addEventListener('pageshow',e=>{if(e.persisted)leave()})
}
const pageSize=100
function instant(parent,label,value,missing='Unavailable'){
  const line=document.createElement('small')
  line.textContent=label+' '
  if(value){
    const time=document.createElement('time')
    time.dateTime=value
    time.textContent=new Date(value).toLocaleString(undefined,{dateStyle:'medium',timeStyle:'long'})+' ('+value+')'
    line.append(time)
  }else line.append(missing)
  parent.append(line)
}
function setupApps(){
  const dialog=$('apps'), content=$('app-content'), list=$('app-list')
  const status=$('app-status'), warning=$('app-error'), more=$('more-app-activity')
  let activity=false, cursor=null, generation=0
  const current=request=>request===generation&&dialog.open&&!leaving
  function connectionRow({ID,Client,Grants,CreatedAt,ExpiresAt,LastUsedAt}){
    const row=document.createElement('li')
    row.className='row'
    const info=document.createElement('div')
    const name=document.createElement('strong'), id=document.createElement('small')
    name.textContent=Client
    id.textContent='Connection '+ID
    const access=document.createElement('small')
    const read=Grants.includes('plans:read'), run=Grants.includes('projections:run')
    access.textContent=read&&run?'Read plans, run projections and estimate benefits, including scenario comparisons':
      read?'Read plans':run?'Estimate benefits':'Permissions unavailable'
    info.append(name,id,access)
    instant(info,'Approved',CreatedAt)
    instant(info,'Expires',ExpiresAt)
    instant(info,'Last recorded use',LastUsedAt,'None')
    const disconnect=document.createElement('button')
    disconnect.textContent='Disconnect'
    disconnect.className='danger'
    disconnect.onclick=()=>{
      if(confirm(`Disconnect ${Client} (${ID})? The app will need your approval to reconnect.`))load({disconnectID:ID})
    }
    row.append(info,disconnect)
    return row
  }
  function activityRow({ID,Tool,At,Outcome}){
    const row=document.createElement('li')
    const title=document.createElement('strong'), id=document.createElement('small')
    const outcome={success:'Success',denied:'Denied',failed:'Failed'}
    title.textContent=(Tool||'Unknown tool')+' · '+outcome[Outcome]
    id.textContent='Connection '+ID
    row.append(title,id)
    instant(row,'',At)
    return row
  }
  async function load({append=false,disconnectID}={}){
    const request=++generation
    content.inert=true
    status.textContent=disconnectID?'Disconnecting…':'Loading…'
    warning.textContent=''
    try{
      if(disconnectID){
        try{await api('mcp-connections/'+encodeURIComponent(disconnectID),'DELETE')}
        catch(e){if(e.status!==404)throw e}
        if(!current(request))return
      }
      const path=activity?'mcp-activity'+(append?'?cursor='+encodeURIComponent(cursor):''):'mcp-connections'
      const page=await api(path)
      if(!current(request))return
      const rows=activity?page.Items.map(activityRow):page.map(connectionRow)
      if(append)list.append(...rows)
      else list.replaceChildren(...rows)
      cursor=activity?page.NextCursor:null
      more.hidden=!cursor
      status.textContent=list.childElementCount?'':activity?'No recent activity':'No connected apps'
    }catch{
      if(!current(request))return
      status.textContent=''
      warning.textContent=disconnectID?'Unable to confirm disconnection. Refresh before trying again.':
        'Unable to load this page. Refresh to check the latest information.'
    }finally{
      if(current(request))content.inert=false
    }
  }
  function show(history){
    activity=history
    cursor=null
    more.hidden=true
    $('app-help').hidden=history
    $('app-activity-help').hidden=!history
    $('show-apps').setAttribute('aria-pressed',String(!history))
    $('show-app-activity').setAttribute('aria-pressed',String(history))
    list.setAttribute('aria-label',history?'App activity':'Your connections')
    list.replaceChildren()
    load()
  }
  $('show-apps').onclick=()=>show(false)
  $('show-app-activity').onclick=()=>show(true)
  $('refresh-apps').onclick=()=>load()
  more.onclick=()=>load({append:true})
  $('manage-apps').hidden=false
  $('manage-apps').onclick=()=>{
    $('manage').open=false
    dialog.showModal()
    show(false)
  }
  $('close-apps').onclick=()=>dialog.close()
  dialog.onclose=()=>{
    generation++
    list.replaceChildren()
  }
  return ()=>{if(dialog.open&&!content.inert)load()}
}
function setupKeys(){
  const dialog=$('keys'), form=$('key-form'), list=$('key-list')
  const content=$('key-content')
  const choices=[...form.querySelectorAll('input[name=grant]')]
  const selected=()=>choices.filter(box=>box.checked).map(box=>box.value)
  let generation=0
  function describeAccess(grants){
    const can=name=>grants.includes(name)
    const actions=[], missing=[]
    const read=can('plans:read'), prefs=can('preferences:write')
    if(read)actions.push('list and read plans')
    if(can('projections:run'))actions.push('run projections and estimate benefits')
    if(read&&can('projections:run'))actions.push('compare scenarios')
    if(can('preferences:read'))actions.push('read preferences')
    if(can('plans:write')){
      actions.push('save plans')
      if(read)actions.push('edit individual plan inputs')
      if(prefs)actions.push('create and select plans')
      else missing.push('Creating a plan also requires changing preferences because it selects the new plan.')
      if(read&&prefs)actions.push('copy saved inputs into a new selected plan')
      else missing.push('Copying returns the source inputs and selects the copy. It requires reading plans and changing preferences.')
    }
    if(can('plans:delete')){
      if(prefs)actions.push('permanently delete plans and their history')
      else missing.push('Deleting also requires changing preferences because it can select another plan.')
    }
    if(prefs)actions.push('change the selected plan, theme and real terms')
    const analyze=grants.length===2&&read&&can('projections:run')
    const summary=analyze?'Analyze lets this tool read plans, run projections, compare scenarios and estimate benefits. It cannot change saved data.':
      actions.length?'This key can '+actions.join(', ')+'.':'No operations allowed.'
    return {summary,missing}
  }
  function updateAccess(){
    const grants=selected()
    const {summary,missing}=describeAccess(grants)
    const access=$('key-access')
    access.textContent=summary
    const notes=grants.includes('plans:write')?['Saving can replace all inputs in a plan.',...missing]:missing
    for(const message of notes){
      const note=document.createElement('small')
      note.textContent=message
      access.append(note)
    }
    $('create-key').disabled=!grants.length||!$('key-name').value.trim()
  }
  form.oninput=updateAccess
  $('key-analyze').onclick=()=>{
    for(const box of choices)box.checked=box.defaultChecked
    updateAccess()
  }
  const clearSecret=()=>{
    $('secret').textContent=''
    $('disclosure').hidden=true
    form.hidden=false
    $('show-activity').disabled=false
    form.reset()
    updateAccess()
  }
  clearSecret()
  const history=$('activity-list')
  let activity=false, cursor=null
  const updated=$('key-updated'), refresh=$('refresh-keys')
  const current=request=>request===generation&&!leaving&&dialog.open
  async function run(action){
    const request=generation
    content.inert=true
    dialog.inert=true
    refresh.textContent='Refresh'
    $('key-error').textContent=''
    try{await action()}
    catch(e){if(current(request))$('key-error').textContent=e.message}
    finally{
      if(request===generation){
        content.inert=false
        dialog.inert=false
      }
    }
  }
  function keyRow({ID,Name,Masked,CreatedAt,ExpiresAt,LastUsedAt,Status,InvalidLastUse,Grants,InvalidPermissions}){
    const row=document.createElement('li')
    row.className='row'
    const status={active:'Active',invalid:'Invalid',expired:'Expired'}[Status]||'Unavailable'
    row.innerHTML='<div><strong></strong><small></small></div>'
    row.querySelector('strong').textContent=Name+' · '+status
    row.querySelector('small').textContent=Masked+' · '+ID
    const info=row.firstElementChild
    instant(info,'Created',CreatedAt)
    instant(info,Status==='expired'?'Expired':'Expires',ExpiresAt)
    instant(info,'Last use',LastUsedAt,InvalidLastUse?'Unavailable':'Never used')
    const access=document.createElement('small')
    const valid=Array.isArray(Grants)&&Grants.length>0&&new Set(Grants).size===Grants.length&&
      Grants.every(name=>choices.some(box=>box.value===name))
    access.textContent=InvalidPermissions?'Invalid permissions.':
      !valid?'Permissions unavailable.':Grants.join(' · ')
    row.firstElementChild.append(access)
    if(valid&&!InvalidPermissions){
      const {summary,missing}=describeAccess(Grants)
      if(missing.length){
        const warning=document.createElement('small')
        warning.textContent=[summary,...missing].join(' ')
        row.firstElementChild.append(warning)
      }
    }
    if(Status!=='active'&&Status!=='invalid')return row
    const revoke=document.createElement('button')
    revoke.textContent='Revoke'
    revoke.className='danger'
    row.append(revoke)
    revoke.onclick=()=>{
      if(!confirm(`Revoke “${Name}” (${ID})? Any tool using this key will lose access.`))return
      run(async()=>{
        try{await keyWrite('api-keys/'+encodeURIComponent(ID),'DELETE')}
        catch(e){if(e.status!==404)throw e}
        row.remove()
        await load()
      })
    }
    return row
  }
  function activityRow(event){
    const row=document.createElement('li')
    const title=document.createElement('strong')
    const label={issued:'Issued',expired:'Expired automatically',revoked:'Revoked',suspended:'Suspended'}
    const outcome={success:'Success',denied:'Denied',failed:'Failed'}
    title.textContent=event.Type==='operation'?
      (event.Route||'Other request')+' · '+outcome[event.Outcome]+' ('+event.Status+')':label[event.Type]
    const id=document.createElement('small')
    id.textContent=event.KeyID
    row.append(title,id)
    instant(row,'',event.At)
    return row
  }
  async function keyWrite(path,method,data){
    try{return await api(path,method,data)}
    catch(e){
      if(!e.status||e.status>=500||e.status===408)throw new Error('The change could not be confirmed. Refresh and check your keys before trying again.')
      throw e
    }
  }
  async function load(more=false){
    // A pending read must never prevent dismissal of the one-time secret.
    dialog.inert=false
    const request=generation
    const path=activity?'api-key-activity'+(more?'?cursor='+encodeURIComponent(cursor):''):
      'api-keys'+(more?'?offset='+list.childElementCount:'')
    const target=activity?history:list
    const empty=activity?$('activity-empty'):$('key-empty')
    empty.hidden=true
    const previous=updated.textContent
    updated.textContent='Loading…'
    try{
      const page=await api(path)
      if(!current(request))return
      const rows=activity?page.Items.map(activityRow):page.map(keyRow)
      if(more)target.append(...rows)
      else target.replaceChildren(...rows)
      empty.hidden=target.childElementCount!==0
      if(activity){
        cursor=page.NextCursor
        $('more-activity').hidden=!cursor
      }else $('more-keys').hidden=page.length<pageSize
      updated.textContent=more?previous:'Updated '+new Date().toLocaleTimeString()
    }catch{
      if(!current(request))return
      updated.textContent=previous
      refresh.textContent='Retry'
      $('key-error').textContent='Unable to load this page. Displayed information may be out of date.'
    }
  }
  function show(view){
    activity=view
    cursor=null
    $('key-panel').hidden=view
    $('activity-panel').hidden=!view
    $('show-keys').setAttribute('aria-pressed',String(!view))
    $('show-activity').setAttribute('aria-pressed',String(view))
    updated.textContent=''
    $('more-activity').hidden=$('more-keys').hidden=true
    run(load)
  }
  $('show-activity').onclick=()=>show(true)
  $('show-keys').onclick=()=>show(false)
  refresh.onclick=()=>run(load)
  $('more-keys').onclick=$('more-activity').onclick=()=>run(()=>load(true))
  $('manage-keys').hidden=false
  $('manage-keys').onclick=()=>{
    $('manage').open=false
    list.replaceChildren()
    history.replaceChildren()
    dialog.showModal()
    show(false)
  }
  form.onsubmit=e=>{
    e.preventDefault()
    const Name=$('key-name').value.trim()
    const Grants=selected(), request=generation
    if(!Name||!Grants.length||content.inert)return
    run(async()=>{
      const LifetimeSeconds=Number($('key-lifetime').value)
      const created=await keyWrite('api-keys','POST',{Name,Grants,LifetimeSeconds})
      if(request!==generation||!dialog.open||leaving)return
      $('show-activity').disabled=true
      form.reset()
      updateAccess()
      form.hidden=true
      $('secret').textContent=created.Secret
      $('disclosure').hidden=false
      await load()
    })
  }
  $('dismiss-key').onclick=clearSecret
  $('close-keys').onclick=()=>dialog.close()
  dialog.oncancel=e=>{if(dialog.inert)e.preventDefault()}
  const reset=()=>{
    generation++
    clearSecret()
    content.inert=false
    dialog.inert=false
    list.replaceChildren()
    history.replaceChildren()
  }
  dialog.onclose=reset
  window.addEventListener('pagehide',reset)
  return ()=>{if(dialog.open&&!content.inert)run(load)}
}
async function api(path,method='GET',body){
  const headers={'Content-Type':'application/json'}
  if(session?.View)headers['X-Finplan-View']=session.View
  const r=await fetch('/api/v1/'+path,{method,headers,body:JSON.stringify(body)})
  if(r.status===401){leave();throw new Error('Sign in again.')}
  if(r.status===204)return
  const value=await r.json()
  if(!r.ok)throw Object.assign(new Error(value.error||'Unable to complete request.'),{status:r.status})
  return value
}
function message(msg=''){
  $('notice').hidden=!msg
  $('notice').textContent=msg
}
function error(e){
  const match=/\basset (\d+):/.exec(e.message)
  if(match)showAsset(Number(match[1])-1)
  message(e.message)
  if(changed!==saved)$('status').textContent='Unsaved'
}
function renderStatus(){
  $('status').innerHTML=changed===saved?icon('check')+' Saved':'Editing…'
}
function notify(){
  changed++
  renderStatus()
  clearTimeout(timer)
  timer=setTimeout(()=>flush().catch(error),350)
}
function clearProjection(){
  result=null
  $('results').hidden=true
  $('retry-preview').hidden=true
  hideTip()
  inspectGraph=()=>{}
  graphIndex=0
  $('chart').onpointermove=null
}
$('retry-preview').onclick=()=>lock(async()=>{
  // lock flushes any unsaved edits, which also refreshes the preview.
  if(!result)await preview()
})
async function preview(){
  checkInputs()
  const request=++previewID, rev=changed
  let data
  try{
    data=await api('project?real='+prefs.Real,'POST',plan)
  }catch(e){
    if(request!==previewID||rev!==changed)return
    clearProjection()
    $('retry-preview').hidden=false
    throw e
  }
  if(request===previewID&&rev===changed){
    result=data
    $('retry-preview').hidden=true
    $('results').hidden=false
    message()
    renderResults()
  }
}
function checkInputs(disablingFI=false){
  const invalid=[...$('inputs').querySelectorAll('[data-path][aria-invalid="true"]')].find(input=>{
    if(!disablingFI)return true
    if(input.dataset.path.endsWith('.FIAge'))return false
    return !input.dataset.path.endsWith('.RetirementAge')||ageValue(input)===null
  })
  if(invalid){
    invalid.closest('.group').open=true
    const row=invalid.closest('.asset-row')
    if(row)showAsset(row.querySelector('[data-asset]').dataset.asset)
    throw new Error(invalid.validationMessage||'Check the highlighted input. Enter a number with up to two decimal places for currency and rates.')
  }
}
async function flush(){
  clearTimeout(timer)
  if(saving)await saving
  if(saved===changed)return
  saving=(async()=>{
    while(changed!==saved){
      checkInputs()
      const rev=changed
      $('status').textContent='Saving…'
      await preview()
      if(rev!==changed)continue
      const updated=await api('plans/'+plan.ID,'PUT',plan)
      plan.Revision=updated.Revision
      saved=rev
      renderStatus()
    }
  })()
  try{await saving}finally{saving=null}
}
function setPreferences(){
  $('theme').innerHTML=icon(prefs.Theme==='dark'?'sun':'moon')
  document.documentElement.dataset.theme=prefs.Theme
  document.querySelectorAll('[data-real]').forEach(b=>b.setAttribute('aria-pressed',String(prefs.Real)===b.dataset.real))
}
async function persistPrefs(){
  setPreferences()
  await api('preferences','PUT',prefs)
}
// Remember which dates are fixed even when the plan year briefly matches them.
const scheduled=new WeakSet()
function setStart(item,year){
  item.Start=year
  if(year===plan.Year)scheduled.delete(item)
  else scheduled.add(item)
}
async function load(p){
  previewID++
  clearProjection()
  plan=p
  plan.Assets??=[]
  plan.Liabilities??=[]
  for(const item of [...plan.Assets,...plan.Liabilities])setStart(item,item.Start)
  changed=saved=0
  expanded.clear()
  // The saved selection or a newly created plan can be beyond the first page.
  if(!Array.from($('plans').options).some(option=>option.value===p.ID)){
    $('plans').prepend(new Option(p.Name,p.ID))
  }
  $('plans').value=p.ID
  prefs.Selected=p.ID
  renderInputs()
  renderStatus()
  // Retain the new selection even when its preview needs a retry.
  await preview().catch(error)
}
let planOffset=0
async function refresh(offset=0){
  const list=await api(offset?'plans?offset='+offset:'plans')
  const select=$('plans')
  if(!offset){
    select.replaceChildren()
    document.querySelector('[data-action="delete"]').disabled=list.length<=1
  }else{
    select.lastElementChild.remove()
  }
  // Count server rows separately from the extra option for an off-page plan.
  const known=new Set(Array.from(select.options,option=>option.value))
  for(const p of list)if(!known.has(p.ID))select.add(new Option(p.Name,p.ID))
  planOffset=offset+list.length
  if(list.length===pageSize)select.add(new Option('Load more plans…',''))
  if(offset)select.value=plan.ID
  return list
}
async function lock(fn){
  if(busy)return
  busy=true
  $('retry-preview').disabled=true
  $('inputs').inert=true
  document.querySelector('nav').inert=true
  try{
    // An estimate becomes a dirty edit only after its benefit request returns.
    await Promise.all(pendingEstimates)
    await flush()
    await fn()
  }catch(e){
    error(e)
    if(plan)$('plans').value=plan.ID
  }finally{
    busy=false
    $('retry-preview').disabled=false
    $('inputs').inert=false
    document.querySelector('nav').inert=false
  }
}
$('plans').onchange=e=>lock(async()=>{
  if(!e.target.value)return refresh(planOffset)
  const next=await api('plans/'+e.target.value)
  await load(next)
  await persistPrefs()
})
$('theme').onclick=async()=>{
  if(!prefs||busy)return
  prefs.Theme=prefs.Theme==='dark'?'light':'dark'
  try{await persistPrefs()}catch(e){error(e)}
}
$('dollars').onclick=e=>{
  if(!prefs||!plan||busy||!e.target.dataset.real)return
  prefs.Real=e.target.dataset.real==='true'
  Promise.all([persistPrefs(),preview()]).catch(error)
}
$('views').onclick=e=>{
  if(result&&e.target.dataset.view){view=e.target.dataset.view;renderGraph()}
}
document.addEventListener('click',e=>{
  if(!e.target.closest('#manage'))$('manage').open=false
})
const labels={new:'Create',duplicate:'Duplicate',rename:'Rename',delete:'Delete'}
document.querySelectorAll('[data-action]').forEach(button=>button.onclick=()=>{
  if(!plan)return
  const action=button.dataset.action
  $('manage').open=false
  $('edit').dataset.action=action
  $('dialog-title').textContent=action==='delete'?`Permanently delete “${plan.Name}” and all its revision history?`:labels[action]+' plan'
  $('name').disabled=$('plan-name').hidden=action==='delete'
  $('name').value=action==='new'?'':plan.Name+(action==='duplicate'?' copy':'')
  $('submit').textContent=labels[action]
  $('submit').className=action==='delete'?'danger':'primary'
  $('edit').showModal()
  if(action!=='delete')$('name').select()
})
$('cancel').onclick=()=>$('edit').close()
$('plan-form').onsubmit=e=>{
  e.preventDefault()
  const action=$('edit').dataset.action
  const Name=$('name').value.trim()
  if(action!=='delete'&&!Name)return
  $('edit').close()
  lock(async()=>{
    const path='plans/'+plan.ID
    let next
    if(action==='delete'){
      await api(path,'DELETE')
      const list=await refresh()
      next=await api('plans/'+list[0].ID)
    }else{
      next=action==='rename'?await api(path,'PUT',{...plan,Name}):await api(action==='new'?'plans':path+'/duplicate','POST',{Name})
      await refresh()
    }
    await load(next)
    await persistPrefs()
  })
}

function changeItemType(obj,v){
  const prev=assets[obj.Type]||liabilities[obj.Type]
  if(prev===obj.Name)obj.Name=assets[v]||liabilities[v]
  if(v in assets)obj.Return=returns[v]
  else{
    obj.Rate=v==='mortgage'?600:v==='loan'?1500:plan.Inflation
    obj.Duration=v==='mortgage'?30:v==='loan'?10:1
  }
}
// Evaluate both visible drafts before committing either age.
function changePhaseAges(person){
  const fi=personField(person,'FIAge'), retire=personField(person,'RetirementAge')
  const validFI=!plan.FIEnabled||validYear(fi)
  if(!validYear(retire)||!validFI)return
  if(plan.FIEnabled)person.FIAge=Number(fi.value)
  person.RetirementAge=Number(retire.value)
}
function changeYear(input){
  const {path,kind}=input.dataset
  if(!validYear(input)){
    input.dataset.draft=''
    return
  }
  delete input.dataset.draft
  const [obj,key]=ownerOf(path)
  const n=Number(input.value)
  if(key==='Year'){
    // Current balances follow the plan year. Future events keep their dates.
    for(const item of [...plan.Assets,...plan.Liabilities])if(!scheduled.has(item))item.Start=n
  }
  if(key==='Start')setStart(obj,kind==='age'?plan.Year+n-plan.People[0].Age:n)
  else obj[key]=n
  if(key==='Start'||key==='Year'||path==='People.0.Age'){
    $('inputs').querySelectorAll('input[data-path$=".Start"]').forEach(el=>{
      if(el===input)return
      if(key==='Start'&&el.dataset.path!==path)return
      // Only editing the other half of a pair can replace an unfinished edit.
      if(el.dataset.draft!==undefined&&el.dataset.path!==path)return
      delete el.dataset.draft
      const [item]=ownerOf(el.dataset.path)
      el.value=el.dataset.kind==='age'?item.Start-plan.Year+plan.People[0].Age:item.Start
      validYear(el)
    })
  }
  if(['Start','Year','Duration'].includes(key)){
    $('inputs').querySelectorAll('input[data-path$=".Duration"]').forEach(el=>{
      const [record]=ownerOf(el.dataset.path)
      el.closest('article').querySelector('small').textContent=`Through ${record.Start+record.Duration-1}, inclusive`
    })
  }
}
$('inputs').oninput=e=>{
  const input=e.target, {path,kind,joint}=input.dataset
  if(joint!==undefined||kind==='toggle'||kind==='select'){
    try{ checkInputs(path==='FIEnabled'&&!input.checked) }
    catch(err){
      if(kind==='select')input.value=ownerOf(path)[0][ownerOf(path)[1]]
      else input.checked=!input.checked
      error(err)
      return
    }
  }
  if(joint!==undefined){
    if(input.checked){
      plan.People.push({...plan.People[0],Income:0,FIIncome:0,RetirementIncome:0})
    }else{
      if(!confirm('Remove the partner and their income settings?')){input.checked=true;return}
      plan.People.pop()
    }
    renderInputs()
    notify()
    return
  }
  if(!path){
    if(input.role==='combobox'){
      validYear(input)
      if(input===editor)openYears(input,true)
    }
    return
  }
  const [obj,k]=ownerOf(path)
  if(input.role==='combobox'){
    if(k==='FIAge'||k==='RetirementAge')changePhaseAges(obj)
    else{
      changeYear(input)
      // A related edit, such as a longer life expectancy, can make a draft valid.
      $('inputs').querySelectorAll('.year input[data-path][aria-invalid="true"]').forEach(el=>{
        if(el!==input&&validYear(el))changeYear(el)
      })
    }
    if(input===editor)openYears(input,true)
  }else if(kind==='toggle'){
    obj[k]=input.checked
    if(k==='FIEnabled'&&!input.checked)plan.People.forEach(changePhaseAges)
  }else if(kind==='select'){
    if(k==='Type')changeItemType(obj,input.value)
    obj[k]=input.value
  }else if(kind==='text'){
    obj[k]=input.value
  }else{
    const raw=input.value.replaceAll(',','').trim()
    if(!/^-?\d+(\.\d{0,2})?$/.test(raw)||!Number.isSafeInteger(Math.round(Number(raw)*100))){
      input.setAttribute('aria-invalid','true')
      notify()
      return
    }
    input.removeAttribute('aria-invalid')
    obj[k]=Math.round(Number(raw)*100)
  }
  if(kind==='toggle'||k==='Type'){
    renderInputs()
    if(k==='Type')$('inputs').querySelector(`[data-path="${path}"]`).focus()
  }else if(path.startsWith('Assets.')||k==='Year'){
    const selector=k==='Year'?'[data-asset]':`[data-asset="${path.split('.')[1]}"]`
    $('inputs').querySelectorAll(selector).forEach(b=>b.innerHTML=assetSummary(plan.Assets[b.dataset.asset]))
  }
  notify()
}
$('inputs').addEventListener('focusout',e=>{
  const el=e.target
  if(el===editor&&!el.parentElement.contains(e.relatedTarget))closeYears()
  if(el.dataset.kind==='usd'&&!el.hasAttribute('aria-invalid')){
    const [obj,k]=ownerOf(el.dataset.path)
    el.value=(obj[k]/100).toLocaleString('en-US',{maximumFractionDigits:2})
  }
})
async function applyEstimate(pension,[earnings,years,age]){
  const data=await api(`benefit?earnings=${Math.round(earnings*100)}&years=${years}&age=${age}`)
  if(!plan.Assets.includes(pension)||pension.Type!=='pension')return
  checkInputs()
  pension.Amount=data.Amount
  setStart(pension,Math.max(plan.Year,plan.Year+age-plan.People[0].Age))
  renderInputs()
  notify()
}
$('inputs').onclick=async e=>{
  const button=e.target.closest('button')
  if(!button)return
  if(button.hasAttribute('data-choices')){
    const input=button.previousElementSibling
    if(editor===input)return closeYears()
    if(e.pointerType!=='touch')input.focus({preventScroll:true})
    openYears(input)
    return
  }
  const {add,remove,index,estimate,asset}=button.dataset
  if(asset!==undefined){
    const open=button.getAttribute('aria-expanded')==='true'
    const invalid=button.nextElementSibling.querySelector('[aria-invalid="true"]')
    if(open&&invalid){invalid.focus();return}
    toggleAsset(button,!open)
    return
  }
  try{
    checkInputs()
    if(add){
      const a=add==='Assets'
      plan[add].push(a?{Name:assets.equity,Type:'equity',Amount:0,Start:plan.Year,Return:800}:
        {Name:liabilities.loan,Type:'loan',Amount:0,Start:plan.Year,Duration:10,Rate:1500})
      if(a)editingAssets.add(plan.Assets.at(-1))
    }else if(remove){
      if(!confirm(`Remove “${plan[remove][index].Name}”?`))return
      plan[remove].splice(Number(index),1)
    }else if(estimate!==undefined){
      const pension=plan.Assets[estimate]
      const inputs=Array.from(button.parentElement.querySelectorAll('input'))
      if(!inputs.every(el=>el.reportValidity()))return
      const pending=applyEstimate(pension,inputs.map(el=>Number(el.value)))
      pendingEstimates.add(pending)
      try{await pending}finally{pendingEstimates.delete(pending)}
      return
    }else return
    renderInputs()
    notify()
    if(remove==='Assets')($('inputs').querySelector(`[data-asset="${index}"]`)||$('inputs').querySelector('[data-add="Assets"]')).focus()
    if(add)$('inputs').querySelector(`select[data-path="${add}.${plan[add].length-1}.Type"]`).focus()
  }catch(err){error(err)}
}
window.addEventListener('beforeunload',e=>{
  if(!leaving&&(changed!==saved||pendingEstimates.size)){e.preventDefault();e.returnValue=true}
})

const compact = new Intl.NumberFormat('en-US',{style:'currency',currency:'USD',notation:'compact',maximumFractionDigits:1})
const series={
  wealth:[['NetWorth','Net worth','teal']],
  balance:[['Assets','Assets','teal'],['Liabilities','Liabilities','amber']],
  cash:[['NetIncome','Net income','teal'],['Expenses','Expenses','amber']]
}
const phaseColors={Accumulation:'teal',FI:'violet',Retirement:'blue'}
let inspectGraph=()=>{}, graphIndex=0, noBudget=false
function renderGraph(){
  if(!result)return
  const rows=result.Rows
  const lines=series[view]
  const w=$('chart').clientWidth, h=$('chart').clientHeight
  if(!w||!h)return
  document.querySelectorAll('[data-view]').forEach(b=>b.setAttribute('aria-pressed',view===b.dataset.view))
  $('legend').innerHTML=lines.map(([,title,color])=>`<span><i class="dot ${color}"></i>${title}</span>`).join('')
  let lo=0,hi=0
  const start=view==='cash'?1:0
  for(const r of rows.slice(start)){
    for(const [key] of lines){
      lo=Math.min(lo,r[key])
      hi=Math.max(hi,r[key])
    }
  }
  if(!hi&&!lo)hi=10000000
  const unit=Math.pow(10,Math.floor(Math.log10((hi-lo)/4)))
  const step=[1,2,2.5,5,10].find(n=>n*unit>=(hi-lo)/4)*unit
  lo=Math.floor(lo/step)*step
  hi=Math.ceil(hi/step)*step
  const left=62, right=w-14, top=37, bottom=h-32
  const x=i=>left+(right-left)*i/(rows.length-1)
  const y=c=>bottom-(bottom-top)*(c-lo)/(hi-lo)
  const format=c=>compact.format(c/100)
  $('plot').setAttribute('viewBox',`0 0 ${w} ${h}`)
  const plot=[]
  let i=1
  while(i<rows.length){
    const phase=rows[i].Phase
    let end=i
    while(end<rows.length&&rows[end].Phase===phase)end++
    const a=x(i-1), b=x(end-1), color=phaseColors[phase]||'teal'
    plot.push(`<g class="${color}"><rect opacity=".065" x="${a}" width="${b-a}" y="4" height="${bottom-4}" fill="currentColor"/>`)
    if(i!==1)plot.push(`<path d="M${a} 4V${bottom}" stroke="currentColor" stroke-dasharray="3 4" opacity=".65"/>`)
    const name=phase==='FI'?'Independence':phase
    if(b-a>name.length*7+12)plot.push(`<text x="${(a+b)/2}" y="22" text-anchor="middle" font-weight="600" fill="currentColor">${html(name)}</text>`)
    plot.push('</g>')
    i=end
  }
  for(let n=lo;n<=hi+step*.01;n+=step){
    plot.push(`<path d="M${left} ${y(n)}H${right}" stroke="var(--border)" stroke-dasharray="3 3"/><text fill="var(--muted)" x="${left-9}" y="${y(n)+4}" text-anchor="end">${format(n)}</text>`)
  }
  const interval=Math.max(1,Math.ceil((rows.length-1)/Math.max(1,Math.floor((right-left)/75))))
  for(let i=1;i<rows.length;i+=interval){
    plot.push(`<text fill="var(--muted)" x="${x(i-1)}" y="${h-8}" text-anchor="middle">${rows[i].Year}</text>`)
  }
  for(const [key,,color] of lines){
    let d=rows.slice(start).map((r,i)=>`${i?'L':'M'}${x(i+start)} ${y(r[key])}`).join('')
    if(start===1)d=`M${left} ${y(rows[1][key])}L`+d.slice(1)
    if(view==='wealth'){
      plot.push(`<defs><linearGradient id="fill" x2="0" y2="1"><stop stop-color="var(--teal)" stop-opacity=".22"/><stop offset="1" stop-color="var(--teal)" stop-opacity=".02"/></linearGradient></defs><path d="${d}L${right} ${y(0)}H${left}Z" fill="url(#fill)"/>`)
    }
    plot.push(`<path d="${d}" stroke="var(--${color})" stroke-width="2.6" fill="none" stroke-linejoin="round"/>`)
  }
  const empty=rows.every(r=>!r.Expenses&&!r.Assets&&!r.NetIncome&&!r.Liabilities)
  $('empty-chart').hidden=!empty
  const markers=[['FI','teal'],['Shortfall','red']]
  for(const [event,color] of markers){
    if(event==='FI'&&noBudget)continue
    const index=rows.findIndex(r=>r[event])
    if(index>=start)plot.push(`<circle cx="${x(index)}" cy="${y(rows[index][lines[0][0]])}" r="5.5" fill="var(--${color})" stroke="var(--card)" stroke-width="2.5"/>`)
  }
  plot.push('<g id="cursor"></g>')
  $('plot').innerHTML=plot.join('')
  $('tip').hidden=true
  inspectGraph=index=>{
    if(empty)return
    graphIndex=Math.max(start,Math.min(rows.length-1,Math.round(index)))
    const r=rows[graphIndex], px=x(graphIndex)
    $('cursor').innerHTML=`<path d="M${px} ${top-7}V${bottom}" stroke="var(--muted)" stroke-dasharray="4 3"/>`+
      lines.map(([key,,color])=>`<circle cx="${px}" cy="${y(r[key])}" r="4" stroke="var(--card)" stroke-width="2" fill="var(--${color})"/>`).join('')
    $('tip').innerHTML=`<strong>${r.Opening?'Opening · ':''}${r.Year} · Age ${r.Age}</strong><small>${html(r.Phase)}</small>`+
      lines.map(([key,label])=>`<div>${label} <b>${usd(r[key])}</b></div>`).join('')+
      (r.Shortfall?'<small class="danger">Unfunded shortfall</small>':'')
    $('tip').hidden=false
    const width=$('tip').offsetWidth
    $('tip').style.left=Math.max(0,Math.min(w-width,px+width+16>w?px-width-12:px+12))+'px'
  }
  $('chart').onpointermove=e=>inspectGraph((e.clientX-$('chart').getBoundingClientRect().left-left)/(right-left)*(rows.length-1))
}
function hideTip(){
  $('tip').hidden=true
  if($('cursor'))$('cursor').replaceChildren()
}
$('chart').onpointerleave=hideTip
$('chart').onblur=hideTip
$('chart').onkeydown=e=>{
  if(e.key==='Escape')hideTip()
  if(e.key==='ArrowLeft'||e.key==='ArrowRight'){
    e.preventDefault()
    inspectGraph(graphIndex+(e.key==='ArrowRight'?1:-1))
  }
}
new ResizeObserver(renderGraph).observe($('chart'))

function breakdown(r){
  const line=(label,value)=>`<div class="row"><span>${html(label)}</span><b>${full(value)}</b></div>`
  const tax=r.Taxes
  const group=(heading,content)=>`<div><strong>${html(heading)}</strong>${content}</div>`
  const parts=[
    group('Income',line('Employment',r.Employment)+line('FI income',r.FIIncome)+line('Retirement income',r.RetirementIncome)+line(plan.Gross?'Gross (incl. pension)':'Income (incl. pension)',r.GrossIncome)+line('Pension portion',r.Pension)+line('Federal estimate',tax.Federal)+line('State estimate',tax.State)+line('FICA estimate',tax.FICA)+line('Net income',r.NetIncome)),
    group('Cash flow',line('Opening net worth',r.StartWorth)+line('Living expenses',r.Living)+line('Loan payments',r.Payments)+line('Total expenses',r.Expenses)+line('Cash flow',r.CashFlow)+line('Contributions',r.Contributions)+line('Withdrawals',r.Withdrawals)),
    group('Financial independence',line('Required portfolio',r.Target)+`<div class="row"><span>FI progress</span><b>${noBudget?'—':r.Progress/100+'%'}</b></div>`+line('Passive income',r.Passive)+line('Shortfall debt',r.Debt)+line('Interest accrued',r.DebtInterest)+line('Debt repaid',r.DebtRepaid))
  ]
  for(const a of r.Accounts||[])parts.push(group(a.Name,line('Balance',a.Balance)+line('Growth',a.Growth)+line('Contributions',a.Contributions)+line('Withdrawals',a.Withdrawals)))
  for(const c of r.Costs||[])parts.push(group(c.Name,line('Expense',c.Amount)+(c.Principal||c.Interest||c.Balance?line('Principal',c.Principal)+line('Interest',c.Interest)+line('Balance',c.Balance):'')))
  return `<div class="details">${parts.join('')}</div>`
}
function renderRecords(){
  $('records').innerHTML=result.Rows.map((r,i)=>{
    const active=expanded.has(i)
    const amount=value=>`<td title="${full(value)}" class="${value<0?'danger':''}">${usd(value)}</td>`
    return `<tr data-row="${i}"><td><button aria-expanded="${active}">${icon('down')}${r.Opening?'Opening':r.Year}</button></td>
      <td>${r.Age}</td>
      <td><span class="phase ${phaseColors[r.Phase]}">${html(r.Phase)}</span>${r.Shortfall?' <span class="danger">Shortfall</span>':r.FI&&!noBudget?' · FI ready':''}</td>
      ${r.Opening?'<td>—</td><td>—</td><td>—</td>':amount(r.NetIncome)+amount(r.Expenses)+amount(r.Growth)}
      ${amount(r.Assets)+amount(r.Liabilities)+amount(r.NetWorth)}</tr>`+
      (active?`<tr><td colspan="9">${breakdown(r)}</td></tr>`:'')
  }).join('')
}
$('records').onclick=e=>{
  const row=e.target.closest('[data-row]')
  if(!row)return
  const i=Number(row.dataset.row)
  expanded[expanded.has(i)?'delete':'add'](i)
  renderRecords()
  $('records').querySelector(`[data-row="${i}"] button`).focus({preventScroll:true})
}
function renderResults(){
  const {Rows:rows,Summary:s}=result
  const current=rows[0]
  // A zero-dollar goal satisfies the numerical FI test even on a new plan.
  noBudget=!plan.RetirementSpending&&!(plan.FIEnabled&&plan.FISpending)&&!plan.Liabilities.some(l=>l.Amount>0)
  const metric=(name,value,sub,symbol)=>`<section class="card metric"><div>${name}${icon(symbol)}</div><strong title="${value}">${value}</strong><small>${sub}</small></section>`
  $('metrics').innerHTML=
    metric('Current net worth',usd(current.NetWorth),`${usd(current.Passive)} passive / yr`,'wallet')+
    metric('FI readiness',noBudget?'—':s.FIYear?'Age '+s.FIAge:'Unreached',noBudget?'Set future spending':`${s.Progress/100}% of ${usd(current.Target)} today`,'target')+
    metric('At retirement',plan.People[0].RetirementAge>plan.LifeAge?'Outside plan':usd(s.RetirementWorth),`Age ${plan.People[0].RetirementAge}`,'palm')+
    metric('Ending net worth',usd(s.EndingWorth),`Age ${plan.LifeAge}`,'trend')
  const missing=[]
  if(plan.Spending>0){
    if(plan.FIEnabled&&plan.People[0].Age<plan.People[0].RetirementAge&&!plan.FISpending)missing.push('FI')
    if(!plan.RetirementSpending)missing.push('retirement')
  }
  $('reminder').hidden=!missing.length
  $('reminder').textContent='Annual '+missing.join(' and ')+' spending is $0. Set a budget for each phase in Plan inputs to include those expenses.'
  $('period').textContent=`${plan.Year} – ${rows.at(-1).Year}`
  $('milestones').innerHTML=`<span><i class="dot teal"></i>${noBudget?'FI budget pending':s.FIYear?'FI ready in '+s.FIYear:'FI target not reached'}</span>`+
    (plan.FIEnabled?`<span><i class="dot violet"></i>FI phase at ${plan.People[0].FIAge}</span>`:'')+
    `<span><i class="dot blue"></i>Retire at ${plan.People[0].RetirementAge}</span>`+
    (s.ShortfallYear?`<span class="danger"><i class="dot red"></i>Shortfall in ${s.ShortfallYear}</span>`:'')
  renderGraph()
  renderRecords()
}
lock(async()=>{
  session=await api('session')
  showAccount()
  prefs=await api('preferences')
  setPreferences()
  const list=await refresh()
  await load(await api('plans/'+(prefs.Selected||list[0].ID)))
})

function revisionInputs(snapshot){
  const values=new Map()
  const currency=['Amount','Income','FIIncome','RetirementIncome','Spending','FISpending','RetirementSpending']
  const rates=['Growth','Return','Rate','WithdrawalRate','DebtRate','Inflation']
  function fields(obj,prefix){
    for(const [key,value] of Object.entries(obj)){
      if(key==='Revision'||key==='ID')continue
      if(Array.isArray(value)){
        value.forEach((item,i)=>fields(item,key+' #'+(i+1)+' · '))
        continue
      }
      const label=key.replace(/([a-z])([A-Z])/g,'$1 $2').replace(/^FI([A-Z])/,'FI $1')
      const formatted=currency.includes(key)?full(value):rates.includes(key)?value/100+'%':
        typeof value==='boolean'?(value?'Yes':'No'):key==='Type'?(assets[value]||liabilities[value]||value):
        key==='State'?(value===''?'Default (empty)':JSON.stringify(value)):String(value)
      values.set(prefix+label,{value,formatted})
    }
  }
  fields(snapshot,'')
  return values
}

$('show-history').onclick=()=>lock(async()=>{
  $('manage').open=false
  const dialog=$('history'), body=$('history-body'), status=$('history-status'), close=$('history-close')
  const path='plans/'+plan.ID+'/revisions'
  let loading=false
  function button(parent,text,action){
    const b=document.createElement('button')
    b.textContent=text
    b.onclick=()=>run(action)
    parent.append(b)
    return b
  }
  async function run(action){
    if(loading)return
    loading=true
    close.disabled=true
    body.replaceChildren()
    status.textContent='Loading…'
    try{
      await action()
    }catch(e){
      status.textContent=e.status===409?'The plan changed. Review the latest revision before restoring.':
        e.status===404?'This revision is no longer available.':
        e.status===400?'Cannot restore these inputs. '+e.message:
        'Request failed. Check the latest saved revision before trying again.'
      button(body,'Refresh history',()=>list())
    }finally{
      loading=false
      close.disabled=false
    }
  }
  async function list(before){
    const page=await api(path+(before?'?before='+before:''))
    status.textContent=page.Items.length?'Up to 32 revisions are kept. Choose one to compare with the latest save.':'No revisions available.'
    const ul=document.createElement('ul')
    for(const entry of page.Items){
      const li=document.createElement('li')
      button(li,'Revision '+entry.Revision,()=>previewRevision(entry.Revision))
      const source=entry.Source==='restore'?'Restored from '+entry.RestoredFrom:
        entry.Source==='apiKey'?'API key '+entry.KeyID:entry.Source==='baseline'?'Initial plan':
        entry.Source==='local'?'Local owner':'Browser'
      li.append(' '+source)
      const time=document.createElement('time')
      time.textContent=new Date(entry.At).toISOString().slice(0,19).replace('T',' ')+' UTC'
      li.append(time)
      ul.append(li)
    }
    body.append(ul)
    if(before)button(body,'Newest',()=>list())
    if(page.NextBefore)button(body,'Older revisions',()=>list(page.NextBefore))
  }
  async function previewRevision(rev){
    const {Historical,Current}=await api(path+'/'+rev)
    const current=revisionInputs(Current), prior=revisionInputs(Historical)
    const table=document.createElement('table')
    const header=table.createTHead().insertRow()
    for(const text of ['Input','Current · '+Current.Revision,'Saved · '+rev]){
      const th=document.createElement('th')
      th.textContent=text
      header.append(th)
    }
    const rows=table.createTBody()
    let count=0
    for(const key of new Set([...current.keys(),...prior.keys()])){
      const now=current.get(key), then=prior.get(key)
      const changed=now?.value!==then?.value
      if(changed)count++
      const tr=rows.insertRow()
      tr.classList.toggle('different',changed)
      for(const value of [key,now?.formatted,then?.formatted])tr.insertCell().textContent=value??'—'
    }
    status.textContent=count+' changed fields. Items are shown by position. A dash means the item was absent. Restoring keeps the current plan name and creates a new revision.'
    button(body,'Back to history',()=>list())
    if(Current.Revision!==rev){
      button(body,'Confirm restore of revision '+rev,async()=>{
        const restored=await api(path+'/'+rev+'/restore','POST',{Revision:Current.Revision})
        $('plans').selectedOptions[0].textContent=restored.Name
        await load(restored)
        dialog.close()
      }).className='primary'
    }
    if(count){
      const label=document.createElement('label')
      const filter=document.createElement('input')
      filter.type='checkbox'
      filter.checked=true
      const applyFilter=()=>table.classList.toggle('changes-only',filter.checked)
      filter.onchange=applyFilter
      applyFilter()
      label.append(filter,' Show only changed fields')
      body.append(label)
    }
    body.append(table)
  }
  close.onclick=()=>dialog.close()
  dialog.oncancel=e=>{if(loading)e.preventDefault()}
  dialog.showModal()
  await run(()=>list())
})
