import './sutra/src/index.js';

// The dashboard reloads itself while it is being looked at and left alone.
if (document.body.dataset.refresh) {
  setInterval(() => {
    if (!document.hidden && !document.querySelector('details[open]')) location.reload();
  }, Number(document.body.dataset.refresh) * 1000);
}

// A dropdown drawn by the page rather than the browser: Sutra's searchable
// list, with the search box out of sight when there are only a few choices.
const Select = customElements.get('su-search-select');
class Dropdown extends Select {
  static styles = `${Select.styles}
    :host { position: relative; }
    .trigger { min-height: 48px; }
    .panel { position: absolute; z-index: 20; inset-inline: 0; background: var(--su-layer); }
    :host([inflow]) .panel { position: static; }
    :host([short]) input[role=combobox] { position: absolute; opacity: 0; width: 1px; height: 1px; min-height: 0; padding: 0; }`;
  connectedCallback() {
    this.toggleAttribute('short', JSON.parse(this.getAttribute('options') || '[]').length <= 7);
    super.connectedCallback();
  }
}
Dropdown.observedAttributes = ['label', 'options', 'value'];
customElements.define('nr-select', Dropdown);

document.querySelectorAll('.swatches input').forEach((swatch) => {
  swatch.addEventListener('change', () => {
    const own = document.querySelector('su-text-field[name=custom]');
    if (own) own.value = '';
  });
});

// Hand an encrypted backup to the phone's share sheet.
const share = document.querySelector('.share-backup');
if (share && navigator.canShare?.({ files: [new File(['x'], 'x.txt', { type: 'text/plain' })] })) {
  let file;
  share.hidden = false;
  share.addEventListener('click', async () => {
    try {
      if (!file) {
        const res = await fetch('/admin/backups/download', { method: 'POST' });
        if (!res.ok) throw new Error(await res.text());
        const name = /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition'))[1];
        file = new File([await res.blob()], name, { type: 'text/plain' });
      }
      await navigator.share({ files: [file] });
    } catch (err) {
      // Preparing the file can take longer than the browser allows after a tap.
      if (file && err.name === 'NotAllowedError') share.textContent = 'Tap again to share';
      else if (err.name !== 'AbortError') share.textContent = 'Sharing failed. Download instead.';
    }
  });
}

// Tick or clear every row of a table at once.
document.querySelectorAll('.tick-all').forEach((all) => {
  all.addEventListener('change', () => {
    all.closest('form').querySelectorAll('input[name=domain]').forEach((box) => { box.checked = all.checked; });
  });
});

// On a narrow screen each row is shown as a block, so every cell needs to carry
// its column's name.
document.querySelectorAll('.scroll > table, table.wide').forEach((table) => {
  const names = [...table.querySelectorAll('th')].map((th) => th.textContent.trim());
  if (!names.length) return;
  table.classList.add('stack-rows');
  table.querySelectorAll('tr').forEach((row) => {
    row.querySelectorAll(':scope > td').forEach((cell, i) => { if (names[i] && cell.colSpan === 1) cell.dataset.label = names[i]; });
  });
});
