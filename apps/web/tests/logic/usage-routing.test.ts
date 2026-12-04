/**
 * The live routing panel's model: how a rolling minute of request records, one
 * per attempt, becomes the client, model and credential columns and the links
 * between them, which recorded requests the map replays and along which links,
 * and how nodes and links enter and leave.
 *
 * The server's half (which records are inside the minute, what `after` returns,
 * which cooldowns are still running) is pinned in
 * `internal/api/usage_routing_test.go`; this pins what the panel draws from it.
 */
import assert from 'node:assert/strict';
import React from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { test } from 'vitest';

import { DashboardTilesPlaceholder } from '../../src/features/dashboard/components/DashboardSkeleton.tsx';
import { I18nProvider } from '../../src/shared/i18n/index.tsx';
import { DEFAULT_DASHBOARD_LAYOUT } from '../../src/shared/types/dashboardLayout.ts';
import { resolveTpsFlowReadout } from '../../src/shared/types/tokenDisplay.ts';

import {
  MAX_DRAWN_PER_STAGE,
  arrivedRoutes,
  buildRoutingTopology,
  edgeIdOf,
  finishedAt,
  groupRoutes,
  liveRecords,
  mergeRoutingRecords,
  newestRecordIdOf,
  pruneRoutingRecords,
  reconcilePresence,
  routesFinishedSince,
  routingPulse,
  type Presence,
  type RoutingNode,
  type RoutingTopology,
} from '../../src/shared/types/usageRouting.ts';
import { nextRoutingExpiryDelayMs } from '../../src/features/dashboard/components/routing/RoutingPanel.tsx';
import fs from 'node:fs';

import {
  COMPACT_MAP_WIDTH,
  computeRoutingLayout,
  laneBetween,
  routingMetrics,
} from '../../src/features/dashboard/components/routing/routingLayout.ts';
import type { UsageEvent } from '../../src/shared/types/usageEvents.ts';

const NOW = 1_000_000;
const MINUTE = 60_000;

function event(id: number, fields: Partial<UsageEvent> = {}): UsageEvent {
  return {
    id,
    timestamp_ms: NOW - 10_000 + id,
    provider: 'codex',
    model: 'gpt-5',
    failed: false,
    latency_ms: 100,
    auth_index: 'auth-1',
    ...fields,
  } as UsageEvent;
}

test('an attempt belongs to the minute it finished in, however long ago it started', () => {
  const long = event(1, { timestamp_ms: NOW - 3 * MINUTE, latency_ms: 2.5 * MINUTE });
  const old = event(2, { timestamp_ms: NOW - 2 * MINUTE, latency_ms: 1_000 });
  assert.equal(finishedAt(long), NOW - 0.5 * MINUTE);
  const records = new Map([[1, long], [2, old]]);
  assert.deepEqual(liveRecords(records, NOW, MINUTE).map((record) => record.id), [1]);
  assert.deepEqual([...pruneRoutingRecords(records, NOW, MINUTE).keys()], [1]);
});

test('the pulse sums the window: tokens, duration-weighted TPS and one pooled cache rate', () => {
  const tokens = (input: number, output: number, cacheRead: number) => ({
    input, output, reasoning: 0, cached: 0, cache_read: cacheRead, cache_creation: 0, total: input + output,
  });
  const records = [
    event(1, { tokens: tokens(1000, 200, 800), latency_ms: 2000, ttft_ms: 1000 }),
    event(2, { tokens: tokens(1000, 50, 0), latency_ms: 1000 }),
    event(3, { failed: true }),
  ];
  const pulse = routingPulse(records, 'include_ttft');
  assert.equal(pulse.tokens, 2250);
  assert.equal(pulse.tps, (250 * 1000) / 3000);
  assert.equal(pulse.cacheRate, 40);
  // Without a first-token time an attempt has no streaming rate, so it leaves the TPS altogether.
  assert.equal(routingPulse(records, 'exclude_ttft').tps, 200);
  assert.deepEqual(routingPulse([event(4)]), { tokens: 0, tps: null, cacheRate: null });

  assert.deepEqual(resolveTpsFlowReadout(pulse.tps), { number: 83.3, suffix: '', format: { minimumFractionDigits: 1, maximumFractionDigits: 1 } });
  assert.equal(resolveTpsFlowReadout(1234.5)?.number, 1235);
  assert.equal(resolveTpsFlowReadout(null), undefined);
});

