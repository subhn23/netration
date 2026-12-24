import { SuElement, define, esc, json } from './base.js';
import { arrows } from './navigation.js';

class Popover extends SuElement {
  static styles = `:host { display: inline-block; position: relative; } .panel { position: absolute; inset-inline-start: 0; top: 100%; z-index: 10; width: max-content; max-width: min(320px, 90vw); padding: 12px; }`;
  get open() {
    return !!this._open;
  }
  render() {
    return `<slot name="trigger"></slot><div class="panel" part="panel" ${this.open ? '' : 'hidden'}><slot></slot></div>`;
  }
  trigger() {
    return this.querySelector('[slot=trigger]');
  }
  set(open) {
    if (open === this.open) return;
    this._open = open;
    this.$('.panel').hidden = !open;
    this.trigger()?.setAttribute('data-open', open);
    this.emit('su-toggle', { open });
  }
  close() {
    const inside = this.contains(document.activeElement) || this.shadowRoot.activeElement;
    this.set(false);
    if (inside) this.trigger()?.focus();
  }
  connectedCallback() {
    super.connectedCallback();
    this._outside = (e) => { if (!e.composedPath().includes(this)) this.set(false); };
    document.addEventListener('pointerdown', this._outside);
    if (!this._wired) {
      this._wired = true;
      this.addEventListener('keydown', (e) => { if (e.key === 'Escape' && this.open) { e.stopPropagation(); this.close(); } });
      this.addEventListener('click', (e) => { if (e.composedPath().includes(this.trigger())) this.set(!this.open); });
    }
  }
  disconnectedCallback() {
    document.removeEventListener('pointerdown', this._outside);
  }
}
define('su-popover', Popover);

class Menu extends Popover {
  static styles = `${Popover.styles} .panel { padding: 0; min-width: 240px; } button { width: 100%; }`;
  render() {
    return `<slot name="trigger"></slot><div class="panel" role="menu" ${this.open ? '' : 'hidden'}>
      ${json(this, 'items', []).map((t) => `<button type="button" role="menuitem" class="quiet" tabindex="-1">${esc(t)}</button>`).join('')}</div>`;
  }
  set(open) {
    super.set(open);
    if (open) this.$('[role=menuitem]')?.focus();
  }
  wire() {
    const items = this.$$('[role=menuitem]');
    items.forEach((b) => {
      b.onclick = () => { this.close(); this.emit('su-select', { item: b.textContent }); };
      b.onkeydown = (e) => arrows(e, items, 'ArrowUp', 'ArrowDown');
    });
  }
}
define('su-menu', Menu, ['items']);

class TeachingPopover extends Popover {
  static styles = `${Popover.styles} .panel { border-inline-start: 4px solid var(--su-accent); width: 320px; } h2 { font-size: 1.25rem; margin: 0 0 8px; }
    .ok { background: var(--su-accent); color: var(--su-on-accent); margin-top: 16px; }`;
  render() {
    return `<slot name="trigger"></slot><div class="panel" ${this.open ? '' : 'hidden'}><h2>${esc(this.getAttribute('heading'))}</h2><slot></slot><br><button type="button" class="ok">Got it</button></div>`;
  }
  connectedCallback() {
    super.connectedCallback();
    if (this.hasAttribute('open')) this.set(true);
  }
  wire() {
    this.$('.ok').onclick = () => this.close();
  }
}
define('su-teaching-popover', TeachingPopover, ['heading']);

class InfoLabel extends Popover {
  static styles = `${Popover.styles} .i { padding: 0; text-align: center; }`;
  trigger() {
    return this.$('.i');
  }
  render() {
    return `<button type="button" class="quiet i" aria-label="About ${esc(this.getAttribute('label'))}" aria-expanded="${this.open}">ⓘ</button>
      <div class="panel" role="note" ${this.open ? '' : 'hidden'}>${esc(this.getAttribute('info'))}</div>`;
  }
  set(open) {
    super.set(open);
    this.$('.i').setAttribute('aria-expanded', open);
  }
}
define('su-info-label', InfoLabel, ['label', 'info']);

