// A synthetic HTTP peer admits one command, then withholds its acknowledgement.
const assert = require('node:assert/strict');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const fs = require('node:fs/promises');
const http = require('node:http');
const path = require('node:path');
const { createInterface } = require('node:readline');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || '/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');

const prefix = '/v0/management/plugins/credential-ops';
function gate() {
  let open;
  const promise = new Promise(resolve => { open = resolve; });
  return { promise, open };
}
function json(res, data) {
  res.writeHead(200, { 'Content-Type': 'application/json' });
  res.end(JSON.stringify(data));
}

async function scenario(browser, fixture, mode, observeBaseline) {
  const upstream = new URL(fixture.url);
  const accepted = gate(), closed = gate();
  const requests = [], receiptKeys = [];
  let held, record, context;
  const server = http.createServer(async (req, res) => {
    const target = new URL(req.url, upstream.origin);
    if (target.pathname === prefix + '/runs' && req.method === 'POST') {
      const chunks = [];
      for await (const chunk of req) chunks.push(chunk);
      const config = JSON.parse(Buffer.concat(chunks));
      requests.push(config.idempotency_key);
      record = { id: 'synthetic-stalled-' + mode, source: 'manual_test', status: 'completed', config,
        created_at: '2026-11-27T08:00:00Z', samples: [] };
      held = res;
      res.once('close', closed.open);
      if (mode === 'partial-body') { res.writeHead(202, { 'Content-Type': 'application/json' }); res.write('{"run_id":'); }
      accepted.open();
      return;
    }
    if (record && target.pathname === prefix + '/runs/detail') {
      const receipt = target.searchParams.get('idempotency_key');
      if (receipt === record.config.idempotency_key) { receiptKeys.push(receipt); return json(res, record); }
      if (target.searchParams.get('id') === record.id) return json(res, record);
    }
    if (req.method !== 'GET') { res.writeHead(405); return res.end(); }
    const proxy = http.get(target, { headers: req.headers }, response => { res.writeHead(response.statusCode, response.headers); response.pipe(res); });
    proxy.on('error', () => { if (!res.headersSent) res.writeHead(502); res.end(); });
  });
  try {
    server.listen(0, '127.0.0.1'); await once(server, 'listening');
    assert(![8317, 8318].includes(server.address().port));
    const origin = 'http://127.0.0.1:' + server.address().port;
    context = await browser.newContext({ reducedMotion: 'reduce' });
    await context.addInitScript(([prefix, key]) => localStorage.setItem('credential-ops:management-key:' + prefix, key), [prefix, fixture.management_key]);
    const page = await context.newPage(); page.setDefaultTimeout(8000);
    await page.goto(origin + '/#manual'); await page.waitForSelector('body.connected');
    await page.selectOption('#target', 'fixture-quality-primary'); await page.selectOption('#models', 'fixture-reasoner');
    await page.selectOption('#question', 'logic-candy');
    await page.clock.install();
    const submit = page.locator('#run-submit');
    await submit.click(); await accepted.promise;
    await page.locator('#manual-config-summary').filter({ hasText: '提交中' }).waitFor();
    const pending = await submit.getAttribute('aria-busy');
    assert.equal(pending, 'true');
    await page.clock.fastForward(61000);
    if (!observeBaseline) await page.waitForURL(url => url.search === '' && url.hash.includes(record.id));
    const result = { phase: mode, advanced_browser_ms: 61000, submit_busy_before: true,
      submit_busy_after: await submit.getAttribute('aria-busy') === 'true', writes: requests.length,
      receipt_reads: receiptKeys.length, lookup_matched_original_id: receiptKeys.length > 0 && receiptKeys.every(id => id === requests[0]),
      task_selected_without_reopening: new URL(page.url()).hash.includes(record.id) };
    assert.equal(requests.length, 1);
    if (observeBaseline) {
      assert.equal(result.receipt_reads, 0);
      assert.equal(result.submit_busy_after, true);
      assert.equal(result.task_selected_without_reopening, false);
      if (mode === 'partial-body') held.end(JSON.stringify(record.id) + '}');
      else { held.writeHead(202, { 'Content-Type': 'application/json' }); held.end(JSON.stringify({ run_id: record.id })); }
      await page.waitForURL(url => url.hash.includes(record.id));
    } else {
      assert(result.lookup_matched_original_id && !result.submit_busy_after);
      await closed.promise;
      await page.reload(); await page.waitForSelector('body.connected');
      await page.locator('#run-frozen-data .run-identifier').filter({ hasText: record.id }).waitFor({ state: 'attached' });
      assert.equal(requests.length, 1);
      result.same_task_after_reload = true; result.write_connection_closed = true;
    }
    return result;
  } finally {
    if (held && !held.destroyed) held.destroy();
    await context?.close();
    if (server.listening) { const done = once(server, 'close'); server.close(); server.closeAllConnections(); await done; }
  }
}

async function main() {
  const observeBaseline = process.argv.includes('--observe-baseline');
  const fixture = spawn(process.execPath, [path.join(__dirname, 'login_ui_fixture.cjs')], { stdio: ['ignore', 'pipe', 'inherit'] });
  const exited = once(fixture, 'exit'); let browser;
  try {
    const [line] = await once(createInterface({ input: fixture.stdout }), 'line');
    const info = JSON.parse(line), url = new URL(info.url);
    assert.equal(url.hostname, '127.0.0.1'); assert(!['8317', '8318'].includes(url.port)); assert.equal(info.pid, fixture.pid);
    browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' });
    const cases = [];
    for (const mode of ['no-headers', 'partial-body']) cases.push(await scenario(browser, info, mode, observeBaseline));
    const result = { level: 'B', version: JSON.parse((await fs.readFile(path.join(__dirname, '../plugin/ui/index.html'), 'utf8')).match(/id="build-info">([^<]+)/)[1]).ui_version,
      synthetic_http: true, external_model_calls: 0, baseline: observeBaseline, cases };
    if (process.env.UI_OUTPUT) await fs.writeFile(path.join(process.env.UI_OUTPUT, 'report.json'), JSON.stringify(result, null, 2) + '\n');
    console.log(JSON.stringify(result));
  } finally { await browser?.close(); fixture.kill(); await exited; }
}
main().catch(error => { console.error(error); process.exitCode = 1; });