test('a full read replaces the window; an incremental read adds to it', () => {
  const held = mergeRoutingRecords(undefined, [event(2), event(1)], false);
  assert.deepEqual([...held.keys()].sort(), [1, 2]);
  const added = mergeRoutingRecords(held, [event(3)], true);
  assert.deepEqual([...added.keys()].sort(), [1, 2, 3]);
  assert.equal(newestRecordIdOf(added), 3);
  const replaced = mergeRoutingRecords(added, [event(4)], false);
  assert.deepEqual([...replaced.keys()], [4]);
  assert.equal(newestRecordIdOf(new Map()), undefined);
});

test('attempts sharing a request id are one request, in the order CPA made them', () => {
  const routes = groupRoutes([
    event(3, { request_id: 'req-a', auth_index: 'auth-2' }),
    event(2, { request_id: 'req-a', failed: true, fail_status_code: 429 }),
    event(1),
  ]);
  assert.equal(routes.length, 2);
  const [rerouted, single] = routes;
  assert.deepEqual(rerouted.attempts.map((attempt) => attempt.targetId), ['auth:auth-1', 'auth:auth-2']);
  assert.equal(rerouted.isRerouted, true);
  assert.equal(rerouted.isFailed, false, 'a request CPA recovered by rerouting is not an error the caller saw');
  assert.equal(single.isRerouted, false);
});

const ids = (topology: RoutingTopology, stage: 'clients' | 'models' | 'targets') => topology[stage].map((node) => node.id);
const routingNodeOf = (topology: RoutingTopology, id: string): RoutingNode | undefined =>
  [...topology.clients, ...topology.models, ...topology.targets].find((node) => node.id === id);

test('the columns are the client that called, the model it named and the credential that answered', () => {
  const topology = buildRoutingTopology([
    event(4, { model: 'claude-sonnet-5', provider: 'claude', auth_index: 'auth-c', client_agent: 'claude-code' }),
    event(3, { model_alias: 'fast', model: 'gpt-5-mini', client_agent: 'codex-cli' }),
    event(2, { request_id: 'req-r', auth_index: '', provider: 'openai-compat', client_agent: 'codex-cli' }),
    event(1, { request_id: 'req-r', failed: true, client_agent: 'codex-cli' }),
  ], [], NOW);
  assert.deepEqual(ids(topology, 'clients').sort(), ['client:claude-code', 'client:codex-cli']);
  assert.deepEqual(ids(topology, 'models').sort(), ['model:claude-sonnet-5', 'model:fast', 'model:gpt-5']);
  assert.deepEqual(ids(topology, 'targets').sort(), ['auth:auth-1', 'auth:auth-c', 'provider:openai-compat']);
  assert.equal(topology.requests, 3, 'the rerouted request counts once on the left');
  assert.equal(topology.attempts, 4, 'and once per credential it reached on the right');
  const codex = routingNodeOf(topology, 'client:codex-cli');
  assert.equal(codex?.count, 2);
  assert.equal(codex?.failures, 0, 'a request CPA recovered by rerouting is not an error the caller saw');
  const edges = new Map(topology.edges.map((edge) => [edge.id, edge.count]));
  assert.equal(edges.get(edgeIdOf('client:codex-cli', 'model:gpt-5')), 1);
  assert.equal(edges.get(edgeIdOf('model:gpt-5', 'auth:auth-1')), 1);
  assert.equal(edges.get(edgeIdOf('model:gpt-5', 'provider:openai-compat')), 1);
});

