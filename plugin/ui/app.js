import { BrowserAuthorization, WorkspaceAdmission, ruleEntry, targetEntry, parseWorkspaceRoute } from './workspace.js';
import { ManagementClient, isDiscarded } from './client.js';

const $ = (id) => document.getElementById(id);
const lifetime = new AbortController();
function listen(target, event, handler, options) {
  target.addEventListener(event, handler, { ...options, signal: lifetime.signal });
}
let workspaceGeneration = 0;
const state = {
  connected: false,
  backend: null,
  targetsFresh: false,
  providerDirectoryVerified: true,
  targets: [],
  questions: [],
  rules: [],
  orphanedHandling: [],
  actions: [],
  metrics: null,
  runs: [],
  run: null,
  readingRun: null,
  pendingManual: null,
  historyOffset: 0,
  historyTotal: null,
  historyOrigin: null,
  poll: null,
  pollFailures: 0,
  release: null,
  settings: {},
  scopeBatch: '', scopeRule: '', batchOffset: 0, activityTotal: 0, activityRows: null,
  receiptBatch: '',
  page: 'login',
  manualView: 'results',
  readingExpanded: false,
  releaseBlocked: true,
  releaseAction: null,
  compareRun: null,
  sampleOffset: 0,
  reads: { questions: 0, run: 0, history: 0, activity: 0, operations: 0, targets: 0, settings: 0, refresh: 0, preview: 0, editor: 0 },
  busy: new Set(),
  editor: null,
  resourceStatus: {},
};
const value = (id) => $(id).value.trim();
const managementPrefix = '/v0/management/plugins/credential-ops';
const browserAuth = new BrowserAuthorization(managementPrefix);
const workspaceStorage = `credential-ops:workspace:${managementPrefix}`;
const client = new ManagementClient(managementPrefix, key => {
  if (pageAccess && syncStoredAccess()) return;
  const firstEntry = pageAccess && !pageAccess.restoring && !state.connected;
  const message = firstEntry ? '输入的管理密钥未通过 CPA 鉴权，请重新输入。' : '当前浏览器的管理鉴权已失效，请输入有效密钥。后台授权状态需在登录后核对。';
  disconnect(message, true, { expectedKey: key, retryKey: firstEntry && $('connection-dialog').open });
});
const api = async (path, method = 'GET', body, options) => {
  try { return await (method === 'GET' && !options?.fresh && pageAccess?.admission?.take(state.page, path) || client.request(path, method, body, options)); }
  catch (error) {
    if (evaluation && error.detail?.startsWith('blocked: provider ')) error.message = evaluation.reasonLabel(error.detail);
    throw error;
  }
};

let loginWorkbench, taskCenter, evaluation;
const accountsOptions = {
  listen,
  request: (path, method = 'GET', body, idempotencyKey, options) =>
    method === 'GET' && !options?.fresh && pageAccess?.admission?.take('login', '/login' + path) ||
    client.requestHostLogin(path, method, body, idempotencyKey, options),
  connected: () => state.connected,
  visible: () => pageDisplayed(),
  onFreshness: (failed, loading) => { if (state.connected && state.page === 'login') renderFreshness(failed, loading); },
  onCommitted: () => {
    evaluation?.invalidateTargets();
    if (state.page !== 'login') return refresh();
  },
};
const taskOptions = {
  request: path => api(path), connected: () => state.connected,
  visible: () => state.page === 'tasks' && pageDisplayed(), epoch: () => client.epoch,
  onFreshness: (failed, loading) => { if (state.connected && state.page === 'tasks') renderFreshness(failed, loading); },
};
function refresh() {
  if (state.page === 'login') return loginWorkbench.refresh();
  if (state.page === 'tasks') return taskCenter.refresh();
  // A user refresh must not coalesce with an earlier automatic projection.
  client.leaveDisplay();
  return evaluation.refresh();
}

function renderAdmission() {
  if (evaluation) evaluation.renderAdmission();
  else $('refresh').disabled = !state.connected || $('refresh').getAttribute('aria-busy') === 'true';
}

let noticeTimer;
const feedbackScope = () => `${client.epoch}:${state.page}:${state.page === 'manual' ? state.manualView : ''}`;
function clearNotice() {
  clearTimeout(noticeTimer);
  delete $('notice').dataset.ruleDeleteReceipt;
  $('notice').classList.add('hidden');
  $('notice').textContent = '';
  if ($('notice').parentNode !== $('main')) $('main').prepend($('notice'));
}

