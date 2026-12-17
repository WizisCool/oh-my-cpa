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
