import { strict as assert } from 'node:assert';
import { describe, it } from 'node:test';

import { filterAuditEvents, filterServiceLogs, filterUsageEvents, summarizeAuditEvents } from './filters.mjs';
import { WINDOW_MS, attemptsBetween, routingAt, signalInstantsBetween } from './liveRouting.mjs';
import { DATASET, REFERENCE_MS, responseNameFor } from './routes.mjs';
import { rebase } from './time.mjs';

/**
 * A request to the demonstration's own host, so the path and query are what is under
 * test rather than any particular deployment.
 */
function request(path) {
  return new Request(`https://demo.example${path}`);
}

describe('the dataset the demonstration is served from', () => {
  it('is present and non-trivial', () => {
    // A dataset that failed to generate would otherwise pass every test below by
    // having nothing to check.
    assert.ok(REFERENCE_MS > 0, 'the dataset has no reference instant');
    assert.ok(
      Object.keys(DATASET.responses).length > 50,
      'the dataset has too few responses to be the console’s surface',
    );
  });

  it('carries no operator identity, credential or deployment hostname', () => {
    // The demonstration is public, so this is the assertion that matters most. It
    // looks for the classes of value that would be a leak rather than one literal, so
    // a future fixture cannot reintroduce one under a different name.
    const body = JSON.stringify(DATASET);
    for (const forbidden of [
      'junze',
      'dongjunze',
      'gmail.com',
      'vercel.app',
      'vcp_',
      'sk-',
      'ghp_',
      'xoxb-',
    ]) {
      assert.equal(
        body.includes(forbidden),
        false,
        `the dataset contains ${forbidden}`,
      );
    }
  });

  it('answers every response with a success', () => {
    // An error captured at export time would be served to a visitor as data.
    // Two deliberate exceptions are captured as the gateway's demonstration mode answers them:
    // the live usage stream, which the Worker streams itself, and the update stream, which the
    // demonstration console never opens because it polls the captured answers.
    const capturedAsNoContent = new Set(['usage-live', 'system-live', 'events-live', 'v1-events-live']);
    for (const [name, response] of Object.entries(DATASET.responses)) {
      const expected = capturedAsNoContent.has(name) ? 204 : 200;
      assert.equal(response.status, expected, `${name} was captured as ${response.status}`);
    }
  });

  it('answers the update stream with the captured 204', async () => {
    // The demonstration console keeps polling, so it never opens this stream; the route still
    // answers what the dataset captured rather than throwing on a body a 204 cannot carry.
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };
    const response = await worker.fetch(request('/api/v1/management/system/live'), env);
    assert.equal(response.status, 204);
    assert.equal(await response.text(), '');
  });

  it('streams live usage signals in the gateway\'s framing', async () => {
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };
    const response = await worker.fetch(request('/api/v1/usage/live'), env);
    assert.equal(response.status, 200);
    assert.match(response.headers.get('Content-Type'), /^text\/event-stream/);
    const reader = response.body.getReader();
    const first = new TextDecoder().decode((await reader.read()).value);
    await reader.cancel();
    assert.equal(first, 'retry: 2000\nevent: ready\ndata: {}\n\n');
  });
});

/**
 * Replaces every instant with a marker, leaving the rest of the response untouched.
 *
 * The complement of the Worker's own re-basing rules, and deliberately written separately
 * rather than imported: a helper that shared the implementation it is checking would agree
 * with it about a misread field, which is exactly the mistake the re-basing made once
 * already when it read `claude-haiku-4-5` as a date.
 */
function withoutInstants(value) {
  const INSTANT_BY_NAME = /(?:^|_)at_ms$/;
  const INSTANT_NAMED = new Set([
    't', 'to_ms', 'from_ms', 'as_of_ms', 'timestamp_ms', 'latest_after', 'from', 'to', 'modified',
    'exported_at', 'time', 'last_capture_at', 'last_run_at',
    'start_ms', 'end_ms', 'cycle_start_ms', 'cycle_reset_ms', 'retention_start_ms',
  ]);
  const RFC3339 = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/;

  if (Array.isArray(value)) return value.map(withoutInstants);
  if (value !== null && typeof value === 'object') {
    const out = {};
    for (const [name, item] of Object.entries(value)) {
      out[name] =
        INSTANT_BY_NAME.test(name) || INSTANT_NAMED.has(name) ? '<instant>' : withoutInstants(item);
    }
    return out;
  }
  if (typeof value === 'string' && RFC3339.test(value)) return '<instant>';
  return value;
}

/**
 * The request list the console renders, served the way the page reads it.
 *
 * Rows are compared against a detail opened from one of them, so both sides have to go
 * through the Worker's own re-base rather than through the dataset's raw values.
 */
async function listedEvents(worker, env) {
  const response = await worker.fetch(request('/api/v1/usage/events'), env);
  return (await response.json()).items;
}

