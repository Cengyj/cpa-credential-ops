// Exercise the real UI against a read-only synthetic CPA with isolated response bodies.
const assert = require('node:assert/strict');
const fs = require('node:fs/promises');
const path = require('node:path');
const { once } = require('node:events');
const { spawn } = require('node:child_process');
const { createInterface } = require('node:readline');
const { chromium } = require(process.env.PLAYWRIGHT_MODULE || '/Users/ceng/.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');

const stream = 'event: response.output_text.delta\r\ndata: ' + JSON.stringify({
  delta: '上游文本 21 🍬 </pre><strong>纯文本</strong><script>window.fixtureMarkupExecuted = true</script>',
  trace: 'raw-stream-only-' + 'a'.repeat(500),
}) + '\r\n\r\n';
const controlBody = '{"type":"callback","value":"raw-control-only"}\n';
const manualBody = '{"id":"raw-provider-only","choices":[{"message":{"content":"21"}}]}\n';

function capture(letter, source, format, body, extra = {}) {
  const bytes = Buffer.byteLength(body);
  return { id: letter.repeat(32), source, format, received_bytes: bytes, stored_bytes: bytes, ...extra };
}
const partial = capture('a', 'management', 'sse', stream, {
  http_status: 200, received_bytes: 1024, read_incomplete: true, truncated: true, redacted: true,
  diagnostic: '未收到可核实的完整最终回答。',
});
const removed = capture('b', 'provider', 'text', 'expired');
const control = capture('c', 'host', 'chunks', controlBody);
const normal = capture('d', 'provider', 'json', manualBody, { http_status: 200 });
const empty = { source: 'host', format: 'chunks', received_bytes: 0, stored_bytes: 0, unavailable: 'empty' };

function sample(index, output, response_capture) {
  return {
    model: 'fixture-reasoner', index, output, response_capture,
    execution_status: output ? 'completed' : 'incomplete', quality_verdict: output ? 'correct' : 'unknown',
    evidence: { requested_model: 'fixture-reasoner', auth_id: 'fixture-quality-primary' },
  };
}
function run(id, manual, samples) {
  return {
    id, source: manual ? 'manual_test' : 'scheduled_probe', status: 'completed', created_at: '2026-11-17T03:05:00Z',
    action_status: manual ? 'not_applicable' : 'insufficient_evidence',
    config: {
      models: ['fixture-reasoner'], samples: samples.length + (manual ? 0 : 1), auth_id: 'fixture-quality-primary',
      rule_id: manual ? '' : 'fixture-rule-observe', judge: { mode: manual ? 'manual' : 'deterministic' },
      question: { id: 'custom', title: '糖果数量', prompt: '糖果总数是多少？', answer: '21' },
    },
    samples, ...(!manual && { pruned_samples: 1, pruned_sample_slots: [{ model: 'fixture-reasoner', index: 0 }],
      controls: [sample(1, '21', control)] }),
  };
}
const quality = run('fixture-run-observation', false, [
  sample(1, '', partial), sample(2, '旧记录'), sample(3, '', empty), sample(4, '', removed),
]);
const manual = run('fixture-run-complete', true, [sample(0, '21', normal)]);

