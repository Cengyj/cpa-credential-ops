import { AccountList, accountMetadata, readAccountPage, AccountTargets, sameAccountBinding, activeStates, cancellableStates, reasons, planType, planLabel, idOf, isSecurityJob, operationLabel, securityResult, jobLabel, messageFor, phaseLabel, diagnosticStage, jobDiagnostic, diagnosticAdvice, securityProgress, reasonLabel, healthLabel, healthReason, automaticError, compactDate, taskTone, filterTaskJobs, projectLogEntry, renderLogEntries, downloadLogReport, accountIcon, logTime, logTiming, logRetention, logEntryIsIssue, filterLogEntries, buildLogReport, logReportText } from './account-view.js';
import { CommandReceipts, commandStatus, commandFinished, commandSlot, receiptLine, notAccepted } from './commands.js';
import { createConversion } from './conversion.js';
import { escapeHTML } from './markup.js';
import { date } from './format.js';
import { accountValidation, DiscardedRequest, isDiscarded } from './client.js';

// getRandomValues is also available on remotely hosted HTTP management panels.
const key = () => Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, '0')).join('');
const safeAuthorizationURL = value => {
  try {
    const url = new URL(value);
    return url.protocol === 'https:' && url.hostname === 'auth.openai.com' && !url.port && !url.username && !url.password && url.pathname === '/oauth/authorize' ? url.href : '';
  } catch { return ''; }
};

function readWorkflowPreference(workflow) {
  try {
    const saved = JSON.parse(localStorage.getItem(`credential-ops.workflow.${workflow}.v1`));
    return {
      logout: saved?.logout === true,
      reauthorize: saved?.reauthorize === true,
      upload: saved?.upload === true && (workflow === 'login' || saved?.reauthorize === true),
    };
  } catch {
    return { logout: false, reauthorize: false, upload: false };
  }
}
function saveWorkflowPreference(workflow, choices) {
  try {
    localStorage.setItem(`credential-ops.workflow.${workflow}.v1`, JSON.stringify(choices));
  } catch { /* The current dialog remains usable if browser storage is blocked. */ }
}

