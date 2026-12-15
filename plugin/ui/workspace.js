import { DiscardedRequest } from './client.js';

// Two consumers can use the same authenticated first page: browser admission and
// the workspace projection. Only keep it within the current navigation and key.
export class WorkspaceAdmission {
  constructor(page, path, read, current = () => true) {
    this.page = page;
    this.path = path;
    this.response = read(path);
    // A failed negotiation is not proof of access. Verify the ordinary
    // page independently, retaining both responses for the protocol reader.
    this.verified = path !== ruleEntry ? this.response : this.response.catch(error => {
      if (!unsupportedRuleView(error) || !current()) throw error;
      this.fallback = new WorkspaceAdmission(page,legacyRuleEntry,read);
      return this.fallback.response;
    });
  }

  take(page, path) {
    if (this.page !== page || this.path !== path) return this.fallback?.take(page,path);
    const response = this.response;
    this.path = '';
    this.verified = this.response = null;
    return response;
  }
}

const legacyRuleEntry = '/rules?limit=100&offset=0';
export const ruleEntry = legacyRuleEntry + '&view=rules-v1';
export const unsupportedRuleView = error => error?.status === 422 && ['unsupported','unsupported_view'].includes(error.code);
export const targetEntry = '/targets?limit=100&offset=0&view=catalog-v1';

// Limit actual target reads across overlapping traversals in this document.
// Queued work rechecks its owner at dispatch. Never abort a shared GET.
const targetLimit = 4, pendingPages = [];
let targetActive = 0;
function requestPage(get, url, current) {
  return new Promise((resolve,reject) => {
    function run(queued = true) {
      if (queued && !current()) { reject(new DiscardedRequest()); return false; }
      targetActive++;
      (async () => {
        try { resolve(await get(url)); }
        catch (error) { reject(error); }
        finally {
          targetActive--;
          while (pendingPages.length && targetActive < targetLimit && !pendingPages.shift()()) { /* Drain stale waiters. */ }
        }
      })();
      return true;
    }
    if (targetActive < targetLimit) run(false);
    else pendingPages.push(run);
  });
}

function sameValue(a,b) {
  if (a === b) return true;
  if (!a || !b || typeof a !== 'object' || typeof b !== 'object' || Array.isArray(a) !== Array.isArray(b)) return false;
  const keys = Object.keys(a);
  return keys.length === Object.keys(b).length && keys.every(key => Object.hasOwn(b,key) && sameValue(a[key],b[key]));
}

function addRows(rows,key,seen) {
  for (const row of rows) {
    const id = row?.[key];
    if (typeof id !== 'string' || !id.trim() || seen.has(id)) throw Error('目录包含空标识或重复的对象。');
    seen.add(id);
  }
}

function plainPage(page) {
  return page && page.view === undefined && page.catalog === undefined && page.same_as === undefined &&
    page.ordinal === undefined && page.target === undefined && Array.isArray(page.items);
}

// A few older hosts only report a negative provider status on one page.
// Keep that restriction across omissions. Never infer a positive result
// across an explicit change in authority or a missing positive assertion.
function sameTargetEvidence(first, page, pinned) {
  const verified = page.provider_directory_verified, prior = first.provider_directory_verified;
  return (verified === prior || !pinned && verified !== true && prior !== true) &&
    (page.offset === undefined) === (first.offset === undefined) && page.limit === first.limit &&
    page.manual_binding_version === first.manual_binding_version &&
    page.provider_directory_reason === first.provider_directory_reason &&
    sameValue(page.capabilities,first.capabilities);
}

