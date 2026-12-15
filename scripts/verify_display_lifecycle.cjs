'use strict';
// Only a private, memory-only fixture is allowed to serve these delayed reads.
const assert = require('node:assert/strict');
const path = require('node:path');
const { once } = require('node:events');
const { spawn } = require('node:child_process');
const { createInterface } = require('node:readline');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || 'playwright');
const prefix = '/v0/management/plugins/credential-ops';
const old = '迟到的快照', recent = '重新核实后';
const paint = frame => frame.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
const active = (frame, page) => frame.locator('[data-page="' + page + '"][aria-current=page]').waitFor();
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
async function until(test) {
  const deadline = Date.now() + 1800;
  while (Date.now() < deadline && !test()) await sleep(20);
}
async function hideFrame(page, hide) {
  return page.evaluate(hide => {
    const el = document.getElementById('fixture-plugin');
    const child = el.contentWindow;
    return new Promise(resolve => {
      const observer = new child.IntersectionObserver(([entry]) => {
        if (entry.isIntersecting === hide) return;
        observer.disconnect();
        resolve(child.document.hidden);
      });
      observer.observe(child.document.documentElement);
      el.style.display = hide ? 'none' : '';
    });
  }, hide);
}
const routeName = u => u.pathname.slice(prefix.length) + (u.pathname.endsWith('/runs') ? ':' + u.searchParams.get('source') : '');
// An older rule endpoint can reject view negotiation even while the
// independent background-connection status is temporarily unreadable.
async function legacyEntry(browser,info) {
  const origin = new URL(info.url).origin;
  const context = await browser.newContext({viewport:{width:1440,height:900},locale:'zh-CN',timezoneId:'Asia/Shanghai',reducedMotion:'reduce'});
  const failures = [], rules = [];
  let statusReads = 0;
  try {
    await context.addInitScript(({origin,prefix,value}) => {
      if (location.origin === origin) localStorage.setItem('credential-ops:management-key:' + prefix,value);
    },{origin,prefix,value:info.management_key});
    await context.route('**/*', async route => {
      const req = route.request(), u = new URL(req.url());
      if (u.origin !== origin || req.method() !== 'GET' ||
          u.pathname.startsWith(prefix + '/') && req.headers().authorization !== 'Bearer ' + info.management_key) {
        failures.push('Unexpected request');
        return route.abort();
      }
      if (u.pathname === prefix + '/rules') {
        rules.push(u.search);
        if (u.searchParams.has('view')) return route.fulfill({status:422,json:{code:'unsupported_view'}});
      }
      if (u.pathname === prefix + '/connection') {
        statusReads++;
        return route.fulfill({status:503,json:{code:'unavailable'}});
      }
      return route.continue();
    });
    const page = await context.newPage();
    page.on('pageerror',()=>failures.push('page error'));
    await page.goto(origin + '/#operations');
    await page.waitForFunction(()=>document.querySelector('#rule-count').textContent === '3' &&
      document.querySelector('[data-rule-select]') && document.getElementById('connection-top').dataset.backend === 'stale',
      undefined,{timeout:1600});
    await paint(page.mainFrame());
    assert.equal(await page.locator('#rule-summary').textContent(),'显示 3 / 3 条规则');
    assert.match(await page.locator('#connection-state').textContent(),/待读取/);
    assert.deepEqual(rules,['?limit=100&offset=0&view=rules-v1','?limit=100&offset=0']);
    assert.equal(statusReads,1);
    assert.deepEqual(failures,[]);
    return {name:'legacy-entry',rules:rules.length,statusReads,writes:0};
  } finally { await context.close(); }
}