describe('routing', () => {
  it('serves each dashboard preset from its own captured window', () => {
    // Not the same response relabelled: the picker's positions have to hold different
    // numbers, or the control would look broken.
    const names = ['15m', '1h', '6h', '24h', '7d', '30d', '90d', 'all'].map((preset) =>
      responseNameFor(request(`/api/v1/management/dashboard?preset=${preset}`)),
    );
    assert.equal(new Set(names).size, names.length, 'two presets resolve to one response');
    for (const name of names) {
      assert.ok(DATASET.responses[name], `${name} is not in the dataset`);
    }
  });

  it('keeps Insights week windows and rhythm weekdays aligned after rebasing', async (t) => {
    const dayMs = 86_400_000;
    t.mock.method(Date, 'now', () => REFERENCE_MS + 10 * dayMs + 3_600_000);
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };
    for (const preset of ['7d', '30d', '90d', 'all']) {
      for (const view of ['cube', 'rhythm', 'clients']) {
        const response = await worker.fetch(request(`/api/v1/management/insights/${view}?preset=${preset}`), env);
        const captured = JSON.parse(DATASET.responses[`insights-${view}-${preset}`].body);
        const expected = rebase(captured, 7 * dayMs);
        expected.window.open_end = false;
        assert.deepEqual(await response.json(), expected, `${view}/${preset}`);
      }
    }
  });

  it('replays Trends windows on the same calendar grid and keeps telemetry durations intact', async (t) => {
    const dayMs = 86_400_000;
    t.mock.method(Date, 'now', () => REFERENCE_MS + 10 * dayMs + 3_600_000);
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };
    for (const preset of ['24h', '7d', '30d', '90d', 'all']) {
      for (const view of ['usage', 'telemetry']) {
        const path = `/api/v1/management/trends/${view}?preset=${preset}`;
        const response = await worker.fetch(request(path), env);
        assert.equal(response.status, 200, path);
        const captured = JSON.parse(DATASET.responses[`trends-${view}-${preset}`].body);
        const decoded = await response.json();
        assert.equal(decoded.window.preset, preset);
        assert.equal(decoded.window.open_end, false);
        assert.equal(decoded.window.from, captured.window.from + 7 * dayMs);
        assert.equal(decoded.buckets[0].start_ms, captured.buckets[0].start_ms + 7 * dayMs);
        assert.deepEqual(withoutInstants(decoded.buckets), withoutInstants(captured.buckets));
        if (view === 'telemetry') {
          assert.ok(decoded.scatter.length > 0 && decoded.scatter.length <= 240);
          assert.equal(decoded.scatter[0].timestamp_ms, captured.scatter[0].timestamp_ms + 7 * dayMs);
          assert.deepEqual(withoutInstants(decoded.scatter), withoutInstants(captured.scatter));
          assert.equal(decoded.summary.latency_p95_ms, captured.summary.latency_p95_ms);
          assert.equal(decoded.summary.ttft_p50_ms, captured.summary.ttft_p50_ms);
          if (preset === '7d') {
            for (const metric of ['rate_limited_429', 'upstream_5xx', 'stream_truncated', 'force_cooldown', 'model_substituted']) {
              assert.ok(decoded.summary[metric] > 0, `missing demonstration example for ${metric}`);
            }
            assert.ok(decoded.substitution_pairs.length > 0);
          }
        } else if (captured.compare_window !== null) {
          assert.equal(decoded.compare_window.from, captured.compare_window.from + 7 * dayMs);
        }
      }
    }
    const grouped = await worker.fetch(request('/api/v1/management/trends/usage?group_by=client_agent&top=5'), env);
    assert.equal(grouped.status, 200);
    assert.equal((await grouped.json()).group_by, 'client_agent');
    const filtered = await worker.fetch(request('/api/v1/management/trends/telemetry?client_agent=claude-code'), env);
    assert.equal(filtered.status, 404);
    assert.equal((await filtered.json()).code, 'demo_uncaptured');
  });

  it('rebases quota cycle and bucket boundaries with the viewer clock and filters credential summaries', async (t) => {
    const deltaMs = 9 * 86_400_000 + 654_321;
    t.mock.method(Date, 'now', () => REFERENCE_MS + deltaMs);
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };
    const path = '/api/v1/management/trends/quota';
    const captured = JSON.parse(DATASET.responses['trends-quota'].body);
    const response = await worker.fetch(request(`${path}?provider=codex&auth_index=auth-codex-01`), env);
    assert.equal(response.status, 200);
    const decoded = await response.json();
    assert.equal(decoded.as_of_ms, captured.as_of_ms + deltaMs);
    assert.equal(decoded.summary.active_credentials, 1);
    const [credential] = decoded.items;
    assert.equal(credential.auth_index, 'auth-codex-01');
    assert.equal(decoded.summary.observable_windows, credential.windows.length);
    const before = captured.items.find((item) => item.auth_index === credential.auth_index).windows[0];
    const [window] = credential.windows;
    assert.ok(window.cycles.length >= 3);
    assert.ok(window.buckets.some((bucket) => bucket.is_forecast));
    assert.equal(window.cycle_start_ms, before.cycle_start_ms + deltaMs);
    assert.equal(window.cycle_reset_ms, before.cycle_reset_ms + deltaMs);
    assert.equal(window.buckets[0].start_ms, before.buckets[0].start_ms + deltaMs);
    assert.equal(window.buckets[0].end_ms, before.buckets[0].end_ms + deltaMs);
    assert.deepEqual(withoutInstants(window.buckets), withoutInstants(before.buckets));
    assert.equal(window.cycles[1].cycle_reset_ms, before.cycles[1].cycle_reset_ms + deltaMs);
  });

  it('filters the Insights cube by client_agent in agreement with insights-clients and marks filtered rhythm uncaptured', async (t) => {
    const dayMs = 86_400_000;
    t.mock.method(Date, 'now', () => REFERENCE_MS + 10 * dayMs + 3_600_000);
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };

    for (const preset of ['24h', '7d', '30d', '90d', 'all']) {
      const clientsPayload = JSON.parse(DATASET.responses[`insights-clients-${preset}`].body);
      for (const client of clientsPayload.clients) {
        const cubeRes = await worker.fetch(
          request(`/api/v1/management/insights/cube?preset=${preset}&client_agent=${encodeURIComponent(client.id)}`),
          env,
        );
        assert.equal(cubeRes.status, 200, `${preset}/${client.id}`);
        const cube = await cubeRes.json();
        const reqCol = cube.columns.indexOf('requests');
        const tokCol = cube.columns.indexOf('total_tokens');
        const costCol = cube.columns.indexOf('cost_nanos');
        const sum = (col) => cube.rows.reduce((acc, row) => acc + row[col], 0);
        assert.equal(sum(reqCol), client.requests, `${preset}/${client.id} requests`);
        assert.equal(sum(tokCol), client.total_tokens, `${preset}/${client.id} tokens`);
        assert.equal(sum(costCol), client.cost_nanos, `${preset}/${client.id} cost`);
        assert.equal(cube.coverage.fact_requests, client.requests, `${preset}/${client.id} coverage`);
        if (preset !== 'all') {
          assert.ok(cube.previous_rows.length > 0, `${preset}/${client.id} retains comparison rows`);
        }

        const rhythmRes = await worker.fetch(
          request(`/api/v1/management/insights/rhythm?preset=${preset}&client_agent=${encodeURIComponent(client.id)}`),
          env,
        );
        assert.equal(rhythmRes.status, 404, `rhythm ${preset}/${client.id}`);
        assert.equal((await rhythmRes.json()).code, 'demo_uncaptured');
      }
    }

    // Multiple clients combine additively; an unknown client returns an empty cube.
    const multiRes = await worker.fetch(
      request('/api/v1/management/insights/cube?preset=7d&client_agent=claude-code&client_agent=opencode'),
      env,
    );
    assert.equal(multiRes.status, 200);
    const multi = await multiRes.json();
    const reqCol = multi.columns.indexOf('requests');
    assert.equal(multi.rows.reduce((acc, row) => acc + row[reqCol], 0), 325 + 810);

    const unknownRes = await worker.fetch(
      request('/api/v1/management/insights/cube?preset=7d&client_agent=nonexistent-client'),
      env,
    );
    assert.equal(unknownRes.status, 200);
    const unknown = await unknownRes.json();
    assert.equal(unknown.rows.length, 0);
    assert.equal(unknown.previous_rows.length, 0);

    // When the usage-events mapping is missing or incomplete for an active client, answer demo_uncaptured rather than 0 rows.
    const { filterInsightsCube } = await import('./filters.mjs');
    const capturedCube7d = JSON.parse(DATASET.responses['insights-cube-7d'].body);
    assert.equal(
      filterInsightsCube(capturedCube7d, new URL('https://demo.example/api/v1/management/insights/cube?preset=7d&client_agent=claude-code'), { dataset: { responses: {} } }),
      undefined,
    );
    assert.equal(
      filterInsightsCube(capturedCube7d, new URL('https://demo.example/api/v1/management/insights/cube?preset=7d&client_agent=claude-code'), {
        dataset: {
          responses: {
            'usage-events': { body: JSON.stringify({ items: [] }) },
            'insights-clients-7d': DATASET.responses['insights-clients-7d'],
          },
        },
      }),
      undefined,
    );
  });

  it('refuses Insights windows and granularities absent from the capture', async (t) => {
    t.mock.method(Date, 'now', () => Date.UTC(2026, 9, 24, 12));
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };
    for (const query of ['preset=today', 'preset=yesterday', 'preset=this_week', 'preset=last_week',
      'preset=this_month', 'preset=last_month', 'from=1767139200000&to=1767225600000',
      'preset=7d&bucket=month', 'preset=unknown']) {
      for (const view of ['cube', 'rhythm', 'clients']) {
        const response = await worker.fetch(request(`/api/v1/management/insights/${view}?${query}`), env);
        assert.equal(response.status, 404, `${view}?${query}`);
        assert.deepEqual(await response.json(), {
          error: 'this Insights window or granularity is not captured in the demonstration', code: 'demo_uncaptured',
        });
      }
    }
  });

  it('defaults the dashboard to the console’s own default window', () => {
    assert.equal(
      responseNameFor(request('/api/v1/management/dashboard')),
      'dashboard-24h',
    );
  });

  it('serves the captured data-retention response', async () => {
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };
    const response = await worker.fetch(request('/api/v1/management/system/data-retention'), env);
    assert.equal(response.status, 200);
    assert.equal((await response.json()).source, JSON.parse(DATASET.responses['system-data-retention'].body).source);
  });

  it('serves both model groupings', () => {
    const byCall = responseNameFor(
      request('/api/v1/management/dashboard/models?preset=24h&group_by=call'),
    );
    const byModel = responseNameFor(
      request('/api/v1/management/dashboard/models?preset=24h&group_by=model'),
    );
    assert.notEqual(byCall, byModel, 'the two groupings resolve to one response');
    assert.ok(DATASET.responses[byCall]);
    assert.ok(DATASET.responses[byModel]);
  });

  it('answers the heatmap for a viewer in any timezone', () => {
    // The console sends the viewer's IANA zone, which cannot be enumerated, so the
    // route has to answer every one of them rather than only the captured two.
    for (const zone of ['UTC', 'Asia/Kuala_Lumpur', 'America/New_York', 'Pacific/Chatham']) {
      const name = responseNameFor(
        request(`/api/v1/management/dashboard/token-heatmap?tz=${encodeURIComponent(zone)}`),
      );
      assert.ok(DATASET.responses[name], `${zone} resolved to a missing response`);
    }
  });

  it('answers a request record for whichever record the console opened', async () => {
    // Keyed to the captured id alone, every other row in the list answered "the
    // demonstration does not answer /api/v1/usage/events/…" - an English sentence about
    // a route, shown to a visitor who had just clicked a request.
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };
    const rows = JSON.parse(DATASET.responses['usage-events'].body).items;
    assert.ok(rows.length > 1, 'the list capture has to hold more than one record');
    for (const row of [rows[0], rows[rows.length - 1]]) {
      const response = await worker.fetch(request(`/api/v1/usage/events/${row.id}`), env);
      assert.equal(response.status, 200, `id ${row.id} was not answered`);
      const event = (await response.json()).event;
      // The drawer renders these, so a detail that named a different record than the row
      // that was clicked is the demonstration contradicting its own list on one screen.
      assert.equal(event.id, row.id);
      assert.equal(event.request_id, row.request_id);
      assert.equal(event.model, row.model);
      assert.equal(event.provider, row.provider);
      // The embedded timestamp is on the capture's calendar like every other instant, so the
      // identity has to be copied in before the re-base rather than after it: copied in
      // afterwards it stayed on the capture's date, months away from the row that was
      // clicked. The assertion is against the list the drawer was opened from, because that
      // is the surface the two have to agree with.
      const listed = (await listedEvents(worker, env)).find((item) => item.id === row.id);
      assert.ok(listed, `id ${row.id} is not in the served list`);
      const drift = Math.abs(event.timestamp_ms - listed.timestamp_ms);
      assert.ok(drift < 60_000, `id ${row.id}: detail and list are ${drift}ms apart`);
    }
  });

  it('answers a record the dataset does not hold without inventing one', async () => {
    // Turning it into the captured record's detail would describe a request the visitor
    // never clicked, which is worse than saying there is nothing here.
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };
    const rows = JSON.parse(DATASET.responses['usage-events'].body).items;
    const absent = Math.max(...rows.map((row) => row.id)) + 5000;
    const response = await worker.fetch(request(`/api/v1/usage/events/${absent}`), env);
    // The status is part of the answer: a 200 with an error body is read as a successful
    // detail that happens to be missing its event.
    assert.equal(response.status, 404);
    const served = await response.json();
    assert.equal(served.event, undefined, 'an unknown id was answered with a record');
    assert.equal(served.code, 'demo_record_unknown');
  });

  it('still refuses a request log, which quotes request content', async () => {
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };
    const rows = JSON.parse(DATASET.responses['usage-events'].body).items;
    const response = await worker.fetch(request(`/api/v1/usage/events/${rows[0].id}/request-log`), env);
    assert.equal(response.status, 403);
  });

  it('answers every fixed route the console reads', () => {
    const paths = [
      '/api/v1/management/overview',
      '/api/v1/management/system',
      '/api/v1/management/providers',
      '/api/v1/management/routing',
      '/api/v1/management/routing/models',
      '/api/v1/management/api-keys',
      '/api/v1/management/auth-files',
      '/api/v1/management/auth-files/model-aliases',
      '/api/v1/management/auth-files/excluded-models',
      '/api/v1/management/quota',
      '/api/v1/management/logs',
      '/api/v1/management/plugins',
      '/api/v1/management/plugins/settings',
      '/api/v1/management/system/live',
      '/api/v1/management/plugins/usage-exporter/config',
      '/api/v1/management/plugin-store',
      '/api/v1/management/config',
      '/api/v1/pricing',
      '/api/v1/pricing/attention',
      '/api/v1/pricing/catalog',
      '/api/v1/pricing/models/claude-opus-5.5',
      '/api/v1/preferences',
      '/api/v1/resources',
      '/api/v1/playground/models',
      '/api/v1/usage/events',
      '/api/v1/usage/facets',
      '/api/v1/usage/ingest-status',
      '/api/v1/management/audit/events',
      '/api/v1/management/request-error-logs',
      // The session endpoint is under the auth root rather than under /api/v1, which is
      // the shape the console calls. It is listed here because getting it wrong puts
      // every page on the login card instead of the console.
      '/api/auth/session',
    ];
    for (const path of paths) {
      const name = responseNameFor(request(path));
      assert.ok(name, `${path} has no dataset entry`);
      assert.ok(DATASET.responses[name], `${path} resolved to a missing response`);
    }
  });

  it('answers a plugin settings document only for a plugin the dataset holds', () => {
    // Another plugin's document would be the wrong settings shown under this plugin's name.
    assert.equal(responseNameFor(request('/api/v1/management/plugins/usage-exporter/config')), 'plugin-config-usage-exporter');
    assert.equal(responseNameFor(request('/api/v1/management/plugins/not-installed/config')), undefined);
  });

  it('answers a price editor read only for a model the dataset holds', () => {
    // Another model's price history would be the wrong history shown under this name.
    assert.equal(responseNameFor(request('/api/v1/pricing/models/gpt-6.1-terra-high')), 'pricing-model-gpt-6.1-terra-high');
    assert.equal(responseNameFor(request('/api/v1/pricing/models/not-a-served-model')), undefined);
  });

  it('serves the playground directory and refuses inference', async () => {
    // The directory is a generated read, while the inference call would spend provider
    // entitlement. The two halves therefore belong on opposite sides of the Worker's
    // boundary even though they share a console page.
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };
    const models = await worker.fetch(request('/api/v1/playground/models?client_key_fingerprint=fixture'), env);
    assert.equal(models.status, 200);
    assert.ok((await models.json()).models.length > 0);

    const chat = await worker.fetch(
      new Request('https://demo.example/api/v1/playground/chat', { method: 'POST', body: '{}' }),
      env,
    );
    assert.equal(chat.status, 403);
    assert.equal((await chat.json()).code, 'demo_operation_refused');
  });

  it('reports the preset the console asked for', async () => {
    // The dataset holds closed windows, so a captured response echoes `custom`. The
    // console labels its range picker from this field, so serving the captured value
    // would leave the picker reading "custom" after a visitor chose "7 days".
    const { default: worker } = await import('./worker.mjs');
    const response = await worker.fetch(
      new Request('https://demo.example/api/v1/management/dashboard?preset=7d'),
      { ASSETS: { fetch: () => new Response('', { status: 200 }) } },
    );
    const payload = await response.json();
    assert.equal(payload.window.preset, '7d');
  });

  it('serves the health check from the dataset, not from a hand-written body', async () => {
    // This is the bug in the other direction from the session path. `/api/healthz` was
    // answered by a hardcoded response in the Worker, and that response omitted
    // `cpa_connected` - the field the console's header reads to decide whether it shows
    // the gateway as reachable. Every page then displayed "CPA offline" while the
    // overview reported it connected. The test asserts the served body equals the
    // captured one, which is what fails when a response is written by hand beside a
    // dataset that already has it.
    const { default: worker } = await import('./worker.mjs');
    const response = await worker.fetch(new Request('https://demo.example/api/healthz'), {
      ASSETS: { fetch: () => new Response('', { status: 200 }) },
    });
    const served = await response.json();
    const captured = JSON.parse(DATASET.responses.healthz.body);
    assert.deepEqual(served, captured);
    assert.equal(served.cpa_connected, true, 'the header reads this to report gateway reachability');
  });

  it('serves every fixed route from its dataset entry, changing only instants', async () => {
    // The general form of the test above: any response the Worker composes rather than
    // serving is one that can drift from what the console was built against, and the
    // health check proved that by drifting on the day it was written.
    //
    // Instants are compared separately rather than excluded, because re-basing them is
    // the Worker's job - a test that demanded byte equality would fail on every response
    // carrying a timestamp and would be measuring the clock, not the routing. What is
    // asserted is that nothing else differs: no field missing, none invented, no value
    // changed by the walk.
    const { default: worker } = await import('./worker.mjs');
    for (const path of [
      '/api/auth/session',
      '/api/v1/management/overview',
      '/api/v1/management/system',
      '/api/v1/management/routing',
      '/api/v1/management/routing/models',
      '/api/v1/preferences',
      '/api/v1/pricing',
      '/api/v1/usage/events',
    ]) {
      const response = await worker.fetch(new Request(`https://demo.example${path}`), {
        ASSETS: { fetch: () => new Response('', { status: 200 }) },
      });
      assert.equal(response.status, 200, `${path} did not answer`);
      const name = responseNameFor(request(path));
      assert.deepEqual(
        withoutInstants(await response.json()),
        withoutInstants(JSON.parse(DATASET.responses[name].body)),
        `${path} does not match its captured response`,
      );
    }
  });

  it('filters usage events by model, result, and search query', async () => {
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };
    const failedRes = await worker.fetch(request('/api/v1/usage/events?result=failed'), env);
    assert.equal(failedRes.status, 200);
    const failedBody = await failedRes.json();
    assert.ok(failedBody.items.length > 0);
    assert.ok(failedBody.items.every((item) => item.failed === true));

    const hydrogenRes = await worker.fetch(request('/api/v1/usage/events?model=gemini-4-hydrogen'), env);
    assert.equal(hydrogenRes.status, 200);
    const hydrogenBody = await hydrogenRes.json();
    assert.ok(hydrogenBody.items.length > 0);
    assert.ok(hydrogenBody.items.every((item) => item.model === 'gemini-4-hydrogen'));

    const facetsRes = await worker.fetch(request('/api/v1/usage/facets?preset=15m&q=gemini-4-hydrogen'), env);
    assert.equal(facetsRes.status, 200);
    const facetsBody = await facetsRes.json();
    assert.ok(Array.isArray(facetsBody.facets?.models));
    assert.equal(facetsBody.models, undefined);
  });

  it('refuses routing plan writes', async () => {
    const { default: worker } = await import('./worker.mjs');
    const response = await worker.fetch(new Request('https://demo.example/api/v1/management/routing', {
      method: 'PATCH',
      body: '{}',
    }), { ASSETS: { fetch: () => new Response('', { status: 200 }) } });
    assert.equal(response.status, 403);
    assert.equal((await response.json()).code, 'demo_operation_refused');
  });

  it('does not answer a path it has no data for', () => {
    // A route that fell through to a default would render a page with another page's
    // numbers, which is worse than an error the console can explain.
    assert.equal(responseNameFor(request('/api/v1/management/not-a-real-route')), undefined);
  });
});

