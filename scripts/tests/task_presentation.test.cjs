const test = require('node:test');
const assert = require('node:assert/strict');

test('completed execution reports failed samples without implying answer quality', async () => {
  const { runExecutionFacts } = await import('../../plugin/ui/run-state.js');
  const facts = runExecutionFacts({ status: 'completed', created_at: '2026-11-28T00:00:00Z', completed_at: '2026-11-28T00:01:15Z',
    config: { models: ['model'], samples: 1 }, samples: [{ execution_status: 'failed', error: 'upstream 500', quality_verdict: 'unknown' }] });
  assert.match(facts.summary, /已结束.*1 项失败/);
  assert.equal(facts.elapsed, 75000); assert.equal(facts.counts.succeeded, 0); assert.equal(facts.tone, 'warn');
  const unjudged = runExecutionFacts({ status: 'completed', samples: [{ execution_status: 'completed', quality_verdict: 'unknown' }] });
  assert.match(unjudged.summary, /1 项取得回答/); assert.doesNotMatch(unjudged.summary, /正确|通过|成功/);
});

test('execution time and missing progress are never fabricated', async () => {
  const { runExecutionFacts, elapsedLabel } = await import('../../plugin/ui/run-state.js');
  assert.equal(runExecutionFacts({ status: 'completed', created_at: '2026-11-28T00:00:00Z' }).elapsed, null);
  assert.equal(runExecutionFacts({ status: 'completed', created_at: '2026-11-28T00:00:00Z', completed_at: '2026-11-27T00:00:00Z' }).elapsed, null);
  const cancelled = runExecutionFacts({ status: 'cancelling', created_at: '2026-11-28T00:00:00Z' }, Date.parse('2026-11-28T00:02:00Z'));
  assert.equal(elapsedLabel(cancelled.elapsed), '2 分 0 秒'); assert.equal(cancelled.planned, 0);
  assert.match(cancelled.stage, /可能仍在结束/);
});

test('cancelled samples count as ended and do not increase execution failures', async () => {
  const { runExecutionFacts } = await import('../../plugin/ui/run-state.js');
  const facts = runExecutionFacts({ status: 'cancelled', samples: [
    { execution_status: 'completed' }, { execution_status: 'cancelled', error: 'context canceled' },
  ] });
  assert.equal(facts.completed, 2);
  assert.deepEqual(facts.counts, { succeeded: 1, failed: 0, unknown: 0, cancelled: 1, pending: 0 });
  assert.match(facts.summary, /1 项取得回答.*1 项取消/);
});

test('task deep links preserve opaque references and restrict original navigation', async () => {
  const { parseWorkspaceRoute, taskDetailHref } = await import('../../plugin/ui/tasks.js');
  assert.equal(parseWorkspaceRoute('#tasks/quality_run%3Aoriginal').ref, 'quality_run:original');
  assert.equal(parseWorkspaceRoute('#manual?run=original').query.get('run'), 'original');
  assert.equal(parseWorkspaceRoute('#tasks/%').ref, '');
  assert.equal(parseWorkspaceRoute('#unknown').page, 'login');
  for (const href of ['javascript:alert(1)', 'https://example.test', '#manual?run=x#other']) assert.equal(taskDetailHref({ href, allowed_actions: ['view'] }), '');
  assert.equal(taskDetailHref({ href: '#manual?run=x', allowed_actions: [] }), '');
  assert.equal(taskDetailHref({ href: '#manual?run=x', allowed_actions: ['view'] }), '#manual?run=x');
});
