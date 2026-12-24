// Light, dark, or whatever the device uses (the default). Loaded in the head,
// without defer, so that the page is never drawn in the wrong theme first.
(() => {
  const key = 'netration-theme';
  const root = document.documentElement;
  const saved = () => {
    try { return localStorage.getItem(key) || 'system'; } catch { return 'system'; }
  };
  const apply = (theme) => {
    if (theme === 'light' || theme === 'dark') root.dataset.theme = theme;
    else delete root.dataset.theme;
    for (const b of document.querySelectorAll('.theme button')) b.setAttribute('aria-pressed', String(b.value === theme));
  };
  apply(saved());
  document.addEventListener('DOMContentLoaded', () => {
    for (const group of document.querySelectorAll('.theme')) {
      group.hidden = false; // the buttons do nothing without this script
      group.addEventListener('click', (e) => {
        const button = e.target.closest('button');
        if (!button) return;
        try { localStorage.setItem(key, button.value); } catch { /* lasts for this page only */ }
        apply(button.value);
      });
    }
    apply(saved());
  });
  // Keep other open tabs in step.
  addEventListener('storage', (e) => { if (e.key === key) apply(saved()); });
})();
