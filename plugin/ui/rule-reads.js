import { DiscardedRequest } from './client.js';
import { digestCommandBytes } from './commands.js';
import { readDirectory, ruleEntry, unsupportedRuleView } from './workspace.js';

const maximum = 64 * 1024 * 1024, partBytes = 768 * 1024;
const encoder = new TextEncoder();
const invalid = () => { throw Error('规则视图不完整或已失效，请刷新重试。'); };
const check = current => { if (!current()) throw new DiscardedRequest(); };
const bounded = n => Number.isSafeInteger(n) && n >= 0 && n <= 65536;
const id = value => typeof value === 'string' && !!value.trim();
const metadata = ['total','size','digest','orphaned_count'];

// Go compares UTF-8 bytes. Astral characters must sort after the BMP.
function before(a, b) {
  if (!/[\uD800-\uDFFF]/.test(a + b)) return a < b;
  const x = encoder.encode(a), y = encoder.encode(b);
  for (let i = 0; i < Math.min(x.length,y.length); i++) if (x[i] !== y[i]) return x[i] < y[i];
  return x.length < y.length;
}

// These references can be reused after an independent server validation.
// Never let a local command mutate the source of a later conditional read.
function freeze(value) {
  if (value && typeof value === 'object') {
    for (const key of Object.keys(value)) freeze(value[key]);
    Object.freeze(value);
  }
  return value;
}

function validate(doc, first) {
  const items = doc?.items, orphaned = doc?.orphaned_handling;
  if (!Array.isArray(items) || items.length !== first.total || !Array.isArray(orphaned) ||
      orphaned.length !== first.orphaned_count) invalid();
  const members = new Set(), handled = new Set();
  function verify(records, owner) {
    if (!Array.isArray(records)) invalid();
    let previous = '';
    for (const r of records) {
      if (!id(r?.auth_id) || !before(previous,r.auth_id) || handled.has(r.auth_id) ||
          typeof r.can_acknowledge !== 'boolean' || !id(r.state) || typeof r.action_id !== 'string' ||
          r.can_acknowledge && (!id(r.action_id) || r.state !== 'attention') ||
          r.owner_rule_id !== undefined && !id(r.owner_rule_id) ||
          (owner ? r.owner_rule_id !== owner : members.has(r.owner_rule_id) || r.state !== 'attention')) invalid();
      previous = r.auth_id;
      handled.add(previous);
    }
  }
  let last = '';
  for (const rule of items) {
    if (!id(rule?.id) || !before(last,rule.id) || typeof rule.timer_active !== 'boolean' ||
        typeof rule.enabled !== 'boolean' || typeof rule.scheduling_enabled !== 'boolean' ||
        !Number.isSafeInteger(rule.revision) || rule.revision < 0 || typeof rule.status !== 'string') invalid();
    last = rule.id;
    members.add(last);
    if (rule.handling !== undefined) verify(rule.handling, last);
  }
  verify(orphaned);
  if (handled.size > 65536) invalid();
  return Object.freeze({items:freeze(items), orphanedHandling:freeze(orphaned), snapshot:first.snapshot,
    digest:first.digest, total:first.total, size:first.size, orphaned_count:first.orphaned_count});
}

function header(page, first, offset) {
  if (page?.view !== 'rules-v1' || page.offset !== offset || page.items !== undefined || page.orphaned_handling !== undefined ||
      typeof page.snapshot !== 'string' || !/^[a-f0-9]{32}$/.test(page.snapshot) ||
      typeof page.digest !== 'string' || !/^[a-f0-9]{64}$/.test(page.digest) ||
      !bounded(page.total) || !bounded(page.orphaned_count) || !Number.isSafeInteger(page.size) ||
      page.size < 1 || page.size > maximum || page.snapshot !== first.snapshot ||
      metadata.some(key => page[key] !== first[key])) invalid();
}

async function consume(first, get, current, prior) {
  header(first,first,0);
  if (prior?.snapshot === first.snapshot) invalid();
  if (first.same_as !== undefined) {
    if (!prior?.snapshot || first.same_as !== prior.snapshot || first.part !== undefined ||
        metadata.some(key => prior[key] !== first[key])) invalid();
    return Object.freeze({...prior,snapshot:first.snapshot});
  }
  let offset = 0, page = first;
  const parts = [];
  for (;;) {
    if (page.same_as !== undefined || typeof page.part !== 'string' || !page.part.length || page.part.length > partBytes) invalid();
    const chunk = encoder.encode(page.part);
    offset += chunk.length;
    if (chunk.length > partBytes || offset > first.size || offset < first.size && chunk.length < partBytes - 3) invalid();
    parts.push(page.part);
    if (offset === first.size) {
      const text = parts.join('');
      const digest = await digestCommandBytes(parts.length === 1 ? chunk : encoder.encode(text));
      check(current);
      if (first.digest !== digest) invalid();
      return validate(JSON.parse(text),first);
    }
    page = await get(`/rules?limit=100&offset=${offset}&view=rules-v1&snapshot=${first.snapshot}`);
    check(current);
    header(page,first,offset);
  }
}

// Older services may ignore view. Never combine those pages with a negotiated
// response. The old endpoint cannot detect same-count inter-page edits.
async function legacy(first, get, current) {
  let pending = first, orphans, width, last;
  return readDirectory('/rules','id', async path => {
    const page = pending ?? await get(path);
    pending = null;
    check(current);
    if (!page || ['view','part','same_as','digest','size','orphaned_count'].some(k => k in page) ||
        !Array.isArray(page.items) || page.orphaned_handling !== undefined && !Array.isArray(page.orphaned_handling)) invalid();
    const signature = JSON.stringify(page.orphaned_handling || []);
    if (orphans !== undefined && (signature !== orphans || width !== page.limit)) invalid();
    orphans = signature;
    width = page.limit;
    // The standard legacy page declares its width and returns sorted IDs.
    if (width === 100 && page.offset !== undefined && page.orphaned_handling !== undefined) {
      if (page.items.length !== Math.min(width,page.total-page.offset)) invalid();
      for (const r of page.items) {
        if (!id(r?.id) || last && !before(last, r.id)) invalid();
        last = r.id;
      }
    }
    return page;
  },false,current);
}

export async function readRules(get, current = () => true, prior) {
  for (let attempt = 0; ; attempt++) {
    check(current);
    const basis = !attempt && prior?.snapshot ? prior : undefined;
    let first;
    try {
      try {
        first = await get(ruleEntry + (basis ? '&basis=' + basis.snapshot : ''));
      } catch (error) {
        if (attempt || !unsupportedRuleView(error)) throw error;
        check(current);
        return legacy(null,get,current);
      }
      check(current);
      if (!attempt && first?.view === undefined && Array.isArray(first?.items)) return legacy(first,get,current);
      return await consume(first,get,current,basis);
    } catch (error) {
      check(current);
      if (attempt || error.status !== 409 || error.code !== 'snapshot_expired') throw error;
    }
  }
}