function notice(message, error = false, before = null) {
  clearNotice();
  if (before) $(before).before($('notice'));
  $('notice').textContent = message;
  $('notice').classList.remove('hidden');
  $('notice').classList.toggle('error', error);
  const dialog = document.querySelector('dialog[open], .inline-editor:not(.hidden)');
  if (error && !before && dialog && dialog.id !== 'release-dialog') {
    let feedback = dialog.querySelector('.dialog-message');
    if (!feedback) {
      feedback = document.createElement('div');
      feedback.className = 'notice error dialog-message';
      feedback.setAttribute('role', 'alert');
      dialog.querySelector('.dialog-heading').after(feedback);
    }
    feedback.textContent = message;
    feedback.tabIndex = -1;
    if (!dialog.querySelector('[aria-invalid="true"]')) feedback.focus({ preventScroll: false });
  }
  if (!error) noticeTimer = setTimeout(clearNotice, 6000);
}

function localFeedback(button, message) {
  const original = button.textContent;
  button.style.minWidth = `${button.getBoundingClientRect().width}px`;
  button.textContent = message;
  $('local-feedback').textContent = message;
  setTimeout(() => {
    if (button.isConnected && button.textContent === message) { button.textContent = original; button.style.removeProperty('min-width'); }
  }, 2500);
}

let actionRequest = null;
function actionDialog({ title, description, confirm = '确认', input = false, danger = false, submit }) {
  if ($('action-dialog').open) return;
  $('action-title').textContent = title;
  $('action-description').textContent = description;
  $('action-name-field').hidden = !input;
  $('action-name').required = input;
  $('action-name').value = '';
  $('action-error').classList.add('hidden');
  $('action-name').removeAttribute('aria-invalid');
  $('action-confirm').textContent = confirm;
  $('action-confirm').className = danger ? 'danger' : 'primary';
  actionRequest = { submit, input, epoch: client.epoch };
  $('action-dialog').showModal();
  $(input ? 'action-name' : 'action-cancel').focus();
}

function markFieldError(id, message, focus = true) {
  const field = $(id);
  const errorID = `${id}-error`;
  let feedback = $(errorID);
  if (!feedback) {
    feedback = document.createElement('span');
    feedback.id = errorID;
    feedback.className = 'field-error';
    feedback.setAttribute('role', 'alert');
    (field.closest('.rule-stepper, .rule-object-options') || field).after(feedback);
  }
  if (feedback.textContent !== message) feedback.textContent = message;
  field.setAttribute('aria-invalid', 'true');
  field.setAttribute('aria-describedby', [...new Set((field.getAttribute('aria-describedby') || '').split(' ').filter(Boolean).concat(errorID))].join(' '));
  if (focus) {
    field.closest('details')?.setAttribute('open', '');
    field.focus();
  }
  return feedback;
}

async function safely(action, key = '', button = null) {
  if (key && state.busy.has(key)) return;
  if (key) state.busy.add(key);
  const scope = feedbackScope();
  if (key) document.querySelectorAll('.dialog-message').forEach((node) => node.remove());
  const originalContent = button ? [...button.childNodes] : [];
  if (key === 'submit-run') renderAdmission();
  const busyLabel = key.includes('save') || key === 'save-rule' ? '保存中…' : key.includes('refresh') ? '读取状态中…' : key === 'connect' ? '连接中…' : '';
  if (button) {
    button.style.minWidth = `${button.getBoundingClientRect().width}px`;
    button.disabled = true;
    button.setAttribute('aria-busy', 'true');
    if (busyLabel) button.textContent = busyLabel;
  }
  try {
    return await action();
  } catch (error) {
    if (!isDiscarded(error) && scope === feedbackScope() && !(key === 'save-rule' && error.field)) notice(error.message || '操作失败，请重试。', true);
  } finally {
    if (key) state.busy.delete(key);
    if (button) {
      button.removeAttribute('aria-busy');
      button.disabled = false;
      button.style.removeProperty('min-width');
      if (busyLabel && button.textContent === busyLabel) button.replaceChildren(...originalContent);
    }
    renderAdmission();
  }
}

function updateFreshness() {
  if (state.page === 'login' || state.page === 'tasks') return;
  const resources = state.page === 'manual' ? ['targets','questions','history'] : ['targets','questions','actions','rules','activity','metrics','settings'];
  const statuses = resources.map(name => state.resourceStatus[name]);
  renderFreshness(statuses.includes('error'), statuses.includes('loading'));
}
function renderFreshness(failed, loading) {
  $('data-state').textContent = failed ? '部分数据更新失败，请刷新重试' : loading ? '正在读取页面数据…' : `更新于 ${new Date().toLocaleTimeString('zh-CN', { hour12: false })}`;
  $('data-state').classList.toggle('stale', failed);
}

const backendLabels = {
  unconfigured: '后台未配置', waiting: '后台等待 CPA 就绪', ready: '后台管理授权已验证',
  invalid: '后台管理授权需要更新', restricted: '后台访问受限', rate_limited: '后台请求受限流',
  error: '后台配置异常', closing: '后台正在关闭',
};