async function main() {
  const fixture = spawn(process.execPath, [path.join(__dirname, 'login_ui_fixture.cjs')], { stdio: ['ignore', 'pipe', 'inherit'] });
  const closed = once(fixture, 'exit');
  let browser, release;
  try {
    const [line] = await once(createInterface({ input: fixture.stdout }), 'line');
    const { url, management_key, pid, model_execution } = JSON.parse(line);
    const { origin, hostname, port } = new URL(url);
    assert.equal(pid, fixture.pid);
    assert.equal(model_execution, 'disabled');
    assert.equal(hostname, '127.0.0.1');
    assert(!['8317', '8318'].includes(port));
    browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' });
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, reducedMotion: 'reduce' });
    const page = await context.newPage();
    page.setDefaultTimeout(6000);
    const errors = [], reads = [];
    const endpoint = '/v0/management/plugins/credential-ops/runs/';
    const bodies = new Map([[partial.id, stream], [control.id, controlBody], [normal.id, manualBody]]);
    let hold, manualReads = 0;
    page.on('pageerror', error => errors.push(error.message));
    await context.route('**/*', async route => {
      const request = route.request();
      const { origin: target, pathname, searchParams } = new URL(request.url());
      if (target !== origin || request.method() !== 'GET') {
        errors.push('Unexpected network request: ' + request.method() + ' ' + pathname);
        return route.abort();
      }
      const id = searchParams.get('id');
      const record = [quality, manual].find(item => item.id === id);
      if (pathname === endpoint + 'detail' && record) return route.fulfill({ json: record });
      if (pathname !== endpoint + 'response') return route.continue();
      const ref = searchParams.get('ref');
      const capture = [...(record?.samples || []), ...(record?.controls || [])].find(s => s.response_capture?.id === ref)?.response_capture;
      if (!ref || !capture || searchParams.size !== 2 || request.headers().authorization !== 'Bearer ' + management_key) {
        errors.push('Invalid response request or authorization');
        return route.abort();
      }
      reads.push(ref);
      if (ref === removed.id) return route.fulfill({ status: 404, json: { code: 'not_found' } });
      if (ref === partial.id && hold) await hold;
      const json = { run_id: id, capture, body: bodies.get(ref) };
      if (ref === normal.id) {
        manualReads++;
        if (manualReads === 1) return route.fulfill({ json: { ...json, run_id: quality.id } });
        if (manualReads === 2) return route.fulfill({ json: { ...json, capture: partial } });
        if (manualReads === 3) return route.fulfill({ status: 503, json: { code: 'storage_unavailable' } });
      }
      return route.fulfill({ json });
    });
    const body = page.locator('#response-body');
    const dialog = page.locator('#response-dialog');
    const close = async () => {
      await page.click('[data-close=response-dialog]');
      await dialog.waitFor({ state: 'hidden' });
      assert.equal(await body.textContent(), '');
      assert(await page.locator('#response-download').isHidden());
    };
    const open = async (scope, meta) => page.click(scope + ' [data-response-ref="' + meta.id + '"]');
    const download = async (selector, filename) => {
      const pending = page.waitForEvent('download');
      await page.click(selector);
      const file = await pending;
      assert.equal(file.suggestedFilename(), filename);
      return fs.readFile(await file.path(), 'utf8');
    };
    const verifyExport = async (selector, record) => {
      const text = await download(selector, 'credential-ops-' + record.id + '.json');
      assert.doesNotMatch(text, /raw-(stream|control|provider)-only/);
      assert.deepEqual(JSON.parse(text).samples, JSON.parse(JSON.stringify(record.samples)));
    };
    await page.goto(url);
    await page.click('#login-connect');
    await page.fill('#management-key', management_key);
    await page.click('#connection-form button[type=submit]');
    await page.waitForSelector('body.connected');
    await page.click('[data-page=operations]');
    await page.click('#operations-history [data-run=' + quality.id + ']');
    await page.locator('#quality-detail .sample-actions [data-response-ref]').first().waitFor();
    for (const [index, message] of [[2, /未保存原始响应，无法补录/], [3, /未读取到响应正文/]]) {
      const row = page.locator('#quality-detail .sample[data-sample="' + index + '"]');
      assert.equal(await row.locator('[data-response-ref]').count(), 0);
      await row.locator('[data-evidence-sample]').click();
      assert.match(await page.locator('#evidence-content .response-evidence').innerText(), message);
      assert.equal(await page.locator('#evidence-content [data-response-ref]').count(), 0);
      await page.click('[data-close=evidence-dialog]');
    }
    assert.deepEqual(reads, [], 'No prefetch from history, detail or sample metadata');
    await open('#quality-detail', partial);
    await body.waitFor();
    assert.equal(await body.textContent(), stream);
    assert.equal(await body.locator('*').count(), 0);
    assert.equal(await page.evaluate(() => window.fixtureMarkupExecuted), undefined);
    const summary = await page.locator('#response-summary').innerText();
    for (const label of ['CPA 管理接口', 'SSE', 'HTTP 200', '读取中断', '仅保存部分', '已脱敏', partial.diagnostic]) assert(summary.includes(label), label);
    assert.match(await page.locator('#response-context').innerText(), /样本 2/);
    for (const width of [1440, 320]) {
      await page.setViewportSize({ width, height: 780 });
      assert(await dialog.evaluate(node => [node, node.querySelector('.response-content'), node.querySelector('pre')]
        .every(item => item.scrollWidth <= item.clientWidth + 1)));
    }
    assert.equal(await download('#response-download', 'credential-ops-response-' + partial.id + '.txt'), stream);
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.keyboard.press('Escape');
    await open('#quality-detail', removed);
    await page.locator('#response-status', { hasText: '已清理' }).waitFor();
    assert.equal(await body.textContent(), '');
    for (const selector of ['#response-retry', '#response-body', '#response-download']) assert(await page.locator(selector).isHidden());
    await close();

    // A late reply from the evidence dialog must leave the current control's body intact.
    await page.click('#quality-detail .sample[data-sample="1"]:not(.control-sample) [data-evidence-sample]');
    assert.deepEqual(reads, [partial.id, removed.id]);
    hold = new Promise(resolve => { release = resolve; });
    const isHeld = request => request.url().includes(endpoint + 'response?') && request.url().includes(partial.id);
    const started = page.waitForRequest(isHeld);
    await open('#evidence-content', partial);
    await started;
    await close();
    await page.click('[data-close=evidence-dialog]');
    await page.click('#quality-detail .control-results > summary');
    await page.click('#quality-detail .control-sample > .evidence-section > summary');
    await open('#quality-detail .control-sample', control);
    await body.waitFor();
    assert.match(await page.locator('#response-context').innerText(), /对照样本/);
    assert.match(await page.locator('#response-summary').innerText(), /CPA.*回调/);
    const received = page.waitForResponse(isHeld);
    release();
    await (await received).finished();
    await page.evaluate(() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done))));
    assert.equal(await body.textContent(), controlBody);
    await close();
    await verifyExport('#quality-detail-export', quality);
    await page.click('[data-close=quality-detail]');

    await page.click('[data-page=manual]');
    await page.click('[data-manual-view=history]');
    await page.click('#history-list [data-run=' + manual.id + ']');
    await page.locator('#sample-list [data-response-ref]').waitFor();
    assert.equal(manualReads, 0);
    // Both run and reference must match before a response is displayed or downloadable.
    for (let mismatch = 0; mismatch < 2; mismatch++) {
      await open('#sample-list', normal);
      await page.locator('#response-status', { hasText: '无法核实' }).waitFor();
      assert.equal(await body.textContent(), '');
      assert(await page.locator('#response-download').isHidden());
      await close();
    }
    await open('#sample-list', normal);
    await page.click('#response-retry');
    await body.waitFor();
    assert.equal(await body.textContent(), manualBody);
    assert.match(await page.locator('#response-summary').innerText(), /供应商直连响应.*JSON/);
    await close();
    await verifyExport('#run-export', manual);
    assert.deepEqual(reads, [partial.id, removed.id, partial.id, control.id, normal.id, normal.id, normal.id, normal.id]);
    assert.deepEqual(errors, []);
    console.log('Response capture UI passed: scheduled, control and manual samples, text download, export isolation, late reads and errors.');
  } finally {
    release?.();
    await browser?.close();
    fixture.kill();
    await closed;
  }
}
main().catch(error => { console.error(error); process.exitCode = 1; });
