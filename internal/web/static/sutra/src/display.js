import { SuElement, define, esc, json } from './base.js';

const TONE = { info: 'accent', success: 'positive', warning: 'notice', error: 'negative' };
const tone = (el) => TONE[el.getAttribute('status')] ?? 'accent';

class Card extends SuElement {
  static styles = `:host { background: var(--su-layer); border: 1px solid var(--su-border); padding: 24px; }`;
}
define('su-card', Card);

class Notification extends SuElement {
  static styles = `.box { display: flex; gap: 12px; padding: 12px 8px 12px 16px; background: var(--su-layer-raised); border-inline-start: 4px solid; }
    .body { flex: 1; } strong { display: block; }`;
  render() {
    const status = this.getAttribute('status') ?? 'info';
    return `<div class="box" role="${status === 'error' ? 'alert' : 'status'}" style="border-color: var(--su-${tone(this)})">
      <div class="body"><strong>${esc(this.getAttribute('heading'))}</strong><slot></slot></div>
      ${this.hasAttribute('closable') ? '<button type="button" class="quiet" aria-label="Close">×</button>' : ''}</div>`;
  }
  wire() {
    const b = this.$('button');
    if (b) b.onclick = () => { this.emit('su-close'); this.remove(); };
  }
}
define('su-notification', Notification, ['status', 'heading', 'closable']);

/** Shows a transient notification. Returns a function that dismisses it. */
export function toast(message, { status = 'info', duration = 4000 } = {}) {
  let host = document.querySelector('#su-toasts');
  if (!host) {
    host = Object.assign(document.createElement('div'), { id: 'su-toasts' });
    host.style.cssText = 'position:fixed;inset-inline:16px;bottom:32px;max-width:480px;margin-inline:auto;z-index:1000;display:grid;gap:8px';
    document.body.append(host);
  }
  const n = document.createElement('su-notification');
  n.setAttribute('status', status);
  n.setAttribute('heading', message);
  n.setAttribute('closable', '');
  host.append(n);
  const timer = setTimeout(() => n.remove(), duration);
  return () => { clearTimeout(timer); n.remove(); };
}

class Progress extends SuElement {
  static styles = `progress { display: block; appearance: none; width: 100%; height: 4px; border: 0; background: var(--su-border); accent-color: var(--su-accent); }
    progress::-webkit-progress-bar { background: var(--su-border); } progress::-webkit-progress-value { background: var(--su-accent); }`;
  render() {
    const label = this.getAttribute('label') ?? 'Progress';
    const v = this.getAttribute('value');
    return `<div class="caption">${esc(label)}</div><progress aria-label="${esc(label)}" max="1" ${v === null ? '' : `value="${Number(v)}"`}></progress>`;
  }
}
define('su-progress', Progress, ['label', 'value']);

class Spinner extends SuElement {
  static styles = `:host { display: inline-block; } div { width: 24px; height: 24px; border: 3px solid var(--su-border); border-top-color: var(--su-accent); animation: spin .9s linear infinite; }
    @keyframes spin { to { transform: rotate(360deg); } }`;
  render() {
    return `<div role="img" aria-label="${esc(this.getAttribute('label') ?? 'Loading')}"></div>`;
  }
}
define('su-spinner', Spinner, ['label']);

class Meter extends SuElement {
  static styles = `div { display: flex; gap: 2px; } span { flex: 1; height: 8px; background: var(--su-layer-raised); }`;
  render() {
    const segments = Math.max(1, Number(this.getAttribute('segments') ?? 4));
    const filled = Number(this.getAttribute('filled') ?? 0);
    return `<div role="meter" aria-label="${esc(this.getAttribute('label'))}" aria-valuemin="0" aria-valuemax="${segments}" aria-valuenow="${filled}">
      ${Array.from({ length: segments }, (_, i) => `<span style="${i < filled ? `background: var(--su-${tone(this)})` : ''}"></span>`).join('')}</div>`;
  }
}
define('su-meter', Meter, ['label', 'segments', 'filled', 'status']);

