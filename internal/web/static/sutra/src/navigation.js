import { SuElement, define, esc, json } from './base.js';

class Link extends SuElement {
  static styles = `:host { display: inline-block; } a { color: var(--su-accent-text); display: inline-flex; align-items: center; min-height: 48px; min-width: 48px; text-decoration: none; } a:hover { text-decoration: underline; }`;
  render() {
    return `<a href="${esc(safeUrl(this.getAttribute('href')))}"><slot></slot></a>`;
  }
}
/** Refuses script URLs, so that data cannot become code. */
const safeUrl = (u) => (/^\s*(javascript|data|vbscript):/i.test(u ?? '') ? '#' : u ?? '#');
define('su-link', Link, ['href']);

class Breadcrumb extends SuElement {
  static styles = `ol { display: flex; flex-wrap: wrap; gap: 8px; list-style: none; margin: 0; padding: 0; } li { display: flex; gap: 8px; align-items: center; min-height: 48px; }
    a { color: var(--su-accent-text); padding: 12px 0; }`;
  render() {
    const items = json(this, 'items', []);
    return `<nav aria-label="Breadcrumb"><ol>${items.map(([label, href], i) =>
      i === items.length - 1
        ? `<li aria-current="page">${esc(label)}</li>`
        : `<li><a href="${esc(safeUrl(href))}">${esc(label)}</a><span aria-hidden="true">/</span></li>`).join('')}</ol></nav>`;
  }
}
define('su-breadcrumb', Breadcrumb, ['items']);

class Toolbar extends SuElement {
  static styles = `div { display: flex; flex-wrap: wrap; gap: 4px; padding: 4px; background: var(--su-layer); border: 1px solid var(--su-border); }`;
  render() {
    return `<div role="toolbar" aria-label="${esc(this.getAttribute('label'))}"><slot></slot></div>`;
  }
}
define('su-toolbar', Toolbar, ['label']);

class PageHeader extends SuElement {
  static styles = `header { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; min-height: 64px; padding: 8px 16px; background: var(--su-layer); border-bottom: 1px solid var(--su-border); }
    .t { flex: 1; } h1 { font-size: 1.25rem; margin: 0; }`;
  render() {
    return `<header><slot name="leading"></slot><div class="t"><h1>${esc(this.getAttribute('heading'))}</h1><div class="caption">${esc(this.getAttribute('subtitle'))}</div></div><slot></slot></header>`;
  }
}
define('su-page-header', PageHeader, ['heading', 'subtitle']);

/** Moves between buttons with the given keys, wrapping at the ends. */
export function arrows(e, buttons, back, forward) {
  const i = buttons.indexOf(e.target);
  const by = e.key === forward ? 1 : e.key === back ? -1 : 0;
  if (i < 0 || !by) return;
  e.preventDefault();
  buttons[(i + by + buttons.length) % buttons.length].focus();
}

class Tabs extends SuElement {
  static styles = `[role=tablist] { display: flex; overflow-x: auto; border-bottom: 1px solid var(--su-border); }
    [role=tab] { border-bottom: 2px solid transparent; color: var(--su-text-subtle); }
    [aria-selected=true] { border-bottom-color: var(--su-accent) !important; color: var(--su-text) !important; font-weight: 600; }
    [role=tabpanel] { padding: 16px; }`;
  get index() {
    return this._index ?? Number(this.getAttribute('index') ?? 0);
  }
  render() {
    const tabs = json(this, 'tabs', []);
    return `<div role="tablist">${tabs.map((t, i) => `<button type="button" role="tab" id="t${i}" data-key="t${i}" aria-controls="p"
      aria-selected="${i === this.index}" tabindex="${i === this.index ? 0 : -1}">${esc(t)}</button>`).join('')}</div>
      <div role="tabpanel" id="p" aria-labelledby="t${this.index}"><slot name="${this.index}"></slot></div>`;
  }
  wire() {
    const buttons = this.$$('[role=tab]');
    const pick = (i) => { this._index = i; this.update(); this.emit('su-change', { index: i }); };
    buttons.forEach((b, i) => {
      b.onclick = () => pick(i);
      b.onkeydown = (e) => {
        const by = e.key === 'ArrowRight' ? 1 : e.key === 'ArrowLeft' ? -1 : 0;
        if (!by) return;
        const next = (i + by + buttons.length) % buttons.length;
        pick(next);
        this.$(`#t${next}`).focus();
      };
    });
  }
}
define('su-tabs', Tabs, ['tabs', 'index']);

