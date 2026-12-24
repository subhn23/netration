import { SuControl, SuElement, define, esc, json } from './base.js';
import { Calendar } from './inputs.js';

/** Picks a first and last day. `value` is `2026-12-24/2026-12-28`. */
class DateRangePicker extends Calendar {
  static styles = `${Calendar.styles} .grid button.inside:not([aria-pressed=true]) { background: var(--su-layer-raised); }`;
  ends() {
    return this.value ? this.value.split('/') : [];
  }
  anchor() {
    return this.ends()[0] ?? '';
  }
  mark(d) {
    const [a, b] = this._start ? [this._start, this._start] : this.ends();
    const note = `${d === a ? ', range start' : ''}${d === b ? ', range end' : ''}`;
    return { pressed: d === a || d === b, inside: d > a && d < b, note: this._start ? '' : note };
  }
  pick(d) {
    if (!this._start) {
      this._start = d;
    } else {
      const [a, b] = [this._start, d].sort();
      this._start = undefined;
      this.choose(`${a}/${b}`);
    }
    this.update();
  }
  render() {
    return `<div class="caption">${esc(this.getAttribute('label'))}</div>
      <div class="caption" role="status">${this._start ? 'Choose the last day' : this.value ? esc(this.ends().join(' to ')) : 'Choose the first day'}</div>${super.render()}`;
  }
  formResetCallback() {
    this._start = undefined;
    super.formResetCallback();
  }
}
define('su-date-range-picker', DateRangePicker, ['label', 'value', 'min', 'max']);

export function formatBytes(bytes) {
  if (bytes < 1024) return `${bytes} B`;
  let size = bytes / 1024;
  let unit = 'KB';
  for (const next of ['MB', 'GB']) {
    if (size < 1024) break;
    size /= 1024;
    unit = next;
  }
  return `${size.toFixed(size < 10 ? 1 : 0)} ${unit}`;
}

/** Why a file is not acceptable, or ''. The server must check again. */
export function checkFile(file, accept, maxBytes) {
  const rules = (accept ?? '').split(',').map((r) => r.trim().toLowerCase()).filter(Boolean);
  const name = file.name.toLowerCase();
  const ok = !rules.length || rules.some((r) =>
    r.startsWith('.') ? name.endsWith(r) : r.endsWith('/*') ? file.type.startsWith(r.slice(0, -1)) : file.type === r);
  if (!ok) return `Only ${rules.join(', ')} files are accepted`;
  if (maxBytes && file.size > maxBytes) return `Larger than ${formatBytes(maxBytes)}`;
  return '';
}

/**
 * A drop zone with a file list. Accepted files are submitted with the form.
 * To upload as they are added, set
 * `el.upload = async (file, onProgress, signal) => {}`.
 */
