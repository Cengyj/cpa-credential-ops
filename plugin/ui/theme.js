// Apply the shell theme before CSS or the application modules can paint the page.
(() => {
  const root = document.documentElement;
  const embedded = window !== window.top;
  const storageKey = 'credential-ops:theme';
  const themes = ['light', 'white', 'dark'];
  let localTheme = 'light';
  try {
    const saved = window.localStorage.getItem(storageKey);
    if (themes.includes(saved)) localTheme = saved;
  } catch { /* The current page can still remember a selection. */ }

  root.classList.toggle('embedded', embedded);
  let host;
  if (embedded) {
    try {
      const parentPage = window.parent.document;
      if (parentPage.location.pathname.endsWith('/management.html') || parentPage.title.trim() === 'CLI Proxy API Management Center') {
        host = parentPage;
        root.setAttribute('data-host-tools-checked', '');
      }
    } catch { /* An inaccessible parent keeps the independent theme controls. */ }
  }

  function syncTheme() {
    const hostTheme = host ? (host.documentElement.getAttribute('data-theme') ?? 'light') : null;
    const followsHost = themes.includes(hostTheme);
    root.dataset.theme = followsHost ? hostTheme : localTheme;
    root.dataset.themeSource = followsHost ? 'host' : 'local';
    root.classList.toggle('host-themed', followsHost);
    if (host) root.classList.toggle('host-floating-tools', !!host.querySelector('.floating-actions'));
    if (document.body) {
      document.body.classList.toggle('embedded', embedded);
      document.body.classList.toggle('host-themed', followsHost);
    }
    const selector = document.getElementById('theme-toggle');
    if (selector) {
      selector.value = root.dataset.theme;
      selector.hidden = followsHost;
      selector.disabled = followsHost;
    }
  }

  syncTheme();
  // Start the current route's styles and module graph before body parsing.
  let entry = location.hash.slice(1);
  if (!entry && embedded) {
    try { entry = sessionStorage.getItem('credential-ops:workspace:/v0/management/plugins/credential-ops') || ''; }
    catch { /* A blocked storage area leaves the accounts route active. */ }
  }
  const route = entry.split('?')[0];
  const quality = route === 'manual' || route === 'operations';
  const tasks = route === 'tasks' || route.startsWith('tasks/');
  if (quality || tasks) root.dataset.opening = tasks ? 'tasks' : route;
  function style(name) {
    const node = document.createElement('link');
    node.rel = 'stylesheet';
    node.setAttribute('blocking', 'render');
    if (name === 'accounts.css') {
      node.id = 'account-styles';
      node.addEventListener('error', () => node.remove(), { once: true });
    }
    node.href = new URL('./' + name, location.href).href;
    document.head.append(node);
  }
  style('style.css');
  if (!quality && !tasks) style('accounts.css');

  // Share the exact static graph between deep links and user navigation.
  // A failed hint is removed before import, allowing a later explicit retry.
  const graph = {
    accounts: ['login.js', 'conversion.js', 'account-view.js'],
    oauth: ['login.js'],
    quality: ['evaluation.js', 'view.js', 'manual-commands.js', 'subjects.js', 'rule-list.js', 'rule-reads.js', 'manual-state.js', 'run-state.js', 'directory-index.js'],
    tasks: ['tasks.js', 'run-state.js'],
  };
  const accountGraph = document.querySelector('meta[name="credential-ops-edition"]')?.content === 'host-oauth' ? graph.oauth : graph.accounts;
  const hints = new Map();
  const supported = document.createElement('link').relList.supports?.('modulepreload');
  function hint(name) {
    if (hints.has(name)) return hints.get(name);
    const node = document.createElement('link');
    node.rel = 'modulepreload';
    node.href = new URL('./' + name, location.href).href;
    const ready = new Promise((resolve, reject) => {
      node.addEventListener('load', resolve, { once: true });
      node.addEventListener('error', () => {
        hints.delete(name);
        node.remove();
        reject(Error('工作区资源读取失败，请重新选择此工作区。'));
      }, { once: true });
    });
    hints.set(name, ready);
    document.head.append(node);
    return ready;
  }
  function prepare(page) {
    const names = page === 'tasks' ? graph.tasks : ['manual','operations'].includes(page) ? graph.quality : accountGraph;
    return supported ? Promise.all(names.map(hint)) : Promise.resolve();
  }
  Object.defineProperty(document, Symbol.for('credential-ops:prepare'), {value:prepare});
  prepare(tasks ? 'tasks' : route).catch(() => { /* Navigation can retry failed hints. */ });
  // At interactive the controls exist, even if the application modules are still downloading.
  document.addEventListener('readystatechange', () => {
    syncTheme();
    // Deep links may wait for a route module. Never paint the accounts
    // workbench without its stylesheet or expose an unbound form.
    const page = root.dataset.opening;
    if (page) {
      const panel = document.getElementById('page-' + page);
      panel.inert = true;
      panel.dataset.opening = '';
      panel.classList.remove('hidden');
      if (page === 'manual') panel.dataset.pane = 'setup';
      document.getElementById('page-login').classList.add('hidden');
      const description = document.getElementById('page-description');
      description.dataset.accounts = description.textContent;
      description.textContent = panel.dataset.description;
      document.getElementById('page-crumb').textContent = page === 'tasks'
        ? document.getElementById('tasks-title').textContent
        : document.querySelector('[data-page="' + page + '"]').textContent;
      for (const button of document.querySelectorAll('[data-page]')) {
        button.classList.toggle('active', button.dataset.page === page);
        button.setAttribute('aria-current', button.dataset.page === page ? 'page' : 'false');
      }
      delete root.dataset.opening;
    }
    document.getElementById('theme-toggle').addEventListener('change', event => {
      const selection = event.target.value;
      if (root.dataset.themeSource !== 'local' || !themes.includes(selection)) return;
      localTheme = selection;
      try { window.localStorage.setItem(storageKey, selection); } catch { /* Keep the in-memory selection. */ }
      syncTheme();
    });
  }, { once: true });
  if (host) {
    const observer = new MutationObserver(syncTheme);
    observer.observe(host.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
    window.addEventListener('pagehide', event => { if (!event.persisted) observer.disconnect(); });
    window.addEventListener('pageshow', event => { if (event.persisted) syncTheme(); });
  }
})();