class Tree extends SuElement {
  static styles = `ul { list-style: none; margin: 0; padding: 0; } ul ul { padding-inline-start: 24px; }
    button { width: 100%; } button[aria-current=true] { background: var(--su-layer-raised); }`;
  items(nodes) {
    return `<ul>${nodes.map((n) => {
      const branch = !!n.children?.length;
      const open = this._open.has(n.id);
      return `<li><button type="button" class="quiet" data-key="${esc(n.id)}" aria-current="${n.id === this._selected}"
        ${branch ? `aria-expanded="${open}"` : ''}>${branch ? (open ? '▾ ' : '▸ ') : ''}${esc(n.label)}</button>
        ${branch && open ? this.items(n.children) : ''}</li>`;
    }).join('')}</ul>`;
  }
  render() {
    this._open ??= new Set(json(this, 'open', []));
    return this.items(json(this, 'nodes', []));
  }
  wire() {
    this.$$('button').forEach((b) => {
      const id = b.dataset.key;
      const branch = b.hasAttribute('aria-expanded');
      const set = (open) => { open ? this._open.add(id) : this._open.delete(id); this.update(); };
      b.onclick = () => {
        this._selected = id;
        branch ? set(!this._open.has(id)) : this.update();
        this.emit('su-select', { id });
      };
      b.onkeydown = (e) => {
        if (branch && e.key === 'ArrowRight') set(true);
        else if (branch && e.key === 'ArrowLeft') set(false);
        else arrows(e, this.$$('button'), 'ArrowUp', 'ArrowDown');
      };
    });
  }
}
define('su-tree', Tree, ['nodes', 'open']);

class Carousel extends SuElement {
  static styles = `nav { display: flex; justify-content: center; align-items: center; gap: 8px; }`;
  get index() {
    return this._index ?? 0;
  }
  render() {
    return `<section aria-roledescription="carousel" aria-label="${esc(this.getAttribute('label') ?? 'Carousel')}"><slot></slot>
      <nav><button type="button" class="quiet" data-key="prev" aria-label="Previous slide">‹</button><span aria-live="polite"></span>
      <button type="button" class="quiet" data-key="next" aria-label="Next slide">›</button></nav></section>`;
  }
  wire() {
    const slides = [...this.children];
    const show = (i) => {
      this._index = Math.max(0, Math.min(slides.length - 1, i));
      slides.forEach((s, n) => (s.hidden = n !== this._index));
      this.$('span').textContent = `${this._index + 1} / ${slides.length}`;
      this.$('[data-key=prev]').disabled = this._index === 0;
      this.$('[data-key=next]').disabled = this._index === slides.length - 1;
    };
    this.$('[data-key=prev]').onclick = () => show(this.index - 1);
    this.$('[data-key=next]').onclick = () => show(this.index + 1);
    this.$('section').onkeydown = (e) => {
      if (e.key === 'ArrowLeft') show(this.index - 1);
      if (e.key === 'ArrowRight') show(this.index + 1);
    };
    show(this.index);
  }
}
define('su-carousel', Carousel, ['label']);

class Stepper extends SuElement {
  static styles = `ol { list-style: none; margin: 0; padding: 0; } .n { display: inline-grid; place-items: center; width: 28px; height: 28px; margin-inline-end: 12px; border: 1px solid var(--su-border-strong); }
    [aria-current=step] .n { background: var(--su-accent); color: var(--su-on-accent); border-color: var(--su-accent); } button { width: 100%; } .body { padding: 0 0 16px 40px; }`;
  get current() {
    return this._current ?? Number(this.getAttribute('current') ?? 0);
  }
  render() {
    const steps = json(this, 'steps', []);
    return `<ol>${steps.map((s, i) => `<li><button type="button" class="quiet" data-key="${i}" ${i === this.current ? 'aria-current="step"' : ''}>
      <span class="n">${i < this.current ? '✓' : i + 1}</span>${esc(s)}${i < this.current ? '<span class="sr">, done</span>' : ''}</button>
      ${i === this.current ? `<div class="body"><slot name="${i}"></slot></div>` : ''}</li>`).join('')}</ol>`;
  }
  wire() {
    this.$$('button').forEach((b) => (b.onclick = () => { this._current = Number(b.dataset.key); this.update(); this.emit('su-change', { index: this.current }); }));
  }
}
define('su-stepper', Stepper, ['steps', 'current']);