class FileUpload extends SuControl {
  static styles = `
    .zone { display: grid; justify-items: center; gap: 8px; padding: 24px; text-align: center; background: var(--su-layer); border: 1px solid var(--su-border-strong); }
    .zone.over { background: var(--su-layer-raised); border: 2px solid var(--su-accent); }
    .pick { border-color: var(--su-accent-text); color: var(--su-accent-text); }
    ul { list-style: none; margin: 0; padding: 0; }
    li { display: flex; flex-wrap: wrap; align-items: center; padding-inline-start: 12px; border-bottom: 1px solid var(--su-border); }
    .name { flex: 1; min-width: 0; overflow-wrap: anywhere; } small { display: block; color: var(--su-text-subtle); } small.bad { color: var(--su-negative); }
    progress { width: 100%; height: 4px; appearance: none; border: 0; background: var(--su-border); }
    progress::-webkit-progress-bar { background: var(--su-border); } progress::-webkit-progress-value { background: var(--su-accent); }`;
  get entries() {
    return (this._entries ??= []);
  }
  /** The accepted files. */
  get files() {
    return this.entries.filter((e) => !e.refused).map((e) => e.file);
  }
  commit() {
    const data = new FormData();
    const name = this.getAttribute('name') ?? 'file';
    this.files.forEach((f) => data.append(name, f));
    this.internals.setFormValue(data);
    const missing = this.hasAttribute('required') && !this.files.length;
    this.internals.setValidity(missing ? { valueMissing: true } : {}, missing ? 'Please choose a file' : '', this.$('.pick') ?? undefined);
  }
  formResetCallback() {
    this.entries.forEach((e) => e.abort?.abort());
    this._entries = [];
    this.update();
    this.commit();
  }
  add(list) {
    let files = [...list];
    const multiple = this.hasAttribute('multiple');
    if (!multiple) {
      files = files.slice(0, 1);
      if (files.length) {
        this.entries.forEach((e) => e.abort?.abort());
        this._entries = [];
      }
    }
    for (const file of files) {
      const error = checkFile(file, this.getAttribute('accept'), Number(this.getAttribute('max-size') ?? 0));
      const entry = { id: (this._next = (this._next ?? 0) + 1), file, error, refused: !!error };
      this.entries.push(entry);
      if (!error) this.send(entry);
    }
    this.update();
    this.commit();
    this.emit('su-change', { files: this.files });
  }
  remove_(id) {
    const entry = this.entries.find((e) => e.id === id);
    entry?.abort?.abort();
    this._entries = this.entries.filter((e) => e !== entry);
    this.update();
    this.commit();
    this.emit('su-change', { files: this.files });
  }
  async send(entry) {
    if (!this.upload) return;
    const abort = (entry.abort = new AbortController());
    entry.error = '';
    entry.progress = 0;
    this.update();
    try {
      await this.upload(entry.file, (p) => {
        if (abort.signal.aborted) return;
        entry.progress = Math.max(0, Math.min(1, p));
        this.update();
      }, abort.signal);
      entry.progress = 1;
    } catch {
      entry.error = 'Upload failed';
    }
    if (!abort.signal.aborted) this.update();
  }
  render() {
    const label = esc(this.getAttribute('label'));
    const hint = this.getAttribute('hint');
    return `<div class="caption">${label}</div>
      <div class="zone"><span class="caption">Drop files here, or</span>
        <button type="button" class="pick" data-key="pick" aria-label="Choose files for ${label}">Choose files</button>
        ${hint ? `<span class="caption">${esc(hint)}</span>` : ''}</div>
      <input type="file" hidden accept="${esc(this.getAttribute('accept'))}" ${this.hasAttribute('multiple') ? 'multiple' : ''}>
      <ul aria-live="polite">${this.entries.map((e) => {
        const name = esc(e.file.name);
        const uploading = !e.error && e.progress !== undefined && e.progress < 1;
        const state = e.error || (e.progress === undefined ? 'Ready' : e.progress >= 1 ? 'Uploaded' : `${Math.round(e.progress * 100)}%`);
        return `<li><div class="name">${name}<small class="${e.error ? 'bad' : ''}">${formatBytes(e.file.size)} · ${esc(state)}</small></div>
          ${e.error && !e.refused ? `<button type="button" class="quiet" data-key="y${e.id}" data-retry="${e.id}" aria-label="Retry ${name}">↻</button>` : ''}
          <button type="button" class="quiet" data-key="x${e.id}" data-remove="${e.id}" aria-label="Remove ${name}">×</button>
          ${uploading ? `<progress max="1" value="${e.progress}" aria-label="Uploading ${name}"></progress>` : ''}</li>`;
      }).join('')}</ul>`;
  }
  wire() {
    const zone = this.$('.zone');
    const input = this.$('input');
    this.$('.pick').onclick = () => input.click();
    input.onchange = () => this.add(input.files);
    zone.ondragover = (e) => { e.preventDefault(); zone.classList.add('over'); };
    zone.ondragleave = (e) => { if (!zone.contains(e.relatedTarget)) zone.classList.remove('over'); };
    zone.ondrop = (e) => { e.preventDefault(); zone.classList.remove('over'); this.add(e.dataTransfer.files); };
    this.$$('[data-remove]').forEach((b) => (b.onclick = () => this.remove_(Number(b.dataset.remove))));
    this.$$('[data-retry]').forEach((b) => (b.onclick = () => this.send(this.entries.find((e) => e.id === Number(b.dataset.retry)))));
  }
}
define('su-file-upload', FileUpload, ['label', 'hint', 'accept', 'multiple']);

/**
 * A table of nested rows. Sorting reorders siblings only.
 * rows='[{"id":"a","name":"Assets","children":[...]}]'
 */