let pageAccess = null, connectionTimer = null, candidateClient = null;
let statusSequence = 0, statusNextRead = 0, statusError = '', statusFailures = 0;
let editorRevision = null, backendWritePending = false, pageSuspended = false;

function validBackend(data) {
  if (!data || !Number.isSafeInteger(data.revision) || data.revision < 0 ||
      !Object.hasOwn(backendLabels, data.state) || typeof data.configured !== 'boolean') {
    throw new Error('后台连接状态格式无效，请刷新核对插件版本。');
  }
  return data;
}

function accessStatusLabel(backend) {
  if (pageAccess?.readError && state.connected) return '后台状态更新失败，状态待读取';
  return backend ? backendLabels[backend.state] : '后台状态待读取';
}

function renderConnection() {
  const backend = state.backend;
  const label = backendWritePending ? '正在核实后台配置' : accessStatusLabel(backend);
  const browser = state.connected ? '当前浏览器已通过 CPA 鉴权。' : '当前浏览器尚未验证。';
  const source = backend?.source === 'deployment' ? '（部署 Secret）' : '';
  const problem = { management_invalid_response: 'CPA 管理接口返回的格式无效', connection_invalidation_save_failed: '失效密钥已停用，后台正在等待私有目录可写以保存失效标记' }[backend?.code] || backend?.code;
  const diagnostic = problem ? `（${problem}）` : '';
  const retryAt = Date.parse(backend?.next_attempt_at);
  const retryLabel = backend?.code === 'connection_invalidation_save_failed' ? '下次保存失效标记' : '后台下次核验时间';
  const retry = Number.isFinite(retryAt) ? `${retryLabel} ${new Date(retryAt).toLocaleTimeString('zh-CN', { hour12: false })}。` : '';
  $('connection-status').textContent = [browser, state.connected && (pageAccess?.readError || !backend ? '后台状态待读取。' : label + source + diagnostic + '。'), retry, pageAccess?.readError, statusError].filter(Boolean).join(' ');
  const checkingKey = !state.connected && !!(pageAccess?.admitting || pageAccess?.reading);
  const submittingKey = checkingKey && state.busy.has('connect');
  $('login-connect').textContent = submittingKey && !pageAccess.restoring ? '连接中' : '未连接';
  $('connection-open').setAttribute('aria-busy', String(checkingKey));
  // The compact label reports browser access while the first status read is in flight.
  // Only an explicit backend answer can mark management as ready or unconfigured.
  const verifiedStatus = !pageAccess?.readError && !backendWritePending && (!backend || backend.state === 'ready') ? '已连接' : label;
  $('connection-top').hidden = !state.connected;
  $('connection-top').title = state.connected ? browser + label : '';
  $('connection-state').textContent = state.connected ? verifiedStatus : '未连接';
  $('connection-top').dataset.backend = backendWritePending ? 'checking' : pageAccess?.readError ? 'stale' : backend?.state || '';
  $('disconnect').hidden = !pageAccess;
  $('connection-submit').textContent = state.connected ? (backend?.configured ? '更新后台密钥' : '保存后台连接') : submittingKey ? '连接中…' : '连接';
  $('connection-clear').hidden = !state.connected || !backend || (backend.state === 'unconfigured' && !backend.can_migrate);
  $('connection-clear').disabled = backendWritePending || !Number.isSafeInteger(editorRevision);
  $('management-key').required = !state.connected;
  $('management-key').placeholder = state.connected ? '留空使用当前浏览器的密钥' : '输入管理密钥';
}

function showConnectionDialog() {
  editorRevision = state.backend?.revision ?? null;
  renderConnection();
  $('connection-dialog').showModal();
  if (pageAccess && !backendWritePending && (state.connected || !pageAccess.admitting)) void readConnection(pageAccess);
}

function scheduleConnectionRead() {
  clearTimeout(connectionTimer);
  if (!pageAccess || !pageDisplayed() || backendWritePending || pageAccess.reading || !state.connected && pageAccess.admitting) return;
  connectionTimer = setTimeout(() => readConnection(pageAccess), Math.max(0, statusNextRead - Date.now()));
}

function restoreManagementConnection() {
  const key = browserAuth.savedKey();
  if (key) return connectManagement(key, { restoring: true });
  if (key === null) notice('浏览器未允许本地存储，本次页面需输入管理密钥。');
}

function establishBrowserAccess(access) {
  if (state.connected || pageAccess !== access) return;
  if (syncStoredAccess()) return;
  const focusConnection = document.activeElement === $('connection-open') || (!access.restoring && $('connection-dialog').open);
  browserAuth.verified(access);
  state.connected = true;
  document.body.classList.add('connected');
  $('data-state').textContent = '正在读取页面数据…';
  $('management-key').value = '';
  if (!access.restoring) $('connection-dialog').close();
  renderConnection();
  if (focusConnection) $('connection-top').focus({ preventScroll: true });
  rememberWorkspace();
  renderAdmission();
  evaluation?.connected();
  openCurrentWorkbench();
  if (state.page === 'manual') evaluation?.resumeManualReceipts();
  evaluation?.schedulePoll();
  if (!access.expectedStorage) notice('当前浏览器未能保存身份。重新打开页面时需要再次输入管理密钥。');
}

