import { SuElement, SuControl, define, esc, json } from './base.js';

/**
 * A searchable dropdown that accepts only listed values.
 * options='[{"value":"1","label":"Asha","group":"Admin"}]', or set
 * `el.load = async (query) => options` to fetch matches.
 */
class SearchSelect extends SuControl {
  static styles = `
    .trigger { display: flex; justify-content: space-between; align-items: center; width: 100%; background: var(--su-layer-raised); border-bottom-color: var(--su-border-strong); }
    ul { list-style: none; margin: 0; padding: 0; max-height: 240px; overflow-y: auto; }
    [role=option] { display: flex; justify-content: space-between; align-items: center; min-height: 48px; padding: 0 16px; border-inline-start: 3px solid transparent; cursor: pointer; }
    [role=option].at { background: var(--su-layer-raised); border-inline-start-color: var(--su-accent); }
    [role=presentation] { padding: 8px 16px 4px; }
    .chips { margin-top: 8px; } .chips button { border-color: var(--su-border-strong); }`;

  get multiple() {
    return this.hasAttribute('multiple');
  }
  /** The chosen values. `value` is the value itself, or a JSON array. */
  get values() {
    if (!this.value) return [];
    if (!this.multiple) return [this.value];
    try { return JSON.parse(this.value); } catch { return []; }
  }
  labelOf(v) {
    this._labels ??= new Map();
    json(this, 'options', []).forEach((o) => this._labels.set(String(o.value), o.label));
    return this._labels.get(v) ?? v;
  }
  render() {
    const label = esc(this.getAttribute('label'));
    const chosen = this.values;
    const summary = !chosen.length ? 'Select' : this.multiple ? `${chosen.length} selected` : this.labelOf(chosen[0]);
    return `<div class="caption">${label}</div>
      <button type="button" class="trigger" data-key="t" aria-haspopup="listbox" aria-expanded="${!!this._open}"
        aria-label="${label}: ${esc(summary)}"><span>${esc(summary)}</span><span aria-hidden="true">▾</span></button>
      <div class="panel" ${this._open ? '' : 'hidden'}>
        <input data-key="s" role="combobox" aria-label="Search ${label}" aria-expanded="true" aria-controls="l" aria-autocomplete="list" autocomplete="off" value="${esc(this._query ?? '')}">
        <ul id="l" role="listbox" aria-label="${label}" aria-multiselectable="${this.multiple}"></ul>
        <div class="caption note" role="status"></div></div>
      ${this.multiple && chosen.length ? `<div class="inline chips">${chosen.map((v) =>
        `<button type="button" data-key="x${esc(v)}" data-v="${esc(v)}" aria-label="Remove ${esc(this.labelOf(v))}">${esc(this.labelOf(v))} ×</button>`).join('')}</div>` : ''}`;
  }
  wire() {
    this.$('.trigger').onclick = () => this.toggle(!this._open);
    this.$$('.chips button').forEach((b) => (b.onclick = () => this.set(this.values.filter((v) => v !== b.dataset.v))));
    const input = this.$('input');
    input.oninput = () => this.search(input.value);
    input.onkeydown = (e) => {
      const list = this._matches ?? [];
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault();
        this._at = Math.max(0, Math.min(list.length - 1, this._at + (e.key === 'ArrowDown' ? 1 : -1)));
        this.paint();
      } else if (e.key === 'Enter') {
        e.preventDefault();
        if (!this._busy && list[this._at]) this.pick(list[this._at]);
      }
    };
    this.shadowRoot.host.onkeydown = (e) => {
      if (e.key === 'Escape' && this._open) { e.stopPropagation(); this.toggle(false); this.$('.trigger').focus(); }
    };
    if (this._open) this.paint();
  }
  connectedCallback() {
    super.connectedCallback();
    this._outside = (e) => { if (this._open && !e.composedPath().includes(this)) this.toggle(false); };
    document.addEventListener('pointerdown', this._outside);
  }
  disconnectedCallback() {
    document.removeEventListener('pointerdown', this._outside);
    clearTimeout(this._timer);
  }
  toggle(open) {
    this._open = open;
    this._query = '';
    this.update();
    if (open) {
      this.$('input').focus();
      this.search('', true);
    }
  }
  search(query, now = false) {
    this._query = query;
    this._at = 0;
    this._failed = false;
    clearTimeout(this._timer);
    const request = (this._request = (this._request ?? 0) + 1);
    if (!this.load) {
      const q = query.toLowerCase();
      const found = json(this, 'options', []).filter((o) => o.label.toLowerCase().includes(q));
      // Keep groups together, in the order each first appears.
      const groups = [...new Set(found.map((o) => o.group))];
      this._matches = groups.flatMap((g) => found.filter((o) => o.group === g));
      this._busy = false;
      return this.paint();
    }
    this._busy = true;
    this.paint();
    this._timer = setTimeout(async () => {
      let found = [];
      let failed = false;
      try { found = await this.load(query); } catch { failed = true; }
      // A slower, older answer must not replace a newer one.
      if (request !== this._request) return;
      this._matches = found;
      this._failed = failed;
      this._busy = false;
      this.paint();
    }, now ? 0 : Number(this.getAttribute('debounce') ?? 250));
  }
  /** Redraws the options only, so that typing is not disturbed. */
  paint() {
    const chosen = this.values;
    const list = this._busy ? [] : this._matches ?? [];
    let group;
    this.$('ul').innerHTML = list.map((o, i) => {
      const head = o.group && o.group !== group ? `<li role="presentation" class="caption">${esc(o.group)}</li>` : '';
      group = o.group;
      const on = chosen.includes(String(o.value));
      return `${head}<li role="option" id="o${i}" class="${i === this._at ? 'at' : ''}" aria-selected="${on}">
        <span>${esc(o.label)}</span><span aria-hidden="true">${on ? '✓' : ''}</span></li>`;
    }).join('');
    this.$$('[role=option]').forEach((li, i) => {
      li.onpointerdown = (e) => e.preventDefault();
      li.onclick = () => this.pick(list[i]);
    });
    const input = this.$('input');
    list.length ? input.setAttribute('aria-activedescendant', `o${this._at}`) : input.removeAttribute('aria-activedescendant');
    this.$(`#o${this._at}`)?.scrollIntoView({ block: 'nearest' });
    this.$('.note').textContent = this._failed ? 'Could not load results' : this._busy ? 'Loading…' : list.length ? '' : 'No results';
  }
  pick(option) {
    const v = String(option.value);
    (this._labels ??= new Map()).set(v, option.label);
    if (!this.multiple) {
      this._open = false;
      this.set([v]);
      return this.$('.trigger').focus();
    }
    const chosen = this.values;
    this.set(chosen.includes(v) ? chosen.filter((x) => x !== v) : [...chosen, v]);
    this.$('input').focus();
    this.paint();
  }
  set(values) {
    this.choose(this.multiple ? (values.length ? JSON.stringify(values) : '') : values[0] ?? '');
    this.update();
  }
}
define('su-search-select', SearchSelect, ['label', 'options', 'multiple', 'value']);