class Tooltip extends SuElement {
  static styles = `:host { display: inline-block; position: relative; } [role=tooltip] { position: absolute; top: 100%; left: 50%; transform: translateX(-50%); z-index: 10; width: max-content; max-width: 240px;
    padding: 8px 12px; font-size: .75rem; background: var(--su-secondary); color: var(--su-on-secondary); }`;
  render() {
    return `<slot></slot><div role="tooltip" hidden>${esc(this.getAttribute('message'))}</div>`;
  }
  wire() {
    const tip = this.$('[role=tooltip]');
    const show = (on) => (tip.hidden = !on);
    // aria-description reaches the slotted control; an id cannot cross the shadow root.
    this.firstElementChild?.setAttribute('aria-description', this.getAttribute('message') ?? '');
    this.onmouseenter = this.onfocusin = () => show(true);
    this.onmouseleave = this.onfocusout = () => show(false);
    this.onkeydown = (e) => e.key === 'Escape' && show(false);
  }
}
define('su-tooltip', Tooltip, ['message']);

/** A modal built on <dialog>, which traps focus and handles Escape. */
class Dialog extends SuElement {
  static styles = `dialog { color: var(--su-text); background: var(--su-layer); border: 1px solid var(--su-border-strong); padding: 24px; width: min(480px, calc(100vw - 32px)); }
    dialog::backdrop { background: color-mix(in srgb, var(--su-background) 72%, transparent); }
    header { display: flex; justify-content: space-between; align-items: center; } h2 { margin: 0; font-size: 1.75rem; font-weight: 400; }
    footer { display: flex; flex-wrap: wrap; justify-content: flex-end; margin-top: 24px; }`;
  render() {
    const heading = esc(this.getAttribute('heading'));
    return `<dialog aria-label="${heading}"><header><h2>${heading}</h2><button type="button" class="quiet" aria-label="Close">×</button></header>
      <slot></slot><footer><slot name="actions"></slot></footer></dialog>`;
  }
  wire() {
    const d = this.$('dialog');
    this.$('button').onclick = () => this.close();
    // A click on the backdrop lands on the dialog but outside its box.
    d.onclick = (e) => {
      const r = d.getBoundingClientRect();
      if (e.target === d && (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom)) this.close();
    };
    d.onclose = () => this.emit('su-close');
  }
  show() {
    this.$('dialog').showModal();
  }
  close() {
    this.$('dialog').close();
  }
}
define('su-dialog', Dialog, ['heading']);

class Sheet extends Dialog {
  static styles = `${Dialog.styles} dialog { width: 100vw; max-width: 100vw; margin: auto 0 0; max-height: 75vh; }`;
}
define('su-sheet', Sheet, ['heading']);

class Drawer extends Dialog {
  static styles = `${Dialog.styles} dialog { width: min(360px, calc(100vw - 56px)); height: 100vh; max-height: 100vh; margin: 0 0 0 auto; }
    :host([start]) dialog { margin: 0 auto 0 0; }`;
}
define('su-drawer', Drawer, ['heading']);

class CommandPalette extends Dialog {
  static styles = `${Dialog.styles} dialog { margin-top: 10vh; } ul { list-style: none; margin: 8px 0 0; padding: 0; } li button { width: 100%; }`;
  render() {
    return `<dialog aria-label="Commands"><input aria-label="Search commands" autocomplete="off"><ul></ul><p role="status" class="caption"></p></dialog>`;
  }
  wire() {
    const d = this.$('dialog');
    const input = this.$('input');
    const filter = () => {
      const matches = json(this, 'commands', []).filter((c) => c.toLowerCase().includes(input.value.toLowerCase()));
      this.$('ul').innerHTML = matches.map((c) => `<li><button type="button" class="quiet">${esc(c)}</button></li>`).join('');
      this.$('p').textContent = matches.length ? '' : 'No matching commands';
      this.$$('li button').forEach((b) => (b.onclick = () => this.run(b.textContent)));
    };
    input.oninput = filter;
    input.onkeydown = (e) => e.key === 'Enter' && this.$('li button') && this.run(this.$('li button').textContent);
    d.onclose = () => this.emit('su-close');
    this._reset = () => { input.value = ''; filter(); };
  }
  run(command) {
    this.close();
    this.emit('su-run', { command });
  }
  show() {
    this._reset();
    super.show();
  }
}
define('su-command-palette', CommandPalette, ['commands']);
