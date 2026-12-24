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
    'tabs', 'devReload', 'ifxReload', 'refreshNow', 'devMatch',
    'staleBanner', 'devError', 'ifxError', 'devStatus', 'ifxStatus',
    'devCacheAge', 'themeToggle', 'ovCapture', 'ovCaptureSub', 'apiAuthzBody', 'updatedAgo',
  ];
  const nodes = new Map(staticIds.map((id) => [id, new Element()]));

  for (const [id, tag] of [
    ['cardGrowthHeading', 'div'],
    ['cardGrowthWrap', 'div'],
    ['cardGrowthBody', 'tbody'],
    ['themeToggle', 'button'],
    ['staleBanner', 'div'],
    ['devError', 'div'],
    ['ifxError', 'div'],
    ['devStatus', 'div'],
    ['ifxStatus', 'div'],
  ]) {
    const match = page.match(new RegExp(`<${tag}\\b([^>]*\\bid="${id}"[^>]*)>`));
    if (match) {
      const el = new Element();
      el.hidden = /\bhidden\b/.test(match[1]);
      for (const [k, v] of parseTagAttrs(match[1])) {
        el.setAttribute(k, v);
      }
      nodes.set(id, el);
    }
  }

  const inputs = new Map([...page.matchAll(/<input\b[^>]*\bdata-filter-table="([^"]+)"/g)].map(([, id]) => {
    const input = new Element();
    input.setAttribute('data-filter-table', id);
    return [id, input];
  }));
  const rows = (table) => nodes.get(bodies[table]).children;
  const documentElement = new Element();
  const document = {
    documentElement,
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

  // NetFlow 404 renders role="status" notice.
  const notEnabled = ui.holdNext('/api/ifindex.json');
  ui.node('ifxReload').dispatchEvent(new Event('click'));
  assert.ok(ifxStatus.textContent.length > 0, 'ifxStatus should announce loading');
  notEnabled.resolveStatus(404);
  await settle();
  assert.equal(ifxError.hidden, false);
  assert.equal(ifxError.getAttribute('role'), 'status');
  assert.match(ifxError.textContent, /NetFlow is not enabled/);

  // Real ifIndex failure restores role="alert".
  const ifxFail = ui.holdNext('/api/ifindex.json');
  ui.node('ifxReload').dispatchEvent(new Event('click'));
  ifxFail.reject(new Error('gateway timeout'));
  await settle();
  assert.equal(ifxError.hidden, false);
  assert.equal(ifxError.getAttribute('role'), 'alert');
  assert.match(ifxError.textContent, /Could not load ifIndex map/);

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

  // Devices error keeps role="alert", healthy load updates devStatus.
  const devFail = ui.holdNext('/api/devices.json');
  ui.node('devReload').dispatchEvent(new Event('click'));
  assert.ok(devStatus.textContent.length > 0, 'devStatus should announce loading');
  devFail.resolveOk({ Error: 'firewall unreachable' });
  await settle();
  assert.equal(devError.hidden, false);
  assert.equal(devError.getAttribute('role'), 'alert');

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
