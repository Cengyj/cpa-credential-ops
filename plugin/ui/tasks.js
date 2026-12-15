import { escapeHTML, patchView } from './markup.js';
import { isDiscarded } from './client.js';
import { elapsedLabel, retainedPauseLabel, statusLabels } from './run-state.js';

/** @typedef {{ref:string,id:string,domain:string,kind:string,status:string,stage?:string,disposition?:string,summary:string,object?:{id:string,label:string},source?:string,created_at?:string,started_at?:string,updated_at?:string,elapsed_ms?:number,progress?:{completed:number,total?:number,succeeded:number,failed:number,unknown:number,cancelled?:number},needs_attention?:boolean,outcome_unknown?:boolean,allowed_actions?:string[],href?:string,parent_ref?:string,related_refs?:string[]}} TaskSummary */
/** @typedef {{items:TaskSummary[],next_cursor?:string,has_more:boolean,counts:{active:number,attention:number,total:number},partial?:boolean}} TaskPage */

const kinds = { manual_test: '手动测试', scheduled_probe: '质量检测', rule_dispatch: '规则派发', rule_delete: '删除规则', login: '登录 / 授权',
  security: '账号安全操作', inspection: '账号巡检', conversion: '凭证转换 / 上传', credential_action: '凭证处置' };
const statuses = { queued: '排队中', pending: '待执行', preflight: '核对条件', running: '执行中', cancelling: '取消中',
  cancel_requested: '已请求取消', completed: '已结束', succeeded: '执行成功', committed: '已保存到 CPA',
  failed: '执行失败', interrupted: '执行已中断', cancelled: '已取消', blocked: '执行受阻', skipped: '未执行',
  waiting_browser: '等待人工授权', waiting_user_input: '等待补充输入', awaiting_commit: '等待保存确认',
  commit_unknown: '保存结果待核对', security_uncertain: '安全变更待核对', saved_not_adopted: '保存结果待核对',
  policy_check_pending: '正在核对处置条件', policy_check_interrupted: '处置核对已中断',
  disable_pending: '正在由 CPA 停用凭证', delete_pending: '正在移除凭证', restore_pending: '正在恢复凭证',
  interaction_required: '需要人工处理', partial: '部分完成', accepted: '已受理', consumed: '历史回执' };
const credentialStates = { disabled: '已记录 CPA 停用', deleted: '已记录 CPA 删除', restored: '已记录 CPA 恢复启用',
  acknowledged: '已人工核对处置', externally_enabled: '已核实 CPA 当前启用', entry_missing: '原条目已不在 CPA 目录中',
  precondition_failed: '处置条件已变化，写入已中止', attention: '处置结果待核对' };
const dispositionLabels = { ...statusLabels, ...statuses, disable_credential: '停用凭证', delete_credential: '移除凭证',
  restore_credential: '恢复凭证', pause_credential: '独立质量暂停', provider_observation: '仅观察', credential_handling: '正在处置凭证' };
const batchStatuses = { uploaded: '已上传', existing: '已存在（已核实）', committed: '已保存', succeeded: '执行成功', failed: '失败',
  uncertain: '结果待核对', commit_unknown: '保存待核对', skipped: '已跳过', cancelled: '已取消', pending: '待执行', running: '执行中' };
const stamp = value => { const at = Date.parse(value || ''); return Number.isFinite(at) ? new Date(at).toLocaleString('zh-CN', { hour12: false }) : ''; };
const label = task => kinds[task.kind] || (task.domain === 'accounts' ? '账号任务' : '质量任务');
const objectLabel = task => (task.kind === 'credential_action' && task.object?.id) || task.object?.label;
function stateLabel(task) {
  if (task.kind === 'credential_action') {
    if (task.outcome_unknown) return '处置结果待核对';
    if (task.disposition === 'pause_credential' && task.status === 'disabled') return retainedPauseLabel;
    if (Object.hasOwn(credentialStates, task.status)) return credentialStates[task.status];
  }
  if (task.outcome_unknown) return '结果待核对';
  return Object.hasOwn(statuses, task.status) ? statuses[task.status] : '状态待核对';
}
const sourceLabel = source => ({ manual: '手动提交', scheduled: '定时执行' })[source] || '';
const detailPath = (ref, offset = 0) => `/tasks/detail?ref=${encodeURIComponent(ref)}` +
  (ref.startsWith('account_batch:') ? `&result_offset=${offset}&result_limit=30` : '');

