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

// Presentation facts are shared by the evidence, receipt and task readers.
export const active = (run) => ['queued', 'preflight', 'running', 'cancelling'].includes(run?.status);
export const retainedPauseLabel = '历史独立质量暂停归属已保留';

export const statusLabels = {
  unavailable: '记录不可用',
  queued: '排队中',
  running: '执行中',
  completed: '已完成',
  complete: '已完成',
  success: '完成',
  succeeded: '完成',
  failed: '执行失败',
  error: '执行失败',
  cancelled: '已取消',
  canceling: '正在取消',
  cancelling: '正在取消',
  interrupted: '已中断',
  detecting: '检测中',
  awaiting_release: '等待人工解除',
  credential_update_pending: '等待凭证更新',
  credential_update_failed: '等待重新授权成功',
  credential_write_unknown: '凭证写入待核对',
  credential_identity_conflict: '授权条目身份待核对',
  credential_paused: '凭证已质量暂停',
  blocked: '受阻',
  skipped: '未执行',
  pending: '等待中',
  observe_only: '仅检测',
  credential_suspended: 'CPA 已停用凭证',
  credential_kept_disabled: '保持停用',
  credential_removed: '已移除凭证',
  credential_restored: '整轮通过，已恢复',
  policy_check_pending: '正在核对处置条件', policy_check_interrupted: '处置核对已中断',
  credential_action_uncertain: '处置结果待核对',
  credential_action_attention: '凭证处置待核对',
  insufficient_evidence: '整轮判定依据不足，未处理凭证',
  catalog_action_unconfirmed: '目录或凭证资格未能再次确认，未执行处置',
  credential_changed: '凭证已变更，未处理',
  provider_config_conflict: '提供商配置已变化，本次写入已终止',
  management_session_required: '后台管理授权待就绪',
  disable_pending: '正在由 CPA 停用凭证',
  delete_pending: '正在移除凭证',
  restore_pending: '正在恢复凭证',
  paused: '凭证已质量暂停',
  released: '已释放',
  conflict: '归属冲突',
  none: '无动作',
  not_applicable: '不适用',
  refused: '模型拒答',
  incomplete: '回答不完整',
  empty: '空回答',
};
export const outputTokenLimitReason = 'response output token limit reached';
const reasonLabels = {
  provider_targets_excluded: '供应商检测已关闭，本次规则检测已停止。',
  'blocked: provider targets are excluded from quality operations': '质量运维已关闭供应商检测。',
  'blocked: provider target is unavailable': '供应商路由当前不可用，请核对 CPA 配置。',
  'blocked: provider model is not registered': '供应商未注册所选模型。',
  cancelled: '测试已取消',
  'context canceled': '测试已取消',
  queue_full: '队列容量不足，本轮未入队。',
  budget_exhausted: '历史任务的调用预算不足，原记录未区分次数或 token 限额。',
  token_budget_exhausted: '历史任务受当日 token 额度限制，这次模型调用未发出。',
  'storage_limit: retention or archival required': '插件存储达到容量上限，后续调用已停止。已记录的样本可在历史中查看，请清理或归档历史后再提交。',
  official_host_evidence_unavailable: '当前宿主未提供可验证的最终执行条件，本次结果仅供观察。',
  retained_pause_unverified: '历史暂停归属待核对',
  management_probe_not_business_payload: '本次使用 CPA 管理接口检测指定凭证。',
  configuration_pinned_probe: '按已核实的提供商配置定向探测。',
  'exact answer': '回答与标准答案一致',
  'integer differs from frozen reference': '回答与标准答案不一致',
  'manual assessment required': '需要人工评审',
  'answer is not exactly one integer': '回答不符合仅输出一个整数的格式，无法判定',
  'invalid integer': '整数格式无效，无法判定',
  'refusal is not quality evidence': '模型拒答，不作为答题质量失败证据',
  'missing or truncated completion': '回答未完整结束或已截断，不作为答题质量失败证据',
  'response limit exceeded': '响应数据超过采集上限，本次接收已停止。',
  'output limit exceeded': '回答正文超过输出上限，本次接收已停止。',
  'response answer limit exceeded': '回答正文超过输出上限，本次接收已停止。',
  'response frame limit exceeded': '单个响应帧超过采集上限，本次接收已停止。',
  'response transport limit exceeded': '流式响应累计数据超过传输上限，本次接收已停止。',
  [outputTokenLimitReason]: '回答达到输出 token 上限，未能完整生成。',
  'incomplete SSE frame': '流式响应在单帧接收完成前结束，回答可能不完整。',
  'premature stream EOF': '流式响应提前结束，未确认回答完整完成。',
  'judge budget exhausted': '历史任务的独立判题预算不足，具体限额未记录，无法判定。',
  judge_token_budget_exhausted: '历史任务受当日 token 额度限制，独立判题调用未发出。',
  'judge execution failed': '独立判题执行失败，无法判定',
  'invalid judge JSON': '独立判题未返回有效 JSON，无法判定',
  'judge must return an object': '独立判题未返回 JSON 对象，无法判定',
  'invalid key': '独立判题返回的字段名无效，无法判定',
  'duplicate or unexpected judge field': '独立判题返回重复或未约定字段，无法判定',
  'judge fields must be strings': '独立判题返回的字段类型无效，无法判定',
  'invalid judge object': '独立判题返回的对象不完整，无法判定',
  'extra judge output': '独立判题包含额外输出，无法判定',
  'invalid judge verdict': '独立判题结论格式无效，无法判定',
  'all selected models explicitly failed complete comparable rounds; manual release required': '所有选定模型在完整、可比较的连续轮次中明确答错，须人工解除暂停',
};
export function reasonLabel(reason) {
  if (reasonLabels[reason]) return reasonLabels[reason];
  if (typeof reason === 'string' && /(?:^|:\s*)(?:context deadline exceeded|i\/o timeout|net\/http: timeout awaiting response headers|Client\.Timeout exceeded while awaiting headers)(?:$|\s*\()/.test(reason)) {
    return '请求超时，本次接收已停止。';
  }
  return reason || '未提供说明';
}
export function manualIssueLabel(reason) {
  const message = reason?.replace(/^blocked:\s*/, '');
  if (message?.endsWith('，CPA 当前仍停用此凭证。')) return 'CPA 当前仍停用此凭证，无法开始智商测试。';
  if (message?.endsWith('，凭证已按错误策略停用。') || message === 'credential already disabled by error policy' ||
      message === '凭证存在未解除的处置记录，请在质量运维中核对。') {
    return '当前凭证状态尚未确认，无法开始智商测试。请刷新后重试。';
  }
  if (message === '凭证的处置记录在测试提交后发生了变化，请重新核对。') return '测试提交后凭证状态已变化，请刷新后重试。';
  if (['CPA 当前凭证与原错误处置记录的身份不一致，请核对账号。', 'CPA 当前账号标识与原错误处置记录不一致，请核对账号。',
    '无法确认刷新后的凭证仍属于原账号，请在质量运维中核对。'].includes(message)) {
    return '无法确认所选凭证的账号身份，请核对账号后重试。';
  }
  return reasonLabel(message);
}