function admitWorkspace(access, fetchStatus = true) {
  if (pageAccess !== access || access.admitting) return access.admitting;
  const firstPage = state.page === 'login' ? loginWorkbench.entryResource
    : state.page === 'tasks' ? taskCenter.entryResource(workspaceRoute.ref)
    : state.page === 'manual' ? targetEntry : ruleEntry;
  const generation = workspaceGeneration;
  const admission = access.admission = new WorkspaceAdmission(state.page, firstPage, path => client.request(path),
    () => pageAccess === access && generation === workspaceGeneration && pageDisplayed());
  access.openingRead = admission.verified;
  access.admitting = (async () => {
    try {
      await admission.verified;
      if (pageAccess !== access) return;
      establishBrowserAccess(access);
    } catch (error) {
      if (pageAccess !== access || isDiscarded(error)) return;
      // A failure in one resource cannot decide the browser's access to another.
      // A definitive host rejection has already ended this session in the client.
    } finally {
      access.openingRead = null;
    }
    if (fetchStatus && pageAccess === access && !access.reading && pageDisplayed()) await readConnection(access);
  })().finally(() => {
    access.admitting = null;
    if (pageAccess === access) {
      if (!state.connected) renderConnection();
      scheduleConnectionRead();
    }
  });
  if (!state.connected) renderConnection();
  return access.admitting;
}

async function readConnection(access) {
  if (!access || access !== pageAccess || backendWritePending) return;
  if (access.reading) return access.reading;
  const sequence = ++statusSequence;
  access.reading = (async () => {
    try {
      const backend = validBackend(await api('/connection'));
      if (pageAccess !== access || sequence !== statusSequence) return;
      if (syncStoredAccess()) return;
      const first = !access.seenBackend;
      access.seenBackend = true;
      const previous = state.backend?.state;
      state.backend = backend;
      if (state.connected) {
        const recovered = !!access.readError;
        access.readError = '';
        if (recovered || previous !== backend.state) renderAdmission();
        if (!first) evaluation?.recoverVisibleData(previous !== backend.state);
      }
      if (editorRevision === null && $('connection-dialog').open) editorRevision = backend.revision;
      statusFailures = 0;
      if (access.readError && !state.connected) clearNotice();
      access.readError = '';
      statusNextRead = Date.now() + (backend.state === 'waiting' ? 5000 : 30000);
      const { command: setup, retryAt } = browserAuth.setupPlan(access, backend, first);
      if (retryAt) statusNextRead = Math.min(statusNextRead, retryAt);
      establishBrowserAccess(access);
      if (setup) await changeBackend(access, 'PUT', backend.revision, setup.mode, '', setup);
    } catch (error) {
      if (pageAccess !== access || sequence !== statusSequence || isDiscarded(error)) return;
      access.readError = `${state.connected ? '后台授权状态更新失败。' : '页面数据暂不可达。'}${error.message}`;
      if (state.connected) renderAdmission();
      statusFailures++;
      const delay = Math.min(60000, 2000 * 2 ** Math.min(statusFailures - 1, 5));
      statusNextRead = Date.now() + Math.max(error.retryAfterMs || 0, error.status === 403 ? 30000 : delay);
      if (!state.connected) {
        notice(access.readError + ' 将自动重试读取。', true);
        if (!access.admitting && ![401, 403, 429].includes(error.status)) void admitWorkspace(access, false);
      }
    } finally {
      if (pageAccess === access) {
        access.reading = null;
        renderConnection();
        scheduleConnectionRead();
      }
    }
  })();
  if (!state.connected) renderConnection();
  return access.reading;
}

function connectManagement(key, { restoring = false } = {}) {
  key = key.trim();
  if (!key) return;
  if (pageAccess?.key === key) return readConnection(pageAccess);
  clearTimeout(connectionTimer);
  client.open(key);
  pageAccess = browserAuth.open(key, restoring);
  statusFailures = 0;
  statusNextRead = 0;
  statusError = '';
  return restoring ? admitWorkspace(pageAccess) : readConnection(pageAccess);
}

