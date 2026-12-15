import { CommandReceipts, commandSlot, receiptLine } from './commands.js';
import { isManualRun, isManualRunID, receiptOutcome } from './manual-state.js';
import { active, manualIssueLabel } from './run-state.js';
import { isDiscarded } from './client.js';

// Only this controller can submit a manual run. Restores, polling and the
// read-only button always enter through checkManualReceipt.
export function createManualCommands(shell, controls) {
  const { state, client, api, managementPrefix, feedbackScope, pageDisplayed, safely, notice, clearNotice } = shell;
  const { newKey, manualPlan, loadTargets, rememberSelectedRun, renderRun, renderAdmission, setManualView, schedulePoll, loadHistory } = controls;
  const $ = id => document.getElementById(id);
  const manualReceiptStorage = `credential-ops:manual-receipt:${managementPrefix}`;
  const manualCommands = new CommandReceipts('credential-ops:manual-commands:' + managementPrefix, newKey);
  // A later "not accepted" reply cannot revoke an earlier acknowledgement.
  // Keep only the opaque run ID, separately from the old-compatible draft slot.
  const acknowledgedRuns = new CommandReceipts('credential-ops:manual-accepted:' + managementPrefix, newKey);
  let manualReceiptKey = '';
  let receiptCheck = null;

  function receiptMessage(text = '') {
    const summary = $('manual-config-summary');
    summary.title = text;
    if (text) summary.setAttribute('aria-label', summary.textContent + '。' + text);
    else summary.removeAttribute('aria-label');
  }
  function restoreManualReceipt() {
    if (!state.connected) return;
    try {
      const legacy = sessionStorage.getItem(manualReceiptStorage);
      if (legacy && manualCommands.remember('legacy', legacy)) sessionStorage.removeItem(manualReceiptStorage);
    } catch { /* The active tab can still retain an in-memory reference. */ }
    const refs = manualCommands.records();
    if (!refs.has(manualReceiptKey)) manualReceiptKey = refs.keys().next().value || '';
  }

  function forgetReceipt(key, slot) {
    manualCommands.forget(slot, key);
    const id = acknowledgedRuns.records().get(key);
    if (id) acknowledgedRuns.forget(id, key);
  }

  function clearManualReceipt() {
    if (manualReceiptKey) forgetReceipt(manualReceiptKey, manualCommands.records().get(manualReceiptKey));
    manualReceiptKey = '';
    receiptCheck = null;
  }

  function manualSelection() {
    return { sequence: state.reads.run, scope: feedbackScope() };
  }

  function resumeManualReceipts() {
    if (!state.connected || state.pendingManual) return;
    restoreManualReceipt();
    if (manualReceiptKey) {
      const selection = manualSelection();
      if (shell.route.query.has('run')) selection.sequence = -1;
      void checkManualReceipt(selection, false);
    }
    const epoch = client.epoch, generation = shell.generation;
    void (async () => {
      for (const [id, slot] of manualCommands.records()) {
        const current = () => state.connected && epoch === client.epoch && state.page === 'manual' && shell.generation === generation && pageDisplayed();
        if (!current()) return;
        if (id === manualReceiptKey) continue;
        let label, finished = false;
        try {
          const run = await readManualReceipt(id);
          label = '已受理 · 任务 ' + run.id;
          finished = !active(run);
        } catch (error) {
          if (isDiscarded(error)) return;
          finished = receiptOutcome(error) === 'removed';
          label = finished ? '历史记录已清理' : missingManualReceipt(error) && !acknowledgedRuns.records().has(id) ? '尚未查到受理回执' : '回执待读取';
        }
        if (!current()) return;
        const line = receiptLine($('manual-command-note'), id);
        line.textContent = `手动测试 · ${label} · ${id}`;
        line.dataset.finished = String(finished);
        if (finished) forgetReceipt(id, slot);
      }
    })();
  }

  function missingManualReceipt(error) {
    return receiptOutcome(error) === 'missing';
  }
  async function readManualReceipt(key, acknowledged) {
    const reply = await api(`/runs/detail?idempotency_key=${encodeURIComponent(key)}`);
    const run = reply?.run || reply;
    const known = acknowledgedRuns.records().get(key);
    if (!isManualRun(run, key, known) || acknowledged && run.id !== acknowledged) throw new Error('任务回执尚未确认。');
    if (!known && key !== manualReceiptKey && active(run) && manualCommands.records().has(key)) acknowledgedRuns.remember(run.id, key);
    return run;
  }

  function trackManualRun(run, selection, focus) {
    state.pollFailures = 0;
    receiptCheck = null;
    state.pendingManual = active(run) ? { id: run.id, status: run.status } : null;
    if (!state.pendingManual) clearManualReceipt();
    else if (manualReceiptKey) acknowledgedRuns.remember(run.id, manualReceiptKey);
    if (selection.sequence === state.reads.run) {
      ++state.reads.run;
      state.historyOrigin = null;
      state.run = run;
      rememberSelectedRun(run.id);
      renderRun();
      if (focus && state.page === 'manual' && selection.scope === feedbackScope()) {
        clearNotice();
        setManualView('results', true);
        $('manual-results').scrollTop = 0;
      }
    }
    renderAdmission();
    schedulePoll(0);
    if (state.page === 'manual' && pageDisplayed()) void safely(loadHistory);
  }

  // Only an explicit submit may send a POST. A missing receipt can still be
  // racing admission, so even that retry must reuse the original key.
  async function checkManualReceipt(selection, focus) {
    const key = manualReceiptKey;
    const acknowledged = state.pendingManual?.id || state.pendingManual?.acknowledged || acknowledgedRuns.records().get(key);
    const pending = { status: 'checking_receipt', selection, focus, acknowledged };
    if (!key || !state.connected) return;
    clearTimeout(state.poll);
    state.poll = null;
    state.pendingManual = pending;
    renderAdmission();
    try {
      const run = await readManualReceipt(key, acknowledged);
      if (state.pendingManual !== pending || manualReceiptKey !== key) return;
      trackManualRun(run, selection, focus);
    } catch (error) {
      if (state.pendingManual !== pending || isDiscarded(error)) return;
      const result = receiptOutcome(error);
      const missing = !acknowledged && result === 'missing' && !acknowledgedRuns.records().has(key);
      const removed = result === 'removed';
      const at = new Date().toLocaleTimeString('zh-CN', { hour12: false });
      const next = missing ? '仅可用原配置再次提交，提交前会重新查询。'
        : result === 'conflict' ? '操作标识冲突，将继续只读核对。' : '尚未确认是否受理，将自动查询，不会重复提交。';
      receiptCheck = { at, message: '最近核对 ' + at + '。' + next };
      if (missing || removed) {
        state.pendingManual = null;
        state.pollFailures = 0;
        if (removed) {
          clearManualReceipt();
          notice('上次任务记录已清理，原操作不会重发。');
        }
        renderAdmission();
        schedulePoll();
        return missing ? 'missing' : 'removed';
      }
      state.pollFailures = Math.min(state.pollFailures + 1, 4);
      pending.canQuery = state.pollFailures >= 2;
      renderAdmission();
      schedulePoll();
    }
  }

  async function submitRun(config, binding = config) {
    if (state.pendingManual) return;
    const selection = manualSelection(), epoch = client.epoch, generation = shell.generation;
    const display = manualPlan(binding);
    if (display.blocked && !display.refreshable) throw new Error(display.blocked);
    const current = () => state.connected && client.epoch === epoch && shell.generation === generation &&
      state.page === 'manual' && pageDisplayed();
    // Old services reject the optional version field. Reserve distinct slots
    // for the two payload shapes, retaining the original identity in both.
    const omitVersion = () => !!config.expected_identity_version && state.manualBindingVersion !== 1;
    const legacy = omitVersion();
    const slot = await commandSlot(legacy ? 'manual-legacy' : 'manual', config);
    if (!current()) return;
    const records = manualCommands.records();
    const previous = Array.from(records).find(([, known]) => known === slot);
    // An unresolved reference cannot be reassigned to a different draft, including
    // legacy references that retained no digest of the original parameters.
    if (manualReceiptKey && records.has(manualReceiptKey) && records.get(manualReceiptKey) !== slot) {
      const result = await checkManualReceipt(selection, false);
      if (result === 'missing') throw Error('请恢复上次提交的原配置再试。修改过的草稿不会使用原操作标识。');
      return;
    }
    let retry = !!previous;
    manualReceiptKey = previous?.[0] || '';
    if (retry && await checkManualReceipt(selection, true) !== 'missing') return;
    if (!current()) return;
    let targetRead = loadTargets({ fresh: true, selected: binding.auth_id });
    const preflight = targetRead;
    for (;;) {
      try { await targetRead; }
      catch (error) { if (epoch !== client.epoch || targetRead === controls.latestTargetsRead) throw error; }
      if (epoch !== client.epoch) return;
      if (targetRead === controls.latestTargetsRead) break;
      targetRead = controls.latestTargetsRead;
    }
    if (!current()) return;
    // A newer display read may revoke the selection. It cannot replace fresh evidence.
    if (targetRead !== preflight) throw Error(manualPlan(binding, true).blocked || '核对期间目录已更新，请重新开始测试。');
    const { blocked } = manualPlan(binding, true);
    if (blocked) throw new Error(blocked);
    if (legacy !== omitVersion()) throw Error('对象绑定协议已变化，请先核对上次任务。原操作不会按新参数重发。');
    if (!retry) {
      const claim = await manualCommands.claim(slot, current);
      manualReceiptKey = claim.id;
      retry = claim.existing;
      if (retry && await checkManualReceipt(selection, true) !== 'missing') return;
    }
    if (!current()) return;
    if (preflight !== controls.latestTargetsRead || !state.targetsFresh || manualPlan(binding, true).blocked) {
      if (!retry) clearManualReceipt();
      throw Error('核对期间测试对象已更新，请重新开始测试。');
    }
    const key = manualReceiptKey;
    let id;
    try {
      const body = { ...config, idempotency_key: key };
      if (legacy) delete body.expected_identity_version;
      const reply = await api('/runs', 'POST', body);
      const ref = reply?.run_id || reply?.id;
      if (isManualRunID(ref) && !reply.error &&
          (!reply.run_id || !reply.id || reply.run_id === reply.id)) id = ref;
    } catch (error) {
      if (isDiscarded(error)) return;
      const result = receiptOutcome(error);
      if (result === 'removed') {
        clearManualReceipt();
        throw Error('原任务记录已清理。请核对历史后再开始新测试。');
      }
      if (result === 'rejected') {
        if (retry) {
          if (await checkManualReceipt(selection, false) !== 'missing') return;
        } else clearManualReceipt();
        if (error.code === 'blocked') error.message = manualIssueLabel(error.detail);
        throw error;
      }
    }
    if (!id) {
      await checkManualReceipt(selection, true);
      return;
    }
    trackManualRun({ id, source: 'manual_test', status: 'queued', config, created_at: new Date().toISOString() }, selection, true);
  }

  return {
    manualSelection, checkManualReceipt, submitRun, clearManualReceipt, receiptMessage, resumeManualReceipts,
    get key() { return manualReceiptKey; },
    get check() { return receiptCheck; },
    reset() { manualReceiptKey = ''; receiptCheck = null; },
  };
}