/**
 * A table with sorting, filtering, selection, pinned columns and paging.
 * columns='[{"key":"name","title":"Name","sortable":true,"pinned":true}]'.
 * `el.renderers = { key: (value, row) => Node }` draws custom cells.
 */
class DataGrid extends SuElement {
  static styles = `
    .wrap { overflow: auto; } table { width: 100%; border-collapse: separate; border-spacing: 0; font-size: .875rem; }
    th, td { height: 48px; padding: 0 12px; text-align: start; white-space: nowrap; border-bottom: 1px solid var(--su-border); background: var(--su-background); }
    th { background: var(--su-layer-raised); } th button { width: 100%; padding: 0; font-weight: 600; }
    .num { text-align: end; } .num button { text-align: end; }
    .pin { position: sticky; z-index: 1; }
    tr[aria-selected=true] td { background: var(--su-layer-raised); }
    .check { width: 48px; min-width: 48px; max-width: 48px; padding: 0 14px; }
    nav { display: flex; flex-wrap: wrap; justify-content: flex-end; align-items: center; gap: 8px; }`;

  get selected() {
    return (this._selected ??= new Set());
  }
  visible() {
    const columns = json(this, 'columns', []);
    const q = (this._filter ?? '').toLowerCase();
    // Each row keeps its original position, which identifies it.
    let rows = json(this, 'rows', []).map((row, id) => ({ row, id }))
      .filter(({ row }) => !q || columns.some((c) => String(row[c.key] ?? '').toLowerCase().includes(q)));
    if (this._sort) {
      const { key, down } = this._sort;
      rows.sort((a, b) => {
        const x = a.row[key], y = b.row[key];
        const order = typeof x === 'number' && typeof y === 'number' ? x - y : String(x ?? '').localeCompare(String(y ?? ''));
        return down ? -order : order;
      });
    }
    return rows;
  }
  render() {
    return `${this.hasAttribute('filterable') ? `<input type="search" data-key="f" aria-label="Filter rows" placeholder="Filter rows" value="${esc(this._filter ?? '')}">` : ''}
      <div class="wrap" tabindex="0" role="region" aria-label="${esc(this.getAttribute('label') ?? 'Table')}"><table></table></div><nav aria-label="Pages"></nav>`;
  }
  wire() {
    const f = this.$('input[type=search]');
    if (f) f.oninput = () => { this._filter = f.value; this._page = 0; this.paint(); };
    this.paint();
  }
  /** Redraws the table and pager, leaving the filter box alone. */
  paint() {
    const key = this.shadowRoot.activeElement?.dataset.key;
    const columns = [...json(this, 'columns', [])].sort((a, b) => !!b.pinned - !!a.pinned);
    const rows = this.visible();
    const size = Number(this.getAttribute('page-size') ?? 0) || rows.length || 1;
    const last = Math.max(0, Math.ceil(rows.length / size) - 1);
    this._page = Math.min(this._page ?? 0, last);
    const shown = rows.slice(this._page * size, (this._page + 1) * size);
    const selectable = this.hasAttribute('selectable');
    const classes = (c) => [c.pinned ? 'pin' : '', c.type === 'number' ? 'num' : ''].join(' ');
    const head = columns.map((c) => {
      const dir = this._sort?.key === c.key ? (this._sort.down ? 'descending' : 'ascending') : 'none';
      return c.sortable
        ? `<th scope="col" class="${classes(c)}" aria-sort="${dir}"><button type="button" data-key="s${esc(c.key)}" data-col="${esc(c.key)}">${esc(c.title)} <span aria-hidden="true">${{ none: '↕', ascending: '↑', descending: '↓' }[dir]}</span></button></th>`
        : `<th scope="col" class="${classes(c)}">${esc(c.title)}</th>`;
    }).join('');
    const check = (id, label, on) => `<input type="checkbox" data-key="r${id}" data-id="${id}" aria-label="${esc(label)}" ${on ? 'checked' : ''}>`;
    const all = shown.length > 0 && shown.every((r) => this.selected.has(r.id));
    this.$('table').innerHTML = `<thead><tr>${selectable ? `<th class="check pin">${check('all', 'Select all rows on this page', all)}</th>` : ''}${head}</tr></thead>
      <tbody>${shown.map(({ row, id }) => `<tr ${selectable ? `aria-selected="${this.selected.has(id)}"` : ''}>
        ${selectable ? `<td class="check pin">${check(id, `Select ${row[columns[0]?.key] ?? id}`, this.selected.has(id))}</td>` : ''}
        ${columns.map((c) => `<td class="${classes(c)}" data-cell="${esc(c.key)}" data-row="${id}">${esc(row[c.key])}</td>`).join('')}</tr>`).join('')}</tbody>`;
    const all_rows = json(this, 'rows', []);
    this.$$('td[data-cell]').forEach((td) => {
      const draw = this.renderers?.[td.dataset.cell];
      if (draw) td.replaceChildren(draw(all_rows[td.dataset.row][td.dataset.cell], all_rows[td.dataset.row]));
    });
    this.$('nav').innerHTML = `<span aria-live="polite">${this.selected.size ? `${this.selected.size} selected · ` : ''}${rows.length} rows${this.hasAttribute('page-size') ? ` · page ${this._page + 1} of ${last + 1}` : ''}</span>
      ${this.hasAttribute('page-size') ? `<button type="button" class="quiet" data-key="prev" aria-label="Previous page" ${this._page === 0 ? 'disabled' : ''}>‹</button>
      <button type="button" class="quiet" data-key="next" aria-label="Next page" ${this._page === last ? 'disabled' : ''}>›</button>` : ''}`;
    // Pinned cells stick beside one another, unless that would hide the rest.
    let left = 0;
    const first = [...this.$('thead tr').children].filter((th) => th.classList.contains('pin'));
    const widths = first.map((th) => th.offsetWidth);
    const room = widths.reduce((a, b) => a + b, 0) < this.$('.wrap').clientWidth - 96;
    widths.forEach((w, i) => {
      this.$$(`tr > :nth-child(${i + 1})`).forEach((cell) => {
        cell.style.insetInlineStart = `${left}px`;
        if (!room) cell.style.position = 'static';
      });
      left += w;
    });
    this.$$('th button').forEach((b) => (b.onclick = () => {
      const col = b.dataset.col;
      // Ascending, then descending, then the original order.
      this._sort = this._sort?.key !== col ? { key: col, down: false } : this._sort.down ? null : { key: col, down: true };
      this._page = 0;
      this.paint();
    }));
    this.$$('input[type=checkbox]').forEach((box) => (box.onchange = () => {
      const ids = box.dataset.id === 'all' ? shown.map((r) => r.id) : [Number(box.dataset.id)];
      ids.forEach((id) => (box.checked ? this.selected.add(id) : this.selected.delete(id)));
      this.paint();
      this.emit('su-select-change', { rows: [...this.selected].map((id) => all_rows[id]) });
    }));
    this.$$('nav button').forEach((b) => (b.onclick = () => { this._page += b.dataset.key === 'next' ? 1 : -1; this.paint(); }));
    if (key) this.shadowRoot.querySelector(`[data-key="${CSS.escape(key)}"]`)?.focus();
  }
}
define('su-data-grid', DataGrid, ['columns', 'rows', 'page-size', 'filterable', 'selectable', 'label']);

