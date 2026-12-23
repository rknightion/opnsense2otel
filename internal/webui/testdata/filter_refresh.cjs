const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { setImmediate: settle } = require('node:timers/promises');
const test = require('node:test');
const { runInNewContext } = require('node:vm');

const page = readFileSync(0, 'utf8');
const scripts = [...page.matchAll(/<script\b[^>]*>([\s\S]*?)<\/script>/g)].map(([, script]) => script);
const bodies = { collTable: 'collBody', cardMetrics: 'cardMetricsBody', devTable: 'devBody', ifxTable: 'ifxBody' };

// The console code runs unchanged. Model just the DOM used by the filter and
// row renderers; stub fetch and the poll clock so no network or timers run.
class Element extends EventTarget {
  children = [];
  attrs = new Map();
  hidden = false;
  value = '';
  text = '';
  className = '';
  classList = { contains: (name) => this.className.split(/\s+/).includes(name) };

  get cells() { return this.children; }
  get textContent() { return this.text + this.children.map((child) => child.textContent).join(''); }
  set textContent(value) { this.text = String(value); this.children = []; }
  appendChild(child) { this.children.push(child); return child; }
  getAttribute(name) { return this.attrs.get(name); }
  setAttribute(name, value) {
    this.attrs.set(name, value);
    if (name === 'class') this.className = value;
  }
}

function consoleFixture() {
  const nodes = new Map([...Object.values(bodies), 'tabs', 'devReload', 'ifxReload', 'devMatch']
    .map((id) => [id, new Element()]));
  const inputs = new Map([...page.matchAll(/<input\b[^>]*\bdata-filter-table="([^"]+)"/g)].map(([, id]) => {
    const input = new Element();
    input.setAttribute('data-filter-table', id);
    return [id, input];
  }));
  const rows = (table) => nodes.get(bodies[table]).children;
  const document = {
    getElementById: (id) => nodes.get(id) ?? null,
    querySelectorAll(selector) {
      if (selector === 'input[data-filter-table]') return [...inputs.values()];
      if (selector === 'section[data-tab]' || selector === '#tabs .tab-btn') return [];
      return rows(selector.match(/^#(\w+) tbody tr$/)[1]);
    },
    querySelector: (selector) => inputs.get(selector.match(/^input\[data-filter-table="(\w+)"\]$/)[1]) ?? null,
    createElement: () => new Element(),
    createTextNode(text) { const node = new Element(); node.textContent = text; return node; },
  };
  let names = ['amber-first', 'indigo-first'];
  const payloads = {
    '/api/status.json': () => ({
      Collectors: names.map((Display) => ({ Display, State: 'ok' })),
      Cardinality: { TopMetrics: names.map((Name) => ({ Name })) },
    }),
    '/api/devices.json': () => ({ Report: { Devices: names.map((Hostname) => ({ Hostname })) } }),
    '/api/ifindex.json': () => ({ Rows: names.map((Name) => ({ Name })) }),
  };
  const timers = new Map();
  runInNewContext(scripts.join('\n'), {
    document, window: new EventTarget(), location: { hash: '' },
    getComputedStyle: () => ({ flexDirection: 'row' }),
    setInterval: (fn, ms) => timers.set(ms, fn),
    fetch: async (url) => ({ ok: true, json: payloads[url] }),
  });
  return {
    rows, input: (table) => inputs.get(table), matchCount: () => nodes.get('devMatch').textContent,
    async refresh(button, nextNames = names) {
      names = nextNames;
      if (button) nodes.get(button).dispatchEvent(new Event('click'));
      else timers.get(1234)();
      await settle();
    },
  };
}

function type(input, value) {
  input.value = value;
  input.dispatchEvent(new Event('input'));
}

for (const [table, column, button] of [
  ['collTable', 0, null], ['cardMetrics', 0, null], ['devTable', 2, 'devReload'], ['ifxTable', 2, 'ifxReload'],
]) {
  test(`${table} keeps its visible subset after refresh`, async () => {
    const ui = consoleFixture();
    // Let the initial status fetch finish before starting another refresh.
    await settle();
    if (button) await ui.refresh(button);
    const input = ui.input(table);
    const visible = () => ui.rows(table).filter((row) => !row.hidden).map((row) => row.cells[column].textContent);
    type(input, 'AmBeR');
    assert.deepEqual(visible(), ['amber-first']);

    await ui.refresh(button, ['indigo-next', 'amber-next']);
    assert.equal(input.value, 'AmBeR');
    assert.deepEqual(visible(), ['amber-next'], 'refresh exposed non-matching rows');
    if (table === 'devTable') assert.equal(ui.matchCount(), '1 of 2');

    await ui.refresh(button, ['amber-last', 'indigo-last']);
    assert.deepEqual(visible(), ['amber-last']);
    type(input, '');
    assert.deepEqual(visible(), ['amber-last', 'indigo-last']);
    await ui.refresh(button, ['amber-final', 'indigo-final']);
    assert.deepEqual(visible(), ['amber-final', 'indigo-final']);
  });
}

test('the empty Devices message stays visible with a filter', async () => {
  const ui = consoleFixture();
  await ui.refresh('devReload', []);
  type(ui.input('devTable'), 'amber');
  const [row] = ui.rows('devTable');
  assert.equal(row.hidden, false, 'filter hid the empty Devices message');
  assert.equal(ui.matchCount(), '0 of 0');
});
