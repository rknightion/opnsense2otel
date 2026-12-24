const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { setImmediate: settle } = require('node:timers/promises');
const test = require('node:test');
const { runInNewContext } = require('node:vm');

const page = readFileSync(0, 'utf8');
const scripts = [...page.matchAll(/<script\b[^>]*>([\s\S]*?)<\/script>/g)].map(([, script]) => script);
const bodies = { collTable: 'collBody', cardMetrics: 'cardMetricsBody', devTable: 'devBody', ifxTable: 'ifxBody' };

// The console code runs unchanged. Model just the DOM used by the filter,
// polling, reload controls, and row renderers; stub fetch and timers so no
// network or real wall-clock waits run.
class Element extends EventTarget {
  children = [];
  attrs = new Map();
  hidden = false;
  disabled = false;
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

function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

function consoleFixture() {
  const staticIds = [...Object.values(bodies), 'tabs', 'devReload', 'ifxReload', 'refreshNow', 'devMatch', 'staleBanner', 'devError', 'ifxError', 'devCacheAge'];
  const nodes = new Map(staticIds.map((id) => [id, new Element()]));

  for (const [id, tag] of [['cardGrowthHeading', 'div'], ['cardGrowthWrap', 'div'], ['cardGrowthBody', 'tbody']]) {
    const match = page.match(new RegExp(`<${tag}\\b([^>]*\\bid="${id}"[^>]*)>`));
    if (match) {
      const el = new Element();
      el.hidden = /\bhidden\b/.test(match[1]);
      nodes.set(id, el);
    }
  }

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
    createElementNS: () => new Element(),
    createTextNode(text) { const node = new Element(); node.textContent = text; return node; },
  };

  let names = ['amber-first', 'indigo-first'];
  let growth = [];
  const payloads = {
    '/api/status.json': () => ({
      Collectors: names.map((Display) => ({ Display, State: 'ok' })),
      Cardinality: { TopMetrics: names.map((Name) => ({ Name })), Growth: growth },
    }),
    '/api/devices.json': () => ({ Report: { Devices: names.map((Hostname) => ({ Hostname })) } }),
    '/api/ifindex.json': () => ({ Rows: names.map((Name) => ({ Name })) }),
  };

  const intervals = new Map();
  let nextTimeoutId = 1;
  const timeouts = new Map();
  const fetchCalls = [];
  const queuedFetches = new Map();

  function enqueueFetch(url, handler) {
    if (!queuedFetches.has(url)) queuedFetches.set(url, []);
    queuedFetches.get(url).push(handler);
  }

  function fetchStub(url, opts) {
    const call = { url, opts };
    fetchCalls.push(call);
    const queue = queuedFetches.get(url);
    if (queue && queue.length) return queue.shift()(url, opts, call);
    return Promise.resolve({ ok: true, json: async () => payloads[url]() });
  }

  runInNewContext(scripts.join('\n'), {
    document, window: new EventTarget(), location: { hash: '' },
    getComputedStyle: () => ({ flexDirection: 'row' }),
    AbortController, DOMException,
    setInterval: (fn, ms) => intervals.set(ms, fn),
    setTimeout: (fn, ms) => {
      const id = nextTimeoutId++;
      timeouts.set(id, { id, fn, ms });
      return id;
    },
    clearTimeout: (id) => { timeouts.delete(id); },
    fetch: fetchStub,
  });