const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
const DAYS = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'];
const HOUR = 48;
const day = (y, m, d) => new Date(y, m, d);
const iso = (d) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
const parseDay = (s) => { const [y, m, d] = s.split('-').map(Number); return day(y, m - 1, d); };
const plus = (d, n) => day(d.getFullYear(), d.getMonth(), d.getDate() + n);
const clock = (d) => `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
const longDate = (d) => `${d.getDate()} ${MONTHS[d.getMonth()]} ${d.getFullYear()}`;
const TONES = { success: 'positive', warning: 'notice', error: 'negative' };

/** Places the timed events of a day side by side where they overlap. */
export function layoutDay(events, date) {
  const from = date, to = plus(date, 1);
  const minute = (t) => (t < from ? 0 : t >= to ? 1440 : t.getHours() * 60 + t.getMinutes());
  const spans = events
    .filter((e) => !e.allDay && e.start < to && (e.end > from || +e.start === +from))
    .map((e) => ({ event: e, from: Math.min(minute(e.start), 1410), to: minute(e.end) }))
    .sort((a, b) => a.from - b.from);
  const out = [];
  let cluster = [], ends = [], clusterEnd = 0;
  const flush = () => { cluster.forEach((s) => out.push({ ...s, lanes: ends.length })); cluster = []; ends = []; };
  for (const s of spans) {
    // Short events still take half an hour, so that they can be read.
    const end = Math.max(s.to, s.from + 30);
    if (cluster.length && s.from >= clusterEnd) flush();
    let lane = ends.findIndex((e) => e <= s.from);
    if (lane < 0) lane = ends.push(end) - 1;
    else ends[lane] = end;
    cluster.push({ ...s, to: end, lane });
    clusterEnd = cluster.length === 1 ? end : Math.max(clusterEnd, end);
  }
  flush();
  return out;
}

/**
 * Events in a month grid, or a week or day time grid.
 * events='[{"id":"1","title":"Standup","start":"2026-12-24T09:00","end":"2026-12-24T10:00"}]'
 */
class EventCalendar extends SuElement {
  static styles = `
    .bar { display: flex; flex-wrap: wrap; justify-content: space-between; align-items: center; gap: 8px; margin-bottom: 8px; }
    .bar div { display: flex; flex-wrap: wrap; align-items: center; }
    .views { border: 1px solid var(--su-border-strong); } .views button[aria-pressed=true] { background: var(--su-text); color: var(--su-background); }
    .month { display: grid; grid-template-columns: repeat(7, minmax(0, 1fr)); }
    .cell { min-height: 96px; border-inline-end: 1px solid var(--su-border); border-bottom: 1px solid var(--su-border); background: var(--su-layer); overflow: hidden; }
    .cell.out { background: var(--su-background); color: var(--su-text-subtle); }
    .day { display: block; width: 100%; min-width: 0; padding: 0; text-align: center; font-size: .75rem; }
    .ev { display: block; width: 100%; min-width: 0; min-height: 24px; padding: 0 4px; font-size: .75rem; overflow: hidden; white-space: nowrap; text-overflow: ellipsis;
          background: var(--su-layer); border: 0; border-inline-start: 3px solid var(--su-accent); border-bottom: 1px solid var(--su-border); }
    .count { display: none; text-align: center; color: var(--su-accent-text); font-size: .75rem; }
    .host { container-type: inline-size; }
    @container (max-width: 559px) { .cell { min-height: 48px; } .cell .ev, .more { display: none; } .count { display: block; } }
    .scroll { max-height: ${HOUR * 10}px; overflow: auto; }
    .time { display: grid; min-width: max-content; }
    .head { position: sticky; top: 0; z-index: 2; background: var(--su-background); }
    .gutter { position: relative; font-size: .75rem; color: var(--su-text-subtle); }
    .gutter span { position: absolute; left: 4px; }
    .column { position: relative; height: ${HOUR * 24}px; border-inline-end: 1px solid var(--su-border);
              background: repeating-linear-gradient(var(--su-border) 0 1px, transparent 1px ${HOUR}px); }
    .column .ev { position: absolute; text-align: start; white-space: normal; }`;

  get date() {
    return parseDay(this._date ?? this.getAttribute('date') ?? iso(new Date()));
  }
  get view() {
    return this._view ?? this.getAttribute('view') ?? 'month';
  }
  events() {
    return json(this, 'events', []).map((e) => ({ ...e, start: new Date(e.start), end: new Date(e.end) }));
  }
  chip(e, style = '') {
    const when = e.allDay ? 'all day' : `${clock(e.start)} to ${clock(e.end)}`;
    return `<button type="button" class="ev" data-key="e${esc(e.id)}${style.length}" data-event="${esc(e.id)}" aria-label="${esc(e.title)}, ${when}"
      style="border-inline-start-color: var(--su-${TONES[e.status] ?? 'accent'});${style}">${esc(e.title)}</button>`;
  }
  dayButton(d, events, text) {
    const n = events.filter((e) => e.start < plus(d, 1) && (e.end > d || +e.start === +d)).length;
    return `<button type="button" class="quiet day" data-key="d${iso(d)}" data-day="${iso(d)}" aria-label="${typeof text === 'number' ? longDate(d) : `${text} ${MONTHS[d.getMonth()]} ${d.getFullYear()}`}, ${n} ${n === 1 ? 'event' : 'events'}">${text}</button>`;
  }
  month(events) {
    const d = this.date;
    const first = day(d.getFullYear(), d.getMonth(), 1);
    const lead = (first.getDay() + 6) % 7;
    const cells = Math.ceil((lead + day(d.getFullYear(), d.getMonth() + 1, 0).getDate()) / 7) * 7;
    return `<div class="month">${DAYS.map((n) => `<div class="caption" aria-hidden="true" style="text-align:center">${n.slice(0, 2)}</div>`).join('')}
      ${Array.from({ length: cells }, (_, i) => {
        const c = plus(first, i - lead);
        const on = events.filter((e) => e.start < plus(c, 1) && (e.end > c || +e.start === +c));
        return `<div class="cell ${c.getMonth() === d.getMonth() ? '' : 'out'}">${this.dayButton(c, events, c.getDate())}
          ${on.slice(0, 2).map((e) => this.chip(e)).join('')}
          ${on.length > 2 ? `<div class="caption more">+${on.length - 2} more</div>` : ''}
          ${on.length ? `<div class="count" aria-hidden="true">•${on.length}</div>` : ''}</div>`;
      }).join('')}</div>`;
  }
  time(events, days, title) {
    const columns = `48px repeat(${days.length}, minmax(112px, 1fr))`;
    return `<div class="scroll" tabindex="0" role="region" aria-label="Time grid, ${title}">
      <div class="time head" style="grid-template-columns:${columns}"><div></div>${days.map((d) => `<div>
        ${this.dayButton(d, events, `${DAYS[(d.getDay() + 6) % 7]} ${d.getDate()}`)}
        ${events.filter((e) => e.allDay && e.start < plus(d, 1) && e.end > d).map((e) => this.chip(e)).join('')}</div>`).join('')}</div>
      <div class="time" style="grid-template-columns:${columns}">
        <div class="gutter" aria-hidden="true">${Array.from({ length: 24 }, (_, h) => `<span style="top:${h * HOUR}px">${String(h).padStart(2, '0')}:00</span>`).join('')}</div>
        ${days.map((d) => `<div class="column">${layoutDay(events, d).map((l) => this.chip(l.event,
          `top:${(l.from / 60) * HOUR}px;height:${((l.to - l.from) / 60) * HOUR}px;left:${(l.lane / l.lanes) * 100}%;width:${100 / l.lanes}%`)).join('')}</div>`).join('')}
      </div></div>`;
  }
  render() {
    const d = this.date;
    const monday = plus(d, -((d.getDay() + 6) % 7));
    const view = this.view;
    const title = view === 'month' ? `${MONTHS[d.getMonth()]} ${d.getFullYear()}` : view === 'week' ? `Week of ${longDate(monday)}` : longDate(d);
    const events = this.events();
    return `<div class="host"><div class="bar"><div><button type="button" class="quiet" data-key="prev" aria-label="Previous ${view}">‹</button>
      <span aria-live="polite">${title}</span><button type="button" class="quiet" data-key="next" aria-label="Next ${view}">›</button></div>
      <div class="views" role="group" aria-label="View">${['month', 'week', 'day'].map((v) => `<button type="button" data-key="${v}" data-view="${v}" aria-pressed="${v === view}">${v[0].toUpperCase() + v.slice(1)}</button>`).join('')}</div></div>
      ${view === 'month' ? this.month(events) : this.time(events, view === 'week' ? Array.from({ length: 7 }, (_, i) => plus(monday, i)) : [d], title)}</div>`;
  }
  wire() {
    const go = (date, view = this.view) => {
      this._date = iso(date);
      this._view = view;
      this.update();
      this.emit('su-change', { date: this._date, view });
    };
    const step = (by) => {
      const d = this.date;
      go(this.view === 'month' ? day(d.getFullYear(), d.getMonth() + by, 1) : plus(d, by * (this.view === 'week' ? 7 : 1)));
    };
    this.$('[data-key=prev]').onclick = () => step(-1);
    this.$('[data-key=next]').onclick = () => step(1);
    this.$$('[data-view]').forEach((b) => (b.onclick = () => go(this.date, b.dataset.view)));
    this.$$('[data-day]').forEach((b) => (b.onclick = () => go(parseDay(b.dataset.day), 'day')));
    this.$$('[data-event]').forEach((b) => (b.onclick = () => this.emit('su-select', { id: b.dataset.event })));
    const scroll = this.$('.scroll');
    if (scroll) {
      scroll.scrollTop = Number(this.getAttribute('first-hour') ?? 7) * HOUR;
      // Open with the chosen day in view.
      const chosen = this.$(`.head [data-day="${iso(this.date)}"]`);
      if (chosen) scroll.scrollLeft = chosen.parentElement.offsetLeft - 48;
    }
  }
}
define('su-event-calendar', EventCalendar, ['events', 'date', 'view', 'first-hour']);