async function changeBackend(access, method, revision, mode, replacement = '', setup = null) {
  if (pageAccess !== access || !Number.isSafeInteger(revision) || backendWritePending) return;
  if (syncStoredAccess()) return;
  const saved = browserAuth.savedKey();
  const switching = !!replacement && replacement !== access.key;
  const transport = switching ? new ManagementClient(managementPrefix, () => {
    throw Object.assign(new Error('输入的密钥未通过 CPA 鉴权。'), { status: 401 });
  }) : client;
  if (switching) { candidateClient = transport; transport.open(replacement); }
  backendWritePending = true;
  const sequence = ++statusSequence;
  const current = () => pageAccess === access && statusSequence === sequence;
  clearTimeout(connectionTimer);
  renderConnection();
  try {
    // An interrupted page may only reconcile an attempted write with a read.
    browserAuth.rememberIntent({ attempted: true });
    const body = method === 'PUT' ? { revision, mode } : { revision };
    const next = validBackend(await transport.request('/connection', method, body));
    if (!current()) return;
    if (browserAuth.savedKey() !== saved) return syncStoredAccess();
    if (switching) {
      const remembered = browserAuth.remember(access, replacement);
      client.open(replacement);
      access.admission = null;
      loginWorkbench?.reset();
      if (state.page === 'login') loginWorkbench.open({focus:false});
      if (!remembered) notice('已更新后台授权，但浏览器未能保存新身份。', true);
    }
    const backendChanged = next.state !== state.backend?.state;
    state.backend = next;
    if (switching && state.page !== 'login' && pageDisplayed()) void safely(refresh);
    else if (backendChanged) evaluation?.recoverVisibleData(true);
    renderAdmission();
    if (statusError && $('notice').textContent === statusError) clearNotice();
    access.readError = statusError = '';
    editorRevision = next.revision;
    statusNextRead = Date.now() + (next.state === 'waiting' ? 5000 : 30000);
    $('management-key').value = '';
    browserAuth.notifyRevision(next.revision);
    if (mode === 'configure') $('connection-dialog').close();
    if (method === 'DELETE') notice('已清除后台管理配置。当前浏览器仍可查询账号、规则和任务。');
  } catch (error) {
    if (!current() || isDiscarded(error)) return;
    if (error.status === 409 || error.outcomeUnknown) editorRevision = null;
    const note = error.outcomeUnknown ? '后台配置写入结果待核对。页面将只读取状态。' :
      error.status === 409 ? '后台配置版本已变化，请核对最新状态后重新操作。' :
      error.status === 507 ? '本次配置保存失败。请检查插件数据卷是否可写以及剩余空间。' : '后台连接未更新。';
    const detail = { management_key_invalid: '提交的密钥未通过后台 CPA 鉴权。', management_restricted: 'CPA 限制回环访问。', management_temporarily_banned: 'CPA 暂时封禁了回环访问。', management_rate_limited: 'CPA 管理接口正在限流。', management_network: '后台暂时无法连接 CPA。', management_unavailable: 'CPA 管理接口暂未就绪。' }[error.code];
    statusError = note + (detail || (error.status === 401 ? error.message : ''));
    statusNextRead = browserAuth.retrySetup(setup, error);
    if (statusNextRead) statusError += ' 页面将在 CPA 就绪后继续首次配置。';
    notice(statusError, true);
  } finally {
    if (switching) { transport.clear(); if (candidateClient === transport) candidateClient = null; }
    if (current()) {
      backendWritePending = false;
      renderConnection();
      scheduleConnectionRead();
    }
  }
}

function syncStoredAccess() {
  return browserAuth.changed(pageAccess, saved => {
    disconnect(saved ? '' : '已退出此浏览器。后台任务继续按原许可执行。', false, { forgetKey: false });
    if (saved) void connectManagement(saved, { restoring: true });
  });
}

function disconnect(
  message = '已清除管理密钥与页面数据。后台任务继续按原许可执行，重新登录后可查询。',
  failed = false,
  { forgetKey = true, expectedKey = pageAccess?.key, retryKey = false } = {},
) {
  const focusConnection = !!document.querySelector('dialog[open]') || document.activeElement === $('connection-top');
  clearTimeout(connectionTimer);
  pageAccess = null;
  candidateClient?.clear();
  candidateClient = null;
  backendWritePending = false;
  statusSequence++;
  state.backend = null;
  statusError = '';
  editorRevision = null;
  const forgotten = !forgetKey || browserAuth.forget(expectedKey);
  if (forgetKey && window.self !== window.top) {
    try { sessionStorage.removeItem(workspaceStorage); } catch { /* Storage is optional. */ }
  }
  client.clear();
  state.connected = false;
  loginWorkbench?.reset();
  taskCenter?.reset();
  openedDomainRoute = '';
  for (const dialog of document.querySelectorAll('dialog[open]')) {
    if (!retryKey || dialog !== $('connection-dialog')) dialog.close();
  }
  $('management-key').value = '';
  clearFieldError($('management-key'));
  document.querySelectorAll('.dialog-message').forEach(node => node.remove());
  for (const id of ['action-title', 'action-description', 'action-error', 'local-feedback']) $(id).textContent = '';
  document.body.classList.remove('connected');
  actionRequest = null;
  $('action-name').value = '';
  evaluation?.reset();
  renderAdmission();
  $('data-state').textContent = failed ? '管理连接失效，请重新连接' : '管理接口未连接';
  $('data-state').classList.add('stale');
  renderConnection();
  if (focusConnection && !retryKey) $('connection-open').focus({ preventScroll: true });
  if (retryKey) {
    clearNotice();
    markFieldError('management-key', message);
  } else if (!forgotten) notice('已断开当前连接，但浏览器未允许清除已保存的管理密钥。请清除此站点的本地存储。', true);
  else if (message) notice(message, failed);
  else clearNotice();
}