describe('re-basing onto the viewer’s clock', () => {
  it('moves a millisecond instant by the delta', () => {
    const moved = rebase({ t: REFERENCE_MS }, 3_600_000);
    assert.equal(moved.t, REFERENCE_MS + 3_600_000);
  });

  it('moves a seconds instant by the delta in seconds', () => {
    // A seconds field is three orders of magnitude smaller, and shifting it by a
    // millisecond delta would move it millions of years.
    const seconds = Math.floor(REFERENCE_MS / 1000);
    const moved = rebase({ modified: seconds }, 3_600_000);
    assert.equal(moved.modified, seconds + 3600);
  });

  it('moves a price version with the history it priced', () => {
    assert.equal(rebase({ effective_from_ms: REFERENCE_MS }, 3_600_000).effective_from_ms, REFERENCE_MS + 3_600_000);
  });

  it('moves a ranking UTC day by whole days with its instants', () => {
    const moved = rebase({ utc_day: '2026-01-01', committed_at_ms: REFERENCE_MS }, 3 * 86_400_000 + 3_600_000);
    assert.equal(moved.utc_day, '2026-01-04');
    assert.equal(moved.committed_at_ms, REFERENCE_MS + 3 * 86_400_000 + 3_600_000);
  });

  it('names a ranking board window for the viewer day', () => {
    // 2026-01-01 plus 333 days and an hour is Monday 2026-11-30, 01:00 UTC.
    const delta = 333 * 86_400_000 + 3_600_000;
    const board = (period, start, end) => rebase({ board: 'cost', period, start, end, generated_at: '2026-01-01T00:00:00Z', entries: [] }, delta);
    assert.deepEqual([board('today', '2026-01-01', '2026-01-02').start, board('today').end], ['2026-11-30', '2026-12-01']);
    assert.deepEqual([board('week').start, board('week').end], ['2026-11-23', '2026-11-30']);
    assert.deepEqual([board('month').start, board('month').end], ['2026-10-01', '2026-11-01']);
    assert.deepEqual([board('year').start, board('year').end], ['2026-01-01', '2027-01-01']);
    const all = board('all', '0001-01-01', null);
    assert.deepEqual([all.start, all.end, all.generated_at], ['0001-01-01', null, '2026-11-30T01:00:00.000Z']);
  });

  it('leaves an unset instant unset', () => {
    assert.equal(rebase({ updated_at_ms: 0 }, 3_600_000).updated_at_ms, 0);
  });

  it('moves a window and its buckets together', () => {
    // The property the dashboard depends on: a bucket never falls outside the window
    // it is drawn in.
    const before = { from: REFERENCE_MS, to: REFERENCE_MS + 60_000, t: REFERENCE_MS };
    const after = rebase(before, 86_400_000);
    assert.equal(after.to - after.from, 60_000);
    assert.ok(after.t >= after.from && after.t <= after.to);
  });

  it('moves an instant written as text without clobbering object-shaped last_refresh', () => {
    const moved = rebase({
      observed: 'x',
      time: '2026-01-01T00:00:00Z',
      access_token_expires_at: '2026-01-01T01:00:00Z',
      next_refresh_after: '2026-01-01T00:05:00Z',
      last_refresh: '2025-12-31T23:30:00Z',
      quota: { last_refresh: { attempted_at_ms: 1767225600000, outcome: 'succeeded' } },
      inference_verified: true,
      renewal_verified: false,
    }, 1000);
    assert.equal(moved.time, '2026-01-01T00:00:01.000Z');
    assert.equal(moved.access_token_expires_at, '2026-01-01T01:00:01.000Z');
    assert.equal(moved.next_refresh_after, '2026-01-01T00:05:01.000Z');
    assert.equal(moved.last_refresh, '2025-12-31T23:30:01.000Z');
    assert.deepEqual(moved.quota.last_refresh, { attempted_at_ms: 1767225601000, outcome: 'succeeded' });
    assert.equal(moved.inference_verified, true);
    assert.equal(moved.renewal_verified, false);
  });

  it('never rewrites a value that merely looks like a date to a lenient parser', () => {
    // This is a real bug that shipped in the first version of this module. `Date.parse`
    // reads `claude-haiku-4-5` as the 4th of May and `gpt-5` as a date in 2001, so a
    // rebase built on it turned the model catalogue into a list of models named after
    // dates. Model names are the values the console puts in front of a visitor, which
    // is what makes this worse than a display glitch.
    const models = {
      models: [
        { model: 'claude-haiku-4-5' },
        { model: 'gpt-5' },
        { model: 'gemini-2.5-flash' },
        { model: 'gpt-5.1-codex' },
      ],
    };
    assert.deepEqual(rebase(models, 86_400_000), models);
  });

  it('leaves values that are not instants alone', () => {
    // The failure this guards against is silent: a shifted token count or price is
    // still a plausible number.
    const untouched = {
      tokens: 1234,
      latency_ms: 812,
      ttft_ms: 135,
      latency_p95_ms: 812,
      ttft_p50_ms: 135,
      cost_usd: 0.02983525,
      id: 13580,
      version: 1,
    };
    assert.deepEqual(rebase(untouched, 3_600_000), untouched);
  });

  it('walks nested structures and arrays', () => {
    const moved = rebase(
      { window: { from: REFERENCE_MS }, items: [{ timestamp_ms: REFERENCE_MS }] },
      1000,
    );
    assert.equal(moved.window.from, REFERENCE_MS + 1000);
    assert.equal(moved.items[0].timestamp_ms, REFERENCE_MS + 1000);
  });
});