async function scenario(browser, info, spec) {
  const { page: initial, hold, mode, startup } = spec;
  const embedded = mode === 'iframe';
  const origin = new URL(info.url).origin;
  const context = await browser.newContext({viewport:{width:1440,height:900},locale:'zh-CN',timezoneId:'Asia/Shanghai',reducedMotion:'reduce'});
  const errors = [], calls = [], held = new Set(), returned = new Set();
  let release, phase = startup ? 'delayed' : 'initial';
  const barrier = new Promise(resolve => { release = resolve; });
  await context.addInitScript(({origin,prefix,value}) => {
    if (location.origin !== origin) return;
    localStorage.setItem('credential-ops:management-key:' + prefix, value);
    window.seenStale = false;
    document.addEventListener('DOMContentLoaded', () => {
      new MutationObserver(() => {
        if (document.body.textContent.includes('迟到的快照')) window.seenStale = true;
      }).observe(document.body, {childList:true,subtree:true,characterData:true});
    });
  }, {origin,prefix,value:info.management_key});
  await context.route('**/*', async route => {
    const req = route.request(), u = new URL(req.url());
    if (u.origin !== origin || req.method() !== 'GET') {
      errors.push('Unexpected request');
      return route.abort();
    }
    if (!u.pathname.startsWith(prefix + '/')) return route.continue();
    if (req.headers().authorization !== 'Bearer ' + info.management_key) {
      errors.push('Missing authorization');
      return route.abort();
    }
    const name = routeName(u);
    const delayed = phase === 'delayed' && hold.includes(name) && !held.has(name);
    const marker = delayed ? old : phase === 'return' ? recent : '开工';
    calls.push({name,phase});
    if (!hold.includes(name)) return route.continue();
    let data;
    if (name === '/tasks') {
      data = {items:[{ref:'manual:fixture',summary:marker,status:'completed',kind:'manual_test'}],counts:{active:0,attention:0,total:1},has_more:false};
    } else {
      const response = await route.fetch({maxRedirects:0});
      assert.equal(response.status(), 200);
      data = await response.json();
      if (name === '/rules') data.items[0].name = marker;
      if (name === '/questions') data.items[1].title = marker;
      if (name === '/settings') data.max_models = delayed ? 1 : 8;
      if (name === '/login/accounts') data.items[0].label = marker;
      if (name === '/targets') data.items[0].email = marker + '@example.test';
      if (name === '/runs:manual_test') data.items[0].config.models = [marker];
      if (name === '/runs/detail') data.samples[0].output = marker;
    }
    if (delayed) {
      held.add(name);
      await barrier;
    }
    await route.fulfill({json:data}).catch(() => {});
    if (delayed) returned.add(name);
  });
  const page = await context.newPage();
  page.on('pageerror', () => errors.push('page error'));
  page.setDefaultTimeout(5200);
  try {
    await page.goto(origin + (embedded ? '/embedded.html?page=' : '/#') + initial);
    const frame = embedded ? page.frames().find(f => f !== page.mainFrame()) : page.mainFrame();
    const el = selector => frame.locator(selector);
    await el('body.connected').waitFor();
    if (!startup) {
      await el({login:'#account-import-open:enabled',manual:'#question option[value=logic-candy]',operations:'[data-rule-select]',tasks:'.task-row'}[initial]).first().waitFor({state:'attached'});
      await paint(frame);
      phase = 'delayed';
      if (spec.detail) {
        await el('[data-manual-view=history]').first().click();
        await el('[data-run=fixture-run-correct]').click();
      } else await el('#refresh').click();
    }
    await until(() => held.size === hold.length);
    assert.deepEqual([...held].sort(), [...hold].sort(), 'All old reads must be in flight');
    const start = calls.length;
    if (mode === 'iframe') assert.equal(await hideFrame(page, true), false);
    if (mode === 'offline') await context.setOffline(true);
    if (mode === 'persist') await frame.evaluate(() => dispatchEvent(new PageTransitionEvent('pagehide',{persisted:true})));
    if (mode === 'route') {
      const away = initial === 'manual' ? 'operations' : 'manual';
      await el('[data-page=' + away + ']').click();
      await active(frame,away);
      if (away === 'manual') await el('#target option[value=fixture-quality-primary]').waitFor({state:'attached'});
      else await el('[data-rule-select]').first().waitFor();
    }
    if (spec.hiddenDelivery) {
      release();
      await until(() => returned.size === hold.length);
      await sleep(75);
      assert.equal(calls.length, start, 'No follow-up reads on an invisible surface');
      assert.equal(await frame.evaluate(() => seenStale), false, 'A hidden view accepted stale data');
    }
    phase = 'return';
    if (mode === 'iframe') await hideFrame(page, false);
    if (mode === 'offline') await context.setOffline(false);
    if (mode === 'persist') await frame.evaluate(() => dispatchEvent(new PageTransitionEvent('pageshow',{persisted:true})));
    if (mode === 'route') {
      if (initial === 'tasks') await frame.evaluate(() => { location.hash = 'tasks'; });
      else await el('[data-page=' + initial + ']').click();
    }
    if (initial !== 'tasks') await active(frame,initial);
    else await el('#page-tasks').waitFor();
    const needs = spec.needs || hold;
    const complete = () => needs.every(name => calls.slice(start).some(call => call.name === name));
    await until(complete);
    assert.ok(complete(), 'Missing a new independent read on return: ' + needs.filter(name => !calls.slice(start).some(call => call.name === name)));
    for (const selector of spec.updated || []) await el(selector).filter({hasText:recent}).first().waitFor({state:'attached'});
    release();
    await until(() => returned.size === hold.length);
    assert.equal(returned.size,hold.length);
    await paint(frame);
    assert.equal(await frame.evaluate(() => seenStale),false,'An obsolete response replaced the current projection');
    if (spec.detail) {
      assert.ok(await el('[data-manual-view=results][aria-current=page]').count());
      assert.match(await el('#run-frozen-data').textContent(),/fixture-run-correct/);
    }
    assert.deepEqual(errors,[]);
    for (const name of needs) {
      assert.equal(calls.slice(start).filter(call => call.name === name).length,1,'One read per missing dependency: ' + name);
    }
    return {name:spec.name, reads:calls.length, reloaded:needs, staleObserved:false, writes:0};
  } finally { release(); await context.close(); }
}
const manual = ['/questions','/runs:manual_test'];
const cases = [
  {name:'manual-loading',page:'manual',mode:'route',startup:true,hold:manual,updated:['#history-list']},
  {name:'operations-refresh',page:'operations',mode:'route',hold:['/rules','/settings','/metrics'],updated:['#rules-list']},
  {name:'manual-hidden',page:'manual',mode:'iframe',hold:manual,hiddenDelivery:true,updated:['#history-list','#question']},
  {name:'account-hidden',page:'login',mode:'iframe',hold:['/login/accounts'],hiddenDelivery:true,updated:['#account-list']},
  {name:'manual-offline',page:'manual',mode:'offline',hold:manual,updated:['#history-list','#question']},
  {name:'manual-bfcache',page:'manual',mode:'persist',hold:manual,updated:['#history-list','#question']},
  {name:'tasks-resume',page:'tasks',mode:'persist',hold:['/tasks'],updated:['#tasks-list']},
  {name:'tasks-return',page:'tasks',mode:'route',hold:['/tasks'],updated:['#tasks-list']},
  {name:'history-detail',page:'manual',mode:'route',detail:true,hold:['/runs/detail'],updated:['#sample-list']},
];
(async () => {
  const child = spawn(process.execPath, [path.resolve('scripts/login_ui_fixture.cjs')], {stdio:['ignore','pipe','inherit']});
  const stopped = once(child,'exit');
  let browser;
  try {
    const [line] = await once(createInterface({input:child.stdout}),'line');
    const info = JSON.parse(line), url = new URL(info.url);
    assert.equal(info.fixture,'synthetic-plugin-ui'); assert.equal(info.pid,child.pid); assert.equal(info.model_execution,'disabled');
    assert.equal(url.hostname,'127.0.0.1'); assert.equal(url.protocol,'http:'); assert.ok(!['8317','8318'].includes(url.port));
    browser = await chromium.launch({executablePath:process.env.CHROME_PATH,args:['--disable-background-networking']});
    let failed = 0;
    if (!process.env.UI_SCENARIO || process.env.UI_SCENARIO === 'legacy-entry') console.log(JSON.stringify(await legacyEntry(browser,info)));
    for (const spec of cases) {
      if (process.env.UI_SCENARIO && process.env.UI_SCENARIO !== spec.name) continue;
      try { console.log(JSON.stringify(await scenario(browser,info,spec))); }
      catch (error) { failed++; console.error(spec.name,error.message); }
    }
    assert.equal(failed,0,'Display lifecycle failures');
  } finally { await browser?.close(); child.kill('SIGTERM'); await stopped; }
})().catch(error => { console.error(error); process.exitCode = 1; });