const workspaces = {
  login: ['账号管理', $('page-description').dataset.accounts || $('page-description').textContent],
  manual: ['智商测试', $('page-manual').dataset.description],
  operations: ['质量运维', $('page-operations').dataset.description],
  tasks: ['后台任务', $('page-tasks').dataset.description],
};
let workspaceRoute = { page: 'login', ref: '', query: new URLSearchParams() };
let openedDomainRoute = '';

function initialWorkspace() {
  const hash = location.hash.slice(1);
  if (hash || window.self === window.top) return hash;
  try { return sessionStorage.getItem(workspaceStorage); } catch { return ''; }
}

function rememberWorkspace() {
  if (!state.connected || window.self === window.top) return;
  try { sessionStorage.setItem(workspaceStorage, location.hash.slice(1) || state.page); } catch { /* Navigation still works without storage. */ }
}

function openCurrentWorkbench() {
  if (state.page === 'tasks') {
    loginWorkbench?.close({ focus: false });
    taskCenter.open(workspaceRoute.ref);
    return;
  }
  taskCenter?.close();
  if (state.page === 'login') loginWorkbench.open({ focus: false });
  else {
    loginWorkbench?.close({ focus: false });
    if (!state.connected) return;
    evaluation.open();
  }
  void openDomainRoute();
}

let navigation = 0, initialized = false;
let accountStyles;
function ensureAccountStyles() {
  if (accountStyles) return accountStyles;
  const existing = $('account-styles');
  if (existing?.sheet) return Promise.resolve();
  const link = existing || document.createElement('link');
  accountStyles = new Promise((resolve, reject) => {
    link.addEventListener('load', resolve, { once: true });
    link.addEventListener('error', () => {
      link.remove();
      accountStyles = undefined;
      reject(Error('账号页面样式读取失败，请刷新重试。'));
    }, { once: true });
    if (!existing) {
      link.id = 'account-styles';
      link.rel = 'stylesheet';
      link.href = './accounts.css';
      document.head.append(link);
    }
  });
  return accountStyles;
}

// A resolved import can be reused on a later visit. Only the latest navigation
// may activate a workspace, restore a route, or issue its admission read.
async function navigate(hash) {
  const seq = ++navigation;
  const route = parseWorkspaceRoute(hash || '');
  async function load(importModule) {
    try {
      await document[Symbol.for('credential-ops:prepare')]?.(route.page);
      if (seq === navigation) return await importModule();
    } catch {
      if (seq === navigation) throw Error('工作区资源读取失败，请重新选择此工作区。');
    }
  }
  if (route.page === 'login' && !loginWorkbench) {
    const [accounts] = await Promise.all([load(() => import('./login.js')), ensureAccountStyles()]);
    if (seq !== navigation) return;
    loginWorkbench ??= accounts.createLoginWorkbench(accountsOptions);
  } else if (route.page === 'tasks' && !taskCenter) {
    const tasks = await load(() => import('./tasks.js'));
    if (seq !== navigation) return;
    taskCenter ??= tasks.createTaskCenter(taskOptions);
  } else if (['manual', 'operations'].includes(route.page) && !evaluation) {
    const quality = await load(() => import('./evaluation.js'));
    if (seq !== navigation) return;
    evaluation ??= quality.createEvaluation({
      state, client, api, managementPrefix, backendLabels, pageDisplayed, setPage, listen,
      notice, clearNotice, localFeedback, actionDialog, feedbackScope, safely,
      clearFieldError, markFieldError, updateFreshness, rememberWorkspace,
      get generation() { return workspaceGeneration; },
      get route() { return workspaceRoute; },
      set openedRoute(value) { openedDomainRoute = value; },
      get action() { return actionRequest; },
      get backendUnread() { return !!pageAccess?.readError; },
      invalidateTasks: () => taskCenter?.invalidate(),
    });
  }
  setPage(hash);
  if (!initialized) {
    initialized = true;
    restorePending = true;
    restoreWhenVisible();
  }
}