describe('the deployment custom icon library', () => {
  it('serves fixture metadata and SVG content while refusing validation and writes', async () => {
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };
    const metadata = await worker.fetch(request('/api/v1/custom-icons'), env);
    assert.equal(metadata.status, 200);
    const { icons } = await metadata.json();
    assert.equal(icons.length, 1);
    assert.equal(icons[0].name, 'Team Relay');
    assert.equal(icons[0].content, undefined);
    const content = await worker.fetch(request(`/api/v1/custom-icons/${icons[0].id}/content?revision=1`), env);
    assert.equal(content.status, 200);
    assert.match(content.headers.get('Content-Type'), /image\/svg\+xml/);
    assert.match(await content.text(), /<svg/);
    for (const [method, path] of [
      ['POST', '/api/v1/custom-icons/preview'], ['POST', '/api/v1/custom-icons'],
      ['PATCH', `/api/v1/custom-icons/${icons[0].id}`], ['DELETE', `/api/v1/custom-icons/${icons[0].id}`],
    ]) {
      const refused = await worker.fetch(new Request(`https://demo.example${path}`, { method }), env);
      assert.equal(refused.status, 403);
      assert.equal((await refused.json()).code, 'demo_operation_refused');
    }
  });
});


it('rebases current and previous capacity ranges without changing their basis or amounts', () => {
  const before = { usage: { from_ms: REFERENCE_MS - 1000, to_ms: REFERENCE_MS, tokens: 10 }, capacity: { basis: 'previous_cycle', from_ms: REFERENCE_MS - 6000, observed_at_ms: REFERENCE_MS - 2000, reset_at_ms: REFERENCE_MS - 1000, tokens: 100 } };
  const after = rebase(before, 3600000);
  assert.equal(after.usage.from_ms, before.usage.from_ms + 3600000);
  assert.equal(after.usage.to_ms, before.usage.to_ms + 3600000);
  assert.equal(after.capacity.from_ms, before.capacity.from_ms + 3600000);
  assert.equal(after.capacity.observed_at_ms, before.capacity.observed_at_ms + 3600000);
  assert.equal(after.capacity.reset_at_ms, before.capacity.reset_at_ms + 3600000);
  assert.equal(after.capacity.basis, 'previous_cycle');
  assert.equal(after.capacity.tokens, 100);
});

