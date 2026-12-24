import { SuElement, SuControl, define, esc, json, field, describe } from './base.js';

class Button extends SuElement {
  static styles = `
    :host { display: inline-block; }
    button { display: flex; align-items: center; justify-content: space-between; gap: 32px;
             width: 100%; font-size: .875rem; }
    .primary { background: var(--su-accent); color: var(--su-on-accent); padding-inline-end: 48px; }
    .secondary { background: var(--su-secondary); color: var(--su-on-secondary); padding-inline-end: 48px; }
    .tertiary { border-color: var(--su-accent-text); color: var(--su-accent-text); padding-inline-end: 48px; }
    .ghost { color: var(--su-accent-text); }
    .primary:hover, .secondary:hover { filter: brightness(1.12); }
    .tertiary:hover { background: var(--su-accent); color: var(--su-on-accent); }
    .ghost:hover { background: var(--su-layer-raised); }
    button:disabled, button:disabled:hover { background: var(--su-border); color: var(--su-text); opacity: .5; filter: none; }`;
  render() {
    const kind = this.getAttribute('kind') ?? 'primary';
    return `<button part="button" type="button" class="${esc(kind)}" ${this.hasAttribute('disabled') ? 'disabled' : ''}>
      <span><slot></slot></span><slot name="icon"></slot></button>`;
  }
  wire() {
    // type="submit" on the host submits the surrounding form.
    this.$('button').onclick = () => {
      if (this.getAttribute('type') === 'submit') this.closest('form')?.requestSubmit();
    };
  }
}
define('su-button', Button, ['kind', 'disabled']);

class IconButton extends SuElement {
  static styles = `:host { display: inline-block; } button { display: grid; place-items: center; padding: 0; text-align: center; }`;
  render() {
    return `<button class="quiet" type="button" aria-label="${esc(this.getAttribute('label'))}"
      ${this.hasAttribute('disabled') ? 'disabled' : ''}><slot></slot></button>`;
  }
}
define('su-icon-button', IconButton, ['label', 'disabled']);

class TextField extends SuControl {
  static styles = `
    .box { display: flex; } input[aria-invalid], textarea[aria-invalid] { outline: 2px solid var(--su-negative); }
    button { color: var(--su-accent-text); flex: none; }`;
  type() {
    return this.getAttribute('type') ?? 'text';
  }
  render() {
    const secret = this.type() === 'password';
    const rows = Number(this.getAttribute('rows') ?? 1);
    const common = `id="c" data-key="c" ${describe(this)} placeholder="${esc(this.getAttribute('placeholder'))}"`;
    const control =
      rows > 1
        ? `<textarea ${common} rows="${rows}">${esc(this.value)}</textarea>`
        : `<div class="box"><input ${common} type="${esc(secret && this._shown ? 'text' : this.type())}"
             value="${esc(this.value)}" ${secret ? 'autocomplete="off" spellcheck="false"' : ''}>
           ${secret ? `<button type="button" data-key="show" class="quiet">${this._shown ? 'Hide' : 'Show'}</button>` : ''}
           ${this.trailing()}</div>`;
    return field(this, control);
  }
  trailing() {
    return '';
  }
  wire() {
    const input = this.$('#c');
    input.oninput = () => this.choose(input.value);
    input.onkeydown = (e) => {
      if (e.key === 'Enter' && input.tagName === 'INPUT') this.internals.form?.requestSubmit();
    };
    const show = this.$('[data-key=show]');
    if (show) show.onclick = () => { this._shown = !this._shown; this.update(); };
  }
}
const textAttrs = ['label', 'helper', 'error', 'type', 'placeholder', 'rows', 'disabled', 'required'];
define('su-text-field', TextField, textAttrs);

class SearchField extends TextField {
  type() {
    return 'search';
  }
}
define('su-search-field', SearchField, textAttrs);

