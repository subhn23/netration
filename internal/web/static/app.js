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