function leaveDisplay() {
  workspaceGeneration++;
  if (pageAccess) pageAccess.admission = null;
  client.leaveDisplay(pageAccess?.openingRead);
  evaluation?.leaveDisplay();
}

function setPage(page) {
  workspaceRoute = parseWorkspaceRoute(page || '');
  page = workspaceRoute.page;
  const previous = state.page;
  if (page !== state.page) {
    leaveDisplay();
    clearNotice();
    evaluation?.visibility(page === 'operations');
  }
  state.page = page;
  const opening = document.querySelector('section[data-opening]');
  if (opening) { opening.inert = false; delete opening.dataset.opening; }
  openCurrentWorkbench();
  $('page-manual').classList.toggle('hidden', state.page !== 'manual');
  $('page-operations').classList.toggle('hidden', state.page !== 'operations');
  $('page-login').classList.toggle('hidden', state.page !== 'login');
  $('page-tasks').classList.toggle('hidden', state.page !== 'tasks');
  if (previous !== page && state.connected) {
    if (page === 'manual') evaluation.renderSelectors();
    if (page === 'operations') evaluation.renderRules();
  }
  const [name, description] = workspaces[state.page];
  $('page-crumb').textContent = name;
  $('page-description').textContent = description;
  document.querySelectorAll('[data-page]').forEach((button) => {
    button.classList.toggle('active', button.dataset.page === state.page);
    button.setAttribute('aria-current', button.dataset.page === state.page ? 'page' : 'false');
  });
  const routeSuffix = workspaceRoute.ref ? '/' + encodeURIComponent(workspaceRoute.ref) : workspaceRoute.query.size ? '?' + workspaceRoute.query : '';
  history.replaceState(null, '', `#${state.page}${routeSuffix}`);
  rememberWorkspace();
  evaluation?.scheduleWorkspaceLayout();
  if (previous !== state.page) {
    if (state.page === 'manual') evaluation?.resumeManualReceipts();
    if (state.connected) updateFreshness();
    if (pageAccess && !state.connected && pageAccess.admitting) void readConnection(pageAccess);
    syncOperationsVisibility();
  }
}

async function openDomainRoute() {
  if (!state.connected || !pageDisplayed()) return;
  const query = workspaceRoute.query;
  const id = query.get(state.page === 'login' ? 'job' : state.page === 'operations' && query.has('command') ? 'command' : 'run');
  if (!id) { openedDomainRoute = ''; return; }
  const route = `${client.epoch}:${state.page}:${query}`;
  if (openedDomainRoute === route) return;
  openedDomainRoute = route;
  await safely(async () => {
    try {
      if (state.page === 'login') await loginWorkbench.openTask?.(id);
      else if (state.page !== 'tasks') await evaluation.openRoute(id, query);
    } catch (error) { if (openedDomainRoute === route) openedDomainRoute = ''; throw error; }
  });
}

let operationsFrameVisible = window.self === window.top;
let frameObserver, restorePending = false;

// Admission can finish before an embedded document's first intersection.
// Start it only when its response can actually be consumed by the workspace.
function restoreWhenVisible() {
  if (!restorePending || !pageDisplayed()) return;
  restorePending = false;
  if (!pageAccess) restoreManagementConnection();
}

function pageDisplayed() {
  return !pageSuspended && operationsFrameVisible && !document.hidden && navigator.onLine !== false;
}

function syncOperationsVisibility() {
  restoreWhenVisible();
  scheduleConnectionRead();
  loginWorkbench?.syncVisibility?.();
  taskCenter?.syncVisibility();
  if (!pageDisplayed()) leaveDisplay();
  evaluation?.syncVisibility();
  if (pageDisplayed() && state.connected) void openDomainRoute();
}