class Checkbox extends SuControl {
  static styles = `label { cursor: pointer; }`;
  get checked() {
    return this._checked ?? this.hasAttribute('checked');
  }
  set checked(v) {
    this._checked = !!v;
    if (this.isConnected) this.update();
    this.commit();
  }
  commit() {
    this.internals.setFormValue(this.checked ? this.getAttribute('value') ?? 'on' : null);
  }
  formResetCallback() {
    this._checked = undefined;
    this.update();
    this.commit();
  }
  role() {
    return '';
  }
  render() {
    return `<label class="row"><input type="checkbox" data-key="c" ${this.role()}
      ${this.checked ? 'checked' : ''} ${this.hasAttribute('disabled') ? 'disabled' : ''}>
      <span><slot></slot></span></label>`;
  }
  wire() {
    const input = this.$('input');
    input.onchange = () => {
      this._checked = input.checked;
      this.commit();
      this.emit('su-change', { checked: input.checked });
    };
  }
}
define('su-checkbox', Checkbox, ['checked', 'disabled']);

class Switch extends Checkbox {
  static styles = `
    label { justify-content: space-between; flex-direction: row-reverse; cursor: pointer; }
    input[type=checkbox] { display: block; width: 48px; height: 24px; border: 0; background: var(--su-border-strong); position: relative; }
    input::after { content: ''; position: absolute; top: 4px; inset-inline-start: 4px; width: 16px; height: 16px; background: var(--su-on-accent); }
    input[type=checkbox]:checked { background: var(--su-accent); }
    input[type=checkbox]:checked::before { content: none; }
    input:checked::after { inset-inline-start: 28px; }
    span { flex: 1; }`;
  role() {
    return 'role="switch"';
  }
}
define('su-switch', Switch, ['checked', 'disabled']);

/** options='["a","b"]' or '[["id","Label"]]'. */
const options = (el) => json(el, 'options', []).map((o) => (Array.isArray(o) ? o : [o, o]));

class RadioGroup extends SuControl {
  static styles = `fieldset { border: 0; margin: 0; padding: 0; }`;
  render() {
    return `<fieldset><legend class="caption">${esc(this.getAttribute('label'))}</legend>
      ${options(this).map(([v, l]) => `<label class="row"><input type="radio" name="r" data-key="${esc(v)}"
        value="${esc(v)}" ${v === this.value ? 'checked' : ''}><span>${esc(l)}</span></label>`).join('')}</fieldset>`;
  }
  wire() {
    this.$$('input').forEach((i) => (i.onchange = () => this.choose(i.value)));
  }
}
define('su-radio-group', RadioGroup, ['label', 'options']);

class Select extends SuControl {
  render() {
    const hint = this.getAttribute('placeholder') ?? 'Select';
    return field(this, `<select id="c" data-key="c" ${describe(this)}>
      <option value="" disabled ${this.value ? '' : 'selected'}>${esc(hint)}</option>
      ${options(this).map(([v, l]) => `<option value="${esc(v)}" ${v === this.value ? 'selected' : ''}>${esc(l)}</option>`).join('')}
    </select>`);
  }
  wire() {
    const s = this.$('select');
    s.onchange = () => this.choose(s.value);
  }
}
define('su-select', Select, ['label', 'helper', 'error', 'options', 'placeholder', 'disabled', 'required']);

class ComboBox extends SuControl {
  render() {
    return field(this, `<input id="c" data-key="c" list="l" value="${esc(this.value)}" autocomplete="off" ${describe(this)}>
      <datalist id="l">${options(this).map(([v]) => `<option value="${esc(v)}">`).join('')}</datalist>`);
  }
  wire() {
    const i = this.$('input');
    i.oninput = () => this.choose(i.value);
  }
}
define('su-combo-box', ComboBox, ['label', 'helper', 'error', 'options', 'disabled', 'required']);

class Segmented extends SuControl {
  static styles = `
    div { display: inline-flex; flex-wrap: wrap; border: 1px solid var(--su-border-strong); }
    button { background: var(--su-layer); color: var(--su-text-subtle); text-align: center; }
    button[aria-pressed=true] { background: var(--su-text); color: var(--su-background); }`;
  render() {
    return `<div role="group" aria-label="${esc(this.getAttribute('label'))}">${options(this).map(([v, l]) =>
      `<button type="button" data-key="${esc(v)}" aria-pressed="${v === this.value}">${esc(l)}</button>`).join('')}</div>`;
  }
  wire() {
    this.$$('button').forEach((b) => (b.onclick = () => { this.choose(b.dataset.key); this.update(); }));
  }
}
define('su-segmented', Segmented, ['label', 'options', 'value']);