class Tag extends SuElement {
  static styles = `:host { display: inline-block; font-size: .75rem; padding: 2px 8px; border: 1px solid var(--su-border); background: var(--su-layer); }
    :host([status=info]) { border-color: var(--su-accent); color: var(--su-accent-text); }
    :host([status=success]) { border-color: var(--su-positive); color: var(--su-positive); }
    :host([status=warning]) { border-color: var(--su-notice); color: var(--su-notice); }
    :host([status=error]) { border-color: var(--su-negative); color: var(--su-negative); }`;
}
define('su-tag', Tag);

class Badge extends SuElement {
  static styles = `:host { display: inline-block; } span { display: inline-block; min-width: 18px; padding: 0 4px; text-align: center;
    font-size: .6875rem; font-weight: 600; background: var(--su-negative); color: var(--su-background); }`;
  render() {
    const n = Number(this.getAttribute('count') ?? 0);
    return n > 0 ? `<span>${n > 99 ? '99+' : n}</span>` : '';
  }
}
define('su-badge', Badge, ['count']);

class Divider extends SuElement {
  static styles = `:host { height: 1px; background: var(--su-border); } :host([vertical]) { width: 1px; height: auto; align-self: stretch; }`;
  connectedCallback() {
    super.connectedCallback();
    this.setAttribute('role', 'separator');
  }
  render() {
    return '';
  }
}
define('su-divider', Divider);

const initials = (name) => name.trim().split(/\s+/).filter(Boolean).slice(0, 2).map((p) => p[0]).join('').toUpperCase() || '?';
const avatar = (name) => `<span class="avatar" role="img" aria-label="${esc(name)}">${esc(initials(name))}</span>`;
const avatarStyle = `.avatar { display: inline-grid; place-items: center; width: 40px; height: 40px; background: var(--su-layer-raised); font-weight: 600; }`;

class Avatar extends SuElement {
  static styles = `:host { display: inline-block; } ${avatarStyle}`;
  render() {
    return avatar(this.getAttribute('name') ?? '');
  }
}
define('su-avatar', Avatar, ['name']);

class AvatarGroup extends SuElement {
  static styles = `${avatarStyle} div { display: flex; flex-wrap: wrap; gap: 2px; } .more { background: transparent; border: 1px solid var(--su-border-strong); }`;
  render() {
    const names = json(this, 'names', []);
    const max = Number(this.getAttribute('max') ?? 4);
    const rest = names.slice(max);
    return `<div>${names.slice(0, max).map(avatar).join('')}
      ${rest.length ? `<span class="avatar more" role="img" aria-label="${esc(rest.join(', '))}">+${rest.length}</span>` : ''}</div>`;
  }
}
define('su-avatar-group', AvatarGroup, ['names', 'max']);

class Persona extends SuElement {
  static styles = `${avatarStyle} div { display: flex; gap: 12px; align-items: center; } small { display: block; color: var(--su-text-subtle); }`;
  render() {
    const name = this.getAttribute('name') ?? '';
    return `<div><span class="avatar" aria-hidden="true">${esc(initials(name))}</span><span>${esc(name)}<small>${esc(this.getAttribute('detail'))}</small></span></div>`;
  }
}
define('su-persona', Persona, ['name', 'detail']);

class Skeleton extends SuElement {
  static styles = `div { height: 16px; background: var(--su-layer-raised); animation: pulse .9s ease-in-out infinite alternate; } @keyframes pulse { to { opacity: .5; } }`;
  render() {
    return `<div role="img" aria-label="Loading"></div>`;
  }
}
define('su-skeleton', Skeleton);

