import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
import test from 'node:test';
import {
  auditNativePluginHostResponse,
  settleNativeResponseAudits,
  hasPluginHostProtectedSecret,
  isNativePluginHostResponse,
} from '../acceptance/plugin-host.mjs';

test('secret-bearing evidence exception is limited to exact native host API surfaces', () => {
  for (const basePath of ['', '/omc', '/console/custom']) {
    const appURL = `http://127.0.0.1:8317${basePath}`;
    for (const suffix of ['/v0/management/config', '/v8/management/config/api-keys?kind=codex', '/v1/models', '/v1/models?scope=all']) {
      assert.ok(isNativePluginHostResponse(`${appURL}/api/v1/plugin-host${suffix}`, appURL));
    }
    for (const url of [
      `${appURL}/api/v1/management/config`,
      `${appURL}/api/v1/management/plugins`,
      `${appURL}/api/v1/plugin-host/v0/resource/plugins/example/ui`,
      `${appURL}/api/v1/plugin-host/v1/models-extra`,
      `${appURL}/api/v1/plugin-host/v1/models/extra`,
      `${appURL}/api/v1/plugin-host/v1/chat/completions`,
      `${appURL}/api/v1/plugin-host-other/v8/management/config`,
      'http://other.example/omc/api/v1/plugin-host/v8/management/config',
    ]) {
      assert.equal(isNativePluginHostResponse(url, appURL), false, url);
    }
  }
});

test('native startup permits client/provider keys but still detects protected fixture secrets', () => {
  const protectedSecrets = ['management-fixture', 'oauth-fixture'];
  const nativeConfig = { 'api-keys': ['client-fixture'], 'codex-api-key': [{ 'api-key': 'provider-fixture' }] };
  assert.equal(hasPluginHostProtectedSecret(JSON.stringify(nativeConfig), protectedSecrets), false);
  for (const secret of protectedSecrets) {
    assert.equal(hasPluginHostProtectedSecret(JSON.stringify({ ...nativeConfig, unexpected: secret }), protectedSecrets), true);
    assert.equal(hasPluginHostProtectedSecret(`upstream error: ${secret}`, protectedSecrets), true);
  }
});

test('native response audit fails on protected secrets or unreadable evidence', async () => {
  const outcomes = [];
  const check = (label, passed, detail) => outcomes.push({ label, passed, detail });
  const url = 'http://127.0.0.1:8317/omc/api/v1/plugin-host/v0/management/config';
  for (const body of ['{"api-keys":["client-fixture"]}', 'unexpected management-fixture', 'unexpected oauth-fixture']) {
    await auditNativePluginHostResponse({ url: () => url, text: async () => body }, ['management-fixture', 'oauth-fixture'], check);
  }
  await auditNativePluginHostResponse({ url: () => url, text: async () => { throw new Error('response disposed'); } }, ['management-fixture', 'oauth-fixture'], check);
  assert.deepEqual(outcomes.map((outcome) => outcome.passed), [true, false, false, false]);
  assert.match(outcomes.at(-1).label, /readable/);
  assert.equal(outcomes.at(-1).detail, url);
});

test('final native verdict waits for pending evidence and retains rejected audits', async () => {
  let releaseAudit;
  const evidence = new Promise((resolve) => { releaseAudit = resolve; });
  const outcomes = [];
  let hasSettled = false;
  const settlement = settleNativeResponseAudits(
    [evidence, Promise.reject(new Error('audit interrupted'))],
    (label, passed, detail) => outcomes.push({ label, passed, detail }),
  ).then(() => { hasSettled = true; });
  await Promise.resolve();
  assert.equal(hasSettled, false);
  releaseAudit();
  await settlement;
  assert.equal(hasSettled, true);
  assert.deepEqual(outcomes, [{ label: 'native response audit completed', passed: false, detail: 'audit interrupted' }]);
});

const shimSource = fs.readFileSync(new URL('../../internal/api/management_plugin_host_shim.js', import.meta.url), 'utf8');

function host(prefix) {
  const requests = [];
  const location = new URL(`http://console.example${prefix}/v0/resource/plugins/example/panel?variant=a`);
  const window = {
    fetch: async (input, options) => {
      const request = new Request(input, options);
      requests.push(request);
      return new Response('{}');
    },
  };
  window.history = Object.fromEntries(['pushState', 'replaceState'].map((method) => [method, function(_state, _title, url) {
    if (url != null) location.href = new URL(url, location.href).href;
  }]));
  const context = vm.createContext({ window, location, URL, Request });
  vm.runInContext(shimSource.replace('"__OMC_PLUGIN_HOST_PREFIX__"', JSON.stringify(prefix)), context);
  return { window, location, requests };
}