listen(document, 'click', event => {
  const button = event.target.closest('button');
  if (button?.dataset.page) {
    void safely(() => navigate(button.dataset.page));
    return;
  }
  if (button?.dataset.close && ['connection-dialog','action-dialog'].includes(button.dataset.close)) {
    if (button.dataset.close !== 'action-dialog' || !state.busy.has('dialog-action')) $(button.dataset.close).close();
    return;
  }
  if (evaluation && ['manual', 'operations'].includes(state.page)) evaluation.click(event);
});
$('connection-top').addEventListener('click', showConnectionDialog);
$('connection-open').addEventListener('click', () => {
  showConnectionDialog();
  $('management-key').focus();
});
$('connection-dialog').addEventListener('close', () => {
  if ($('connection-dialog').open) return;
  $('management-key').value = '';
  clearFieldError($('management-key'));
  editorRevision = null;
});
$('connection-form').addEventListener('submit', event => {
  event.preventDefault();
  const key = value('management-key');
  const action = state.connected
    ? () => changeBackend(pageAccess, 'PUT', editorRevision, 'configure', key)
    : () => connectManagement(key);
  safely(action, 'connect', event.submitter);
});
$('connection-clear').addEventListener('click', () => {
  const revision = editorRevision, access = pageAccess;
  if (!access || !Number.isSafeInteger(revision)) return;
  actionDialog({ title: '清除后台管理配置？', description: '依赖管理接口的定时检测和处置将等待重新配置。浏览器访问和账号巡检继续按各自许可运行。', confirm: '清除后台配置', danger: true,
    submit: () => changeBackend(access, 'DELETE', revision) });
});
$('disconnect').addEventListener('click', () => disconnect());
$('refresh').addEventListener('click', () => safely(refresh, 'refresh', $('refresh')));
listen(window, 'storage', event => {
  browserAuth.storageEvent(event.key, syncStoredAccess, () => {
    if (pageAccess && pageDisplayed()) void readConnection(pageAccess);
  });
});
listen(window, 'pagehide', event => {
  pageSuspended = true;
  leaveDisplay();
  evaluation?.suspend(event.persisted);
  clearTimeout(noticeTimer);
  clearTimeout(connectionTimer);
  loginWorkbench?.syncVisibility?.();
  taskCenter?.syncVisibility();
  if (!event.persisted) {
    navigation++;
    lifetime.abort();
    taskCenter?.close();
    loginWorkbench?.close({ focus: false });
    frameObserver?.disconnect();
    restorePending = false;
    pageAccess = null;
    client.clear();
    candidateClient?.clear();
  }
});
listen(window, 'pageshow', event => {
  if (!event.persisted) return;
  pageSuspended = false;
  evaluation?.resume();
  syncStoredAccess();
  syncOperationsVisibility();
});
if (window.self !== window.top) {
  frameObserver = new IntersectionObserver(([entry]) => {
    if (operationsFrameVisible !== entry.isIntersecting) {
      operationsFrameVisible = entry.isIntersecting;
      syncOperationsVisibility();
    }
  });
  frameObserver.observe(document.documentElement);
}
listen(document, 'visibilitychange', syncOperationsVisibility);
listen(window, 'online', syncOperationsVisibility);
listen(window, 'offline', syncOperationsVisibility);
$('connection-build').textContent = `UI ${JSON.parse($('build-info').textContent).ui_version}`;
document.querySelector('.skip-link').addEventListener('click', event => {
  event.preventDefault();
  $('main').focus();
  $('main').scrollIntoView({ block: 'start' });
});
$('action-form').addEventListener('submit', async (event) => {
  event.preventDefault();
  const request = actionRequest;
  if (!request || request.cleanupSent || state.busy.has('dialog-action')) return;
  if (request.input && !value('action-name')) {
    $('action-error').textContent = '请输入预设名称。';
    $('action-error').classList.remove('hidden');
    $('action-name').setAttribute('aria-invalid', 'true');
    $('action-name').focus();
    return;
  }
  state.busy.add('dialog-action');
  const button = $('action-confirm');
  const label = button.textContent;
  button.style.minWidth = `${button.getBoundingClientRect().width}px`;
  button.textContent = request.input ? '保存中…' : '处理中…';
  button.disabled = true;
  button.setAttribute('aria-busy', 'true');
  try {
    await request.submit(value('action-name'));
    if (actionRequest === request && request.epoch === client.epoch) $('action-dialog').close();
  } catch (error) {
    if (!isDiscarded(error) && actionRequest === request && request.epoch === client.epoch) {
      if (request.cleanupSent) {
        $('action-dialog').close();
        notice('清理请求已发送，读取结果失败。请刷新核对。', true);
        return;
      }
      $('action-error').textContent = error.message || '操作失败，请重试。';
      $('action-error').classList.remove('hidden');
      $('action-error').focus();
    }
  } finally {
    state.busy.delete('dialog-action');
    button.disabled = false;
    button.removeAttribute('aria-busy');
    button.style.removeProperty('min-width');
    button.textContent = label;
  }
});
$('action-dialog').addEventListener('cancel', (event) => { if (state.busy.has('dialog-action')) event.preventDefault(); });
$('action-dialog').addEventListener('close', () => { if (!$('action-dialog').open) { actionRequest = null; $('action-name').value = ''; } });
function clearFieldError(field) {
  if (field.id && field.hasAttribute('aria-invalid')) {
    field.removeAttribute('aria-invalid');
    const errorID = `${field.id}-error`;
    $(errorID)?.remove();
    field.setAttribute('aria-describedby', (field.getAttribute('aria-describedby') || '').split(' ').filter((id) => id !== errorID).join(' '));
  }
}

$('management-key').addEventListener('input', event => clearFieldError(event.currentTarget));
listen(window, 'hashchange', () => safely(() => navigate(location.hash.slice(1))));
void safely(() => navigate(initialWorkspace()));