// Authentication inputs remain in this workbench only until its request is sent.
export function createLoginWorkbench({ request, connected, listen, visible = () => !document.hidden && navigator.onLine !== false, onCommitted, onFreshness }) {
  const $ = id => document.getElementById(id);
  const state = { open: false, epoch: 0, capabilities: null, jobs: [], selected: '', job: null, candidate: null, vault: null, timer: null, busy: new Set(), detailSignature: '', storageRead: 0, detailRead: 0, jobsRead: 0, view: 'accounts', accountIndex: new AccountList(), get accounts() { return this.accountIndex.rows; }, accountSettings: null, accountRead: 0, accountsAvailable: false, accountEditing: null, accountStarting: '', accountDetailFailed: false, settingsDirty: false, settingsDraftRevision: null, accountDetailRead: 0, accountDetailLoading: false, accountQuery: '', accountFilter: 'all', accountPage: 0, jobSignature: '', revealJob: false, accountsLoaded: false, jobsAvailable: false, bootstrapReady: false, readErrors: new Map(), nextReadAt: 0, readFailures: 0 };
  let displayReadDeferred = false;
  function canReadDisplay() {
    if (!state.open || !connected()) return false;
    if (visible()) return true;
    displayReadDeferred = true;
    return false;
  }
  // Recheck at dispatch because another read in the same poll may have
  // finished after the host hid the iframe or the browser hid the tab.
  let displayGeneration = 0, displayRequests = 0;
  async function get(path, options) {
    if (!canReadDisplay()) throw new DiscardedRequest();
    const generation = displayGeneration;
    displayRequests++;
    try {
      const result = await request(path, 'GET', undefined, undefined, options);
      if (generation !== displayGeneration || !canReadDisplay()) throw new DiscardedRequest();
      return result;
    } catch (error) {
      if (generation !== displayGeneration) throw new DiscardedRequest();
      throw error;
    } finally { displayRequests--; }
  }
  let snapshotReads = new Map(), fullListInFlight;
  let accountBasis = '';
  function snapshotRead(path, basis = '') {
    const key = path + (basis ? '\n' + basis : '');
    if (snapshotReads.has(key)) return snapshotReads.get(key);
    const generation = displayGeneration;
    async function read() {
      // Do not fan out expensive SDK walks when a legacy full-list poll
      // straddles several visits. Drain it, then read again for the live view.
      if (key !== '/accounts') return get(path, {accountBasis:basis});
      if (fullListInFlight) {
        await fullListInFlight.catch(() => {});
        if (generation !== displayGeneration || snapshotReads.get(key) !== pending) throw new DiscardedRequest();
      }
      const result = fullListInFlight = get(path);
      try { return await result; }
      finally { if (fullListInFlight === result) fullListInFlight = null; }
    }
    const pending = read().finally(() => {
      if (snapshotReads.get(key) === pending) snapshotReads.delete(key);
    });
    snapshotReads.set(key, pending);
    return pending;
  }
  function invalidateSnapshot() {
    state.nextReadAt = 0;
    state.accountRead++;
    state.jobsRead++;
    accountBasis = '';
    snapshotReads.clear();
  }
  const write = async (path, body, method = 'POST', id = key()) => {
    if (navigator.onLine === false) {
      const error = new Error('The management connection is offline.');
      error.code = 'management_offline';
      throw error;
    }
    const session = snapshotReads;
    invalidateSnapshot();
    try { return await request(path, method, body, id); }
    finally { if (snapshotReads === session) invalidateSnapshot(); }
  };
  const current = epoch => state.open && state.epoch === epoch && connected();
  const accountLoginAvailable = () => !state.readErrors.has('登录能力') && (state.capabilities?.account_login_available ?? (state.capabilities?.methods?.password_totp?.available === true && state.capabilities?.available !== false));
  const localStorageReady = vault => !state.readErrors.has('账号存储') && vault.available !== false && vault.initialized === true && vault.storage_mode === 'plaintext';
  const storageMessage = vault => state.readErrors.has('账号存储') ? '账号存储状态待核实，请刷新后再试。' : vault.available === false ? messageFor(vault.reason || 'vault_unavailable') : '当前 CPA 不支持保存账号资料，请更新后重试。';
  let loading = false;
  let jobSummaryStale = false;
  let refreshCycle = null;
  let accountLogCycle = null;
  const accountLogs = { account: '', scope: 'current', selected: '', query: '', filter: 'all', follow: true, cache: new Map(), read: 0, loading: false, error: '', updated: '', signature: '', row: null, jobs: [], hasMore: false };
  const taskLogs = { cache: new Map(), query: '', filter: 'all', follow: false, loading: false, error: '', updated: '', read: 0, signature: '', cycle: null };
  const taskList = { query: '', filter: 'all', hasMore: false };
  let linkedJob = '', missingLinkedJob = '';
  let historyDeleteTarget = null;
  let accountLoginTarget = null;
  let importOpener = null;
  let surfaceOpener = null;
  let editorOriginID = '';
  let editorCredentials = null;
  let deleteTarget = null;
  let menuAccountID = '';
  let securityAccount = null;
  let securityAction = '';
  let securitySubmissionUncertain = false;
  let securityRecoveryJob = '';
  let securityRecoveryCompletable = false;
  const batches = new CommandReceipts('credential-ops:account-batches:/v0/management/plugins/credential-ops', key);
  const requestedCancellations = new Set();
  const readBatch = id => request('/batches?id=' + encodeURIComponent(id));
  function showBatch(slot, id, batch) {
    if (batch.id !== id || batch.kind !== (slot.startsWith('conversion:') ? 'conversion' : 'inspection') || !Object.hasOwn(commandStatus, batch.status)) throw Error('账号批次回执格式无效。');
    const note = receiptLine($('account-batch-note'), id);
    const prior = note.dataset.status;
    if ((commandFinished(prior) && !commandFinished(batch.status)) ||
        (prior === 'cancelling' && ['accepted','running'].includes(batch.status)) ||
        (prior === 'running' && batch.status === 'accepted')) {
      return commandFinished(prior) && prior !== 'reconciliation_required';
    }
    note.dataset.status = batch.status;
    const name = slot.startsWith('conversion:') ? '转换上传' : '账号巡检';
    const count = Number.isInteger(batch.total) ? ` · ${batch.completed || 0}/${batch.total}` : '';
    const issues = (batch.items || []).filter(item => item.code).map(item => item.code);
    const reason = [batch.code, ...new Set(issues)].filter(Boolean).join('、');
    const uploaded = (batch.items || []).filter(item => item.status === 'uploaded').length;
    const uncertain = (batch.items || []).filter(item => item.status === 'uncertain').length;
    const active = ['accepted', 'running'].includes(batch.status);
    const cancelling = active && requestedCancellations.has(id);
    note.textContent = [name, cancelling ? '取消回执待核对' : commandStatus[batch.status] + count, uploaded && '已上传 ' + uploaded, uncertain && '待核对 ' + uncertain, reason, id].filter(Boolean).join(' · ');
    const settled = commandFinished(batch.status) && batch.status !== 'reconciliation_required';
    note.dataset.finished = String(settled);
    if (commandFinished(batch.status)) requestedCancellations.delete(id);
    if (active && !cancelling) {
      const cancel = document.createElement('button');
      cancel.type = 'button'; cancel.className = 'text-button small'; cancel.textContent = '取消此批次';
      cancel.addEventListener('click', async () => {
        cancel.disabled = true;
        requestedCancellations.add(id);
        const epoch = state.epoch;
        try {
          const result = await write('/batches/cancel', { id }, 'POST', id + '-cancel');
          if (!current(epoch)) return;
          if (result?.status === 'cancelling' && result.cancel_requested === true) {
            showBatch(slot, id, { ...batch, status: 'cancelling' });
          }
        } catch (error) {
          if (!current(epoch) || isDiscarded(error)) return;
          if (error.status >= 400 && error.status < 500 && !error.outcomeUnknown && error.status !== 408) requestedCancellations.delete(id);
          feedback('取消结果待读取。' + error.message, true);
        }
        try {
          const result = await readBatch(id);
          if (current(epoch) && showBatch(slot, id, result)) batches.forget(slot, id);
        } catch (error) { if (current(epoch)) batchReadError(slot, id, error); }
      });
      note.append(' ', cancel);
    }
    if (commandFinished(batch.status) && slot.startsWith('conversion:')) conversion.receive(slot, batch);
    return settled;
  }
  function batchReadError(slot, id, error) {
    if (isDiscarded(error)) return;
    if (error.status === 410 && error.code === 'command_result_expired') {
      const line = receiptLine($('account-batch-note'), id);
      line.textContent = `${slot.startsWith('conversion:') ? '转换上传' : '账号巡检'} · 批次结果已过保留期 · ${id}`;
      line.dataset.finished = 'true';
      requestedCancellations.delete(id);
      batches.forget(slot, id);
      return;
    }
    if (notAccepted(error) && slot.startsWith('conversion:')) conversion.missing(slot);
    const line = receiptLine($('account-batch-note'), id);
    if (line.dataset.finished === 'true') return;
    const message = notAccepted(error) ? '尚未查到受理回执' : '回执待读取';
    if (!line.textContent) line.textContent = `${slot.startsWith('conversion:') ? '转换上传' : '账号巡检'} · ${message} · ${id}`;
    else if (!line.textContent.includes(message)) line.append(' · ' + message);
  }
  async function submitBatch(slot, path, body) {
    const epoch = state.epoch;
    const { id, reply: result } = await batches.submit(slot, id => write(path, body, 'POST', id), readBatch, () => current(epoch));
    if (!Object.hasOwn(commandStatus, result?.status)) {
      if (Array.isArray(result?.items)) batches.forget(slot, id);
      return result;
    }
    if (state.open && showBatch(slot, id, result)) batches.forget(slot, id);
    return result;
  }
  const accountCommands = new CommandReceipts('credential-ops:account-commands:/v0/management/plugins/credential-ops', key);
  const readAccountCommand = id => request('/commands?id=' + encodeURIComponent(id));
  function showAccountCommand(slot, id, receipt) {
    const kind = slot.split(':')[0], path = kind === 'login' ? '/accounts/start' : '/accounts/security';
    const label = { login: '账号登录', reset_totp: '重置 2FA', logout_all: '退出所有设备' }[kind];
    const line = receiptLine($('account-command-note'), id);
    const job = receipt?.job;
    if (!label || receipt?.id !== id || (receipt.path !== path && !(!receipt.path && ['reconciliation_required','expired'].includes(receipt.status))) ||
      !['accepted','failed','reconciliation_required','expired'].includes(receipt.status) ||
      (receipt.status === 'accepted' && (!job?.id || job.id !== receipt.job_id || typeof job.status !== 'string'))) throw Error('账号命令回执格式无效。');
    if (line.dataset.finished === 'true' && activeStates.has(job?.status)) return true;
    const status = { accepted:'已受理', failed:'请求失败', reconciliation_required:'结果待核对', expired:'原命令已消费，历史结果已过期' }[receipt.status];
    line.textContent = [label, status, job && jobLabel(job), job && securityResult(job), receipt.code, id].filter(Boolean).join(' · ');
    if (job) {
      const open = document.createElement('button');
      open.type = 'button'; open.className = 'text-button small'; open.textContent = '查看任务 ' + job.id;
      open.addEventListener('click', () => void openTask(job.id, open));
      line.append(' ', open);
    }
    // Unknown/consumed outcomes keep the original ID. A newly authorized
    // account revision or explicitly different command has its own slot.
    const finished = receipt.status === 'failed' || receipt.status === 'accepted' && !activeStates.has(job.status);
    line.dataset.finished = String(finished);
    return finished;
  }
  function accountCommandError(slot, id, error) {
    if (isDiscarded(error)) return;
    const line = receiptLine($('account-command-note'), id);
    if (line.dataset.finished === 'true') return;
    const label = { login:'账号登录', reset_totp:'重置 2FA', logout_all:'退出所有设备' }[slot.split(':')[0]] || '账号操作';
    const issue = notAccepted(error) ? '尚未查到受理回执' : '回执待读取';
    if (!line.textContent) line.textContent = [label, issue, id].join(' · ');
    else if (!line.textContent.includes(issue)) line.append(' · ' + issue);
  }
  async function submitAccountJob(path, body, epoch) {
    const slot = await commandSlot(body.action || 'login', body);
    const { id, reply } = await accountCommands.submit(slot, id => write(path, body, 'POST', id), readAccountCommand, () => current(epoch));
    if (!current(epoch)) return;
    if (['accepted','failed','reconciliation_required','expired'].includes(reply?.status) && !reply.account_id) {
      if (showAccountCommand(slot, id, reply)) accountCommands.forget(slot, id);
      if (reply.status !== 'accepted') {
        const error = Error('请核对原账号操作的结果。');
        error.code = reply.code || 'idempotency_unknown';
        error.outcomeUnknown = reply.status !== 'failed';
        throw error;
      }
      return reply.job;
    }
    const job = reply?.job || reply;
    if (!job?.id || job.account_id !== body.id || typeof job.status !== 'string') {
      const error = Error('账号命令回执格式无效。'); error.outcomeUnknown = true; throw error;
    }
    // Acknowledged jobs are also discoverable through account history.
    accountCommands.forget(slot, id);
    return job;
  }
  const conversion = createConversion({
    connected, current, epochNow: () => state.epoch, write, submitBatch, newID: key, planLabel, reasons,
    canOpen: () => !accountBusy() && state.capabilities?.credential_conversion,
    beforeOpen: () => { clearSecrets(); closeAccountEditors(); },
    afterUpload: async epoch => { await reload(); if (current(epoch)) await onCommitted?.(); },
  });

  function importFeedback(message = '') {
    $('account-import-error').textContent = message;
    $('account-import-error').hidden = !message;
  }
  function updateImportCount() {
    const count = $('account-import-text').value.split(/\r?\n/).filter(line => line.trim()).length;
    $('account-import-count').textContent = `${count} / 100 个账号`;
    const vault = state.vault || state.capabilities?.vault || {};
    $('account-import-submit').disabled = accountBusy() || !localStorageReady(vault) || count === 0 || count > 100;
    $('account-import-text').setAttribute('aria-invalid', String(count > 100));
    $('account-import-submit').textContent = state.busy.has('account') && $('account-import-dialog').open ? '正在导入…' : count ? `导入 ${count} 个账号` : '导入账号';
  }
  function closeAccountImport(restoreFocus = false) {
    const opener = importOpener;
    importOpener = null;
    $('account-import-text').value = '';
    $('account-import-proxy').value = '';
    $('account-import-dialog').querySelector('.login-proxy-options').open = false;
    importFeedback();
    if ($('account-import-dialog').open) $('account-import-dialog').close();
    updateImportCount();
    if (restoreFocus && opener?.isConnected && !opener.disabled) opener.focus({ preventScroll: true });
  }

  function feedback(message = '', error = false) {
    if ($('account-security-dialog').open && error) {
      securityFeedback(message);
      $('account-security-error').focus({ preventScroll: true });
      return;
    }
    if ($('account-import-dialog').open && error) {
      importFeedback(message);
      $('account-import-error').focus({ preventScroll: true });
      return;
    }
    if ($('account-editor-dialog').open && error) {
      editorFeedback(message);
      $('account-editor-error').focus({ preventScroll: true });
      return;
    }
    const target = state.view === 'tasks' ? 'login-history-feedback' : state.view === 'settings' ? 'login-settings-feedback' : '';
    $('account-action-announcement').textContent = !target && !error ? message : '';
    $('account-action-error').textContent = !target && error ? message : '';
    $('account-action-error').hidden = !!target || !error || !message;
    for (const id of ['login-history-feedback', 'login-settings-feedback']) {
      $(id).textContent = id === target ? message : '';
      $(id).classList.toggle('hidden', id !== target || !message);
      $(id).classList.toggle('error', id === target && error);
    }
  }
  function fail(error) {
    if (isDiscarded(error)) return;
    if (securitySubmissionUncertain && $('account-security-dialog').open) {
      feedback('提交结果尚未确认。请关闭窗口并查看账号任务，勿再次提交。', true);
      return;
    }
    const message = error instanceof TypeError || error.outcomeUnknown ? '未收到可确认的提交结果。请刷新账号和任务，勿重复提交。'
      : error.status === 404 && !error.code ? '登录接口暂不可用，请检查 CPA 中的插件注册状态。'
      : messageFor(error.code);
    feedback(message, true);
  }
  function clearSecrets() {
    editorCredentials = null;
    $('login-workbench').querySelectorAll('[data-login-secret], #login-callback').forEach(input => { input.value = ''; });
    syncEditorCredentials();
  }
  function editorCredentialsChanged() {
    return !!editorCredentials && ($('account-password').value !== editorCredentials.password || $('account-totp').value.trim() !== editorCredentials.totp_secret);
  }
  function syncEditorCredentials() {
    const changed = editorCredentialsChanged();
    for (const id of ['account-password', 'account-totp']) $(id).required = changed;
    const seed = $('account-totp').value.trim();
    $('account-totp').setCustomValidity(changed && seed && !validImportTOTP(seed) ? '请填写有效的 2FA 长期密钥，不是六位验证码。' : '');
  }
  function closeAccountSurface(restoreFocus = false, force = false) {
    if (!force && state.view === 'settings' && state.busy.has('account')) return false;
    if (!force && state.view === 'tasks' && state.busy.has('history-delete')) return false;
    closeHistoryDelete();
    const previous = state.view, opener = surfaceOpener;
    surfaceOpener = null;
    state.view = 'accounts';
    if (previous === 'tasks') {
      clearSelectedDetail();
      state.readErrors.delete('任务详情');
    }
    for (const id of ['login-history-dialog', 'login-settings-dialog']) if ($(id).open) $(id).close();
    if (restoreFocus && state.open && connected()) {
      const fallback = $(previous === 'tasks' ? 'account-history-open' : 'account-settings-open');
      (opener?.isConnected && opener.getClientRects().length && !opener.disabled ? opener : fallback).focus({ preventScroll: true });
    }
    return true;
  }
  function setView(view, opener = document.activeElement) {
    if (!['accounts', 'tasks', 'settings'].includes(view)) return;
    if (view === 'accounts') { closeAccountSurface(); return; }
    if (!state.open || !connected() || state.view === view || !closeAccountSurface()) return;
    clearSecrets(); feedback(); closeAccountEditors();
    state.view = view;
    surfaceOpener = opener;
    $(view === 'tasks' ? 'login-history-dialog' : 'login-settings-dialog').showModal();
    if (view === 'settings' && !$('account-settings-note').textContent) $('account-settings-note').textContent = state.settingsDirty ? '有未保存更改，关闭后保留草稿' : '修改后点击保存生效';
    $(view === 'tasks' ? 'login-task-search' : 'account-default-proxy').focus({ preventScroll: true });
    if (view === 'tasks') {
      state.revealJob = true;
      renderJobs();
      void loadSelected().catch(() => { /* The detail view reports its own read error. */ });
    }
    renderReadStatus();
    updateControls();
  }
  function editorFeedback(message = '') {
    $('account-editor-error').textContent = message;
    $('account-editor-error').hidden = !message;
  }
  function focusAccount(id, action = 'more') {
    const button = [...$('account-list').querySelectorAll('[data-account-action]')].find(node => node.dataset.accountId === id && node.dataset.accountAction === action);
    (button && !button.disabled ? button : $('account-import-open')).focus({ preventScroll: true });
  }
  const pickerField = $('account-login-target'), pickerDetails = $('account-login-options');
  const pickerNote = $('account-login-note'), defaultPickerNote = pickerNote.textContent;
  const optionRows = new WeakMap();
  let picker, pickerRequest, pickerTimer, renderedOptions, renderedInvalid;
  function resetPicker() {
    clearTimeout(pickerTimer);
    picker = pickerRequest = renderedOptions = null;
    renderedInvalid = false;
    pickerDetails.open = false;
    if (pickerField.options.length > 1) pickerField.options.length = 1;
    pickerField.selectedIndex = 0;
    pickerField.removeAttribute('aria-invalid');
    pickerField.removeAttribute('aria-busy');
    pickerNote.textContent = defaultPickerNote;
    pickerNote.classList.remove('error-note');
  }
  function pickerAccount() {
    const account = state.accountEditing;
    if (!picker || !account || account.auth_id || state.accountDetailLoading || state.accountDetailFailed ||
        !state.open || !connected() || !$('account-editor-dialog').open || !state.accountsAvailable) return;
    const latest = state.accountIndex.get(account.id);
    if (sameAccountBinding(account,latest)) return latest;
  }
  function pickerAllowed(account, id) {
    return !!account && pickerAccount() === account && pickerDetails.open && visible() &&
      pickerField.value === id && picker.allowed(id);
  }
  function drawPicker() {
    if (!picker || !pickerDetails.open || !visible()) return;
    const invalid = picker.invalid, account = pickerAccount();
    const note = !account ? '账号资料或绑定已变化或暂时无法核实，请刷新并重新打开资料。'
      : invalid ? '原凭证已失效，请重新选择保存位置。'
      : picker.phase === 'loading' ? '正在核实已有凭证…'
      : picker.phase === 'empty' ? '没有可更新的凭证，可创建新的 CPA 凭证。'
      : picker.phase === 'stale' ? '暂时无法核实已有凭证，保留上次列表。重新展开可重试。'
      : picker.phase === 'error' ? '暂时无法核实已有凭证，可新建或重新展开重试。'
      : defaultPickerNote;
    if (pickerNote.textContent !== note) pickerNote.textContent = note;
    pickerNote.classList.toggle('error-note', !account || invalid || ['stale','error'].includes(picker.phase));
    pickerField.setAttribute('aria-busy', String(picker.phase === 'loading'));
    if (invalid) pickerField.setAttribute('aria-invalid','true');
    else pickerField.removeAttribute('aria-invalid');
    if (renderedOptions === picker.options && renderedInvalid === invalid) return;
    clearTimeout(pickerTimer);
    // A native menu can stay open beyond several polls. Keep its original
    // options until it closes, and gate submission on the new data immediately.
    if (CSS.supports('selector(:open)') && pickerField.matches(':open')) {
      pickerTimer = setTimeout(drawPicker, 120);
      return;
    }
    renderedOptions = picker.options;
    renderedInvalid = invalid;
    const entries = document.createDocumentFragment();
    for (const row of picker.options) {
      const option = new Option(row.label,row.id);
      optionRows.set(option,row);
      entries.append(option);
    }
    if (invalid) {
      const stale = new Option(picker.selected.label + '（已失效）', picker.selected.id);
      stale.disabled = true;
      entries.append(stale);
    }
    pickerField.options.length = 1;
    pickerField.append(entries);
    if (invalid) pickerField.selectedIndex = pickerField.options.length - 1;
    else pickerField.value = picker.selected?.id || '';
  }
  function refreshPicker(force = false) {
    if (!pickerDetails.open || !pickerAccount() || !canReadDisplay() || pickerRequest) return;
    if (!force && ['ready','empty'].includes(picker.phase)) { drawPicker(); return; }
    const active = picker, epoch = state.epoch;
    active.begin();
    const response = pickerRequest = request('/targets','GET',undefined,undefined,{fresh:true});
    const valid = () => active === picker && current(epoch) && pickerRequest === response && visible();
    updateAccountControls();
    void response.then(data => {
      if (!valid()) return;
      if (pickerAccount()) active.accept(data?.items);
      else active.fail();
    }).catch(() => {
      if (valid()) active.fail();
    }).finally(() => {
      if (response !== pickerRequest) return;
      pickerRequest = null;
      if (active === picker && current(epoch)) updateAccountControls();
    });
  }
  pickerDetails.addEventListener('toggle', () => {
    if (pickerDetails.open) refreshPicker();
    else clearTimeout(pickerTimer);
  });
  pickerField.addEventListener('change', () => {
    if (!picker) return;
    const option = pickerField.selectedOptions[0];
    if (!option || option.disabled || option.value && !optionRows.has(option)) return;
    picker.choose(optionRows.get(option) || null);
    updateAccountControls();
  });

  function closeAccountEditor(restoreFocus = false) {
    const id = state.accountEditing?.id || editorOriginID;
    const active = !!id || $('account-editor-dialog').open;
    editorOriginID = '';
    editorCredentials = null;
    state.accountDetailRead++; state.accountDetailLoading = false; state.accountDetailFailed = false;
    state.accountEditing = null; securityRecoveryJob = ''; securityRecoveryCompletable = false;
    $('account-editor').querySelectorAll('[data-login-secret]').forEach(input => { input.value = ''; });
    syncEditorCredentials();
    $('account-editor-identity').textContent = '';
    $('account-editor-note').textContent = '';
    $('account-effective-proxy').textContent = '';
    $('account-copy-feedback').textContent = '';
    $('account-label').value = '';
    $('account-editor-retry').hidden = true;
    resetPicker();
    editorFeedback();
    $('account-security-recovery').hidden = true;
    $('account-security-recovery-secret-label').hidden = true;
    $('account-security-recovery-note').textContent = '';
    if ($('account-editor-dialog').open) $('account-editor-dialog').close();
    if (active) renderAccounts();
    if (restoreFocus && id && state.open && connected() && state.view === 'accounts') focusAccount(id);
  }
  function closeAccountEditors() {
    closeAccountDelete();
    closeAccountLogin();
    conversion.close();
    closeAccountImport(); closeAccountEditor(); closeAccountSecurity(); closeAccountMenu();
  }
  function securityScrollBox() {
    return $('account-security-dialog').querySelector(securityAction === 'reset_totp' ? '.account-security-scroll' : '.account-security-body');
  }
  function securityFeedback(message = '') {
    const error = $('account-security-error');
    const changed = error.textContent !== message;
    error.textContent = message;
    error.hidden = !message;
    if (message && changed && $('account-security-dialog').open) {
      const body = securityScrollBox();
      const bounds = body.getBoundingClientRect(), alert = error.getBoundingClientRect();
      if (alert.bottom > bounds.bottom - 12) body.scrollTop += alert.bottom - bounds.bottom + 12;
      else if (alert.top < bounds.top + 12) body.scrollTop += alert.top - bounds.top - 12;
    }
  }
  function securityAvailable(action) {
    return !state.readErrors.has('登录能力') && state.capabilities?.security_actions?.[action] === true;
  }
  function securityProxyIssue(account) {
    return !!account?.proxy_error && account.proxy_source !== 'credential';
  }
  function closeAccountMenu(restoreFocus = false) {
    const id = menuAccountID;
    menuAccountID = '';
    if ($('account-actions-menu').matches(':popover-open')) $('account-actions-menu').hidePopover();
    $('account-list').querySelectorAll('[data-account-action="more"]').forEach(button => button.setAttribute('aria-expanded', 'false'));
    if (restoreFocus && id && current(state.epoch) && state.view === 'accounts') focusAccount(id, 'more');
  }
  function positionAccountMenu(button) {
    const menu = $('account-actions-menu');
    if (!menu.matches(':popover-open')) return;
    const bounds = button?.getBoundingClientRect();
    const viewport = document.documentElement.clientWidth;
    if (!bounds?.height || bounds.bottom <= 0 || bounds.top >= innerHeight || bounds.right <= 0 || bounds.left >= viewport) { closeAccountMenu(); return; }
    menu.style.left = `${Math.max(12, Math.min(bounds.right - menu.offsetWidth, viewport - menu.offsetWidth - 12))}px`;
    menu.style.top = `${Math.max(12, bounds.bottom + menu.offsetHeight + 8 <= innerHeight ? bounds.bottom + 4 : bounds.top - menu.offsetHeight - 4)}px`;
  }
  let positioningMenu = 0;
  function scheduleMenuPosition() {
    if (!menuAccountID || positioningMenu) return;
    positioningMenu = requestAnimationFrame(() => {
      positioningMenu = 0;
      if (menuAccountID) positionAccountMenu([...$('account-list').querySelectorAll('[data-account-action="more"]')].find(node => node.dataset.accountId === menuAccountID));
    });
  }
  function showAccountMenu(account, button) {
    if (!connected() || !state.accountsLoaded) return;
    if (menuAccountID === account.id && $('account-actions-menu').matches(':popover-open')) { closeAccountMenu(true); return; }
    closeAccountMenu();
    menuAccountID = account.id;
    updateSecurityControls();
    const menu = $('account-actions-menu');
    menu.showPopover();
    positionAccountMenu(button);
    button.setAttribute('aria-expanded', 'true');
    (menu.querySelector('button:not(:disabled)') || menu).focus({ preventScroll: true });
  }
  function updateSecurityControls() {
    const menuAccount = state.accountIndex.get(menuAccountID);
    const unavailable = accountBusy() || !menuAccount || accountLoginPending(menuAccount);
    $('account-logout-all').disabled = unavailable || !securityAvailable('logout_all') || !!menuAccount?.credentials_error || securityProxyIssue(menuAccount);
    $('account-actions-menu').querySelectorAll('[data-account-menu-action]').forEach(button => {
      const action = button.dataset.accountMenuAction;
      const readOnly = action === 'logs' || action === 'task';
      button.disabled = !menuAccount || (readOnly ? !connected() || !state.accountsLoaded : accountBusy()) || action === 'task' && !menuAccount?.last_job_id;
    });
    $('account-logout-all').title = securityAvailable('logout_all') ? '' : '当前插件不支持退出所有设备';
    const latest = state.accountIndex.get(securityAccount?.id);
    const busy = state.busy.has('account');
    const blocked = accountBusy() || !latest || accountLoginPending(latest) || latest.revision !== securityAccount?.revision || !securityAvailable(securityAction) || securitySubmissionUncertain;
    $('account-security-submit').disabled = blocked;
    $('account-security-submit').textContent = busy && $('account-security-dialog').open ? '正在提交…' : securityAction === 'logout_all' ? '确认退出所有设备' : '确认重置 2FA';
    $('account-security-form').setAttribute('aria-busy', String(busy));
    $('account-security-logout').disabled = blocked || !securityAvailable('logout_all');
    $('account-security-reauthorize').disabled = blocked;
    renderSecurityPlan(blocked);
    for (const id of ['account-security-close', 'account-security-cancel']) $(id).disabled = busy;
    $('account-security-complete').disabled = accountBusy() || state.accountDetailLoading || !securityRecoveryCompletable || !securityRecoveryJob;
    if ($('account-security-dialog').open && !busy && latest && latest.revision !== securityAccount?.revision && !securitySubmissionUncertain) securityFeedback('账号状态已变化。请关闭后重新打开，核对最新状态再操作。');
  }
  function renderSecurityPlan(blocked = $('account-security-reauthorize').disabled) {
    if (!securityAction) return;
    const reset = securityAction === 'reset_totp';
    const logout = reset && $('account-security-logout').checked;
    const reauthorize = $('account-security-reauthorize').checked;
    const uploadInput = $('account-security-upload');
    if (!reauthorize) uploadInput.checked = false;
    uploadInput.disabled = blocked || !reauthorize;
    const upload = uploadInput.checked;
    $('account-security-upload-help').textContent = reauthorize ? '上传并启用新凭证。' : '开启重登授权后可选。';
    $('account-security-plan-hint').textContent = reset ? `已选 ${1 + Number(logout) + Number(reauthorize) + Number(upload)} 项` : '可选';
    const signature = `${securityAction}:${logout}:${reauthorize}:${upload}`;
    const list = $('account-security-steps');
    if (list.dataset.signature === signature) return;
    list.dataset.signature = signature;
    $('account-security-logout-option').dataset.selected = String(logout);
    $('account-security-reauthorize-option').dataset.selected = String(reauthorize);
    $('account-security-upload-option').dataset.selected = String(upload);
    if (reset) {
      const steps = ['重置 2FA'];
      if (logout) steps.push('退出设备');
      if (reauthorize) steps.push('重登授权');
      if (upload) steps.push('上传 CPA');
      const summary = $('account-security-summary');
      summary.replaceChildren();
      const spokenPlan = document.createElement('span');
      spokenPlan.className = 'sr-only reset-execution-speech';
      spokenPlan.textContent = steps.length === 1 ? '仅重置 2FA' : steps.join(' → ');
      summary.append(spokenPlan);
      for (const [index, text] of steps.entries()) {
        const step = document.createElement('span');
        step.className = 'reset-execution-step';
        step.setAttribute('aria-hidden', 'true');
        step.dataset.order = index + 1;
        const title = document.createElement('strong');
        title.textContent = steps.length === 1 ? '仅重置 2FA' : text;
        const detail = document.createElement('small');
        detail.textContent = ({ '重置 2FA': '保存新密钥', '退出设备': '提交退出请求', '重登授权': '生成新授权', '上传 CPA': '上传并启用' })[text];
        step.append(title, detail);
        summary.append(step);
      }
    } else {
      $('account-security-step-count').textContent = `${1 + Number(reauthorize) + Number(upload)} 项操作`;
      $('account-security-flow-reauthorize').dataset.selected = String(reauthorize);
      $('account-security-flow-upload').dataset.selected = String(upload);
    }
  }
  function closeAccountSecurity(restoreFocus = false) {
    const id = securityAccount?.id;
    const originAction = securityAction === 'reset_totp' ? 'reset_totp' : 'more';
    securityAccount = null; securityAction = ''; securitySubmissionUncertain = false;
    $('account-security-identity').textContent = '';
    $('account-security-identity').removeAttribute('title');
    $('account-security-logout').checked = false;
    $('account-security-reauthorize').checked = false;
    $('account-security-upload').checked = false;
    securityFeedback();
    if ($('account-security-dialog').open) $('account-security-dialog').close();
    if (restoreFocus && id && current(state.epoch) && state.view === 'accounts') focusAccount(id, originAction);
  }
  function showAccountSecurity(account, action) {
    if (accountBusy() || accountLoginPending(account) || !securityAvailable(action) || account.credentials_error || securityProxyIssue(account)) return;
    closeAccountMenu(); clearSecrets(); closeAccountEditors(); feedback();
    securityAccount = { ...account }; securityAction = action;
    const reset = action === 'reset_totp';
    const choices = readWorkflowPreference(action);
    $('account-security-logout').checked = reset && securityAvailable('logout_all') && choices.logout;
    $('account-security-reauthorize').checked = choices.reauthorize;
    $('account-security-upload').checked = choices.upload;
    $('account-security-title').textContent = reset ? '重置 2FA' : '退出所有设备';
    $('account-security-identity').textContent = reset ? '' : account.email;
    if (reset) $('account-security-identity').removeAttribute('title');
    else $('account-security-identity').title = account.email || '';
    $('account-security-dialog').dataset.action = action;
    $('account-security-dialog').setAttribute('aria-describedby', reset ? 'account-security-description' : 'account-security-identity account-security-logout-description');
    $('account-security-plan-title').textContent = '后续操作';
    for (const id of ['account-security-logout', 'account-security-reauthorize', 'account-security-upload']) {
      if (reset) $(id).setAttribute('role', 'switch');
      else $(id).removeAttribute('role');
    }
    $('account-security-notes').open = false;
    $('account-security-logout-option').hidden = !reset;
    renderSecurityPlan();
    $('account-security-dialog').showModal();
    updateSecurityControls();
    securityScrollBox().scrollTop = 0;
    $('account-security-cancel').focus({ preventScroll: true });
  }
  function renderSecurityRecovery(detail) {
    const recovery = detail.security_recovery;
    const pending = !!detail.account?.security_pending;
    securityRecoveryJob = recovery?.job_id || '';
    securityRecoveryCompletable = !!recovery?.can_complete;
    $('account-security-recovery').hidden = !pending && !recovery;
    $('account-security-recovery-secret-label').hidden = !recovery?.new_totp_secret;
    $('account-security-recovery-secret').value = recovery?.new_totp_secret || '';
    $('account-security-complete').hidden = !securityRecoveryCompletable;
    $('account-security-recovery-note').textContent = securityRecoveryCompletable
      ? '已确认新 2FA 激活，但本地保存尚未完成。点击下方按钮仅完成本机资料保存，不会退出设备、重新授权或上传 CPA。'
      : recovery?.activation_confirmed ? '已确认新 2FA 激活，后续结果仍需核对。当前账号已暂停登录和修改；请结合任务日志处理。'
      : '远端操作结果尚未确认，待核对密钥已隔离保存，不作为有效凭据显示。请结合任务日志核对账号，勿再次重置。';
    if (recovery) for (const name of Object.keys(recovery)) recovery[name] = '';
  }
  function accountLoginPending(account) {
    return !!account.security_pending || activeStates.has(account.last_job_status) || ['awaiting_commit', 'commit_unknown', 'saved_not_adopted', 'security_uncertain'].includes(account.last_job_status);
  }
  function manualLoginBlocked(account) {
    if (account.last_job_status === 'awaiting_commit') return !!account.security_pending || !account.last_job_id;
    return accountLoginPending(account);
  }
  function applyAccountJob(account, job) {
    const updated = { ...account, last_job_id: idOf(job), last_job_status: job.status || 'queued', last_job_created_at: job.created_at, last_job_automatic: !!job.automatic, last_job_phase: job.phase, last_job_intent: job.intent, last_job_error_code: job.error_code, last_job_error_stage: job.error_stage, last_job_error_reason: job.error_reason, last_job_auto_commit: !!job.auto_commit, last_job_credential_enabled: !!job.credential_enabled, last_job_action: job.action, last_job_security_status: job.security_status, last_job_totp_reset: !!job.totp_reset, last_job_devices_logged_out: !!job.devices_logged_out };
    accountBasis = '';
    state.accountIndex = new AccountList(state.accounts.map(row => row === account ? updated : row),state.accountIndex);
  }
  function accountBusy() { return !state.open || !connected() || navigator.onLine === false || !state.accountsAvailable || state.busy.has('account'); }
  function deleteUnavailable(account) {
    return !account || accountLoginPending(account) || !localStorageReady(state.vault || state.capabilities?.vault || {});
  }
  function updateDeleteControls() {
    const target = deleteTarget;
    if (!target) return;
    const latest = state.accountIndex.get(target.id);
    const changed = !latest || latest.revision !== target.revision;
    let problem = target.error;
    if (!problem && changed) problem = '账号资料已变化，请关闭后重新核对。';
    if (!problem && accountLoginPending(latest)) problem = '此账号有进行中或待核对的操作，暂时不能删除。';
    if (!problem && (navigator.onLine === false || !state.accountsAvailable || !state.jobsAvailable)) problem = '无法核对账号状态，暂时不能删除。';
    if (!problem && deleteUnavailable(latest)) problem = '账号存储不可用，暂时不能删除。';
    const error = $('account-delete-error');
    if (error.textContent !== problem) error.textContent = problem;
    error.hidden = !problem || target.submitting;
    $('account-delete-confirm').setAttribute('aria-busy', String(target.submitting));
    $('account-delete-no').disabled = target.submitting;
    $('account-delete-no').textContent = problem ? '关闭' : '取消';
    $('account-delete-yes').disabled = target.submitting || !!problem || accountBusy();
    $('account-delete-yes').textContent = target.submitting ? '正在删除…' : '确认删除';
  }
  function showAccountDelete(account, fromEditor = false) {
    if (deleteTarget || accountBusy() || deleteUnavailable(account)) return;
    closeAccountMenu();
    deleteTarget = { id: account.id, revision: account.revision, fromEditor, submitting: false, error: '' };
    $('account-delete-identity').textContent = account.email || account.masked_email || account.label || account.id;
    updateDeleteControls();
    $('account-delete-confirm').showModal();
    $('account-delete-no').focus({ preventScroll: true });
  }
  function closeAccountDelete(restoreFocus = false) {
    const target = deleteTarget;
    if (!target) return;
    deleteTarget = null;
    $('account-delete-confirm').close();
    $('account-delete-identity').textContent = '';
    $('account-delete-error').textContent = '';
    if (!restoreFocus || !state.open || !connected() || state.view !== 'accounts') return;
    if (target.fromEditor && $('account-editor-dialog').open) {
      if (state.accountsAvailable && !state.accountIndex.get(target.id)) {
        closeAccountEditor(); $('account-search').focus({ preventScroll: true }); return;
      }
      ($('account-delete-open').disabled ? $('account-editor-close') : $('account-delete-open')).focus({ preventScroll: true });
    } else focusAccount(target.id, 'delete');
  }
  function updateAccountControls() {
    const unavailable = !state.open || !connected();
    $('account-history-open').disabled = unavailable;
    $('account-settings-open').disabled = unavailable;
    $('account-search').disabled = $('account-status-filter').disabled = unavailable || !state.accountsLoaded;
    $('account-convert-open').disabled = accountBusy() || state.readErrors.has('登录能力') || !state.capabilities?.credential_conversion;
    const busy = accountBusy();
    for (const id of ['account-inspect', 'account-import-open', 'account-settings-save', 'account-default-proxy', 'account-inspection-enabled', 'account-auto-enabled', 'account-interval', 'account-editor-save', 'account-login-start']) $(id).disabled = busy;
    $('account-upload-plans').disabled = busy;
    const settingsBusy = !state.open || !connected() || navigator.onLine === false || !state.accountSettings || state.readErrors.has('巡检设置') || state.busy.has('account');
    for (const id of ['account-default-proxy', 'account-inspection-enabled', 'account-auto-enabled', 'account-interval', 'account-upload-plans']) $(id).disabled = settingsBusy;
    $('account-settings-save').disabled = settingsBusy || !state.settingsDirty;
    $('account-settings-save').textContent = state.view === 'settings' && state.busy.has('account') ? '正在保存…' : '保存设置';
    $('account-settings-draft').hidden = !state.settingsDirty;
    $('login-settings-dialog').querySelectorAll('[data-account-surface-close]').forEach(button => { button.disabled = state.busy.has('account'); });
    $('account-inspect').disabled = busy || !state.accounts.length;
    $('account-auto-enabled').disabled = settingsBusy || !$('account-inspection-enabled').checked;
    $('account-inspect').setAttribute('aria-busy', String(state.busy.has('account')));
    const vault = state.vault || state.capabilities?.vault || {};
    const storageReady = localStorageReady(vault);
    $('account-import-submit').disabled = busy || !storageReady;
    $('account-import-text').disabled = busy;
    $('account-import-proxy').disabled = busy;
    for (const id of ['account-import-close', 'account-import-cancel']) $(id).disabled = state.busy.has('account');
    $('account-import-form').setAttribute('aria-busy', String(state.busy.has('account')));
    updateImportCount();
    const editing = state.accountIndex.get(state.accountEditing?.id) || state.accountEditing;
    const editorBusy = busy || state.accountDetailLoading || state.accountDetailFailed || !storageReady || !!editing?.security_pending;
    $('account-editor').setAttribute('aria-busy', String(state.accountDetailLoading || state.busy.has('account')));
    $('account-editor').querySelectorAll('input').forEach(input => { input.disabled = editorBusy; });
    $('account-editor-save').disabled = editorBusy;
    $('account-security-recovery-secret').disabled = busy || state.accountDetailLoading || state.accountDetailFailed;
    for (const id of ['account-editor-close', 'account-editor-cancel']) $(id).disabled = state.busy.has('account');
    $('account-editor-retry').disabled = busy || state.accountDetailLoading;
    if (picker) drawPicker();
    pickerField.disabled = editorBusy || !pickerAccount();
    const loginBlocked = editorBusy || !editing || manualLoginBlocked(editing) || !accountLoginAvailable() ||
      !!editing.credentials_error || securityProxyIssue(editing);
    $('account-login-start').disabled = loginBlocked || !pickerAllowed(editing, pickerField.value);
    if (accountLoginTarget?.picker) {
      const ready = !loginBlocked && picker === accountLoginTarget.picker && pickerAllowed(editing, accountLoginTarget.targetID);
      $('account-login-submit').disabled = !ready;
      const label = accountLoginTarget.label + (ready ? '' : ' · 保存位置待核实，请返回账号资料核对。');
      if ($('account-login-identity').textContent !== label) $('account-login-identity').textContent = label;
    }
    $('account-delete-open').disabled = editorBusy || !!editing && accountLoginPending(editing);
    updateDeleteControls();
    $('account-email').readOnly = true;
    syncEditorCredentials();
    $('account-auto-relogin').disabled = editorBusy || !state.accountEditing?.auth_id;
    $('account-vault-note').textContent = storageReady ? '账号、密码和 2FA 密钥以明文保存在本机。' : storageMessage(vault);
    $('account-copy-material').disabled = editorBusy || !state.accountEditing || !editorCredentials || !!state.accountEditing.security_pending;
    $('account-list').querySelectorAll('.account-row button').forEach(button => {
      const action = button.dataset.accountAction;
      const readOnly = ['logs', 'task', 'more'].includes(action);
      let unavailable = button.dataset.unavailable === 'true';
      if (action === 'start') {
        const row = state.accountIndex.get(button.dataset.accountId);
        unavailable = !row || manualLoginBlocked(row) || !accountLoginAvailable() || !!row.credentials_error || securityProxyIssue(row);
        if (button.dataset.unavailable !== String(unavailable)) button.dataset.unavailable = String(unavailable);
      }
      if (action === 'reset_totp' || action === 'delete') {
        const account = state.accountIndex.get(button.dataset.accountId);
        unavailable = action === 'delete' ? deleteUnavailable(account) : !account || accountLoginPending(account);
        if (action === 'reset_totp') {
          unavailable ||= !securityAvailable('reset_totp') || !!account?.credentials_error || securityProxyIssue(account);
          const title = securityAvailable('reset_totp') ? '重置 2FA，核对后执行' : '当前插件不支持重置 2FA';
          if (button.title !== title) button.title = title;
        }
      }
      const disabled = (readOnly ? !connected() || !state.accountsLoaded : busy) || unavailable;
      if (button.disabled !== disabled) button.disabled = disabled;
    });
    const pages = Math.max(1, Math.ceil(filteredAccounts().length / 20));
    updateSecurityControls();
    $('account-page-prev').disabled = unavailable || state.accountPage === 0;
    $('account-page-next').disabled = unavailable || state.accountPage >= pages - 1;
  }
  function renderAccountSettings() {
    const settings = state.accountSettings;
    $('account-schedule-summary').textContent = !settings ? '尚未加载' : settings.inspection_enabled ? `每 ${settings.interval_minutes} 分钟 · ${settings.auto_relogin_enabled ? '已允许自动登录' : '只巡检'}` : '定时巡检未开启';
    if (!state.settingsDirty && settings) {
      $('account-inspection-enabled').checked = !!settings.inspection_enabled;
      $('account-auto-enabled').checked = !!settings.auto_relogin_enabled;
      $('account-interval').value = settings.interval_minutes || 15;
      $('account-default-proxy').value = settings.login_proxy_url || '';
      document.querySelectorAll('[name="cpa-upload-plan"]').forEach(input => { input.checked = (settings.cpa_upload_excluded_plans || []).includes(input.value); });
    }
  }
  function filteredAccounts() {
    return state.accountIndex.filter(state.accountFilter,state.accountQuery);
  }
  const paintedRows = new Map();
  function sameAccountRow(account) {
    const prior = paintedRows.get(account.id);
    return prior?.account === account && prior.editing === (state.accountEditing?.id === account.id) &&
      prior.logs === (accountLogs.account === account.id) && prior.starting === (state.accountStarting === account.id);
  }
  function setLabel(node, text) {
    if (node.textContent !== text) node.textContent = text;
  }
  function renderAccounts() {
    $('login-workbench').toggleAttribute('data-accounts-loaded', state.accountsLoaded);
    const count = state.accounts.length;
    const filtered = filteredAccounts();
    const pages = Math.max(1, Math.ceil(filtered.length / 20));
    state.accountPage = Math.min(state.accountPage, pages - 1);
    const shown = filtered.slice(state.accountPage * 20, (state.accountPage + 1) * 20);
    const totals = state.accountIndex.totals;
    const filterLabels = { all:'全部状态', attention:'待处理', linked:'已绑定', active:'进行中' };
    for (const option of $('account-status-filter').options) setLabel(option, `${filterLabels[option.value]} · ${state.accountsLoaded ? totals[option.value] : '—'}`);
    if ($('account-status-filter').value !== state.accountFilter) $('account-status-filter').value = state.accountFilter;
    let message = '';
    if (state.readErrors.has('账号列表')) message = (state.accountsLoaded ? '显示上次读取的账号，正在等待重新读取。' : '账号列表读取失败，正在等待重新读取。') + state.readErrors.get('账号列表');
    else if (state.readErrors.has('巡检设置')) message = '巡检设置暂未刷新，部分操作暂不可用。';
    setLabel($('account-list-summary'), message);
    $('account-list-summary').hidden = !message;
    $('account-table-wrap').classList.toggle('hidden', !filtered.length);
    const guide = $('account-empty');
    guide.hidden = count > 0 || state.readErrors.has('账号列表');
    if (!guide.hidden) {
      const title = $('account-empty-title');
      const label = state.accountsLoaded ? '尚未添加登录账号' : connected() ? '正在读取账号列表' : '连接 CPA，查看登录账号';
      if (title.textContent !== label) title.textContent = label;
    }
    $('account-no-results').hidden = !state.accountsLoaded || !count || filtered.length > 0;
    setLabel($('account-filter-count'), state.accountQuery || state.accountFilter !== 'all' ? `${filtered.length} 个匹配` : '');
    setLabel($('account-page-label'), filtered.length ? `${state.accountPage * 20 + 1}–${Math.min((state.accountPage + 1) * 20, filtered.length)} / ${filtered.length}` : '0 个账号');
    document.querySelector('.account-pagination').hidden = !count || pages <= 1 && !state.accountQuery && state.accountFilter === 'all';
    $('account-page-prev').hidden = pages <= 1;
    $('account-page-next').hidden = pages <= 1;
    const table = $('account-list');
    if (shown.length !== paintedRows.size || shown.some((row,i) => !sameAccountRow(row) || paintedRows.get(row.id).position !== i)) {
      const activeElement = document.activeElement;
      const logFocused = accountLogs.row?.contains(activeElement) ? activeElement : null;
      const logFocusedKey = logFocused?.closest('details')?.dataset.logKey;
      const logTop = accountLogs.row?.querySelector('#account-log-viewport')?.scrollTop || 0;
      const focused = activeElement?.dataset;
      const changed = shown.filter(row => !sameAccountRow(row));
      const incoming = new Set(shown.map(row => row.id));
      for (const [id,prior] of paintedRows) {
        if (incoming.has(id)) continue;
        prior.node.remove();
        paintedRows.delete(id);
      }
      if (!incoming.has(accountLogs.account)) accountLogs.row?.remove();
      const staging = document.createElement('tbody');
      staging.innerHTML = changed.map(account => {
        const id = escapeHTML(account.id);
        // Account metadata already includes all fields used by the row's job label.
        const job = { id: account.last_job_id, account_id: account.id, created_at: account.last_job_created_at, automatic: account.last_job_automatic, phase: account.last_job_phase, intent: account.last_job_intent, status: account.last_job_status, error_code: account.last_job_error_code, error_stage: account.last_job_error_stage, error_reason: account.last_job_error_reason, auto_commit: account.last_job_auto_commit, enable_credential: account.last_job_auto_commit, credential_enabled: account.last_job_credential_enabled, action: account.last_job_action, security_status: account.last_job_security_status, totp_reset: account.last_job_totp_reset, devices_logged_out: account.last_job_devices_logged_out };
        const failed = ['failed', 'interaction_required', 'conflict', 'interrupted', 'expired'].includes(account.last_job_status);
        const bindingIssue = account.binding_read_error;
        const healthDetail = account.security_pending ? '安全操作待核对' : bindingIssue ? (bindingIssue === 'identity_conflict' ? '凭证身份冲突' : '无法核实凭证绑定') : account.health_reason && !['no_auth_failure_observed', 'unbound', 'login_required'].includes(account.health_reason) ? healthReason(account.health_reason) : '';
        const last = account.last_job_status ? jobLabel(job) : '暂无记录';
        const unresolved = ['commit_unknown', 'saved_not_adopted', 'security_uncertain'].includes(account.last_job_status);
        const submitting = state.accountStarting === account.id;
        const auto = account.auto_relogin ? (account.attention_required ? '自动登录已暂停' : '允许自动登录') : '';
        const awaitingInspection = account.health_reason === 'awaiting_inspection' && ['unknown', 'not_checked'].includes(account.health_status);
        const unbound = !account.auth_id && ['not_linked', 'unbound', 'unknown', 'not_checked'].includes(account.health_status);
        const healthText = bindingIssue ? '状态待核实' : unbound ? '尚未绑定' : awaitingInspection ? '待巡检' : healthLabel(account.health_status);
        const healthTone = bindingIssue ? 'warn' : ['needs_reauth', 'requires_sign_in', 'auth_failed', 'missing', 'identity_changed'].includes(account.health_status) ? 'bad' : ['paused', 'quality_paused', 'disabled', 'manual_disabled', 'cooldown', 'native_cooldown'].includes(account.health_status) ? 'warn' : ['healthy', 'available', 'ok', 'no_auth_failure'].includes(account.health_status) ? 'good' : '';
        const jobTone = (account.last_job_status === 'committed' && job.credential_enabled || account.last_job_status === 'succeeded') ? 'good' : account.last_job_status === 'interaction_required' ? 'warn' : failed ? 'bad' : unresolved || account.last_job_status === 'awaiting_commit' ? 'warn' : '';
        const loginBusy = submitting || activeStates.has(account.last_job_status);
        const loginProgress = isSecurityJob(job) ? last : ({ queued: '排队中', running: '登录中', waiting_browser: '待授权', exchanging: '授权中', validating: '核验中', committing: '保存中', cancelling: '取消中' })[account.last_job_status] || last;
        const loginBlocked = manualLoginBlocked(account);
        const uploadJob = account.pending_upload_job_id || (account.last_job_status === 'awaiting_commit' ? account.last_job_id : '');
        const loginLabel = submitting ? '提交中' : (account.security_pending && !activeStates.has(account.last_job_status)) || unresolved ? '待核对' : loginBlocked ? loginProgress : '2FA 登录';
        const loginTitle = loginBusy && job.phase && !submitting ? `${loginLabel} · ${phaseLabel(job.phase)}` : loginLabel;
        const plan = planType(account.plan_type);
        const identityNote = account.credentials_error ? '资料不可读取' : account.label || auto;
        const identityDetails = [account.label, auto, account.last_login_at ? `上次授权 ${date(account.last_login_at)}` : '', account.credentials_error ? '登录资料暂不可读取' : ''].filter(Boolean).join(' · ');
        const activitySummary = operationLabel(job);
        const activityTitle = account.last_job_id ? [activitySummary, last, job.created_at ? date(job.created_at) : ''].filter(Boolean).join('｜') : last;
        return `<tr class="account-row${state.accountEditing?.id === account.id || accountLogs.account === account.id ? ' selected' : ''}" data-account-row="${id}" data-active="${activeStates.has(account.last_job_status)}">
          <td data-label="账号"><div class="account-identity">
            <span class="account-avatar" aria-hidden="true">${escapeHTML((account.email || '?').slice(0, 1).toUpperCase())}</span><div class="account-identity-copy"><strong class="account-email" title="${escapeHTML(account.email || '')}">${escapeHTML(account.email || '邮箱暂不可读取')}</strong>
            <div class="account-identity-meta"><span class="account-plan" data-plan="${plan}" title="${plan === 'unknown' ? '暂无可识别的套餐授权信息；未知不等于 Free' : `授权套餐：${escapeHTML(planLabel(plan))}，来自授权快照，非实时订阅查询`}"><span class="account-plan-label">套餐</span><span class="account-plan-value">${escapeHTML(plan === 'unknown' ? '未知' : planLabel(plan))}</span></span>${identityNote ? `<span class="account-identity-note${account.credentials_error ? ' error-note' : ''}" title="${escapeHTML(identityDetails)}">${escapeHTML(identityNote)}</span>` : ''}</div>
          </div></div></td>
          <td data-label="CPA 状态"><div class="account-status" title="${escapeHTML([healthText, account.auth_id, healthDetail, account.last_checked_at ? `最近巡检 ${date(account.last_checked_at)}` : '', account.next_check_at ? `下次巡检 ${date(account.next_check_at)}` : ''].filter(Boolean).join('｜'))}">
            <span class="account-health-tag ${healthTone}"><span class="account-state-dot" aria-hidden="true"></span><span class="account-status-text">${escapeHTML(healthText)}</span></span>
            <small class="account-status-summary">${escapeHTML(healthDetail || (account.last_checked_at ? `巡检 ${compactDate(account.last_checked_at)}` : account.auth_id || '登录后自动上传 CPA'))}</small>
          </div></td>
          <td data-label="最近操作"><div class="account-activity" title="${escapeHTML(activityTitle)}">
            <div class="account-activity-heading">${account.last_job_status === 'awaiting_commit' ? `<button type="button" class="account-job-status account-status-link ${jobTone}" data-account-action="task" data-account-id="${id}" aria-label="${escapeHTML(last)}，核对授权"><span class="account-state-dot" aria-hidden="true"></span><span class="account-status-text">${escapeHTML(last)}</span></button>` : `<span class="account-job-status ${jobTone}" data-active="${activeStates.has(account.last_job_status)}"><span class="account-state-dot" aria-hidden="true"></span><span class="account-status-text">${escapeHTML(last)}</span></span>`}${job.created_at ? `<time class="account-operation-time" title="${escapeHTML(date(job.created_at))}">${escapeHTML(compactDate(job.created_at)).replace(/^(.*?)(\d{2}:\d{2})$/, '<span class="account-operation-date">$1</span>$2')}</time>` : ''}</div>
            ${account.last_job_id ? `<button type="button" class="account-operation-type" data-account-action="logs" data-account-id="${id}" aria-label="${escapeHTML(activityTitle)}，查看日志" aria-expanded="${accountLogs.account === account.id}">${escapeHTML(activitySummary)}</button>` : ''}
          </div></td>
          <td data-label="操作"><div class="account-row-actions">
            <div class="account-primary-actions">
              <button type="button" class="account-action account-start-action" data-account-action="start" data-account-id="${id}" title="${escapeHTML(loginTitle)}" aria-busy="${loginBusy}" data-unavailable="${loginBlocked || !accountLoginAvailable() || !!account.credentials_error || securityProxyIssue(account)}" ${loginBlocked ? 'disabled' : ''}>${accountIcon('login')}<span class="account-action-label">${escapeHTML(loginLabel)}</span></button>
              <button type="button" class="account-action account-reset-action" data-account-action="reset_totp" data-account-id="${id}" title="重置 2FA，核对后执行" disabled>${accountIcon('reset')}<span class="account-action-label">重置 2FA</span></button>
              <button type="button" class="account-action account-delete-action" data-account-action="delete" data-account-id="${id}" aria-label="删除账号 ${escapeHTML(account.email || account.id)}" aria-haspopup="dialog" aria-controls="account-delete-confirm" title="删除账号资料，确认后执行；CPA 凭证仍保留" disabled>${accountIcon('delete')}<span class="account-action-label">删除</span></button>
            </div>
            <div class="account-secondary-actions">
              <button type="button" class="account-action" data-account-action="upload" data-account-id="${id}" data-unavailable="${!uploadJob || !!account.security_pending || job.error_code === 'cpa_plan_excluded'}" title="${job.error_code === 'cpa_plan_excluded' ? '此套餐已排除上传' : uploadJob ? '核对并上传 CPA 凭证' : '生成新授权后可上传'}" disabled>${accountIcon('upload')}<span class="account-action-label">上传</span></button>
              <button type="button" class="account-action account-logs-action" data-account-action="logs" data-account-id="${id}" aria-label="查看日志" title="${accountLogs.account === account.id ? '收起日志' : '查看日志'}" aria-expanded="${accountLogs.account === account.id}">${accountIcon('logs')}<span class="account-action-label">日志</span></button>
              <button type="button" class="account-action account-more-action" data-account-action="more" data-account-id="${id}" title="更多操作" aria-controls="account-actions-menu" aria-expanded="${menuAccountID === account.id}" aria-label="${escapeHTML(account.email || '账号')}的更多操作"><span class="account-action-label">更多</span>${accountIcon('down')}</button>
            </div>
          </div></td>
        </tr>`;
      }).join('');
      for (const account of changed) {
        const node = staging.firstElementChild;
        node.remove();
        paintedRows.get(account.id)?.node.replaceWith(node);
        paintedRows.set(account.id,{account,node,editing:state.accountEditing?.id === account.id,
          logs:accountLogs.account === account.id,starting:state.accountStarting === account.id});
      }
      let cursor = table.firstElementChild;
      shown.forEach((row,i) => {
        const paint = paintedRows.get(row.id);
        paint.position = i;
        if (cursor && cursor === accountLogs.row) cursor = cursor.nextElementSibling;
        if (cursor !== paint.node) table.insertBefore(paint.node,cursor);
        cursor = paint.node.nextElementSibling;
      });
      mountAccountLogs();
      if (accountLogs.row) accountLogs.row.querySelector('#account-log-viewport').scrollTop = logTop;
      if (logFocused?.isConnected) logFocused.focus({ preventScroll: true });
      else if (logFocusedKey && accountLogs.row) [...accountLogs.row.querySelectorAll('details')].find(detail => detail.dataset.logKey === logFocusedKey)?.querySelector('summary').focus({ preventScroll: true });
      if (focused?.accountId && focused?.accountAction) [...$('account-list').querySelectorAll('[data-account-action]')].find(button => button.dataset.accountId === focused.accountId && button.dataset.accountAction === focused.accountAction && button.className === activeElement.className)?.focus({ preventScroll: true });
    }
    updateAccountControls();
  }
  function accountLogJobs() {
    const account = state.accountIndex.get(accountLogs.account);
    if (!account) return [];
    const indexed = new Map();
    for (const job of [...state.jobs, ...accountLogs.jobs]) {
      if (job.account_id === account.id && (!indexed.has(idOf(job)) || (job.revision || 0) >= (indexed.get(idOf(job)).revision || 0))) indexed.set(idOf(job), job);
    }
    const jobs = [...indexed.values()];
    jobs.sort((a, b) => String(b.created_at || '').localeCompare(String(a.created_at || '')));
    return jobs;
  }
  function jobsForAccount() {
    const jobs = accountLogJobs();
    const account = state.accountIndex.get(accountLogs.account);
    const selected = accountLogs.scope === 'history' ? accountLogs.selected || idOf(jobs[0]) : account?.last_job_id;
    return jobs.filter(job => idOf(job) === selected).slice(0, 1);
  }
  function resetAccountLogs() {
    accountLogs.read++;
    accountLogCycle = null;
    accountLogs.row?.remove();
    Object.assign(accountLogs, { account: '', scope: 'current', selected: '', query: '', filter: 'all', follow: true, loading: false, error: '', updated: '', signature: '', row: null, jobs: [], hasMore: false });
    accountLogs.cache.clear();
  }
  function toggleAccountLogs(account) {
    const close = accountLogs.account === account.id;
    resetAccountLogs();
    if (!close) accountLogs.account = account.id;
    renderAccounts();
    if (!close) loadAccountLogs();
  }
  function mountAccountLogs() {
    const anchor = [...$('account-list').querySelectorAll('.account-row')].find(row => row.dataset.accountRow === accountLogs.account);
    if (!anchor) return;
    if (!accountLogs.row) {
      const row = document.createElement('tr');
      row.className = 'account-log-row';
      row.innerHTML = `<td colspan="4"><section class="account-log-panel" aria-label="账号操作日志">
        <div class="account-log-header"><div class="account-log-heading">${accountIcon('logs')}<strong>操作日志</strong><span data-log-count></span></div>
          <div class="account-log-tools"><div class="account-log-filters" aria-label="日志范围"><button type="button" data-account-log-action="current">最近一次</button><button type="button" data-account-log-action="history">历史任务</button></div>
          <button type="button" class="account-log-tool" data-account-log-action="refresh" aria-label="刷新操作日志" title="刷新">${accountIcon('refresh')}</button>
          <button type="button" class="account-log-text-tool" data-account-log-action="copy">${accountIcon('copy')}<span>复制摘要</span></button>
          <button type="button" class="account-log-text-tool" data-account-log-action="export">${accountIcon('download')}<span>导出 JSON</span></button></div>
        </div>
        <label class="account-log-history" hidden><span>选择任务</span><select data-log-job aria-label="选择历史任务"></select><small data-log-history-note></small></label>
        <div class="account-log-read-error" role="status" hidden></div><div class="account-log-overview"></div>
        <div class="account-log-result" aria-label="排查建议" hidden></div>
        <div class="account-log-toolbar"><div class="account-log-filters" aria-label="日志筛选"><button type="button" data-account-log-action="all">全部</button><button type="button" data-account-log-action="errors">异常 <span data-log-errors>0</span></button></div><label class="account-log-search">${accountIcon('search')}<input type="search" data-log-search aria-label="搜索操作日志" placeholder="搜索阶段、原因或代码" autocomplete="off"></label><span data-log-matches></span></div>
        <div class="account-log-column-head"><span>时间 / 间隔</span><span>级别</span><span>执行阶段与结果</span></div>
        <div id="account-log-viewport" class="account-log-viewport" tabindex="0" role="region" aria-label="操作日志内容"></div>
        <div class="account-log-footer"><span data-log-update role="status"></span><button type="button" data-account-log-action="follow" aria-pressed="true">跟随最新</button></div>
      </section></td>`;
      row.querySelector('[data-log-search]').addEventListener('input', event => {
        accountLogs.query = event.target.value; accountLogs.follow = false; renderAccountLogs();
      });
      row.querySelector('[data-log-job]').addEventListener('change', event => {
        accountLogs.selected = event.target.value; accountLogs.follow = false;
        renderAccountLogs(); loadAccountLogs();
      });
      accountLogs.row = row;
      row.addEventListener('toggle', event => {
        if (event.target.matches('details[open]') && accountLogs.follow) { accountLogs.follow = false; renderAccountLogs(); }
      }, true);
      row.querySelector('#account-log-viewport').addEventListener('scroll', event => {
        const viewport = event.currentTarget;
        if (viewport.scrollHeight - viewport.clientHeight - viewport.scrollTop > 12 && accountLogs.follow) {
          accountLogs.follow = false; renderAccountLogs();
        }
      });
    }
    if (anchor.nextElementSibling !== accountLogs.row) anchor.after(accountLogs.row);
    renderAccountLogs();
  }
  function visibleLogEntries() {
    return jobsForAccount().flatMap(job => filterLogEntries(accountLogs.cache.get(idOf(job))?.entries || [], job, accountLogs.filter, accountLogs.query).map(entry => ({ ...entry, job_id: idOf(job) })));
  }
  function accountLogReport() {
    return buildLogReport(jobsForAccount(), accountLogs.cache, {
      ui_version: JSON.parse($('build-info').textContent).ui_version,
      runtime_version: state.capabilities?.runtime?.runtime_version || 'unknown',
      scope: accountLogs.scope, history_limited: accountLogs.hasMore,
      read_incomplete: !!accountLogs.error || accountLogs.loading,
    });
  }
  function renderAccountLogs() {
    const row = accountLogs.row;
    if (!row) return;
    const jobs = jobsForAccount();
    const job = jobs[0];
    const entries = visibleLogEntries();
    const saved = job && accountLogs.cache.get(idOf(job));
    const all = saved?.entries || [];
    row.querySelector('[data-log-count]').textContent = `${all.length} 条事件`;
    row.querySelector('[data-log-errors]').textContent = String(all.filter(logEntryIsIssue).length);
    for (const action of ['current', 'history', 'all', 'errors', 'follow']) row.querySelector(`[data-account-log-action="${action}"]`).setAttribute('aria-pressed', String([accountLogs.scope, accountLogs.filter, accountLogs.follow && 'follow'].includes(action)));
    row.querySelector('[data-account-log-action="refresh"]').disabled = accountLogs.loading;
    for (const action of ['copy', 'export']) row.querySelector(`[data-account-log-action="${action}"]`).disabled = !job;
    const history = row.querySelector('.account-log-history');
    history.hidden = accountLogs.scope !== 'history';
    const options = accountLogJobs().map(item => `<option value="${escapeHTML(idOf(item))}">${escapeHTML(`${date(item.created_at)} · ${operationLabel(item)} · ${jobLabel(item)} · ${idOf(item).slice(0, 8)}`)}</option>`).join('');
    const select = row.querySelector('[data-log-job]');
    if (select.dataset.options !== options) { select.innerHTML = options; select.dataset.options = options; }
    if (job) select.value = idOf(job);
    row.querySelector('[data-log-history-note]').textContent = accountLogs.hasMore ? '仅列出最近 200 次任务' : `${accountLogJobs().length} 次任务`;
    const error = row.querySelector('.account-log-read-error');
    error.hidden = !accountLogs.error; error.textContent = accountLogs.error;
    const retention = logRetention(saved);
    row.querySelector('[data-log-update]').textContent = [accountLogs.loading ? '正在读取…' : accountLogs.updated ? `更新于 ${logTime(accountLogs.updated)}` : '尚未读取', '间隔为相邻事件记录时间差'].join(' · ');
    row.querySelector('[data-log-matches]').textContent = accountLogs.query || accountLogs.filter === 'errors' ? `${entries.length} / ${all.length} 条` : '';
    const overview = row.querySelector('.account-log-overview');
    const timing = logTiming(all);
    const lastPhase = [...all].reverse().find(entry => entry.error_stage || entry.phase);
    const overviewHTML = job ? `<div class="account-log-summary"><strong>${escapeHTML(operationLabel(job))}</strong><span class="account-log-outcome" data-status="${escapeHTML(job.status)}">${escapeHTML(jobLabel(job))}</span><span>${escapeHTML(job.method === 'browser' ? '浏览器授权' : '密码与 2FA')}</span><span>${job.automatic ? '自动触发' : '手动触发'}</span>${timing ? `<span>记录跨度 <b>${escapeHTML(timing)}</b></span>` : ''}</div><div class="account-log-reference"><span>任务 <code>${escapeHTML(idOf(job))}</code></span><time>${escapeHTML(date(job.created_at))}</time></div>${lastPhase ? `<div class="account-log-reference"><span>最后记录阶段：${escapeHTML(phaseLabel(lastPhase.error_stage || lastPhase.phase))}</span>${securityResult(job) ? `<span>当前已确认：${escapeHTML(securityResult(job))}</span>` : ''}</div>` : ''}${retention ? `<p class="account-log-retention">${escapeHTML(retention)}</p>` : ''}` : '';
    if (overview.innerHTML !== overviewHTML) overview.innerHTML = overviewHTML;
    const result = row.querySelector('.account-log-result');
    result.hidden = !job || (!job.error_code && !['failed', 'conflict', 'interaction_required', 'security_uncertain', 'commit_unknown', 'saved_not_adopted', 'interrupted', 'expired'].includes(job.status));
    if (!result.hidden) {
      const codes = [['错误', job.error_code], ['阶段', job.error_stage], ['原因', job.error_reason]].filter(([,value]) => value);
      result.classList.toggle('is-error', ['failed', 'conflict', 'security_uncertain', 'commit_unknown', 'saved_not_adopted'].includes(job.status));
      const resultHTML = `<strong>${escapeHTML(jobDiagnostic(job) || jobLabel(job))}</strong><p>${escapeHTML(diagnosticAdvice(job))}</p>${codes.length ? `<div class="account-log-codes">${codes.map(([label,value])=>`<span>${label} <code>${escapeHTML(value)}</code></span>`).join('')}</div>` : ''}`;
      if (result.innerHTML !== resultHTML) result.innerHTML = resultHTML;
    }
    const signature = JSON.stringify([jobs, entries, saved?.legacy, saved?.truncated, accountLogs.filter, accountLogs.query, accountLogs.scope, accountLogs.loading && !all.length]);
    if (signature === accountLogs.signature) return;
    accountLogs.signature = signature;
    const viewport = row.querySelector('#account-log-viewport');
    const top = viewport.scrollTop;
    const opened = new Set([...viewport.querySelectorAll('details[open]')].map(detail => detail.dataset.logKey));
    const focused = document.activeElement?.closest('details')?.dataset.logKey;
    viewport.innerHTML = renderLogEntries(entries, all, job, opened) || `<p class="account-log-empty">${accountLogs.loading ? '正在读取操作日志…' : saved?.legacy ? '历史任务没有完整事件记录，可查看上方任务结果。' : accountLogs.query ? '没有匹配的日志，请调整搜索词。' : accountLogs.filter === 'errors' ? '本次任务暂无异常日志' : job ? '此任务暂无操作日志' : '此账号暂无任务记录'}</p>`;
    if (focused) [...viewport.querySelectorAll('details')].find(detail => detail.dataset.logKey === focused)?.querySelector('summary').focus({ preventScroll: true });
    viewport.scrollTop = accountLogs.follow ? viewport.scrollHeight : top;
  }
  function loadAccountLogs(force = false) {
    if (!accountLogs.account || !canReadDisplay()) return Promise.resolve();
    if (accountLogCycle?.epoch === state.epoch && accountLogCycle.account === accountLogs.account && accountLogCycle.read === accountLogs.read) {
      accountLogCycle.pending = true;
      accountLogCycle.force ||= force;
      return accountLogCycle.promise;
    }
    const cycle = { epoch: state.epoch, account: accountLogs.account, read: accountLogs.read, pending: false, force, promise: null };
    const valid = () => current(cycle.epoch) && cycle.account === accountLogs.account && cycle.read === accountLogs.read;
    accountLogCycle = cycle;
    accountLogs.loading = true;
    cycle.promise = (async () => {
      try {
        do {
          const forceRead = cycle.force;
          cycle.pending = false; cycle.force = false;
          await readAccountLogSnapshot(cycle, forceRead);
        } while (cycle.pending && valid() && canReadDisplay());
      } catch (error) {
        if (valid() && !isDiscarded(error)) accountLogs.error = '日志读取未完成，已保留已加载内容。请点击刷新重试。';
      } finally {
        if (accountLogCycle === cycle) {
          accountLogCycle = null;
          accountLogs.loading = false;
          if (valid()) renderAccountLogs();
        }
      }
    })();
    return cycle.promise;
  }
  async function readAccountLogSnapshot(cycle, force) {
    const accountID = cycle.account;
    const scope = accountLogs.scope;
    const valid = () => current(cycle.epoch) && accountID === accountLogs.account && cycle.read === accountLogs.read && scope === accountLogs.scope;
    accountLogs.error = ''; renderAccountLogs();
    try {
      const history = await get(`/jobs?account_id=${encodeURIComponent(accountID)}&limit=200`);
      if (!valid()) return;
      if (!Array.isArray(history.items) || history.items.some(job => !idOf(job) || job.account_id !== accountID)) throw new Error('invalid_job_response');
      const currentID = scope === 'history' ? accountLogs.selected : state.accountIndex.get(accountID)?.last_job_id;
      const retainedJob = accountLogJobs().find(job => idOf(job) === currentID);
      accountLogs.jobs = [...history.items, ...(retainedJob && !history.items.some(job => idOf(job) === currentID) ? [retainedJob] : [])];
      accountLogs.hasMore = !!history.has_more;
      if (currentID && !history.items.some(job => idOf(job) === currentID)) {
        let detail;
        try { detail = await get(`/detail?id=${encodeURIComponent(currentID)}`); }
        catch (error) {
          if (valid() && error.status === 404) {
            accountLogs.error = '所选任务已不存在，已保留此前加载的内容。';
            return;
          }
          throw error;
        }
        if (!valid()) return;
        if ((scope === 'history' ? accountLogs.selected : state.accountIndex.get(accountID)?.last_job_id) !== currentID) { cycle.pending = true; return; }
        const job = detail.job || detail;
        if (idOf(job) !== currentID || job.account_id !== accountID || typeof job.status !== 'string') throw new Error('invalid_job_response');
        accountLogs.jobs = [...accountLogs.jobs.filter(item => idOf(item) !== currentID), job];
      }
      const jobs = jobsForAccount();
      const pending = jobs.filter(job => force || accountLogs.cache.get(idOf(job))?.revision !== job.revision || !accountLogs.cache.has(idOf(job)) || activeStates.has(job.status));
      for (let index = 0; index < pending.length; index += 4) {
        const responses = await Promise.allSettled(pending.slice(index, index + 4).map(async job => {
          return { job, response: await readLogSnapshot(job, valid) };
        }));
        if (!valid()) return;
        if (responses.some(response => response.status === 'rejected' && isDiscarded(response.reason))) return;
        for (const response of responses) {
          if (response.status === 'rejected') { accountLogs.error = '日志读取未完成，已保留已加载内容。请点击刷新重试。'; continue; }
          const { job, response: data } = response.value;
          if (data) accountLogs.cache.set(idOf(job), data);
        }
        renderAccountLogs();
        if (responses.every(response => response.status === 'rejected')) break;
      }
      if (valid() && !accountLogs.error) accountLogs.updated = new Date().toISOString();
    } catch (error) {
      if (valid() && !isDiscarded(error)) accountLogs.error = '日志读取未完成，已保留已加载内容。请点击刷新重试。';
    } finally {
      if (valid()) renderAccountLogs();
    }
  }
  $('account-list').addEventListener('click', async event => {
    const button = event.target.closest('[data-account-log-action]');
    if (!button || button.disabled) return;
    const action = button.dataset.accountLogAction;
    if (action === 'current' || action === 'history') { accountLogs.scope = action; renderAccountLogs(); await loadAccountLogs(); }
    else if (action === 'all' || action === 'errors') { accountLogs.filter = action; renderAccountLogs(); }
    else if (action === 'refresh') await loadAccountLogs(true);
    else if (action === 'follow') {
      accountLogs.follow = !accountLogs.follow; renderAccountLogs();
      if (accountLogs.follow) { const viewport = $('account-log-viewport'); viewport.scrollTop = viewport.scrollHeight; }
    } else if (action === 'copy' || action === 'export') {
      const accountID = accountLogs.account;
      const report = accountLogReport();
      try {
        if (action === 'copy') await navigator.clipboard.writeText(logReportText(report));
        else {
          const url = URL.createObjectURL(new Blob([JSON.stringify(report, null, 2)], { type: 'application/json' }));
          const anchor = document.createElement('a'); anchor.href = url; anchor.download = `login-diagnostics-${report.jobs[0]?.id || 'account'}.json`; anchor.click(); URL.revokeObjectURL(url);
        }
        if (accountID === accountLogs.account) accountLogs.row.querySelector('[data-log-update]').textContent = action === 'copy' ? '已复制所选任务摘要与全部已加载事件' : '已导出所选任务与全部已加载事件';
      } catch {
        if (accountID === accountLogs.account) { accountLogs.error = action === 'copy' ? '复制失败，请使用“导出 JSON”保存排查信息。' : '导出失败，请重试。'; renderAccountLogs(); }
      }
    }
  });

  function setReadError(name, error) {
    if (isDiscarded(error)) return;
    if (error) state.readErrors.set(name, error.status === 403 ? 'CPA 拒绝了页面访问（403）。' : error.status === 429 ? 'CPA 正在限流（429）。' : '');
    else state.readErrors.delete(name);
    renderReadStatus();
    updateControls();
  }
  function renderReadStatus() {
    const failed = [...state.readErrors.keys()];
    if (state.open) onFreshness?.(failed.length > 0, !state.accountsLoaded);
    const reasons = [...new Set(state.readErrors.values())].join('');
    const message = failed.length ? `${failed.join('、')}暂未刷新，正在等待重新读取。${reasons}` : '';
    for (const id of ['login-history-read-note', 'login-settings-read-note']) {
      $(id).hidden = !failed.length;
      $(id).textContent = message;
    }
  }
  async function readAccountList(initialAccounts) {
    const previous = state.accountIndex;
    const basis = initialAccounts || !state.accountsAvailable ? '' : accountBasis;
    const data = initialAccounts ? {items:initialAccounts} : await snapshotRead('/accounts',basis);
    return readAccountPage(data,data?.[accountValidation] || '',basis,previous);
  }
  async function loadAccounts(initialAccounts) {
    const epoch = state.epoch;
    const sequence = ++state.accountRead;
    const isCurrent = () => current(epoch) && sequence === state.accountRead;
    async function read(response, label, apply) {
      try {
        const data = await response;
        if (!isCurrent()) return false;
        apply(data);
        setReadError(label, null);
        return true;
      } catch (error) {
        if (isCurrent() && !isDiscarded(error)) {
          if (label === '账号列表') { state.accountsAvailable = false; accountBasis = ''; }
          setReadError(label, error);
        }
        return false;
      } finally {
        if (isCurrent()) renderAccounts();
      }
    }
    await Promise.all([
      read(readAccountList(initialAccounts), '账号列表', index => {
        const recovering = !state.accountsAvailable;
        state.accountIndex = index;
        accountBasis = index.validator;
        state.accountsLoaded = state.accountsAvailable = true;
        if (recovering && picker) refreshPicker();
      }),
      read(snapshotRead('/accounts/settings'), '巡检设置', data => {
        if (!Number.isSafeInteger(data?.revision) || typeof data.inspection_enabled !== 'boolean' || typeof data.auto_relogin_enabled !== 'boolean' || !Number.isFinite(data.interval_minutes)) throw new Error('invalid_settings');
        state.accountSettings = data;
        renderAccountSettings();
      }),
    ]);
    if (!isCurrent()) return;
    updateAccountControls();
  }
  async function accountAction(action, requireAccount = true) {
    if (requireAccount ? accountBusy() : state.busy.has('account') || !current(state.epoch) || navigator.onLine === false) return;
    const epoch = state.epoch;
    state.busy.add('account'); updateAccountControls(); feedback(); editorFeedback();
    try { await action(epoch); }
    catch (error) { if (current(epoch)) { fail(error); try { await loadAccounts(); } catch {} } }
    finally { state.busy.delete('account'); if (current(epoch)) updateAccountControls(); }
  }
  function showAccountImport(event) {
    if (accountBusy()) return;
    clearSecrets(); closeAccountEditors(); feedback();
    importOpener = event?.currentTarget || $('account-import-open');
    updateAccountControls();
    $('account-import-dialog').showModal();
    $('account-import-text').focus({ preventScroll: true });
  }
  async function showAccountEditor(account) {
    closeAccountMenu();
    if (accountBusy()) return;
    clearSecrets(); closeAccountEditors(); feedback();
    editorOriginID = account.id;
    const epoch = state.epoch;
    const sequence = ++state.accountDetailRead;
    state.accountEditing = { ...account };
    state.accountDetailLoading = true; state.accountDetailFailed = false;
    editorFeedback();
    $('account-editor-retry').hidden = true;
    $('account-editor-identity').textContent = account.email || '';
    $('account-login-options').hidden = !!account.auth_id;
    $('account-editor-title').textContent = '账号资料';
    $('account-label').value = account.label || '';
    $('account-proxy-url').value = '';
    $('account-email').value = account.email || '';
    renderEffectiveProxy(account);
    $('account-auto-relogin').checked = !!account.auto_relogin;
    $('account-secret-editor').hidden = false;
    $('account-secret-editor').querySelectorAll('input').forEach(input => { input.required = false; });
    $('account-security-recovery').hidden = true;
    $('account-security-recovery-secret').value = '';
    $('account-editor-note').textContent = '正在读取登录资料…';
    renderAccounts();
    $('account-editor-dialog').showModal();
    $('account-editor-close').focus({ preventScroll: true });
    try {
      if (!canReadDisplay()) throw new DiscardedRequest();
      const detail = await request(`/accounts/detail?id=${encodeURIComponent(account.id)}`,'GET',undefined,undefined,{fresh:true});
      if (!current(epoch) || sequence !== state.accountDetailRead || state.view !== 'accounts' || state.accountEditing?.id !== account.id) {
        if (detail.security_recovery) for (const name of Object.keys(detail.security_recovery)) detail.security_recovery[name] = '';
        if (detail.credentials) for (const name of Object.keys(detail.credentials)) detail.credentials[name] = '';
        return;
      }
      if (detail.account?.id !== account.id || !Number.isSafeInteger(detail.account.revision)) {
        for (const fields of [detail.credentials,detail.security_recovery]) if (fields) for (const name of Object.keys(fields)) fields[name] = '';
        throw TypeError('invalid_account');
      }
      state.accountEditing = accountMetadata(detail.account);
      pickerDetails.hidden = !!detail.account.auth_id;
      if (!detail.account.auth_id) picker = new AccountTargets();
      renderEffectiveProxy(detail.account);
      $('account-label').value = detail.account.label || '';
      $('account-proxy-url').value = detail.account.proxy_url || '';
      $('account-auto-relogin').checked = !!detail.account.auto_relogin;
      $('account-email').value = detail.credentials.email || '';
      $('account-password').value = detail.credentials.password || '';
      $('account-totp').value = detail.credentials.totp_secret || '';
      editorCredentials = { password: $('account-password').value, totp_secret: $('account-totp').value.trim() };
      for (const name of Object.keys(detail.credentials)) detail.credentials[name] = '';
      renderSecurityRecovery(detail);
      $('account-editor-note').textContent = detail.account.auth_id ? detail.account.auth_id : '尚未绑定 CPA 凭证。首次登录成功后可开启自动登录。';
    } catch (error) {
      if (current(epoch) && sequence === state.accountDetailRead) {
        $('account-email').value = account.email || '';
        state.accountDetailFailed = true;
        $('account-editor-note').textContent = '';
        editorFeedback(`${error instanceof TypeError ? '登录资料读取失败。' : messageFor(error.code)} 可点击重试重新读取。`);
        $('account-editor-retry').hidden = false;
      }
    } finally {
      if (current(epoch) && sequence === state.accountDetailRead) { state.accountDetailLoading = false; updateAccountControls(); refreshPicker(); }
    }
  }
  function renderEffectiveProxy(account) {
    const source = { account: '账号指定', login_default: '默认登录代理', credential: 'CPA 凭证代理', direct: '直接连接' }[account.proxy_source] || '来源未提供';
    $('account-effective-proxy').textContent = `${source} · ${account.effective_proxy_url || '出口尚未读取'}`;
    $('account-effective-proxy').classList.toggle('error-note', !!account.proxy_error);
  }
  function closeAccountLogin(restoreFocus = false) {
    const target = accountLoginTarget;
    accountLoginTarget = null;
    if ($('account-login-dialog').open) $('account-login-dialog').close();
    if (!restoreFocus || !target) return;
    if ($('account-editor-dialog').open) $('account-login-start').focus({ preventScroll: true });
    else focusAccount(target.id, 'start');
  }
  function openAccountLogin(account, targetID = '') {
    if (accountBusy() || manualLoginBlocked(account) || !accountLoginAvailable() || account.credentials_error || securityProxyIssue(account)) return;
    const fromEditor = $('account-editor-dialog').open;
    if (fromEditor && !pickerAllowed(account,targetID)) return;
    const label = account.email || account.masked_email || '';
    accountLoginTarget = { id: account.id, targetID, revision: account.revision, label, picker:fromEditor ? picker : null };
    $('account-login-submit').disabled = false;
    $('account-login-identity').textContent = label;
    $('account-login-upload').checked = readWorkflowPreference('login').upload;
    $('account-login-dialog').showModal();
  }
  async function startAccount(account, targetID, upload) {
    if (accountBusy() || manualLoginBlocked(account) || !accountLoginAvailable() || account.credentials_error || securityProxyIssue(account)) return;
    const epoch = state.epoch;
    const fromEditor = $('account-editor-dialog').open;
    if (fromEditor && !pickerAllowed(account,targetID)) return;
    state.accountStarting = account.id;
    renderAccounts();
    await accountAction(async requestEpoch => {
      const result = await submitAccountJob('/accounts/start', { id: account.id, revision: account.revision, upload_to_cpa: upload, ...(targetID ? { target_auth_id: targetID } : {}) }, requestEpoch);
      if (!current(requestEpoch)) return;
      const job = result.job || result;
      const saved = state.accountIndex.get(account.id);
      if (saved) applyAccountJob(saved, job);
      state.jobs = [job, ...state.jobs.filter(item => idOf(item) !== idOf(job))];
      if (state.view === 'accounts') selectJob(idOf(job));
      if (fromEditor) closeAccountEditor();
      renderAccounts();
      await reload();
    });
    if (current(epoch) && state.accountStarting === account.id) {
      state.accountStarting = '';
      renderAccounts();
      if (fromEditor && !$('account-editor-dialog').open && state.view === 'accounts') focusAccount(account.id);
    }
  }
  function taskActionBlocked() { return !state.open || !connected() || navigator.onLine === false || loading || !state.jobsAvailable || state.readErrors.has('任务详情') || state.busy.has('action') || state.busy.has('history-delete'); }
  function updateControls() {
    const unavailable = !state.open || !connected() || loading;
    $('login-refresh').disabled = unavailable;
    $('login-export').disabled = unavailable || !state.job || taskLogs.loading;
    updateHistoryDelete();
    $('login-job-detail').querySelectorAll('[data-login-action]').forEach(button => { button.disabled = taskActionBlocked() || button.hasAttribute('data-plan-blocked'); });
    updateAccountControls();
  }
  function updateHistoryDelete() {
    const button = $('login-history-delete-open');
    button.disabled = !state.job?.can_delete || taskActionBlocked();
    button.title = state.job && !state.job.can_delete ? '可删除已结束且无需核对的记录' : '删除所选历史记录';
  }
  async function loadStorageStatus() {
    const sequence = ++state.storageRead;
    const epoch = state.epoch;
    state.vault = state.capabilities?.vault || null;
    updateControls();
    try {
      const result = await get('/vault/status');
      if (!current(epoch) || sequence !== state.storageRead) return;
      state.vault = result;
      updateControls();
    } catch (error) { if (current(epoch) && !isDiscarded(error)) updateControls(); }
  }
  function renderJobs() {
    $('login-job-count').textContent = state.jobs.length ? String(state.jobs.length) + (taskList.hasMore ? '+' : '') : '';
    if (state.view !== 'tasks') return;
    const extra = state.job && idOf(state.job) === state.selected && !state.jobs.some(job => idOf(job) === state.selected) ? state.job : null;
    const signature = JSON.stringify([state.jobs, extra, state.selected, taskList.query, taskList.filter, taskList.hasMore]);
    if (state.jobSignature === signature) { revealSelectedJob(); return; }
    state.jobSignature = signature;
    const visible = extra ? [extra, ...state.jobs] : state.jobs;
    const jobs = filterTaskJobs(visible, taskList.filter, taskList.query);
    $('login-task-total').textContent = `${jobs.length}${jobs.length !== visible.length ? ` / ${visible.length}` : ''}${taskList.hasMore ? ' · 最近 200 条' : ' 条'}${extra ? '及当前所选记录' : ''}`;
    if (taskList.hasMore) {
      const archive = document.createElement('a');
      archive.href = '#tasks';
      archive.textContent = '查找更早的任务';
      $('login-task-total').append(' · ', archive);
    }
    $('login-task-filter').value = taskList.filter;
    $('login-history-summary').textContent = `${taskList.hasMore ? '最近' : '共'} ${state.jobs.length} 条记录`;
    const focused = document.activeElement?.dataset.loginJob;
    $('login-jobs').innerHTML = jobs.length ? jobs.map(job => {
      const id = idOf(job);
      const status = jobLabel(job);
      return `<button type="button" class="login-job${state.selected === id ? ' selected' : ''}" data-login-job="${escapeHTML(id)}" data-active="${activeStates.has(job.status)}" aria-pressed="${state.selected === id}">
        <span class="login-job-top"><span class="login-job-icon">${accountIcon(job.action === 'reset_totp' ? 'reset' : job.action === 'logout_all' ? 'logout' : 'login')}</span><span class="login-job-operation">${escapeHTML(operationLabel(job))}</span><time title="${escapeHTML(date(job.created_at))}">${escapeHTML(compactDate(job.created_at))}</time></span>
        <span class="login-job-identity"><strong>${escapeHTML(job.email || (job.method === 'browser' ? '浏览器授权' : '账号登录'))}</strong></span>
        <span class="login-job-footer"><span class="tag ${taskTone(job)}">${escapeHTML(status)}</span>${activeStates.has(job.status) && job.phase ? `<small>${escapeHTML(phaseLabel(job.phase))}</small>` : job.automatic ? '<small>自动触发</small>' : ''}</span>
      </button>`;
    }).join('') : `<div class="login-jobs-empty empty-state">${accountIcon('task')}<h3>${state.jobs.length ? '没有匹配的记录' : '暂无历史记录'}</h3><p>${state.jobs.length ? '调整关键词或筛选条件。' : '登录后，在这里查看进度与结果。'}</p></div>`;
    if (focused) [...$('login-jobs').querySelectorAll('[data-login-job]')].find(button => button.dataset.loginJob === focused)?.focus({ preventScroll: true });
    $('login-export').disabled = !state.job || taskLogs.loading;
    revealSelectedJob();
  }
  function revealSelectedJob() {
    if (!state.revealJob || state.view !== 'tasks') return;
    const list = $('login-jobs');
    const selected = list.querySelector('.login-job.selected');
    if (!selected || selected.dataset.loginJob !== state.selected || !list.clientHeight) return;
    const bounds = list.getBoundingClientRect();
    const row = selected.getBoundingClientRect();
    const top = bounds.top + list.clientTop;
    const bottom = top + list.clientHeight;
    if (getComputedStyle(list).display === 'flex') {
      if (row.left < bounds.left) list.scrollLeft += row.left - bounds.left;
      else if (row.right > bounds.right) list.scrollLeft += row.right - bounds.right;
    } else if (row.top < top || row.height > list.clientHeight) list.scrollTop += row.top - top;
    else if (row.bottom > bottom) list.scrollTop += row.bottom - bottom;
    state.revealJob = false;
  }
  function renderDetail(force = false) {
    const job = state.job;
    updateHistoryDelete();
    if (!job) return;
    const candidate = state.candidate;
    const id = idOf(job), url = safeAuthorizationURL(job.authorization_url);
    const signature = JSON.stringify([idOf(job), job.revision, job.email, job.status, job.phase, job.error_code, job.error_stage, job.error_reason, job.runtime_code, job.vault_error, job.auto_commit, job.enable_credential, job.credential_enabled, job.action, job.security_status, job.totp_reset, job.devices_logged_out, job.reauthorize, candidate, url]);
    if (!force && state.detailSignature === signature) return;
    state.detailSignature = signature;
    const awaiting = job.status === 'awaiting_commit';
    const restrictions = Array.isArray(candidate?.restrictions) ? candidate.restrictions : [];
    const tone = taskTone(job);
    const heading = `<header class="login-detail-header" data-active="${activeStates.has(job.status)}"><div class="history-result-line"><span class="login-detail-eyebrow">${accountIcon(job.action === 'reset_totp' ? 'reset' : job.action === 'logout_all' ? 'logout' : 'login')}${escapeHTML(operationLabel(job))}${job.automatic ? ' · 自动触发' : ''}</span><span class="tag ${tone}" role="status">${escapeHTML(jobLabel(job))}</span></div><h3 class="login-detail-identity">${escapeHTML(job.email || '等待身份核验')}</h3><div class="login-detail-meta"><span>${job.method === 'browser' ? '浏览器授权' : '密码与 2FA'}</span><time>${escapeHTML(date(job.created_at))}</time><span data-task-span></span></div></header>`;
    let body = '';
    if (job.error_code) body += `<div class="login-diagnostic"><p class="field-error">${escapeHTML(jobDiagnostic(job) || (job.automatic ? automaticError(job.error_code) : messageFor(job.error_code)))}</p><p class="field-note">${escapeHTML(diagnosticAdvice(job))}</p>${job.error_stage ? `<p class="field-note">停止步骤：${escapeHTML(diagnosticStage(job.error_stage))}</p>` : ''}</div>`;
    if (isSecurityJob(job)) body += securityProgress(job);
    if (securityResult(job) && !['committed', 'succeeded'].includes(job.status)) body += `<p class="account-security-result">${escapeHTML(securityResult(job))}。${job.reauthorize ? '后续授权结果请结合当前任务状态核对。' : '本次未选择重新授权 CPA。'}</p>`;
    if (job.status === 'security_uncertain' && !job.error_code) body += '<div class="notice error">安全操作结果尚未确认，请在账号资料中核对保留的信息，勿重复重置或退出。</div>';
    if (job.vault_error) body += '<p class="field-error">授权提交已完成，但登录资料未保存。请核对凭证状态后单独保存资料，无需重复登录。</p>';
    if (job.status === 'waiting_browser' && job.method === 'browser') body += `<div class="login-browser-action">${url ? `<a class="login-auth-link" href="${escapeHTML(url)}" target="_blank" rel="noopener noreferrer">打开 OpenAI 官方授权页面<svg class="nav-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M14 4h6v6M20 4 10 14M10 4H4v16h16v-6"/></svg></a>` : '<p class="field-note">授权链接暂不可用，请刷新此任务。</p>'}<p class="field-note">完成官方登录后，复制地址栏中的完整回调地址。即使回调页面无法打开，也可在这里提交。</p><label for="login-callback">回调地址<input id="login-callback" data-job-id="${escapeHTML(id)}" type="text" autocomplete="off" maxlength="8192" placeholder="http://localhost:1455/auth/callback?…"></label><button type="button" class="subtle small" data-login-action="callback">提交回调并核验</button></div>`;
    if (awaiting && candidate) body += `<div class="login-candidate"><h4>核对待上传凭证</h4><dl class="evidence-facts"><div><dt>账号</dt><dd>${escapeHTML(candidate.email || '未提供')}</dd></div><div><dt>账号／工作区</dt><dd>${escapeHTML(candidate.account_id || '未提供')}</dd></div><div><dt>授权套餐</dt><dd>${escapeHTML(planLabel(candidate.plan_type))}</dd></div><div><dt>用户 ID</dt><dd>${escapeHTML(candidate.user_id || '未提供')}</dd></div><div><dt>提交动作</dt><dd>${job.enable_credential ? '保存并启用 CPA 凭证' : candidate.intent === 'reauthorize' || job.intent === 'reauthorize' ? '更新已有凭证的授权' : '创建默认人工禁用的新凭证'}</dd></div><div><dt>目标凭证</dt><dd>${escapeHTML(candidate.target_auth_id || '导入时创建')}</dd></div><div><dt>授权有效至</dt><dd>${escapeHTML(date(job.expires_at))}</dd></div></dl>${restrictions.length ? `<ul class="restriction-list">${restrictions.map(value => `<li>${escapeHTML(reasonLabel(value))}</li>`).join('')}</ul>` : ''}<div class="button-row login-candidate-actions"><button type="button" class="primary" data-login-action="commit" ${restrictions.includes('cpa_plan_excluded') ? 'data-plan-blocked' : ''}>确认上传 CPA</button><button type="button" class="subtle" data-login-action="discard">放弃授权</button></div></div>`;
    else if (awaiting) body += '<p class="field-note">正在读取待保存的账号信息…</p>';
    if (job.status === 'committed') body += '<p class="login-task-result-note">授权已保存到 CPA，相关检测规则保持停止。</p>';
    if (['saved_not_adopted', 'commit_unknown'].includes(job.status)) body += '<div class="notice error">保存结果尚未确认。请刷新任务并核对 CPA 凭证，勿重新登录或重复导入。</div>';
    if (job.status === 'interaction_required' && !job.error_code) body += `<p class="field-note">${escapeHTML(jobDiagnostic(job))}</p>`;
    if (job.status === 'committing') body += `<p class="field-note">${job.enable_credential ? '正在保存并启用 CPA 凭证。' : '正在保存 CPA 凭证。'}此阶段不能取消。</p>`;
    if (activeStates.has(job.status) && job.phase) body += `<div class="login-current-phase field-note" role="status"><span class="login-phase-indicator" aria-hidden="true"></span><span><small>当前步骤</small><strong>${escapeHTML(phaseLabel(job.phase))}</strong></span></div>`;
    if (cancellableStates.has(job.status)) body += '<button type="button" class="subtle small" data-login-action="cancel">取消登录任务</button>';
    // Reuse only the unsent input for the same waiting job. Authorization
    // navigation always comes from the latest successful detail response.
    const priorInput = $('login-callback');
    const keepInput = priorInput?.dataset.jobId === id && job.method === 'browser' && job.status === 'waiting_browser';
    const wasFocused = keepInput && document.activeElement === priorInput;
    const logPanel = $('login-job-detail').querySelector('.login-task-logs');
    if (logPanel) {
      $('login-job-detail').querySelector('.login-detail-header').outerHTML = heading;
      $('login-job-detail').querySelector('.login-detail-body').innerHTML = body;
    } else {
      $('login-job-detail').innerHTML = `${heading}<div class="login-detail-body">${body}</div>`;
      mountTaskLogs();
    }
    if (keepInput) {
      $('login-callback').replaceWith(priorInput);
      if (wasFocused) priorInput.focus({ preventScroll: true });
    }
    renderTaskLogs();
    $('login-job-detail').querySelectorAll('[data-login-action]').forEach(button => { button.disabled = taskActionBlocked() || button.hasAttribute('data-plan-blocked'); });
  }
  function clearSelectedDetail() {
    jobSummaryStale = false;
    state.job = null; state.candidate = null; state.detailSignature = ''; state.detailRead++;
    taskLogs.signature = '';
    const message = !state.selected ? '请选择一条记录。' : missingLinkedJob === state.selected ? '这条历史记录已删除或不存在。可从列表选择其他任务。' : '正在读取任务…';
    $('login-job-detail').innerHTML = `<p class="empty-line" role="status">${message}</p>`;
    updateHistoryDelete();
  }
  function selectJob(id) {
    linkedJob = missingLinkedJob = '';
    state.selected = id; state.revealJob = true;
    taskLogs.read++; taskLogs.query = ''; taskLogs.filter = 'all'; taskLogs.follow = false; taskLogs.error = ''; taskLogs.updated = ''; taskLogs.loading = false; taskLogs.cycle = null;
    clearSelectedDetail();
  }
  function openHistoryDelete() {
    if ($('login-history-delete-open').disabled) return;
    const job = state.job;
    historyDeleteTarget = { id: idOf(job), revision: job.revision };
    $('login-history-delete-summary').textContent = [job.email, operationLabel(job), compactDate(job.created_at)].filter(Boolean).join(' · ');
    $('login-history-delete-error').hidden = true;
    $('login-history-delete-error').textContent = '';
    $('login-history-delete-yes').disabled = false;
    $('login-history-delete-yes').textContent = '确认删除';
    $('login-history-delete-no').disabled = false;
    $('login-history-delete').showModal();
  }
  function closeHistoryDelete(restoreFocus = false) {
    historyDeleteTarget = null;
    if ($('login-history-delete').open) $('login-history-delete').close();
    if (restoreFocus && state.view === 'tasks') {
      const button = $('login-history-delete-open');
      (button.disabled ? $('login-task-search') : button).focus({ preventScroll: true });
    }
  }
  function removeHistoryJob(id) {
    state.jobs = state.jobs.filter(job => idOf(job) !== id);
    taskLogs.cache.delete(id);
    accountLogs.cache.delete(id);
    accountLogs.jobs = accountLogs.jobs.filter(job => idOf(job) !== id);
    if (state.selected === id) {
      if (linkedJob === id) {
        missingLinkedJob = id;
        clearSelectedDetail();
      } else {
        const next = filterTaskJobs(state.jobs, taskList.filter, taskList.query)[0];
        selectJob(next ? idOf(next) : '');
      }
    }
    renderJobs();
  }
  async function deleteHistoryJob() {
    const target = historyDeleteTarget;
    if (!target || state.busy.has('history-delete')) return;
    const epoch = state.epoch;
    const confirm = $('login-history-delete-yes');
    const cancel = $('login-history-delete-no');
    const errorLine = $('login-history-delete-error');
    state.busy.add('history-delete');
    confirm.disabled = cancel.disabled = true;
    confirm.textContent = '删除中…';
    errorLine.hidden = true;
    feedback();
    updateHistoryDelete();
    try {
      await write('/jobs', { job_id: target.id, revision: target.revision }, 'DELETE');
      if (!current(epoch)) return;
      state.jobsRead++;
      state.accountRead++;
      removeHistoryJob(target.id);
      closeHistoryDelete();
      $('login-task-search').focus({ preventScroll: true });
      await reload();
      if (current(epoch) && state.view === 'tasks') feedback('已删除记录');
    } catch (error) {
      if (!current(epoch)) return;
      let missing = error.status === 404 && error.code === 'not_found';
      if (!missing && (error.outcomeUnknown || error instanceof TypeError)) {
        try { await get(`/detail?id=${encodeURIComponent(target.id)}`); }
        catch (readError) { missing = readError.status === 404 && readError.code === 'not_found'; }
        if (!current(epoch)) return;
      }
      if (missing) {
        state.jobsRead++;
        state.accountRead++;
        removeHistoryJob(target.id);
        closeHistoryDelete(true);
        await reload();
        if (!current(epoch)) return;
        feedback('记录已移除，历史列表已更新。');
        return;
      }
      errorLine.textContent = error.outcomeUnknown || error instanceof TypeError ? '删除结果未确认，请关闭窗口后刷新历史记录。'
        : error.status === 409 ? '记录状态已变化，请关闭窗口并刷新后重试。'
        : messageFor(error.code);
      errorLine.hidden = false;
    } finally {
      state.busy.delete('history-delete');
      if (current(epoch)) {
        cancel.disabled = false;
        confirm.textContent = '确认删除';
        updateHistoryDelete();
        if ($('login-history-delete').open) cancel.focus();
      }
    }
  }
  function mountTaskLogs() {
    $('login-job-detail').insertAdjacentHTML('beforeend', `<section class="login-task-logs" aria-label="任务执行日志">
      <div class="login-task-log-heading"><div><strong>执行日志</strong><span data-task-log-count></span></div><div class="button-row"><button type="button" class="account-log-text-tool" data-task-log-action="copy">${accountIcon('copy')}复制诊断</button><button type="button" class="account-log-text-tool" data-task-log-action="export">${accountIcon('download')}导出 JSON</button></div></div>
      <div class="login-task-log-toolbar"><div class="account-log-filters" aria-label="执行日志筛选"><button type="button" data-task-log-action="all" aria-pressed="true">全部</button><button type="button" data-task-log-action="errors" aria-pressed="false">异常 <span data-task-log-errors>0</span></button></div><label class="account-log-search">${accountIcon('search')}<input type="search" data-task-log-search aria-label="搜索任务日志" placeholder="搜索阶段、请求或错误码" autocomplete="off"></label><span data-task-log-matches></span></div>
      <div class="account-log-read-error" data-task-log-error role="status" hidden></div><p class="account-log-retention" data-task-log-retention hidden></p>
      <div class="account-log-column-head"><span>时间 / 间隔</span><span>级别</span><span>执行阶段与结果</span></div>
      <div class="login-task-log-viewport" tabindex="0" role="region" aria-label="任务日志事件"></div>
      <div class="account-log-footer"><span data-task-log-update role="status"></span><button type="button" data-task-log-action="follow" aria-pressed="false">跟随最新</button></div>
      <details class="login-task-diagnostics"><summary>任务诊断信息</summary><dl class="login-diagnostic-facts" data-task-diagnostic-facts></dl><p class="field-note">报告包含全部已读取事件，不受筛选影响；不含密码、2FA 密钥或令牌。</p></details>
    </section>`);
    $('login-job-detail').querySelector('[data-task-log-search]').value = taskLogs.query;
    $('login-job-detail').querySelector('.login-task-log-viewport').addEventListener('scroll', event => {
      const viewport = event.currentTarget;
      if (taskLogs.follow && viewport.scrollHeight - viewport.clientHeight - viewport.scrollTop > 30) {
        taskLogs.follow = false;
        $('login-job-detail').querySelector('[data-task-log-action="follow"]')?.setAttribute('aria-pressed', 'false');
      }
    });
  }
  function renderTaskLogs() {
    const panel = $('login-job-detail').querySelector('.login-task-logs');
    const job = state.job;
    if (!panel || !job) return;
    const saved = taskLogs.cache.get(idOf(job));
    const all = saved?.entries || [];
    const entries = filterLogEntries(all, job, taskLogs.filter, taskLogs.query);
    panel.querySelector('[data-task-log-count]').textContent = `${all.length} 条事件`;
    panel.querySelector('[data-task-log-errors]').textContent = all.filter(logEntryIsIssue).length;
    panel.querySelector('[data-task-log-matches]').textContent = taskLogs.query || taskLogs.filter === 'errors' ? `${entries.length} / ${all.length}` : '';
    for (const action of ['all', 'errors', 'follow']) panel.querySelector(`[data-task-log-action="${action}"]`).setAttribute('aria-pressed', String(action === 'follow' ? taskLogs.follow : taskLogs.filter === action));
    for (const action of ['copy', 'export']) panel.querySelector(`[data-task-log-action="${action}"]`).disabled = taskLogs.loading;
    $('login-export').disabled = taskLogs.loading;
    const error = panel.querySelector('[data-task-log-error]'); error.hidden = !taskLogs.error; error.textContent = taskLogs.error;
    const retention = panel.querySelector('[data-task-log-retention]'); retention.textContent = logRetention(saved); retention.hidden = !retention.textContent;
    const duration = $('login-job-detail').querySelector('[data-task-span]'); duration.textContent = logTiming(all) ? `记录跨度 ${logTiming(all)}` : '';
    panel.querySelector('[data-task-log-update]').textContent = taskLogs.loading ? '正在读取日志…' : taskLogs.updated ? `更新于 ${logTime(taskLogs.updated)} · 展开事件查看详细字段` : '展开事件查看详细字段';
    const facts = [['任务编号', idOf(job)], ['任务版本', job.revision], ['错误代码', job.error_code], ['运行时原因', job.runtime_code], ['HTTP 状态', job.http_status], ['停止阶段', job.error_stage], ['原因代码', job.error_reason], ['日志范围', all.length ? `#${all[0].id} – #${all.at(-1).id}` : '尚无事件']].filter(([,value]) => value !== undefined && value !== '');
    panel.querySelector('[data-task-diagnostic-facts]').innerHTML = facts.map(([label,value]) => `<div><dt>${label}</dt><dd><code>${escapeHTML(String(value))}</code></dd></div>`).join('');
    const signature = JSON.stringify([idOf(job), entries, taskLogs.query, taskLogs.filter, taskLogs.loading && !all.length, saved?.legacy]);
    if (signature === taskLogs.signature) return;
    taskLogs.signature = signature;
    const viewport = panel.querySelector('.login-task-log-viewport');
    const top = viewport.scrollTop;
    const opened = new Set([...viewport.querySelectorAll('details[open]')].map(item => item.dataset.logKey));
    const focused = document.activeElement?.closest('details')?.dataset.logKey;
    viewport.innerHTML = renderLogEntries(entries, all, job, opened) || `<p class="account-log-empty">${taskLogs.loading ? '正在读取日志…' : taskLogs.query ? '没有匹配的事件，请调整关键词。' : taskLogs.filter === 'errors' ? '本次任务暂无异常事件' : saved?.legacy ? '历史任务未记录完整事件，请结合任务结果核对。' : '此任务暂无事件记录'}</p>`;
    if (focused) [...viewport.querySelectorAll('details')].find(item => item.dataset.logKey === focused)?.querySelector('summary').focus({ preventScroll: true });
    viewport.scrollTop = taskLogs.follow ? viewport.scrollHeight : top;
  }
  async function readLogSnapshot(job, valid, readPage = get) {
    const entries = new Map();
    let cursor = 0, data;
    for (let page = 0; page < 20; page++) {
      data = await readPage(`/logs?id=${encodeURIComponent(idOf(job))}${cursor ? `&cursor=${cursor}` : ''}`);
      if (!valid()) return null;
      if (data.job_id !== idOf(job) || !Array.isArray(data.entries)) throw new Error('invalid_log_response');
      for (const raw of data.entries) {
        const entry = projectLogEntry(raw);
        if (!Number.isSafeInteger(entry.id) || entry.id < 1) throw new Error('invalid_log_event');
        entries.set(entry.id, entry);
      }
      if (!data.has_more) {
        const ordered = [...entries.values()].sort((a,b) => a.id - b.id).slice(-200);
        return { entries: ordered, legacy: !!data.legacy, truncated: !!data.truncated || (ordered[0]?.id || 0) > 1, first_id: Number(data.first_id || ordered[0]?.id || 0), last_id: Number(data.last_id || ordered.at(-1)?.id || 0), retained_count: Number(data.retained_count ?? ordered.length), revision: job.revision };
      }
      if (!Number.isSafeInteger(data.next_cursor) || data.next_cursor <= cursor) throw new Error('invalid_log_cursor');
      cursor = data.next_cursor;
    }
    throw new Error('log_read_incomplete');
  }
  function loadTaskLogs(force = false, readPage = get) {
    if (state.view !== 'tasks' || !state.job || !current(state.epoch)) return Promise.resolve();
    const job = state.job, id = idOf(job), epoch = state.epoch, read = taskLogs.read;
    if (taskLogs.cycle?.id === id && taskLogs.cycle.epoch === epoch && taskLogs.cycle.read === read) return taskLogs.cycle.promise;
    if (!force && !taskLogs.error && taskLogs.cache.get(id)?.revision === job.revision && !activeStates.has(job.status)) { renderTaskLogs(); return Promise.resolve(); }
    const cycle = { id, epoch, read };
    const valid = () => current(epoch) && state.selected === id && taskLogs.read === read;
    taskLogs.cycle = cycle; taskLogs.loading = true; taskLogs.error = ''; renderTaskLogs();
    cycle.promise = (async () => {
      try {
        const saved = await readLogSnapshot(job, valid, readPage);
        if (!valid() || !saved) return;
        taskLogs.cache.set(id, saved); taskLogs.updated = new Date().toISOString();
      } catch (error) {
        if (valid() && !isDiscarded(error)) taskLogs.error = '日志未完整读取，已保留此前内容。点击“刷新任务”重试；导出报告会标记读取不完整。';
      } finally {
        if (taskLogs.cycle === cycle) taskLogs.cycle = null;
        if (valid()) { taskLogs.loading = false; renderTaskLogs(); }
      }
    })();
    return cycle.promise;
  }
  async function exportTaskLog(action = 'export') {
    if (!state.job || taskLogs.loading) return;
    const id = state.selected, epoch = state.epoch;
    // An export explicitly requested by the user can finish after a tab switch.
    await loadTaskLogs(true, request);
    if (!current(epoch) || state.selected !== id || !state.job) return;
    const report = buildLogReport([state.job], taskLogs.cache, {
      ui_version: JSON.parse($('build-info').textContent).ui_version,
      runtime_version: state.capabilities?.runtime?.runtime_version || 'unknown',
      scope: 'current', read_incomplete: jobSummaryStale || !!taskLogs.error || !taskLogs.cache.has(id),
    });
    try {
      if (action === 'copy') await navigator.clipboard.writeText(logReportText(report));
      else downloadLogReport(report);
      if (current(epoch) && state.selected === id) $('login-job-detail').querySelector('[data-task-log-update]').textContent = action === 'copy' ? '已复制诊断与全部已读取事件' : '已导出当前任务与全部已读取事件';
    } catch {
      if (current(epoch) && state.selected === id) { taskLogs.error = action === 'copy' ? '复制失败，请使用“导出 JSON”。' : '导出失败，请重试。'; renderTaskLogs(); }
    }
  }
  async function loadSelected() {
    if (state.view !== 'tasks' || !state.selected || missingLinkedJob === state.selected) return;
    const epoch = state.epoch;
    const sequence = ++state.detailRead;
    const selected = state.selected;
    let summaryRead = false;
    try {
      const result = await get(`/detail?id=${encodeURIComponent(selected)}`);
      if (!current(epoch) || state.selected !== selected || sequence !== state.detailRead) return;
      const job = result.job || result;
      if (idOf(job) !== selected || typeof job.status !== 'string') throw new Error('invalid_job_response');
      state.job = job;
      if (linkedJob === selected) renderJobs();
      summaryRead = true;
      jobSummaryStale = false;
      if (job.status === 'awaiting_commit') {
        // Withdraw any previous browser navigation immediately, even when
        // the optional candidate read is slow or unavailable.
        if (state.candidate?.id !== job.candidate_id || state.candidate?.revision !== job.revision) state.candidate = null;
        renderDetail();
        const candidate = await get(`/candidate?id=${encodeURIComponent(job.candidate_id || selected)}`);
        if (!current(epoch) || state.selected !== selected || sequence !== state.detailRead) return;
        state.candidate = candidate.candidate || candidate;
      } else state.candidate = null;
      setReadError('任务详情', null);
      renderDetail();
      void loadTaskLogs();
    } catch (error) {
      if (!current(epoch) || state.selected !== selected || sequence !== state.detailRead || isDiscarded(error)) return;
      if (!summaryRead) jobSummaryStale = true;
      if (error.status === 404 && error.code === 'not_found' && state.jobsAvailable) {
        removeHistoryJob(selected);
        setReadError('任务详情', null);
        if (state.selected) await loadSelected();
        return;
      }
      setReadError('任务详情', error);
      throw error;
    }
  }
  async function refreshBootstrap() {
    const epoch = state.epoch, generation = displayGeneration;
    const valid = () => current(epoch) && displayGeneration === generation && visible();
    async function resource(path, label, apply) {
      try {
        const data = await snapshotRead(path);
        if (!valid()) return false;
        apply(data);
        setReadError(label, null);
        return true;
      } catch (error) {
        if (valid() && !isDiscarded(error)) setReadError(label, error);
        return false;
      }
    }
    const result = await Promise.all([
      resource('/capabilities', '登录能力', data => {
        if (typeof data?.available !== 'boolean' || !data.methods) throw Error('invalid_capabilities');
        state.capabilities = data;
      }),
      resource('/vault/status', '账号存储', data => {
        if (typeof data?.available !== 'boolean') throw Error('invalid_storage');
        state.vault = data;
      }),
    ]);
    if (valid()) state.bootstrapReady = result.every(Boolean);
  }
  async function refreshSnapshot(initialAccounts) {
    displayReadDeferred = false;
    const epoch = state.epoch;
    const sequence = ++state.jobsRead;
    const detailReadAtStart = state.detailRead;
    const previous = new Map(state.jobs.map(job => [idOf(job), job.status]));
    refreshPicker(true);
    state.readErrors.delete('网络连接'); state.readErrors.delete('登录状态');
    const valid = () => current(epoch) && sequence === state.jobsRead && canReadDisplay();
    const reads = [batches.reconcile(readBatch, showBatch, batchReadError, valid),
      accountCommands.reconcile(readAccountCommand, showAccountCommand, accountCommandError, valid), loadAccounts(initialAccounts), (async () => {
      let selectedFirstJob = false;
      try {
        const result = await snapshotRead('/jobs?limit=200');
        if (!current(epoch) || sequence !== state.jobsRead) return;
        if (!Array.isArray(result.items) || result.items.some(job => !idOf(job) || typeof job.status !== 'string')) throw new Error('invalid_jobs');
        state.jobs = result.items; taskList.hasMore = !!result.has_more; state.jobsAvailable = true; setReadError('任务列表', null);
        if (!state.selected) {
          const next = filterTaskJobs(state.jobs, taskList.filter, taskList.query)[0];
          if (next) {
            selectJob(idOf(next));
            selectedFirstJob = true;
          }
        }
        renderJobs();
      } catch (error) {
        if (!current(epoch) || sequence !== state.jobsRead || isDiscarded(error)) return;
        state.jobsAvailable = false; setReadError('任务列表', error);
      }
      if (state.view === 'tasks') {
        // Opening history during this poll starts a detail read. Refresh again if the list is newer.
        const latest = state.jobs.find(job => idOf(job) === state.selected);
        if (selectedFirstJob || state.detailRead === detailReadAtStart || latest?.revision > state.job?.revision) await loadSelected();
      }
    })()];
    if (!state.bootstrapReady) reads.push(refreshBootstrap());
    await Promise.allSettled(reads);
    if (!current(epoch) || sequence !== state.jobsRead) return;
    void loadAccountLogs();
    if (!current(epoch) || sequence !== state.jobsRead) return;
    renderAccounts();
    const completed = state.jobs.filter(job => job.auto_commit && job.status === 'committed' && previous.has(idOf(job)) && previous.get(idOf(job)) !== 'committed');
    const securityCompleted = state.jobs.filter(job => isSecurityJob(job) && job.status === 'succeeded' && previous.has(idOf(job)) && previous.get(idOf(job)) !== 'succeeded');
    if (securityCompleted.length) feedback(`${securityCompleted.length === 1 ? securityCompleted[0].email || '账号' : `${securityCompleted.length} 个账号`}安全操作完成。${securityCompleted.length === 1 ? securityResult(securityCompleted[0]) : ''}`);
    if (completed.length) {
      const enabled = completed.every(job => job.credential_enabled);
      feedback(`${completed.length === 1 ? completed[0].email || '账号' : `${completed.length} 个账号`}${completed.every(isSecurityJob) ? '安全操作与重新授权完成' : '登录完成'}，${enabled ? '凭证已保存到 CPA 并启用' : '凭证已保存到 CPA'}。`);
      try { await onCommitted?.(); } catch { /* Keep the completed result if other workspaces are unavailable. */ }
      if (!current(epoch) || sequence !== state.jobsRead) return;
    }
    state.readFailures = state.readErrors.size ? Math.min(3, state.readFailures + 1) : 0;
    state.nextReadAt = state.readErrors.size ? 0 : performance.now() + pollDelay();
  }
  function reload(initialAccounts) {
    if (!canReadDisplay()) return Promise.resolve();
    if (refreshCycle?.epoch === state.epoch) { refreshCycle.pending = true; return refreshCycle.promise; }
    const cycle = { epoch: state.epoch, pending: false, promise: null };
    refreshCycle = cycle;
    clearTimeout(state.timer);
    cycle.promise = (async () => {
      try {
        do { cycle.pending = false; await refreshSnapshot(initialAccounts); initialAccounts = undefined; }
        while (cycle.pending && refreshCycle === cycle && current(cycle.epoch) && visible());
      } catch (error) {
        if (refreshCycle === cycle && current(cycle.epoch)) setReadError('登录状态', error);
      } finally {
        if (refreshCycle === cycle) {
          refreshCycle = null;
          if (current(cycle.epoch)) { loading = false; updateControls(); renderReadStatus(); schedule(); }
        }
      }
    })();
    renderReadStatus();
    return cycle.promise;
  }
  function pollDelay() {
    return connected() && batches.records().size ? 2000 : state.readFailures ? Math.min(30000, 3000 * 2 ** (state.readFailures - 1)) : state.jobs.some(job => activeStates.has(job.status)) ? 2000 : 6000;
  }
  function schedule(delay = pollDelay()) {
    clearTimeout(state.timer);
    if (!state.open || !connected() || !visible()) return;
    state.timer = setTimeout(() => { reload(); }, delay);
  }
  function resumeReads(initialAccounts) {
    if (!state.open || !connected() || !visible()) return;
    if (refreshCycle?.epoch === state.epoch) {
      if (displayReadDeferred) refreshCycle.pending = true;
      return refreshCycle.promise;
    }
    if (displayReadDeferred) return reload(initialAccounts);
    const remaining = state.nextReadAt - performance.now();
    if (!initialAccounts && remaining > 0 && state.accountsAvailable && state.jobsAvailable && state.bootstrapReady && !state.readErrors.size) {
      updateControls();
      schedule(remaining);
      return;
    }
    state.bootstrapReady = false;
    state.jobsAvailable = false;
    state.accountsAvailable = false;
    updateControls();
    return reload(initialAccounts);
  }
  async function open({ focus = true, initialAccounts } = {}) {
    if (state.open || !connected()) return;
    state.open = true;
    const epoch = ++state.epoch;
    loading = !state.accountsLoaded;
    if (loading) renderAccounts();
    clearTimeout(state.timer);
    if (focus) $('login-title').focus({ preventScroll: true });
    feedback();
    try { await resumeReads(initialAccounts); }
    finally { if (current(epoch)) { loading = false; updateControls(); renderReadStatus(); } }
  }
  function close({ reset = false, focus = true } = {}) {
    if (!state.open && !reset) return;
    if (state.view !== 'accounts' || state.busy.size || conversion.busy || refreshCycle?.epoch === state.epoch) state.nextReadAt = 0;
    state.open = false;
    displayGeneration++;
    refreshCycle = null;
    accountBasis = '';
    snapshotReads.clear();
    cancelAnimationFrame(positioningMenu); positioningMenu = 0;
    loading = false;
    state.epoch++;
    clearTimeout(state.timer);
    clearSecrets();
    state.accountStarting = '';
    resetAccountLogs();
    taskLogs.read++; taskLogs.cache.clear(); taskLogs.cycle = null; taskLogs.loading = false; taskLogs.signature = ''; taskLogs.error = '';
    state.candidate = null;
    state.job = null;
    state.detailSignature = '';
    state.jobSignature = ''; state.revealJob = false;
    closeAccountEditors();
    closeAccountSurface(false, true);
    if (reset || !missingLinkedJob) $('login-job-detail').innerHTML = '<p class="empty-line">选择任务，查看进度和结果。</p>';
    if (reset) {
      displayReadDeferred = false;
      fullListInFlight = null;
      $('account-batch-note').textContent = ''; $('account-batch-note').hidden = true;
      $('account-command-note').textContent = ''; $('account-command-note').hidden = true;
      requestedCancellations.clear();
      snapshotReads.clear();
      snapshotReads = new Map();
      state.capabilities = null; state.jobs = []; state.selected = ''; state.vault = null;
      linkedJob = missingLinkedJob = '';
      taskList.hasMore = false;
      state.accountIndex = new AccountList(); state.accountsLoaded = false; state.readErrors.clear(); state.nextReadAt = 0; state.readFailures = 0; state.bootstrapReady = false; state.jobsAvailable = false; state.accountSettings = null; state.accountsAvailable = false; paintedRows.clear(); state.settingsDirty = false; state.settingsDraftRevision = null; taskList.query = ''; taskList.filter = 'all'; $('login-task-search').value = ''; state.accountQuery = ''; state.accountFilter = 'all'; state.accountPage = 0; $('account-search').value = '';
      $('account-list').replaceChildren(); $('account-settings-form').reset(); $('account-settings-note').textContent = ''; renderAccountSettings(); renderAccounts();
      renderJobs(); feedback(); renderReadStatus();
    }
    if (focus) document.querySelector('[data-page="login"]').focus({ preventScroll: true });
  }
  async function action(name, button) {
    if (taskActionBlocked() || !state.job) return;
    const epoch = state.epoch;
    const job = state.job;
    let body = { job_id: idOf(job), revision: job.revision };
    if (name === 'callback') {
      const callback = $('login-callback')?.value.trim();
      if (!callback) { feedback('请粘贴完整回调地址。', true); return; }
      body = { job_id: idOf(job), callback_url: callback };
      $('login-callback').value = '';
    }
    if (name === 'commit') {
      if (!state.candidate) return;
      body = { job_id: idOf(job), candidate_id: state.candidate.id, revision: state.candidate.revision };
    }
    if (!['callback','commit','cancel','discard'].includes(name)) return;
    state.busy.add('action'); button.disabled = true; feedback();
    try {
      const response = write(`/${name}`, body);
      if (body.callback_url) body.callback_url = '';
      await response;
      if (!current(epoch)) return;
      state.detailSignature = '';
      await reload();
      if (name === 'commit') await onCommitted?.();
    } catch (error) { if (current(epoch)) { fail(error); try { await reload(); } catch {} } }
    finally { if (body.callback_url) body.callback_url = ''; state.busy.delete('action'); if (current(epoch)) renderDetail(true); }
  }
  $('account-actions-menu').addEventListener('toggle', event => {
    if (event.newState === 'closed' && !$('account-actions-menu').matches(':popover-open')) closeAccountMenu();
  });
  $('account-actions-menu').addEventListener('keydown', event => {
    const buttons = [...$('account-actions-menu').querySelectorAll('button:not(:disabled)')];
    if (event.key === 'Escape') { event.preventDefault(); closeAccountMenu(true); }
    if (['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key) && buttons.length) {
      event.preventDefault();
      const index = buttons.indexOf(document.activeElement);
      const next = event.key === 'Home' ? 0 : event.key === 'End' ? buttons.length - 1 : (index + (event.key === 'ArrowDown' ? 1 : -1) + buttons.length) % buttons.length;
      buttons[next].focus();
    }
  });
  listen(window, 'resize', scheduleMenuPosition);
  listen(document, 'scroll', event => {
    if (!$('account-actions-menu').contains(event.target)) scheduleMenuPosition();
  }, { capture: true, passive: true });
  $('account-logout-all').addEventListener('click', () => {
    const account = state.accountIndex.get(menuAccountID);
    if (account && !$('account-logout-all').disabled) showAccountSecurity(account, 'logout_all');
  });
  for (const id of ['account-security-close', 'account-security-cancel']) $(id).addEventListener('click', () => {
    if (!state.busy.has('account')) closeAccountSecurity(true);
  });
  $('account-security-dialog').addEventListener('cancel', event => {
    event.preventDefault();
    if (!state.busy.has('account')) closeAccountSecurity(true);
  });
  $('account-security-dialog').addEventListener('close', () => {
    if (!$('account-security-dialog').open) closeAccountSecurity(true);
  });
  $('account-security-form').addEventListener('submit', event => {
    event.preventDefault();
    if (accountBusy() || !securityAccount || !$('account-security-dialog').open || $('account-security-submit').disabled) return;
    const account = securityAccount;
    const body = { id: account.id, revision: account.revision, action: securityAction, logout_all_devices: securityAction === 'reset_totp' && $('account-security-logout').checked, reauthorize: $('account-security-reauthorize').checked, upload_to_cpa: $('account-security-upload').checked };
    securityFeedback();
    accountAction(async epoch => {
      let result;
      try { result = await submitAccountJob('/accounts/security', body, epoch); }
      catch (error) {
        if (current(epoch) && (error instanceof TypeError || error.outcomeUnknown || ['management_network_error', 'network_error', 'idempotency_unknown', 'security_pending'].includes(error.code))) {
          securitySubmissionUncertain = true;
          securityFeedback('提交结果尚未确认。请关闭窗口并查看账号任务，勿再次提交。');
        }
        throw error;
      }
      if (!current(epoch)) return;
      const job = result.job || result;
      state.jobs = [job, ...state.jobs.filter(item => idOf(item) !== idOf(job))];
      const saved = state.accountIndex.get(account.id);
      if (saved) applyAccountJob(saved, job);
      closeAccountSecurity(true);
      renderAccounts();
      feedback(`已开始${operationLabel(job)}，进度与结果会在账号行更新。`);
      await reload();
    });
  });
  $('account-security-complete').addEventListener('click', () => {
    const account = state.accountEditing;
    if (!account || accountBusy() || !securityRecoveryCompletable || !securityRecoveryJob) return;
    const body = { id: account.id, revision: account.revision, job_id: securityRecoveryJob };
    accountAction(async epoch => {
      await write('/accounts/security/complete', body);
      if (!current(epoch)) return;
      closeAccountEditor(true); await reload();
      if (current(epoch)) feedback('新 2FA 已完成本地保存。本次未执行退出设备、重新授权或上传 CPA。');
    });
  });
  $('account-history-open').addEventListener('click', () => setView('tasks'));
  $('account-settings-open').addEventListener('click', () => setView('settings'));
  document.querySelectorAll('[data-account-surface-close]').forEach(button => button.addEventListener('click', () => closeAccountSurface(true)));
  for (const [view, id] of [['tasks','login-history-dialog'], ['settings','login-settings-dialog']]) {
    $(id).addEventListener('keydown', event => {
      if (event.key !== 'Escape' || event.isComposing) return;
      event.preventDefault(); event.stopPropagation(); closeAccountSurface(true);
    }, true);
    $(id).addEventListener('cancel', event => { event.preventDefault(); closeAccountSurface(true); });
    $(id).addEventListener('close', () => { if (!$(id).open && state.view === view) closeAccountSurface(false, true); });
  }
  function syncVisibility() {
    if (visible()) {
      const read = resumeReads();
      refreshPicker();
      return read;
    }
    if (state.open && connected()) {
      displayGeneration++;
      if (state.accountDetailLoading) {
        // Discard late private detail and require the original explicit retry.
        state.accountDetailRead++;
        state.accountDetailLoading = false;
        state.accountDetailFailed = true;
        $('account-editor-note').textContent = '';
        editorFeedback('资料读取已中断。请点击重试重新读取。');
        $('account-editor-retry').hidden = false;
        updateAccountControls();
      }
      if (displayRequests || refreshCycle) {
        displayReadDeferred = true;
        invalidateSnapshot();
        state.detailRead++;
        state.storageRead++;
        refreshCycle = null;
        state.accountsAvailable = state.jobsAvailable = false;
      }
    }
    clearTimeout(pickerTimer);
    if (picker) {
      pickerRequest = null;
      picker.fail();
    }
    clearTimeout(state.timer);
    if (state.open && connected() && navigator.onLine === false) setReadError('网络连接', new Error('offline'));
  }
  for (const id of ['account-security-logout', 'account-security-reauthorize', 'account-security-upload']) $(id).addEventListener('change', () => {
    if (!securityAction) return;
    renderSecurityPlan();
    saveWorkflowPreference(securityAction, {
      logout: securityAction === 'reset_totp' && $('account-security-logout').checked,
      reauthorize: $('account-security-reauthorize').checked,
      upload: $('account-security-upload').checked,
    });
  });
  $('account-copy-material').addEventListener('click', async () => {
    if ($('account-copy-material').disabled) return;
    const id = state.accountEditing?.id, epoch = state.epoch;
    try {
      await navigator.clipboard.writeText(`${$('account-email').value}----${$('account-password').value}----${$('account-totp').value}`);
      if (current(epoch) && state.accountEditing?.id === id) $('account-copy-feedback').textContent = '已复制邮箱、密码与 2FA，请妥善保管。';
    } catch { if (current(epoch) && state.accountEditing?.id === id) $('account-copy-feedback').textContent = '无法访问剪贴板，请手动复制。'; }
  });
  $('account-import-open').addEventListener('click', showAccountImport);
  for (const id of ['account-import-close', 'account-import-cancel']) $(id).addEventListener('click', () => {
    if (!state.busy.has('account')) closeAccountImport(true);
  });
  $('account-import-dialog').addEventListener('cancel', event => {
    event.preventDefault();
    if (!state.busy.has('account')) closeAccountImport(true);
  });
  $('account-import-dialog').addEventListener('close', () => {
    if (!$('account-import-dialog').open) closeAccountImport(true);
  });
  $('account-import-text').addEventListener('input', () => { importFeedback(); updateImportCount(); });
  for (const id of ['account-editor-close', 'account-editor-cancel']) $(id).addEventListener('click', () => {
    if (!state.busy.has('account')) closeAccountEditor(true);
  });
  $('account-editor-dialog').addEventListener('cancel', event => {
    event.preventDefault();
    if (!state.busy.has('account')) closeAccountEditor(true);
  });
  $('account-editor-dialog').addEventListener('close', () => {
    if (!$('account-editor-dialog').open) closeAccountEditor(true);
  });
  $('account-editor-retry').addEventListener('click', () => {
    const account = state.accountIndex.get(state.accountEditing?.id) || state.accountEditing;
    if (account) showAccountEditor(account);
  });
  // Keep the candidate window and page stable while an IME is composing.
  function bindSearch(field, apply) {
    let composing = false;
    field.addEventListener('compositionstart', () => { composing = true; });
    field.addEventListener('compositionend', () => { composing = false; apply(field.value); });
    field.addEventListener('input', event => { if (!composing && !event.isComposing) apply(field.value); });
  }
  bindSearch($('account-search'), query => {
    if (state.accountQuery === query) return;
    state.accountQuery = query; state.accountPage = 0; renderAccounts();
  });
  $('account-status-filter').addEventListener('change', () => { state.accountFilter = $('account-status-filter').value; state.accountPage = 0; renderAccounts(); });
  $('account-clear-filter').addEventListener('click', () => { state.accountQuery = ''; state.accountFilter = 'all'; state.accountPage = 0; $('account-search').value = ''; renderAccounts(); $('account-search').focus(); });
  $('account-page-prev').addEventListener('click', () => { state.accountPage = Math.max(0, state.accountPage - 1); renderAccounts(); });
  $('account-page-next').addEventListener('click', () => { state.accountPage++; renderAccounts(); });
  $('account-import-form').addEventListener('submit', event => {
    event.preventDefault();
    if (accountBusy() || !$('account-import-dialog').open || $('account-import-submit').disabled) return;
    let entries;
    try { entries = parseAccountImport($('account-import-text').value, state.accounts.map(account => account.email)); }
    catch (error) { importFeedback(error.message); $('account-import-error').focus(); return; }
    importFeedback();
    const opener = importOpener;
    accountAction(async epoch => {
      const proxy = $('account-import-proxy').value.trim();
      const response = write('/accounts/import', { entries, ...(proxy ? { proxy_url: proxy } : {}) });
      $('account-import-text').value = '';
      $('account-import-proxy').value = '';
      updateImportCount();
      entries.forEach(entry => { entry.email = ''; entry.password = ''; entry.totp_secret = ''; });
      await response;
      if (!current(epoch)) return;
      closeAccountEditors();
      await loadAccounts();
      if (current(epoch)) feedback('账号已导入，可在列表中点击“2FA 登录”。');
    }).finally(() => {
      entries.forEach(entry => { entry.email = ''; entry.password = ''; entry.totp_secret = ''; });
      if (state.open && connected() && state.view === 'accounts' && !$('account-import-dialog').open && opener?.isConnected && !opener.disabled) opener.focus({ preventScroll: true });
    });
  });
  $('account-inspect').addEventListener('click', () => accountAction(async epoch => {
    const batch = await submitBatch('inspect', '/accounts/inspect', {});
    if (batch?.status) { if (current(epoch)) await reload(); return; }
    if (!current(epoch)) return;
    await loadAccounts();
    if (current(epoch)) feedback('巡检完成，已更新 CPA 账号状态。');
  }));
  $('account-settings-form').addEventListener('input', event => {
    if (!state.settingsDirty) state.settingsDraftRevision = state.accountSettings?.revision ?? null;
    state.settingsDirty = true;
    if (event.target.id === 'account-inspection-enabled' && !event.target.checked) $('account-auto-enabled').checked = false;
    updateAccountControls();
    $('account-settings-note').textContent = '有未保存更改，关闭后保留草稿';
  });
  $('account-settings-form').addEventListener('submit', event => {
    event.preventDefault();
    if (!$('account-settings-form').reportValidity() || !state.accountSettings) return;
    const body = { revision: state.settingsDraftRevision ?? state.accountSettings.revision, inspection_enabled: $('account-inspection-enabled').checked, auto_relogin_enabled: $('account-auto-enabled').checked, interval_minutes: Number($('account-interval').value), login_proxy_url: $('account-default-proxy').value.trim(), cpa_upload_excluded_plans: [...document.querySelectorAll('[name="cpa-upload-plan"]:checked')].map(input => input.value) };
    accountAction(async epoch => {
      try { await write('/accounts/settings', body, 'PUT'); }
      catch (error) {
        if (!current(epoch)) return;
        if (!['conflict', 'revision_conflict'].includes(error.code)) throw error;
        state.settingsDirty = false; state.settingsDraftRevision = null;
        await loadAccounts();
        if (current(epoch)) $('account-settings-note').textContent = state.accountsAvailable ? '设置已由其他操作更新，已载入最新值，请核对后再修改。' : '设置已由其他操作更新，等待重新读取后再修改。';
        return;
      }
      if (!current(epoch)) return;
      state.settingsDirty = false; state.settingsDraftRevision = null;
      await loadAccounts();
      if (current(epoch)) $('account-settings-note').textContent = '设置已保存，上传前将按最新排除套餐检查。';
    }, false);
  });
  for (const id of ['account-password', 'account-totp']) $(id).addEventListener('input', () => {
    syncEditorCredentials();
    $('account-copy-feedback').textContent = '';
  });
  $('account-editor').addEventListener('submit', event => {
    event.preventDefault();
    syncEditorCredentials();
    if (accountBusy() || state.accountEditing?.security_pending || state.accountDetailLoading || state.accountDetailFailed || !editorCredentials || !$('account-editor-dialog').open || !$('account-editor').reportValidity() || !state.accountEditing) return;
    const account = state.accountEditing;
    const editorEpoch = state.epoch;
    const body = { id: account.id, revision: account.revision, label: $('account-label').value.trim(), auto_relogin: $('account-auto-relogin').checked, proxy_url: $('account-proxy-url').value.trim() };
    if (editorCredentialsChanged()) body.credentials = { email: account.email, password: $('account-password').value, totp_secret: $('account-totp').value.trim() };
    accountAction(async epoch => {
      const response = write('/accounts/entry', body, 'PUT');
      clearSecrets();
      if (body.credentials) Object.keys(body.credentials).forEach(name => { body.credentials[name] = ''; });
      try { await response; } catch (error) {
        if (current(epoch) && state.accountEditing?.id === account.id) {
          state.accountDetailFailed = true;
          $('account-editor-retry').hidden = false;
          $('account-email').value = account.email || '';
          $('account-editor-note').textContent = '保存尚未确认。请先重新读取资料，核对最新状态后再修改；此次保存不会自动重试。';
        }
        throw error;
      }
      if (!current(epoch)) return;
      clearSecrets(); closeAccountEditors(); await loadAccounts();
      if (current(epoch)) feedback('账号设置已保存。');
    }).finally(() => {
      if (body.credentials) Object.keys(body.credentials).forEach(name => { body.credentials[name] = ''; });
      if (current(editorEpoch) && state.view === 'accounts' && !$('account-editor-dialog').open) focusAccount(account.id);
    });
  });
  $('account-delete-open').addEventListener('click', () => showAccountDelete(state.accountEditing, true));
  $('account-delete-no').addEventListener('click', () => { if (!deleteTarget?.submitting) closeAccountDelete(true); });
  $('account-delete-confirm').addEventListener('cancel', event => {
    event.preventDefault();
    if (!deleteTarget?.submitting) closeAccountDelete(true);
  });
  $('account-delete-yes').addEventListener('click', async () => {
    const target = deleteTarget;
    updateDeleteControls();
    if (!target || $('account-delete-yes').disabled) return;
    const epoch = state.epoch;
    let deleted = false;
    await accountAction(async () => {
      target.submitting = true; updateDeleteControls();
      try {
        const result = await write('/accounts/entry', { id: target.id, revision: target.revision }, 'DELETE');
        if (result?.deleted !== true) throw new Error('missing_delete_receipt');
      } catch (error) {
        if (!current(epoch) || deleteTarget !== target) return;
        target.error = error.status === 409 || error.status === 404 ? '账号已变化或已移除，请关闭后核对列表。'
          : error.status >= 400 && error.status < 500 ? '删除请求未被接受，请关闭后核对账号状态。'
          : '未能确认删除结果，请关闭后核对账号列表。';
        target.submitting = false; updateDeleteControls();
        await loadAccounts();
        return;
      }
      if (!current(epoch) || deleteTarget !== target) return;
      deleted = true;
      closeAccountDelete();
      if (target.fromEditor) closeAccountEditor();
      if (accountLogs.account === target.id) resetAccountLogs();
      accountBasis = '';
      state.accountIndex = new AccountList(state.accounts.filter(item => item.id !== target.id),state.accountIndex);
      renderAccounts();
      await loadAccounts();
      if (current(epoch)) feedback('账号资料已删除。CPA 凭证和历史任务已保留。');
    });
    if (deleted && current(epoch) && state.view === 'accounts' && !document.querySelector('dialog[open]') && document.activeElement === document.body) $('account-search').focus({ preventScroll: true });
  });
  async function dispatchAccountAction(account, action, button) {
    if (action === 'more') { showAccountMenu(account, button); return; }
    if (action === 'logs') { toggleAccountLogs(account); return; }
    if (action === 'reset_totp') { showAccountSecurity(account, 'reset_totp'); return; }
    if (action === 'delete') { showAccountDelete(account); return; }
    if (action === 'edit') { await showAccountEditor(account); return; }
    if (action === 'inspect') {
      await accountAction(async epoch => {
        const batch = await submitBatch('inspect:' + account.id, '/accounts/inspect', { id: account.id });
        if (batch?.status) { if (current(epoch)) await reload(); return; }
        if (!current(epoch)) return;
        await loadAccounts();
        if (current(epoch)) feedback('已更新此账号的 CPA 状态。');
      });
      return;
    }
    if (action === 'task' || action === 'upload') {
      const opener = [...$('account-list').querySelectorAll('[data-account-action="more"]')].find(node => node.dataset.accountId === account.id);
      await openTask(action === 'upload' && account.pending_upload_job_id ? account.pending_upload_job_id : account.last_job_id, action === 'upload' ? button : opener);
      return;
    }
    if (action === 'start') openAccountLogin(account);
  }
  $('account-list').addEventListener('click', event => {
    const button = event.target.closest('[data-account-action]');
    if (!button || button.disabled) return;
    const account = state.accountIndex.get(button.dataset.accountId);
    if (account) dispatchAccountAction(account, button.dataset.accountAction, button);
  });
  $('account-actions-menu').addEventListener('click', event => {
    const button = event.target.closest('[data-account-menu-action]');
    if (!button || button.disabled) return;
    const account = state.accountIndex.get(menuAccountID);
    if (!account) return;
    const action = button.dataset.accountMenuAction;
    closeAccountMenu(action === 'logs' || action === 'inspect');
    dispatchAccountAction(account, action, button);
  });
  $('account-login-start').addEventListener('click', () => {
    const account = state.accountIndex.get(state.accountEditing?.id) || state.accountEditing;
    if (account && $('account-editor-dialog').open && !state.accountDetailLoading && !state.accountDetailFailed) openAccountLogin(account, $('account-login-target').value);
  });
  for (const id of ['account-login-close', 'account-login-cancel']) $(id).addEventListener('click', () => closeAccountLogin(true));
  $('account-login-dialog').addEventListener('cancel', event => { event.preventDefault(); closeAccountLogin(true); });
  $('account-login-upload').addEventListener('change', event => {
    if (accountLoginTarget) saveWorkflowPreference('login', { upload: event.target.checked });
  });
  $('account-login-form').addEventListener('submit', event => {
    event.preventDefault();
    const target = accountLoginTarget;
    const account = state.accountIndex.get(target?.id);
    if (!account || accountBusy()) return;
    if (target.picker && (picker !== target.picker || !pickerAllowed(account,target.targetID) || $('account-login-submit').disabled)) {
      updateAccountControls();
      return;
    }
    const upload = $('account-login-upload').checked;
    closeAccountLogin();
    if (account.revision !== target.revision || manualLoginBlocked(account)) {
      feedback('账号状态已变化，请重新打开登录窗口确认。');
      return;
    }
    void startAccount(account, target.targetID, upload);
  });
  $('login-jobs').addEventListener('click', async event => {
    const button = event.target.closest('[data-login-job]');
    if (!button) return;
    const epoch = state.epoch;
    clearSecrets(); selectJob(button.dataset.loginJob);
    renderJobs(); try { await loadSelected(); } catch (error) { if (current(epoch)) fail(error); }
  });
  $('login-job-detail').addEventListener('click', event => { const button = event.target.closest('[data-login-action]'); if (button && !button.disabled) action(button.dataset.loginAction, button); });
  $('login-refresh').addEventListener('click', async () => { const epoch = state.epoch; try { feedback(); state.bootstrapReady = false; await reload(); await loadTaskLogs(true); } catch (error) { if (current(epoch)) fail(error); } });
  $('login-export').addEventListener('click', () => void exportTaskLog());
  $('login-history-delete-open').addEventListener('click', openHistoryDelete);
  $('login-history-delete-yes').addEventListener('click', () => void deleteHistoryJob());
  $('login-history-delete-no').addEventListener('click', () => closeHistoryDelete(true));
  $('login-history-delete').addEventListener('cancel', event => {
    event.preventDefault();
    if (!state.busy.has('history-delete')) closeHistoryDelete(true);
  });
  bindSearch($('login-task-search'), query => { if (taskList.query !== query) { taskList.query = query; renderJobs(); } });
  $('login-task-filter').addEventListener('change', () => { taskList.filter = $('login-task-filter').value; renderJobs(); });
  $('login-job-detail').addEventListener('input', event => {
    if (event.target.matches('[data-task-log-search]')) { taskLogs.query = event.target.value; renderTaskLogs(); }
  });
  $('login-job-detail').addEventListener('click', event => {
    const button = event.target.closest('[data-task-log-action]');
    if (!button || button.disabled) return;
    const action = button.dataset.taskLogAction;
    if (['all', 'errors'].includes(action)) { taskLogs.filter = action; renderTaskLogs(); }
    else if (action === 'follow') {
      taskLogs.follow = !taskLogs.follow; renderTaskLogs();
      const viewport = $('login-job-detail').querySelector('.login-task-log-viewport');
      if (taskLogs.follow) viewport.scrollTop = viewport.scrollHeight;
    } else if (['copy', 'export'].includes(action)) void exportTaskLog(action);
  });
  async function openTask(id, opener = $('account-history-open')) {
    if (!connected()) return;
    await open({ focus: false });
    if (!state.open || !connected()) return;
    taskList.query = ''; taskList.filter = 'all'; $('login-task-search').value = '';
    selectJob(id);
    linkedJob = id;
    if (state.view !== 'tasks') setView('tasks', opener);
    else await loadSelected();
  }
  return { entryResource: '/login/accounts', open, openTask, close, syncVisibility, refresh: () => { state.bootstrapReady = false; return reload(); }, reset: () => close({ reset: true, focus: false }) };
}

export function validImportTOTP(value) {
  let seed = value;
  if (/^otpauth:/i.test(value)) {
    const authority = value.match(/^otpauth:\/\/([^/?#]*)/i)?.[1];
    const rawPath = value.split('?')[0];
    if (/[\u0000-\u0020\u007f]/.test(value) || !authority || authority.includes('@') || /%(?![0-9a-f]{2})/i.test(rawPath)) return false;
    let uri;
    try { uri = new URL(value); } catch { return false; }
    if (uri.protocol !== 'otpauth:' || uri.host !== 'totp' || uri.hash || uri.username || uri.password) return false;
    const values = {};
    for (const part of uri.search.slice(1).split('&')) {
      const split = part.indexOf('=');
      let name;
      try { name = decodeURIComponent((split < 0 ? part : part.slice(0, split)).replace(/\+/g, ' ')); } catch { continue; }
      if (!['secret', 'algorithm', 'digits', 'period'].includes(name)) continue;
      if (Object.hasOwn(values, name)) return false;
      try { values[name] = decodeURIComponent((split < 0 ? '' : part.slice(split + 1)).replace(/\+/g, ' ')); } catch { return false; }
    }
    if (values.algorithm && values.algorithm.toUpperCase() !== 'SHA1' || values.digits && values.digits !== '6' || values.period && values.period !== '30') return false;
    seed = values.secret || '';
  }
  seed = seed.toUpperCase().replace(/[\s-]/g, '').replace(/=+$/, '');
  if (seed.length < 16 || seed.length > 128 || ![0, 2, 4, 5, 7].includes(seed.length % 8) || !/^[A-Z2-7]+$/.test(seed)) return false;
  return ('ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(seed.at(-1)) & ((1 << (seed.length * 5 % 8)) - 1)) === 0;
}
export function parseAccountImport(text, existingEmails = []) {
  const lines = text.split(/\r?\n/).map((line, index) => ({ line, number: index + 1 })).filter(item => item.line.trim());
  if (!lines.length || lines.length > 100) throw new Error('请填写 1–100 行账号资料。');
  const seen = new Set();
  const existing = new Set(existingEmails.map(email => String(email || '').trim().toLowerCase()));
  return lines.map(({ line, number }) => {
    const first = line.indexOf('----');
    const last = line.lastIndexOf('----');
    if (first < 1 || first === last) throw new Error(`第 ${number} 行格式不完整，请使用“邮箱----密码----2FA”。`);
    const email = line.slice(0, first).trim().toLowerCase();
    const password = line.slice(first + 4, last);
    const totp_secret = line.slice(last + 4).trim();
    if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(email) || email.length > 254 || !password || password.length > 4096) throw new Error(`第 ${number} 行的邮箱或密码无效，请核对后重试。`);
    if (!totp_secret || totp_secret.length > 1024 || !validImportTOTP(totp_secret)) throw new Error(`第 ${number} 行的 2FA 密钥无效。请填写验证器长期密钥或标准 TOTP URI，不是六位验证码。`);
    if (seen.has(email)) throw new Error(`第 ${number} 行与前面的账号重复，请移除重复项。`);
    if (existing.has(email)) throw new Error(`第 ${number} 行的账号已存在，请在账号资料中更新密码与 2FA。`);
    seen.add(email);
    return { email, password, totp_secret };
  });
}