it('routes and rebases subscription-cycle usage responses only for credentials with verified billing periods', () => {
  const name = responseNameFor(request('/api/v1/management/quota/auth-codex-01/subscription-cycle'));
  assert.equal(name, 'quota-subscription-cycle-auth-codex-01');
  const payload = JSON.parse(DATASET.responses[name].body);
  assert.equal(payload.source, 'live_subscription');
  assert.ok(payload.current && payload.current.from_ms < payload.current.to_ms);
  const shifted = rebase(payload, 3600000);
  assert.equal(shifted.current.from_ms, payload.current.from_ms + 3600000);
  assert.equal(shifted.current.to_ms, payload.current.to_ms + 3600000);
  assert.equal(shifted.current.measured_at_ms, payload.current.measured_at_ms + 3600000);
  assert.equal(shifted.current.elapsed_percent, payload.current.elapsed_percent);

  for (const absent of ['auth-codex-02', 'auth-claude-01', 'auth-antigravity-01', 'unknown-cred']) {
    assert.equal(responseNameFor(request(`/api/v1/management/quota/${absent}/subscription-cycle`)), undefined);
  }
});

describe('provider-wide OAuth model rules', () => {
  it('serves the selected provider catalog without borrowing another provider', () => {
    for (const provider of ['claude', 'codex']) {
      const name = responseNameFor(request(`/api/v1/management/auth-files/provider-models?provider=${provider}`));
      assert.equal(name, `auth-files-provider-models-${provider}`);
      const catalog = JSON.parse(DATASET.responses[name].body);
      assert.equal(catalog.provider, provider);
      assert.equal(catalog.available, true);
      assert.ok(catalog.models.length > 0);
    }
    const unknown = responseNameFor(request('/api/v1/management/auth-files/provider-models?provider=plugin-without-catalog'));
    assert.equal(unknown, 'auth-files-provider-models-none');
    assert.equal(JSON.parse(DATASET.responses[unknown].body).available, false);
    assert.deepEqual(JSON.parse(DATASET.responses[unknown].body).models, []);
  });

  it('refuses durable OAuth rule mutations', async () => {
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };
    for (const section of ['model-aliases', 'excluded-models']) {
      const response = await worker.fetch(new Request(`https://demo.example/api/v1/management/auth-files/${section}`, {
        method: 'PATCH', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ provider: 'codex', models: ['*'], aliases: [] }),
      }), env);
      assert.equal(response.status, 403);
    }
  });
});

