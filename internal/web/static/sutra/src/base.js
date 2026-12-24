// Shared plumbing for the Sutra custom elements.

export const sheet = new CSSStyleSheet();
sheet.replaceSync(`
  :host { display: block; font-family: var(--su-font, 'IBM Plex Sans', system-ui, sans-serif);
          color: var(--su-text); font-size: 1rem; line-height: 1.5; }
  :host([hidden]) { display: none; }
  * { box-sizing: border-box; border-radius: 0 !important; box-shadow: none !important; }
  button, input, select, textarea { font: inherit; color: inherit; margin: 0; min-width: 0; max-width: 100%; }
  button { min-width: 48px; min-height: 48px; padding: 0 16px; border: 1px solid transparent;
           background: transparent; cursor: pointer; text-align: start; }
  button:disabled { cursor: default; color: var(--su-border-strong); }
  button.quiet:hover:not(:disabled), .row:hover { background: var(--su-layer-raised); }
  :focus-visible { outline: 2px solid var(--su-focus); outline-offset: -2px; }
  input:not([type=checkbox], [type=radio], [type=range]), select, textarea {
    width: 100%; min-height: 48px; padding: 8px 16px; background: var(--su-layer-raised);
    border: 0; border-bottom: 1px solid var(--su-border-strong); }
  /* Native radios, checkboxes and ranges are round, so they are redrawn. */
  input[type=checkbox], input[type=radio] { appearance: none; flex: none; display: inline-grid; place-content: center;
    width: 20px; height: 20px; border: 2px solid var(--su-border-strong); background: transparent; }
  input[type=checkbox]:checked { border-color: var(--su-accent); background: var(--su-accent); }
  input[type=checkbox]:checked::before { content: '✓'; color: var(--su-on-accent); font-size: 14px; line-height: 1; }
  input[type=radio]:checked { border-color: var(--su-accent); }
  input[type=radio]:checked::before { content: ''; width: 10px; height: 10px; background: var(--su-accent); }
  input[type=range] { appearance: none; width: 100%; height: 48px; background: transparent; }
  input[type=range]::-webkit-slider-runnable-track { height: 2px; background: var(--su-border); }
  input[type=range]::-webkit-slider-thumb { appearance: none; width: 8px; height: 24px; margin-top: -11px; background: var(--su-accent); border: 0; border-radius: 0; }
  input[type=range]::-moz-range-track { height: 2px; background: var(--su-border); }
  input[type=range]::-moz-range-thumb { width: 8px; height: 24px; background: var(--su-accent); border: 0; border-radius: 0; }
  .caption { font-size: .75rem; color: var(--su-text-subtle); }
  .error { font-size: .75rem; color: var(--su-negative); }
  .row { display: flex; align-items: center; gap: 12px; width: 100%; min-height: 48px; padding: 0 16px; }
  .panel { background: var(--su-layer); border: 1px solid var(--su-border-strong); }
  .inline { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
  .sr { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
  @media (prefers-reduced-motion: reduce) { * { animation: none !important; transition: none !important; } }
`);

/** Escapes text for use in markup. All attribute and data values go through it. */
export const esc = (v) =>
  String(v ?? '').replace(/[&<>"']/g, (c) => `&#${c.charCodeAt(0)};`);

/** Parses a JSON attribute, falling back when it is absent or malformed. */
export function json(el, name, fallback) {
  try {
    return JSON.parse(el.getAttribute(name)) ?? fallback;
  } catch {
    return fallback;
  }
}

export class SuElement extends HTMLElement {
  static styles = '';

  constructor() {
    super();
    const root = this.attachShadow({ mode: 'open', delegatesFocus: false });
    const own = new CSSStyleSheet();
    own.replaceSync(this.constructor.styles);
    root.adoptedStyleSheets = [sheet, own];
  }

  connectedCallback() {
    this.update();
  }

  attributeChangedCallback(_, before, after) {
    if (before !== after && this.isConnected) this.update();
  }

  /** Re-renders, keeping focus on the control with the same data-key. */
  update() {
    const key = this.shadowRoot.activeElement?.dataset.key;
    this.shadowRoot.innerHTML = this.render();
    this.wire(this.shadowRoot);
    if (key) this.shadowRoot.querySelector(`[data-key="${CSS.escape(key)}"]`)?.focus();
  }

  render() {
    return '<slot></slot>';
  }

  wire() {}

  emit(name, detail) {
    this.dispatchEvent(new CustomEvent(name, { detail, bubbles: true, composed: true }));
  }

  $(selector) {
    return this.shadowRoot.querySelector(selector);
  }

  $$(selector) {
    return [...this.shadowRoot.querySelectorAll(selector)];
  }
}

/** Base for controls that take part in native forms. */
export class SuControl extends SuElement {
  static formAssociated = true;

  constructor() {
    super();
    this.internals = this.attachInternals();
  }

  get value() {
    return this._value ?? this.getAttribute('value') ?? '';
  }

  set value(v) {
    this._value = String(v);
    if (this.isConnected) this.update();
    this.commit();
  }

  connectedCallback() {
    super.connectedCallback();
    this.commit();
  }

  formResetCallback() {
    this._value = undefined;
    this.update();
    this.commit();
  }

  commit() {
    this.internals.setFormValue(this.value);
    const missing = this.hasAttribute('required') && !this.value;
    this.internals.setValidity(
      missing ? { valueMissing: true } : {},
      missing ? 'Please fill in this field' : '',
      this.$('input, select, textarea') ?? undefined,
    );
  }

  /** Records a value the user chose, without re-rendering. */
  choose(v) {
    this._value = String(v);
    this.commit();
    this.emit('su-change', { value: this.value });
  }
}

export const define = (name, cls, observed = []) => {
  cls.observedAttributes = observed;
  customElements.define(name, cls);
};

/** `label`, control, then helper or error text. */
export function field(el, control) {
  const error = el.getAttribute('error');
  const note = error ?? el.getAttribute('helper');
  return `<label class="caption" for="c">${esc(el.getAttribute('label'))}</label>${control}
    ${note ? `<div id="n" class="${error ? 'error' : 'caption'}" ${error ? 'role="alert"' : ''}>${esc(note)}</div>` : ''}`;
}

export const describe = (el) =>
  `${el.hasAttribute('error') || el.hasAttribute('helper') ? 'aria-describedby="n"' : ''}
   ${el.hasAttribute('error') ? 'aria-invalid="true"' : ''}
   ${el.hasAttribute('disabled') ? 'disabled' : ''}
   ${el.hasAttribute('required') ? 'required' : ''}`;
