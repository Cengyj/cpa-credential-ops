import { escapeHTML } from './markup.js';
import { date } from './format.js';

const labels = {
  queued: '排队中', running: '登录中', waiting_browser: '等待浏览器授权', exchanging: '兑换授权',
  validating: '核验身份', awaiting_commit: '等待确认导入', committing: '保存中', committed: '已保存',
  saved_not_adopted: '已保存，尚未采用', commit_unknown: '提交结果待核对', interaction_required: '登录未完成',
  failed: '登录失败', conflict: '身份或状态冲突', cancelled: '已取消', cancelling: '正在取消',
  discarded: '已放弃保存', expired: '已过期', interrupted: '已中断', succeeded: '操作完成', security_uncertain: '安全操作待核对',
};
export const activeStates = new Set(['queued', 'running', 'waiting_browser', 'exchanging', 'validating', 'committing', 'cancelling']);
export const cancellableStates = new Set(['queued', 'running', 'waiting_browser', 'exchanging', 'validating']);
export const reasons = {
  invalid_request: '请求格式不正确，请核对输入后重新操作。',
  cpa_plan_excluded: '套餐命中 CPA 上传排除设置，授权已保留，未写入 CPA。调整设置后可在本次会话中手动确认上传。',
  invalid_proxy: '代理地址无效。请填写 HTTP、HTTPS、SOCKS5、SOCKS5H 地址，或 direct 直连；不要包含路径、查询参数或片段。',
  proxy_auth_unsupported: '登录服务无法完成代理认证，请核对代理用户名、密码和插件版本。',
  invalid_credentials: '请填写邮箱、密码和 2FA 长期密钥。',
  credentials_rejected: '密码被拒绝，请核对后手动创建新的登录任务。',
  unsupported_login_target: '此凭证来源不支持重新授权。',
  unsupported_login_store: '当前 CPA 不支持保存此类凭证。',
  quality_authority_unavailable: 'CPA 状态尚未就绪，暂时无法导入凭证。',
  quality_reconciliation_pending: '凭证提交已确认，规则等待本地回执核对。',
  retained_quality_pause: '此凭证保留历史独立质量暂停，当前授权写入受保护。',
  credential_handling_pending: '此凭证仍有待核对的处置写入，请先核对原处置结果。',
  quality_credential_restricted: 'CPA 当前条目仍受质量处置限制，请查看凭证状态和处置记录。',
  home_controlled: '当前 Home 管理模式不支持此操作。',
  runtime_invalid: '登录服务校验失败，请检查插件安装。',
  runtime_failed: '登录请求未完成，请查看最后一个请求的结果。',
  runtime_timeout: '登录等待超时，未自动重试。',
  runtime_protocol_error: '登录服务返回的结果无效，未保存授权。',
  rate_limited: '此账号已达到手动登录频率限制，请稍后再试。',
  identity_conflict: '本次登录身份与目标凭证不一致，未更新凭证。',
  login_commit_pending: '此凭证有尚未确认的保存结果，请先核对 CPA 中的凭证状态。',
  invalid_callback: 'OAuth 回调校验未通过，未交换或保存凭证。请查看任务中的具体原因。',
  already_consumed: '此授权回调已经处理，请刷新任务核对结果。',
  exchange_failed: '官方授权兑换未完成，未自动重试。',
  storage_unavailable: '无法保存登录记录，请检查 CPA 状态。',
  storage_capacity: '登录记录已满，请联系管理员整理记录后重试。',
  vault_conflict: '保存资料正在使用或版本已变化，请等待任务完成后刷新。',
  vault_corrupt: '登录资料无法读取，请检查账号存储和备份。',
  vault_identity_changed: '保存资料对应的凭证身份已变化，请更新资料后再使用。',
  idempotency_conflict: '请求标识已用于不同操作，请刷新任务核对。',
  idempotency_unknown: '上次请求结果尚未确认，请刷新任务核对，避免重复登录。',
  interrupted: 'CPA 重启后任务已中断，未自动重试。',
  runtime_unavailable: '登录服务尚未就绪，请检查插件安装。',
  runtime_hash_mismatch: '登录服务校验失败，请检查插件安装。',
  runtime_unsupported: '当前平台不支持此登录服务。',
  unsupported_method: '当前 CPA 不支持此登录方式。',
  unsupported_credential_source: '此凭证来源不支持重新授权。',
  unsupported_source: '此凭证来源不支持重新授权。',
  unsupported_provider: '此凭证不是受支持的 Codex OAuth 凭证。',
  credential_source: '此凭证来源不支持重新授权。',
  home_unsupported: '当前 Home 管理模式不支持此操作。',
  plugin_unavailable: '插件暂不可用，请重新连接后核对。',
  capability_unavailable: '登录服务暂不可用，请检查插件安装和配置。',
  password_rejected: '密码被拒绝，请核对后手动创建新的登录任务。',
  totp_rejected: '二次验证被拒绝，请核对 2FA 长期密钥和本机时间。',
  invalid_totp: 'TOTP 密钥格式或参数不受支持。请使用 Base32 或标准 SHA1 / 六位 / 30 秒的 TOTP URI。',
  malformed: '输入格式不正确，请核对后重试。',
  interaction_required: '自动登录未完成，请根据任务记录核对停止步骤。',
  identity_changed: '登录期间凭证身份已变化，请重新读取并核对目标。',
  policy_changed: '登录期间凭证设置已变化，未覆盖修改。请核对 CPA 状态后重新登录。',
  credential_enable_conflict: '授权文件已保存，但 CPA 尚未确认启用。请核对凭证状态，勿重复登录或导入。',
  duplicate_identity: '该身份已有凭证，请选择已有凭证重新授权。',
  identity_mismatch: '本次登录身份与目标凭证不一致，未更新凭证。',
  identity_unverifiable: '授权未提供足够的身份信息，无法安全导入。',
  workspace_mismatch: '授权工作区与目标凭证不一致。',
  commit_in_progress: '凭证正在提交，请刷新任务核对结果。',
  revision_conflict: '任务状态已更新，请刷新后重新核对。',
  conflict: '状态已变化，请刷新任务并重新预览。',
  queue_full: '登录队列已满，请稍后手动重试。',
  login_budget: '此账号已达到手动登录频率限制，请稍后再试。',
  already_running: '此账号已有登录任务，请查看现有任务。',
  vault_locked: '本机登录资料不可用，请检查存储文件和访问权限。',
  vault_unavailable: '登录资料暂不可用，请检查 CPA 存储。',
  vault_not_initialized: '当前 CPA 不支持保存登录资料，请更新 CPA。',
  vault_save_failed: '授权已提交，但登录资料保存失败。不要重复登录，请核对资料库。',
  store_unavailable: '无法保存凭证，请检查 CPA 存储。',
  callback_invalid: '回调地址不符合本次授权会话，请复制完整回调地址。',
  state_mismatch: '回调与本次授权会话不一致。',
  expired: '会话已过期，请创建新的登录任务。',
  cancelled: '登录任务已取消。',
  network_error: '认证网络请求失败，未自动重试。',
  management_network_error: '无法连接 CPA 管理接口，请检查连接后刷新状态。',
  management_offline: '浏览器已离线。恢复连接并刷新状态后再操作。',
  authorization_failed: '官方授权未完成，请核对账号状态后手动重试。',
  timeout: '登录等待超时，未自动重试。',
  account_exists: '此账号已保存，请在账号列表中更新资料。',
  duplicate_account: '导入内容含重复账号，或账号已经存在，请核对后再保存。',
  account_limit: '已达到账号数量上限，请先整理不再使用的账号。',
  account_busy: '此账号正在登录或提交，请等待任务结束后再修改。',
  account_unbound: '此账号尚未绑定 CPA 凭证，请先点击 2FA 登录。',
  account_not_linked: '此账号尚未绑定 CPA 凭证，请先点击 2FA 登录。',
  cpa_credential_missing: '此账号绑定的 CPA 凭证已找不到。请核对 CPA 凭证列表。',
  cpa_credential_unavailable: '无法读取 CPA 凭证，已停止上传。',
  not_found: '该记录已不存在，请刷新列表后核对。',
  automation_disabled: '自动授权已关闭，本次自动任务不再继续。',
  security_failed: '安全操作未完成，请根据停止步骤核对原因。',
  security_journal_invalid: '本地安全操作记录无法核实。请保留现有记录和备份，勿重复修改账号。',
  security_unavailable: '当前插件不支持账号安全操作，请更新插件。',
  security_storage_failed: '安全操作记录未能可靠保存，已停止后续步骤。',
  security_outcome_unknown: '安全操作可能已生效，但结果尚未确认；不会自动重试。',
  security_rejected: '官方接口拒绝了本次安全操作。',
  security_state_unconfirmed: '无法确认账号当前的 2FA 状态，已停止修改。',
  security_pending: '此账号有未确认的安全操作。请先查看任务和账号资料中的核对信息，勿重复重置或登录。',
  security_uncertain: '安全操作可能已生效，但结果尚未确认。请查看任务与账号资料中的核对信息，勿重复操作。',
  security_action_unsupported: '当前插件不支持此安全操作，请更新后重试。',
  security_identity_mismatch: '安全会话身份与当前账号不一致，已停止操作。',
  security_identity_unverified: '无法核实安全会话对应的账号，未继续修改。',
  security_checkpoint_failed: '安全操作的本地记录未能可靠保存，已停止后续步骤。',
  totp_save_failed: '新 2FA 尚未可靠保存。请查看账号资料中的待核对密钥与任务结果，勿重复重置。',
  totp_factor_ambiguous: '无法确认要重置的 2FA 验证方式，未执行重置。',
  logout_failed: '退出所有设备未完成，请查看任务记录。',

};
const planLabels = { free: 'Free', go: 'Go', plus: 'Plus', pro: 'Pro', prolite: 'Pro Lite', business_premium: 'Business Premium', team: 'Team', enterprise: 'Enterprise', edu: 'Edu', unknown: '未知套餐' };
export const planType = value => Object.hasOwn(planLabels, value) ? value : 'unknown';
export const planLabel = value => planLabels[planType(value)];
export const idOf = job => String(job?.id || job?.job_id || '');
export const isSecurityJob = job => ['reset_totp', 'logout_all'].includes(job?.action);
export const operationLabel = job => job?.action === 'reset_totp' ? '重置 2FA' : job?.action === 'logout_all' ? '退出所有设备' : job?.intent === 'reauthorize' ? '重新授权' : job?.intent === 'import' ? '首次授权' : '登录授权';
export const securityResult = job => [job?.totp_reset ? '新 2FA 已保存' : '', job?.devices_logged_out ? '已退出所有设备' : ''].filter(Boolean).join(' · ');
export const jobLabel = job => job?.error_code === 'cpa_plan_excluded' && job.status === 'awaiting_commit' ? '套餐已排除'
  : job?.status === 'awaiting_commit' && job.account_id ? '待上传'
  : job?.status === 'committed' && job.credential_enabled ? '已保存并启用'
  : job?.status === 'committing' && job.enable_credential ? '保存并启用中'
  : job?.status === 'succeeded' && isSecurityJob(job) ? '安全操作已完成'
  : job?.status === 'running' && isSecurityJob(job) ? '安全操作中'
  : ['failed', 'interrupted'].includes(job?.status) && isSecurityJob(job) ? securityResult(job) ? '后续步骤未完成' : '安全操作未完成'
  : labels[job?.status] || '待核对';
