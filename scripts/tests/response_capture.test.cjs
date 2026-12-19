const test = require('node:test');
const assert = require('node:assert/strict');

const capture = {
  id: 'a'.repeat(32), source: 'provider', format: 'sse', http_status: 200,
  received_bytes: 2048, stored_bytes: 900, read_incomplete: true, truncated: true, redacted: true,
};
const sample = { model: 'fixture', index: 0, execution_status: 'failed', response_capture: capture };

test('capture metadata distinguishes data boundaries and incomplete reads from retention limits', async () => {
  const { responseSummary } = await import('../../plugin/ui/view.js');
  assert.match(responseSummary(capture), /供应商直连响应.*SSE.*HTTP 200.*读取 2,048 字节.*留存 900 字节.*读取中断.*仅保存部分内容.*已脱敏/);
  assert.match(responseSummary({ ...capture, source: 'management', format: 'json' }), /CPA 管理接口.*JSON/);
  const host = responseSummary({ ...capture, source: 'host', format: 'chunks' });
  assert.match(host, /CPA.*回调.*拼接/);
  assert.doesNotMatch(host, /直连/);
});

test('manual, quality and control samples open their own captures despite repeated ordinals and pruning', async () => {
  const { renderRunEvidence, renderQualityDetail, renderSampleEvidence } = await import('../../plugin/ui/view.js');
  const another = id => ({ ...sample, response_capture: { ...capture, id: id.repeat(32) } });
  const run = {
    id: 'fixture', status: 'completed', source: 'scheduled_probe', pruned_samples: 1,
    config: { samples: 1, models: ['fixture'], judge: { mode: 'manual' } },
    samples: [sample, another('b')], controls: [another('c')],
  };
  const before = JSON.stringify(run);
  for (const html of [renderQualityDetail(run, []), renderRunEvidence({ ...run, source: 'manual_test' }).samplesHTML]) {
    assert.deepEqual([...html.matchAll(/data-response-ref="([a-f0-9]+)"/g)].map(match => match[1]), ['a', 'b', 'c'].map(c => c.repeat(32)));
    assert.match(html, /本次没有保存回答正文/);
  }
  const evidence = renderSampleEvidence({ ...sample, output: 'EXTRACTED_ANSWER', response_capture: {
    ...capture, diagnostic: '<img src=x onerror=alert(1)>',
  } });
  assert.match(evidence, /查看原始响应/);
  assert.match(evidence, /样本记录 JSON/);
  assert.match(evidence, /&lt;img/);
  assert.doesNotMatch(evidence, /原始 JSON|<img|EXTRACTED_ANSWER/);
  assert.equal(JSON.stringify(run), before);
});

test('old, omitted and unsafe capture references cannot open an unrelated response', async () => {
  const { renderSampleEvidence } = await import('../../plugin/ui/view.js');
  for (const [unavailable, explanation] of Object.entries({
    sensitive: '敏感内容', binary: '非文本', empty: '未读取到响应正文', capacity: '存储上限', unverified: '无法核实',
  })) {
    const result = renderSampleEvidence({ ...sample, response_capture: { ...capture, unavailable } });
    assert.match(result, new RegExp(explanation));
    assert.doesNotMatch(result, /data-response-ref/);
  }
  const old = renderSampleEvidence({ execution_status: 'failed' });
  assert.match(old, /未保存原始响应，无法补录/);
  assert.doesNotMatch(old, /data-response-ref|未返回/);
  assert.doesNotMatch(renderSampleEvidence({ execution_status: 'running' }), /无法补录/);
  const invalid = renderSampleEvidence({ ...sample, response_capture: { id: '"><img src=x>', source: 'constructor', format: 'toString' } });
  assert.doesNotMatch(invalid, /data-response-ref|<img|\[native code\]/);
});
