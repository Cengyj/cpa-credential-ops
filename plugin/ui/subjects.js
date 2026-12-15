import { manualIssueLabel } from './run-state.js';
export { retainedPauseLabel } from './run-state.js';
import { targetByID, targetGroups, targetID, holdsPause } from './directory-index.js';
export { targetID, holdsPause };
export const providerTargetName = target => `供应商 · ${[target.provider_name || target.provider, target.auth_index || targetID(target)].filter(Boolean).join(' · ')}`;
function frozenProviderName(config, recordedLabel) {
  const index = config.subject_auth_index;
  let name = config.provider_name;
  // Older records kept a display label instead of the structured name. Only
  // normalize it when this record's frozen route index confirms its suffix.
  if (!name && index && typeof recordedLabel === 'string') {
    const prefix = '供应商 · ', suffix = ` · ${index}`;
    if (recordedLabel.startsWith(prefix) && recordedLabel.endsWith(suffix)) {
      name = recordedLabel.slice(prefix.length, -suffix.length).trim();
    }
  }
  return name || '';
}

export function frozenProviderLabel(config = {}, recordedLabel = '') {
  const name = frozenProviderName(config, recordedLabel);
  if (!name && !config.provider_observation) return '';
  if (!name && recordedLabel) return recordedLabel;
  return [name || '供应商（名称未记录）', config.subject_auth_index || config.auth_id].filter(Boolean).join(' · ');
}

const historySubjectTerms = {
  provider: ['供应商', '路由 ID'], provider_group: ['供应商配置组', '配置组 ID'],
  oauth: ['凭证', '凭证 ID'], unknown: ['对象', '对象 ID'],
};

export function frozenRunIdentity(run = {}) {
  const config = run.config || {};
  const detail = run.preflight_detail || run.skip_detail;
  const id = config.auth_id || detail?.auth_id || '';
  const matchingDetail = !detail?.auth_id || detail.auth_id === id ? detail : null;
  const recordedLabel = run.credential_email || matchingDetail?.email || '';
  const routeLabel = frozenProviderLabel(config, recordedLabel);
  const index = config.subject_auth_index || matchingDetail?.auth_index || '';
  let type = matchingDetail?.object_type;
  if (!Object.hasOwn(historySubjectTerms, type)) {
    // An older missing-row diagnostic has no verified subject from this occurrence.
    if (routeLabel) type = 'provider';
    else if (matchingDetail?.code === 'group_missing') type = 'provider_group';
    else if (!recordedLabel && ['provider_directory_unavailable', 'credential_missing', 'unverified_inventory_entry'].includes(matchingDetail?.code)) type = 'unknown';
    else type = 'oauth';
  }
  const [noun, idLabel] = historySubjectTerms[type];
  return { id, index, type, noun, idLabel, supplier: type === 'provider' || type === 'provider_group',
    name: type === 'provider' ? frozenProviderName(config, recordedLabel) : '',
    label: (type === 'provider' ? routeLabel : recordedLabel) || id || '对象未记录' };
}

export function qualityIdentityLabel(identity) {
  if (identity.type === 'provider') return `供应商路由 · ${identity.index || identity.id || '标识未记录'}`;
  if (identity.type === 'provider_group' || identity.type === 'unknown') return `${identity.noun} · ${identity.id || '标识未记录'}`;
  return identity.label;
}
export function availableModels(target) {
  return [...new Set((target?.models || []).map(entry => typeof entry === 'string' ? entry : entry.id || entry.model).filter(Boolean))];
}
export function manualHandlingUncertain(target) {
  return !!target?.credential_handling && !['disabled', 'restored', 'acknowledged', 'externally_enabled'].includes(target.credential_handling);
}
export function manualDisabledProbe(target) {
  if (target?.manual_probe_available !== true) return false;
  const models = target.manual_probe_models;
  if (models != null && (!Array.isArray(models) || !models.every(model => typeof model === 'string' && model && model === model.trim()))) return false;
  const ordinaryDisable = reason => ['operator_disabled', 'manual_disabled'].includes(reason) ||
    target.is_provider && ['provider_group_disabled', 'provider_models_excluded'].includes(reason);
  return target.manual_disabled === true && ['disabled', 'active'].includes(target.runtime_status) &&
    target.effective_available === false && ruleTargetType(target) !== 'unknown' &&
    !target.quality_paused && !target.retained_pause && !target.handling_state_reason && !manualHandlingUncertain(target) &&
    !target.manual_probe_reason && (!target.reasons || target.reasons.every(ordinaryDisable)) &&
    (!target.is_provider || models?.length > 0);
}
export function manualModels(target) {
  return manualDisabledProbe(target) ? target.manual_probe_models || [] : availableModels(target);
}
export function manualModelInput(target) {
  return manualDisabledProbe(target) && !target.is_provider && !target.manual_probe_models?.length;
}
export function targetRuntimeReady(target) {
  return target?.effective_available === true && !target.manual_disabled &&
    (target.is_provider ? ['registered', 'active'] : ['active']).includes(target.runtime_status);
}
export function providerRouteReady(target, models = []) {
  const catalog = availableModels(target);
  return ruleTargetType(target) === 'provider' && !target.provider_probe_reason && targetRuntimeReady(target) &&
    !target.quality_paused && !target.retained_pause && catalog.length > 0 && models.every(model => catalog.includes(model));
}