const callbackReasons = {
  callback_url_invalid: 'OAuth 回调地址与本次授权不一致或格式无效',
  callback_parameters_invalid: 'OAuth 回调参数格式无效或关键参数重复',
  callback_state_mismatch: 'OAuth 回调的 state 与本次授权不匹配',
  callback_code_invalid: 'OAuth 回调缺少有效授权码',
  callback_authorization_denied: '授权服务拒绝了本次 OAuth 授权',
};
const networkReasons = {
  proxy_auth_rejected: '代理认证被拒绝（407）', proxy_loopback_unreachable: '容器无法连接回环代理',
  proxy_tls_failed: '代理 TLS 连接失败', proxy_dns_failed: '代理地址无法解析', network_dns_failed: '认证服务域名无法解析',
  proxy_connection_refused: '代理拒绝连接', network_connection_refused: '认证服务拒绝连接',
  proxy_connection_timeout: '连接代理超时', network_timeout: '认证网络请求超时', network_tls_failed: '认证服务 TLS 连接失败',
};
export const messageFor = code => reasons[code] || '登录操作未完成，请刷新任务核对状态。';
export function phaseLabel(phase) {
  return ({ security_login: '登录账号安全会话', security_check: '核对账号与 2FA 状态', totp_disable: '移除旧 2FA', totp_enroll: '登记新 2FA', totp_activate: '激活新 2FA', totp_commit: '提交并核对新密钥', totp_saved: '新 2FA 已保存', logout_all: '退出所有设备', reauthorization: '重新授权 CPA', security_complete: '安全操作完成', queued: '等待执行', starting: '准备登录', runtime_start: '准备登录', browser_start: '准备登录', session: '连接登录服务', authorization: '正在进行登录授权', email: '填写账号邮箱', password: '验证账号密码', totp: '验证 2FA', mfa: '验证 2FA', oauth: '获取 Codex 授权', callback: '接收授权回调', browser_verification: '处理网站验证', consent: '确认授权', workspace: '核对账号工作区', authorizing: '获取官方授权', token_exchange: '兑换并核验授权', exchanging: '兑换授权', validating: '核验账号身份', review: '等待确认保存', saving: '保存凭证' })[phase] || '正在处理登录任务';
}
export function diagnosticStage(stage) {
  if (stage === 'saving') return '上传 CPA';
  if (['security_login', 'security_check', 'totp_disable', 'totp_enroll', 'totp_activate', 'totp_commit', 'totp_saved', 'logout_all', 'reauthorization', 'security_complete'].includes(stage)) return phaseLabel(stage);
  return ({ runtime_start: '准备登录', browser_start: '准备登录', session: '连接登录服务', authorization: '打开授权页', email: '填写邮箱', password: '验证密码', totp: '验证 2FA', oauth: '获取 Codex 授权', browser_verification: '处理网站验证', consent: '确认授权', workspace: '选择工作区', callback: '接收回调' })[stage] || '登录流程';
}
export function jobDiagnostic(job) {
  if (job.runtime_code === 'service_error' && !job.error_reason) {
    const step = failedReauthorization(job) ? '重新授权' : diagnosticStage(job.error_stage);
    return `${step}时，认证服务${job.http_status >= 500 && job.http_status <= 599 ? '返回 ' + httpStatusLabel(job.http_status) : '返回了服务端错误'}。`;
  }
  const reason = callbackReasons[job.error_reason] || networkReasons[job.error_reason] || ({ human_verification: '需要完成人机验证', browser_verification_timeout: '网站自动检查超时', browser_verification_required: '网站验证尚未完成', email_verification: '需要邮箱验证码', phone_verification: '需要手机验证', unsupported_request: '当前插件暂不支持此登录步骤', unsupported_navigation: '遇到暂不支持的页面跳转', submit_unavailable: '未找到继续按钮', totp_method_unconfirmed: '无法确认当前验证码方式', workspace_selection: '需要选择工作区', account_selection: '需要选择账号', unexpected_dialog: '出现额外对话框', unexpected_download: '出现非预期下载', unsupported_page: '未识别当前登录页面', upstream_rejected: '官方页面拒绝验证', proxy_connection_failed: '代理连接失败', session_unconfirmed: '未确认网页登录会话', authentication_not_advanced: '验证响应未确认流程前进', totp_factor_missing: '未找到可用的 2FA 验证方式', sentinel_unavailable: '官方登录安全组件未就绪' })[job.error_reason];
  if (reason) return `${job.error_stage ? `${diagnosticStage(job.error_stage)}：` : ''}${reason}`;
  if (job.status === 'interaction_required' || job.error_code === 'interaction_required') return '旧记录未保存停止步骤，请查看任务。';
  if (job.error_code) return messageFor(job.error_code);
  return '';
}
export function diagnosticAdvice(job) {
  if (['commit_unknown', 'saved_not_adopted'].includes(job.status)) return '凭证保存结果尚未确认。请核对 CPA 凭证与任务状态，勿重复登录或导入。';
  if (job.status === 'security_uncertain') return '请查看账号资料保留的安全操作信息与新密钥。未确认的修改不会自动重试，旧 2FA 可能已失效。';
  if (failedReauthorization(job)) {
    const effects = [job.totp_reset && '新 2FA 已保存', job.devices_logged_out && '退出设备请求已获接受'].filter(Boolean);
    return `${effects.join('，')}。请稍后单独发起登录授权${job.auto_commit ? '，授权成功后再上传 CPA' : ''}。`;
  }
  if (isSecurityJob(job) && job.totp_reset) return '新 2FA 已保存，旧密钥不会恢复。请仅处理失败的后续步骤，不要为了重新授权再次重置 2FA。';
  if (isSecurityJob(job) && job.devices_logged_out) return '服务器已接受退出所有设备请求；会话失效可能有延迟。请仅处理失败的后续授权。';
  if (job.error_code === 'cpa_plan_excluded') return '在“全局设置”中调整排除套餐后，可在会话有效期内确认上传；关闭排除不会自动补传，已有凭证不会被删除。';
  if (job.error_reason === 'proxy_loopback_unreachable') return 'Docker 中的 127.0.0.1 / localhost 指容器本身。若使用 Mac 宿主机代理，可将地址设为 host.docker.internal，并核对代理允许容器连接。修改后再手动登录。';
  if (job.error_reason === 'proxy_auth_rejected') return '核对代理用户名和密码。407 是代理认证响应，不能据此判定 OpenAI 密码或 2FA 错误。';
  if (job.error_reason === 'proxy_dns_failed') return '代理服务器地址解析失败，请核对代理主机名及容器 DNS。';
  if (job.error_reason === 'network_dns_failed') return '认证服务域名解析失败。若需要由代理解析域名，请使用 SOCKS5H；SOCKS5 使用本地 DNS。';
  if (['proxy_tls_failed', 'network_tls_failed'].includes(job.error_reason)) return '核对代理协议、证书信任和网络连接。TLS 连接未建立，未据此判断账号资料错误。';
  if (job.error_reason === 'proxy_connection_refused') return '代理端口拒绝连接，请核对代理是否运行、监听地址和端口；容器访问宿主机时需使用可达地址。';
  if (job.error_reason === 'network_connection_refused') return '认证服务连接被拒绝，请核对网络出口与代理规则后再手动登录。';
  if (['proxy_connection_timeout', 'network_timeout'].includes(job.error_reason)) return '认证网络等待超时，请检查代理连通性与网络出口。核对日志中的停止步骤后，再决定是否重新登录。';
  if (job.error_reason === 'browser_verification_timeout') return '官方页面的自动检查未在等待时间内完成，尚未确认需要人工验证。请保留任务日志并检查代理连接，本次任务不会自动重试。';
  if (job.error_reason === 'browser_verification_required') return '官方接口返回了网站验证页面，当前认证步骤未完成。此响应未确认密码或 2FA 错误，也未确认需要人工验证。';
  if (job.error_reason === 'session_unconfirmed') return '尚未确认网页会话登录成功，未继续获取 Codex 授权。请核对官方账号要求和代理连接后再手动重试。';
  if (job.error_reason === 'authentication_not_advanced') return '已收到验证响应，但没有确认下一步认证状态，未判定验证成功。请保留任务的停止步骤和错误原因以便排查。';
  if (job.error_reason === 'totp_factor_missing') return '未找到此账号可用的 2FA 验证方式。请核对账号设置；本次未提交验证码。';
  if (job.error_reason === 'sentinel_unavailable') return '官方登录安全组件未能正常加载或返回所需信息。请检查代理能否访问官方认证资源，再手动重试。';
  if (job.error_reason === 'unsupported_request') return '当前插件暂不支持此登录步骤，请保留排障信息并更新插件。这不代表密码或 2FA 错误。';
  if (job.error_reason === 'proxy_connection_failed') return '检查代理地址、端口和认证资料后，再手动登录。可在“全局设置”中设置默认代理。';
  if (['human_verification', 'email_verification', 'phone_verification', 'workspace_selection', 'account_selection'].includes(job.error_reason)) return '此步骤需要人工处理，当前自动登录无法继续。请核对官方账号要求后再决定是否重新登录，本次任务不会自动重试。';
  if (['unsupported_navigation', 'submit_unavailable', 'totp_method_unconfirmed', 'unsupported_page'].includes(job.error_reason)) return '当前登录页面与自动流程不匹配。请保留排障信息，更新插件后再试。';
  if (job.status === 'interaction_required' && !job.error_reason) return '此记录缺少具体原因，无法判断是否需要额外验证。请先核对账号资料和代理。';
  if (['invalid_proxy', 'proxy_auth_unsupported'].includes(job.error_code)) return '在账号资料或“全局设置”中修改代理后再手动登录。';
  return '本次任务已停止。核对账号资料、网络及 CPA 状态后，再决定是否手动重试。';
}
function failedReauthorization(job) {
  return isSecurityJob(job) && job.reauthorize && job.status === 'failed' && job.security_status === 'complete' &&
    (job.totp_reset || job.devices_logged_out) && job.runtime_code === 'service_error';
}
function httpStatusLabel(status) {
  const description = ({ 502: '网关错误', 503: '服务暂不可用', 504: '网关超时' })[status];
  return description ? `HTTP ${status}（${description}）` : `HTTP ${status}`;
}
export function securityProgress(job) {
  const rows = [];
  const unfinished = activeStates.has(job.status) ? '等待结果' : job.status === 'security_uncertain' ? '待核对' : '未确认完成';
  if (job.action === 'reset_totp') rows.push(['重置并保存新 2FA', job.totp_reset ? '已完成' : unfinished, !!job.totp_reset]);
  if (job.action === 'logout_all' || job.logout_all_devices) rows.push(['退出所有设备', job.devices_logged_out ? '已完成' : unfinished, !!job.devices_logged_out]);
  const authorized = ['awaiting_commit', 'committing', 'committed', 'saved_not_adopted', 'commit_unknown'].includes(job.status);
  const authFailed = failedReauthorization(job);
  if (job.reauthorize) rows.push(['重登授权', authorized ? '已完成' : authFailed ? '失败' : unfinished, authorized]);
  if (job.reauthorize && (job.auto_commit || authorized)) rows.push(['上传 CPA', job.credential_enabled ? '已完成' : job.status === 'awaiting_commit' ? '待上传' : authFailed ? '未开始' : unfinished, !!job.credential_enabled]);
  const current = rows.findIndex(([, ,done]) => !done);
  return `<ol class="login-security-progress" aria-label="安全操作进度">${rows.map(([label, status, done], index) => `<li data-complete="${done}" data-state="${done ? 'complete' : index !== current ? 'pending' : activeStates.has(job.status) ? 'active' : 'failed'}"><span class="login-security-step-label">${escapeHTML(label)}</span><strong class="${done ? 'is-complete' : ''}">${!authFailed && !done && index > current ? '未确认完成' : status}</strong></li>`).join('')}</ol>`;
}