test('a model alias with any characters in it keeps its links', () => {
  const topology = buildRoutingTopology([event(1, { model_alias: 'chat>preview', client_agent: 'codex-cli' })], [], NOW);
  assert.deepEqual(
    topology.edges.map((edge) => [edge.from, edge.to]).sort(),
    [['client:codex-cli', 'model:chat>preview'], ['model:chat>preview', 'auth:auth-1']],
  );
});

test('callers without a recognisable client are one unidentified client', () => {
  const topology = buildRoutingTopology([event(2, { client_agent: 'unknown' }), event(1)], [], NOW);
  assert.deepEqual(ids(topology, 'clients'), ['client:unknown']);
  assert.equal(topology.clients[0].count, 2);
});

test('columns are ordered so links do not cross, whatever the volume', () => {
  // a -> zeta -> auth-z and b -> alpha -> auth-a: name order alone would cross both pairs of links.
  const records = [
    event(1, { client_agent: 'a', model: 'zeta', auth_index: 'auth-z' }),
    event(2, { client_agent: 'b', model: 'alpha', auth_index: 'auth-a' }),
    event(3, { client_agent: 'b', model: 'alpha', auth_index: 'auth-a' }),
  ];
  const topology = buildRoutingTopology(records, [], NOW);
  assert.deepEqual(ids(topology, 'clients'), ['client:a', 'client:b']);
  assert.deepEqual(ids(topology, 'models'), ['model:zeta', 'model:alpha']);
  assert.deepEqual(ids(topology, 'targets'), ['auth:auth-z', 'auth:auth-a']);
  const busier = buildRoutingTopology([...records, ...[4, 5, 6].map((id) => event(id, { client_agent: 'a', model: 'zeta', auth_index: 'auth-z' }))], [], NOW);
  assert.deepEqual(ids(busier, 'models'), ids(topology, 'models'), 'traffic overtaking another node does not reorder the map');
});

test('volume decides only which nodes are drawn, and a resting credential always is', () => {
  const records: UsageEvent[] = [];
  let id = 0;
  for (let index = 0; index <= MAX_DRAWN_PER_STAGE; index++) {
    // model-0 is called once and higher-indexed models more often: the least called one is folded away.
    for (let call = 0; call <= index; call++) records.push(event(++id, { model: `model-${index}`, auth_index: `busy-${index}` }));
  }
  records.push(event(++id, { model: `model-${MAX_DRAWN_PER_STAGE}`, auth_index: 'resting', failed: true, fail_status_code: 429 }));
  const cooldown = { auth_index: 'resting', provider: 'codex', status_code: 429, quota_exceeded: false, until_at_ms: NOW + 5_000 };
  const topology = buildRoutingTopology(records, [cooldown], NOW);
  assert.equal(topology.models.length, MAX_DRAWN_PER_STAGE);
  assert.equal(topology.hidden.model, 1);
  assert.ok(!topology.models.some((node) => node.id === 'model:model-0'));
  const resting = routingNodeOf(topology, 'auth:resting');
  assert.equal(resting?.cooldown?.until_at_ms, NOW + 5_000);
  assert.ok(topology.edges.every((edge) => edge.from !== 'model:model-0'), 'a link to a folded node is not drawn');
  const later = buildRoutingTopology(records, [cooldown], NOW + 6_000);
  assert.equal(routingNodeOf(later, 'auth:resting')?.cooldown, undefined);
});