class TreeTable extends SuElement {
  static styles = `.wrap { overflow-x: auto; } table { width: 100%; border-collapse: collapse; font-size: .875rem; }
    th, td { height: 48px; padding: 0 12px; text-align: start; white-space: nowrap; border-bottom: 1px solid var(--su-border); }
    th { background: var(--su-layer-raised); } th button { width: 100%; padding: 0; font-weight: 600; } .num, .num button { text-align: end; }
    tbody tr { cursor: pointer; } tbody tr:hover, tr[aria-selected=true] { background: var(--su-layer-raised); }
    tr:focus-visible { outline: 2px solid var(--su-focus); outline-offset: -2px; }
    .twist { display: inline-block; width: 20px; }`;
  flatten(rows, depth, out = []) {
    const sorted = [...rows];
    if (this._sort) {
      const { key, down } = this._sort;
      sorted.sort((a, b) => {
        const x = a[key], y = b[key];
        const n = typeof x === 'number' && typeof y === 'number' ? x - y : String(x ?? '').localeCompare(String(y ?? ''));
        return down ? -n : n;
      });
    }
    for (const row of sorted) {
      out.push({ row, depth });
      if (this._open.has(String(row.id))) this.flatten(row.children ?? [], depth + 1, out);
    }
    return out;
  }
  render() {
    this._open ??= new Set(json(this, 'open', []));
    const columns = json(this, 'columns', []);
    const rows = this.flatten(json(this, 'rows', []), 0);
    if (!rows.some(({ row }) => String(row.id) === this._at)) this._at = String(rows[0]?.row.id ?? '');
    const num = (c) => (c.type === 'number' ? 'num' : '');
    return `<div class="wrap"><table role="treegrid" aria-label="${esc(this.getAttribute('label') ?? 'Table')}"><thead><tr>${columns.map((c) => {
      const dir = this._sort?.key === c.key ? (this._sort.down ? 'descending' : 'ascending') : 'none';
      return c.sortable
        ? `<th scope="col" class="${num(c)}" aria-sort="${dir}"><button type="button" data-key="s${esc(c.key)}" data-col="${esc(c.key)}">${esc(c.title)} <span aria-hidden="true">${{ none: '↕', ascending: '↑', descending: '↓' }[dir]}</span></button></th>`
        : `<th scope="col" class="${num(c)}">${esc(c.title)}</th>`;
    }).join('')}</tr></thead><tbody>${rows.map(({ row, depth }) => {
      const id = String(row.id);
      const branch = !!row.children?.length;
      const open = this._open.has(id);
      return `<tr data-key="r${esc(id)}" data-id="${esc(id)}" aria-level="${depth + 1}" tabindex="${id === this._at ? 0 : -1}"
        aria-selected="${id === this._selected}" ${branch ? `aria-expanded="${open}"` : ''}>${columns.map((c, i) =>
        i === 0
          ? `<td style="padding-inline-start:${12 + depth * 20}px"><span class="twist" aria-hidden="true">${branch ? (open ? '▾' : '▸') : ''}</span>${esc(row[c.key])}</td>`
          : `<td class="${num(c)}">${esc(row[c.key])}</td>`).join('')}</tr>`;
    }).join('')}</tbody></table></div>`;
  }
  wire() {
    this.$$('th button').forEach((b) => (b.onclick = () => {
      const key = b.dataset.col;
      this._sort = this._sort?.key !== key ? { key, down: false } : this._sort.down ? null : { key, down: true };
      this.update();
    }));
    const rows = this.$$('tbody tr');
    const go = (i) => {
      const next = rows[Math.max(0, Math.min(rows.length - 1, i))];
      rows.forEach((r) => (r.tabIndex = r === next ? 0 : -1));
      this._at = next.dataset.id;
      next.focus();
    };
    rows.forEach((tr, i) => {
      const id = tr.dataset.id;
      const branch = tr.hasAttribute('aria-expanded');
      const set = (open) => { open ? this._open.add(id) : this._open.delete(id); this.update(); };
      const select = () => {
        this._at = this._selected = id;
        branch ? set(!this._open.has(id)) : this.update();
        this.$(`[data-key="r${CSS.escape(id)}"]`).focus();
        this.emit('su-select', { id });
      };
      tr.onclick = select;
      tr.onkeydown = (e) => {
        const act = {
          ArrowDown: () => go(i + 1), ArrowUp: () => go(i - 1), Home: () => go(0), End: () => go(rows.length - 1),
          ArrowRight: () => branch && set(true), ArrowLeft: () => branch && set(false),
          Enter: select, ' ': select,
        }[e.key];
        if (act) { e.preventDefault(); act(); }
      };
    });
  }
}
define('su-tree-table', TreeTable, ['columns', 'rows', 'open', 'label']);
