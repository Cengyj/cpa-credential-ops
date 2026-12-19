import { credentialBlock, isCodexSubject, manualDisabledProbe, manualHandlingUncertain,
  manualModelInput, manualModels, ruleTargetType, targetID } from './subjects.js';
import { isDiscarded } from './client.js';

export function manualBinding(target) {
  return { auth_id: targetID(target), provider: target.provider, expected_object_type: ruleTargetType(target), expected_auth_index: target.auth_index,
    ...(target.identity_version ? { expected_identity_version: target.identity_version } : {}) };
}
export function manualBindingProblem(config, target) {
  if (!config.auth_id) return '';
  if (!isCodexSubject(config)) return '智商测试仅支持 Codex 账户或供应商路由。';
  const kind = config.provider_name || config.provider_observation ? 'provider' : config.expected_object_type;
  const index = config.subject_auth_index || config.expected_auth_index;
  if (!['oauth', 'provider'].includes(kind) || !config.provider || !index) return '原测试未记录完整的对象类型与索引，请重新选择测试对象。';
  if (config.expected_object_type && config.expected_object_type !== kind || config.expected_auth_index && config.expected_auth_index !== index)
    return '原测试记录的来源或索引不一致，请重新选择测试对象。';
  const version = config.expected_identity_version || config.identity_version || '';
  if (target && (target.identity_version || '') !== version || config.identity_version && config.identity_version !== version)
    return '原绑定的凭证身份已变化，请重新选择测试对象。';
  if (!target || config.auth_id !== targetID(target) || target.provider !== config.provider ||
    target.auth_index !== index || ruleTargetType(target) !== kind) {
    return kind === 'provider' ? '原绑定的供应商或密钥索引已不可用，请重新选择测试目标。' : '原绑定的凭证或索引已不可用，请重新选择测试目标。';
  }
  return '';
}

export function manualModelInputError(model) {
  if (model !== model.trim() || /[\p{Cc}\p{Cs}]/u.test(model)) return '模型 ID 或别名含有无效字符。';
  const excess = new TextEncoder().encode(model).length - 256;
  return excess > 0 ? `至少删减 ${excess.toLocaleString('zh-CN')} 字节（UTF-8 上限 256）` : '';
}
export function manualModelAllowed(target, model) {
  if (typeof model !== 'string' || !model) return false;
  if (manualModelInput(target)) return !manualModelInputError(model);
  return manualModels(target).includes(model);
}
export const reasoningLabels = { none: '关闭思考', minimal: '最低', low: '低', medium: '中', high: '高', xhigh: '极高', max: '最高', auto: '自动' };
const requestedReasoningLevels = ['minimal', 'low', 'medium', 'high', 'xhigh', 'max'];

// Only project ordinary effort controls. Modes such as Persistent must be
// independently verified by the plugin at admission and before each sample.
function browserThinking(thinking) {
  if (thinking == null) return null;
  if (typeof thinking !== 'object' || Array.isArray(thinking)) return;
  const levels = thinking.levels ?? [];
  if (!Array.isArray(levels) || levels.some(level => typeof level !== 'string')) return;
  return {
    levels: levels.map(level => level.trim().toLowerCase()).filter(Boolean),
    max: Number.isSafeInteger(thinking.max) ? thinking.max : 0,
    zero_allowed: thinking.zero_allowed === true,
    dynamic_allowed: thinking.dynamic_allowed === true,
  };
}

const eligibleOAuth = target => isCodexSubject(target) && ruleTargetType(target) === 'oauth' &&
  target.effective_available === true && !target.manual_disabled && target.runtime_status !== 'disabled';
const missingReasoning = (target, id) => !Object.hasOwn(target.reasoning || {}, id);
export const needsOAuthReasoning = rows => rows.some(target => eligibleOAuth(target) &&
  manualModels(target).some(id => missingReasoning(target, id)));

// host.auth.models supplies registered IDs without capabilities. Keep the raw
// snapshot intact for same_as comparisons and never infer a route from an alias.
export async function withOAuthReasoning(rows, readDefinitions) {
  if (!needsOAuthReasoning(rows)) return rows;
  let catalog;
  try { catalog = await readDefinitions(); }
  catch (error) {
    if (isDiscarded(error)) throw error;
    return rows;
  }
  if (catalog?.channel !== 'codex' || !Array.isArray(catalog.models)) return rows;
  const byID = new Map();
  for (const model of catalog.models) {
    if (typeof model?.id !== 'string' || !model.id) continue;
    byID.set(model.id, byID.has(model.id) ? undefined : browserThinking(model.thinking));
  }
  return rows.map(target => {
    if (!eligibleOAuth(target)) return target;
    const entries = manualModels(target).filter(id => missingReasoning(target, id) && byID.get(id) !== undefined)
      .map(id => [id, byID.get(id)]);
    return entries.length ? { ...target, reasoning: { ...target.reasoning, ...Object.fromEntries(entries) } } : target;
  });
}