test('the plane keeps one height whatever the traffic, so the board under it never moves', () => {
  for (const width of [360, 760, 1400]) {
    const height = routingMetrics(width).planeHeight;
    const quiet = computeRoutingLayout({ width, columns: { client: ['client:a'], model: ['model:a'], target: ['auth:a'] }, links: [] });
    const busy = computeRoutingLayout({
      width,
      columns: { client: ['c1', 'c2', 'c3', 'c4'], model: ['m1', 'm2', 'm3', 'm4'], target: ['t1', 't2', 't3', 't4'] },
      links: [],
    });
    for (const point of [...quiet.values(), ...busy.values()]) {
      assert.ok(point.y >= 0 && point.y + routingMetrics(width).cardHeight <= height, `every card stands inside the ${height}px plane at ${width}px`);
    }
  }
  // The empty state holds the same place (RoutingPanel.module.css), so traffic stopping moves nothing.
  const css = fs.readFileSync(new URL('../../src/features/dashboard/components/routing/RoutingPanel.module.css', import.meta.url), 'utf8');
  const empty = css.match(/\.empty \{[^}]*min-height: (\d+)px/);
  const compact = css.match(new RegExp(`@container routingmap \\(width < ${COMPACT_MAP_WIDTH}px\\) \\{\\s*\\.empty \\{\\s*min-height: (\\d+)px`));
  assert.equal(Number(empty?.[1]), routingMetrics(COMPACT_MAP_WIDTH).planeHeight);
  assert.equal(Number(compact?.[1]), routingMetrics(COMPACT_MAP_WIDTH - 1).planeHeight);
});

test('the models hold the centre and every lane bends, with each side shaped by its own links', () => {
  const width = 1200;
  const metrics = routingMetrics(width);
  const range = (prefix: string, count: number) => Array.from({ length: count }, (_, index) => `${prefix}:${index}`);
  const shapes: Array<[number, number, number, Array<[number, number]>, Array<[number, number]>]> = [
    [1, 1, 1, [[0, 0]], [[0, 0]]],
    [2, 2, 2, [[0, 0], [1, 1]], [[0, 0], [0, 1], [1, 1]]],
    [2, 2, 3, [[0, 0], [1, 1]], [[0, 0], [0, 1], [1, 2]]],
    [2, 2, 4, [[0, 0], [1, 1]], [[0, 0], [0, 1], [1, 2], [1, 3]]],
    [1, 3, 4, [[0, 0], [0, 1], [0, 2]], [[0, 0], [1, 1], [2, 2], [2, 3]]],
    [4, 4, 4, [[0, 0], [1, 1], [2, 2], [3, 3]], [[0, 0], [1, 1], [2, 2], [3, 3]]],
  ];
  const centres: number[] = [];
  for (const [clients, models, targets, clientLinks, targetLinks] of shapes) {
    const columns = { client: range('client', clients), model: range('model', models), target: range('auth', targets) };
    const links = [
      ...clientLinks.map(([from, to]) => [`client:${from}`, `model:${to}`] as const),
      ...targetLinks.map(([from, to]) => [`model:${from}`, `auth:${to}`] as const),
    ];
    const layout = computeRoutingLayout({ width, columns, links });
    const label = `${clients}/${models}/${targets}`;
    const ys = (ids: string[]) => ids.map((id) => layout.get(id)!.y);
    const modelYs = ys(columns.model);
    centres.push((modelYs[0] + modelYs[modelYs.length - 1]) / 2);
    for (const [from, to] of links) {
      assert.ok(Math.abs(layout.get(from)!.y - layout.get(to)!.y) >= metrics.pitch / 3, `${label}: ${from} > ${to} bends`);
    }
    for (const column of [ys(columns.client), modelYs, ys(columns.target)]) {
      column.slice(1).forEach((y, index) => assert.ok(y - column[index] >= metrics.pitch - 1, `${label}: cards keep a full gap`));
    }
    assert.ok([...layout.values()].every((card) => card.y >= 0 && card.y + metrics.cardHeight <= metrics.planeHeight), `${label}: inside the plane`);
    if (clients === 2 && models === 2) {
      const clientOffsets = ys(columns.client).map((y, index) => y - modelYs[index]);
      const targetOffsets = ys(columns.target).slice(0, 2).map((y, index) => y - modelYs[index]);
      assert.notDeepEqual(clientOffsets, targetOffsets, `${label}: the two sides do not mirror each other`);
    }
  }
  assert.ok(centres.every((centre) => Math.abs(centre - centres[0]) < 1), 'the models stay centred whatever the traffic');
  const layout = computeRoutingLayout({ width, columns: { client: ['c'], model: ['m'], target: ['t'] }, links: [['c', 'm'], ['m', 't']] });
  assert.match(laneBetween(layout.get('c')!, layout.get('m')!, metrics), /^M [\d.]+ [\d.]+ C /, 'lanes are S-curves');
});

