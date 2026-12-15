// Only complete display snapshots are registered. Navigation and identity changes
// replace the array; a stale index cannot attach itself to another generation.
const projections = new WeakMap();
export const targetID = target => target.auth_id || target.id;

export function indexTargets(rows) {
  const byId = new Map();
  for (const row of rows) {
    const id = row?.auth_id;
    if (typeof id !== 'string' || !id.trim() || byId.has(id)) throw Error('目录包含空标识或重复的对象。');
    byId.set(id, row);
  }
  projections.set(rows, { byId });
  return rows;
}

export function targetByID(rows, id) {
  if (!id) return;
  const index = projections.get(rows);
  return index ? index.byId.get(id) : rows.find(row => targetID(row) === id);
}

// Scope labels retain the first verified member. The editor excludes the
// entire group if any member cannot be classified, including legacy rows.
export function targetGroups(rows, classify) {
  const index = projections.get(rows);
  if (index?.groups) return index.groups;
  const first = new Map(), complete = new Map(), incomplete = new Set();
  for (const row of rows) {
    const id = row.provider_group_id;
    if (!id) continue;
    if (classify(row) !== 'provider') { incomplete.add(id); continue; }
    if (!first.has(id)) {
      first.set(id, row);
      complete.set(id, { name: row.provider_name || id, targets: [] });
    }
    complete.get(id).targets.push(row);
  }
  for (const id of incomplete) complete.delete(id);
  const groups = { first: id => first.get(id), complete: () => complete.entries() };
  if (index) index.groups = groups;
  return groups;
}

export function holdsPause(rule, rows) {
  if (rule.status === 'awaiting_release' || rule.action_id || rule.blocked_auth_id) return true;
  const c = rule.config || rule;
  const byId = projections.get(rows)?.byId;
  const paused = id => !!id && !!(byId ? byId.get(id) : targetByID(rows, id))?.quality_paused;
  return paused(c.auth_id) || paused(c.control_auth_id) || (c.judge?.mode === 'llm' && paused(c.judge.auth_id));
}