// CPA reserves these ID namespaces for configuration entries, including collision suffixes.
const configuredRouteID = /^(.+:apikey|openai-compatibility:.+):[0-9a-f]{12}(?:-[1-9][0-9]*)?$/;
export function canAcknowledgeHandling(record, providerDirectoryVerified = true) {
  if (record?.state !== 'attention' || !record.auth_id || !record.action_id ||
      (record.operation && !['disable_credential', 'delete_credential', 'restore_credential'].includes(record.operation)) ||
      (record.can_acknowledge !== undefined && record.can_acknowledge !== true)) return false;
  if (record.acknowledge_group_size !== undefined &&
      (!Number.isSafeInteger(record.acknowledge_group_size) || record.acknowledge_group_size < 1)) return false;
  const origin = configuredRouteID.exec(record.auth_id)?.[1];
  return !origin || (origin === 'codex:apikey' && providerDirectoryVerified);
}

export function handlingScopeNote(record) {
  if (Number.isSafeInteger(record.acknowledge_group_size) && record.acknowledge_group_size > 0)
    return `历史配置组包含 ${record.acknowledge_group_size} 条成员关联，核对将覆盖整组。`;
  // Old hosts do not distinguish a single Codex route from a historical group outcome.
  return record.can_acknowledge === undefined && configuredRouteID.exec(record.auth_id)?.[1] === 'codex:apikey'
    ? '旧记录未标明组范围；如属历史配置组，将核对该组全部成员关联。' : '';
}

export function ruleTargetType(target) {
  if (!target?.auth_id || !target.auth_index || !target.provider ||
    target.reasons?.some(reason => ['identity_conflict', 'identity_missing', 'unverified_inventory_entry', 'provider_route_unverified'].includes(reason))) return 'unknown';
  const origin = configuredRouteID.exec(target.auth_id)?.[1];
  if (target.object_type === 'oauth' && !origin && !target.is_provider && !target.provider_family && target.type !== 'config_api_key') return 'oauth';
  if (target.object_type === 'provider' && origin === 'codex:apikey' && target.is_provider === true && target.provider_family === 'codex' && target.provider === 'codex') return 'provider';
  return 'unknown';
}

// A saved compatibility route may have used "codex" as its provider name.
export function isCodexSubject(subject) {
  if (subject?.provider !== 'codex') return false;
  const origin = configuredRouteID.exec(subject.auth_id)?.[1];
  return !origin || origin === 'codex:apikey';
}

export function ruleObjectTypes(rule) {
  if (Array.isArray(rule.object_types)) return rule.object_types;
  return [rule.target_group || rule.target_object_type === 'provider' ? 'provider' : 'oauth'];
}

export function resolveRuleBinding(rule, targets) {
  const config = rule.config || rule;
  const id = config.auth_id, provider = config.provider, index = rule.target_auth_index;
  const type = rule.target_object_type || (!rule.legacy_scope && rule.object_types?.length === 1 ? rule.object_types[0] : '');
  const row = targetByID(targets, id);
  const target = row && ['oauth', 'provider'].includes(type) && (!provider || row.provider === provider) &&
    (!index || row.auth_index === index) && ruleTargetType(row) === type ? row : undefined;
  const object = type === 'provider' ? '供应商路由' : type === 'oauth' ? '凭证' : '对象';
  const pendingLabel = [object, id, index !== id && index, '原绑定待核实'].filter(Boolean).join(' · ');
  return { id, provider, index, type, target, pendingLabel };
}