for (const prefix of ['/api/v1/plugin-host', '/omc/api/v1/plugin-host', '/console/custom/api/v1/plugin-host']) {
  test(`hosted fetch sends the console session only to supported same-origin paths: ${prefix}`, async () => {
    const { window, requests } = host(prefix);
    for (const path of ['/v0/management/plugins/example/state', '/v8/management/config', '/v8/management/plugin-routes/example/status', '/v1/models?kind=a', '/v0/resource/plugins/example/login_status']) {
      for (const url of [`http://console.example${path}`, `http://console.example${prefix}${path}`]) {
        for (const kind of ['string', 'URL', 'Request']) {
          const options = {
            credentials: 'omit',
            headers: {
              Authorization: 'Bearer synthetic-page-key',
              'X-Management-Key': 'synthetic-page-key',
              'X-CPA-Plugin-Generation': '42',
            },
          };
          const input = kind === 'Request' ? new Request(url, options) : kind === 'URL' ? new URL(url) : url;
          await window.fetch(input, kind === 'Request' ? undefined : options);
          const request = requests.at(-1);
          assert.equal(request.credentials, 'same-origin', `${kind} ${url}`);
          assert.equal(request.url, `http://console.example${prefix}${path}`);
          assert.equal(request.headers.get('Authorization'), 'Bearer synthetic-page-key');
          assert.equal(request.headers.get('X-Management-Key'), 'synthetic-page-key');
          assert.equal(request.headers.get('X-CPA-Plugin-Generation'), '42');
          assert.equal(
            request.headers.get('X-OMC-Plugin-ID'),
            path.startsWith('/v0/management/') || path.startsWith('/v8/management/') ? 'example' : null,
          );
          assert.equal(options.credentials, 'omit');
        }
      }
    }
  });

  test(`unrelated fetch keeps its credential mode: ${prefix}`, async () => {
    const { window, requests } = host(prefix);
    for (const url of [
      `https://other.example${prefix}/v0/management/config`,
      'https://other.example/v0/management/config',
      'http://console.example/api/other',
      'http://console.example/v1/models-extra',
      `http://console.example${prefix}/v1/models/extra`,
      `http://console.example${prefix}-other/v0/management/config`,
      `http://console.example${prefix}/unrelated`,
    ]) {
      const input = new Request(url, { credentials: 'omit' });
      await window.fetch(input);
      assert.equal(requests.at(-1).url, url);
      assert.equal(requests.at(-1).credentials, 'omit');
    }
  });

  test(`Request bodies, overrides and cancellation survive hosting: ${prefix}`, async () => {
    const { window, requests } = host(prefix);
    const controller = new AbortController();
    const request = new Request('http://console.example/v0/management/plugins/example/sync', {
      method: 'POST', credentials: 'omit', headers: { Authorization: 'Bearer original-page-key' }, body: 'original',
    });
    await window.fetch(request, { credentials: 'omit', headers: { Authorization: 'Bearer overridden-page-key', 'Content-Type': 'application/json' }, body: '{"sync":true}', signal: controller.signal });
    const forwarded = requests.at(-1);
    assert.equal(forwarded.credentials, 'same-origin');
    assert.equal(forwarded.method, 'POST');
    assert.equal(forwarded.headers.get('Authorization'), 'Bearer overridden-page-key');
    assert.equal(forwarded.headers.get('Content-Type'), 'application/json');
    assert.equal(await forwarded.text(), '{"sync":true}');
    controller.abort();
    assert.equal(forwarded.signal.aborted, true);
  });

  test(`native history URLs stay inside the console mount: ${prefix}`, () => {
    const { window, location } = host(prefix);
    for (const method of ['pushState', 'replaceState']) {
      location.pathname = `${prefix}/v0/resource/plugins/example/panel`;
      window.history[method](null, '', location._omcPath + '?updated=1#panel');
      assert.equal(location.href, `http://console.example${prefix}/v0/resource/plugins/example/panel?updated=1#panel`);
      window.history[method](null, '', 'settings?updated=2');
      assert.equal(location.href, `http://console.example${prefix}/v0/resource/plugins/example/settings?updated=2`);
    }
  });

  test(`native resource pathname follows same-document navigation: ${prefix}`, () => {
    const { window, location } = host(prefix);
    assert.equal(location._omcPath, '/v0/resource/plugins/example/panel');
    assert.equal(location.pathname, `${prefix}/v0/resource/plugins/example/panel`);
    location.pathname = `${prefix}/v0/resource/plugins/other/settings`;
    assert.equal(location._omcPath, '/v0/resource/plugins/other/settings');
    location._omcPath = '/v0/resource/plugins/other/panel';
    assert.equal(location.pathname, `${prefix}/v0/resource/plugins/other/panel`);
    assert.equal(location.search, '?variant=a');
  });

  test(`management fetch in no-cors mode still preserves X-OMC-Plugin-ID: ${prefix}`, async () => {
    const { window, requests } = host(prefix);
    await window.fetch('/v0/management/example/run', { method: 'POST', mode: 'no-cors', body: 'ok' });
    assert.equal(requests.at(-1).mode, 'same-origin');
    assert.equal(requests.at(-1).headers.get('X-OMC-Plugin-ID'), 'example');

    const noCorsReq = new Request('http://console.example/v0/management/example/run', { method: 'POST', mode: 'no-cors', body: 'ok' });
    await window.fetch(noCorsReq);
    assert.equal(requests.at(-1).mode, 'same-origin');
    assert.equal(requests.at(-1).headers.get('X-OMC-Plugin-ID'), 'example');
  });
}