describe('read-only credential warmup projections', () => {
  it('routes warmup settings to its captured state and catalog projection', () => {
    const settings = responseNameFor(request('/api/v1/management/quota/warmup/settings'));
    assert.equal(settings, 'warmup-settings');
    const state = JSON.parse(DATASET.responses[settings].body);
    assert.ok(Array.isArray(state.tasks));
    assert.ok(Array.isArray(state.runs));
    assert.ok(Array.isArray(state.catalog?.providers));
  });
});

describe('usage-events client_agent search and call-point fallback parity', () => {
  it('matches client_agent in free-text q search and falls back model_alias to model when unaliased', async () => {
    const { filterUsageEvents } = await import('./filters.mjs');
    const sample = {
      window: { from: 1000, to: 9000 },
      limit: 50,
      items: [
        { id: 3, timestamp_ms: 6000, model: 'gpt-4o', model_alias: '', provider: 'openai', api_group_key: 'hmac:a', user_agent: '', failed: false, pricing_status: 'priced' },
        { id: 2, timestamp_ms: 5000, model: 'gpt-5', model_alias: '', provider: 'codex', api_group_key: 'claude', client_agent: 'claude-code', user_agent: 'claude-cli/2.1.3', failed: false, pricing_status: 'priced' },
        { id: 1, timestamp_ms: 4000, model: 'gpt-5', model_alias: 'fast', provider: 'codex', api_group_key: 'hmac:a', client_agent: ' hindsight ', user_agent: 'hindsight/1.2.0', failed: false, pricing_status: 'priced' },
      ],
    };
    const byQuery = filterUsageEvents(sample, new URL('https://demo.example/api/v1/usage/events?q=claude-code'), 0);
    assert.deepEqual(byQuery.items.map((row) => row.id), [2]);

    const byUnknownQuery = filterUsageEvents(sample, new URL('https://demo.example/api/v1/usage/events?q=unknown'), 0);
    assert.deepEqual(byUnknownQuery.items.map((row) => row.id), [3]);

    const byUnknownFilter = filterUsageEvents(sample, new URL('https://demo.example/api/v1/usage/events?client_agent=unknown'), 0);
    assert.deepEqual(byUnknownFilter.items.map((row) => row.id), [3]);

    const byCallPoint = filterUsageEvents(sample, new URL('https://demo.example/api/v1/usage/events?model_alias=gpt-5'), 0);
    assert.deepEqual(byCallPoint.items.map((row) => row.id), [2]);

    const byAlias = filterUsageEvents(sample, new URL('https://demo.example/api/v1/usage/events?model_alias=fast'), 0);
    assert.deepEqual(byAlias.items.map((row) => row.id), [1]);

    const byTrimmedAgent = filterUsageEvents(sample, new URL('https://demo.example/api/v1/usage/events?client_agent=%20hindsight%20'), 0);
    assert.deepEqual(byTrimmedAgent.items.map((row) => row.id), [1]);

    const subSample = {
      window: { from: 1000, to: 10000 },
      items: [
        { id: 1, timestamp_ms: 4000, model: 'gpt-5', response_model: 'gpt-5-mini', model_substituted: true, provider: 'codex', failed: false, pricing_status: 'priced' },
        { id: 2, timestamp_ms: 5000, model: 'gpt-5', response_model: 'gpt-5-nano', model_substituted: true, provider: 'codex', failed: false, pricing_status: 'priced' },
        { id: 3, timestamp_ms: 6000, model: 'gpt-5', response_model: 'gpt-5', model_substituted: false, provider: 'codex', failed: false, pricing_status: 'priced' },
      ],
    };
    const bySub = filterUsageEvents(subSample, new URL('https://demo.example/api/v1/usage/events?served=substituted&response_model=gpt-5-mini'), { deltaMs: 0 });
    assert.deepEqual(bySub.items.map((row) => row.id), [1]);
    const byMatched = filterUsageEvents(subSample, new URL('https://demo.example/api/v1/usage/events?served=matched'), { deltaMs: 0 });
    assert.deepEqual(byMatched.items.map((row) => row.id), [3]);
    const openFrom = filterUsageEvents(subSample, new URL('https://demo.example/api/v1/usage/events?from=14500'), { deltaMs: 10000 });
    assert.deepEqual(openFrom.items.map((row) => row.id), [2, 3]);
  });

  it('aligns Trends drill-downs and event details with calendar whole-week replay offset when replay=calendar is set', async (t) => {
    const dayMs = 86_400_000;
    const weekMs = 7 * dayMs;
    const nowMs = REFERENCE_MS + 10 * dayMs + 3_600_000;
    t.mock.method(Date, 'now', () => nowMs);
    const { default: worker } = await import('./worker.mjs');
    const env = { ASSETS: { fetch: () => new Response('', { status: 200 }) } };
    const trendsResp = await worker.fetch(request('/api/v1/management/trends/usage?preset=7d'), env);
    const trendsData = await trendsResp.json();
    const drillUrl = `/api/v1/usage/events?from=${trendsData.window.from}&to=${trendsData.window.to}&replay=calendar`;
    const eventsResp = await worker.fetch(request(drillUrl), env);
    assert.equal(eventsResp.status, 200);
    const eventsData = await eventsResp.json();
    const capturedEvents = JSON.parse(DATASET.responses['usage-events'].body).items;
    const expectedCaptured = capturedEvents.filter((row) =>
      row.timestamp_ms + weekMs >= trendsData.window.from && row.timestamp_ms + weekMs <= trendsData.window.to);
    assert.ok(expectedCaptured.length > 0, 'captured events should overlap calendar 7d window');
    const pageLimit = eventsData.limit ?? 200;
    const expectedPage = expectedCaptured.slice(0, pageLimit);
    assert.deepEqual(
      eventsData.items.map((row) => row.id),
      expectedPage.map((row) => row.id),
    );
    assert.deepEqual(
      eventsData.items.map((row) => row.timestamp_ms),
      expectedPage.map((row) => row.timestamp_ms + weekMs),
    );

    // Without replay=calendar, the Worker applies the full 10d+1h offset instead of 7d, selecting different rows.
    const ordinaryEventsResp = await worker.fetch(
      request(`/api/v1/usage/events?from=${trendsData.window.from}&to=${trendsData.window.to}`),
      env,
    );
    const ordinaryEventsData = await ordinaryEventsResp.json();
    assert.notDeepEqual(
      ordinaryEventsData.items.map((row) => row.id),
      eventsData.items.map((row) => row.id),
    );

    const detailCalendarResp = await worker.fetch(request(`/api/v1/usage/events/${eventsData.items[0].id}?replay=calendar`), env);
    assert.equal(detailCalendarResp.status, 200);
    const detailCalendarData = await detailCalendarResp.json();
    assert.equal(detailCalendarData.event.timestamp_ms, eventsData.items[0].timestamp_ms);

    const detailOrdinaryResp = await worker.fetch(request(`/api/v1/usage/events/${eventsData.items[0].id}`), env);
    assert.equal(detailOrdinaryResp.status, 200);
    const detailOrdinaryData = await detailOrdinaryResp.json();
    assert.equal(detailOrdinaryData.event.timestamp_ms, expectedCaptured[0].timestamp_ms + (nowMs - REFERENCE_MS));
  });
});