const num = (el, name, fallback) => Number(el.getAttribute(name) ?? fallback);

class Slider extends SuControl {
  render() {
    return `<label class="caption" for="c">${esc(this.getAttribute('label'))}</label>
      <input id="c" data-key="c" type="range" min="${num(this, 'min', 0)}" max="${num(this, 'max', 100)}"
        step="${num(this, 'step', 1)}" value="${esc(this.value || 0)}" ${this.hasAttribute('disabled') ? 'disabled' : ''}>`;
  }
  wire() {
    const i = this.$('input');
    i.oninput = () => this.choose(i.value);
  }
}
define('su-slider', Slider, ['label', 'min', 'max', 'step', 'value', 'disabled']);

class RangeSlider extends SuControl {
  get value() {
    return this._value ?? `${num(this, 'start', num(this, 'min', 0))},${num(this, 'end', num(this, 'max', 100))}`;
  }
  set value(v) {
    super.value = v;
  }
  render() {
    const [a, b] = this.value.split(',');
    const label = esc(this.getAttribute('label'));
    const input = (k, v, name) => `<input type="range" data-key="${k}" aria-label="${label} ${name}"
      min="${num(this, 'min', 0)}" max="${num(this, 'max', 100)}" value="${esc(v)}">`;
    return `<div class="caption">${label}: <output>${esc(a)} to ${esc(b)}</output></div>
      ${input('a', a, 'minimum')}${input('b', b, 'maximum')}`;
  }
  wire() {
    const [a, b] = this.$$('input');
    const sync = (moved) => {
      // The bounds cannot cross.
      if (Number(a.value) > Number(b.value)) moved.value = (moved === a ? b : a).value;
      this.$('output').textContent = `${a.value} to ${b.value}`;
      this.choose(`${a.value},${b.value}`);
    };
    a.oninput = () => sync(a);
    b.oninput = () => sync(b);
  }
}
define('su-range-slider', RangeSlider, ['label', 'min', 'max', 'start', 'end']);

class SpinButton extends SuControl {
  static styles = `div { display: inline-flex; border: 1px solid var(--su-border-strong); }
    input { width: 5em !important; text-align: center; background: transparent !important; border: 0 !important; }`;
  render() {
    const label = esc(this.getAttribute('label'));
    return `<div><button type="button" class="quiet" data-key="down" aria-label="Decrease ${label}">−</button>
      <input type="number" data-key="c" aria-label="${label}" min="${num(this, 'min', 0)}" max="${num(this, 'max', 100)}"
        step="${num(this, 'step', 1)}" value="${esc(this.value || num(this, 'min', 0))}">
      <button type="button" class="quiet" data-key="up" aria-label="Increase ${label}">+</button></div>`;
  }
  wire() {
    const i = this.$('input');
    const set = (v) => {
      const next = Math.min(num(this, 'max', 100), Math.max(num(this, 'min', 0), v));
      i.value = next;
      this.choose(next);
    };
    i.onchange = () => set(Number(i.value));
    this.$('[data-key=down]').onclick = () => set(Number(i.value) - num(this, 'step', 1));
    this.$('[data-key=up]').onclick = () => set(Number(i.value) + num(this, 'step', 1));
  }
}
define('su-spin-button', SpinButton, ['label', 'min', 'max', 'step', 'value']);