export { parseWorkspaceRoute } from './workspace.js';

/** Restrict server-projected navigation to the plugin's existing workspaces. */
export function taskDetailHref(task) {
  if (!task.allowed_actions?.includes('view') || typeof task.href !== 'string') return '';
  return /^#(?:manual\?run=|login\?job=|operations\?(?:run|command)=)[^#\s]+$/.test(task.href) ? task.href : '';
}

function progressText(task) {
  const p = task.progress;
  if (!p) return '';
  return [Number.isSafeInteger(p.total) && p.total > 0 ? `已结束 ${p.completed || 0} / ${p.total}`
    : p.completed > 0 ? `已结束 ${p.completed} 项` : '', p.failed > 0 && `失败 ${p.failed}`,
    p.cancelled > 0 && `已取消 ${p.cancelled}`, p.unknown > 0 && `未知 ${p.unknown}`].filter(Boolean).join(' · ');
}

function taskRow(task) {
  const facts = [label(task), sourceLabel(task.source), stamp(task.created_at)].filter(Boolean);
  const progress = progressText(task);
  return `<article class="task-row" data-key="${escapeHTML(task.ref)}">
    <div class="task-row-heading"><a class="task-title" href="#tasks/${encodeURIComponent(task.ref)}">${escapeHTML(objectLabel(task) || label(task))}</a>
      <span class="task-state${task.needs_attention ? ' attention' : ''}">${escapeHTML(stateLabel(task))}</span></div>
    <p class="task-row-summary">${escapeHTML(task.summary || '结果尚未记录')}${progress ? `<span>${escapeHTML(progress)}</span>` : ''}</p>
    <div class="task-row-meta">${facts.map(fact => `<span>${escapeHTML(fact)}</span>`).join('')}${Number.isFinite(task.elapsed_ms) ? `<span>已用 ${elapsedLabel(task.elapsed_ms)}</span>` : ''}</div>
  </article>`;
}

function batchResults(task) {
  const page = task.result_page;
  if (!page || !Array.isArray(page.items)) return '';
  if (![page.offset,page.limit,page.total].every(Number.isSafeInteger) || page.offset < 0 || page.limit < 1 || page.total < 0 ||
      page.items.length > page.limit || page.items.some(item => !Number.isSafeInteger(item.index) || item.index < 0) ||
      page.has_more && (!Number.isSafeInteger(page.next_offset) || page.next_offset <= page.offset)) {
    return '<p class="field-note error-note" data-key="batch">逐项结果分页无效，请刷新核对。</p>';
  }
  if (!page.total) return '<section class="task-batch-results" data-key="batch"><h4>逐项结果</h4><p class="field-note">尚无逐项结果记录；上方显示当前可确认的汇总。</p></section>';
  const showEnabled = task.kind !== 'inspection';
  const rows = page.items.map(item => {
    const enabled = typeof item.enabled === 'boolean' ? item.enabled ? '已启用' : '未启用' : '未记录';
    return `<tr data-key="item:${item.index}"><th scope="row">${item.index + 1}</th><td>${escapeHTML(batchStatuses[item.status] || '状态待核对')}</td>${showEnabled ? `<td>${enabled}</td>` : ''}<td><code>${escapeHTML(item.code || '—')}</code></td></tr>`;
  });
  return `<section class="task-batch-results" data-key="batch"><h4>逐项结果</h4><div class="table-scroll"><table aria-label="批次逐项结果"><thead><tr><th scope="col">序号</th><th scope="col">执行结果</th>${showEnabled ? '<th scope="col">已知启用状态</th>' : ''}<th scope="col">诊断</th></tr></thead><tbody>${rows.join('')}</tbody></table></div>
    <nav class="tasks-pager" aria-label="批次结果分页"><span>第 ${page.offset + 1}–${page.offset + page.items.length} 项 / ${page.total}</span><button type="button" class="subtle small" data-task-result-offset="${Math.max(0, page.offset - page.limit)}" ${page.offset === 0 ? 'disabled' : ''}>上一页结果</button><button type="button" class="subtle small" data-task-result-offset="${page.next_offset || 0}" ${!page.has_more ? 'disabled' : ''}>下一页结果</button></nav></section>`;
}

