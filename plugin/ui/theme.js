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
  // At interactive the controls exist, even if the application modules are still downloading.
  document.addEventListener('readystatechange', () => {
    syncTheme();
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
