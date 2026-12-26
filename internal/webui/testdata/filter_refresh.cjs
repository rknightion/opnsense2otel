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
  parentNode = null;
  style = {};
  hidden = false;
  disabled = false;
  value = '';
  text = '';
  textWrites = 0;
  className = '';
  classList = { contains: (name) => this.className.split(/\s+/).includes(name) };

  constructor(tagName = '') {
    super();
    this.tagName = tagName;
  }

  get cells() { return this.children; }
  get firstChild() { return this.children[0] ?? null; }
  get textContent() { return this.text + this.children.map((child) => child.textContent).join(''); }
  set textContent(value) { this.text = String(value); this.children = []; this.textWrites++; }
  appendChild(child) { child.parentNode = this; this.children.push(child); return child; }
  removeChild(child) {
    const idx = this.children.indexOf(child);
    if (idx >= 0) {
      this.children.splice(idx, 1);
      child.parentNode = null;
    }
    return child;
  }
  getBoundingClientRect() { return { left: 0, top: 0, width: 300, height: 110 }; }
  querySelector(selector) {
    if (selector.startsWith('.')) {
      const cls = selector.slice(1);
      return this.children.find((child) => child.classList.contains(cls)) ?? null;
    }
    return null;
  }
  getAttribute(name) { return this.attrs.get(name); }
  setAttribute(name, value) {
    this.attrs.set(name, value);
    if (name === 'class') this.className = value;
  }
  removeAttribute(name) {
    this.attrs.delete(name);
    if (name === 'class') this.className = '';
  }
}

function parseTagAttrs(tagAttrs) {
  const attrs = new Map();
  for (const [, name, val] of tagAttrs.matchAll(/\b([a-zA-Z0-9_-]+)="([^"]*)"/g)) {
    attrs.set(name, val);
  }
  return attrs;
}

function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

