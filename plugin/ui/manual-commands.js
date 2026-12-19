import { CommandReceipts, commandSlot, receiptLine } from './commands.js';
import { isManualRun, isManualRunID, receiptOutcome } from './manual-state.js';
import { active, manualIssueLabel } from './run-state.js';
import { isDiscarded } from './client.js';

// The form, a loaded draft and a rerun can construct the same JSON fields in
// different orders. Keep array order and all values significant.
function orderedDraft(value) {
  if (Array.isArray(value)) return value.map(orderedDraft);
  if (!value || typeof value !== 'object') return value;
  return Object.fromEntries(Object.keys(value).sort().map(key => [key, orderedDraft(value[key])]));
}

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
      if (legacy && (manualCommands.records().has(legacy) || manualCommands.remember('legacy', legacy))) sessionStorage.removeItem(manualReceiptStorage);
    } catch { /* The active tab can still retain an in-memory reference. */ }
    const refs = manualCommands.records();
    const known = acknowledgedRuns.records();
    if (!known.has(manualReceiptKey) || !refs.has(manualReceiptKey)) {
      manualReceiptKey = [...refs.keys()].find(key => known.has(key)) ||
        (refs.has(manualReceiptKey) ? manualReceiptKey : refs.keys().next().value || '');
    }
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
    // A tab returning while its own POST is in flight must not retire its key
    // before the response arrives.
    if (!state.connected || state.pendingManual || state.busy.has('submit-run')) return;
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
        if (id === manualReceiptKey || manualCommands.records().get(id) !== slot) continue;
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
    const reply = await api(`/runs/detail?idempotency_key=${encodeURIComponent(key)}`, 'GET', undefined, { fresh: true });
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

  // A missing receipt can still be racing admission. Keep the key reserved
  // for that draft, even after the user starts a different test.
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
      return 'accepted';
    } catch (error) {
      if (state.pendingManual !== pending || manualReceiptKey !== key || isDiscarded(error)) return;
      const result = receiptOutcome(error);
      const missing = !acknowledged && result === 'missing' && !acknowledgedRuns.records().has(key);
      const removed = result === 'removed';
      const at = new Date().toLocaleTimeString('zh-CN', { hour12: false });
      const next = missing ? '暂未查到上次任务。开始测试时会先核对，修改后的配置将单独提交。'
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
    const kind = legacy ? 'manual-legacy' : 'manual';
    const slot = await commandSlot(kind, orderedDraft(config));
    if (!current() || state.pendingManual) return;
    const matching = new Set([slot]);
    // Older pages hashed the draft in its original insertion order.
    if (manualCommands.records().size) matching.add(await commandSlot(kind, config));
    if (!current() || state.pendingManual) return;
    const otherKind = legacy ? 'manual' : 'manual-legacy';
    const incompatible = new Set([...matching].map(value => otherKind + value.slice(kind.length)));
    const protocolChanged = '对象绑定协议已变化，请先核对上次任务。原操作不会按新参数重发。';
    const checked = new Map();
    async function stillMissing(key) {
      const known = manualCommands.records().get(key);
      const same = matching.has(known);
      manualReceiptKey = key;
      const outcome = await checkManualReceipt(selection, same);
      if (!current()) return false;
      if (outcome === 'accepted' && !same && selection.scope === feedbackScope()) {
        notice('上次测试已受理，当前配置尚未提交。');
      }
      if (outcome !== 'missing' || manualReceiptKey !== key) return false;
      checked.set(key, known);
      return true;
    }
    // Another tab can acknowledge or finish a task during a receipt read,
    // directory preflight or key reservation. Reconcile first in that case.
    function changedReceipt() {
      if (!checked.size) return;
      const accepted = acknowledgedRuns.records(), refs = manualCommands.records();
      for (const [key, known] of checked) {
        if (accepted.has(key) || refs.get(key) !== known) return key;
      }
    }
    // Always reconcile the foreground receipt first. A changed draft may
    // proceed only after a dedicated missing response, never on a timeout.
    const prior = manualReceiptKey;
    if (prior && !await stillMissing(prior)) return;
    const records = manualCommands.records();
    const previous = [...records].find(([, known]) => matching.has(known) || incompatible.has(known));
    let retry = !!previous;
    if (previous) {
      const [key, known] = previous;
      if (key !== prior && !await stillMissing(key)) return;
      if (incompatible.has(known)) throw Error(protocolChanged);
    }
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
    if (legacy !== omitVersion()) throw Error(protocolChanged);
    if (!retry) {
      const changed = changedReceipt();
      if (changed) return stillMissing(changed);
      const claim = await manualCommands.claim(slot, current);
      if (!current() || state.pendingManual) return;
      manualReceiptKey = claim.id;
      receiptCheck = null;
      retry = claim.existing;
      if (retry && !await stillMissing(claim.id)) return;
    }
    if (!current() || state.pendingManual) return;
    const changed = changedReceipt();
    if (changed) return stillMissing(changed);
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
      if (manualReceiptKey !== key || client.epoch !== epoch) return;
      const ref = reply?.run_id || reply?.id;
      if (isManualRunID(ref) && !reply.error &&
          (!reply.run_id || !reply.id || reply.run_id === reply.id)) id = ref;
    } catch (error) {
      if (isDiscarded(error) || manualReceiptKey !== key || client.epoch !== epoch) return;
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
      if (await checkManualReceipt(selection, true) === 'missing' && current()) {
        notice('暂未查到本次测试。点击“开始测试”会先核对是否已受理。');
      }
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