export function ruleScopeDescription(rule, targets) {
  const config = rule.config || rule;
  const provider = rule.target_object_type === 'provider' && config.provider && config.provider !== 'codex' ? '供应商（历史绑定）' : 'Codex AI 供应商';
  const types = ruleObjectTypes(rule).map(type => ({oauth:'OAuth 账户',provider})[type]).filter(Boolean).join('、');
  const group = rule.target_group && targetGroups(targets, ruleTargetType).first(rule.target_group);
  const { target, id, pendingLabel } = resolveRuleBinding(rule, targets);
  const selected = rule.target_group ? `${group?.provider_name || rule.target_group}（配置组）`
    : target ? target.is_provider ? providerTargetName(target) : target.email || id : id && pendingLabel;
  const scope = dynamicScopeLabel(rule.target_scope) || `指定凭证 · ${selected || '目录待核实'}`;
  return [types, scope].filter(Boolean).join(' · ');
}
export function dynamicScopeLabel(scope) {
  return scope === 'all_credentials' ? '全部凭证' : scope === 'all_enabled' ? '全部已启用凭证' : '';
}

export function credentialBlock(config, targets, { manual = false } = {}) {
  const references = [
    ['目标', config.auth_id],
    ['对照', config.control_auth_id],
    ['判题', config.judge?.mode === 'llm' ? config.judge.auth_id : ''],
  ];
  for (const [role, id] of references) {
    if (!id) continue;
    const target = targetByID(targets, id);
    if (!target) return `${role}凭证当前不可发现，请刷新并核对状态。`;
    if (target.quality_paused || target.retained_pause)
      return `${role}凭证已被质量暂停，禁止所有复测。仅管理员手动解除后才可再次检测。`;
    if (target.handling_state_reason) return target.handling_state_reason;
    const policy = target.error_policy_block?.code === 'error_policy_disabled';
    if (manual && manualHandlingUncertain(target)) {
      return '当前凭证状态尚未确认，无法开始智商测试。请刷新后重试。';
    }
    const disabled = target.manual_disabled || target.runtime_status === 'disabled';
    if (disabled && manual && role === '目标' && !config.control_auth_id && (!config.judge?.mode || config.judge.mode === 'manual')) {
      if (manualDisabledProbe(target)) continue;
      if (target.manual_probe_reason) return manualIssueLabel(target.manual_probe_reason);
      return target.provider_probe_reason || `目标${target.is_provider ? '供应商路由' : '凭证'}已在 CPA 停用，当前无法核实定向测试能力。`;
    }
    if (target.is_provider && target.provider_probe_reason) return target.provider_probe_reason;
    if (disabled) {
      if (policy) return `${role}${target.is_provider ? '供应商路由' : '凭证'}当前仍在 CPA 停用，停用期间退出答题和恢复复检。`;
      return `${role}${target.is_provider ? '供应商' : '凭证'}已在 CPA 停用。`;
    }
    if (target.is_provider && !providerRouteReady(target)) {
      const reasons = target.reasons || [];
      if (reasons.includes('provider_models_unavailable')) return `${role}供应商在 CPA 暂无已注册模型。`;
      if (reasons.includes('native_cooldown')) return `${role}供应商路由正在 CPA 冷却，请稍后重试。`;
      if (reasons.includes('native_unavailable')) return `${role}供应商路由当前被 CPA 标记为不可用，请核对运行状态。`;
      if (reasons.includes('identity_conflict')) return `${role}供应商的路由标识不一致，请刷新并核对密钥索引。`;
      return `${role}供应商的配置路由尚未确认，请刷新后重试。`;
    }
    if (policy && role === '目标') {
      const models = availableModels(target);
      const missing = config.models?.find(model => !models.includes(model));
      if (missing) return `CPA 当前目录没有所选模型 ${missing}，请选择已注册的模型。`;
      if (!config.models?.length || !models.length) return '请从已注册的模型中选择本次测试模型。';
    }
    if (target.effective_available === false) return `${role}凭证当前不可用，请核对 CPA 运行状态。`;
  }
  return '';
}