test('XHR shim preserves owner after failed reopen, handles synchronous OPENED callbacks, and avoids duplicating explicit owner headers', () => {
  const sent = [];
  class FakeXHR {
    constructor() {
      this.headers = new Map();
      this.url = '';
      this.onreadystatechange = null;
      this.readyState = 0;
    }
    open(method, url) {
      if (method === 'INVALID METHOD') throw new SyntaxError('invalid method');
      this.method = method;
      this.url = url;
      this.headers = new Map();
      this.readyState = 1;
      if (typeof this.onreadystatechange === 'function') this.onreadystatechange();
    }
    setRequestHeader(name, value) {
      const key = String(name).toLowerCase();
      const prev = this.headers.get(key);
      this.headers.set(key, prev ? `${prev}, ${value}` : String(value));
    }
    send() {
      sent.push({ url: this.url, owner: this.headers.get('x-omc-plugin-id') ?? null });
    }
  }
  const prefix = '/omc/api/v1/plugin-host';
  const location = new URL(`http://console.example${prefix}/v0/resource/plugins/example/panel`);
  const window = { XMLHttpRequest: FakeXHR };
  const context = vm.createContext({ window, location, URL, Request });
  vm.runInContext(shimSource.replace('"__OMC_PLUGIN_HOST_PREFIX__"', JSON.stringify(prefix)), context);

  // Failed second open must leave both _omcOwner and _omcHasExplicitOwner intact.
  const first = new window.XMLHttpRequest();
  first.open('POST', '/v0/management/example/run');
  assert.throws(() => first.open('INVALID METHOD', 'https://other.example/unrelated'));
  first.send();
  assert.deepEqual(sent.at(-1), {
    url: `http://console.example${prefix}/v0/management/example/run`,
    owner: 'example',
  });

  // Failed reopen after an explicit X-OMC-Plugin-ID must not lose _omcHasExplicitOwner either.
  const firstExplicit = new window.XMLHttpRequest();
  firstExplicit.open('POST', '/v0/management/example/run');
  firstExplicit.setRequestHeader('X-OMC-Plugin-ID', 'custom-owner');
  assert.throws(() => firstExplicit.open('INVALID METHOD', 'https://other.example/unrelated'));
  firstExplicit.send();
  assert.equal(sent.at(-1).owner, 'custom-owner');

  // Synchronous readystatechange (OPENED) setting an explicit owner must not be clobbered after open() returns.
  const syncHeader = new window.XMLHttpRequest();
  syncHeader.onreadystatechange = function() {
    if (this.readyState === 1) this.setRequestHeader('X-OMC-Plugin-ID', 'example');
  };
  syncHeader.open('POST', '/v0/management/example/run');
  syncHeader.send();
  assert.equal(sent.at(-1).owner, 'example');

  // Synchronous readystatechange (OPENED) sending immediately inside open() must see the new owner.
  const syncSend = new window.XMLHttpRequest();
  syncSend.onreadystatechange = function() {
    if (this.readyState === 1) this.send();
  };
  syncSend.open('POST', '/v0/management/example/run');
  assert.deepEqual(sent.at(-1), {
    url: `http://console.example${prefix}/v0/management/example/run`,
    owner: 'example',
  });

  // Explicit X-OMC-Plugin-ID must not be appended a second time on send.
  const second = new window.XMLHttpRequest();
  second.open('POST', '/v0/management/example/run');
  second.setRequestHeader('x-omc-plugin-id', 'example');
  second.send();
  assert.equal(sent.at(-1).owner, 'example');

  // Successful reopen onto an unmatched URL clears the previous owner.
  second.open('GET', 'https://other.example/unrelated');
  second.send();
  assert.equal(sent.at(-1).owner, null);
});