class ReorderableList extends SuElement {
  static styles = `ol { list-style: none; margin: 0; padding: 0; } li { display: flex; align-items: center; min-height: 48px; border-bottom: 1px solid var(--su-border); background: var(--su-layer); cursor: grab; }
    span { flex: 1; padding-inline-start: 16px; }`;
  get items() {
    return this._items ?? json(this, 'items', []);
  }
  move(from, to) {
    if (to < 0 || to >= this.items.length || from === to) return;
    const next = [...this.items];
    next.splice(to, 0, ...next.splice(from, 1));
    this._items = next;
    this.update();
    this.emit('su-reorder', { items: next });
  }
  render() {
    return `<ol>${this.items.map((t, i) => `<li draggable="true" data-i="${i}"><span>${esc(t)}</span>
      <button type="button" class="quiet" data-key="up:${esc(t)}" data-to="${i - 1}" data-from="${i}" aria-label="Move ${esc(t)} up" ${i === 0 ? 'disabled' : ''}>↑</button>
      <button type="button" class="quiet" data-key="down:${esc(t)}" data-to="${i + 1}" data-from="${i}" aria-label="Move ${esc(t)} down" ${i === this.items.length - 1 ? 'disabled' : ''}>↓</button></li>`).join('')}</ol>`;
  }
  wire() {
    this.$$('button').forEach((b) => (b.onclick = () => this.move(Number(b.dataset.from), Number(b.dataset.to))));
    this.$$('li').forEach((li) => {
      li.ondragstart = (e) => e.dataTransfer.setData('text/plain', li.dataset.i);
      li.ondragover = (e) => e.preventDefault();
      li.ondrop = (e) => { e.preventDefault(); this.move(Number(e.dataTransfer.getData('text/plain')), Number(li.dataset.i)); };
    });
  }
}
define('su-reorderable-list', ReorderableList, ['items']);

/** Pull down at the top to reload. Listen for su-refresh and call detail.done(). */
class Refresh extends SuElement {
  static styles = `:host { display: flex; flex-direction: column; height: 100%; } .scroll { overflow-y: auto; flex: 1; overscroll-behavior: contain; }
    .status { display: flex; justify-content: flex-end; align-items: center; gap: 8px; }`;
  render() {
    return `<div class="status"><span role="status"></span><button type="button" class="quiet">Refresh</button></div><div class="scroll" tabindex="0" role="region" aria-label="Content"><slot></slot></div>`;
  }
  wire() {
    const scroll = this.$('.scroll');
    let start = null;
    scroll.onpointerdown = (e) => (start = scroll.scrollTop === 0 ? e.clientY : null);
    scroll.onpointerup = (e) => { if (start !== null && e.clientY - start >= 80) this.refresh(); start = null; };
    this.$('button').onclick = () => this.refresh();
  }
  refresh() {
    if (this._busy) return;
    this._busy = true;
    this.$('[role=status]').textContent = 'Refreshing';
    this.emit('su-refresh', { done: () => { this._busy = false; this.$('[role=status]').textContent = ''; } });
  }
}
define('su-refresh', Refresh);

class Scaffold extends SuElement {
  static styles = `
    :host { display: flex; flex-direction: column-reverse; height: 100%; }
    nav { display: flex; overflow-x: auto; background: var(--su-layer); border-top: 1px solid var(--su-border); }
    nav button { flex: 1 0 88px; text-align: center; border-top: 3px solid transparent; color: var(--su-text-subtle); }
    nav button[aria-current=page] { border-top-color: var(--su-accent); color: var(--su-text); font-weight: 600; }
    main { flex: 1; overflow: auto; min-width: 0; }
    @media (min-width: 600px) {
      :host { flex-direction: row; }
      nav { flex-direction: column; width: 104px; border-top: 0; border-inline-end: 1px solid var(--su-border); }
      nav button { flex: 0 0 56px; border-top: 0; border-inline-start: 3px solid transparent; }
      nav button[aria-current=page] { border-inline-start-color: var(--su-accent); background: var(--su-layer-raised); }
    }
    @media (min-width: 840px) { nav { width: 240px; } nav button { text-align: start; flex-basis: 48px; } }`;
  get index() {
    return this._index ?? Number(this.getAttribute('index') ?? 0);
  }
  render() {
    return `<nav aria-label="Main">${json(this, 'destinations', []).map((d, i) => `<button type="button" data-key="${i}"
      ${i === this.index ? 'aria-current="page"' : ''}>${esc(d)}</button>`).join('')}</nav><main><slot></slot></main>`;
  }
  wire() {
    this.$$('nav button').forEach((b) => (b.onclick = () => { this._index = Number(b.dataset.key); this.update(); this.emit('su-change', { index: this.index }); }));
  }
}
define('su-scaffold', Scaffold, ['destinations', 'index']);

class TwoPane extends SuElement {
  static styles = `:host { display: flex; height: 100%; } .list, .detail { flex: 1; overflow: auto; }
    @media (max-width: 839px) { :host([show-detail]) .list, :host(:not([show-detail])) .detail { display: none; } }
    @media (min-width: 840px) { .list { flex: 0 0 340px; border-inline-end: 1px solid var(--su-border); } }`;
  render() {
    return `<div class="list"><slot name="list"></slot></div><div class="detail"><slot name="detail"></slot></div>`;
  }
}
define('su-two-pane', TwoPane);
