/** Execution facts never infer answer correctness from a completed container. */
export function runExecutionFacts(run = {}, now = Date.now()) {
  const pending = ['queued', 'preflight', 'running', 'cancelling'].includes(run.status);
  const counts = { succeeded: 0, failed: 0, unknown: 0, cancelled: 0, pending: 0 };
  for (const sample of run.samples || []) {
    const status = sample.execution_status;
    if (['queued', 'pending', 'running', 'cancelling'].includes(status)) counts.pending++;
    else if (status === 'cancelled') counts.cancelled++;
    else if (status === 'failed' || status === 'error' || sample.error || sample.upstream_condition) counts.failed++;
    else if (status === 'completed') counts.succeeded++;
    else counts.unknown++;
  }
  const completed = counts.succeeded + counts.failed + counts.unknown + counts.cancelled;
  const planned = Number.isSafeInteger(run.config?.samples) && run.config.samples > 0
    ? new Set(run.config.models || []).size * run.config.samples : 0;
  const parts = [counts.succeeded && `${counts.succeeded} 项取得回答`, counts.failed && `${counts.failed} 项失败`,
    counts.unknown && `${counts.unknown} 项未完整执行`, counts.cancelled && `${counts.cancelled} 项取消`].filter(Boolean);
  const state = ({ queued: '排队中', preflight: '核对执行条件', running: '执行中', cancelling: '正在停止',
    completed: '已结束', failed: '执行失败', cancelled: '已取消', interrupted: '执行已中断',
    blocked: '执行受阻', skipped: '未执行', unavailable: '记录不可用' })[run.status] || '状态待核对';
  const start = Date.parse(run.started_at || run.created_at || '');
  const end = pending ? now : Date.parse(run.completed_at || '');
  const elapsed = Number.isFinite(start) && Number.isFinite(end) && end >= start ? end - start : null;
  return { pending, counts, completed, planned, state, elapsed,
    summary: [state, ...parts, !pending && planned > completed && !run.pruned_samples && `${planned - completed} 项未留存完整结果`,
      run.pruned_samples > 0 && `已裁剪 ${run.pruned_samples} 项`].filter(Boolean).join(' · '),
    stage: run.status === 'cancelling' ? '已提出取消请求；已发出的上游请求可能仍在结束中。'
      : run.status === 'queued' ? '已受理，等待后台执行。离开页面不会撤销任务。'
      : run.status === 'running' ? '后台正在等待模型结果。离开页面不影响任务。' : '',
    tone: counts.failed || ['failed', 'interrupted', 'blocked'].includes(run.status) ? 'warn' : 'neutral' };
}

export function elapsedLabel(ms) {
  if (!Number.isFinite(ms) || ms < 0) return '';
  const seconds = Math.floor(ms / 1000);
  if (seconds < 60) return `${seconds} 秒`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)} 分 ${seconds % 60} 秒`;
  return `${Math.floor(seconds / 3600)} 小时 ${Math.floor(seconds % 3600 / 60)} 分`;
}