async function readPinnedTargets(first, get, current, seen) {
  const {snapshot,total,limit} = first;
  const pages = [first.items];
  let next = limit, stopped = false;
  const valid = () => !stopped && current();
  async function lane() {
    try {
      while (next < total && valid()) {
        const offset = next;
        next += limit;
        const query = new URLSearchParams({limit:String(limit),offset:String(offset),snapshot});
        const page = await requestPage(get, '/targets?' + query, valid);
        if (!valid()) throw new DiscardedRequest();
        if (!plainPage(page) || page.snapshot !== snapshot || page.total !== total || page.offset !== offset ||
            page.items.length !== Math.min(limit,total-offset) || !sameTargetEvidence(first,page,true)) throw Error('读取期间目录已变化。');
        addRows(page.items,'auth_id',seen);
        pages[offset / limit] = page.items;
      }
    } catch (error) {
      stopped = true;
      throw error;
    }
  }
  await Promise.all(Array.from({length:Math.min(targetLimit,Math.ceil(total / limit)-1)},lane));
  if (!current()) throw new DiscardedRequest();
  if (seen.size !== total || pages.length !== Math.ceil(total / limit)) throw Error('目录读取不完整。');
  const items = [];
  for (const rows of pages) items.push(...rows);
  return {items,total,providerDirectoryVerified:first.provider_directory_verified,
    manualBindingVersion:first.manual_binding_version,orphanedHandling:[]};
}

// A catalog represents the entire ordered display projection. It is never
// merged with a partial page or an older provider inventory.
function decodeCatalog(page, prior, ordinal) {
  const invalid = () => { throw Error('凭证目录快照不完整，请刷新重试。'); };
  const token = page.snapshot;
  if (page.view !== 'catalog-v1' || typeof token !== 'string' || !/^[a-f0-9]{32}$/.test(token) || page.offset !== 0 ||
      !Number.isSafeInteger(page.total) || page.total <= 100 || page.total > 8192 || page.items !== undefined ||
      typeof page.provider_directory_verified !== 'boolean' || page.manual_binding_version !== 1) invalid();
  let items;
  if (page.same_as !== undefined) {
    const row = page.target, old = prior?.items[ordinal];
    if (page.catalog !== undefined || !old || !row || prior.snapshot !== page.same_as || page.same_as === token ||
        page.ordinal !== ordinal || prior.items.length !== page.total ||
        prior.providerDirectoryVerified !== page.provider_directory_verified ||
        prior.providerDirectoryReason !== page.provider_directory_reason ||
        prior.manualBindingVersion !== page.manual_binding_version || !sameValue(prior.capabilities,page.capabilities) ||
        !sameValue({...row,email:row.email ?? ''},old)) invalid();
    items = prior.items.slice();
    items[ordinal] = {...row,email:row.email ?? ''};
  } else {
    if (page.ordinal !== undefined || page.target !== undefined) invalid();
    const {entries,profiles} = page.catalog || {};
    if (!Array.isArray(entries) || entries.length !== page.total || !Array.isArray(profiles) ||
        !profiles.length || profiles.length > 512 || profiles.some(row =>
          !row || typeof row !== 'object' || Array.isArray(row) || row.auth_id || row.auth_index || row.email || row.identity_version)) invalid();
    const seen = new Set();
    items = entries.map(entry => {
      if (!entry || !Number.isInteger(entry.p) || entry.p < 0 || entry.p >= profiles.length ||
        typeof entry.id !== 'string' || !entry.id.trim() || seen.has(entry.id) ||
        typeof entry.i !== 'string' || typeof entry.v !== 'string' || typeof entry.e !== 'string') invalid();
      seen.add(entry.id);
      return { ...profiles[entry.p], auth_id:entry.id, auth_index:entry.i, identity_version:entry.v, email:entry.e };
    });
  }
  return {items, snapshot:token, total:page.total, capabilities:page.capabilities, providerDirectoryVerified:page.provider_directory_verified,
    providerDirectoryReason:page.provider_directory_reason, manualBindingVersion:page.manual_binding_version, orphanedHandling:[]};
}

