import { targetByID, targetGroups } from './directory-index.js';
import { ruleTargetType, ruleState, ruleScopeDescription, renderRuleRows, renderQualityEmpty,
  officialQualityUnavailable } from './view.js';
import { patchElement, patchView, placeNode } from './markup.js';

const windowThreshold = 48;
const overscan = 4;

function references(rule) {
  const c = rule.config || rule;
  return [c.auth_id, c.control_auth_id, c.judge?.mode === 'llm' && c.judge.auth_id, rule.blocked_auth_id].filter(Boolean);
}

function sameLabel(a, b) {
  return a === b || !!a && !!b && a.quality_paused === b.quality_paused && a.email === b.email &&
    a.provider === b.provider && a.auth_index === b.auth_index && a.provider_name === b.provider_name &&
    a.identity_version === b.identity_version && ruleTargetType(a) === ruleTargetType(b);
}

// The reverse edges only invalidate display strings, never execution decisions.
// Every incoming rule remains authoritative even when its markup is unchanged.
export class RuleProjection {
  constructor() {
    this.rows = [];
    this.byId = new Map();
    this.byTarget = new Map();
    this.byGroup = new Map();
    this.timed = 0;
  }

  update(rules, targets) {
    if (this.rules === rules && this.targets === targets) return false;
    const dirty = new Set();
    if (this.targets && targets !== this.targets) {
      for (const [id, dependents] of this.byTarget) {
        if (!sameLabel(targetByID(this.targets, id), targetByID(targets, id))) {
          for (const ref of dependents) dirty.add(ref);
        }
      }
      for (const [id, dependents] of this.byGroup) {
        if (!sameLabel(targetGroups(this.targets, ruleTargetType).first(id), targetGroups(targets, ruleTargetType).first(id))) {
          for (const ref of dependents) dirty.add(ref);
        }
      }
    }
    const changedRules = this.rules !== rules;
    if (changedRules) {
      this.byTarget.clear();
      this.byGroup.clear();
    }
    function link(map, id, ref) {
      if (!map.has(id)) map.set(id, []);
      map.get(id).push(ref);
    }
    if (targets !== this.targets) this.official = targets.some(officialQualityUnavailable);
    this.rules = rules;
    this.targets = targets;
    if (!changedRules && !dirty.size) return false;
    const next = new Map();
    let timed = 0, changed = rules.length !== this.rows.length;
    for (const rule of rules) {
      const id = rule.id, old = this.byId.get(id);
      if (changedRules) {
        for (const target of references(rule)) link(this.byTarget, target, id);
        if (rule.target_group) link(this.byGroup, rule.target_group, id);
      }
      const signature = old?.rule === rule ? old.signature : JSON.stringify(rule);
      let row = old;
      if (!old || old.signature !== signature || dirty.has(id)) {
        const config = rule.config || rule, scope = ruleScopeDescription(rule, targets);
        const search = [rule.name, id, config.auth_id, ...(config.models || []), scope].join(' ').toLocaleLowerCase();
        row = { id, signature, search, state: ruleState(rule, targets), rule };
      } else row.rule = rule;
      if (row.state === 'timed') timed++;
      if (this.rows[next.size] !== row) changed = true;
      next.set(id, row);
    }
    this.byId = next;
    this.timed = timed;
    if (changed) this.rows = [...next.values()];
    return changed;
  }

  filter(query, filter) {
    if (!query && filter === 'all') return this.rows;
    return this.rows.filter(row => (filter === 'all' || row.state === filter) && row.search.includes(query));
  }
}

function text(node, value) {
  if (node.textContent !== value) node.textContent = value;
}

function availability(button, disabled, title) {
  if (!button) return;
  if (button.disabled !== disabled) button.disabled = disabled;
  if (button.title !== title) button.title = title;
}

function firstVisible(offsets, y) {
  let lo = 0, hi = offsets.length - 1;
  while (lo + 1 < hi) {
    const mid = (lo + hi) >>> 1;
    if (offsets[mid] <= y) lo = mid;
    else hi = mid;
  }
  return lo;
}