class Rating extends SuControl {
  static styles = `fieldset { border: 0; margin: 0; padding: 0; display: flex; }
    button { padding: 0; text-align: center; font-size: 1.5rem; color: var(--su-border-strong); border-bottom: 3px solid transparent; }
    button.on { color: var(--su-accent-text); } button[aria-pressed=true] { border-bottom-color: var(--su-accent); }`;
  render() {
    const max = num(this, 'max', 5);
    const stars = Array.from({ length: max }, (_, n) => n + 1);
    const value = Number(this.value);
    const label = esc(this.getAttribute('label'));
    if (this.hasAttribute('readonly')) {
      return `<div role="img" aria-label="${label}: ${value} of ${max}">${stars.map((n) => (n <= value ? '★' : '☆')).join('')}</div>`;
    }
    return `<fieldset aria-label="${label}">${stars.map((n) => `<button type="button" data-key="${n}"
      class="${n <= value ? 'on' : ''}" aria-pressed="${n === value}" aria-label="${n} of ${max}">${n <= value ? '★' : '☆'}</button>`).join('')}</fieldset>`;
  }
  wire() {
    this.$$('button').forEach((b) => (b.onclick = () => { this.choose(b.dataset.key); this.update(); }));
  }
}
define('su-rating', Rating, ['label', 'max', 'value', 'readonly']);

class Chip extends SuElement {
  static styles = `:host { display: inline-block; } .chip { display: inline-flex; border: 1px solid var(--su-border-strong); background: var(--su-layer); }
    .on { background: var(--su-text); color: var(--su-background); }`;
  render() {
    const on = this.hasAttribute('selected');
    const label = esc(this.getAttribute('label'));
    return `<span class="chip ${on ? 'on' : ''}"><button type="button" data-key="main" aria-pressed="${on}">${on ? '✓ ' : ''}${label}</button>
      ${this.hasAttribute('removable') ? `<button type="button" data-key="x" aria-label="Remove ${label}">×</button>` : ''}</span>`;
  }
  wire() {
    this.$('[data-key=main]').onclick = () => this.emit('su-select');
    const x = this.$('[data-key=x]');
    if (x) x.onclick = () => this.emit('su-remove');
  }
}
define('su-chip', Chip, ['label', 'selected', 'removable']);

class TagPicker extends SuControl {
  static styles = `select { width: auto !important; } .tag { border: 1px solid var(--su-border-strong); }`;
  chosen() {
    return this.value ? this.value.split(',') : [];
  }
  render() {
    const label = esc(this.getAttribute('label'));
    const chosen = this.chosen();
    const rest = options(this).filter(([v]) => !chosen.includes(v));
    return `<div class="caption">${label}</div><div class="inline">
      ${chosen.map((v) => `<button type="button" class="tag" data-key="${esc(v)}" aria-label="Remove ${esc(v)}">${esc(v)} ×</button>`).join('')}
      <select data-key="add" aria-label="Add to ${label}" ${rest.length ? '' : 'disabled'}><option value="">Add…</option>
        ${rest.map(([v, l]) => `<option value="${esc(v)}">${esc(l)}</option>`).join('')}</select></div>`;
  }
  wire() {
    const set = (list) => { this.choose(list.join(',')); this.update(); };
    this.$$('.tag').forEach((b) => (b.onclick = () => set(this.chosen().filter((v) => v !== b.dataset.key))));
    const s = this.$('select');
    s.onchange = () => s.value && set([...this.chosen(), s.value]);
  }
}
define('su-tag-picker', TagPicker, ['label', 'options', 'value']);

class ColorPicker extends SuControl {
  static styles = `div { display: flex; gap: 8px; align-items: end; } input[type=color] { width: 48px; height: 48px; padding: 0; border: 1px solid var(--su-border-strong); }`;
  get value() {
    return this._value ?? this.getAttribute('value') ?? '#0F62FE';
  }
  set value(v) {
    super.value = v;
  }
  render() {
    return `<label class="caption" for="c">${esc(this.getAttribute('label') ?? 'Colour')}</label><div>
      <input type="color" data-key="p" aria-label="Choose colour" value="${esc(this.value.toLowerCase())}">
      <input id="c" data-key="c" value="${esc(this.value)}"></div><div class="error" role="alert"></div>`;
  }
  wire() {
    const [picker, text] = this.$$('input');
    picker.oninput = () => { text.value = picker.value.toUpperCase(); this.choose(text.value); };
    text.oninput = () => {
      const ok = /^#[0-9a-f]{6}$/i.test(text.value);
      this.$('.error').textContent = ok ? '' : 'Enter a hex colour such as #0F62FE';
      if (ok) { picker.value = text.value.toLowerCase(); this.choose(text.value); }
    };
  }
}
define('su-color-picker', ColorPicker, ['label', 'value']);