export async function readDirectory(path, key, getPage, fresh, current = () => true, projection) {
  // An expired snapshot may be reopened once from offset zero.
  for (let attempt = 0; ; attempt++) {
    if (attempt && !current()) throw new DiscardedRequest();
    try { return await readPages(path, key, getPage, fresh, current, attempt ? undefined : projection); }
    catch (error) {
      if (path !== '/targets' || error.status !== 409 || error.code && error.code !== 'snapshot_expired' || attempt > 0) throw error;
    }
  }
}

async function readPages(path, key, getPage, fresh, current, projection) {
  const items = [], seen = new Set();
  let total, first, snapshot, manualBindingVersion, providerDirectoryVerified = true, orphanedHandling = [];
  for (;;) {
    const query = new URLSearchParams({ limit: '100', offset: String(items.length) });
    if (snapshot) query.set('snapshot', snapshot);
    else if (fresh && path === '/targets') query.set('fresh', '1');
    const compact = projection && path === '/targets' && total === undefined;
    let ordinal = -1;
    if (compact) {
      query.set('view', 'catalog-v1');
      if (fresh && projection.prior?.snapshot && projection.selected) {
        ordinal = projection.prior.items.findIndex(item => item.auth_id === projection.selected);
        if (ordinal >= 0) {
          query.set('basis', projection.prior.snapshot);
          query.set('ordinal', String(ordinal));
        }
      }
    }
    const url = path + '?' + query;
    const page = path === '/targets' ? await requestPage(getPage,url,current) : await getPage(url);
    if (!current()) throw new DiscardedRequest();
    if (compact && page?.view === 'catalog-v1') return decodeCatalog(page, projection.prior, ordinal);
    if (!plainPage(page)) throw Error('目录返回无效快照。');
    if (!Number.isSafeInteger(page.total) || page.total < 0 ||
        page.items.length > 100 || page.offset !== undefined && page.offset !== items.length ||
        page.snapshot !== undefined && (typeof page.snapshot !== 'string' || !page.snapshot.trim()) ||
        page.provider_directory_verified !== undefined && typeof page.provider_directory_verified !== 'boolean') throw Error('目录返回无效分页数据。');
    if (total === undefined) {
      first = page;
      total = page.total;
      snapshot = page.snapshot;
      manualBindingVersion = page.manual_binding_version;
      if (path === '/rules') {
        if (page.orphaned_handling !== undefined && !Array.isArray(page.orphaned_handling)) throw Error('处置目录格式无效。');
        orphanedHandling = page.orphaned_handling || [];
      }
    } else if (total !== page.total || snapshot !== page.snapshot || manualBindingVersion !== page.manual_binding_version ||
        path === '/targets' && !sameTargetEvidence(first,page,false)) throw Error('读取期间目录已变化。');
    providerDirectoryVerified &&= page.provider_directory_verified !== false;
    addRows(page.items,key,seen);
    if (!items.length && path === '/targets' && key === 'auth_id' && page.offset === 0 && page.limit === 100 &&
        page.items.length === page.limit && page.total > page.limit && typeof page.provider_directory_verified === 'boolean' &&
        snapshot && /^[a-zA-Z0-9._~-]{1,128}$/.test(snapshot)) {
      return readPinnedTargets(page,getPage,current,seen);
    }
    items.push(...page.items);
    if (items.length === total) return { items, total, providerDirectoryVerified, orphanedHandling, manualBindingVersion };
    if (!page.items.length || items.length > total) throw Error('目录读取不完整。');
    if (!current()) throw new DiscardedRequest();
  }
}

// Browser storage holds access material and the recovery intent for the single
// initial setup. It never supplies a backend revision or verifies CPA access.
export class BrowserAuthorization {
  constructor(prefix, storage = () => window.localStorage, clock = Date.now, random = Math.random) {
    this.keyName = 'credential-ops:management-key:' + prefix;
    this.intentName = 'credential-ops:connection-migration:' + prefix;
    this.revisionName = 'credential-ops:connection-revision:' + prefix;
    this.storage = storage;
    this.clock = clock;
    this.random = random;
    this.localIntent = null;
  }