describe('static asset and SPA shell cache policy', () => {
  it('never caches 404 asset responses as immutable and marks the HTML shell no-store', async () => {
    const { default: worker } = await import('./worker.mjs');
    const seen = [];
    const env = {
      ASSETS: {
        fetch: (req) => {
          const url = new URL(req.url);
          seen.push({
            path: url.pathname,
            ifNoneMatch: req.headers.get('if-none-match'),
            ifModifiedSince: req.headers.get('if-modified-since'),
          });
          if (url.pathname === '/') {
            return new Response('<html></html>', {
              status: 200,
              headers: {
                'Content-Type': 'text/html; charset=utf-8',
                'Cache-Control': 'public, max-age=0, must-revalidate',
              },
            });
          }
          if (url.pathname === '/assets/chunk.js') {
            return new Response('export default 1;', {
              status: 200,
              headers: {
                'Content-Type': 'text/javascript; charset=utf-8',
                'Cache-Control': 'public, max-age=31536000, immutable',
              },
            });
          }
          return new Response('Not Found', {
            status: 404,
            headers: { 'Cache-Control': 'public, max-age=31536000, immutable' },
          });
        },
      },
    };

    const html = await worker.fetch(new Request('https://demo.example/', {
      headers: { 'If-None-Match': '"old"', 'If-Modified-Since': 'Tue, 17 Nov 2026 00:00:00 GMT' },
    }), env);
    assert.equal(html.status, 200);
    assert.equal(html.headers.get('Cache-Control'), 'no-store');
    assert.deepEqual(seen[0], { path: '/', ifNoneMatch: null, ifModifiedSince: null });

    const okAsset = await worker.fetch(request('/assets/chunk.js'), env);
    assert.equal(okAsset.status, 200);
    assert.equal(okAsset.headers.get('Cache-Control'), 'public, max-age=31536000, immutable');

    const missingAsset = await worker.fetch(request('/assets/retired-chunk.js'), env);
    assert.equal(missingAsset.status, 404);
    assert.equal(missingAsset.headers.get('Cache-Control'), 'no-store');
  });
});

const AUDIT_TRAIL = {
  events: [
    { action: 'plugin.disable', result: 'failure', request_id: 'r3', target_type: 'plugin', target_id: 'logger' },
    { action: 'plugin.disable', result: 'attempt', request_id: 'r3', target_type: 'plugin', target_id: 'logger' },
    { action: 'provider.delete', result: 'attempt', request_id: 'r2', target_type: 'provider', target_id: 'gemini' },
    { action: 'api_key.reveal', result: 'success', request_id: 'r1', target_type: 'client_api_key', target_id: 'list' },
  ],
  next_cursor: '',
};

const readAudit = (query) => filterAuditEvents(structuredClone(AUDIT_TRAIL), new URL(`https://demo.test/api/v1/management/audit/events${query}`));
const auditActions = (page) => page.events.map((event) => `${event.action}:${event.result}`);

describe('the demonstration audit trail', () => {
  it('folds an attempt into its outcome, but keeps an unfinished one', () => {
    assert.deepEqual(auditActions(readAudit('')), ['plugin.disable:failure', 'provider.delete:attempt', 'api_key.reveal:success']);
    assert.equal(readAudit('?fold=0').events.length, 4);
  });

  it('honours category, outcome and search like the server', () => {
    assert.deepEqual(auditActions(readAudit('?category=api_key,provider')), ['provider.delete:attempt', 'api_key.reveal:success']);
    assert.deepEqual(auditActions(readAudit('?outcome=failed')), ['plugin.disable:failure']);
    assert.deepEqual(auditActions(readAudit('?q=GEMINI')), ['provider.delete:attempt']);
  });

  it('has no second page to give', () => {
    assert.deepEqual(readAudit('?before=1_1').events, []);
  });

  it('keeps only unfinished operations when asked', () => {
    assert.deepEqual(auditActions(readAudit('?outcome=unfinished')), ['provider.delete:attempt']);
  });

  it('moves the window onto the dataset calendar before applying it', () => {
    const dated = structuredClone(AUDIT_TRAIL);
    dated.events.forEach((event, index) => { event.occurred_at_ms = 1_000 * (4 - index); });
    const url = new URL('https://demo.test/api/v1/management/audit/events?since_ms=12500');
    assert.deepEqual(auditActions(filterAuditEvents(dated, url, { deltaMs: 10_000 })), ['plugin.disable:failure']);
  });

  it('summarizes the folded trail by prefix and outcome, ignoring category and outcome', () => {
    const dataset = { responses: { 'audit-events': { body: JSON.stringify(AUDIT_TRAIL) } } };
    const url = new URL('https://demo.test/api/v1/management/audit/summary?category=plugin&outcome=failed');
    assert.deepEqual(summarizeAuditEvents({ buckets: [] }, url, { dataset }).buckets, [
      { prefix: 'api_key', outcome: 'succeeded', count: 1 },
      { prefix: 'plugin', outcome: 'failed', count: 1 },
      { prefix: 'provider', outcome: 'unfinished', count: 1 },
    ]);
    const searched = new URL('https://demo.test/api/v1/management/audit/summary?q=gemini');
    assert.deepEqual(summarizeAuditEvents({ buckets: [] }, searched, { dataset }).buckets, [
      { prefix: 'provider', outcome: 'unfinished', count: 1 },
    ]);
  });
});

describe('the demonstration service log', () => {
  it('returns only what follows the last sequence seen', () => {
    const page = { records: [{ seq: 1 }, { seq: 2 }, { seq: 3 }], gap: false };
    const url = (query) => new URL(`https://demo.test/api/v1/management/service-logs${query}`);
    assert.equal(filterServiceLogs(page, url('')).records.length, 3);
    assert.deepEqual(filterServiceLogs(page, url('?after=2')).records, [{ seq: 3 }]);
    const limited = filterServiceLogs(page, url('?limit=1'));
    assert.deepEqual(limited.records, [{ seq: 3 }]);
    assert.equal(limited.gap, true);
  });
});