test('only requests past the newest one already seen replay, oldest first, and never on opening', () => {
  const routes = groupRoutes([event(5, { request_id: 'b' }), event(4, { request_id: 'b' }), event(3, { request_id: 'a' }), event(1)]);
  assert.deepEqual(arrivedRoutes(routes, undefined), []);
  assert.deepEqual(arrivedRoutes(routes, 3).map((route) => route.key), ['req:b']);
  assert.deepEqual(arrivedRoutes(routes, 0).map((route) => route.lastId), [1, 3, 5]);
});

test('a request that finished while the page was hidden does not replay on return', () => {
  // Finished at NOW - 10_000 + id + 100: the return at NOW - 9_850 falls between the two requests.
  const routes = groupRoutes([event(60, { request_id: 'after' }), event(40, { request_id: 'away' })]);
  const shownAt = NOW - 10_000 + 150;
  assert.deepEqual(routesFinishedSince(routes, shownAt).map((route) => route.key), ['req:after']);
  // A retry that ends after the return is a request the reader sees finish, so it plays.
  const retried = groupRoutes([event(70, { request_id: 'retry' }), event(30, { request_id: 'retry', failed: true })]);
  assert.deepEqual(routesFinishedSince(retried, shownAt).map((route) => route.key), ['req:retry']);
  assert.deepEqual(routesFinishedSince(routes, Infinity), [], 'nothing replays while the page is hidden');
});

test('a node or link that left the window exits from where it was, and one that returns is simply present', () => {
  const keyOf = (item: string) => item;
  const start: Presence<string>[] = ['a', 'b', 'c'].map((key) => ({ key, item: key, phase: 'present' }));
  const next = reconcilePresence(start, ['a', 'c', 'd'], keyOf);
  assert.deepEqual(next.map((entry) => `${entry.key}:${entry.phase}`), ['a:present', 'b:exiting', 'c:present', 'd:entering']);
  const back = reconcilePresence(next, ['a', 'b', 'c', 'd'], keyOf);
  assert.deepEqual(back.map((entry) => `${entry.key}:${entry.phase}`), ['a:present', 'b:present', 'c:present', 'd:present']);
});

test('routing expiry scheduler sleeps when idle and wakes right after the earliest record or cooldown expires', () => {
  assert.equal(nextRoutingExpiryDelayMs(undefined, NOW), null);
  assert.equal(
    nextRoutingExpiryDelayMs({ records: new Map(), cooldowns: [], windowMs: MINUTE, skewMs: 0 }, NOW),
    null,
  );

  // Record finished at (NOW - 50_000 + 500) -> expires at NOW + 10_500 -> delay is 10_525ms.
  const rec = event(1, { timestamp_ms: NOW - 50_000, latency_ms: 500 });
  const delayForRecord = nextRoutingExpiryDelayMs(
    { records: new Map([[1, rec]]), cooldowns: [], windowMs: MINUTE, skewMs: 0 },
    NOW,
  );
  assert.equal(delayForRecord, 10_525);

  // An earlier cooldown wins over a later record expiry.
  const cooldown = { auth_index: 'auth-1', provider: 'codex', status_code: 429, quota_exceeded: false, until_at_ms: NOW + 3_000 };
  const delayForCooldown = nextRoutingExpiryDelayMs(
    { records: new Map([[1, rec]]), cooldowns: [cooldown], windowMs: MINUTE, skewMs: 0 },
    NOW,
  );
  assert.equal(delayForCooldown, 3_025);
});

test('dashboard skeleton renders the routing topology placeholder without nested status regions', () => {
  const html = renderToStaticMarkup(
    React.createElement(
      I18nProvider,
      null,
      React.createElement(DashboardTilesPlaceholder, { layout: DEFAULT_DASHBOARD_LAYOUT }),
    ),
  );
  assert.match(html, /data-testid="routing-skeleton"/);
  assert.equal(html.match(/role="status"/g)?.length ?? 0, 1);
});