class DatePicker extends SuControl {
  render() {
    return field(this, `<input id="c" data-key="c" type="date" value="${esc(this.value)}"
      min="${esc(this.getAttribute('min'))}" max="${esc(this.getAttribute('max'))}" ${describe(this)}>`);
  }
  wire() {
    const i = this.$('input');
    i.onchange = () => this.choose(i.value);
  }
}
const dateAttrs = ['label', 'helper', 'error', 'min', 'max', 'disabled', 'required'];
define('su-date-picker', DatePicker, dateAttrs);

class TimePicker extends DatePicker {
  render() {
    return field(this, `<input id="c" data-key="c" type="time" value="${esc(this.value)}"
      step="${num(this, 'step', 60)}" ${describe(this)}>`);
  }
}
define('su-time-picker', TimePicker, [...dateAttrs, 'step']);

const MONTHS = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'];
const iso = (d) => d.toISOString().slice(0, 10);

export class Calendar extends SuControl {
  static styles = `:host { max-width: 340px; } .bar { display: flex; align-items: center; } .bar span { flex: 1; text-align: center; }
    .grid { display: grid; grid-template-columns: repeat(7, 1fr); text-align: center; }
    .grid button { min-width: 0; min-height: 40px; padding: 0; text-align: center; }
    .grid button[aria-pressed=true] { background: var(--su-accent); color: var(--su-on-accent); }`;
  render() {
    const base = this._month ?? (this.anchor() || iso(new Date())).slice(0, 7);
    this._month = base;
    const [y, m] = base.split('-').map(Number);
    const first = new Date(Date.UTC(y, m - 1, 1));
    const days = new Date(Date.UTC(y, m, 0)).getUTCDate();
    const blanks = (first.getUTCDay() + 6) % 7;
    const min = this.getAttribute('min') ?? '';
    const max = this.getAttribute('max') ?? '9999-12-31';
    const cells = Array.from({ length: days }, (_, n) => {
      const d = iso(new Date(Date.UTC(y, m - 1, n + 1)));
      const { pressed, note = '', inside = false } = this.mark(d);
      return `<button type="button" class="quiet ${inside ? 'inside' : ''}" data-key="${d}" aria-label="${n + 1} ${MONTHS[m - 1]} ${y}${note}"
        aria-pressed="${pressed}" ${d < min || d > max ? 'disabled' : ''}>${n + 1}</button>`;
    });
    return `<div class="bar"><button type="button" class="quiet" data-key="prev" aria-label="Previous month">‹</button>
      <span aria-live="polite">${MONTHS[m - 1]} ${y}</span>
      <button type="button" class="quiet" data-key="next" aria-label="Next month">›</button></div>
      <div class="grid">${['Mo', 'Tu', 'We', 'Th', 'Fr', 'Sa', 'Su'].map((d) => `<div class="caption" aria-hidden="true">${d}</div>`).join('')}
      ${'<div></div>'.repeat(blanks)}${cells.join('')}</div>`;
  }
  wire() {
    const go = (by) => {
      const [y, m] = this._month.split('-').map(Number);
      this._month = iso(new Date(Date.UTC(y, m - 1 + by, 1))).slice(0, 7);
      this.update();
    };
    this.$('[data-key=prev]').onclick = () => go(-1);
    this.$('[data-key=next]').onclick = () => go(1);
    this.$$('.grid button').forEach((b) => (b.onclick = () => this.pick(b.dataset.key)));
  }
  /** The day whose month is shown first. */
  anchor() {
    return this.value;
  }
  mark(d) {
    return { pressed: d === this.value };
  }
  pick(d) {
    this.choose(d);
    this.update();
  }
}
define('su-calendar', Calendar, ['value', 'min', 'max']);