describe('the demonstration usage events filter', () => {
  it('filters failed requests by canonical stability failure category', () => {
    const page = {
      items: [
        { id: 1, failed: false, timestamp_ms: 1000 },
        { id: 2, failed: true, fail_status_code: 429, timestamp_ms: 2000 },
        { id: 3, failed: true, fail_status_code: 503, timestamp_ms: 3000 },
        { id: 4, failed: true, fail_status_code: 401, timestamp_ms: 4000 },
      ],
      limit: 50,
      has_more: false,
      next_cursor: '',
    };
    const run = (query) =>
      filterUsageEvents(structuredClone(page), new URL(`https://demo.test/api/v1/usage/events${query}`)).items.map((item) => item.id);
    assert.deepEqual(run('?failure=rate_limited_429'), [2]);
    assert.deepEqual(run('?failure=upstream_5xx'), [3]);
    assert.deepEqual(run('?failure=other_failures'), [4]);
  });
});

const LIVE_NOW = Date.parse('2026-10-17T12:00:00Z');
const liveFinished = (record) => record.timestamp_ms + record.latency_ms;

describe('the simulated live traffic', () => {
  it('is the same traffic for every reader of the same instant', () => {
    assert.deepEqual(routingAt(LIVE_NOW, undefined, DATASET), routingAt(LIVE_NOW, undefined, DATASET));
  });

  it('answers a minute that ends now and holds nothing still in flight', () => {
    const read = routingAt(LIVE_NOW, undefined, DATASET);
    assert.equal(read.as_of_ms, LIVE_NOW);
    assert.equal(read.window_ms, WINDOW_MS);
    assert.ok(read.records.length > 20, `a quiet minute: ${read.records.length} attempts`);
    for (const record of read.records) {
      assert.ok(liveFinished(record) <= LIVE_NOW && liveFinished(record) >= LIVE_NOW - WINDOW_MS, `${record.id} is outside the minute`);
    }
  });

  it('numbers attempts in the order they finish, so the console\'s cursor sees each once', () => {
    const records = attemptsBetween(LIVE_NOW - 10 * WINDOW_MS, LIVE_NOW, DATASET);
    const ids = records.map((record) => record.id);
    assert.equal(new Set(ids).size, ids.length, 'two attempts share an id');
    const byFinish = [...records].sort((left, right) => liveFinished(left) - liveFinished(right) || left.id - right.id);
    for (let index = 1; index < byFinish.length; index++) {
      assert.ok(byFinish[index].id > byFinish[index - 1].id, `${byFinish[index].id} finished later but sorts earlier`);
    }
  });

  it('returns after a cursor exactly what landed since the read that set it', () => {
    const first = routingAt(LIVE_NOW, undefined, DATASET);
    const later = routingAt(LIVE_NOW + 5_000, first.records[0].id, DATASET);
    const whole = routingAt(LIVE_NOW + 5_000, undefined, DATASET);
    const expected = whole.records.filter((record) => liveFinished(record) > LIVE_NOW).map((record) => record.id);
    assert.deepEqual(later.records.map((record) => record.id), expected);
    assert.ok(expected.length > 0, 'five seconds passed without a request');
  });

  it('rotates short routes beside a standing one, so the map stays small and every request succeeds', () => {
    const hour = attemptsBetween(LIVE_NOW - 3_600_000, LIVE_NOW, DATASET);
    assert.ok(hour.every((record) => !record.failed), 'a demonstration request failed');
    assert.deepEqual(
      [...new Set(hour.map((record) => record.model))].sort(),
      ['claude-opus-5.5', 'deepseek-v4.1-flash-1017', 'gemini-4-hydrogen', 'gpt-6-astra'],
    );
    assert.deepEqual(
      [...new Set(hour.map((record) => record.client_agent))].sort(),
      ['claude-code', 'codex-cli', 'opencode', 'python-httpx'],
    );
    const credentialsOf = (records, model) => new Set(records.filter((record) => record.model === model).map((record) => record.auth_index));
    const modelsOn = (records, authIndex) => new Set(records.filter((record) => record.auth_index === authIndex).map((record) => record.model));
    let isSpread = false;
    let isShared = false;
    let isJoined = false;
    let isLeft = false;
    let previous;
    const landings = [...new Set(hour.map(liveFinished))].sort((left, right) => left - right);
    for (const at of landings) {
      const { records } = routingAt(at, undefined, DATASET);
      const count = (key) => new Set(records.map((record) => record[key])).size;
      assert.ok(count('client_agent') <= 3 && count('model') <= 3 && count('auth_index') <= 4, `a crowded minute at ${at}`);
    }
    for (let at = LIVE_NOW - 3_600_000; at <= LIVE_NOW; at += 5_000) {
      const { records, cooldowns } = routingAt(at, undefined, DATASET);
      assert.deepEqual(cooldowns, []);
      isSpread ||= [...new Set(records.map((record) => record.model))].some((model) => model !== 'gpt-6-astra' && credentialsOf(records, model).size > 1);
      isShared ||= [...new Set(records.map((record) => record.auth_index))].some((authIndex) => modelsOn(records, authIndex).size > 1);
      const clients = new Set(records.map((record) => record.client_agent));
      if (previous) {
        isJoined ||= [...clients].some((client) => !previous.has(client));
        isLeft ||= [...previous].some((client) => !clients.has(client));
      }
      previous = clients;
    }
    assert.ok(isSpread, 'no model spread over two credentials');
    assert.ok(isShared, 'no credential served two models');
    assert.ok(isJoined && isLeft, 'no client joined and left');
  });

  it('keeps concurrency small', () => {
    const records = attemptsBetween(LIVE_NOW - 600_000, LIVE_NOW, DATASET);
    let peak = 0;
    for (let at = LIVE_NOW - 590_000; at < LIVE_NOW; at += 100) {
      peak = Math.max(peak, records.filter((record) => record.timestamp_ms <= at && liveFinished(record) > at).length);
    }
    assert.ok(peak >= 2 && peak <= 10, `peak concurrency ${peak}`);
  });

  it('signals every recorded attempt, merging a burst into one read', () => {
    const gapMs = 250;
    const signals = signalInstantsBetween(LIVE_NOW, LIVE_NOW + 600_000, DATASET, gapMs);
    const recorded = attemptsBetween(LIVE_NOW, LIVE_NOW + 600_000, DATASET).map(liveFinished).filter((at) => at > LIVE_NOW);
    for (let index = 1; index < signals.length; index++) {
      assert.ok(signals[index] - signals[index - 1] >= gapMs, `signals ${index - 1} and ${index} are closer than the gap`);
    }
    for (const at of recorded) {
      const covering = signals.find((signal) => signal >= at);
      assert.ok(covering !== undefined && covering - at <= gapMs, `the attempt at ${at} is never read`);
    }
    assert.ok(signals.length < new Set(recorded).size, 'no burst was merged');
  });
});