  savedKey() {
    try { return this.storage().getItem(this.keyName)?.trim() || ''; }
    catch { return null; }
  }

  open(key, restoring) {
    return { key, restoring, expectedStorage: this.savedKey() };
  }

  changed(access, switchKey) {
    const key = this.savedKey();
    if (key === null || key === (access?.expectedStorage || '')) return false;
    switchKey(key);
    return true;
  }

  verified(access) {
    if (!access.restoring) this.remember(access, access.key);
  }

  remember(access, key) {
    access.key = key;
    try {
      this.storage().setItem(this.keyName, key);
      access.expectedStorage = key;
      return true;
    } catch {
      access.expectedStorage = this.savedKey();
      return false;
    }
  }

  forget(expected) {
    try {
      const storage = this.storage();
      if (expected === undefined || storage.getItem(this.keyName) === expected) storage.removeItem(this.keyName);
      return true;
    } catch { return false; }
  }

  notifyRevision(revision) {
    try { this.storage().setItem(this.revisionName, String(revision)); }
    catch { /* A later official GET still returns the durable state. */ }
  }

  storageEvent(name, onIdentity, onRevision) {
    if (name === null || name === this.keyName) onIdentity();
    if (name === this.revisionName) onRevision();
  }

  setupPlan(access, backend, first) {
    let previous = this.localIntent;
    try {
      const record = this.storage().getItem(this.intentName);
      if (record) previous = JSON.parse(record);
    } catch { /* Storage may be disabled or contain an obsolete record. */ }
    if (previous?.retryAt && previous.revision === backend.revision && (backend.can_migrate || backend.state === 'invalid')) {
      return this.clock() < previous.retryAt ? { retryAt: previous.retryAt } : { command: previous };
    }
    if (first && !access.restoring && (backend.can_migrate || backend.state === 'invalid')) return { command: { revision: backend.revision, mode: 'configure' } };
    if (first && access.restoring && backend.can_migrate && !previous) return { command: { revision: backend.revision, mode: 'migrate' } };
    return {};
  }

  rememberIntent(intent) {
    this.localIntent = intent;
    try { this.storage().setItem(this.intentName, JSON.stringify(intent)); }
    catch { /* In-page reconciliation still has the original intent. */ }
  }

  retrySetup(setup, error) {
    const prewrite = setup && !error.outcomeUnknown && error.source === 'backend_management' &&
      ['management_network', 'management_unavailable', 'management_restricted', 'management_temporarily_banned', 'management_rate_limited'].includes(error.code);
    if (!prewrite) return 0;
    const attempts = Math.min((setup.attempts || 0) + 1, 6);
    const minimum = ['management_network', 'management_unavailable'].includes(error.code) ? 2000 : 30000;
    const delay = Math.min(120000, minimum * 2 ** (attempts - 1)) * (1 + this.random() * 0.25);
    const retryAt = this.clock() + Math.max(error.retryAfterMs || 0, delay);
    this.rememberIntent({ revision: setup.revision, mode: setup.mode, attempts, retryAt });
    return retryAt;
  }
}

export function parseWorkspaceRoute(hash = '') {
  const raw = hash.replace(/^#/, '');
  if (raw.startsWith('tasks/')) {
    try { return { page: 'tasks', ref: decodeURIComponent(raw.slice(6)), query: new URLSearchParams() }; }
    catch { return { page: 'tasks', ref: '', query: new URLSearchParams() }; }
  }
  const at = raw.indexOf('?'), page = at < 0 ? raw : raw.slice(0, at);
  return { page: ['login', 'manual', 'operations', 'tasks'].includes(page) ? page : 'login', ref: '',
    query: new URLSearchParams(at < 0 ? '' : raw.slice(at + 1)) };
}