export function reasonLabel(reason) {
  return ({ cpa_plan_excluded: '套餐命中上传排除设置，暂不上传 CPA', not_inference_verified: '此授权尚未经过模型测试', quality_paused: '质量暂停继续生效', operator_disabled: '人工禁用继续生效', manual_disabled: '人工禁用继续生效', native_cooldown: 'CPA 冷却继续生效', rules_stopped: '相关检测规则保持停止', credential_write_isolation: '保存期间相关检测等待，确认同一条目后按当前规则许可继续', new_credential_disabled: '新凭证默认人工禁用' })[reason] || '其他凭证限制继续生效';
}

export function healthLabel(status) {
  return ({ not_linked: '尚未绑定', unbound: '尚未绑定', not_checked: '尚未巡检', unknown: '状态未知', healthy: '未记录认证异常', available: '未记录认证异常', ok: '未记录认证异常', needs_reauth: '需要重新授权', requires_sign_in: '需要重新登录', auth_failed: '鉴权失效', missing: 'CPA 凭证缺失', identity_changed: '凭证身份已变化', disabled: '人工禁用', manual_disabled: '人工禁用', paused: '质量暂停', quality_paused: '质量暂停', cooldown: '冷却中', native_cooldown: '冷却中', unsupported: '不支持巡检', unavailable: '暂不可用', refresh_pending: '等待 CPA 刷新', blocked: '暂不可自动处理', pending: '待核对', no_auth_failure: '未记录认证异常' })[status] || '待核对';
}
// Only credential and reconciliation reasons belong in CPA status. Older records
// may contain login errors; their diagnostics remain in recent operations/logs.
export function healthReason(reason) {
  return ({ login_required: '2FA 登录成功后自动绑定', awaiting_inspection: '等待首次巡检', no_auth_failure_observed: '未记录认证异常', credential_deleted: '不会自动重建凭证', unbound: '2FA 登录成功后自动绑定', not_found: '不会自动重建凭证', missing: '不会自动重建凭证', requires_sign_in: 'CPA 标记需要重新登录', unauthorized: 'CPA 记录鉴权失败', invalid_grant: '授权已失效', token_expired: '等待 CPA 刷新', native_refresh_pending: '等待 CPA 刷新完成', native_unavailable: 'CPA 暂未标记为可用；不会据此自动重登', credential_login_pending: '等待上次授权提交完成', refresh_outcome_unknown: '刷新结果未确认；需人工重新授权', siwc_sign_in_required: 'SIWC 授权需人工重新登录', quality_identity_unavailable: '凭证身份尚未确认', login_source_conflict: '凭证来源存在冲突，需人工核对', login_source_unavailable: '凭证来源暂不可读取', login_target_unavailable: 'CPA 凭证状态暂不可读取', quality_paused: '跳过自动重新授权', manual_disabled: '跳过自动重新授权', operator_disabled: '跳过自动重新授权', native_cooldown: '等待冷却结束', cooldown: '等待冷却结束', identity_changed: '需人工核对绑定身份', unsupported_login_target: '当前来源不支持更新', auth_failure: 'CPA 记录鉴权失败', no_auth_failure: '未发现需要重登的记录', login_commit_pending: '等待上次提交完成', pending_commit: '等待上次提交完成', identity_conflict: '凭证身份冲突，需人工核对', security_uncertain: '安全操作待核对', security_pending: '安全操作待核对', plugin_unavailable: 'CPA 状态暂不可读取', storage_unavailable: '巡检数据暂不可读取', policy_changed: '凭证状态已变化，需重新巡检' })[reason] || '';
}
export function automaticError(code) {
  if (['runtime_timeout', 'runtime_failed', 'exchange_failed', 'rate_limited', 'network_error', 'timeout'].includes(code)) return '本次自动登录未完成。后续重试受间隔和次数限制，请查看账号状态。';
  return messageFor(code);
}