// Each mounted card keeps its natural height. Spacers include the omitted
// inter-card gaps. The list itself remains the only scrolling region.
export function createRuleList({ state, catalogNotice, resourceMessage, visible }) {
  const $ = id => document.getElementById(id);
  const list = $('rules-list'), search = $('rule-search'), filter = $('rule-filter');
  const model = new RuleProjection(), template = document.createElement('template');
  const mounted = new Map(), estimates = new Map(), gaps = [];
  let rows = [], offsets = [0], query = '', mode = '', composing = false;
  let empty = '', controls, env, width, gap = 10, average = 230, pending = 0;
  let virtual = false, enabled = false, observing = false;
  const shape = row => {
    const r = row.rule;
    return [row.state, !!r.retry_at, !!r.timer_wait_reason, !!r.upstream_error_actions, !!r.last_scope_dispatch].join('/');
  };
  function resetOffsets() {
    offsets = new Float64Array(rows.length + 1);
    for (let i = 0; i < rows.length; i++) {
      const row = rows[i];
      const size = row.measuredWidth === width && row.measuredEnv === env ? row.height : estimates.get(shape(row));
      offsets[i+1] = offsets[i] + (size || average) + gap;
    }
  }
  function measure() {
    let changed = false, sum = 0;
    const samples = [];
    for (const entry of mounted.values()) {
      const height = entry.node.getBoundingClientRect().height;
      if (!height) continue;
      sum += height;
      samples.push([entry.row, height]);
    }
    if (!samples.length) return false;
    const fallback = sum / samples.length;
    if (!estimates.size) { average = fallback; changed = true; }
    for (const [row, height] of samples) {
      if (row.measuredWidth !== width || row.measuredEnv !== env || row.height !== height) {
        row.measuredWidth = width;
        row.measuredEnv = env;
        row.height = height;
        changed = true;
      }
      if (!estimates.has(shape(row))) estimates.set(shape(row), height);
    }
    return changed;
  }
  function spacer(index, size) {
    if (!gaps[index]) {
      const node = document.createElement('div');
      node.setAttribute('aria-hidden', 'true');
      node.style.flex = 'none';
      gaps[index] = node;
    }
    const node = gaps[index], height = Math.max(0, size - gap) + 'px';
    if (node.style.height !== height) node.style.height = height;
    return node;
  }
  function card(row, position) {
    const prior = mounted.get(row.id);
    const saving = state.busy.has('rule-timer:' + row.id), selected = state.scopeRule === row.id;
    const changed = prior?.row !== row || prior.env !== env || prior.saving !== saving || prior.selected !== selected;
    let node = prior?.node;
    if (changed) {
      template.innerHTML = renderRuleRows([row.rule], state.targets, controls);
      const next = template.content.firstElementChild;
      if (node) patchElement(node, next);
      else node = next;
      availability(node.querySelector('[data-rule-edit]'), !state.connected || !!controls.note ||
        row.rule.status === 'deleting' || !!row.rule.deletion_command_id, controls.note);
      mounted.set(row.id, { row, node, env, saving, selected });
    }
    if (virtual) {
      if (node.getAttribute('aria-posinset') !== String(position + 1)) node.setAttribute('aria-posinset', position + 1);
      if (node.getAttribute('aria-setsize') !== String(rows.length)) node.setAttribute('aria-setsize', rows.length);
    } else if (node.hasAttribute('aria-setsize')) {
      node.removeAttribute('aria-posinset');
      node.removeAttribute('aria-setsize');
    }
    return node;
  }
  function draw(top = list.scrollTop, adjust = true) {
    if (!rows.length || !enabled) return;
    const active = list.contains(document.activeElement) ? document.activeElement : null;
    const anchor = virtual ? firstVisible(offsets, top) : 0;
    const start = Math.max(0, anchor - overscan);
    const end = virtual ? Math.min(rows.length, firstVisible(offsets, top + list.clientHeight) + overscan + 1) : rows.length;
    const indices = [];
    for (let i = start; i < end; i++) indices.push(i);
    // Modal openers and keyboard focus must survive distant wheel / scrollbar jumps.
    for (const control of [active, state.editor?.opener]) {
      const key = control?.closest('.quality-rule')?.dataset.key;
      if (!key) continue;
      const i = rows.indexOf(model.byId.get(key.slice(5)));
      if (i >= 0 && !indices.includes(i)) indices.push(i);
    }
    indices.sort((a,b) => a-b);
    const retain = new Set(indices.map(i => rows[i].id));
    for (const [id, entry] of mounted) if (!retain.has(id)) { entry.node.remove(); mounted.delete(id); }
    let last = 0, used = 0, cursor = list.firstChild;
    function insert(node) { placeNode(list, node, cursor); cursor = node.nextSibling; }
    for (const i of indices) {
      if (last < i) insert(spacer(used++, offsets[i] - offsets[last]));
      insert(card(rows[i], i));
      last = i + 1;
    }
    if (last < rows.length) insert(spacer(used++, offsets[rows.length] - offsets[last]));
    for (let i = used; i < gaps.length; i++) if (gaps[i].parentNode) gaps[i].remove();
    if (virtual && adjust && measure()) {
      const within = top - offsets[anchor];
      resetOffsets();
      draw(offsets[anchor] + within, false);
    } else if (Math.abs(list.scrollTop - top) > 0.5) list.scrollTop = top;
    if (active && active !== document.activeElement && list.contains(active) && !active.matches(':disabled')) active.focus({preventScroll:true});
  }
  function resize() {
    if (!enabled || !virtual || !list.clientWidth) return;
    const currentWidth = list.clientWidth;
    if (width !== currentWidth) {
      width = currentWidth;
      gap = parseFloat(getComputedStyle(list).rowGap) || 0;
      estimates.clear();
    }
    draw();
  }
  const observer = new ResizeObserver(resize);
  function visibility(show) {
    enabled = show;
    if (!show) { cancelAnimationFrame(pending); pending = 0; }
    if (show && !observing) observer.observe(list);
    else if (!show && observing) observer.disconnect();
    observing = show;
  }
  function update() {
    if (pending) { cancelAnimationFrame(pending); pending = 0; }
    if (state.connected && !visible()) { visibility(false); return; }
    visibility(true);
    const newQuery = composing ? query : search.value.trim().toLocaleLowerCase();
    const filtered = newQuery !== query || mode !== filter.value;
    query = newQuery; mode = filter.value;
    const projectionChanged = model.update(state.rules, state.targets);
    const note = catalogNotice();
    const settingsPending = !['ready', 'error'].includes(state.resourceStatus.settings);
    controls = { ...state, note, connected: state.connected && !note, deleteConnected: state.connected,
      officialHost: model.official || state.settings.capabilities?.mode === 'official_observation' };
    const nextEnv = JSON.stringify([note, state.connected, state.targetsFresh, state.resourceStatus.rules,
      controls.officialHost, state.settings.capabilities, state.providerDirectoryVerified]);
    const changedEnv = env !== nextEnv;
    env = nextEnv;
    const ready = state.resourceStatus.rules === 'ready';
    const count = ready || state.rules.length ? String(state.rules.length) : '—';
    let top = list.scrollTop;
    if (changedEnv) estimates.clear();
    if (projectionChanged || filtered) {
      const old = virtual ? firstVisible(offsets, top) : 0;
      const anchor = rows[old]?.id, within = top - offsets[old];
      rows = model.filter(query, mode);
      const wasVirtual = virtual;
      virtual = rows.length > windowThreshold;
      if (wasVirtual !== virtual) {
        list.setAttribute('role', virtual ? 'feed' : 'region');
        list.style.overflowAnchor = virtual ? 'none' : '';
      }
      if (virtual) {
        width = list.clientWidth;
        gap = parseFloat(getComputedStyle(list).rowGap) || 0;
        resetOffsets();
        const at = !filtered && anchor ? rows.indexOf(model.byId.get(anchor)) : -1;
        if (at >= 0) top = offsets[at] + within;
      }
      if (filtered) top = 0;
    }
    if (!rows.length) {
      const message = !state.rules.length && resourceMessage('rules', '检测规则');
      const html = message ? renderQualityEmpty(message) : state.rules.length
        ? renderQualityEmpty('没有匹配的规则', '调整搜索内容或状态筛选。', '<button class="text-button" data-rule-clear>清除筛选</button>')
        : renderRuleRows([], state.targets, controls);
      if (empty !== html) {
        mounted.clear();
        patchView(list, html);
        empty = html;
      }
    } else {
      if (empty) { list.replaceChildren(); empty = ''; }
      draw(top);
    }
    const disable = !state.connected || !ready || !!note || settingsPending;
    const title = note || (!ready && resourceMessage('rules','规则')) || (settingsPending ? '正在读取凭证处置能力' : '');
    availability($('rule-new'), disable, title);
    if (empty) availability(list.querySelector('[data-rule-new]'), disable, title);
    text($('rule-count'), count);
    text($('ops-all-count'), count);
    text($('rule-summary'), count === '—' ? '尚未读取检测规则' : `显示 ${rows.length} / ${count} 条规则`);
    text($('rule-timed-count'), ready ? `定时 ${model.timed}` : '');
    if (!state.connected) visibility(false);
  }

  // Combine arrivals for large lists. Loss of permission is applied synchronously.
  function schedule() {
    if (!enabled || state.rules.length <= windowThreshold || !state.connected || !state.targetsFresh ||
        state.resourceStatus.rules === 'error' || catalogNotice() || state.busy.size) return update();
    if (!pending) pending = requestAnimationFrame(update);
  }
  function scroll() { if (enabled && virtual) draw(); }
  function keyboard(event) {
    if (!virtual || event.altKey || event.metaKey || event.isComposing) return;
    const article = event.target.closest('.quality-rule');
    const at = article ? Number(article.getAttribute('aria-posinset')) - 1 : firstVisible(offsets, list.scrollTop);
    let to;
    if (event.key === 'Home') to = 0;
    else if (event.key === 'End') to = rows.length - 1;
    else if (article && (event.key === 'PageDown' || event.key === 'PageUp')) to = at + (event.key === 'PageDown' ? 1 : -1);
    else if (article && event.key === 'Tab') {
      const buttons = article.querySelectorAll('button:enabled,a[href]');
      if (event.target !== (event.shiftKey ? buttons[0] : buttons[buttons.length-1])) return;
      to = at + (event.shiftKey ? -1 : 1);
      if (mounted.has(rows[to]?.id)) return;
    } else return;
    if (to < 0 || to >= rows.length) return;
    event.preventDefault();
    draw(offsets[to]);
    const children = mounted.get(rows[to].id).node.querySelectorAll('button:enabled,a[href]');
    children[event.key === 'Tab' && event.shiftKey ? children.length-1 : 0].focus({preventScroll:true});
  }
  const listeners = new AbortController(), options = {signal:listeners.signal};
  search.addEventListener('compositionstart', () => { composing = true; }, options);
  search.addEventListener('compositionend', () => { composing = false; update(); }, options);
  search.addEventListener('input', event => { if (!composing && !event.isComposing) update(); }, options);
  filter.addEventListener('change', update, options);
  list.addEventListener('scroll', scroll, { ...options, passive:true });
  list.addEventListener('keydown', keyboard, options);
  list.addEventListener('click', event => {
    if (!pending) return;
    update();
    if (!list.contains(event.target) || event.target.closest('button:disabled')) event.stopImmediatePropagation();
  }, { ...options, capture:true });
  return { update, schedule, visibility, destroy() { visibility(false); listeners.abort(); } };
}