test('v8 plugin route discovery with literal /v0/management/ and /v8/management/ prefix checks resolves scoped routes', async () => {
  const prefix = '/api/v1/plugin-host';
  const requests = [];
  const location = new URL(`http://console.example${prefix}/v0/resource/plugins/gemini-web2api/accounts`);
  const window = {
    fetch: async (input, options) => {
      const request = new Request(input, options);
      requests.push(request);
      if (request.url.endsWith('/v8/management/plugins')) {
        return new Response(JSON.stringify({
          plugins: [{
            id: 'gemini-web2api',
            runtime_generation: 7,
            management_routes: [{ method: 'GET', path: '/v0/management/gemini-web2api/status' }],
          }],
        }), { headers: { 'Content-Type': 'application/json' } });
      }
      return new Response('{"ok":true}', { headers: { 'Content-Type': 'application/json' } });
    },
  };
  const context = vm.createContext({ window, location, URL, Request });
  vm.runInContext(shimSource.replace('"__OMC_PLUGIN_HOST_PREFIX__"', JSON.stringify(prefix)), context);

  // Mirror cpa-plugin-gemini-web2api's toV8PluginRouteUrl helper directly against the shim.
  const result = await vm.runInContext(`(async () => {
    function toV8PluginRouteUrl(pluginId, rawPath) {
      let p = rawPath;
      if (p.startsWith('/v0/management/')) {
        p = p.slice('/v0/management/'.length);
      } else if (p.startsWith('/v8/management/')) {
        p = p.slice('/v8/management/'.length);
      }
      return '/v8/management/plugin-routes/' + pluginId + '/' + p;
    }
    const listRes = await window.fetch('/v8/management/plugins');
    const list = await listRes.json();
    const plugin = list.plugins[0];
    const url = toV8PluginRouteUrl(plugin.id, plugin.management_routes[0].path);
    await window.fetch(url, { headers: { 'X-CPA-Plugin-Generation': String(plugin.runtime_generation) } });
    return url;
  })()`, context);

  assert.equal(result, '/v8/management/plugin-routes/gemini-web2api/gemini-web2api/status');
  assert.equal(requests.at(-1).url, `http://console.example${prefix}/v8/management/plugin-routes/gemini-web2api/gemini-web2api/status`);
  assert.equal(requests.at(-1).headers.get('X-CPA-Plugin-Generation'), '7');
  assert.equal(requests.at(-1).credentials, 'same-origin');
});