export function needsAttention(account) {
  return !!account.binding_read_error || !!account.attention_required || !!account.security_pending || ['needs_reauth', 'requires_sign_in', 'auth_failed', 'missing', 'identity_changed'].includes(account.health_status) || ['commit_unknown', 'saved_not_adopted', 'security_uncertain'].includes(account.last_job_status);
}
export function compactDate(value) {
  const parsed = new Date(value);
  return Number.isNaN(parsed.getTime()) ? '时间未知' : new Intl.DateTimeFormat('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false }).format(parsed);
}

export function taskTone(job) {
  if (['committed', 'succeeded'].includes(job.status)) return 'good';
  if (['failed', 'conflict', 'commit_unknown', 'saved_not_adopted'].includes(job.status)) return 'bad';
  if (job.error_code || ['security_uncertain', 'interaction_required', 'interrupted', 'expired'].includes(job.status)) return 'warn';
  return activeStates.has(job.status) ? 'active' : '';
}
export function filterTaskJobs(jobs, filter = 'all', query = '') {
  const terms = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  return jobs.filter(job => {
    if (filter === 'active' && !activeStates.has(job.status)) return false;
    if (filter === 'issues' && !['bad', 'warn'].includes(taskTone(job))) return false;
    const text = [idOf(job), job.email, operationLabel(job), jobLabel(job), job.phase, job.error_code, job.error_stage, job.error_reason, job.runtime_code, jobDiagnostic(job)].join(' ').toLowerCase();
    return terms.every(term => text.includes(term));
  });
}
const requestLabels = {
  auth_providers: '读取登录方式', auth_csrf: '获取会话校验', auth_signin: '建立登录会话', auth_session: '核对登录会话', auth_callback: '完成会话回调', oauth_authorize: '请求 OAuth 授权', authorize_continue: '继续账号授权', password_verify: '提交密码验证', totp_challenge: '获取 2FA 验证方式', totp_verify: '提交 2FA 验证', session_select: '选择登录会话', workspace_select: '选择工作区', organization_select: '选择组织', consent_accept: '确认授权许可', mfa_info: '读取 2FA 状态', totp_disable: '移除旧 2FA', totp_enroll: '登记新 2FA', totp_activate: '激活新 2FA', logout_all: '退出所有设备', navigation: '加载认证页面',
};
export function projectLogEntry(entry) {
  const strings = ['time', 'level', 'status', 'phase', 'error_code', 'error_stage', 'error_reason', 'event', 'runtime_code', 'request_kind', 'method', 'security_status'];
  const numbers = ['id', 'revision', 'http_status', 'duration_ms'];
  const booleans = ['failed', 'totp_reset', 'devices_logged_out', 'credential_enabled'];
  const result = {};
  for (const key of strings) if (typeof entry[key] === 'string') result[key] = entry[key].slice(0, 256);
  for (const key of numbers) if (Number.isSafeInteger(entry[key]) && entry[key] >= 0) result[key] = entry[key];
  for (const key of booleans) if (typeof entry[key] === 'boolean') result[key] = entry[key];
  return result;
}
export function renderLogEntries(entries, all, job, opened = new Set()) {
  const positions = new Map();
  for (let i = 0; i < all.length; i++) if (!positions.has(all[i].id)) positions.set(all[i].id, i);
  return entries.map(entry => {
    const entryKey = `${idOf(job)}:${entry.id}`;
    const summary = logEntrySummary(entry, job);
    const index = positions.get(entry.id);
    const interval = index > 0 ? logInterval(all[index - 1].time, entry.time) : '';
    const code = entry.error_reason || entry.runtime_code || entry.error_code;
    const level = logEntryIsIssue(entry) && entry.level === 'info' ? 'warn' : entry.level;
    const facts = [['事件', `#${entry.id}`], ['记录时间', entry.time], ['类型', entry.event], ['任务版本', entry.revision], ['状态', entry.status], ['阶段', entry.error_stage || entry.phase], ['错误代码', entry.error_code], ['运行时错误', entry.runtime_code], ['原因代码', entry.error_reason], ['请求', entry.request_kind], ['方法', entry.method], ['HTTP 状态', entry.http_status], ['请求耗时', typeof entry.duration_ms === 'number' ? `${entry.duration_ms} ms` : undefined], ['安全操作状态', entry.security_status], ['2FA 已保存', typeof entry.totp_reset === 'boolean' ? String(entry.totp_reset) : undefined], ['退出请求已接受', typeof entry.devices_logged_out === 'boolean' ? String(entry.devices_logged_out) : undefined], ['凭证已启用', typeof entry.credential_enabled === 'boolean' ? String(entry.credential_enabled) : undefined]].filter(([,value]) => value !== undefined && value !== '');
    const requestMeta = entry.event === 'request' ? `<span class="account-log-request-meta">${entry.method ? `<code>${escapeHTML(entry.method)}</code>` : ''}${entry.http_status ? `<code>HTTP ${entry.http_status}</code>` : ''}${typeof entry.duration_ms === 'number' ? `<span>${entry.duration_ms} ms</span>` : ''}</span>` : '';
    return `<div class="account-log-entry ${level === 'error' ? 'is-error' : level === 'warn' ? 'is-warning' : ''}"><div class="account-log-clock"><time title="${escapeHTML(date(entry.time))}">${escapeHTML(logTime(entry.time))}</time><small title="与上一条已记录事件的间隔">${interval ? `+${escapeHTML(interval)}` : `#${entry.id}`}</small></div><span class="account-log-kind">${level === 'error' ? '错误' : level === 'warn' ? '提醒' : entry.event === 'request' ? '请求' : ['committed', 'succeeded'].includes(entry.status) ? '完成' : '进度'}</span><details data-log-key="${escapeHTML(entryKey)}"${opened.has(entryKey) ? ' open' : ''}><summary>${accountIcon('chevron')}<span class="account-log-message"><strong class="account-log-title">${escapeHTML(summary.title)}</strong>${summary.detail ? `<span class="account-log-detail">${escapeHTML(summary.detail)}</span>` : ''}${requestMeta}${code ? `<code class="account-log-inline-code">${escapeHTML(code)}</code>` : ''}</span></summary><div class="account-log-event-detail"><dl>${facts.map(([label,value]) => `<div><dt>${label}</dt><dd><code>${escapeHTML(String(value))}</code></dd></div>`).join('')}</dl><pre>${escapeHTML(JSON.stringify(projectLogEntry(entry), null, 2))}</pre></div></details></div>`;
  }).join('');
}
export function downloadLogReport(report) {
  const url = URL.createObjectURL(new Blob([JSON.stringify(report, null, 2)], { type: 'application/json' }));
  const anchor = document.createElement('a'); anchor.href = url; anchor.download = `login-diagnostics-${report.jobs[0]?.id || 'task'}.json`; anchor.click(); URL.revokeObjectURL(url);
}
export function accountIcon(name) {
  if (name === 'upload') return '<svg class="login-control-icon" viewBox="0 0 20 20" aria-hidden="true"><path d="M10 13V3m-4 4 4-4 4 4M3 13v4h14v-4"/></svg>';
  const paths = { check: 'm4 10 4 4 8-8', alert: 'M10 6v5M10 14h.01M10 2a8 8 0 1 1 0 16 8 8 0 0 1 0-16', logout: 'M9 3H4v14h5M11 6l4 4-4 4M7 10h10', edit: 'm12.5 3.5 4 4M4 12l9-9 4 4-9 9-5 1zM11 17h6', down: 'm5 7 5 5 5-5', reset: 'M4 7a6.5 6.5 0 1 1-.4 5M4 3v4h4', more: 'M3 10h.01M10 10h.01M17 10h.01', login: 'M11 3h5v14h-5M3 10h10M9 6l4 4-4 4', user: 'M13 6a3 3 0 1 1-6 0 3 3 0 0 1 6 0M4 17v-2c0-5 12-5 12 0v2', delete: 'M3 5h14M7 5V3h6v2M5 5l1 12h8l1-12M8 8v6M12 8v6', task: 'M6 3h8v3H6zM6 5H4v13h12V5h-2M7 10h6M7 14h6', logs: 'M4 3h12v14H4zM7 7h6M7 10h6M7 13h4', refresh: 'M16 7a6.5 6.5 0 1 0 .4 5M16 3v4h-4', copy: 'M7 7h10v10H7zM13 7V3H3v10h4', download: 'M10 2v11m-4-4 4 4 4-4M3 13v4h14v-4', search: 'M13 13l4 4M14 8a6 6 0 1 1-12 0 6 6 0 0 1 12 0', chevron: 'm7 5 5 5-5 5' };
  return `<svg class="login-control-icon" viewBox="0 0 20 20" aria-hidden="true"><path d="${paths[name] || paths.logs}"/></svg>`;
}
export function logTime(value) {
  const parsed = new Date(value);
  return Number.isNaN(parsed.getTime()) ? '时间未知' : parsed.toLocaleTimeString('zh-CN', { hour12: false, hour: '2-digit', minute: '2-digit', second: '2-digit', fractionalSecondDigits: 3 });
}
function logInterval(start, end) {
  const milliseconds = Date.parse(end) - Date.parse(start);
  if (!Number.isFinite(milliseconds) || milliseconds < 0) return '';
  if (milliseconds < 1000) return `${milliseconds} ms`;
  if (milliseconds < 60000) return `${(milliseconds / 1000).toFixed(2)} s`;
  return `${Math.floor(milliseconds / 60000)}m ${(milliseconds % 60000 / 1000).toFixed(1)}s`;
}
export function logTiming(entries) {
  return entries.length > 1 ? logInterval(entries[0].time, entries.at(-1).time) : '';
}
export function logRetention(saved) {
  if (!saved) return '';
  return [saved.legacy ? '早期任务缺少完整步骤记录。' : '', saved.truncated ? `日志开头已超出保留范围，当前从事件 #${saved.entries?.[0]?.id || '未知'} 开始；最多保留 200 条。` : '', saved.entries?.some(entry => entry.event === 'request_log_limit') ? '请求明细已达到 128 条上限；后续仍记录阶段变化与最终结果。' : ''].filter(Boolean).join(' ');
}
function logEntrySummary(entry, job) {
  const phase = entry.error_stage ? diagnosticStage(entry.error_stage) : entry.phase ? phaseLabel(entry.phase) : '';
  const reason = entry.error_reason ? logReasonLabel(entry.error_reason) : entry.error_code ? messageFor(entry.error_code) : '';
  if (entry.event === 'request_log_limit') return { title: '请求明细已达记录上限', detail: '后续继续记录阶段变化与最终结果' };
  if (entry.event === 'request') return { title: requestLabels[entry.request_kind] || '认证请求', detail: [entry.http_status >= 400 ? httpStatusLabel(entry.http_status) : '', reason || (entry.failed ? '请求传输失败' : ''), phase].filter(Boolean).join(' · ') };
  if (entry.error_code === 'runtime_failed' && entry.runtime_code === 'service_error' && !entry.error_reason) {
    const status = entry.http_status || (job && entry.revision === job.revision && entry.error_stage === job.error_stage && entry.runtime_code === job.runtime_code ? job.http_status : 0);
    return { title: status ? httpStatusLabel(status) : '认证服务返回了服务端错误', detail: phase };
  }
  // Event titles use only facts recorded at that moment, never the job's final security flags.
  const title = reason || (['running', 'exchanging', 'validating'].includes(entry.status) && phase ? phase : entry.status === 'succeeded' && isSecurityJob(job) ? '安全操作完成' : labels[entry.status] || '状态已更新');
  const detail = reason ? phase : phase && phase !== title ? phase : '';
  return { title, detail };
}
export function logEntryIsIssue(entry) { return ['warn', 'error'].includes(entry.level) || !!entry.error_code || !!entry.failed || entry.http_status >= 400; }
export function filterLogEntries(entries, job, filter = 'all', query = '') {
  const terms = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  return entries.filter(entry => {
    if (filter === 'errors' && !logEntryIsIssue(entry)) return false;
    const summary = logEntrySummary(entry, job);
    const text = [summary.title, summary.detail, entry.id, entry.time, entry.status, entry.phase, entry.error_code, entry.error_stage, entry.error_reason, entry.runtime_code, entry.request_kind, entry.method, entry.http_status, entry.duration_ms].join(' ').toLowerCase();
    return terms.every(term => text.includes(term));
  });
}
export function buildLogReport(jobs, cache, context = {}) {
  // Reports use an explicit field list; never serialize a Job or runtime response wholesale.
  const fields = ['id', 'revision', 'method', 'intent', 'action', 'automatic', 'status', 'phase', 'error_code', 'error_stage', 'error_reason', 'runtime_code', 'http_status', 'created_at', 'updated_at', 'auto_commit', 'enable_credential', 'credential_enabled', 'security_status', 'totp_reset', 'devices_logged_out', 'reauthorize', 'logout_all_devices'];
  return {
    schema_version: 2, generated_at: new Date().toISOString(),
    time_zone: Intl.DateTimeFormat().resolvedOptions().timeZone,
    ui_version: context.ui_version, runtime_version: context.runtime_version,
    scope: context.scope || 'current', history_limited: !!context.history_limited,
    read_incomplete: !!context.read_incomplete || jobs.some(job => !cache.has(idOf(job)) || cache.get(idOf(job)).revision !== job.revision),
    export_scope: 'Selected task; all loaded events, independent of display search and severity filters.',
    jobs: jobs.map(job => {
      const stored = cache.get(idOf(job));
      const booleans = new Set(['automatic', 'auto_commit', 'enable_credential', 'credential_enabled', 'totp_reset', 'devices_logged_out', 'reauthorize', 'logout_all_devices']);
      const facts = Object.fromEntries(fields.filter(field => ['revision', 'http_status'].includes(field) ? Number.isSafeInteger(job[field]) : booleans.has(field) ? typeof job[field] === 'boolean' : typeof job[field] === 'string').map(field => [field, job[field]]));
      const events = (stored?.entries || []).map(projectLogEntry);
      return { ...facts, id: idOf(job), operation: operationLabel(facts), result: jobLabel(facts),
        diagnosis: jobDiagnostic(facts), advice: facts.error_code || ['security_uncertain','commit_unknown','saved_not_adopted'].includes(facts.status) ? diagnosticAdvice(facts) : '',
        log_loaded: !!stored, legacy: !!stored?.legacy, truncated: !!stored?.truncated,
        log_revision: stored?.revision ?? null, log_matches_job_revision: !!stored && stored.revision === job.revision,
        request_details_limited: events.some(entry => entry.event === 'request_log_limit'),
        retained_count: stored?.retained_count ?? events.length,
        first_event_id: events[0]?.id ?? null, last_event_id: events.at(-1)?.id ?? null,
        recorded_span: logTiming(events) || null, events };
    }),
  };
}
export function logReportText(report) {
  const lines = [`Credential Ops 操作排查 · UI ${report.ui_version || 'unknown'} · 运行时 ${report.runtime_version || 'unknown'}`, `导出时间：${report.generated_at} · 时区 ${report.time_zone}`, '范围：所选任务的全部已加载事件（不受搜索和异常筛选影响）'];
  if (report.read_incomplete) lines.push('读取尚未完成，以下仅为已加载内容。');
  for (const job of report.jobs) {
    lines.push('', `${job.operation} · ${job.result}`, `任务：${job.id}`, `开始：${job.created_at || '未知'}`, `记录跨度：${job.recorded_span || '未提供'}`);
    if (job.error_code) lines.push(`错误：${job.error_code} · 阶段：${job.error_stage || '未记录'} · 原因：${job.error_reason || (job.http_status ? httpStatusLabel(job.http_status) : '未记录')}`);
    if (job.runtime_code) lines.push(`运行时错误：${job.runtime_code}`);
    if (job.http_status) lines.push(`HTTP 状态：${job.http_status}`);
    if (job.diagnosis) lines.push(`诊断：${job.diagnosis}`);
    if (job.advice) lines.push(`建议：${job.advice}`);
    if (!job.log_loaded || job.legacy || job.truncated) lines.push(`完整性：${!job.log_loaded ? '日志尚未读取' : [job.legacy ? '早期记录不完整' : '', job.truncated ? '开头已截断' : ''].filter(Boolean).join('；')}`);
    if (job.request_details_limited) lines.push('请求明细已达到记录上限；后续仅记录阶段变化与最终结果。');
    if (job.log_loaded && !job.log_matches_job_revision) lines.push('任务状态已更新，事件记录与当前任务版本尚未同步；请刷新后重新导出。');
    lines.push('事件（原始 UTC 时间）：');
    for (const entry of job.events) {
      const summary = logEntrySummary(entry, job);
      lines.push(`${entry.time} #${entry.id} [${entry.level}] ${summary.title}${summary.detail ? ' · ' + summary.detail : ''}`, JSON.stringify(entry));
    }
  }
  return lines.join('\n');
}
function logReasonLabel(reason) {
  return callbackReasons[reason] || networkReasons[reason] || ({
    human_verification: '需要完成人机验证', browser_verification_timeout: '网站自动检查超时', browser_verification_required: '网站验证尚未完成', email_verification: '需要邮箱验证码', phone_verification: '需要手机验证',
    unsupported_request: '当前登录服务暂不支持此授权步骤', unsupported_navigation: '暂不支持当前页面跳转', submit_unavailable: '未找到继续按钮',
    totp_method_unconfirmed: '无法确认验证码方式', workspace_selection: '需要选择工作区', account_selection: '需要选择账号',
    unexpected_dialog: '出现额外对话框', unexpected_download: '出现非预期下载', unsupported_page: '未识别当前登录页面',
    upstream_rejected: '官方页面拒绝验证', proxy_connection_failed: '代理连接失败',
    session_unconfirmed: '未确认网页登录会话', authentication_not_advanced: '验证响应未确认流程前进', response_invalid: '认证响应格式无效', response_too_large: '认证响应超过大小限制', response_read_failed: '认证响应读取失败',
    totp_factor_missing: '未找到可用的 2FA 验证方式', sentinel_unavailable: '官方登录安全组件未就绪',
  })[reason] || reason;
}

// A selection is tied to a single account detail response and an exact
// directory member. The list endpoint is a display hint, never write authority.
export function sameAccountBinding(detail, account) {
  return !!detail && !!account && detail.id === account.id && detail.revision === account.revision &&
    (detail.auth_id || '') === (account.auth_id || '') && (detail.identity_version || '') === (account.identity_version || '');
}

export class AccountTargets {
  phase = 'idle';
  options = [];
  selected = null;
  invalid = false;
  #verified = false;
  #byID = new Map();

  begin() { this.phase = 'loading'; }
  fail() { this.phase = this.#verified ? 'stale' : 'error'; }

  accept(items) {
    const seen = new Set(), rows = [];
    if (!Array.isArray(items)) throw Error('invalid_targets');
    for (const item of items) {
      const id = item?.auth_id;
      if (typeof id !== 'string' || !id.trim() || seen.has(id) || typeof item.can_update !== 'boolean') throw Error('invalid_target');
      seen.add(id);
      if (!item.can_update) continue;
      const fields = [item.auth_index,item.identity_version,item.email,item.account_id,item.user_id];
      if (fields.some(value => value != null && typeof value !== 'string')) throw Error('invalid_target');
      rows.push({id, label:'更新 ' + (item.email ? item.email + ' · ' + id : id), binding:JSON.stringify(fields)});
    }
    if (rows.length !== this.options.length || rows.some((row,i) =>
      row.id !== this.options[i].id || row.binding !== this.options[i].binding)) {
      this.options = rows;
      this.#byID = new Map(rows.map(row => [row.id,row]));
    }
    this.#verified = true;
    if (this.selected && this.#byID.get(this.selected.id)?.binding !== this.selected.binding) this.invalid = true;
    this.phase = rows.length ? 'ready' : 'empty';
  }

  choose(option) {
    this.selected = option;
    this.invalid = !!option && this.#byID.get(option.id)?.binding !== option.binding;
  }

  allowed(id) {
    if (this.invalid || this.phase === 'idle' || this.phase === 'loading') return false;
    if (!this.selected) return id === '';
    return this.phase === 'ready' && id === this.selected.id && this.#byID.get(id)?.binding === this.selected.binding;
  }
}

// Only scalar list metadata may outlive a response. Both proxy URLs can
// contain userinfo, even on old hosts. Read them from the editor detail only.
const accountFields = new Set([
  'id','revision','email','masked_email','label','plan_type','auth_id','auth_index','identity_version',
  'binding_read_error','credentials_error','proxy_source','proxy_error','security_pending','pending_upload_job_id',
  'health_status','health_reason','last_checked_at','next_check_at','last_login_at','auto_relogin',
  'attention_required','consecutive_failures','last_job_id','last_job_status','last_job_created_at',
  'last_job_automatic','last_job_phase','last_job_intent','last_job_auto_commit','last_job_credential_enabled',
  'last_job_error_code','last_job_error_stage','last_job_error_reason','last_job_action','last_job_security_status',
  'last_job_totp_reset','last_job_devices_logged_out',
]);

export function accountMetadata(item) {
  const row = {};
  for (const key of Object.keys(item)) {
    if (!accountFields.has(key)) continue;
    const value = item[key];
    if (value != null && typeof value === 'object') throw Error('invalid_account');
    row[key] = value;
  }
  return row;
}

function sameRow(a, b) {
  if (!a) return false;
  if (a === b) return true;
  const fields = Object.keys(b);
  return fields.length === Object.keys(a).length && fields.every(k => Object.hasOwn(a,k) && a[k] === b[k]);
}

export class AccountList {
  #byID = new Map();
  #last;
  constructor(items = [], previous, validator = '') {
    if (!Array.isArray(items)) throw Error('invalid_account_list');
    const totals = {all:items.length,attention:0,active:0,linked:0};
    this.rows = Object.freeze(items.map(item => {
      if (typeof item?.id !== 'string' || !item.id.trim() || !Number.isSafeInteger(item.revision) ||
          this.#byID.has(item.id)) throw Error('invalid_account');
      const prior = previous?.get(item.id);
      const fields = item === prior ? item : accountMetadata(item);
      const row = sameRow(prior,fields) ? prior : Object.freeze(fields);
      this.#byID.set(row.id,row);
      if (row.auth_id) totals.linked++;
      if (needsAttention(row)) totals.attention++;
      if (activeStates.has(row.last_job_status)) totals.active++;
      return row;
    }));
    this.totals = Object.freeze(totals);
    this.validator = validator;
    Object.freeze(this);
  }
  get(id) { return this.#byID.get(id); }
  filter(status, text) {
    const query = text.trim().toLocaleLowerCase();
    if (!query && status === 'all') return this.rows;
    if (this.#last?.status === status && this.#last.query === query) return this.#last.result;
    const result = Object.freeze(this.rows.filter(row => {
      if (status === 'active' && !activeStates.has(row.last_job_status)) return false;
      if (status === 'linked' && !row.auth_id) return false;
      if (status === 'attention' && !needsAttention(row)) return false;
      return !query || [row.email,row.label,row.auth_id,planLabel(row.plan_type)]
        .some(value => String(value || '').toLocaleLowerCase().includes(query));
    }));
    this.#last = {status,query,result};
    return result;
  }
}

export function readAccountPage(data, validator, basis, current) {
  if (!data || typeof data !== 'object' || data.error || (validator && !/^[a-f0-9]{64}$/.test(validator))) throw Error('invalid_account_list');
  if (Object.hasOwn(data,'same_as')) {
    if (!basis || basis !== validator || current?.validator !== basis || data.same_as !== basis ||
        data.total !== current.rows.length || Object.keys(data).length !== 2) throw Error('invalid_account_receipt');
    return current;
  }
  if (!Array.isArray(data.items)) throw Error('invalid_account_list');
  return new AccountList(data.items,current,validator);
}