function taskDetail(task) {
  const href = taskDetailHref(task);
  const facts = [['任务类型', label(task)], ['执行状态', stateLabel(task)], ['触发方式', sourceLabel(task.source)],
    ['对象', objectLabel(task)], ['创建时间', stamp(task.created_at)], ['开始时间', stamp(task.started_at)],
    ['最后更新', stamp(task.updated_at)], ['结束时间', stamp(task.completed_at)], ['已用时间', elapsedLabel(task.elapsed_ms)], ['执行进度', progressText(task)],
    ['答案判定', task.quality ? `答对 ${task.quality.correct || 0} · 答错 ${task.quality.incorrect || 0} · 未判定 ${task.quality.unknown || 0}` : ''],
    [task.kind === 'credential_action' ? '处置动作' : '处置状态', task.disposition ? dispositionLabels[task.disposition] || '处置状态待核对' : '']];
  return `<div class="task-detail-heading" data-key="heading"><h3>${escapeHTML(objectLabel(task) || label(task))}</h3><span class="task-state${task.needs_attention ? ' attention' : ''}">${escapeHTML(stateLabel(task))}</span></div>
    <p class="task-detail-summary" data-key="summary">${escapeHTML(task.summary || '结果尚未记录')}</p>
    ${task.outcome_unknown ? '<p class="notice error" data-key="unknown">外部操作结果尚未确认。请查看原任务核对，勿重新提交同一操作。</p>' : ''}
    <dl class="task-detail-facts" data-key="facts">${facts.filter(([,value]) => value).map(([name,value]) => `<div><dt>${escapeHTML(name)}</dt><dd>${escapeHTML(value)}</dd></div>`).join('')}</dl>
    ${task.blocked_reason ? `<p class="field-note" data-key="blocked">${escapeHTML(task.blocked_reason)}</p>` : ''}
    <div class="button-row task-detail-actions" data-key="actions">${href ? `<a class="button-link primary" href="${escapeHTML(href)}">查看原任务与结果</a>` : ''}${task.parent_ref ? `<a class="button-link subtle" href="#tasks/${encodeURIComponent(task.parent_ref)}">查看关联任务</a>` : ''}</div>
    ${batchResults(task)}
    ${task.related_refs?.length ? `<details class="task-related" data-key="related"><summary>关联的执行记录 · ${task.related_refs.length}</summary><ul>${task.related_refs.map((ref,index) => `<li><a href="#tasks/${encodeURIComponent(ref)}">查看执行记录 ${index + 1}</a></li>`).join('')}</ul></details>` : ''}
    <details class="task-reference" data-key="reference"><summary>任务标识与诊断</summary><dl><dt>持久引用</dt><dd><code>${escapeHTML(task.ref)}</code></dd>${task.stage ? `<dt>记录阶段</dt><dd><code>${escapeHTML(task.stage)}</code></dd>` : ''}</dl></details>`;
}