function consoleFixture(opts = {}) {
  const staticIds = [
    ...Object.values(bodies),
    'tabs', 'devReload', 'ifxReload', 'refreshNow',
    'staleBanner', 'devError', 'ifxError', 'devStatus', 'ifxStatus',
    'devCacheAge', 'themeToggle', 'ovCapture', 'ovCaptureSub', 'apiAuthzBody', 'updatedAgo',
  ];
  const nodes = new Map(staticIds.map((id) => [id, new Element()]));

  for (const [id, tag] of [
    ['cardGrowthHeading', 'div|h2'],
    ['cardGrowthWrap', 'div'],
    ['cardGrowthBody', 'tbody'],
    ['themeToggle', 'button'],
    ['staleBanner', 'div'],
    ['devError', 'div'],
    ['ifxError', 'div'],
    ['devStatus', 'div'],
    ['ifxStatus', 'div'],
    ['devMatch', 'span'],
  ]) {
    const match = page.match(new RegExp(`<(${tag})\\b([^>]*\\bid="${id}"[^>]*)>`));
    if (match) {
      const el = new Element(match[1]);
      el.hidden = /\bhidden\b/.test(match[2]);
      for (const [k, v] of parseTagAttrs(match[2])) {
        el.setAttribute(k, v);
      }
      nodes.set(id, el);
    }
  }

  const chartIds = ['chGoroutines', 'chHeap', 'chGC', 'chCard', 'chEmit', 'chFailing', 'chDuration'];
  for (const id of chartIds) {
    const svgMatch = page.match(new RegExp(`<svg\\b([^>]*\\bid="${id}"[^>]*)>`));
    if (svgMatch) {
      const svg = new Element('svg');
      for (const [k, v] of parseTagAttrs(svgMatch[1])) svg.setAttribute(k, v);
      const wrap = new Element('div');
      wrap.setAttribute('class', 'chart-wrap');
      wrap.appendChild(svg);
      const tip = new Element('div');
      tip.setAttribute('class', 'chart-tip');
      wrap.appendChild(tip);
      nodes.set(id, svg);
    }
    const sumMatch = page.match(new RegExp(`<div\\b([^>]*\\bid="${id}Summary"[^>]*)>([^<]*)</div>`));
    if (sumMatch) {
      const sumEl = new Element('div');
      for (const [k, v] of parseTagAttrs(sumMatch[1])) sumEl.setAttribute(k, v);
      sumEl.textContent = sumMatch[2];
      nodes.set(`${id}Summary`, sumEl);
    }
  }

  const inputs = new Map([...page.matchAll(/<input\b[^>]*\bdata-filter-table="([^"]+)"/g)].map(([, id]) => {
    const input = new Element('input');
    input.setAttribute('data-filter-table', id);
    return [id, input];
  }));
  const rows = (table) => nodes.get(bodies[table]).children;
  const documentElement = new Element('html');
  const document = {
    documentElement,
    getElementById: (id) => nodes.get(id) ?? null,
    querySelectorAll(selector) {
      if (selector === 'input[data-filter-table]') return [...inputs.values()];
      if (selector === 'section[data-tab]' || selector === '#tabs .tab-btn') return [];
      return rows(selector.match(/^#(\w+) tbody tr$/)[1]);
    },
    querySelector: (selector) => inputs.get(selector.match(/^input\[data-filter-table="(\w+)"\]$/)[1]) ?? null,
    createElement: (tag) => new Element(tag),
    createElementNS: (_ns, tag) => new Element(tag),
    createTextNode(text) { const node = new Element('#text'); node.textContent = text; return node; },
  };

  let names = ['amber-first', 'indigo-first'];
  let growth = [];
  let statusOverride = null;
  const payloads = {
    '/api/status.json': () => statusOverride ? statusOverride() : ({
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
  let nowMs = 1700000000000;
  class MockDate extends Date {
    constructor(...args) { super(...(args.length ? args : [nowMs])); }
    static now() { return nowMs; }
  }

  const storage = new Map();
  if (opts.storedTheme) storage.set('opnsense-theme', opts.storedTheme);
  const localStorage = {
    getItem: (k) => storage.has(k) ? storage.get(k) : null,
    setItem: (k, v) => storage.set(k, String(v)),
  };

  const win = new EventTarget();
  win.matchMedia = (q) => ({ matches: !!opts.prefersDark && String(q).includes('dark') });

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
    document, window: win, location: { hash: '' },
    localStorage,
    Date: MockDate,
    getComputedStyle: () => ({ flexDirection: 'row', getPropertyValue: () => '' }),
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
    documentElement,
    input: (table) => inputs.get(table),
    matchCount: () => nodes.get('devMatch').textContent,
    fetchCalls: (url) => url ? fetchCalls.filter((c) => c.url === url) : fetchCalls,
    activeTimeouts: () => [...timeouts.values()],
    advanceTime(ms) { nowMs += ms; },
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
    setStatusOverride(fn) { statusOverride = fn; },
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

test('Devices announces changed match counts only', async () => {
  const ui = consoleFixture();
  await ui.refresh('devReload');
  const count = ui.node('devMatch');
  const input = ui.input('devTable');
  assert.equal(count.getAttribute('aria-live'), 'polite', 'device match count must be announced politely');
  assert.equal(count.textContent, '2 of 2');

  const before = count.textWrites;
  type(input, 'amber');
  assert.equal(count.textContent, '1 of 2');
  assert.equal(count.textWrites, before + 1, 'a changed count must be written once');

  type(input, 'indigo');
  await ui.refresh('devReload', ['amber-next', 'indigo-next']);
  assert.equal(count.textContent, '1 of 2');
  assert.equal(count.textWrites, before + 1, 'an unchanged count must not be rewritten');

  type(input, 'unmatched');
  assert.equal(count.textContent, '0 of 2');
  assert.equal(count.textWrites, before + 2);
});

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
  assert.equal(ui.activeTimeouts().length, 0, 'poll timeout timer should be cleared after final successful poll settles');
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

      // Firing the ~25s devices timeout aborts the request, clears #devStatus,
      // surfaces the timeout error, and re-enables #devReload.
      const timedOut = ui.holdNext(url);
      btn.dispatchEvent(new Event('click'));
      assert.equal(btn.disabled, true);
      const timeouts = ui.activeTimeouts();
      assert.equal(timeouts.length, 1, 'devices reload should arm a timeout timer');
      assert.ok(timeouts[0].ms > 20000 && timeouts[0].ms <= 35000, `devices timeout ${timeouts[0].ms}ms must exceed server 20s`);
      ui.fireTimeout(timeouts[0].id);
      await settle();
      assert.equal(timedOut.signal().aborted, true, 'AbortController signal was not aborted on devices timeout');
      assert.equal(btn.disabled, false, 'devReload must re-enable after 25s timeout');
      assert.equal(ui.node('devStatus').textContent, '', 'devStatus must clear after 25s timeout');
      assert.equal(ui.node('devError').hidden, false);
      assert.match(ui.node('devError').textContent, /timed out/i);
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

test('1534 AC1: while disconnected, freshness ticks do not change #staleBanner content', async () => {
  const ui = consoleFixture();
  await settle();
  const banner = ui.node('staleBanner');

  const rejected = ui.holdNext('/api/status.json');
  ui.tickPoll();
  rejected.reject(new Error('network unreachable'));
  await settle();

  assert.equal(banner.className, 'show');
  const firstText = banner.textContent;
  const firstSpan = banner.children[1];
  assert.match(firstText, /network unreachable/);
  assert.match(firstText, /last successful update/);
  assert.doesNotMatch(firstText, /\b\d+s ago\b/, 'banner must show a fixed timestamp, not a ticking relative duration');

  ui.advanceTime(5000);
  ui.tickFreshness();
  assert.equal(banner.textContent, firstText, 'freshness tick changed #staleBanner content');

  ui.advanceTime(25000);
  ui.tickFreshness();
  assert.equal(banner.textContent, firstText, 'subsequent freshness tick changed #staleBanner content');
  assert.equal(ui.node('updatedAgo').textContent, '30s ago');

  // Repeating the same error while disconnected is a no-op (keeps existing DOM node).
  const sameErr = ui.holdNext('/api/status.json');
  ui.tickPoll();
  sameErr.reject(new Error('network unreachable'));
  await settle();
  assert.equal(banner.textContent, firstText, 'same-error poll should keep #staleBanner text unchanged');
  assert.equal(banner.children[1], firstSpan, 'same-error poll should not rebuild #staleBanner DOM');

  // A different error while disconnected updates #staleBanner with the new error.
  const diffErr = ui.holdNext('/api/status.json');
  ui.tickPoll();
  diffErr.reject(new Error('gateway timeout'));
  await settle();
  assert.equal(banner.className, 'show');
  assert.match(banner.textContent, /gateway timeout/);
  assert.match(banner.textContent, /last successful update/);
  assert.notEqual(banner.children[1], firstSpan, 'different-error poll should update #staleBanner');

  // Recovery clears banner and records a newer lastOkMs; a later disconnect shows the updated timestamp.
  ui.advanceTime(65000);
  await ui.refresh(null);
  assert.equal(banner.className, '');
  assert.equal(banner.textContent, '');

  const laterErr = ui.holdNext('/api/status.json');
  ui.tickPoll();
  laterErr.reject(new Error('network unreachable'));
  await settle();
  assert.equal(banner.className, 'show');
  assert.match(banner.textContent, /network unreachable/);
  const initialTs = firstText.split('last successful update ')[1];
  const laterTs = banner.textContent.split('last successful update ')[1];
  assert.ok(laterTs && laterTs !== initialTs, `expected updated timestamp after recovery, got ${JSON.stringify(laterTs)} vs ${JSON.stringify(initialTs)}`);
});

test('1534 AC2: NetFlow 404 renders role="status", real failures keep role="alert", and polite status lines update', async () => {
  const ui = consoleFixture();
  await settle();

  const devStatus = ui.node('devStatus');
  const ifxStatus = ui.node('ifxStatus');
  const devError = ui.node('devError');
  const ifxError = ui.node('ifxError');
  assert.equal(devStatus.getAttribute('role'), 'status');
  assert.equal(devStatus.getAttribute('aria-live'), 'polite');
  assert.equal(ifxStatus.getAttribute('role'), 'status');
  assert.equal(ifxStatus.getAttribute('aria-live'), 'polite');

  // NetFlow 404 renders role="status" notice, clears #ifxStatus, and re-enables #ifxReload.
  const notEnabled = ui.holdNext('/api/ifindex.json');
  ui.node('ifxReload').dispatchEvent(new Event('click'));
  assert.ok(ifxStatus.textContent.length > 0, 'ifxStatus should announce loading');
  notEnabled.resolveStatus(404);
  await settle();
  assert.equal(ifxError.hidden, false);
  assert.equal(ifxError.getAttribute('role'), 'status');
  assert.match(ifxError.textContent, /NetFlow is not enabled/);
  assert.equal(ifxStatus.textContent, '', 'ifxStatus should clear on 404');
  assert.equal(ui.node('ifxReload').disabled, false, 'ifxReload should re-enable on 404');

  // Real ifIndex failure restores role="alert", clears #ifxStatus, and re-enables #ifxReload.
  const ifxFail = ui.holdNext('/api/ifindex.json');
  ui.node('ifxReload').dispatchEvent(new Event('click'));
  assert.ok(ifxStatus.textContent.length > 0, 'ifxStatus should announce loading');
  ifxFail.reject(new Error('gateway timeout'));
  await settle();
  assert.equal(ifxError.hidden, false);
  assert.equal(ifxError.getAttribute('role'), 'alert');
  assert.match(ifxError.textContent, /Could not load ifIndex map/);
  assert.equal(ifxStatus.textContent, '', 'ifxStatus should clear on failure');
  assert.equal(ui.node('ifxReload').disabled, false, 'ifxReload should re-enable on failure');

  // Disagreements callout is also a real alert, then healthy load clears it and updates ifxStatus.
  const ifxDisagree = ui.holdNext('/api/ifindex.json');
  ui.node('ifxReload').dispatchEvent(new Event('click'));
  ifxDisagree.resolveOk({ Entries: 1, Disagreements: 1, Rows: [{ Index: 1, Device: 'igb0', Name: 'wan', Disagrees: true, Stated: 2 }] });
  await settle();
  assert.equal(ifxError.hidden, false);
  assert.equal(ifxError.getAttribute('role'), 'alert');

  const ifxOk = ui.holdNext('/api/ifindex.json');
  ui.node('ifxReload').dispatchEvent(new Event('click'));
  ifxOk.resolveOk({ Entries: 2, Disagreements: 0, Rows: [{ Index: 1, Name: 'wan' }, { Index: 2, Name: 'lan' }] });
  await settle();
  assert.equal(ifxError.hidden, true);
  assert.match(ifxStatus.textContent, /2 ifIndex/);

  // Devices envelope error and fetch rejection keep role="alert", clear #devStatus,
  // and re-enable #devReload; healthy load updates #devStatus.
  const devFail = ui.holdNext('/api/devices.json');
  ui.node('devReload').dispatchEvent(new Event('click'));
  assert.ok(devStatus.textContent.length > 0, 'devStatus should announce loading');
  devFail.resolveOk({ Error: 'firewall unreachable' });
  await settle();
  assert.equal(devError.hidden, false);
  assert.equal(devError.getAttribute('role'), 'alert');
  assert.equal(devStatus.textContent, '', 'devStatus should clear on envelope error');
  assert.equal(ui.node('devReload').disabled, false, 'devReload should re-enable on envelope error');

  const devReject = ui.holdNext('/api/devices.json');
  ui.node('devReload').dispatchEvent(new Event('click'));
  assert.ok(devStatus.textContent.length > 0, 'devStatus should announce loading');
  devReject.reject(new Error('connection reset'));
  await settle();
  assert.equal(devError.hidden, false);
  assert.equal(devError.getAttribute('role'), 'alert');
  assert.match(devError.textContent, /connection reset/);
  assert.equal(devStatus.textContent, '', 'devStatus should clear on fetch rejection');
  assert.equal(ui.node('devReload').disabled, false, 'devReload should re-enable on fetch rejection');

  const devOk = ui.holdNext('/api/devices.json');
  ui.node('devReload').dispatchEvent(new Event('click'));
  devOk.resolveOk({ Report: { Devices: [{ Hostname: 'alpha' }, { Hostname: 'beta' }] } });
  await settle();
  assert.equal(devError.hidden, true);
  assert.match(devStatus.textContent, /2 devices/);
});

test('1534 AC3: theme toggle aria-label names target theme on load and click', async () => {
  const lightUI = consoleFixture();
  await settle();
  const toggle = lightUI.node('themeToggle');
  assert.equal(toggle.getAttribute('aria-label'), 'Switch to dark theme');
  toggle.dispatchEvent(new Event('click'));
  assert.equal(lightUI.documentElement.getAttribute('data-theme'), 'dark');
  assert.equal(toggle.getAttribute('aria-label'), 'Switch to light theme');
  toggle.dispatchEvent(new Event('click'));
  assert.equal(lightUI.documentElement.getAttribute('data-theme'), 'light');
  assert.equal(toggle.getAttribute('aria-label'), 'Switch to dark theme');

  const storedDarkUI = consoleFixture({ storedTheme: 'dark' });
  await settle();
  assert.equal(storedDarkUI.node('themeToggle').getAttribute('aria-label'), 'Switch to light theme');
  storedDarkUI.node('themeToggle').dispatchEvent(new Event('click'));
  assert.equal(storedDarkUI.documentElement.getAttribute('data-theme'), 'light');
  assert.equal(storedDarkUI.node('themeToggle').getAttribute('aria-label'), 'Switch to dark theme');

  const osDarkUI = consoleFixture({ prefersDark: true });
  await settle();
  assert.equal(osDarkUI.node('themeToggle').getAttribute('aria-label'), 'Switch to light theme');
  osDarkUI.node('themeToggle').dispatchEvent(new Event('click'));
  assert.equal(osDarkUI.documentElement.getAttribute('data-theme'), 'light');
  assert.equal(osDarkUI.node('themeToggle').getAttribute('aria-label'), 'Switch to dark theme');
});

test('1534 AC4: capture error age, collector last-success age, and permission hint render as .sub after poll', async () => {
  const ui = consoleFixture();
  await settle();

  ui.setStatusOverride(() => ({
    Capture: { State: 'partial', ErrorCount: 3, LastErrorAgo: '12s ago' },
    Collectors: [
      {
        Name: 'gateways', Display: 'Gateways', State: 'ok',
        Freshness: '10s ago', FreshnessState: 'fresh', LastSuccessAgo: '14s ago',
        HasRun: true, LastSuccess: true,
      },
      {
        Name: 'pf', Display: 'PF', State: 'failing',
        Freshness: '4m ago', FreshnessState: 'stale',
        HasRun: true, LastSuccess: false,
      },
    ],
    API: {
      AuthOK: false,
      Requests: 50,
      AvgMs: 12.5,
      AuthFailures: [{
        Endpoint: 'api/core/service/search',
        Code: '403',
        Collector: 'services',
        Component: 'core',
        ACLStatus: 'known',
        Privilege: 'page-status-services',
        Hint: 'Grant Status: Services in OPNsense',
        Count: 2,
      }],
    },
  }));
  await ui.refresh(null);

  const captureSub = ui.node('ovCaptureSub');
  assert.match(captureSub.textContent, /3 erroring gathers/);
  assert.match(captureSub.textContent, /12s ago/);

  const collRows = ui.rows('collTable');
  const okSub = collRows[0].cells[4].children.find((c) => c.classList.contains('sub'));
  assert.ok(okSub, 'collector row missing .sub element for last clean poll age');
  assert.equal(okSub.textContent, 'last clean poll 14s ago');
  const failSub = collRows[1].cells[4].children.find((c) => c.classList.contains('sub'));
  assert.ok(failSub, 'failing collector row missing .sub element');
  assert.equal(failSub.textContent, 'never fully succeeded');

  const authzRows = ui.node('apiAuthzBody').children;
  const hintSub = authzRows[0].cells[4].children.find((c) => c.classList.contains('sub'));
  assert.ok(hintSub, 'permission failure row missing .sub element for hint');
  assert.equal(hintSub.textContent, 'Grant Status: Services in OPNsense');
});

test('1533 AC2: all 7 chart SVGs and visible summary lines show collecting initially and latest/min/max after poll', async () => {
  const ui = consoleFixture();
  const chartIds = ['chGoroutines', 'chHeap', 'chGC', 'chCard', 'chEmit', 'chFailing', 'chDuration'];

  // Before the initial poll resolves, all 7 charts start in collecting state.
  for (const id of chartIds) {
    const svg = ui.node(id);
    const sum = ui.node(`${id}Summary`);
    assert.ok(svg, `missing chart SVG #${id}`);
    assert.ok(sum, `missing chart summary #${id}Summary`);
    assert.equal(svg.getAttribute('role'), 'img', `#${id} must have role="img"`);
    assert.match(svg.getAttribute('aria-label') || '', /collecting/, `#${id} initial aria-label must mention collecting`);
    assert.equal(sum.textContent, 'collecting', `#${id}Summary initial text must be collecting`);
  }

  await settle();

  ui.setStatusOverride(() => ({
    Runtime: {
      GoroutinesSeries: [10, 18, 14],
      HeapAllocSeries: [10 * 1048576, 20 * 1048576, 15 * 1048576],
      GCRateSeries: [0.2, 1.4, 0.8],
    },
    Trend: {
      SeriesCountSeries: [100, 150, 125],
      LogShipping: true,
      ShippedRateSeries: [1.5, 4.5, 3.25],
      DroppedRateSeries: [0.1, 0.5, 0.25],
      FailingSeries: [0, 3, 1],
      MeanDurationMsSeries: [12, 48, 30],
    },
  }));
  await ui.refresh(null);

  const expected = {
    chGoroutines: ['latest 14', 'min 10', 'max 18'],
    chHeap: ['latest 15M', 'min 10M', 'max 20M'],
    chGC: ['latest 0.8', 'min 0.2', 'max 1.4'],
    chCard: ['latest 125', 'min 100', 'max 150'],
    chEmit: [
      'shipped/s latest 3.25, min 1.50, max 4.50',
      'dropped/s latest 0.25, min 0.10, max 0.50',
    ],
    chFailing: ['latest 1', 'min 0', 'max 3'],
    chDuration: ['latest 30ms', 'min 12ms', 'max 48ms'],
  };

  for (const id of chartIds) {
    const svg = ui.node(id);
    const sum = ui.node(`${id}Summary`);
    const label = svg.getAttribute('aria-label') || '';
    assert.equal(svg.getAttribute('role'), 'img', `#${id} must keep role="img" after poll`);
    for (const token of expected[id]) {
      assert.ok(label.includes(token), `#${id} aria-label ${JSON.stringify(label)} missing ${JSON.stringify(token)}`);
      assert.ok(sum.textContent.includes(token), `#${id}Summary ${JSON.stringify(sum.textContent)} missing ${JSON.stringify(token)}`);
    }
  }

  // When log shipping turns off, chEmit returns to collecting in both label and summary.
  ui.setStatusOverride(() => ({ Trend: { LogShipping: false } }));
  await ui.refresh(null);
  assert.match(ui.node('chEmit').getAttribute('aria-label') || '', /collecting/);
  assert.equal(ui.node('chEmitSummary').textContent, 'collecting');
});

test('1533 AC3: dropped-rate polyline is dashed and failed outcomes differ in shape and label', async () => {
  const ui = consoleFixture();
  await settle();

  const outcomeHTML = '<span class="outcomes" role="img" aria-label="recent run outcomes, oldest to newest: 2 passed, 1 failed, latest pass"><i class="cell ok"></i><i class="cell bad"></i><i class="cell ok"></i></span>';
  ui.setStatusOverride(() => ({
    Collectors: [{
      Name: 'gateways',
      Display: 'Gateways',
      State: 'ok',
      Outcomes: outcomeHTML,
      HasRun: true,
      LastSuccess: true,
    }],
    Trend: {
      LogShipping: true,
      ShippedRateSeries: [2.0, 4.0],
      DroppedRateSeries: [0.1, 0.5],
    },
  }));
  await ui.refresh(null);

  const emitPolylines = ui.node('chEmit').children.filter((c) => c.tagName === 'polyline');
  assert.equal(emitPolylines.length, 2, 'chEmit must render shipped and dropped polylines');
  assert.equal(emitPolylines[0].getAttribute('stroke-dasharray'), undefined, 'shipped/s polyline should stay solid');
  assert.ok(emitPolylines[1].getAttribute('stroke-dasharray'), 'dropped/s polyline must have stroke-dasharray');

  const collRows = ui.rows('collTable');
  assert.equal(collRows.length, 1);
  assert.equal(collRows[0].cells[11].innerHTML, outcomeHTML);
  assert.match(page, /\.outcomes \.cell\{[^}]*height:14px/);
  assert.match(page, /\.outcomes \.cell\.bad\{[^}]*height:7px/);
});
