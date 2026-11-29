// Relay Chrome's actual requests into this test's network-isolated CPA.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const {spawn} = require('node:child_process');
const {setTimeout: delay} = require('node:timers/promises');
const {chromium} = require(process.env.PLAYWRIGHT_MODULE || '/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');

const proxy = `
import http.client,json,sys,base64
method,path,auth,body=json.load(sys.stdin)
c=http.client.HTTPConnection('127.0.0.1',18379,timeout=12)
c.request(method,path,body.encode('utf-8') if body else None,{'Authorization':auth,'Content-Type':'application/json'})
r=c.getresponse()
print(json.dumps([r.status,dict(r.getheaders()),base64.b64encode(r.read()).decode('ascii')]))
c.close()
`;

function request(container, message) {
  const child = spawn('docker', ['exec', '-i', container, 'python3', '-c', proxy], {stdio:['pipe','pipe','ignore']});
  const bytes = [];
  child.stdout.on('data', chunk => bytes.push(chunk));
  child.stdin.on('error', () => {});
  child.stdin.end(JSON.stringify(message));
  return new Promise((resolve,reject) => {
    child.once('error', reject);
    child.once('close', code => {
      if (code !== 0) return reject(new Error('Isolated host relay failed'));
      try { resolve(JSON.parse(Buffer.concat(bytes).toString())); } catch (e) { reject(e); }
    });
  });
}

async function main() {
  const [phase, container, dir, rule] = process.argv.slice(2);
  assert(/^mq-policy-check-[a-f0-9]{10}-upstream$/.test(container));
  const key = fs.readFileSync(0, 'utf8').trim();
  const base = 'http://127.0.0.1:19391/v0/resource/plugins/credential-ops/index.html';
  const browser = await chromium.launch({executablePath:process.env.CHROME_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'});
  const receipts = [], errors = [], reads = [];
  const checkpoint = name => path.join(dir,'browser-'+name);
  try {
    const pages = [];
    for (let i=0;i<2;i++) {
      const options = {reducedMotion:'reduce',viewport:{width:1280,height:800}};
      if (phase === 'recover') options.storageState = checkpoint('state-'+i);
      const context = await browser.newContext(options);
      await context.route('**/*',async route => {
        const req=route.request(), u=new URL(req.url());
        if (u.origin!==new URL(base).origin || !u.pathname.startsWith('/v0/')) return route.abort();
        try {
          const [status,headers,b64] = await request(container,[req.method(),u.pathname+u.search,
            req.headers().authorization || '',req.postData() || '']);
          const body=Buffer.from(b64,'base64');
          if (req.method()==='DELETE' && u.pathname.endsWith('/rules')) {
            assert.equal(phase,'submit');
            assert.equal(status,202);
            const command=JSON.parse(body), input=req.postDataJSON();
            assert.equal(input.id,rule);
            assert.equal(command.kind,'delete');
            receipts.push(input.idempotency_key);
            if (i===1) return await route.abort('connectionfailed');
          }
          if (req.method()==='GET' && u.pathname.endsWith('/rules/commands')) reads.push(u.searchParams.get('idempotency_key'));
          const kept = Object.fromEntries(Object.entries(headers).filter(([k]) =>
            ['content-type','cache-control','etag','content-security-policy','x-content-type-options'].includes(k.toLowerCase())));
          await route.fulfill({status,headers:kept,body});
        } catch(e) { if (route.request().frame().page().isClosed()) return; errors.push(e.message); await route.abort().catch(()=>{}); }
      });
      const page=await context.newPage();
      page.setDefaultTimeout(20000);
      pages.push(page);
    }
    if (phase==='submit') {
      await Promise.all(pages.map(async page=>{
        await page.goto(base+'#operations');
        await page.click('#connection-open'); await page.fill('#management-key',key); await page.click('#connection-submit');
        await page.click('[data-rule-delete="'+rule+'"]'); await page.locator('#action-dialog[open]').waitFor();
      }));
      fs.writeFileSync(checkpoint('prepared'),'ready');
      const deadline=Date.now()+60000;
      while (!fs.existsSync(checkpoint('submit')) && Date.now()<deadline) await delay(25);
      assert(fs.existsSync(checkpoint('submit')));
      await pages[0].click('#action-confirm');
      await pages[0].locator('.rule-command-progress').waitFor();
      await pages[1].click('#action-confirm');
      await pages[1].locator('#notice').filter({hasText:'受理结果尚未确认'}).waitFor();
      assert.equal(new Set(receipts).size,2);
      for (const [i,page] of pages.entries()) {
        await page.click('[data-page=manual]');
        await page.context().storageState({path:checkpoint('state-'+i)});
        fs.chmodSync(checkpoint('state-'+i),0o600);
      }
      fs.writeFileSync(checkpoint('keys'),JSON.stringify(receipts));
    } else {
      assert.equal(phase,'recover');
      const keys=JSON.parse(fs.readFileSync(checkpoint('keys')));
      await Promise.all(pages.map(async (page,i)=>{
        await page.goto(base+'#operations?command='+encodeURIComponent(keys[i]));
        await page.locator('.rule-command-progress').filter({hasText:'已删除，关联记录已清理'}).waitFor();
        assert.equal(await page.locator('[data-rule-select="'+rule+'"]').count(),0);
      }));
      assert(keys.every(id=>reads.includes(id))); assert.equal(receipts.length,0);
    }
    assert.deepEqual(errors,[]);
  } finally { await browser.close(); }
}
main().catch(e=>{console.error(e);process.exitCode=1;});