/** A bounded, read-only view over domain-owned durable tasks. No write/replay logic lives here. */
export function createTaskCenter({ request, connected, visible, epoch, onFreshness }) {
  const $ = id => document.getElementById(id);
  const state = { open: false, ref: '', generation: 0, reading: null, timer: null, searchTimer: null,
    cursor: '', previous: [], next: '', items: [], counts: null, loaded: false, lastRead: 0, listReadAt: 0, failures: 0, detail: null, resultOffset: 0 };
  const current = (generation, identity) => state.open && visible() && connected() && state.generation === generation && epoch() === identity;
  function query() {
    const params = new URLSearchParams({ limit: '30' });
    for (const [name,id] of [['domain','tasks-domain'],['kind','tasks-kind'],['state','tasks-state'],['source','tasks-source'],['q','tasks-search']]) {
      const value = $(id).value.trim(); if (value) params.set(name, value);
    }
    if (state.cursor) params.set('cursor', state.cursor);
    return '/tasks?' + params;
  }
  function controls() {
    $('tasks-prev').disabled = !connected() || !!state.reading || !state.previous.length;
    $('tasks-next').disabled = !connected() || !!state.reading || !state.next;
    $('tasks-refresh').disabled = !connected() || !!state.reading;
    $('tasks-pager').hidden = !!state.ref || !state.loaded;
    $('tasks-page').textContent = `第 ${state.previous.length + 1} 页`;
    $('tasks-list-panel').hidden = !!state.ref;
    $('tasks-detail-panel').hidden = !state.ref;
    $('tasks-list').setAttribute('aria-busy', String(!!state.reading));
    if (state.reading) $('tasks-detail-content').querySelectorAll('[data-task-result-offset]').forEach(button => { button.disabled = true; });
  }
  function schedule() {
    clearTimeout(state.timer);
    if (!state.open || !visible() || !connected()) return;
    const active = state.ref ? state.detail?.active : state.counts?.active > 0;
    const delay = Math.min(60000, (active ? 4000 : 15000) * 2 ** Math.min(state.failures, 3));
    state.timer = setTimeout(() => void refresh(), delay);
  }
  async function refresh() {
    if (!state.open || !visible() || !connected()) return;
    if (state.reading) return state.reading;
    clearTimeout(state.timer);
    const generation = state.generation, identity = epoch(), ref = state.ref;
    const path = ref ? detailPath(ref, state.resultOffset) : query();
    $('tasks-read-note').textContent = state.lastRead ? `更新中 · 上次读取 ${stamp(new Date(state.lastRead).toISOString())}` : '正在读取后台任务…';
    onFreshness?.(false, true);
    const cycle = (async () => {
      try {
        const data = await request(path);
        if (!current(generation, identity)) return;
        if (ref) {
          const task = data.task || data;
          if (task.ref !== ref) throw Error('任务引用不一致，请刷新核对。');
          state.detail = task;
          patchView($('tasks-detail-content'), taskDetail(task));
        } else {
          if (!Array.isArray(data.items) || !data.counts) throw Error('后台任务返回了无效分页数据。');
          state.items = data.items; state.next = data.has_more ? data.next_cursor || '' : ''; state.counts = data.counts; state.loaded = true;
          patchView($('tasks-list'), data.items.length ? data.items.map(taskRow).join('') : '<p class="task-empty">没有符合条件的后台任务。提交的任务会在此保留，关闭页面不影响执行。</p>');
          $('tasks-counts').textContent = `进行中 ${data.counts.active || 0} · 需处理 ${data.counts.attention || 0} · 共 ${data.counts.total || 0} 条`;
        }
        state.lastRead = Date.now(); state.failures = 0;
        if (!ref) state.listReadAt = state.lastRead;
        $('tasks-read-note').textContent = `更新于 ${stamp(new Date(state.lastRead).toISOString())}${data.partial ? ' · 部分任务来源暂不可用' : ''}`;
        $('tasks-read-note').classList.toggle('error-note', !!data.partial);
        onFreshness?.(!!data.partial, false);
      } catch (error) {
        if (!current(generation, identity) || isDiscarded(error)) return;
        if (ref && [404, 410].includes(error.status)) {
          state.detail = null;
          clearList();
          state.lastRead = 0;
          patchView($('tasks-detail-content'), '<p class="task-empty">这条任务已不存在，可能已随所属规则清理。请返回后台任务查看当前记录。</p>');
          $('tasks-read-note').textContent = '原任务已不可用。';
          $('tasks-read-note').classList.remove('error-note');
          onFreshness?.(false, false);
          return;
        }
        state.failures++;
        $('tasks-read-note').textContent = `任务读取失败：${error.message}${state.lastRead ? `。保留上次 ${stamp(new Date(state.lastRead).toISOString())} 的结果` : ''}。可刷新重试。`;
        $('tasks-read-note').classList.add('error-note');
        onFreshness?.(true, false);
      } finally {
        if (state.reading === cycle) {
          state.reading = null;
          if (state.ref && state.detail) patchView($('tasks-detail-content'), taskDetail(state.detail));
          controls();
          if (current(generation, identity)) schedule();
        }
      }
    })();
    state.reading = cycle; controls(); return cycle;
  }
  function open(ref = '') {
    const changed = !state.open || state.ref !== ref;
    state.open = true;
    if (changed) {
      state.generation++; state.ref = ref; state.reading = null; state.detail = null;
      state.resultOffset = 0;
      state.lastRead = ref ? 0 : state.listReadAt;
      $('tasks-detail-content').innerHTML = '<p class="task-empty">正在读取原任务…</p>';
    }
    controls();
    if (changed || !state.loaded) void refresh(); else schedule();
  }
  function close() {
    state.open = false; state.generation++; state.reading = null;
    clearTimeout(state.timer); clearTimeout(state.searchTimer); state.searchTimer = null;
  }
  function clearList() {
    state.cursor = ''; state.previous = []; state.next = ''; state.items = []; state.counts = null; state.loaded = false; state.listReadAt = 0;
    $('tasks-list').replaceChildren(); $('tasks-counts').textContent = '';
  }
  function invalidate() {
    state.generation++; state.reading = null; state.detail = null; state.lastRead = 0;
    clearTimeout(state.timer); clearTimeout(state.searchTimer); state.searchTimer = null; clearList();
    $('tasks-detail-content').replaceChildren(); $('tasks-read-note').textContent = '';
    if (state.open && visible() && connected()) void refresh();
  }
  function reset() {
    close(); state.cursor = ''; state.previous = []; state.next = ''; state.items = []; state.counts = null; state.loaded = false; state.lastRead = 0; state.listReadAt = 0;
    $('tasks-list').innerHTML = '<p class="task-empty">建立管理访问后查看后台任务。</p>';
    $('tasks-detail-content').replaceChildren(); $('tasks-counts').textContent = ''; $('tasks-read-note').textContent = '';
  }
  function filter() {
    state.searchTimer = null;
    state.generation++; state.reading = null; state.cursor = ''; state.previous = []; state.next = '';
    void refresh();
  }
  for (const id of ['tasks-domain','tasks-kind','tasks-state','tasks-source']) $(id).addEventListener('change', filter);
  document.querySelector('.tasks-filters').addEventListener('submit', event => { event.preventDefault(); clearTimeout(state.searchTimer); filter(); });
  let composing = false;
  function search(event) {
    clearTimeout(state.searchTimer);
    if (!composing && !event.isComposing && state.open && visible()) state.searchTimer = setTimeout(filter, 250);
  }
  $('tasks-search').addEventListener('compositionstart', () => { composing = true; clearTimeout(state.searchTimer); });
  $('tasks-search').addEventListener('compositionend', event => { composing = false; search(event); });
  $('tasks-search').addEventListener('input', search);
  $('tasks-refresh').addEventListener('click', () => void refresh());
  $('tasks-next').addEventListener('click', () => { if (!state.next || state.reading) return; state.previous.push(state.cursor); state.cursor = state.next; state.next = ''; void refresh(); });
  $('tasks-prev').addEventListener('click', () => { if (!state.previous.length || state.reading) return; state.cursor = state.previous.pop(); state.next = ''; void refresh(); });
  $('tasks-detail-content').addEventListener('click', event => {
    const button = event.target.closest('[data-task-result-offset]');
    if (!button || button.disabled || state.reading) return;
    const offset = Number(button.dataset.taskResultOffset);
    if (!Number.isSafeInteger(offset) || offset < 0) return;
    state.resultOffset = offset; void refresh();
  });
  return { entryResource: ref => ref ? detailPath(ref) : '/tasks?limit=30', open, close, reset, refresh, invalidate,
    syncVisibility() {
      clearTimeout(state.timer);
      if (!state.open) return;
      if (!visible()) {
        if (state.reading || state.searchTimer) state.lastRead = 0;
        state.generation++;
        state.reading = null;
        clearTimeout(state.searchTimer);
        state.searchTimer = null;
        return;
      }
      if (Date.now() - state.lastRead > 3000) void refresh(); else schedule();
    } };
}
