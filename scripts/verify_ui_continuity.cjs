// No external network, no writes. Exercise real DOM identity and keyboard traversal in Chrome.
const assert = require('node:assert/strict');
const { once } = require('node:events');
const { spawn } = require('node:child_process');
const { createInterface } = require('node:readline');
const path = require('node:path');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const prefix = '/v0/management/plugins/credential-ops';
// The polling clock can advance two simulated frames before Chrome dispatches scroll.
// Sample the actual rendering opportunities so this check also detects a blank viewport.
const paint = page => page.evaluate(() => new Promise(done => {
  if (!window.paintFrame.toString().includes('[native code]')) throw Error('Expected native frame sampling');
  window.paintFrame(() => window.paintFrame(done));
}));

async function patchCheck(page) {
  const result = await page.evaluate(async () => {
    const { patchView } = await import('./markup.js');
    const host = document.createElement('div');
    document.body.append(host);
    const a = '<div data-key="a"><input value="original"><details><summary>show</summary>detail</details></div>';
    const b = '<section data-key="b"><iframe sandbox="" data-inline-preview="sample"></iframe></section>';
    const dup = '<p data-key="duplicate">1</p><p data-key="duplicate">2</p>';
    const misc = '<i>one</i>middle<i>two</i>';
    patchView(host, a + b + dup + misc);
    const field = host.querySelector('input'), details = host.querySelector('details');
    const iframe = host.querySelector('iframe'), original = iframe.contentWindow;
    const duplicates = [...host.querySelectorAll('p')];
    field.value = 'draft 文字'; field.focus(); field.setSelectionRange(2, 6, 'backward'); details.open = true;
    patchView(host, '<span data-key="inserted">row</span>' + b + a + misc + dup.replace('>2<', '>changed<'));
    const stable = field === document.activeElement && field.value === 'draft 文字' &&
      field.selectionStart === 2 && field.selectionEnd === 6 && field.selectionDirection === 'backward';
    const frame = host.querySelector('iframe') === iframe && original === iframe.contentWindow && iframe.sandbox.length === 0;
    const order = [...host.querySelectorAll('i')].map(n => n.textContent).join('/') === 'one/two';
    const distinct = [...host.querySelectorAll('p')].every((node, i) => node === duplicates[i]) &&
      duplicates[0].textContent === '1' && duplicates[1].textContent === 'changed';
    const next = b + a + '<p data-key="duplicate">again</p>';
    patchView(host, next);
    const deleted = !duplicates[1].isConnected && host.querySelector('p') === duplicates[0] && !host.querySelector('span,i');
    const mutations = new MutationObserver(() => {});
    mutations.observe(host, {subtree:true, attributes:true, characterData:true, childList:true});
    patchView(host, next);
    const same = mutations.takeRecords().length;
    mutations.disconnect();
    const expanded = details.open && details.isConnected;
    const grid = document.createElement('div');
    grid.className = 'comparison-grid';
    const item = id => '<div data-key="'+id+'">'+id+'</div>';
    patchView(grid,item('right')+item('left')); patchView(grid,item('left')+item('right')+item('new'));
    const comparison = [...grid.children].map(n => n.dataset.key).join('/');
    host.remove();
    return {stable,frame,order,distinct,deleted,expanded,same,comparison};
  });
  assert.deepEqual(result,{stable:true,frame:true,order:true,distinct:true,deleted:true,expanded:true,same:0,comparison:'right/left/new'});
  return result;
}