export const unknownProbeReasoning = (target, model) => (target?.is_provider || manualDisabledProbe(target)) && manualModelAllowed(target, model) && !Object.hasOwn(target.reasoning || {}, model);
export function availableReasoningLevels(target, model, requested = '') {
  const capability = manualModelAllowed(target, model) && Object.hasOwn(target.reasoning || {}, model) ? target.reasoning[model] : null;
  if (unknownProbeReasoning(target, model)) return new Set(['low', 'medium', 'high', 'xhigh', 'max', ...(['none', 'minimal', 'auto'].includes(requested) ? [requested] : [])]);
  const levels = capability?.Levels ?? capability?.levels ?? [];
  const supported = new Set(Array.isArray(levels) ? levels.filter((level) => typeof level === 'string' && Object.hasOwn(reasoningLabels, level)) : []);
  if (!levels.length && Number(capability?.Max ?? capability?.max) > 0) requestedReasoningLevels.forEach(level => supported.add(level));
  else if (capability && !levels.length && (target?.is_provider || manualDisabledProbe(target)) && !Object.keys(capability).length) requestedReasoningLevels.filter(level => level !== 'minimal').forEach(level => supported.add(level));
  if ((capability?.ZeroAllowed ?? capability?.zero_allowed) === true) supported.add('none');
  if ((capability?.DynamicAllowed ?? capability?.dynamic_allowed) === true) supported.add('auto');
  // Persistent is a Codex mode. A level by the same name is not a capability declaration.
  const modes = capability?.Modes ?? capability?.modes;
  if (isCodexSubject(target) && ruleTargetType(target) !== 'unknown' && model === 'gpt-6.3-astra' && Array.isArray(modes) && modes.includes('persistent')) supported.add('persistent');
  return supported;
}

// A cached plan can permit a read. Only an independently refreshed plan can
// reach submission, and the service repeats the checks at admission and dispatch.
export function manualDecision(config, state) {
  const { target, targets, connected, fresh, providerVerified, questionsReady, questionError,
    backendState, backendLabel, retainedModel, verified } = state;
  const probe = manualDisabledProbe(target);
  const disabled = target?.manual_disabled || target?.runtime_status === 'disabled';
  const models = config.models || [];
  const binding = manualBindingProblem(config, target);
  const guard = credentialBlock(config, targets, { manual: true });
  const needsRead = !fresh || !!target?.is_provider && (!providerVerified || backendState !== 'ready');
  const modelMissing = !!target && models.some(model => !manualModelAllowed(target, model));
  const effort = config.parameters?.reasoning_effort;
  const invalidEffort = effort && models.some(model => !availableReasoningLevels(target, model, effort).has(effort));
  const hardBlock = !target || binding || target.quality_paused || target.retained_pause || target.handling_state_reason ||
    manualHandlingUncertain(target) || target.is_provider && target.provider_probe_reason && !probe ||
    disabled && (target.manual_probe_reason || target.manual_probe_available !== undefined && !probe ||
      target.reasons?.some(reason => !['manual_disabled', 'operator_disabled', 'provider_models_excluded', 'provider_group_disabled'].includes(reason)));
  const retained = models.length > 0 && models.every(model => model && (manualModelAllowed(target, model) || model === retainedModel));
  const refreshable = !!(!verified && connected && questionsReady && !hardBlock && retained &&
    (disabled && !probe || needsRead && !modelMissing && !invalidEffort && (probe || !guard)));
  const blocked = !connected ? '请先连接管理接口。' : binding ||
    (!fresh ? '凭证状态尚未确认，请刷新后再执行。'
      : target?.is_provider && !providerVerified ? '供应商目录暂不可核实，未提交测试。'
      : !verified && target?.is_provider && backendState !== 'ready' ? (backendLabel || '后台状态待读取') + '，暂不能核实供应商配置。'
      : guard || questionError || (!questionsReady ? '题库尚未核实，请刷新后重试。'
        : !models.length ? manualModelInput(target) ? '请输入要测试的模型 ID 或别名。' : '请先选择可用的测试模型。'
        : modelMissing ? manualModelInput(target) ? '请输入有效的上游模型 ID 或别名（最多 256 字节）。' : '当前目录没有所选模型，请重新选择测试模型。'
        : invalidEffort ? '所选思考强度已不在当前模型支持范围，请重新选择。' : ''));
  const modelNote = modelMissing && refreshable ? '当前缓存未提供此模型，开始测试时将刷新核对。'
    : !target || disabled && !probe ? '' : modelMissing ? '原模型已从目录移除，请重新选择模型。'
    : !manualModels(target).length && !target.is_provider && !manualModelInput(target) ? '未发现已注册模型，请在 CPA 检查配置后刷新数据。' : '';
  return { blocked, refreshable, modelNote };
}

export function receiptOutcome(error) {
  if (!error || error.outcomeUnknown || error.source && error.source !== 'business') return 'unknown';
  if (error.status === 404 && (error.code === 'command_not_accepted' ||
      error.code === 'not_found' && error.detail === 'not_found: submission receipt')) return 'missing';
  if (error.status === 410 && error.code === 'gone') return 'removed';
  if (error.status === 409 && error.code === 'conflict') return 'conflict';
  if (error.status === 400 && error.code === 'invalid_request' || error.status === 409 && error.code === 'blocked' ||
      error.status === 422 && error.code === 'unsupported' || error.status === 429 && error.code === 'queue_full') return 'rejected';
  return 'unknown';
}

// Accepted run IDs are opaque references, never messages, objects or payloads.
export function isManualRunID(id) {
  return typeof id === 'string' && /^[a-zA-Z0-9_.:-]{1,128}$/.test(id);
}

export function isManualRun(run, key, id) {
  return isManualRunID(run?.id) && (!id || id === run.id) &&
    run.source === 'manual_test' && run.config?.idempotency_key === key &&
    ['queued', 'preflight', 'running', 'cancelling', 'cancelled', 'completed', 'failed', 'blocked', 'interrupted', 'skipped'].includes(run.status);
}