test('shim rebases window.open, sendBeacon, Worker, DOM resource setters, CSSOM, innerHTML, location navigation, and anchor activation', () => {
  const prefix = '/omc/api/v1/plugin-host';
  const opened = [];
  const beacons = [];
  const workers = [];
  const audios = [];
  const insertedRules = [];
  const replacedCSS = [];
  const listeners = new Map();
  const navCalls = [];

  class FakeNode {
    constructor() { this._text = ''; }
    get textContent() { return this._text; }
    set textContent(value) { this._text = String(value); }
  }
  class FakeElement extends FakeNode {
    constructor(tag) {
      super();
      this.localName = tag;
      this.nodeType = 1;
      this.namespaceURI = 'http://www.w3.org/1999/xhtml';
      this.attrs = new Map();
      this.nsAttrs = new Map();
      this.isConnected = false;
      this.parentElement = null;
      this.parentNode = null;
      this._html = '';
      this._outerHtml = '';
      this.adjacent = [];
    }
    setAttribute(name, value) {
      this.attrs.set(String(name).toLowerCase(), String(value));
    }
    getAttribute(name) {
      const key = String(name).toLowerCase();
      return this.attrs.has(key) ? this.attrs.get(key) : null;
    }
    setAttributeNS(ns, name, value) {
      const local = String(name).includes(':') ? String(name).split(':')[1] : String(name);
      this.nsAttrs.set(`${ns || ''}|${local.toLowerCase()}`, String(value));
    }
    getAttributeNS(ns, local) {
      const key = `${ns || ''}|${String(local).toLowerCase()}`;
      return this.nsAttrs.has(key) ? this.nsAttrs.get(key) : null;
    }
    get innerHTML() {
      if (this.localName === 'template') {
        return this._children.map((c) => {
          const attrs = Array.from(c.attrs.entries()).map(([k, v]) => `${k}="${v}"`).join(' ');
          return `<${c.localName}${attrs ? ' ' + attrs : ''}>${c.textContent || ''}</${c.localName}>`;
        }).join('');
      }
      return this._html;
    }
    set innerHTML(value) {
      if (this.localName === 'template') {
        this._children = [];
        const re = /<(\w+)([^>]*)>([^<]*)<\/\1>|<(\w+)([^>]*)>/g;
        let m;
        while ((m = re.exec(String(value))) !== null) {
          const tag = (m[1] || m[4]).toLowerCase();
          const attrText = m[2] || m[5] || '';
          const child = new FakeElement(tag);
          child.textContent = m[3] || '';
          const attrRe = /([a-zA-Z0-9:-]+)="([^"]*)"/g;
          let am;
          while ((am = attrRe.exec(attrText)) !== null) {
            child.attrs.set(am[1].toLowerCase(), am[2]);
          }
          Object.defineProperty(child, 'attributes', {
            get: () => Array.from(child.attrs.entries()).map(([name, val]) => ({ name, value: val, namespaceURI: null })),
          });
          this._children.push(child);
        }
        return;
      }
      this._html = String(value);
    }
    get outerHTML() { return this._outerHtml; }
    set outerHTML(value) { this._outerHtml = value; }
    insertAdjacentHTML(position, html) { this.adjacent.push({ position, html: String(html) }); }
    closest(selector) {
      return selector === 'a' && this.localName === 'a' ? this : null;
    }
  }
  class FakeImage extends FakeElement {
    constructor() { super('img'); }
    get src() { return this.getAttribute('src') || ''; }
    set src(value) { this.attrs.set('src', String(value)); }
    get srcset() { return this.getAttribute('srcset') || ''; }
    set srcset(value) { this.attrs.set('srcset', String(value)); }
  }
  class FakeLink extends FakeElement {
    constructor() { super('link'); }
    get href() { return this.getAttribute('href') || ''; }
    set href(value) { this.attrs.set('href', String(value)); }
  }
  class FakeForm extends FakeElement {
    constructor() { super('form'); }
    get action() { return this.getAttribute('action') || ''; }
    set action(value) { this.attrs.set('action', String(value)); }
  }
  class FakeAnchor extends FakeElement {
    constructor() { super('a'); this.clickedHrefs = []; }
    get href() { return this.getAttribute('href') || ''; }
    set href(value) { this.attrs.set('href', String(value)); }
    click() { this.clickedHrefs.push(this.getAttribute('href')); }
  }
  class FakeCSSStyleDeclaration {
    constructor() { this.props = new Map(); this._cssText = ''; }
    setProperty(name, value) { this.props.set(String(name).toLowerCase(), String(value)); }
    get cssText() { return this._cssText; }
    set cssText(value) { this._cssText = String(value); }
  }
  class FakeCSSStyleProperties extends FakeCSSStyleDeclaration {
    get backgroundImage() { return this.props.get('background-image') || ''; }
    set backgroundImage(value) { this.props.set('background-image', String(value)); }
  }
  class FakeCSSStyleSheet {
    insertRule(rule, index) { insertedRules.push({ rule, index }); return 0; }
    replaceSync(css) { replacedCSS.push(css); }
  }
  class FakeAudio {
    constructor(src) { audios.push(src); }
  }
  class FakeWorker {
    constructor(url, options) {
      workers.push({ url, options });
    }
  }

  // Minimal inert <template> mock verifying innerHTML / insertAdjacentHTML fragment rewriting.
  class FakeTemplate extends FakeElement {
    constructor() {
      super('template');
      this._children = [];
      this.content = {
        querySelectorAll: () => this._children,
      };
    }
  }
  class FakeShadowRoot {
    constructor() {
      this.nodeType = 11;
      this._html = '';
    }
    get innerHTML() { return this._html; }
    set innerHTML(value) { this._html = value; }
  }

  const location = new URL(`http://console.example${prefix}/v0/resource/plugins/example/panel`);
  location.assign = (u) => { navCalls.push({ kind: 'assign', url: u }); };
  location.replace = (u) => { navCalls.push({ kind: 'replace', url: u }); };
  const navigator = { sendBeacon: (url, data) => { beacons.push({ url, data }); return true; } };
  const document = { createElement: (tag) => (tag === 'template' ? new FakeTemplate() : new FakeElement(tag)) };
  const window = {
    open: (url, target) => { opened.push({ url, target }); return null; },
    Worker: FakeWorker,
    Audio: FakeAudio,
    Node: FakeNode,
    Element: FakeElement,
    ShadowRoot: FakeShadowRoot,
    HTMLImageElement: FakeImage,
    HTMLLinkElement: FakeLink,
    HTMLFormElement: FakeForm,
    HTMLAnchorElement: FakeAnchor,
    CSSStyleDeclaration: FakeCSSStyleDeclaration,
    CSSStyleProperties: FakeCSSStyleProperties,
    CSSStyleSheet: FakeCSSStyleSheet,
    addEventListener: (type, fn) => { listeners.set(type, fn); },
  };
  const context = vm.createContext({ window, document, location, navigator, URL, Request });
  vm.runInContext(shimSource.replace('"__OMC_PLUGIN_HOST_PREFIX__"', JSON.stringify(prefix)), context);

  // Runtime dynamic-import URL helper (even when a local param shadows globalThis) and location aliases.
  assert.equal(context.__omcImportURL('/v0/resource/plugins/example/panel.js'), `${prefix}/v0/resource/plugins/example/panel.js`);
  assert.equal(context.__omcImportURL('./local.js'), './local.js');
  assert.equal(
    vm.runInContext(`(function load(globalThis, spec) { return ((typeof __omcImportURL==="function"?__omcImportURL:(u=>u))(spec)); })(null, '/v0/resource/plugins/example/panel.js')`, context),
    `${prefix}/v0/resource/plugins/example/panel.js`,
  );
  location._omcAs('/v0/resource/plugins/example/next');
  location._omcRep('/v0/resource/plugins/example/login');
  assert.deepEqual(navCalls, [
    { kind: 'assign', url: `http://console.example${prefix}/v0/resource/plugins/example/next` },
    { kind: 'replace', url: `http://console.example${prefix}/v0/resource/plugins/example/login` },
  ]);
  location._omH = '/v0/resource/plugins/example/settings';
  assert.equal(location.href, `http://console.example${prefix}/v0/resource/plugins/example/settings`);
  window._omcLocn = '/v0/resource/plugins/example/from-window';
  assert.equal(location.href, `http://console.example${prefix}/v0/resource/plugins/example/from-window`);
  document._omcLocn = '/v0/resource/plugins/example/from-document';
  assert.equal(location.href, `http://console.example${prefix}/v0/resource/plugins/example/from-document`);
  context._omcLocn = '/v0/resource/plugins/example/from-global';
  assert.equal(location.href, `http://console.example${prefix}/v0/resource/plugins/example/from-global`);

  window.open('/v0/management/example/export', '_blank');
  window.open('https://other.example/v0/management/example/export', '_blank');
  assert.deepEqual(opened, [
    { url: `${prefix}/v0/management/example/export`, target: '_blank' },
    { url: 'https://other.example/v0/management/example/export', target: '_blank' },
  ]);

  navigator.sendBeacon('/v0/management/example/ping', 'ok');
  navigator.sendBeacon(`${prefix}/v0/management/example/ping`, 'ok');
  assert.deepEqual(beacons, [
    { url: `${prefix}/v0/management/example/ping`, data: 'ok' },
    { url: `${prefix}/v0/management/example/ping`, data: 'ok' },
  ]);

  // Worker subclass construction preserves prototype via Reflect.construct.
  const subWorker = vm.runInContext(`
    class PluginWorker extends window.Worker { ping() { return 'pong'; } }
    new PluginWorker('/v0/resource/plugins/example/worker.js', { type: 'module' });
  `, context);
  assert.equal(subWorker.ping(), 'pong');
  new window.Worker('./relative-worker.js');
  assert.deepEqual(
    workers.map((w) => ({ url: w.url, type: w.options?.type })),
    [
      { url: `${prefix}/v0/resource/plugins/example/worker.js`, type: 'module' },
      { url: './relative-worker.js', type: undefined },
    ],
  );

  const img = new FakeImage();
  img.src = '/v0/resource/plugins/example/logo.png';
  assert.equal(img.src, `${prefix}/v0/resource/plugins/example/logo.png`);
  img.src = '';
  assert.equal(img.src, '');
  img.srcset = 'data:image/png;base64,AAA,BBB 1x, /v0/resource/plugins/example/logo@2x.png 2x';
  assert.equal(img.srcset, `data:image/png;base64,AAA,BBB 1x, ${prefix}/v0/resource/plugins/example/logo@2x.png 2x`);
  img.setAttribute('data-route', '/v0/management/example/status');
  assert.equal(img.getAttribute('data-route'), '/v0/management/example/status');
  img.setAttribute('toString', 'safe');
  assert.equal(img.getAttribute('tostring'), 'safe');
  img.setAttribute('style', 'background-image:url(/v0/resource/plugins/example/tile.png)');
  assert.equal(img.getAttribute('style'), `background-image:url(${prefix}/v0/resource/plugins/example/tile.png)`);

  new window.Audio('/v0/resource/plugins/example/sound.mp3');
  new window.Audio();
  assert.deepEqual(audios, [`${prefix}/v0/resource/plugins/example/sound.mp3`, undefined]);

  // CSSOM style assignments (including CSSStyleProperties layout, CSS escapes, and CSSStyleSheet rules)
  // rebase url(...) / @import / image-set(...) without touching content strings or comments.
  const style = new FakeCSSStyleProperties();
  style.backgroundImage = "url('/v0/resource/plugins/example/bg.png')";
  assert.equal(style.backgroundImage, `url('${prefix}/v0/resource/plugins/example/bg.png')`);
  style.backgroundImage = "url('/v0/resource/plugins/example/a\\ b.png')";
  assert.equal(style.backgroundImage, `url('${prefix}/v0/resource/plugins/example/a%20b.png')`);
  style.backgroundImage = 'url(/v0/resource/plugins/example/a\\20 b.png)';
  assert.equal(style.backgroundImage, `url(${prefix}/v0/resource/plugins/example/a%20b.png)`);
  style.setProperty('mask-image', 'image-set("/v0/resource/plugins/example/m1.png" 1x)');
  assert.equal(style.props.get('mask-image'), `image-set("${prefix}/v0/resource/plugins/example/m1.png" 1x)`);
  style.setProperty('content', '"/v0/management/example/status"');
  assert.equal(style.props.get('content'), '"/v0/management/example/status"');
  style.setProperty('content', '"url(/v0/resource/plugins/example/icon.png)"');
  assert.equal(style.props.get('content'), '"url(/v0/resource/plugins/example/icon.png)"');
  style.setProperty('content', 'url(/v0/resource/plugins/example/icon.png)');
  assert.equal(style.props.get('content'), `url(${prefix}/v0/resource/plugins/example/icon.png)`);
  style.backgroundImage = '/* url(/v0/resource/plugins/example/comment.png) */ url(/v0/resource/plugins/example/real.png)';
  assert.equal(style.backgroundImage, `/* url(/v0/resource/plugins/example/comment.png) */ url(${prefix}/v0/resource/plugins/example/real.png)`);
  style.cssText = 'background:url(/v0/resource/plugins/example/a.png);content:"url(/v0/resource/plugins/example/text.png)"';
  assert.equal(style.cssText, `background:url(${prefix}/v0/resource/plugins/example/a.png);content:"url(/v0/resource/plugins/example/text.png)"`);

  const sheet = new FakeCSSStyleSheet();
  sheet.insertRule('p { background-image: url(/v0/resource/plugins/example/rule.png) }', 0);
  sheet.replaceSync('@import "/v0/resource/plugins/example/theme.css";');
  assert.equal(insertedRules[0].rule, `p { background-image: url(${prefix}/v0/resource/plugins/example/rule.png) }`);
  assert.equal(replacedCSS[0], `@import "${prefix}/v0/resource/plugins/example/theme.css";`);

  const styleEl = new FakeElement('style');
  styleEl.textContent = 'p { background-image: url(/v0/resource/plugins/example/tc.png) }';
  assert.equal(styleEl.textContent, `p { background-image: url(${prefix}/v0/resource/plugins/example/tc.png) }`);
  styleEl.innerHTML = 'p { background-image: url(/v0/resource/plugins/example/ih.png) }';
  assert.equal(styleEl.innerHTML, `p { background-image: url(${prefix}/v0/resource/plugins/example/ih.png) }`);

  // innerHTML, outerHTML, ShadowRoot.innerHTML, and insertAdjacentHTML rebase
  // resource attributes while preserving text nodes and unmodified inputs.
  const container = new FakeElement('div');
  container.innerHTML = '<img src="/v0/resource/plugins/example/logo.png"><p>/v0/management/example/status</p>';
  assert.equal(container.innerHTML, `<img src="${prefix}/v0/resource/plugins/example/logo.png"></img ><p>/v0/management/example/status</p>`.replace('</img >', '</img>'));
  container.insertAdjacentHTML('beforeend', '<img src="/v0/resource/plugins/example/extra.png">');
  assert.equal(container.adjacent.at(-1).html, `<img src="${prefix}/v0/resource/plugins/example/extra.png"></img>`);

  const childInDiv = new FakeElement('span');
  childInDiv.parentElement = container;
  childInDiv.parentNode = container;
  childInDiv.outerHTML = '<img src="/v0/resource/plugins/example/outer.png">';
  assert.equal(childInDiv.outerHTML, `<img src="${prefix}/v0/resource/plugins/example/outer.png"></img>`);
  const unchangedOuter = { toString: () => '<p>plain</p>' };
  childInDiv.outerHTML = unchangedOuter;
  assert.equal(childInDiv.outerHTML, unchangedOuter);

  const shadowRoot = new FakeShadowRoot();
  shadowRoot.innerHTML = '<img src="/v0/resource/plugins/example/shadow.png">';
  assert.equal(shadowRoot.innerHTML, `<img src="${prefix}/v0/resource/plugins/example/shadow.png"></img>`);
  const unchangedShadow = { toString: () => '<p>shadow</p>' };
  shadowRoot.innerHTML = unchangedShadow;
  assert.equal(shadowRoot.innerHTML, unchangedShadow);
  shadowRoot.innerHTML = null;
  assert.equal(shadowRoot.innerHTML, null);

  const shadowChild = new FakeElement('div');
  shadowChild.parentElement = null;
  shadowChild.parentNode = shadowRoot;
  shadowChild.outerHTML = '<img src="/v0/resource/plugins/example/shadow-outer.png">';
  assert.equal(shadowChild.outerHTML, `<img src="${prefix}/v0/resource/plugins/example/shadow-outer.png"></img>`);
  shadowChild.insertAdjacentHTML('afterend', '<img src="/v0/resource/plugins/example/shadow-adj.png">');
  assert.equal(shadowChild.adjacent.at(-1).html, `<img src="${prefix}/v0/resource/plugins/example/shadow-adj.png"></img>`);

  const childInTextarea = new FakeElement('span');
  const textarea = new FakeElement('textarea');
  childInTextarea.parentElement = textarea;
  childInTextarea.parentNode = textarea;
  childInTextarea.outerHTML = '<img src="/v0/resource/plugins/example/raw.png">';
  assert.equal(childInTextarea.outerHTML, '<img src="/v0/resource/plugins/example/raw.png">');

  const link = new FakeLink();
  link.setAttribute('href', 'http://console.example/v0/resource/plugins/example/theme.css');
  assert.equal(link.href, `http://console.example${prefix}/v0/resource/plugins/example/theme.css`);

  const form = new FakeForm();
  form.action = '/v0/management/example/upload';
  assert.equal(form.action, `${prefix}/v0/management/example/upload`);

  const svgImage = new FakeElement('image');
  svgImage.setAttributeNS('http://www.w3.org/1999/xlink', 'xlink:href', '/v0/resource/plugins/example/icon.svg');
  assert.equal(svgImage.getAttributeNS('http://www.w3.org/1999/xlink', 'href'), `${prefix}/v0/resource/plugins/example/icon.svg`);

  // Anchor href stays native until activation (click, auxclick, or contextmenu).
  const detached = new FakeAnchor();
  detached.href = '/v0/management/example/export';
  assert.equal(detached.getAttribute('href'), '/v0/management/example/export');
  detached.click();
  assert.equal(detached.clickedHrefs.at(-1), `${prefix}/v0/management/example/export`);

  const spaAnchor = new FakeAnchor();
  spaAnchor.isConnected = true;
  spaAnchor.setAttribute('href', '/v0/resource/plugins/example/tab2');
  listeners.get('click')({ defaultPrevented: true, target: spaAnchor });
  assert.equal(spaAnchor.getAttribute('href'), '/v0/resource/plugins/example/tab2');

  listeners.get('click')({ defaultPrevented: false, target: spaAnchor });
  assert.equal(spaAnchor.getAttribute('href'), `${prefix}/v0/resource/plugins/example/tab2`);

  const middleAnchor = new FakeAnchor();
  middleAnchor.isConnected = true;
  middleAnchor.setAttribute('href', '/v0/resource/plugins/example/tab3');
  listeners.get('auxclick')({ defaultPrevented: false, target: middleAnchor });
  assert.equal(middleAnchor.getAttribute('href'), `${prefix}/v0/resource/plugins/example/tab3`);

  const menuAnchor = new FakeAnchor();
  menuAnchor.isConnected = true;
  menuAnchor.setAttribute('href', '/v0/resource/plugins/example/tab4');
  listeners.get('contextmenu')({ defaultPrevented: false, target: menuAnchor });
  assert.equal(menuAnchor.getAttribute('href'), `${prefix}/v0/resource/plugins/example/tab4`);
});