  return {
    rows,
    node: (id) => nodes.get(id) ?? null,
    input: (table) => inputs.get(table),
    matchCount: () => nodes.get('devMatch').textContent,
    fetchCalls: (url) => url ? fetchCalls.filter((c) => c.url === url) : fetchCalls,
    activeTimeouts: () => [...timeouts.values()],
    fireTimeout(id) {
      const t = timeouts.get(id);
      if (!t) throw new Error(`no active timeout ${id}`);
      timeouts.delete(id);
      t.fn();
    },
    tickPoll() { intervals.get(1234)(); },
    tickFreshness() { intervals.get(1000)(); },
    holdNext(url) {
      const d = deferred();
      let capturedOpts = null;
      enqueueFetch(url, (_url, opts) => {
        capturedOpts = opts;
        if (opts && opts.signal) {
          if (opts.signal.aborted) d.reject(new DOMException('The operation was aborted', 'AbortError'));
          else opts.signal.addEventListener('abort', () => d.reject(new DOMException('The operation was aborted', 'AbortError')), { once: true });
        }
        return d.promise;
      });
      return {
        signal: () => capturedOpts && capturedOpts.signal,
        resolveOk: (body) => d.resolve({ ok: true, json: async () => body ?? payloads[url]() }),
        resolveStatus: (status) => d.resolve({ ok: false, status, json: async () => ({}) }),
        reject: (err) => d.reject(err),
      };
    },
    setGrowth(nextGrowth) { growth = nextGrowth; },
    async refresh(button, nextNames = names) {
      names = nextNames;
      if (button) nodes.get(button).dispatchEvent(new Event('click'));
      else intervals.get(1234)();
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

test('AC1: two poll ticks with an unresolved fetch call fetch once', async () => {
  const ui = consoleFixture();
  await settle();
  const baseCount = ui.fetchCalls('/api/status.json').length;

  const pending = ui.holdNext('/api/status.json');
  ui.tickPoll();
  assert.equal(ui.fetchCalls('/api/status.json').length, baseCount + 1);

  ui.tickPoll();
  await settle();
  assert.equal(ui.fetchCalls('/api/status.json').length, baseCount + 1, 'second tick started a concurrent poll fetch');

  pending.resolveOk();
  await settle();

  ui.tickPoll();
  await settle();
  assert.equal(ui.fetchCalls('/api/status.json').length, baseCount + 2, 'poll did not resume after in-flight fetch resolved');
});

test('AC2: rejected or aborted poll puts error in #staleBanner and next successful poll clears it', async () => {
  const ui = consoleFixture();
  await settle();
  const banner = ui.node('staleBanner');

  // Rejected poll puts error message and last successful update time in banner.
  const rejected = ui.holdNext('/api/status.json');
  ui.tickPoll();
  rejected.reject(new Error('network unreachable'));
  await settle();
  assert.equal(banner.className, 'show');
  assert.match(banner.textContent, /network unreachable/);
  assert.match(banner.textContent, /last successful update/);

  // Freshness tick keeps the error message visible.
  ui.tickFreshness();
  assert.equal(banner.className, 'show');
  assert.match(banner.textContent, /network unreachable/);

  // Next successful poll runs and clears banner.
  await ui.refresh(null);
  assert.equal(banner.className, '');
  assert.equal(banner.textContent, '');

  // Timed-out poll aborts via AbortController (~10s) and puts error in banner.
  const hung = ui.holdNext('/api/status.json');
  ui.tickPoll();
  const pollTimeouts = ui.activeTimeouts();
  assert.equal(pollTimeouts.length, 1, 'poll should arm a timeout timer');
  assert.ok(pollTimeouts[0].ms >= 5000 && pollTimeouts[0].ms <= 15000, `poll timeout ${pollTimeouts[0].ms}ms not ~10s`);
  ui.fireTimeout(pollTimeouts[0].id);
  await settle();

  assert.equal(hung.signal().aborted, true, 'AbortController signal was not aborted on timeout');
  assert.equal(banner.className, 'show');
  assert.match(banner.textContent, /timed out|abort/i);
  assert.match(banner.textContent, /last successful update/);

  // Next successful poll clears it again.
  await ui.refresh(null);
  assert.equal(banner.className, '');
  assert.equal(banner.textContent, '');
});

for (const [buttonId, url, isDevices] of [
  ['devReload', '/api/devices.json', true],
  ['ifxReload', '/api/ifindex.json', false],
]) {
  test(`AC3: ${buttonId} blocks concurrent clicks and re-enables after success and failure`, async () => {
    const ui = consoleFixture();
    await settle();
    const btn = ui.node(buttonId);
    assert.equal(btn.disabled, false);

    // Pending request disables control and ignores second click.
    const first = ui.holdNext(url);
    btn.dispatchEvent(new Event('click'));
    assert.equal(btn.disabled, true, `${buttonId} must be disabled while request runs`);
    assert.equal(ui.fetchCalls(url).length, 1);

    if (isDevices) {
      const devTimeouts = ui.activeTimeouts();
      assert.equal(devTimeouts.length, 1, 'devices reload should arm a timeout timer');
      assert.ok(devTimeouts[0].ms > 20000 && devTimeouts[0].ms <= 35000, `devices timeout ${devTimeouts[0].ms}ms must exceed server 20s`);
    }

    btn.dispatchEvent(new Event('click'));
    await settle();
    assert.equal(ui.fetchCalls(url).length, 1, `second click on ${buttonId} issued a second fetch`);
    assert.equal(btn.disabled, true);

    first.resolveOk();
    await settle();
    assert.equal(btn.disabled, false, `${buttonId} must re-enable after success`);

    // Rejected request disables while running and re-enables after failure.
    const failing = ui.holdNext(url);
    btn.dispatchEvent(new Event('click'));
    assert.equal(btn.disabled, true);
    assert.equal(ui.fetchCalls(url).length, 2);
    failing.reject(new Error('upstream failed'));
    await settle();
    assert.equal(btn.disabled, false, `${buttonId} must re-enable after failure`);

    if (isDevices) {
      // Devices JSON 200 with Error field must also re-enable.
      const softErr = ui.holdNext(url);
      btn.dispatchEvent(new Event('click'));
      assert.equal(btn.disabled, true);
      softErr.resolveOk({ Error: 'firewall unreachable' });
      await settle();
      assert.equal(btn.disabled, false, 'devReload must re-enable after envelope Error');
    }
  });
}

test('AC4: Growth goes empty, populated, empty across polls without a reload', async () => {
  const ui = consoleFixture();
  await settle();

  const heading = ui.node('cardGrowthHeading');
  const wrap = ui.node('cardGrowthWrap');
  const body = ui.node('cardGrowthBody');
  assert.ok(heading, 'cardGrowthHeading missing from rendered HTML');
  assert.ok(wrap, 'cardGrowthWrap missing from rendered HTML');
  assert.ok(body, 'cardGrowthBody missing from rendered HTML');
  assert.equal(heading.hidden, true);
  assert.equal(wrap.hidden, true);
  assert.equal(body.children.length, 0);

  // Populated poll shows heading and rebuilds table rows.
  ui.setGrowth([
    { Name: 'opnsense_pf_states', Series: 42, PerMin: 3.5 },
    { Name: 'opnsense_gateways_rtt', Series: 12, PerMin: -1.2 },
  ]);
  await ui.refresh(null);
  assert.equal(heading.hidden, false);
  assert.equal(wrap.hidden, false);
  assert.equal(body.children.length, 2);
  assert.equal(body.children[0].cells[0].textContent, 'opnsense_pf_states');
  assert.equal(body.children[0].cells[1].textContent, '42');
  assert.equal(body.children[0].cells[2].textContent, '+3.5');
  assert.equal(body.children[1].cells[0].textContent, 'opnsense_gateways_rtt');
  assert.equal(body.children[1].cells[2].textContent, '-1.2');

  // Subsequent empty poll hides heading and table again and clears rows.
  ui.setGrowth([]);
  await ui.refresh(null);
  assert.equal(heading.hidden, true);
  assert.equal(wrap.hidden, true);
  assert.equal(body.children.length, 0);
});