class Picture extends SuElement {
  static styles = `img { display: block; max-width: 100%; } .broken { min-height: 80px; display: grid; place-items: center; background: var(--su-layer-raised); }`;
  render() {
    return `<img src="${esc(this.getAttribute('src'))}" alt="${esc(this.getAttribute('alt'))}">`;
  }
  wire() {
    const img = this.$('img');
    img.onerror = () => {
      img.outerHTML = `<div class="broken" role="img" aria-label="${esc(this.getAttribute('alt'))}">Image unavailable</div>`;
    };
  }
}
define('su-image', Picture, ['src', 'alt']);

class Accordion extends SuElement {
  static styles = `:host { border-bottom: 1px solid var(--su-border); } summary { min-height: 48px; padding: 12px 16px; cursor: pointer; } div { padding: 0 16px 16px; }`;
  render() {
    return `<details ${this.hasAttribute('open') ? 'open' : ''}><summary>${esc(this.getAttribute('heading'))}</summary><div><slot></slot></div></details>`;
  }
}
define('su-accordion', Accordion, ['heading', 'open']);

class ListItem extends SuElement {
  static styles = `:host { border-bottom: 1px solid var(--su-border); } button, .static { display: flex; width: 100%; min-height: 56px; align-items: center; gap: 16px; padding: 8px 16px; }
    button[aria-pressed=true] { background: var(--su-layer-raised); border-inline-start: 3px solid var(--su-accent); }
    span { flex: 1; } small { display: block; color: var(--su-text-subtle); }`;
  render() {
    const body = `<slot name="leading"></slot><span>${esc(this.getAttribute('heading'))}<small>${esc(this.getAttribute('detail'))}</small></span><slot name="trailing"></slot>`;
    return this.hasAttribute('clickable')
      ? `<button type="button" class="quiet" aria-pressed="${this.hasAttribute('selected')}">${body}</button>`
      : `<div class="static">${body}</div>`;
  }
}
define('su-list-item', ListItem, ['heading', 'detail', 'clickable', 'selected']);

class Table extends SuElement {
  static styles = `.wrap { overflow-x: auto; } table { width: 100%; border-collapse: collapse; font-size: .875rem; }
    th, td { text-align: start; padding: 12px 16px; border-bottom: 1px solid var(--su-border); } th { background: var(--su-layer-raised); }
    nav { display: flex; justify-content: flex-end; align-items: center; gap: 8px; }`;
  render() {
    const columns = json(this, 'columns', []);
    const rows = json(this, 'rows', []);
    const size = Number(this.getAttribute('page-size') ?? 0);
    const last = size > 0 ? Math.max(0, Math.ceil(rows.length / size) - 1) : 0;
    this._page = Math.min(this._page ?? 0, last);
    const from = size > 0 ? this._page * size : 0;
    const shown = size > 0 ? rows.slice(from, from + size) : rows;
    return `<div class="wrap" tabindex="0" role="region" aria-label="${esc(this.getAttribute('label') ?? 'Table')}"><table>
      <thead><tr>${columns.map((c) => `<th scope="col">${esc(c)}</th>`).join('')}</tr></thead>
      <tbody>${shown.map((r) => `<tr>${r.map((c) => `<td>${esc(c)}</td>`).join('')}</tr>`).join('')}</tbody></table></div>
      ${size > 0 ? `<nav aria-label="Pages"><span aria-live="polite">${rows.length ? from + 1 : 0}-${from + shown.length} of ${rows.length}</span>
        <button type="button" class="quiet" data-key="prev" aria-label="Previous page" ${this._page === 0 ? 'disabled' : ''}>‹</button>
        <button type="button" class="quiet" data-key="next" aria-label="Next page" ${this._page === last ? 'disabled' : ''}>›</button></nav>` : ''}`;
  }
  wire() {
    this.$$('nav button').forEach((b) => (b.onclick = () => { this._page += b.dataset.key === 'next' ? 1 : -1; this.update(); }));
  }
}
define('su-data-table', Table, ['columns', 'rows', 'page-size', 'label']);