async function main() {
  const child = spawn(process.execPath,[path.join(__dirname,'login_ui_fixture.cjs')],{stdio:['ignore','pipe','inherit']});
  const stopped = once(child,'exit');
  let browser;
  try {
    const [line] = await once(createInterface({input:child.stdout}),'line');
    const info = JSON.parse(line), url = new URL(info.url);
    assert.equal(info.fixture,'synthetic-plugin-ui'); assert.equal(info.pid,child.pid);
    assert.equal(url.hostname,'127.0.0.1'); assert(!['8317','8318'].includes(url.port));
    assert.equal(info.model_execution,'disabled');
    browser = await chromium.launch({executablePath:process.env.CHROME_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',args:['--disable-background-networking']});
    const context = await browser.newContext({locale:'zh-CN',timezoneId:'Asia/Shanghai',viewport:{width:1440,height:900},reducedMotion:'reduce'});
    const errors = [], requests = [], rules = Array.from({length:1000},(_,i)=>({
      id:'item-'+i,name:'合成规则 '+i,revision:1,status:'detecting',enabled:true,timer_active:i%3===0,scheduling_enabled:i%3===0,
      target_scope:'all_enabled',object_types:['oauth'],action:'observe_only',question_id:'logic-candy',samples:1,models:['fixture-reasoner'],
      ...(i%11===0?{timer_wait_reason:'原位核对。'.repeat(8)}:{}),
    }));
    await context.addInitScript(({key,prefix,origin})=>{
      window.paintFrame = window.requestAnimationFrame.bind(window);
      if(location.origin===origin)localStorage.setItem('credential-ops:management-key:'+prefix,key);
    },{key:info.management_key,prefix,origin:url.origin});
    let extendDirectory = false;
    await context.route('**/*',async route=>{
      const req=route.request(), dest=new URL(req.url());
      if(dest.origin!==url.origin || req.method()!=='GET') {errors.push('unexpected '+req.method()+' '+dest.pathname);return route.abort()}
      if(!dest.pathname.startsWith(prefix+'/'))return route.continue();
      if(req.headers().authorization!=='Bearer '+info.management_key){errors.push('missing fixture authorization');return route.abort()}
      const api=dest.pathname.slice(prefix.length);requests.push(api);
      if(api==='/login/accounts'){
        const payload = await (await route.fetch()).json();
        const first = payload.items.find(row => row.id !== 'fixture-enabled');
        first.email = 'long.' + 'x'.repeat(160) + '@example.test';
        return route.fulfill({json:payload});
      }
      if(api==='/targets' && extendDirectory){
        const payload = await (await route.fetch()).json();
        payload.items.push({...payload.items[0],auth_id:'fixture-added',auth_index:'added',identity_version:'synthetic-added'});
        payload.total++;
        return route.fulfill({json:payload});
      }
      if(api==='/rules'){
        const offset=Number(dest.searchParams.get('offset')),limit=Number(dest.searchParams.get('limit'));
        assert(limit>0&&limit<=100);
        return route.fulfill({json:{offset,limit,total:rules.length,items:rules.slice(offset,offset+limit)}});
      }
      return route.continue();
    });
    const page = await context.newPage();
    await page.clock.install();
    page.setDefaultTimeout(8000);
    page.on('pageerror',e=>errors.push(e.message));
    await page.goto(url.origin+'/#operations');
    await page.locator('[data-rule-run=item-0]:enabled').waitFor();
    const patch=await patchCheck(page);
    const list=page.locator('#rules-list'), query=page.locator('#rule-search');
    await page.locator('[data-rule-select=item-0]').focus();
    await page.keyboard.press('End');
    assert.equal(await page.evaluate(()=>document.activeElement.dataset.ruleSelect),'item-999');
    await page.keyboard.press('Home');
    assert.equal(await page.evaluate(()=>document.activeElement.dataset.ruleSelect),'item-0');
    await page.locator('[data-rule-run=item-0]').focus();
    await page.keyboard.press('Tab');
    assert.equal(await page.evaluate(()=>document.activeElement.dataset.ruleSelect),'item-1');
    await page.keyboard.press('Shift+Tab');
    assert.equal(await page.evaluate(()=>document.activeElement.dataset.ruleRun),'item-0');
    await query.focus();
    const traversal=await list.evaluate(async list=>{
      const visited=new Set();let peak=0;
      for(let i=0;i<1500;i++){
        const cards=[...list.querySelectorAll('article')];
        peak=Math.max(peak,cards.length);
        for(const card of cards){
          if(card.getAttribute('aria-setsize')!=='1000')throw Error('missing accessible total');
          const id=card.querySelector('[data-rule-select]').dataset.ruleSelect;
          if(id!=='item-'+(Number(card.getAttribute('aria-posinset'))-1))throw Error('wrong position');
          visited.add(id);
        }
        if(list.scrollTop+list.clientHeight>=list.scrollHeight-1)break;
        list.scrollTop+=list.clientHeight;
        list.dispatchEvent(new Event('scroll'));
      }
      return {visits:visited.size,peak,end:visited.has('item-999')};
    });
    assert.equal(traversal.visits,1000);assert(traversal.peak<=48&&traversal.end);
    await query.dispatchEvent('compositionstart');
    await query.evaluate(input=>{input.value='合成规则 999';input.dispatchEvent(new InputEvent('input',{isComposing:true,bubbles:true}))});
    assert.equal(await page.locator('#rule-summary').textContent(),'显示 1000 / 1000 条规则');
    await query.dispatchEvent('compositionend');
    assert.equal(await page.locator('#rule-summary').textContent(),'显示 1 / 1000 条规则');
    await page.locator('#rule-filter').selectOption('timed');
    assert.equal(await page.locator('[data-rule-select=item-999]').count(),1);
    await page.locator('#rule-filter').selectOption('all');
    await query.fill('');
    await list.evaluate(list=>list.scrollTop=list.scrollHeight/2);
    await paint(page);
    const anchor=await list.evaluate(list=>{
      const bounds=list.getBoundingClientRect();
      const first=[...list.querySelectorAll('article')].find(row=>{
        const box=row.getBoundingClientRect();
        return box.bottom>bounds.top+1 && box.top<bounds.bottom-1;
      });
      if (!first) throw Error('No visible rule after two browser frames');
      return {id:first.querySelector('button').dataset.ruleSelect,y:first.getBoundingClientRect().top};
    });
    rules.unshift({...rules[0],id:'prepended',name:'插入'});
    await page.locator('#refresh').click();
    await page.locator('#refresh:not([aria-busy])').waitFor();
    await paint(page);
    const card=page.locator('[data-rule-select="'+anchor.id+'"]').locator('xpath=ancestor::article');
    const movement=Math.abs((await card.boundingBox()).y-anchor.y);
    assert(movement<2,'reading anchor moved '+movement);
    const edit=card.locator('[data-rule-edit]');
    await edit.click();await page.locator('#rule-dialog[open]').waitFor();
    await list.evaluate(list=>list.scrollTop=0);await paint(page);
    assert.equal(await edit.count(),1);
    await page.keyboard.press('Escape');
    await page.locator('#rule-dialog[open]').waitFor({state:'detached'});
    assert(await edit.evaluate(button=>button===document.activeElement));
    await page.locator('[data-page=login]').click();await page.locator('#account-import-open:enabled').waitFor();
    const input=page.locator('#account-search');
    const ids=()=>page.locator('[data-account-row]').evaluateAll(rows=>rows.map(row=>row.dataset.accountRow));
    const before=await ids();assert(before.length>1);
    assert.deepEqual(await page.locator('.account-table th').allTextContents(),['账号','CPA 状态','最近操作','操作']);
    const longRow=page.locator('[data-account-row]').filter({hasText:'long.xxx'}).first();
    for (const width of [1440,801,800,390,320,1440]) {
      await page.setViewportSize({width,height:900});
      await paint(page);
      const row = await longRow.evaluate(el => {
        const controls=[...el.querySelectorAll('.account-row-actions button')], rects=controls.map(b=>b.getBoundingClientRect());
        const groups = [...el.querySelectorAll('.account-row-actions > div')].map(g=>[...g.querySelectorAll('button')].map(b=>b.dataset.accountAction));
        const visible=rects.every((a,i)=>a.left>=0&&a.right<=innerWidth+1&&a.width>0&&a.height>0&&
          rects.every((b,j)=>i===j||Math.min(a.right,b.right)<=Math.max(a.left,b.left)+1||Math.min(a.bottom,b.bottom)<=Math.max(a.top,b.top)+1));
        return {groups,display:getComputedStyle(el).display,visible,cells:el.cells.length};
      });
      assert.deepEqual(row,{groups:[['start','reset_totp','delete'],['upload','logs','more']],display:width>800?'table-row':'grid',visible:true,cells:4});
    }
    const more=longRow.locator('[data-account-action=more]');
    await more.click();
    await page.locator('#account-actions-menu:popover-open').waitFor();
    assert.deepEqual(await page.locator('#account-actions-menu button').allTextContents(),['账号资料','查看历史记录','巡检此账号','退出所有设备']);
    await page.keyboard.press('Escape');
    await page.locator('#account-actions-menu').waitFor({state:'hidden'});
    assert(await more.evaluate(el=>el===document.activeElement));
    await input.dispatchEvent('compositionstart');
    await input.evaluate(el=>{el.value='fixture-enabled@example.test';el.dispatchEvent(new InputEvent('input',{isComposing:true,bubbles:true}))});
    assert.deepEqual(await ids(),before);
    await input.dispatchEvent('compositionend');
    assert.deepEqual(await ids(),['fixture-enabled']);
    await page.locator('#account-import-open').click();
    await page.keyboard.press('Escape');await page.locator('#account-import-dialog').waitFor({state:'hidden'});
    assert(await page.locator('#account-import-open').evaluate(button=>button===document.activeElement));
    await page.locator('[data-page=manual]').click();
    await page.locator('#target').selectOption('fixture-quality-primary');
    await page.locator('#reasoning').selectOption('high');
    await page.locator('#prompt').fill('测试草稿');
    await page.locator('#prompt').focus();
    await page.evaluate(()=>document.documentElement.setAttribute('data-theme','dark'));
    assert(await page.locator('#prompt').evaluate(field=>field.value==='测试草稿' && field===document.activeElement));
    for (const area of ['operations','login','operations','manual']) {
      await page.locator('[data-page='+area+']').click();
      await page.locator('#page-'+area).waitFor();
    }
    assert.equal(await page.locator('#reasoning').inputValue(),'high');
    assert.equal(await page.locator('#prompt').inputValue(),'测试草稿');
    const opened=await page.locator('#target').evaluate(field=>field.options.length);
    assert.equal(opened,5);
    const target = page.locator('#target');
    // Headless macOS closes the native menu after one frame. Record the real
    // opening, then hold only the :open predicate through an asynchronous GET.
    await target.evaluate(select=>{
      select.addEventListener('click',()=>{
        select.openedAtClick = select.matches(':open');
        const matches = select.matches.bind(select);
        select.matches = selector => selector === ':open' || matches(selector);
        select.addEventListener('keydown', event => {
          if(event.key === 'Escape') delete select.matches;
        },{once:true});
      },{once:true});
    });
    await target.click();
    assert(await target.evaluate(select=>select.openedAtClick),'native picker did not open');
    extendDirectory = true;
    const refreshed = page.waitForResponse(r => new URL(r.url()).pathname === prefix + '/targets');
    await page.evaluate(() => document.getElementById('refresh').click());
    await refreshed;
    await page.locator('#refresh:not([aria-busy])').waitFor();
    await paint(page);
    assert(await target.evaluate(select => select.matches(':open') && select.options.length === 5));
    await page.keyboard.press('Escape');
    await page.locator('#target option[value=fixture-added]').waitFor({state:'attached'});
    assert.equal(await target.inputValue(),'fixture-quality-primary');
    assert.equal(await page.locator('#reasoning').inputValue(),'high');
    assert.equal(await page.locator('#prompt').inputValue(),'测试草稿');
    const reads=requests.length;
    await page.evaluate(()=>window.dispatchEvent(new PageTransitionEvent('pagehide',{persisted:false})));
    await page.clock.fastForward(120000);
    assert.equal(requests.length,reads,'a closed workspace issued additional reads');
    assert.deepEqual(errors,[]);
    console.log(JSON.stringify({browser:browser.version(),patch,traversal,movement,keyboard:true,ime:true,stableDraft:true,pickerEscWithSimulatedHold:true,accountLayout:true,restoredFocus:true,afterCloseReads:requests.length-reads,writes:0,errors}));
    await context.close();
  }finally{await browser?.close();child.kill('SIGTERM');await stopped}
}
main().catch(e=>{console.error(e);process.exitCode=1});