test('shim runs cleanly in a Web Worker global scope (without window) and rebases importScripts and fetch', async () => {
  const prefix = '/omc/api/v1/plugin-host';
  const imported = [];
  const requests = [];
  const location = new URL(`http://console.example${prefix}/v0/resource/plugins/example/worker.js`);
  const context = vm.createContext({
    location,
    URL,
    Request,
    importScripts: (...urls) => { imported.push(...urls); },
    fetch: async (input, options) => {
      const request = new Request(input, options);
      requests.push(request);
      return new Response('{}');
    },
  });
  vm.runInContext(shimSource.replace('"__OMC_PLUGIN_HOST_PREFIX__"', JSON.stringify(prefix)), context);

  context.importScripts('/v0/resource/plugins/example/lib.js', './relative.js');
  assert.deepEqual(imported, [`${prefix}/v0/resource/plugins/example/lib.js`, './relative.js']);

  await context.fetch('/v0/management/example/status');
  assert.equal(requests.at(-1).url, `http://console.example${prefix}/v0/management/example/status`);
  assert.equal(requests.at(-1).headers.get('X-OMC-Plugin-ID'), 'example');
  assert.equal(requests.at(-1).credentials, 'same-origin');

  // Repeated shim execution in the same worker global (e.g., module worker + static import)
  // must be idempotent rather than throwing on redefining _omcPath.
  vm.runInContext(shimSource.replace('"__OMC_PLUGIN_HOST_PREFIX__"', JSON.stringify(prefix)), context);

  // Strict worker directive prologue (including semicolonless `"use strict"\n`) + module-local `const location`
  // must not hit TDZ, syntax/TypeError, or disable strict mode.
  const isolatedLocation = new URL(`http://console.example${prefix}/v0/resource/plugins/example/strict-worker.js`);
  const posted = [];
  const strictContext = vm.createContext({
    location: isolatedLocation,
    URL,
    Request,
    postMessage: (msg) => { posted.push(msg); },
  });
  vm.runInContext(
    `"use strict";\n${shimSource.replace('"__OMC_PLUGIN_HOST_PREFIX__"', JSON.stringify(prefix))}\nconst location = "cache";\npostMessage({ strict: (function(){ return this === undefined; })(), location });`,
    strictContext,
  );
  assert.deepEqual(
    { strict: posted[0].strict, location: posted[0].location },
    { strict: true, location: 'cache' },
  );
});
