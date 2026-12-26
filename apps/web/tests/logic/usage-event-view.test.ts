import assert from 'node:assert/strict';
import fs from 'node:fs';
import { eventClientId } from '../../src/shared/types/clientAgents';
import { makeT } from '../../src/shared/i18n';
import { USD_CURRENCY } from '../../src/shared/types/currencyDisplay';
import { requestCostReading } from '../../src/features/usage/components/requestCostReading';
import {
  readEventQuery,
  readFilterParams,
  rejectedEventParams,
  filterParamsToUrl,
  queryToFilterParams,
  eventWindow,
  eventWindowQuery,
  mergeFacetOptions,
  activeFilterCount,
  EVENT_FILTER_KEYS,
  hasExplicitEventQuery,
} from '../../src/shared/types/usageEventQuery.ts';
import { targetIdentity } from '../../src/features/dashboard/components/routing/routingIdentity.ts';
import { getIdentityDirectoryProjection } from '../../src/shared/hooks/useIdentityDirectory.ts';
import { EVENT_AUTO_REFRESH_MS } from '../../src/shared/types/usageEventCadence.ts';
import { pluginMultiPortalKeys, pluginOAuthProviderLogos, pluginOAuthProviderTitles } from '../../src/shared/types/pluginOAuthProviders.ts';
import {
  USAGE_EVENTS_VIEW_PREFERENCE,
  EVENT_GROUPING_VALUES,
  parseEventGrouping,
  parseUsageEventsView,
} from '../../src/shared/types/usageEventViewPreference.ts';
import {
  indexCredentialFiles,
  resolveCredential,
  resolveProviderInfo,
  createProviderNameResolver,
  createServingProviderResolver,
} from '../../src/shared/types/usageEventIdentity.ts';
import {
  requestGroupName,
  eventKeyLabel,
  eventResultLabelKey,
  usageFacetLabel,
  providerFacetLabel,
} from '../../src/shared/types/usageEventLabels.ts';
import {
  eventPageMetrics,
  formatEventDuration,
  eventCacheRate,
  successRateTone,
  SUCCESS_RATE_DEGRADED_PERCENT,
  SUCCESS_RATE_HEALTHY_PERCENT,
  hasMeasurableTTFT,
  isFastTierEvent,
  fastTierHintKey,
  requestTransport,
} from '../../src/shared/types/usageEventMetrics.ts';
import {
  observedUpstreamTarget,
  requestFailureCause,
  tokenComposition,
  upstreamTransportLabelKey,
} from '../../src/shared/types/requestDetailSummary.ts';
import {
  eventProviderIdentity,
  eventCredentialIdentity,
  formatEventSourceGroupTitle,
  providersWithMultipleAuthSources,
  UNKNOWN_EVENT_GROUP,
} from '../../src/shared/types/usageEventGrouping.ts';
import {
  EMPTY_FILTER_DRAFT,
  draftFromView,
  draftToView,
  isDraftDirty,
  validateFilterDraft,
} from '../../src/shared/types/usageEventFilters.ts';
import {
  REQUEST_COLUMNS,
  REQUEST_COLUMN_IDS,
  REQUEST_GRID_GAP,
  REQUEST_PAD_INLINE,
  REQUEST_STACK_WIDTH,
  foldRequestColumns,
  USAGE_EVENTS_COLUMNS_PREFERENCE,
  parseUsageEventsColumns,
  parseUsageEventsColumnPreference,
  parseUsageEventsColumnsDoc,
  serializeUsageEventsColumns,
  canHideRequestColumn,
  setRequestColumnHidden,
  moveRequestColumn,
  stepRequestColumn,
  requestColumnGrip,
  requestSpareRoom,
  requestResizeBounds,
  resolveResizeEdges,
  resolveSeamColumns,
  withSpareRoom,
  SHEET_GRID_CHROME,
  buildGridTemplateColumns,
  LIST_GRID_CHROME,
  computeGridMinWidth,
} from '../../src/features/usage/components/requestColumns.ts';
import {
  usageEventParams,
  isUsageFacetsResponse,
  USAGE_FACET_KEYS,
  USAGE_RANGE_MAX,
  compareCostBounds,
  formatUsageRangeBound,
  parseUsageRangeBound,
  type UsageEvent,
} from '../../src/shared/types/usageEvents.ts';
import { cacheScaleMix, formatCacheRate, MAX_CACHE_RATE } from '../../src/shared/theme/cacheScale.ts';
import { DURATION_SCALE_MAX_MS, durationScaleMix, durationScalePosition } from '../../src/shared/theme/durationScale.ts';
import { twoStopMix } from '../../src/shared/theme/twoStopMix.ts';
import { test } from 'vitest';

test('a plugin meter is the main reading and the model estimate stays separate', () => {
  const t = makeT('zh');
  const meter = { plugin_id: 'test-plugin', name: 'test-plugin:credits', unit: 'credits' };
  const priced = { cost_usd: 2 };
  const estimate = { rows: [{ label: '模型定价估算', value: '$2.00', isFigure: true }], notes: undefined };
  for (const [value, formatted, digits] of [[0.01, '0.01 积分', '0.01'], [0, '0 积分', '0'], [0.00001, '0.00001 积分', '0.00001']] as const) {
    assert.deepEqual(requestCostReading({ ...priced, plugin_usage: { ...meter, value } }, USD_CURRENCY, 'zh', t), {
      kind: 'metered', value: formatted, amount: digits, unit: '积分', estimate,
    });
  }
  // A meter that reported nothing leaves the request to the price-book estimate.
  assert.deepEqual(
    requestCostReading({ ...priced, plugin_usage: { ...meter, value: null } }, USD_CURRENCY, 'zh', t),
    { kind: 'estimated', value: '$2.00' },
  );
  assert.deepEqual(
    requestCostReading({ plugin_usage: { ...meter, value: undefined } }, USD_CURRENCY, 'zh', t),
    { kind: 'unpriced', reason: t('events.cost_unpriced') },
  );
  const unpriced = requestCostReading({ plugin_usage: { ...meter, value: 1 } }, USD_CURRENCY, 'zh', t);
  assert.equal(unpriced.kind, 'metered');
  if (unpriced.kind === 'metered') {
    assert.equal(unpriced.value, '1 积分');
    assert.equal(unpriced.amount, '1');
    assert.equal(unpriced.unit, '积分');
    assert.equal(unpriced.estimate.rows?.[0]?.value, t('events.cost_unpriced_short'));
    assert.deepEqual(unpriced.estimate.notes, [t('events.cost_unpriced')]);
  }
  assert.deepEqual(requestCostReading(priced, USD_CURRENCY, 'zh', t), { kind: 'estimated', value: '$2.00' });
  assert.deepEqual(requestCostReading({}, USD_CURRENCY, 'zh', t), { kind: 'unpriced', reason: t('events.cost_unpriced') });
});

test('request provider artwork follows the credential issuing portal', () => {
  const globalLogo = 'https://cdn.example.test/qoder.svg';
  const cnLogo = 'data:image/svg+xml,%3Csvg%20id%3D%22qoder-cn%22/%3E';
  const plugins = [{
    id: 'omc-qoder-oauth', configured: true, registered: true, supports_oauth: true, enabled: false, effective_enabled: false, config_fields: [],
    oauth_providers: ['qoder', 'qoder-cn'], logo: globalLogo,
    oauth_provider_entries: [{ identifier: 'qoder-cn', name: 'Qoder CN', logo: cnLogo }],
  }];
  const pluginLogos = pluginOAuthProviderLogos(plugins);
  const multiPortalKeys = pluginMultiPortalKeys(plugins);
  const files = [
    { name: 'global.json', auth_index: 'global', provider: 'qoder', type: 'qoder', oauth_provider: 'qoder' },
    { name: 'cn.json', auth_index: 'cn', provider: 'qoder', type: 'qoder', oauth_provider: ' Qoder-CN ' },
    { name: 'legacy.json', auth_index: 'legacy', provider: 'qoder', type: 'qoder' },
  ];
  const credentials = indexCredentialFiles(files);
  const event = { provider: 'qoder', auth_type: 'oauth', auth_index: 'cn' } as UsageEvent;
  const resolve = (record: UsageEvent, index = credentials, portals = multiPortalKeys) =>
    resolveProviderInfo(record, index, {}, [], pluginLogos, false, undefined, portals);

  assert.equal(resolve(event).logo, cnLogo);
  assert.equal(resolve({ ...event, auth_index: 'global' }).logo, globalLogo);
  assert.equal(resolve({ ...event, auth_index: 'legacy' }).logo, globalLogo);
  assert.equal(resolve(event, credentials, new Set()).logo, globalLogo);
  assert.equal(resolve(event, indexCredentialFiles([{ ...files[1], oauth_provider: 'undeclared' }])).logo, globalLogo);
  assert.equal(resolve({ ...event, auth_type: undefined }).logo, cnLogo,
    'credential facets retain the portal without an event auth type or account address');
  assert.equal(resolve({ ...event, provider: 'unrelated' }).logo, undefined,
    'a reused index cannot borrow another provider’s portal');
  assert.equal(resolve(event, indexCredentialFiles([files[1], { ...files[0], auth_index: 'cn' }])).logo, globalLogo,
    'an ambiguous credential index cannot choose either portal');
});

test('request and live routing names follow the declared issuing portal, with family fallback', () => {
  const plugins = [{
    id: 'buddy', configured: true, registered: true, supports_oauth: true, enabled: false, effective_enabled: false, config_fields: [], metadata: { name: 'Buddy' },
    oauth_providers: ['workbuddy', 'workbuddy-ai'],
    oauth_provider_entries: [
      { identifier: 'workbuddy', name: 'Workbuddy' },
      { identifier: 'workbuddy-ai', name: 'Workbuddy AI', logo: 'https://cdn.example.test/workbuddy-ai.svg' },
    ],
  }];
  const files = [
    { name: 'ai.json', auth_index: 'ai', provider: 'workbuddy', type: 'workbuddy', oauth_provider: ' Workbuddy-AI ' },
    { name: 'legacy.json', auth_index: 'legacy', provider: 'workbuddy', type: 'workbuddy' },
    { name: 'unknown.json', auth_index: 'unknown', provider: 'workbuddy', type: 'workbuddy', oauth_provider: 'undeclared' },
  ];
  const credentials = indexCredentialFiles(files);
  const pluginTitles = pluginOAuthProviderTitles(plugins);
  const pluginLogos = pluginOAuthProviderLogos(plugins);
  const multiPortalKeys = pluginMultiPortalKeys(plugins);
  const event = { provider: 'workbuddy', auth_type: 'oauth', auth_index: 'ai' } as UsageEvent;
  const resolve = (record: UsageEvent, portals = multiPortalKeys) =>
    resolveProviderInfo(record, credentials, {}, [], pluginLogos, false, pluginTitles, portals);

  assert.equal(resolve(event).title, 'Workbuddy AI');
  assert.equal(resolve(event).logo, 'https://cdn.example.test/workbuddy-ai.svg');
  assert.equal(resolve({ ...event, auth_type: undefined }).title, 'Workbuddy AI');
  assert.equal(targetIdentity(event, { credentials, providerIcons: {}, pluginLogos, pluginTitles, multiPortalKeys }).title, 'Workbuddy AI');
  assert.equal(resolve({ ...event, auth_index: 'legacy' }).title, 'Workbuddy');
  assert.equal(resolve({ ...event, auth_index: 'unknown' }).title, 'Workbuddy');
  assert.equal(resolve(event, new Set()).title, 'Workbuddy');
  assert.equal(resolveProviderInfo(event, credentials, {}, [], pluginLogos, false, undefined, multiPortalKeys).title, 'Codebuddy',
    'a portal without published naming metadata keeps the credential-family fallback');
});

test('usage event view', () => {
  const read = (input: string) => readEventQuery(new URLSearchParams(input));
  assert.deepEqual(read(''), { preset: '1h', result: 'all', limit: 100 });
  for (const input of ['limit=NaN', 'limit=-1', 'limit=0', 'limit=1.5']) assert.equal(read(input).limit, 100);
  assert.equal(read('limit=99999').limit, 500);
  assert.equal(read('preset=__proto__&result=oops').preset, '1h');
  assert.equal(read('preset=constructor').preset, '1h');
  assert.equal(read('result=failed').result, 'failed');
  assert.equal(read('cost=priced').cost, 'priced');
  assert.equal(read('cost=nonsense').cost, undefined);
  assert.equal(read('from=oops&to=10').from, undefined);
  assert.equal(read('from=20&to=10').from, undefined);
  assert.equal(read('from=-1&to=10').from, undefined);
  assert.deepEqual(eventWindow(read('from=100&to=200'), 999), { from: 100, to: 200 });
  assert.deepEqual(eventWindow(read('preset=15m'), 1_000_000), { from: 100_000, to: 1_000_000 });

  // Reads send the window as chosen and leave "now" to the server. Records carry the
  // server's clock, so an end resolved on a browser clock that runs behind hid every
  // record newer than it - a request that had just completed stayed off the list
  // through any number of refreshes. Only a bound the reader picked may travel.
  assert.deepEqual(eventWindowQuery(read('preset=15m')), { preset: '15m' });
  assert.deepEqual(eventWindowQuery(read('from=100')), { from: 100 });
  assert.deepEqual(eventWindowQuery(read('from=100&to=200')), { from: 100, to: 200 });
  for (const [input, expected] of [
    ['preset=1h', 'preset=1h'],
    ['from=100', 'from=100'],
    ['from=100&to=200', 'from=100&to=200'],
  ] as const) {
    const chosen = read(input);
    const sent = new URLSearchParams(usageEventParams({ ...chosen, ...eventWindowQuery(chosen) }));
    const windowParams = ['preset', 'from', 'to']
      .filter((key) => sent.has(key))
      .map((key) => `${key}=${sent.get(key)}`)
      .join('&');
    assert.equal(windowParams, expected, `the ${input} window reaches the server unresolved`);
  }

  // A drill-down link still writes one value per dimension, and it must still be
  // read back as the filter the dashboard meant.
  const drilldown = read(
    'from=100&to=200&auth_index=auth-1&source=team.json&api_key=caller-1&executor=codex&auth_type=oauth&model_alias=fast&model=gpt&provider=openai&request_id=req-1',
  );
  assert.deepEqual(drilldown.filters?.auth_index, ['auth-1']);
  assert.deepEqual(drilldown.filters?.source, ['team.json']);
  assert.equal(drilldown.text?.request_id, 'req-1');

  // The auto-refresh cadence is a constant, not a setting: the console offers two
  // answers (keep this current / stop moving), not five intervals to weigh.
  assert.equal(EVENT_AUTO_REFRESH_MS, 10_000);

  // Multi-select round trip. Repeated parameters are the wire format because a
  // comma is a legal character in a model name, a source label and a caller mask;
  // splitting on it would corrupt the values being filtered on.
  const multi = read('model=vendor%2Cinc%2Fgpt-5&model=o3&provider=openai');
  assert.deepEqual(multi.filters?.model, ['vendor,inc/gpt-5', 'o3']);
  assert.deepEqual(multi.filters?.provider, ['openai']);
  const multiParams = usageEventParams(multi);
  assert.deepEqual(new URLSearchParams(multiParams).getAll('model'), ['vendor,inc/gpt-5', 'o3']);
  // A repeated value is collapsed, so a hand-edited URL cannot inflate the query.
  assert.deepEqual(read('model=o3&model=o3').filters?.model, ['o3']);
  // A blank value narrows nothing and must not become an empty-string filter.
  assert.equal(read('model=&provider=').filters, undefined);

  // Every filter dimension the panel owns must survive a URL round trip, or a
  // reload would silently drop part of the operator's filter.
  const everyFilter = [
    'model=gpt-5&response_model=gpt-5-mini&provider=openai&auth_index=auth-a&source=src&api_key=key&executor=codex',
    'auth_type=oauth&reasoning=high&service_tier=flex&resolved_service_tier=priority&model_alias=fast',
    'q=codex&ua=codex-cli&endpoint=%2Fv1%2Fresponses&request_id=req-1',
    'latency_min=100&latency_max=60000&tokens_min=0&tokens_max=500000',
    'cost_min=0.000001&cost_max=12.5&cost=unpriced&served=substituted&transport=websocket',
  ].join('&');
  const everyQuery = read(everyFilter);
  assert.deepEqual(everyQuery.filters?.response_model, ['gpt-5-mini']);
  assert.deepEqual(everyQuery.filters?.resolved_service_tier, ['priority']);
  const everyParams = new URLSearchParams(usageEventParams(everyQuery));
  assert.deepEqual(everyParams.getAll('response_model'), ['gpt-5-mini']);
  assert.deepEqual(everyParams.getAll('resolved_service_tier'), ['priority']);
  const everyAgain = read(everyParams.toString());
  assert.deepEqual(everyAgain, everyQuery);
  assert.equal(everyAgain.ranges?.tokens?.min, 0, 'a bound of zero is a bound, not an absent one');
  assert.equal(everyAgain.ranges?.cost?.min, '0.000001', 'a cost bound keeps its decimal text');
  assert.equal(everyAgain.cost, 'unpriced');
  assert.equal(everyAgain.served, 'substituted');
  assert.equal(everyAgain.transport, 'websocket');
  // An unknown served state is dropped from the query and reported, never sent on
  // as a filter the server would refuse.
  assert.equal(read('served=maybe').served, undefined);
  assert.deepEqual(rejectedEventParams(new URLSearchParams('served=maybe')), ['served']);
  assert.deepEqual(rejectedEventParams(new URLSearchParams('served=matched')), []);
  assert.equal(read('transport=grpc').transport, undefined);
  // A padded value is applied, as rejectedEventParams accepts it, never silently dropped.
  assert.equal(read('transport=%20websocket%20').transport, 'websocket');
  assert.deepEqual(rejectedEventParams(new URLSearchParams('transport=%20websocket%20')), []);
  assert.deepEqual(rejectedEventParams(new URLSearchParams('transport=grpc')), ['transport']);

  // A reversed range cannot match any record, so it is dropped instead of being
  // forwarded as a filter that renders a guaranteed-empty list.
  assert.equal(read('latency_min=500&latency_max=100').ranges, undefined);
  assert.equal(read('latency_min=abc').ranges, undefined);
  assert.equal(read('latency_min=-1').ranges, undefined);
  // A bound above the field's typing ceiling must survive: the ceiling is a hint at
  // the control, and applying it here would silently drop the constraint, which
  // returns everything the operator was trying to exclude.
  assert.deepEqual(read('tokens_min=999999999999').ranges, { tokens: { min: 999999999999 } });
  assert.deepEqual(read('latency_min=1000000000').ranges, { latency: { min: 1000000000 } });
  // One-sided bounds are legitimate and must survive on their own.
  assert.deepEqual(read('latency_min=1000').ranges, { latency: { min: 1000 } });
  assert.deepEqual(read('cost_max=2').ranges, { cost: { max: '2' } });

  // The formatter passes values through; it never rounds. Rounding here would turn
  // a rejected fractional input into a slightly different filter.
  assert.equal(formatUsageRangeBound('0.000001'), '0.000001');
  assert.equal(formatUsageRangeBound('12.5'), '12.5');
  assert.equal(formatUsageRangeBound('0'), '0');
  assert.equal(formatUsageRangeBound('0.000000001'), '0.000000001');
  assert.equal(formatUsageRangeBound(1500), '1500');
  assert.equal(formatUsageRangeBound(' 7 '), '7');
  // Nine fractional digits is the stored precision, so anything up to it is kept
  // exactly; the tenth is refused rather than rounded to zero, because rounding
  // would answer a real constraint with "no cost at all".
  assert.equal(parseUsageRangeBound('cost', '0.0000001'), '0.0000001');
  assert.equal(parseUsageRangeBound('cost', '0.000000001'), '0.000000001');
  assert.equal(parseUsageRangeBound('cost', '0.0000000001'), undefined);
  assert.equal(parseUsageRangeBound('cost', '0.000001'), '0.000001');
  assert.equal(parseUsageRangeBound('cost', '1.123456789'), '1.123456789');
  assert.equal(parseUsageRangeBound('cost', '  '), undefined);
  assert.equal(parseUsageRangeBound('cost', null), undefined);
  assert.equal(parseUsageRangeBound('cost', ''), undefined);
  // A bare separator carries no digits and is not an amount.
  assert.equal(parseUsageRangeBound('cost', '.'), undefined);
  assert.equal(parseUsageRangeBound('cost', 'abc'), undefined);
  assert.equal(parseUsageRangeBound('cost', '-1'), undefined);
  assert.equal(parseUsageRangeBound('cost', '1e-7'), undefined);
  assert.equal(parseUsageRangeBound('cost', '1.2.3'), undefined);
  // The magnitude limit is the cost column's own: int64 nanos. A larger amount
  // cannot be stored or compared, so it is refused rather than silently broadened.
  assert.equal(parseUsageRangeBound('cost', '9223372036.854775807'), '9223372036.854775807');
  assert.equal(parseUsageRangeBound('cost', '9223372036.854775808'), undefined);
  assert.equal(parseUsageRangeBound('cost', '9999999999999'), undefined);
  // Leading zeros are stripped before the magnitude is judged, so a padded amount
  // that is genuinely in range is not refused.
  assert.equal(parseUsageRangeBound('cost', '0000000000009'), '0000000000009');
  assert.equal(compareCostBounds('0000000000009', '9'), 0);
  // Integers only for the two token-shaped fields, so nothing is silently rounded.
  assert.equal(parseUsageRangeBound('latency', '1500.7'), undefined);
  assert.equal(parseUsageRangeBound('latency', '1500'), 1500);
  assert.equal(parseUsageRangeBound('latency', '-5'), undefined);
  assert.equal(parseUsageRangeBound('latency', '1e3'), undefined);
  // Beyond the field's typing ceiling the value is still accepted: the parser's job
  // is to refuse what the wire cannot carry, not to re-apply a UI hint and drop a
  // constraint the server supports.
  assert.equal(parseUsageRangeBound('latency', String(USAGE_RANGE_MAX.latency + 1)), USAGE_RANGE_MAX.latency + 1);
  assert.equal(parseUsageRangeBound('latency', String(USAGE_RANGE_MAX.latency)), USAGE_RANGE_MAX.latency);
  assert.equal(parseUsageRangeBound('tokens', '0'), 0, 'zero is a bound');
  // Past the exact-integer range a JS number would change the value as it travelled.
  assert.equal(parseUsageRangeBound('tokens', '9007199254740993'), undefined);

  // The serialized wire value keeps its decimal text all the way out. Converting a
  // bound to a double anywhere on that path turns 0.000000001 into "1e-9", which the
  // server's decimal parser rejects - so this asserts the exact parameter the Go
  // endpoint will receive.
  const nanoParams = usageEventParams({
    preset: '1h',
    result: 'all',
    limit: 100,
    ranges: { cost: { min: '0.000000001', max: '12.000000001' } },
  });
  assert.ok(nanoParams.includes('cost_min=0.000000001'), nanoParams);
  assert.ok(nanoParams.includes('cost_max=12.000000001'), nanoParams);
  assert.ok(!nanoParams.includes('e-'), `no exponential notation on the wire: ${nanoParams}`);
  assert.ok(!nanoParams.includes('%2E'), `no encoded notation on the wire: ${nanoParams}`);
  // And it survives a full URL round trip through the reader.
  assert.deepEqual(read(nanoParams).ranges, { cost: { min: '0.000000001', max: '12.000000001' } });

  // Cost ordering is on scaled digits, so bounds that differ only in the ninth
  // decimal are ordered correctly instead of collapsing to the same double.
  assert.ok(compareCostBounds('0.000000001', '0.000000002') < 0);
  assert.ok(compareCostBounds('0.000000002', '0.000000001') > 0);
  assert.equal(compareCostBounds('1.5', '1.500000000'), 0);
  assert.ok(compareCostBounds('2', '10') < 0, 'a longer whole part is larger, not lexicographically later');
  assert.ok(compareCostBounds('0.09', '0.1') < 0);
  assert.equal(read('cost_min=0.1&cost_max=0.09').ranges, undefined, 'a reversed cost pair is dropped');
  assert.deepEqual(read('cost_min=0.000000001&cost_max=0.000000002').ranges, {
    cost: { min: '0.000000001', max: '0.000000002' },
  });

  // An open-ended custom range is expressed by `from` without `to`; it must
  // reach the server that way rather than falling back to a relative preset and
  // silently widening the query.
  const openEndedParams = new URLSearchParams(usageEventParams({ from: 100, result: 'all', limit: 100 }));
  assert.equal(openEndedParams.get('from'), '100');
  assert.equal(openEndedParams.has('to'), false);
  assert.equal(openEndedParams.has('preset'), false);

  // queryToFilterParams / filterParamsToUrl are inverses, and they are what the
  // chips and the saved view are both built from.
  const flattened = queryToFilterParams(everyQuery);
  const rebuilt = read(filterParamsToUrl(flattened).toString());
  assert.deepEqual(rebuilt, everyQuery);
  assert.deepEqual(readFilterParams(new URLSearchParams(everyFilter)), flattened);
  assert.deepEqual(readFilterParams(new URLSearchParams('')), {});
  // A dimension counts once however many values it holds: "2 models" is one
  // decision, so the badge must not report two.
  assert.equal(activeFilterCount({}), 0);
  assert.equal(activeFilterCount({ model: ['a', 'b'], provider: ['x'] }), 2);
  assert.equal(activeFilterCount({ model: [] }), 0);
  // Every key the console can emit has to be recognised as a filter key, or reset
  // would leave it behind.
  for (const key of Object.keys(flattened)) {
    assert.ok((EVENT_FILTER_KEYS as readonly string[]).includes(key), `${key} is not a filter key`);
  }

  // A selected value that the current window no longer reports must still be
  // offered, or the control renders blank while the filter is still applied.
  const merged = mergeFacetOptions(
    [{ value: 'gpt-5', requests: 3 }],
    ['gpt-5', 'gone-from-window'],
    usageFacetLabel,
  );
  assert.deepEqual(merged.map((option) => option.value), ['gpt-5', 'gone-from-window']);
  assert.equal(merged[0].label, 'gpt-5 (3)');
  assert.equal(merged[1].label, 'gone-from-window');
  assert.deepEqual(mergeFacetOptions(undefined, [], usageFacetLabel), []);

  const event = {
    id: 1,
    failed: false,
    latency_ms: 1250,
    tokens: { total: 200 },
    resource_name: 'resource.json',
    source: 'original.json',
    auth_index: 'auth-1',
  } as UsageEvent;
  assert.deepEqual(eventPageMetrics([]), { count: 0, failed: 0, tokens: 0, latency: null });
  assert.deepEqual(eventPageMetrics([event, { ...event, failed: true, latency_ms: 750 }]), {
    count: 2,
    failed: 1,
    tokens: 400,
    latency: 1000,
  });
  assert.equal(formatEventDuration(null), '—');
  assert.equal(formatEventDuration(0), '0 ms');
  assert.equal(formatEventDuration(1250), '1.25 s');


  const files = indexCredentialFiles([{ name: 'current.json', auth_index: 'auth-1', provider: 'openai' }]);
  const unbound = { ...event, resource_name: null, source: 'hmac:source-identifier', provider: 'openai' };
  assert.deepEqual(resolveCredential(event, files), { name: 'resource.json', kind: 'resource' });
  assert.deepEqual(resolveCredential(unbound, files), { name: 'current.json', kind: 'current_file' });
  // A file named after its account prints that account masked, while the stored name
  // stays the grouping identity: two accounts can render the same mask.
  const namedAfterAccount = indexCredentialFiles([
    { name: 'codex-owner@example.com.json', auth_index: 'auth-1', provider: 'openai', type: 'oauth', email: 'owner@example.com' },
  ]);
  assert.deepEqual(resolveCredential(unbound, namedAfterAccount), {
    name: 'codex-owner@example.com.json',
    displayName: 'ow•••r@example.com',
    kind: 'current_file',
  });
  // A discovered resource is named after the auth file, so the resource branch carries the
  // same masked display form while its raw name stays the grouping key.
  const namedResource = { ...unbound, resource_name: 'codex-owner@example.com.json' } as UsageEvent;
  assert.deepEqual(resolveCredential(namedResource, namedAfterAccount), {
    name: 'codex-owner@example.com.json',
    displayName: 'ow•••r@example.com',
    kind: 'resource',
  });
  // A Vertex service account reports both an address and a project id, and its file is
  // named after the project: masking only the first reported identity would leave it whole.
  const vertexFiles = indexCredentialFiles([
    {
      name: 'vertex-acme-prod.json',
      auth_index: 'auth-vertex',
      provider: 'vertex',
      type: 'vertex',
      email: 'runner@acme-prod.iam.gserviceaccount.com',
      project_id: 'acme-prod',
    },
  ]);
  const vertexEvent = { ...unbound, auth_index: 'auth-vertex', provider: 'vertex' } as UsageEvent;
  assert.deepEqual(resolveCredential(vertexEvent, vertexFiles), {
    name: 'vertex-acme-prod.json',
    displayName: 'ru•••r@acme-prod.iam.gserviceaccount.com',
    kind: 'current_file',
  });
  const workbuddyFiles = indexCredentialFiles([
    {
      name: 'workbuddy-wb42.json',
      auth_index: 'auth-wb',
      provider: 'workbuddy',
      type: 'codebuddy',
      oauth_provider: 'workbuddy',
      email: 'wb42',
    },
    {
      name: 'workbuddy-mail.json',
      auth_index: 'auth-wb-mail',
      provider: 'workbuddy',
      type: 'workbuddy',
      email: 'alice@example.com',
    },
  ]);
  assert.deepEqual(
    resolveCredential({ ...unbound, auth_index: 'auth-wb', provider: 'workbuddy' } as UsageEvent, workbuddyFiles),
    { name: 'workbuddy-wb42.json', displayName: 'wb42', kind: 'current_file' },
  );
  assert.deepEqual(
    resolveCredential({ ...unbound, auth_index: 'auth-wb-mail', provider: 'workbuddy' } as UsageEvent, workbuddyFiles),
    { name: 'workbuddy-mail.json', displayName: 'al•••e@example.com', kind: 'current_file' },
  );
  assert.deepEqual(resolveCredential({ ...unbound, provider: 'claude' }, files), {
    name: 'auth-1',
    kind: 'index',
  });
  const customNamed = indexCredentialFiles([
    { name: 'current.json', auth_index: 'auth-1', provider: 'openai', display_name: 'Team seat' },
  ]);
  assert.deepEqual(resolveCredential(unbound, customNamed), {
    name: 'current.json', displayName: 'Team seat', kind: 'current_file',
  });
  assert.deepEqual(resolveCredential({ ...unbound, provider: 'claude' }, customNamed), {
    name: 'auth-1', kind: 'index',
  });
  const ambiguous = indexCredentialFiles([
    { name: 'a.json', auth_index: 'auth-1' },
    { name: 'b.json', auth_index: 'auth-1' },
  ]);
  assert.equal(resolveCredential(unbound, ambiguous).kind, 'index');
  assert.deepEqual(resolveCredential({ ...unbound, auth_index: '' }, files), {
    name: 'hmac:source-identifier',
    kind: 'source',
  });
  assert.equal(resolveCredential({ ...unbound, auth_index: '', source: '' }, files).kind, 'unknown');
  assert.equal(
    requestGroupName({
      ...event,
      api_group_label: 'api_key',
      api_group_key: 'hmac:12345678901234567890',
      api_key_mask: 'sk-12345••••••••7890',
    }),
    'sk-12345••••••••7890',
  );
  // The stored group key is a fingerprint, which is not a readable key: a record
  // ingested before the mask column existed resolves to nothing.
  assert.equal(
    requestGroupName({ ...event, api_group_label: 'api_key', api_group_key: 'hmac:12345678901234567890' }),
    undefined,
  );
  assert.equal(requestGroupName({ ...event, api_group_label: 'provider', api_group_key: 'openai' }), 'openai');
  assert.equal(requestGroupName({ ...event, api_group_key: 'unknown' }), undefined);

  // List-row labels: result capsule and Key column
  assert.equal(eventResultLabelKey({ failed: false }), 'events.filter_success');
  assert.equal(eventResultLabelKey({ failed: true }), 'events.filter_failed');
  // Key shows the stored display mask; the raw key is never available to show.
  assert.equal(
    eventKeyLabel({
      ...event,
      api_group_label: 'api_key',
      api_group_key: 'hmac:12345678901234567890',
      api_key_mask: 'sk-12345••••••••7890',
    }),
    'sk-12345••••••••7890',
  );
  // A short key is masked completely rather than shown with readable edges, so
  // the column never exposes most of a small secret.
  assert.equal(eventKeyLabel({ ...event, api_group_label: 'api_key', api_key_mask: '••••••••' }), '••••••••');
  // No mask means the key was never retained, so the column stays honest.
  assert.equal(
    eventKeyLabel({ ...event, api_group_label: 'api_key', api_group_key: 'hmac:12345678901234567890' }),
    '—',
  );
  assert.equal(eventKeyLabel({ ...event, api_group_label: 'api_key', api_key_mask: '   ' }), '—');
  // The fingerprint must never be rendered as if it were the key.
  assert.equal(
    eventKeyLabel({ ...event, api_group_label: 'api_key', api_group_key: 'hmac:12345678901234567890', source: 'hmac:src' }),
    '—',
  );
  // A provider or endpoint group is NOT a caller key: the column must never show
  // the provider name or the upstream URL as if it were one.
  assert.equal(
    eventKeyLabel({ ...event, api_group_label: 'provider', api_group_key: 'openai' }),
    'original.json',
  );
  assert.equal(
    eventKeyLabel({ ...event, api_group_label: 'endpoint', api_group_key: 'https://relay.example/v1' }),
    'original.json',
  );
  assert.equal(
    eventKeyLabel({ ...event, api_group_label: 'provider', api_group_key: 'openai', source: '' }),
    '—',
  );
  assert.equal(
    eventKeyLabel({ ...event, api_group_label: 'endpoint', api_group_key: 'https://relay.example/v1', source: undefined }),
    '—',
  );
  assert.equal(eventKeyLabel({ ...event, api_group_key: 'unknown', source: 'hmac:source-fingerprint' }), 'hmac:source-fingerprint');
  assert.equal(eventKeyLabel({ ...event, api_group_key: 'unknown', source: '' }), '—');
  assert.equal(eventKeyLabel({ ...event, api_group_key: '', source: undefined }), '—');

  // Filter dropdown labels: the caller-key facet shows its mask, every other
  // facet keeps showing the stored value.
  assert.equal(usageFacetLabel({ value: 'hmac:12345678901234567890', requests: 3, mask: 'sk-12345••••••••7890' }), 'sk-12345••••••••7890 (3)');
  assert.equal(usageFacetLabel({ value: 'hmac:12345678901234567890', requests: 3 }), 'hmac:12345678901234567890 (3)');
  assert.equal(usageFacetLabel({ value: 'gpt-5.4', requests: 7, mask: '   ' }), 'gpt-5.4 (7)');


  assert.equal(read('preset=30d').preset, '30d');
  assert.equal(read('preset=90d').preset, '90d');
  assert.deepEqual(eventWindow(read('from=100'), 999), { from: 100, to: 999 });
  assert.deepEqual(eventWindow(read('from=100&to=2000'), 999), { from: 100, to: 999 });

  // Every parameter the console refuses to apply has to be nameable, or a mistyped
  // link silently widens the query while the panel still shows a narrowed view.
  assert.deepEqual(rejectedEventParams(new URLSearchParams('')), []);
  assert.deepEqual(rejectedEventParams(new URLSearchParams('preset=1h&model=gpt-5&q=codex')), []);
  assert.deepEqual(rejectedEventParams(new URLSearchParams('latency_min=abc')), ['latency_min']);
  // Past the exact-integer range the value would change as it travelled, so it is
  // refused and reported rather than quietly dropped.
  assert.deepEqual(rejectedEventParams(new URLSearchParams('tokens_min=9007199254740993')), ['tokens_min']);
  assert.deepEqual(rejectedEventParams(new URLSearchParams('cost_min=1e-9')), ['cost_min']);
  assert.deepEqual(rejectedEventParams(new URLSearchParams('cost=maybe')), ['cost']);
  assert.deepEqual(rejectedEventParams(new URLSearchParams('preset=nonsense')), ['preset']);
  assert.deepEqual(rejectedEventParams(new URLSearchParams('result=maybe')), ['result']);
  assert.deepEqual(rejectedEventParams(new URLSearchParams('q=' + 'x'.repeat(300))), ['q']);
  // A reversed pair is one mistake, reported under the dimension once.
  assert.deepEqual(rejectedEventParams(new URLSearchParams('latency_min=500&latency_max=100')), ['latency']);
  assert.deepEqual(rejectedEventParams(new URLSearchParams('cost_min=0.1&cost_max=0.09')), ['cost']);
  // A large but representable bound is applied, not reported.
  assert.deepEqual(rejectedEventParams(new URLSearchParams('tokens_min=999999999999')), []);
});

test('usage event view preferences, grouping, filter draft, and cache scales', () => {
  // Usage events view preference parsing and validation tests
  assert.equal(USAGE_EVENTS_VIEW_PREFERENCE, 'usage_events_view');
  assert.equal(parseUsageEventsView(null), undefined);
  assert.equal(parseUsageEventsView('invalid string'), undefined);
  assert.equal(parseUsageEventsView(123), undefined);
  assert.deepEqual(parseUsageEventsView({}), {
    preset: '1h',
    result: 'all',
    limit: 100,
    grouping: 'time',
  });

  // Full valid document in the current shape (plus retired fields like autoRefresh
  // which are safely ignored on parse).
  const fullDoc = {
    preset: '24h',
    result: 'failed',
    cost: 'unpriced',
    limit: 250,
    grouping: 'provider',
    autoRefresh: true,
    filterValues: {
      model: ['gpt-4o', 'o3'],
      provider: ['openai'],
      auth_index: ['idx-1'],
      source: ['src.json'],
      api_key: ['key-1'],
      executor: ['exec-1'],
      auth_type: ['oauth'],
      model_alias: ['alias-1'],
      q: ['needle'],
      ua: ['codex-cli'],
      endpoint: ['/v1/responses'],
      request_id: ['req-123'],
      latency_min: ['100'],
      latency_max: ['60000'],
      tokens_min: ['0'],
      tokens_max: ['500000'],
      cost_min: ['0.5'],
      cost_max: ['12.5'],
      // A contradictory nested copy is present on purpose: the top-level field is the
      // canonical one, so this must not survive into the parsed document.
      cost: ['priced'],
    },
    unknown_garbage: 'dropped',
    __proto__: { polluted: true },
  };
  const parsedFull = parseUsageEventsView(fullDoc);
  assert.deepEqual(parsedFull, {
    preset: '24h',
    result: 'failed',
    cost: 'unpriced',
    limit: 250,
    // The document stores the retired `provider` grouping, so this assertion also
    // pins the migration: a saved view keeps its shape instead of reverting to
    // chronological order.
    grouping: 'source',
    filterValues: {
      model: ['gpt-4o', 'o3'],
      provider: ['openai'],
      auth_index: ['idx-1'],
      source: ['src.json'],
      api_key: ['key-1'],
      executor: ['exec-1'],
      auth_type: ['oauth'],
      model_alias: ['alias-1'],
      q: ['needle'],
      ua: ['codex-cli'],
      endpoint: ['/v1/responses'],
      request_id: ['req-123'],
      latency_min: ['100'],
      latency_max: ['60000'],
      tokens_min: ['0'],
      tokens_max: ['500000'],
      cost_min: ['0.5'],
      cost_max: ['12.5'],
    },
  });
  assert.equal((parsedFull as unknown as Record<string, unknown>).unknown_garbage, undefined);

  // The legacy flat shape is still on disk. Dropping it would silently reset a
  // returning operator's filters to the default window, so each old scalar becomes
  // the one-element list it always meant.
  const legacy = parseUsageEventsView({
    preset: '7d',
    result: 'failed',
    limit: 250,
    grouping: 'credential',
    model: 'gpt-4o',
    provider: 'openai',
    auth_type: 'oauth',
    model_alias: 'alias-1',
    request_id: 'req-123',
  });
  assert.deepEqual(legacy?.filterValues, {
    model: ['gpt-4o'],
    provider: ['openai'],
    auth_type: ['oauth'],
    model_alias: ['alias-1'],
    request_id: ['req-123'],
  });
  assert.equal(legacy?.preset, '7d');
  assert.equal(legacy?.result, 'failed');
  // The flat document carries the retired `credential` grouping, which migrates to
  // the merged source mode this console now offers.
  assert.equal(legacy?.grouping, 'source');

  // The new shape wins when both are present, so a current document is never
  // reinterpreted through the legacy branch.
  const bothShapes = parseUsageEventsView({ filterValues: { model: ['new'] }, model: 'old' });
  assert.deepEqual(bothShapes?.filterValues, { model: ['new'] });
  // Blank and duplicate stored values are dropped rather than replayed; a
  // dimension left with nothing is omitted entirely.
  assert.equal(parseUsageEventsView({ filterValues: { model: ['  ', '', ''] } })?.filterValues, undefined);
  assert.deepEqual(parseUsageEventsView({ filterValues: { model: ['  ', 'a', 'a'] } })?.filterValues, {
    model: ['a'],
  });
  assert.deepEqual(parseUsageEventsView({ filterValues: { model: ['a', 'a', 'b'] } })?.filterValues, {
    model: ['a', 'b'],
  });
  // An unwritable preference document is still rejected outright.
  assert.equal(parseUsageEventsView({ cost: 'nonsense' })?.cost, undefined);
  assert.equal((parseUsageEventsView({ autoRefresh: true }) as Record<string, unknown>)?.autoRefresh, undefined);

  // A nested cost value is adopted when no top-level one exists. An earlier revision
  // persisted it that way, and discarding it would silently drop a filter the
  // operator saved; a valid top-level value still wins.
  assert.equal(parseUsageEventsView({ filterValues: { cost: ['unpriced'] } })?.cost, 'unpriced');
  assert.equal(
    parseUsageEventsView({ cost: 'priced', filterValues: { cost: ['unpriced'] } })?.cost,
    'priced',
    'the current shape wins over the nested copy',
  );
  assert.equal(
    parseUsageEventsView({ filterValues: { cost: ['unpriced'] } })?.filterValues,
    undefined,
    'cost is never kept inside the filter map',
  );
  // A sibling dimension is unaffected by the cost normalisation.
  assert.deepEqual(parseUsageEventsView({ cost: 'priced', filterValues: { model: ['a'] } })?.filterValues, {
    model: ['a'],
  });
  // Two contradictory nested values are not a document to guess from, so no cost
  // filter is produced at all.
  assert.equal(
    parseUsageEventsView({ filterValues: { cost: ['priced', 'unpriced'] } })?.cost,
    undefined,
    'contradictory nested values are refused rather than guessed at',
  );
  assert.equal(
    parseUsageEventsView({ filterValues: { cost: ['priced', 'priced'] } })?.cost,
    'priced',
    'a repeated identical value is still a singleton',
  );
  assert.equal(parseUsageEventsView({ filterValues: { cost: ['nonsense'] } })?.cost, undefined);

  // Custom from/to range vs preset
  const customDoc = parseUsageEventsView({ from: 1000, to: 2000, preset: 'ignore-me' });
  assert.equal(customDoc?.from, 1000);
  assert.equal(customDoc?.to, 2000);
  assert.equal(customDoc?.preset, undefined);

  // Invalid from/to range falls back to preset
  const invalidRange = parseUsageEventsView({ from: 2000, to: 1000, preset: '6h' });
  assert.equal(invalidRange?.from, 2000);
  assert.equal(invalidRange?.to, undefined);

  // Preset sanitization
  assert.equal(parseUsageEventsView({ preset: 'invalid-preset' })?.preset, '1h');
  assert.equal(parseUsageEventsView({ preset: '7d' })?.preset, '7d');

  // Limit clamping
  assert.equal(parseUsageEventsView({ limit: -5 })?.limit, 100);
  assert.equal(parseUsageEventsView({ limit: 0 })?.limit, 100);
  assert.equal(parseUsageEventsView({ limit: 9999 })?.limit, 500);
  assert.equal(parseUsageEventsView({ limit: 50 })?.limit, 50);

  // Grouping sanitization
  assert.equal(parseUsageEventsView({ grouping: 'source' })?.grouping, 'source');
  assert.equal(parseUsageEventsView({ grouping: 'ua' })?.grouping, 'ua');
  assert.equal(parseUsageEventsView({ grouping: 'time' })?.grouping, 'time');
  assert.equal(parseUsageEventsView({ grouping: 'malformed' })?.grouping, 'time');

  // hasExplicitEventQuery detection
  assert.equal(hasExplicitEventQuery(new URLSearchParams('')), false);
  assert.equal(hasExplicitEventQuery(new URLSearchParams('unrelated=123')), false);
  assert.equal(hasExplicitEventQuery(new URLSearchParams('preset=6h')), true);
  assert.equal(hasExplicitEventQuery(new URLSearchParams('model=claude')), true);
  assert.equal(hasExplicitEventQuery(new URLSearchParams('result=failed')), true);
  assert.equal(hasExplicitEventQuery(new URLSearchParams('limit=250')), true);
  assert.equal(hasExplicitEventQuery(new URLSearchParams('request_id=abc')), true);
  assert.equal(hasExplicitEventQuery(new URLSearchParams('latency_min=100')), true);
  assert.equal(hasExplicitEventQuery(new URLSearchParams('cost=unpriced')), true);
  assert.equal(hasExplicitEventQuery(new URLSearchParams('served=substituted')), true);
  assert.equal(hasExplicitEventQuery(new URLSearchParams('q=needle')), true);



  // ---- grouping: the merged source mode, the UA mode, and legacy migration ----

  // The retired modes both described the provider-and-credential pair the merged
  // mode now means, so a saved view keeps its shape rather than reverting to
  // chronological order - which a returning operator reads as "my preference was
  // forgotten".
  assert.equal(parseEventGrouping('provider'), 'source', 'a stored provider grouping migrates');
  assert.equal(parseEventGrouping('credential'), 'source', 'a stored credential grouping migrates');
  assert.equal(parseUsageEventsView({ grouping: 'provider' })?.grouping, 'source');
  assert.equal(parseUsageEventsView({ grouping: 'credential' })?.grouping, 'source');

  // The current modes round trip, and anything unreadable falls back to the order
  // that never hides a record.
  for (const value of EVENT_GROUPING_VALUES) {
    assert.equal(parseEventGrouping(value), value);
  }
  for (const value of [undefined, null, '', 'nonsense', 'PROVIDER', 'Source']) {
    assert.equal(parseEventGrouping(value), 'time', `${String(value)} must fall back to chronological`);
  }
  assert.equal(EVENT_GROUPING_VALUES.length, 3, 'the console offers exactly time, source and client');

  // `provider` and `credential` are gone as values, so no consumer can be handed
  // one by the parser any more.
  assert.equal((EVENT_GROUPING_VALUES as readonly string[]).includes('provider'), false);
  assert.equal((EVENT_GROUPING_VALUES as readonly string[]).includes('credential'), false);



  // ---- source grouping keeps provider context and splits the auth source ----

  const sourceEvents = [
    {
      id: 1,
      provider: 'openai-compatible-relay-station',
      auth_index: 'cred-a',
      source: 'team.json',
      user_agent: 'Claude-Code/1.2',
    },
    {
      id: 2,
      provider: 'openai-compatible-relay-station',
      auth_index: 'cred-b',
      source: 'personal.json',
      user_agent: 'codex-cli/0.9',
    },
    { id: 3, provider: 'openai-compatible-relay-station', auth_index: 'cred-b', source: 'personal.json' },
    { id: 4, provider: '', auth_index: '', source: '', resource_name: '' },
  ] as unknown as UsageEvent[];

  const credentialFiles = indexCredentialFiles([
    // The stored provider field is CPA's own key for the line, and the resolver
    // refuses to attach a file whose provider disagrees with the record - so the
    // fixture has to carry the real key or the test would be asserting the
    // fallback rather than the lookup.
    { name: 'team.json', auth_index: 'cred-a', provider: 'openai-compatible-relay-station' },
    { name: 'personal.json', auth_index: 'cred-b', provider: 'openai-compatible-relay-station' },
  ]);
  const resolveName = createProviderNameResolver([
    {
      id: 'openai-compat-0',
      name: 'Relay Station',
      upstream_name: 'relay-station',
      family: 'openai-compatibility',
    },
  ]);

  // The provider half resolves to the operator's own name for the line, so the
  // header agrees with the providers page instead of printing CPA's raw key.
  const resolvedProvider = eventProviderIdentity(sourceEvents[0], resolveName, 'Provider not recorded');
  assert.equal(resolvedProvider.label, 'Relay Station');
  assert.equal(resolvedProvider.key, 'relay station', 'bucketing is case-insensitive');

  // A missing provider or credential is its own bucket rather than a dropped row.
  const unknownProvider = eventProviderIdentity(sourceEvents[3], resolveName, 'Provider not recorded');
  assert.equal(unknownProvider.key, UNKNOWN_EVENT_GROUP);
  assert.equal(unknownProvider.label, 'Provider not recorded');
  const unknownCredential = eventCredentialIdentity(sourceEvents[3], credentialFiles, 'Credential not recorded');
  assert.equal(unknownCredential.key, UNKNOWN_EVENT_GROUP);
  assert.equal(unknownCredential.label, 'Credential not recorded');

  // The credential half is the readable file name, not the stored auth index.
  assert.equal(
    eventCredentialIdentity(sourceEvents[0], credentialFiles, 'Credential not recorded').label,
    'team.json',
  );

  // Two credentials for one provider are named; a provider served by one
  // credential is not repeated on every header.
  const multiple = providersWithMultipleAuthSources(sourceEvents, credentialFiles, resolveName, 'Provider not recorded');
  assert.equal(multiple.has('relay station'), true, 'two credentials make this provider split');
  assert.equal(multiple.size, 1, 'the unknown provider is not split');
  assert.equal(
    formatEventSourceGroupTitle('Relay Station', 'team.json', true),
    'Relay Station / team.json',
  );
  assert.equal(
    formatEventSourceGroupTitle('Relay Station', 'team.json', false),
    'Relay Station',
    'a single-credential provider reads as the provider alone',
  );

  // The single-credential case is what the merged mode buys over the old
  // credential grouping: the same header no longer prints a credential nobody
  // needs to distinguish.
  const single = providersWithMultipleAuthSources(
    [sourceEvents[0]],
    credentialFiles,
    resolveName,
    'Provider not recorded',
  );
  assert.equal(single.has('relay station'), false);

  // An ambiguous auth index must not be resolved to a guessed file name, but it
  // still names something real - the index - so it stays a distinct bucket rather
  // than collapsing into `unknown`. Folding it into `unknown` would merge two
  // different credentials of one provider into a single header, which is exactly
  // what the merged grouping must not do.
  const ambiguousFiles = indexCredentialFiles([
    { name: 'team.json', auth_index: 'cred-a', provider: 'openai-compatible-relay-station' },
    { name: 'other.json', auth_index: 'cred-a', provider: 'openai-compatible-relay-station' },
  ]);
  const ambiguousIdentity = eventCredentialIdentity(sourceEvents[0], ambiguousFiles, 'Credential not recorded');
  assert.equal(ambiguousIdentity.label, 'cred-a', 'an ambiguous index is not given a guessed file name');
  assert.notEqual(ambiguousIdentity.key, UNKNOWN_EVENT_GROUP, 'a real index is not the unknown bucket');
  assert.notEqual(
    ambiguousIdentity.key,
    eventCredentialIdentity(sourceEvents[1], credentialFiles, 'Credential not recorded').key,
    'two different credentials of one provider stay distinct',
  );

  // And a record with no credential at all lands in the unknown bucket.
  assert.equal(
    eventCredentialIdentity(sourceEvents[3], credentialFiles, 'Credential not recorded').key,
    UNKNOWN_EVENT_GROUP,
  );



  // ---- client column and grouping ----

  // A record names its client by the identifier the server normalised, whatever
  // version its User-Agent carried; one without a recognisable client names none.
  assert.equal(eventClientId({ client_agent: 'claude-code' }), 'claude-code');
  for (const absent of [undefined, '', '  ', 'unknown']) {
    assert.equal(eventClientId({ client_agent: absent }), undefined);
  }



  // ---- filter draft: the drawer's working copy ----
  const emptyView = { result: 'all' as const, params: {} };
  assert.deepEqual(draftFromView(emptyView), EMPTY_FILTER_DRAFT, 'an empty view produces an empty draft');
  assert.deepEqual(draftToView(EMPTY_FILTER_DRAFT), emptyView, 'an empty draft produces an empty view');

  const loadedView = {
    result: 'failed' as const,
    params: {
      model: ['gpt-5', 'o3'],
      auth_type: ['oauth'],
      q: ['needle'],
      endpoint: ['/v1/responses'],
      latency_min: ['100'],
      latency_max: ['60000'],
      tokens_min: ['0'],
      cost_min: ['0.000001'],
      cost_max: ['12.5'],
      cost: ['unpriced'],
      served: ['substituted'],
      transport: ['sse'],
    },
  };
  const loaded = draftFromView(loadedView);
  assert.deepEqual(loaded.multi.model, ['gpt-5', 'o3']);
  assert.equal(loaded.text.q, 'needle');
  assert.equal(loaded.ranges.latency?.min, 100);
  assert.equal(loaded.ranges.latency?.max, 60000);
  // A zero bound has to load as a bound; folding it into "unset" here would make
  // the field look empty while the filter still applied.
  assert.equal(loaded.ranges.tokens?.min, 0);
  assert.equal(loaded.ranges.cost?.min, '0.000001');
  assert.equal(loaded.cost, 'unpriced');
  assert.equal(loaded.served, 'substituted');
  assert.equal(loaded.transport, 'sse');
  assert.equal(loaded.result, 'failed');
  assert.deepEqual(draftToView(loaded), loadedView, 'a draft round trips through the view unchanged');
  assert.deepEqual(validateFilterDraft(loaded), {}, 'a loaded view is valid');

  // A model alias is an exact-match dimension, so it lives in the multi map. The
  // serialiser reads that map, which is why rendering it as a free-text field made
  // every edit silently do nothing.
  const aliasView = draftFromView({ result: 'all', params: { model_alias: ['coding-fast', 'deep'] } });
  assert.deepEqual(aliasView.multi.model_alias, ['coding-fast', 'deep']);
  assert.equal(aliasView.text.model_alias, undefined);
  assert.deepEqual(draftToView(aliasView).params, { model_alias: ['coding-fast', 'deep'] });
  assert.equal(isDraftDirty(aliasView, { result: 'all', params: {} }), true);

  // A cost bound beyond the stored precision cannot be honoured, so it is an error
  // rather than a silent zero.
  assert.equal(
    validateFilterDraft({ ...EMPTY_FILTER_DRAFT, ranges: { cost: { min: '0.0000000001' } } }).cost_min,
    'events.range_invalid',
  );
  assert.equal(
    validateFilterDraft({ ...EMPTY_FILTER_DRAFT, ranges: { latency: { min: 1500.7 } } }).latency_min,
    'events.range_invalid',
  );
  // Cost is compared exactly, so a pair that differs in the ninth decimal is not
  // reported as reversed.
  assert.deepEqual(
    validateFilterDraft({ ...EMPTY_FILTER_DRAFT, ranges: { cost: { min: '0.000000001', max: '0.000000002' } } }),
    {},
  );
  assert.equal(
    validateFilterDraft({ ...EMPTY_FILTER_DRAFT, ranges: { cost: { min: '0.1', max: '0.09' } } }).cost,
    'events.range_reversed',
  );

  // A value the console cannot honour is dropped on load rather than rendered as
  // an empty field that still filters the list. A large-but-representable bound is
  // kept, because dropping it would widen the query instead of narrowing it.
  const corrupt = draftFromView({
    result: 'all',
    params: { latency_min: ['not-a-number'], tokens_max: ['999999999999'], model: ['ok'] },
  });
  assert.equal(corrupt.ranges.latency, undefined);
  assert.equal(corrupt.ranges.tokens?.max, 999999999999);
  assert.deepEqual(corrupt.multi.model, ['ok']);

  // An empty field must not round trip as a parameter, or clearing a filter would
  // leave it applied.
  const cleared = draftToView({ ...loaded, text: { ...loaded.text, q: '   ' } });
  assert.equal(cleared.params.q, undefined);
  const clearedMulti = draftToView({ ...loaded, multi: { ...loaded.multi, model: [] } });
  assert.equal(clearedMulti.params.model, undefined);

  // Only a field that cannot be honoured is an error; a one-sided bound is fine.
  assert.deepEqual(validateFilterDraft(EMPTY_FILTER_DRAFT), {});
  assert.deepEqual(validateFilterDraft({ ...EMPTY_FILTER_DRAFT, ranges: { latency: { min: 100 } } }), {});
  const reversed = validateFilterDraft({ ...EMPTY_FILTER_DRAFT, ranges: { latency: { min: 500, max: 100 } } });
  assert.equal(reversed.latency, 'events.range_reversed');
  // An end equal to the start is a one-millisecond window, not a reversal.
  assert.deepEqual(validateFilterDraft({ ...EMPTY_FILTER_DRAFT, ranges: { latency: { min: 100, max: 100 } } }), {});
  const tooLarge = validateFilterDraft({
    ...EMPTY_FILTER_DRAFT,
    ranges: { latency: { min: USAGE_RANGE_MAX.latency + 1 } },
  });
  assert.equal(tooLarge.latency_min, 'events.range_too_large');
  assert.equal(tooLarge.latency, undefined, 'a field error must not also report a range error');
  assert.deepEqual(
    validateFilterDraft({ ...EMPTY_FILTER_DRAFT, ranges: { latency: { min: 100, max: 100 } } }),
    {},
    'a pair with equal ends is not reversed',
  );

  // Dirty detection drives whether Apply is enabled, so it has to notice a removal
  // as well as an addition.
  assert.equal(isDraftDirty(EMPTY_FILTER_DRAFT, emptyView), false);
  assert.equal(isDraftDirty(loaded, loadedView), false);
  assert.equal(isDraftDirty({ ...loaded, result: 'all' }, loadedView), true);
  assert.equal(isDraftDirty({ ...loaded, text: { ...loaded.text, q: 'other' } }, loadedView), true);
  assert.equal(isDraftDirty({ ...loaded, multi: { ...loaded.multi, model: ['gpt-5'] } }, loadedView), true);
  assert.equal(isDraftDirty({ ...loaded, multi: { ...loaded.multi, model: ['o3', 'gpt-5'] } }, loadedView), true, 'reordering a multi-select is a change');
  assert.equal(isDraftDirty({ ...loaded, ranges: { ...loaded.ranges, latency: { min: 100 } } }, loadedView), true);
  // A trailing space in a text field is not a semantic change; the value is
  // trimmed before it reaches the URL either way.
  assert.equal(isDraftDirty({ ...loaded, text: { ...loaded.text, q: 'needle ' } }, loadedView), false);



  // Cache rate tests. The reading is formatted by cacheScale.formatCacheRate, so
  // these assert the computed rate and the rendered string together.
  const cacheShown = (tokens: UsageEvent['tokens']) => formatCacheRate(eventCacheRate(tokens).rate);
  assert.equal(eventCacheRate(undefined).hasData, false);
  assert.equal(cacheShown({ input: 0, output: 0, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 0 }), '0%');
  // OpenAI style: input=1000, cache_read=800 -> 80%
  assert.equal(cacheShown({ input: 1000, output: 100, reasoning: 0, cached: 0, cache_read: 800, cache_creation: 0, total: 1100 }), '80.0%');
  // Anthropic style: input=200, cache_read=800 -> denominator=1000, 80%
  assert.equal(cacheShown({ input: 200, output: 100, reasoning: 0, cached: 0, cache_read: 800, cache_creation: 0, total: 1100 }), '80.0%');
  // Fallback cached tokens
  assert.equal(cacheShown({ input: 1000, output: 100, reasoning: 0, cached: 500, cache_read: 0, cache_creation: 0, total: 1100 }), '50.0%');
  // Cache writes are deliberately outside the denominator: the persisted row
  // carries no canonical breakdown proving which accounting convention produced
  // its raw counts, so 1000/(200+1000) = 83.3% is what is shown today. Making
  // writes count is deferred until that evidence exists.
  assert.equal(cacheShown({ input: 200, output: 300, reasoning: 0, cached: 0, cache_read: 1000, cache_creation: 500, total: 2000 }), '83.3%');
  // A whole-prompt hit is not shown: the cap holds the reading below 100%.
  assert.equal(cacheShown({ input: 1000, output: 100, reasoning: 0, cached: 0, cache_read: 1000, cache_creation: 0, total: 1100 }), '99.9%');
  assert.equal(cacheShown({ input: 0, output: 0, reasoning: 0, cached: 0, cache_read: 1000, cache_creation: 0, total: 1000 }), '99.9%');


  // The drawer's token bar splits the same counts without double counting: cache reads sit inside
  // the input exactly when the cache-rate badge says so, and reasoning is drawn only where the
  // totals prove whether the output already holds it.
  const composition = (tokens: Partial<UsageEvent['tokens']>) => tokenComposition({ input: 0, output: 0, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 0, ...tokens });
  const drawn = (tokens: Partial<UsageEvent['tokens']>) => Object.fromEntries(composition(tokens).segments.map((segment) => [segment.key, segment.value]));
  assert.deepEqual(drawn({ input: 1000, cache_read: 800, output: 100, reasoning: 40, total: 1100 }), { cache_read: 800, input: 200, reasoning: 40, output: 60 });
  assert.deepEqual(drawn({ input: 200, cache_read: 800, output: 100, total: 1100 }), { cache_read: 800, input: 200, output: 100 });
  // Cache reads beside the input count toward the total that places the reasoning.
  assert.deepEqual(drawn({ input: 200, cache_read: 800, output: 100, reasoning: 40, total: 1100 }), { cache_read: 800, input: 200, reasoning: 40, output: 60 });
  assert.deepEqual(drawn({ input: 1000, output: 100, reasoning: 40, total: 1140 }), { input: 1000, reasoning: 40, output: 100 });
  assert.deepEqual(drawn({ input: 1000, output: 100, reasoning: 40, total: 999 }), { input: 1000, output: 100 });
  assert.equal(composition({ input: 1000, output: 100, reasoning: 40, total: 999 }).unplacedReasoning, 40);
  assert.equal(composition({ input: 1000, output: 100, reasoning: 40, total: 999 }).isReconciled, false);
  assert.equal(composition({ input: 1000, cache_read: 800, output: 100, reasoning: 40, total: 1100 }).isReconciled, true);
  assert.equal(composition({ input: 200, cache_read: 1000, cache_creation: 500, output: 300, total: 2000 }).isReconciled, false);
  assert.deepEqual(tokenComposition(undefined).segments, []);
  assert.equal(tokenComposition(undefined).isReconciled, false);

  // Request-local classification takes precedence over status; diagnostics can also resolve
  // a classification without an HTTP status and leave unknown codes untranslated.
  assert.equal(requestFailureCause(503), 'unavailable');
  assert.equal(requestFailureCause(429), 'rate_limited');
  assert.equal(requestFailureCause(401), 'auth');
  assert.equal(requestFailureCause(504), 'timeout');
  assert.equal(requestFailureCause(502), 'upstream');
  assert.equal(requestFailureCause(422), 'bad_request');
  assert.equal(requestFailureCause(undefined), 'unknown');
  assert.equal(requestFailureCause(400), 'bad_request');
  assert.equal(requestFailureCause(400, 'request_scoped'), 'request_scoped');
  assert.equal(requestFailureCause(401, 'request_scoped'), 'request_scoped');
  assert.equal(requestFailureCause(429, 'request_scoped'), 'request_scoped');
  assert.equal(requestFailureCause(undefined, 'request_scoped'), 'request_scoped');
  assert.equal(requestFailureCause(undefined, 'stream_truncated'), 'stream_truncated');
  assert.equal(requestFailureCause(200, 'stream_truncated'), 'stream_truncated');
  assert.equal(requestFailureCause(502, 'stream_truncated'), 'stream_truncated');
  assert.equal(requestFailureCause(undefined, 'force_cooldown'), 'forced_cooldown');
  assert.equal(requestFailureCause(400, 'force_cooldown'), 'forced_cooldown');
  assert.equal(requestFailureCause(429, 'force_cooldown'), 'forced_cooldown');
  assert.equal(requestFailureCause(400, 'future_classification'), 'bad_request');
  assert.equal(requestFailureCause(undefined, 'future_classification'), 'unknown');
  assert.equal(requestFailureCause(undefined, ''), 'unknown');
  assert.equal(requestFailureCause(401, ''), 'auth');

  // Observed upstream target preserves present hops, keeps absent/legacy records null,
  // and ignores unallowlisted transports without substituting a configured base URL.
  assert.equal(observedUpstreamTarget(undefined), null);
  assert.equal(observedUpstreamTarget({}), null);
  assert.equal(observedUpstreamTarget({ upstream_origin: '   ', upstream_endpoint: '', upstream_transport: 'grpc' as never }), null);
  assert.deepEqual(
    observedUpstreamTarget({
      upstream_origin: 'https://api.anthropic.com',
      upstream_endpoint: 'POST /v1/messages',
      upstream_transport: 'http',
    }),
    { origin: 'https://api.anthropic.com', endpoint: 'POST /v1/messages', transport: 'http' },
  );
  assert.deepEqual(
    observedUpstreamTarget({
      upstream_origin: 'wss://chatgpt.com',
      upstream_endpoint: '/backend-api/codex/responses',
      upstream_transport: 'websocket',
    }),
    { origin: 'wss://chatgpt.com', endpoint: '/backend-api/codex/responses', transport: 'websocket' },
  );
  assert.deepEqual(
    observedUpstreamTarget({ upstream_origin: ' https://relay.example.com:8443 ', upstream_transport: 'websocket_relay' }),
    { origin: 'https://relay.example.com:8443', endpoint: undefined, transport: 'websocket_relay' },
  );
  assert.equal(upstreamTransportLabelKey('http'), 'events.upstream_transport_http');
  assert.equal(upstreamTransportLabelKey('websocket'), 'events.upstream_transport_websocket');
  assert.equal(upstreamTransportLabelKey('websocket_relay'), 'events.upstream_transport_websocket_relay');

  // The badge paints a continuous scale, so the numeric rate must keep its
  // fraction while the printed reading stays rounded to one decimal.
  const third = eventCacheRate({ input: 3, output: 0, reasoning: 0, cached: 0, cache_read: 1, cache_creation: 0, total: 3 });
  assert.ok(Math.abs(third.rate - 100 / 3) < 1e-9, `fractional rate kept: ${third.rate}`);
  assert.equal(formatCacheRate(third.rate), '33.3%');
  const almost = eventCacheRate({ input: 2000, output: 0, reasoning: 0, cached: 0, cache_read: 1999, cache_creation: 0, total: 2000 });
  assert.equal(almost.rate, 99.95);
  assert.equal(formatCacheRate(almost.rate), '99.9%');
  assert.equal(eventCacheRate(undefined).rate, 0);
  assert.equal(eventCacheRate({ input: 0, output: 0, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 0 }).rate, 0);
  // One decimal, and a rate that rounds to zero reads as plain 0%.
  assert.equal(formatCacheRate(0), '0%');
  assert.equal(formatCacheRate(0.04), '0%');
  assert.equal(formatCacheRate(0.06), '0.1%');
  assert.equal(formatCacheRate(47.63), '47.6%');
  assert.equal(formatCacheRate(99.94), '99.9%');
  assert.equal(formatCacheRate(99.95), '99.9%');
  assert.equal(formatCacheRate(100), '99.9%');
  assert.equal(formatCacheRate(Number.NaN), '0%');
  // A window with no prompt tokens at all is a dash, never a zero.
  assert.equal(formatCacheRate(null), '—');
  assert.equal(formatCacheRate(undefined), '—');
  assert.equal(MAX_CACHE_RATE, 99.9);


  // Cache-rate colour scale: two stops, 0% yellow → 100% green, no red.
  const YELLOW = 'var(--cache-rate-yellow)';
  const GREEN = 'var(--cache-rate-green)';
  assert.deepEqual(cacheScaleMix(0), { from: YELLOW, to: GREEN, fromShare: '100%' });
  assert.deepEqual(cacheScaleMix(50), { from: YELLOW, to: GREEN, fromShare: '50%' });
  assert.deepEqual(cacheScaleMix(100), { from: YELLOW, to: GREEN, fromShare: '0%' });
  // Fractional rates must land between the stops instead of snapping to one.
  assert.deepEqual(cacheScaleMix(0.5), { from: YELLOW, to: GREEN, fromShare: '99.5%' });
  assert.deepEqual(cacheScaleMix(12.5), { from: YELLOW, to: GREEN, fromShare: '87.5%' });
  assert.deepEqual(cacheScaleMix(99.5), { from: YELLOW, to: GREEN, fromShare: '0.5%' });
  // Clamping: the scale is defined on 0..100 only, and a non-finite rate is the
  // safe (yellow) end rather than a broken custom property.
  assert.deepEqual(cacheScaleMix(-10), cacheScaleMix(0));
  assert.deepEqual(cacheScaleMix(140), cacheScaleMix(100));
  assert.deepEqual(cacheScaleMix(Number.NaN), cacheScaleMix(0));
  assert.deepEqual(cacheScaleMix(Number.POSITIVE_INFINITY), cacheScaleMix(100));
  assert.deepEqual(cacheScaleMix(Number.NEGATIVE_INFINITY), cacheScaleMix(0));
  // The weight of the low stop decreases monotonically, so the rendered hue
  // sweeps yellow → green without reversing.
  const weights = [0, 10, 25, 50, 75, 90, 100].map((rate) => Number.parseFloat(cacheScaleMix(rate).fromShare));
  assert.ok(weights.every((weight, index) => index === 0 || weight < weights[index - 1]), `monotonic yellow→green: ${weights}`);
  // Red must never appear on the scale: a low hit rate is not a failure.
  assert.ok([0, 25, 50, 75, 100].every((rate) => !cacheScaleMix(rate).from.includes('red') && !cacheScaleMix(rate).to.includes('red')));
});

test('usage event provider info and serving resolution', () => {
  const unbound = {
    id: 1,
    timestamp_ms: 1_700_000_000_000,
    provider: 'openai',
    auth_index: 'auth-1',
    resource_name: null,
    source: 'hmac:source-identifier',
    model: 'gpt-5',
    tokens: { input: 100, output: 50, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0, total: 150 },
  } as UsageEvent;
  const namedAfterAccount = indexCredentialFiles([
    { name: 'codex-owner@example.com.json', auth_index: 'auth-1', provider: 'openai', type: 'oauth', email: 'owner@example.com' },
  ]);
  const customNamed = indexCredentialFiles([
    { name: 'current.json', auth_index: 'auth-1', provider: 'openai', display_name: 'Team seat' },
  ]);

  // Provider info resolution tests
  const credFiles = indexCredentialFiles([
    { name: 'oauth-claude.json', auth_index: 'auth-oauth', provider: 'claude', type: 'oauth', email: 'user@example.com' },
    { name: 'apiKey-custom.json', auth_index: 'auth-apikey', provider: 'openai', runtime_only: true },
  ]);

  const oauthEvent = {
    id: 10,
    provider: 'claude',
    auth_type: 'oauth',
    auth_index: 'auth-oauth',
    tokens: { total: 100, input: 50, output: 50, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0 },
  } as UsageEvent;

  const reusedIndex = indexCredentialFiles([
    { name: 'codex.json', auth_index: 'auth-oauth', provider: 'codex', email: 'new@example.com', display_name: 'New seat' },
  ]);
  const historical = resolveProviderInfo(oauthEvent, reusedIndex);
  assert.equal(historical.credential, 'auth-oauth', 'a reused index cannot name another provider’s credential');
  assert.equal(historical.title, 'Claude');
  assert.equal(historical.accountIdentity, undefined);

  // A resource names the file CPA recorded. The live file behind today's index may be another
  // file entirely, so its operator name must not stand in for the resource's label; the resource
  // row keeps the masked account every surface printed before a name existed.
  const resourceFromOtherFile = {
    ...unbound, provider: 'openai', auth_index: 'auth-1', resource_name: 'history.json',
  } as UsageEvent;
  assert.deepEqual(resolveCredential(resourceFromOtherFile, customNamed), {
    name: 'history.json',
    kind: 'resource',
  }, 'another file\u2019s operator name never labels a resource it does not name');
  const resourceFromOtherFileWithAccount = {
    ...resourceFromOtherFile, resource_name: 'codex-owner@example.com.json',
  } as UsageEvent;
  assert.equal(resolveCredential(resourceFromOtherFileWithAccount, namedAfterAccount).displayName, 'ow•••r@example.com',
    'the matching file\u2019s account labels its resource, as before');
  const resourceFromSameFile = {
    ...unbound, provider: 'openai', auth_index: 'auth-1', resource_name: 'current.json',
  } as UsageEvent;
  assert.equal(resolveCredential(resourceFromSameFile, customNamed).displayName, 'Team seat',
    'the operator name stands in only for the resource of the file it names');

  // A provider mismatch drops attribution, never masking: the rejected file still reports the
  // address the resource name repeats, so the label stays masked exactly as before the rename.
  const rejectedFile = indexCredentialFiles([
    { name: 'codex-owner@example.com.json', auth_index: 'auth-1', provider: 'codex', email: 'owner@example.com' },
  ]);
  assert.equal(
    resolveCredential({ ...resourceFromOtherFileWithAccount, provider: 'claude' }, rejectedFile).displayName,
    'codex-ow•••r@example.com.json',
    'a mismatched file still masks the resource name',
  );

  const oauthResolved = resolveProviderInfo(oauthEvent, credFiles);
  assert.equal(oauthResolved.isOAuth, true);
  // One grammar for both credential types: the provider is the title, and the
  // credential that answered is the line under it. The line is the masked account,
  // because a request record is shared far more often than it is read alone; the raw
  // address survives only for an export the operator explicitly unredacts.
  assert.equal(oauthResolved.title, 'Claude', 'an OAuth cell leads with its provider, as an API-key cell does');
  assert.equal(oauthResolved.credential, 'us•••r@example.com', 'the account is the credential line, masked');
  // A file that records only its credential type does not name the provider; the record does.
  const typeOnlyOAuth = resolveProviderInfo(
    oauthEvent,
    indexCredentialFiles([{ name: 'someone.json', auth_index: 'auth-oauth', type: 'oauth', email: 'user@example.com' }]),
  );
  assert.equal(typeOnlyOAuth.title, 'Claude', 'the title is the provider, never the word for the credential type');
  assert.equal(typeOnlyOAuth.iconId, 'Claude');
  assert.equal(oauthResolved.iconId, 'Claude');
  assert.equal(oauthResolved.accountIdentity, 'user@example.com');
  // The source-group header prints the same masked identity, while its bucket keeps the
  // raw name: a header must not merge two accounts whose masks happen to be alike.
  const oauthIdentity = eventCredentialIdentity(oauthEvent, credFiles, 'Credential not recorded');
  assert.equal(oauthIdentity.key, 'oauth-claude.json', 'the header buckets by the stored file name');
  assert.equal(oauthIdentity.label, 'us•••r@example.com', 'the account labels the credential without changing its grouping identity');
  const namedIdentity = eventCredentialIdentity(unbound, namedAfterAccount, 'Credential not recorded');
  assert.equal(namedIdentity.key, 'codex-owner@example.com.json', 'the raw name remains the bucket');
  assert.equal(namedIdentity.label, 'ow•••r@example.com', 'the header prints the masked account');

  const apiKeyEvent = {
    id: 11,
    provider: 'openai',
    auth_index: 'auth-apikey',
    tokens: { total: 100, input: 50, output: 50, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0 },
  } as UsageEvent;

  const apiKeyResolved = resolveProviderInfo(apiKeyEvent, credFiles, { 'openai': 'OpenAI' });
  assert.equal(apiKeyResolved.isOAuth, false);
  assert.equal(apiKeyResolved.title, 'openai');
  assert.equal(apiKeyResolved.credential, undefined);

  // Configured AI provider match
  const configuredProviders = [
    { id: 'custom-deepseek', name: 'DeepSeek 专线', family: 'deepseek', auth_index: 'auth-apikey' },
    { id: 'opencode-1', name: 'Opencode', family: 'openai-compatibility', auth_index: 'auth-opencode' },
  ];
  const customResolved = resolveProviderInfo(apiKeyEvent, credFiles, { 'custom-deepseek': 'DeepSeek' }, configuredProviders);
  assert.equal(customResolved.isOAuth, false);
  assert.equal(customResolved.title, 'DeepSeek 专线');
  assert.equal(customResolved.iconId, 'DeepSeek');
  assert.equal(customResolved.credential, undefined);

  // The key that served the record outranks a name match earlier in the list, and every key of a
  // provider counts, not only its first.
  const secondKeyEvent = { ...apiKeyEvent, provider: 'codex', auth_index: 'auth-codex-second' } as UsageEvent;
  const byServingKey = resolveProviderInfo(secondKeyEvent, credFiles, {}, [
    { id: 'codex-0', name: 'codex', family: 'codex', auth_index: 'auth-codex-first', auth_indexes: ['auth-codex-first'] },
    { id: 'openai-compat-0', name: 'Relay', family: 'openai-compatibility', auth_index: 'auth-relay-first', auth_indexes: ['auth-relay-first', 'auth-codex-second'] },
  ]);
  assert.equal(byServingKey.title, 'Relay');

  // Removing a provider must not transfer its history to a surviving name match.
  const relayProviders = [
    { id: 'openai-compat-0', name: 'Relay', upstream_name: 'relay', family: 'openai-compatibility', auth_indexes: ['relay-key'] },
    { id: 'openai-compat-1', name: 'Relay Pro', upstream_name: 'relay-pro', family: 'openai-compatibility', auth_indexes: ['relay-pro-key'] },
  ];
  for (const authIndex of ['relay-pro-key', '']) {
    const relayEvent = Object.freeze({
      ...apiKeyEvent,
      provider: 'openai-compatible-relay-pro',
      auth_index: authIndex,
      resource_name: 'relay-pro',
    });
    assert.equal(resolveProviderInfo(relayEvent, credFiles, {}, relayProviders).title, 'Relay Pro');
    assert.deepEqual(
      resolveProviderInfo(relayEvent, credFiles, {}, relayProviders.slice(0, 1)),
      resolveProviderInfo(relayEvent, credFiles),
      'deleting a provider must leave its request unclaimed instead of assigning a substring match',
    );
  }

  // An index is authoritative only when one provider claims it. Neither an exact
  // label nor list order can resolve a deleted or multiply claimed credential.
  const staleCredentialEvent = { ...apiKeyEvent, provider: 'openai-compatible-relay', auth_index: 'removed-key' };
  assert.deepEqual(
    resolveProviderInfo(staleCredentialEvent, credFiles, {}, relayProviders),
    resolveProviderInfo(staleCredentialEvent, credFiles),
    'a current provider label cannot substitute for a deleted credential',
  );
  const duplicateCredentials = relayProviders.map((provider) => ({ ...provider, auth_indexes: ['shared-index'] }));
  const duplicateCredentialEvent = { ...apiKeyEvent, provider: 'openai-compatible-relay', auth_index: 'shared-index' };
  for (const providers of [duplicateCredentials, [...duplicateCredentials].reverse()]) {
    assert.deepEqual(
      resolveProviderInfo(duplicateCredentialEvent, credFiles, {}, providers),
      resolveProviderInfo(duplicateCredentialEvent, credFiles),
      'an ambiguous credential must not select a provider by label or list order',
    );
  }

  // Technical driver string: openai-compatible-opencode go -> Opencode
  const opencodeEvent = {
    id: 12,
    provider: 'openai-compatible-opencode go',
    auth_index: 'auth-opencode',
    tokens: { total: 100, input: 50, output: 50, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0 },
  } as UsageEvent;
  const opencodeResolved = resolveProviderInfo(opencodeEvent, credFiles, {}, configuredProviders);
  assert.equal(opencodeResolved.isOAuth, false);
  assert.equal(opencodeResolved.title, 'Opencode');
  assert.equal(opencodeResolved.credential, undefined);

  // Unconfigured records retain the exact upstream label rather than inventing a name.
  const fallbackOpencodeEvent = {
    id: 13,
    provider: 'openai-compatible-opencode go',
    tokens: { total: 100, input: 50, output: 50, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0 },
  } as UsageEvent;
  const fallbackOpencodeResolved = resolveProviderInfo(fallbackOpencodeEvent, credFiles, {}, []);
  assert.equal(fallbackOpencodeResolved.isOAuth, false);
  assert.equal(fallbackOpencodeResolved.title, 'openai-compatible-opencode go');
  assert.equal(fallbackOpencodeResolved.credential, undefined);

  // A request answered by a plugin-registered OAuth provider carries that plugin's own
  // logo, looked up by the provider key the credential file and the record share.
  const pluginEvent = {
    id: 14,
    provider: 'codebuddy',
    auth_type: 'oauth',
    auth_index: 'auth-plugin',
    tokens: { total: 10, input: 5, output: 5, reasoning: 0, cached: 0, cache_read: 0, cache_creation: 0 },
  } as UsageEvent;
  const pluginCredFiles = indexCredentialFiles([
    { name: 'codebuddy.json', auth_index: 'auth-plugin', provider: 'codebuddy', type: 'codebuddy' },
  ]);
  const pluginLogoURL = 'https://cdn.example.test/codebuddy.svg';
  const pluginResolved = resolveProviderInfo(
    pluginEvent,
    pluginCredFiles,
    {},
    [],
    { codebuddy: pluginLogoURL },
  );
  assert.equal(pluginResolved.isOAuth, true);
  assert.equal(pluginResolved.logo, pluginLogoURL, 'the plugin logo is carried on the resolved row');

  // Without a plugin owning the provider there is no logo, so the row keeps the
  // console's own mark for it.
  const plainResolved = resolveProviderInfo(pluginEvent, pluginCredFiles);
  assert.equal(plainResolved.logo, undefined);
  assert.equal(oauthResolved.logo, undefined, 'a built-in provider carries no plugin logo');
  // The provider is named the way the OAuth page names it: the brand's own spelling, then the
  // title a plugin gives the provider it registers, never the raw key capitalized.
  assert.equal(resolveProviderInfo({ ...pluginEvent, provider: 'xai', auth_index: 'auth-unbound' }, pluginCredFiles).title, 'xAI');
  assert.equal(
    resolveProviderInfo({ ...pluginEvent, provider: 'opencode-go', auth_index: 'auth-unbound' }, pluginCredFiles, {}, [], {}, false, new Map([['opencode-go', 'OpenCode Go']])).title,
    'OpenCode Go',
  );



  const historicalLabel = resolveProviderInfo(
    { ...apiKeyEvent, provider: 'recorded-adapter', resource_name: 'Historical seat' },
    new Map(),
    { 'recorded-adapter': 'Codex', 'Historical seat': 'Gemini' },
    [],
    { 'Historical seat': 'data:image/svg+xml,%3Csvg/%3E' },
  );
  assert.equal(historicalLabel.iconId, 'Codex', 'the recorded provider key precedes an unbound display label');
  assert.equal(historicalLabel.logo, undefined, 'a resource display label cannot claim a plugin identity');
  assert.deepEqual(historicalLabel.providerKeys, ['recorded-adapter']);
  assert.equal(historicalLabel.isIdentityUnknown, false, 'a recorded label is the record\'s own truth once the catalog was read');

  // A read that has not settled leaves the record unclaimed, so the name printed is a
  // placeholder rather than a resolution. Saying so is what keeps an export from saving it.
  const unprovenLabel = resolveProviderInfo(
    { ...apiKeyEvent, provider: 'openai-compatible-relay', auth_index: 'relay-key' },
    new Map(),
    {},
    [{ id: 'relay-0', name: 'Relay', upstream_name: 'relay', family: 'openai-compatibility', auth_indexes: ['relay-key'] }],
    {},
    true,
  );
  assert.equal(unprovenLabel.isIdentityUnknown, true, 'an unread catalog leaves a matched provider unproven');
  assert.equal(
    resolveProviderInfo(
      { ...apiKeyEvent, provider: 'openai-compatible-relay', auth_index: 'relay-key' },
      new Map(),
      {},
      [{ id: 'relay-0', name: 'Relay', upstream_name: 'relay', family: 'openai-compatibility', auth_indexes: ['relay-key'] }],
    ).isIdentityUnknown,
    false,
    'the same record is proven once the catalog read settles',
  );

  // Provider-key to configured-name resolution for the request filter.
  //
  // The reported value is CPA's stored provider key, so the label comes from the
  // operator's configuration, then from the name a plugin or the brand table gives the
  // key - the name the record's own row prints. Guessing it from the key (stripping a
  // prefix, capitalising, or matching a substring) would print a name nobody chose.
  const nameResolver = createProviderNameResolver([
    { id: 'openai-compat-0', name: 'CommandCode GOAT', upstream_name: 'commandcode goat', family: 'openai-compatibility' },
    { id: 'custom-deepseek', name: 'DeepSeek 专线', upstream_name: 'deepseek', family: 'openai-compatibility' },
    { id: 'claude-1', name: 'Claude relay', family: 'claude' },
  ]);
  // The key CPA stores is the prefix plus the upstream name, so the lookup is exact.
  assert.equal(nameResolver('openai-compatible-commandcode goat'), 'CommandCode GOAT');
  assert.equal(nameResolver('openai-compatible-deepseek'), 'DeepSeek 专线');
  // The local provider id resolves too, for a key that carries one.
  assert.equal(nameResolver('openai-compat-0'), 'CommandCode GOAT');
  assert.equal(nameResolver('custom-deepseek'), 'DeepSeek 专线');
  assert.equal(nameResolver('claude-1'), 'Claude relay');
  // Case never decides identity, and surrounding whitespace is not a difference.
  assert.equal(nameResolver('OPENAI-COMPATIBLE-COMMANDCODE GOAT'), 'CommandCode GOAT');
  assert.equal(nameResolver('  openai-compatible-commandcode goat  '), 'CommandCode GOAT');
  // The custom name is not an identity: a key that merely resembles part of it
  // proves nothing, and must not be matched.
  assert.equal(nameResolver('openai-compatible-commandcode'), 'openai-compatible-commandcode');
  assert.equal(nameResolver('openai-compatible-goat'), 'openai-compatible-goat');
  // A deleted or renamed provider keeps the raw key: still true, never fabricated.
  assert.equal(nameResolver('openai-compatible-vanished-line'), 'openai-compatible-vanished-line');
  assert.equal(nameResolver('codex'), 'Codex', 'a brand is spelled as the request row spells it');
  assert.equal(nameResolver('xai'), 'xAI');
  assert.equal(createProviderNameResolver([], new Map([['opencode-go', 'OpenCode Go']]))('opencode-go'), 'OpenCode Go');
  assert.equal(nameResolver('opencode-go'), 'opencode-go', 'a key nobody names is not capitalized');
  assert.equal(nameResolver(''), '');
  assert.equal(nameResolver(null), '');
  assert.equal(nameResolver(undefined), '');
  // An identity two providers both claim stays unresolved rather than being handed
  // to whichever happened to be listed first.
  const duplicateUpstream = createProviderNameResolver([
    { id: 'a', name: 'Relay One', upstream_name: 'relay' },
    { id: 'b', name: 'Relay Two', upstream_name: 'relay' },
  ]);
  assert.equal(duplicateUpstream('openai-compatible-relay'), 'openai-compatible-relay');
  // A custom name differing from the upstream name still resolves through the
  // upstream identity, which is the whole point of recording it separately.
  const customName = createProviderNameResolver([
    { id: 'openai-compat-3', name: '我的专线', upstream_name: 'vendor-x' },
  ]);
  assert.equal(customName('openai-compatible-vendor-x'), '我的专线');
  // The custom name alone must not resolve, because it is not what CPA stores.
  assert.equal(customName('openai-compatible-我的专线'), 'openai-compatible-我的专线');
  const upstreamOnlyEvent = { ...apiKeyEvent, provider: 'openai-compatible-vendor-x', auth_index: '' };
  assert.equal(resolveProviderInfo(upstreamOnlyEvent, credFiles, {}, [
    { id: 'openai-compat-3', name: '我的专线', upstream_name: 'vendor-x' },
  ]).title, customName(upstreamOnlyEvent.provider), 'rows and facets resolve the same exact upstream identity');
  // CPA's compatibility namespace distinguishes an upstream named "codex" from
  // the native family's indexless records; the bare family is not its identity.
  const familyNamedRelay = [{ id: 'openai-compat-0', name: 'Codex relay', upstream_name: 'codex', family: 'openai-compatibility' }];
  const familyOnlyEvent = { ...upstreamOnlyEvent, provider: 'codex' };
  assert.deepEqual(
    resolveProviderInfo(familyOnlyEvent, credFiles, {}, familyNamedRelay),
    resolveProviderInfo(familyOnlyEvent, credFiles),
    'an upstream name in a different CPA namespace cannot claim a family label',
  );
  assert.equal(createProviderNameResolver(familyNamedRelay)('codex'), 'Codex');
  assert.equal(createProviderNameResolver(familyNamedRelay)('openai-compatible-codex'), 'Codex relay');
  const duplicateNames = [
    { id: 'openai-compat-0', name: 'Relay', upstream_name: 'relay' },
    { id: 'openai-compat-1', name: 'Relay', upstream_name: 'relay' },
  ];
  const duplicateNameEvent = { ...upstreamOnlyEvent, provider: 'openai-compatible-relay' };
  assert.equal(createProviderNameResolver(duplicateNames)(duplicateNameEvent.provider), duplicateNameEvent.provider);
  assert.deepEqual(
    resolveProviderInfo(duplicateNameEvent, credFiles, {}, duplicateNames),
    resolveProviderInfo(duplicateNameEvent, credFiles),
    'identical display names do not make two provider identities unambiguous',
  );
  // An empty configuration resolves nothing and never throws.
  const emptyResolver = createProviderNameResolver([]);
  assert.equal(emptyResolver('openai-compatible-anything'), 'openai-compatible-anything');
  assert.equal(providerFacetLabel('CommandCode GOAT', 42), 'CommandCode GOAT (42)');

  // The provider that answered a record is named by the credential that served it.
  //
  // CPA labels an API-key request with its protocol family - `claude`, the same word it writes for
  // that family's OAuth channel - so the label cannot say which configured provider answered. The
  // runtime auth index can: a provider publishes the indexes of the keys it holds.
  const servingResolver = createServingProviderResolver([
    { id: 'claude-0', name: 'AnyRouter', family: 'claude', auth_indexes: ['key-claude-01', 'key-claude-02'] },
    { id: 'claude-1', name: 'Backup relay', family: 'claude', auth_index: 'key-claude-03' },
    { id: 'openai-compat-0', name: 'DeepSeek 专线', upstream_name: 'deepseek', family: 'openai-compatibility', auth_indexes: ['relay-key'] },
    { id: 'claude-4', name: 'First claim', family: 'claude', auth_indexes: ['shared-key'] },
    { id: 'claude-5', name: 'Second claim', family: 'claude', auth_indexes: ['shared-key'] },
  ]);
  assert.equal(servingResolver('key-claude-01'), 'claude-0', 'any key the provider holds names it');
  assert.equal(servingResolver('key-claude-02'), 'claude-0');
  assert.equal(servingResolver(' key-claude-03 '), 'claude-1', 'surrounding whitespace is not a different credential');
  assert.equal(servingResolver('relay-key'), 'openai-compat-0');
  // The name the page prints for that identity is the provider's own name, never the family's brand.
  assert.equal(
    createProviderNameResolver([{ id: 'claude-0', name: 'AnyRouter', family: 'claude' }])(servingResolver('key-claude-01')!),
    'AnyRouter',
  );
  // An index two providers publish is not an identity for either.
  assert.equal(servingResolver('shared-key'), undefined);
  // A rotated, removed or never-configured key keeps CPA's label rather than borrowing one.
  assert.equal(servingResolver('key-claude-09'), undefined);
  assert.equal(servingResolver(''), undefined);
  assert.equal(servingResolver(null), undefined);
  assert.equal(createServingProviderResolver([])('key-claude-01'), undefined, 'an unread catalog claims nothing');
});

test('usage event timing, transport, fast tier, columns, and scales', () => {
  // Timing visibility and request mode do not depend on a guessed throughput threshold.
  assert.equal(hasMeasurableTTFT(undefined), false);
  for (const [latency_ms, ttft_ms, expected] of [[31251, 4423, true], [61275, 61258, true], [10000, 10000, false], [10000, 10500, false]] as const) {
    assert.equal(hasMeasurableTTFT({ latency_ms, ttft_ms }), expected);
  }
  // A WebSocket executor names the transport whatever the stream flag says; the server's
  // `transport` filter applies the same rule.
  for (const [executor_type, stream, expected] of [
    ['CodexWebsocketsExecutor', false, 'websocket'],
    ['XAIWebsocketsExecutor', null, 'websocket'],
    ['CodexExecutor', true, 'sse'],
    ['CodexExecutor', false, 'http'],
    ['', null, null],
    [undefined, undefined, null],
  ] as const) {
    assert.equal(requestTransport({ executor_type, stream }), expected, `${String(executor_type)}/${String(stream)}`);
  }

  // The mark consumes the backend's provider-aware evidence, not the response alone.
  assert.equal(isFastTierEvent({ resolved_service_tier: 'priority' }), true);
  assert.equal(isFastTierEvent({ resolved_service_tier: 'fast' }), true);
  assert.equal(isFastTierEvent({ resolved_service_tier: ' Priority ' }), true);
  for (const tier of ['default', 'auto', 'flex', 'scale', '', undefined]) {
    assert.equal(isFastTierEvent({ resolved_service_tier: tier }), false, `${String(tier)} is not the fast lane`);
  }
  assert.equal(isFastTierEvent({ provider: 'codex', service_tier: 'priority', response_service_tier: 'default', resolved_service_tier: 'priority' } as Partial<UsageEvent>), true);
  assert.equal(isFastTierEvent({ provider: 'openai', service_tier: 'priority', response_service_tier: 'default', resolved_service_tier: 'default' } as Partial<UsageEvent>), false);
  assert.equal(fastTierHintKey({ resolved_service_tier_source: 'request' }), 'events.fast_tier_requested_hint');
  assert.equal(fastTierHintKey({ resolved_service_tier_source: 'outbound' }), 'events.fast_tier_outbound_hint');
  assert.equal(fastTierHintKey({ resolved_service_tier_source: 'response' }), 'events.fast_tier_hint');
  assert.equal(isFastTierEvent(undefined), false);



  // Request columns tests
  assert.equal(USAGE_EVENTS_COLUMNS_PREFERENCE, 'usage_events_columns');
  assert.equal(REQUEST_COLUMNS.length, 12);

  // Sanitization & clamping
  assert.deepEqual(parseUsageEventsColumns(null), {});
  assert.deepEqual(parseUsageEventsColumns('invalid'), {});
  assert.deepEqual(parseUsageEventsColumns({ unknown_col: 200, time: 'not-a-number' }), {});

  // Clamping to min/max
  const parsedWidths = parseUsageEventsColumns({
    time: 50, // below min 100 -> clamped to 100
    provider: 800, // above max 480 -> clamped to 480
    model: 210, // the model is the row's remainder and has no grip, so a saved width is dropped
    latency: 90,
  });
  assert.equal(parsedWidths.time, 100);
  assert.equal(parsedWidths.provider, 480);
  assert.equal(parsedWidths.model, undefined);
  assert.equal(parsedWidths.latency, 90);

  // buildGridTemplateColumns: the model takes the spare room; every other column is a rigid track
  const defaultGrid = buildGridTemplateColumns({});
  assert.ok(defaultGrid.includes('minmax(160px, 1fr)'));
  assert.equal(defaultGrid.split(' ').filter((track) => track.startsWith('minmax(')).length, 1);
  assert.ok(defaultGrid.startsWith('20px ')); // selection track
  assert.ok(defaultGrid.endsWith('14px')); // chevron track
  // An exported sheet has no checkbox to tick and no record to open, so it has neither track.
  const sheetGrid = buildGridTemplateColumns({}, SHEET_GRID_CHROME);
  assert.equal(sheetGrid.split(' ').filter((track) => track === '20px' || track === '14px').length, 0);
  assert.ok(defaultGrid.includes(sheetGrid));
  // At rest the selection track is shut, not removed, so opening it is one width the grid animates.
  const restingGrid = buildGridTemplateColumns({}, { ...LIST_GRID_CHROME, isSelectionClosed: true });
  assert.equal(restingGrid, defaultGrid.replace(/^20px /, '0px '));

  // Manual overrides lock their tracks to exact px, and never the model's, which stays the remainder.
  const manualGrid = buildGridTemplateColumns({ provider: 250, model: 200 });
  assert.ok(manualGrid.includes('250px'));
  assert.ok(!manualGrid.includes('200px'));
  assert.ok(manualGrid.includes('minmax(160px, 1fr)'));
  assert.ok(manualGrid.endsWith(' 14px'));
  // With the model hidden no data column is elastic, so the trailing chevron track absorbs spare
  // width and the chevron stays anchored to the right edge.
  assert.ok(buildGridTemplateColumns({}, LIST_GRID_CHROME, new Set(['model'])).endsWith('minmax(14px, 1fr)'));
  // On the large optical tier every track is drawn at the caption step's ratio (13/12), whole
  // pixels, after the standard-scale clamp; the model stays the remainder.
  const largeGrid = buildGridTemplateColumns({ provider: 9999 }, LIST_GRID_CHROME, undefined, undefined, 13 / 12);
  assert.ok(largeGrid.startsWith('22px 117px 82px 520px minmax(173px, 1fr) '), largeGrid);
  assert.ok(largeGrid.endsWith(' 15px'));
  assert.equal(buildGridTemplateColumns({}, SHEET_GRID_CHROME, undefined, undefined, 1), sheetGrid);

  // computeGridMinWidth: fixed defaults + the model's minimum + the two fixed tracks + 13 gaps + inline padding
  // 108 + 76 + 168 + 160 + 92 + 92 + 92 + 120 + 64 + 60 + 128 + 112 = 1272; selection 20 + chevron 14 = 34;
  // gaps 13*16 = 208; padding 40 = 1554
  const baseMin = 1272 + 34;
  assert.equal(computeGridMinWidth({}), baseMin + 208 + 40);
  // A manual override replaces the column's default width
  assert.equal(computeGridMinWidth({ provider: 300 }), baseMin - 168 + 300 + 208 + 40);
  // Out-of-range overrides are clamped exactly as the template builder clamps them
  assert.equal(computeGridMinWidth({ provider: 9999 }), baseMin - 168 + 480 + 208 + 40);
  assert.equal(computeGridMinWidth({ model: 600 }), computeGridMinWidth({}));
  // The sheet drops both fixed tracks and the two gaps that separated them from the data.
  assert.equal(computeGridMinWidth({}, REQUEST_GRID_GAP, REQUEST_PAD_INLINE, SHEET_GRID_CHROME), 1272 + 176 + 40);
  assert.ok(computeGridMinWidth({}, 8, 12) < computeGridMinWidth({}, 12, 12));

  // foldRequestColumns: a list too narrow for every column leaves the least-scanned ones out, in order.
  const foldedAt = (width: number | null, widths = {}) => [...foldRequestColumns(width, widths)];
  assert.deepEqual(foldedAt(null), [], 'nothing folds before the list is measured');
  assert.deepEqual(foldedAt(1554), [], 'every column fits at the grid floor');
  assert.deepEqual(foldedAt(2400), []);
  assert.deepEqual(foldedAt(1553), ['client'], 'one pixel short folds the first column only');
  assert.deepEqual(foldedAt(1426), ['client']);
  assert.deepEqual(foldedAt(1425), ['client', 'key']);
  assert.deepEqual(foldedAt(1140), ['client', 'key', 'cache', 'mode'], 'a 1440px window with the rail open keeps the speed');
  assert.deepEqual(foldedAt(1001), ['client', 'key', 'cache', 'mode', 'tps']);
  // A stacked record labels every field, so the card width folds nothing.
  assert.deepEqual(foldedAt(REQUEST_STACK_WIDTH), []);
  assert.deepEqual(foldedAt(400), []);
  // What stays always fits above the stacked width, so the default layout never scrolls sideways.
  const allFolded = foldRequestColumns(REQUEST_STACK_WIDTH + 1);
  assert.ok(computeGridMinWidth({}, 16, 20, undefined, allFolded) <= REQUEST_STACK_WIDTH + 1);
  for (let width = REQUEST_STACK_WIDTH + 1; width <= 1600; width += 1) {
    assert.ok(
      computeGridMinWidth({}, 16, 20, undefined, foldRequestColumns(width)) <= width,
      `the default columns fit a ${width}px list without scrolling sideways`,
    );
  }
  // A width the operator dragged out counts against the room, and folds sooner.
  assert.deepEqual(foldedAt(1500, { provider: 300 }), ['client', 'key']);
  assert.deepEqual(foldedAt(1400, { provider: 300 }), ['client', 'key', 'cache']);
  // The folded columns have no track, and the floor shrinks by their width and gap.
  const foldedGrid = buildGridTemplateColumns({}, undefined, new Set(['client', 'key']));
  const trackCount = (grid: string) => grid.match(/minmax\([^)]*\)|\S+/g)!.length;
  assert.equal(trackCount(foldedGrid), trackCount(defaultGrid) - 2);
  assert.equal(computeGridMinWidth({}, 16, 20, undefined, new Set(['client'])), baseMin + 208 + 40 - 112 - 16);

  // A wide list shares its spare room out instead of giving it all to the model, by the list's width
  // alone: until the model has 120px past its minimum nothing changes, then two thirds of the rest
  // widens the gaps (and keeps edge padding at least as wide as the gap) and one third widens the
  // provider, each up to a maximum, and the model keeps the rest.
  assert.deepEqual(requestSpareRoom(null), { gap: 16, padInline: 20, providerExtra: 0 });
  assert.deepEqual(requestSpareRoom(1554), { gap: 16, padInline: 20, providerExtra: 0 });
  assert.deepEqual(requestSpareRoom(1674), { gap: 16, padInline: 20, providerExtra: 0 });
  assert.deepEqual(requestSpareRoom(1869), { gap: 26, padInline: 26, providerExtra: 65 });
  assert.deepEqual(requestSpareRoom(2400), { gap: 32, padInline: 32, providerExtra: 120 });
  // The provider's share lands on whatever width it has, a dragged one included, capped at maxWidth.
  assert.deepEqual(withSpareRoom({}, { gap: 26, padInline: 26, providerExtra: 65 }), { provider: 168 + 65 });
  assert.deepEqual(withSpareRoom({ provider: 200, time: 110 }, { gap: 26, padInline: 26, providerExtra: 65 }), { provider: 265, time: 110 });
  assert.deepEqual(withSpareRoom({ provider: 420 }, { gap: 32, padInline: 32, providerExtra: 120 }), { provider: 480 });
  // Folding and the grips count the room the row actually has, including widened edge padding.
  const wideFloor = computeGridMinWidth({ provider: 168 + 65 }, 26, 26);
  // The provider's grip moves its own width; the wide list's share stays on top of it.
  assert.deepEqual(requestResizeBounds('provider', {}, new Set(), 1869), { min: 120, max: 168 + 1869 - wideFloor });
  assert.deepEqual(foldedAt(1869, { provider: 168 + 1869 - wideFloor }), []);
  assert.deepEqual(foldedAt(1869, { provider: 168 + 1869 - wideFloor + 1 }), ['client']);

  // Closed selection track inset never disagrees with CSS when gap exceeds the base padding.
  assert.equal(
    computeGridMinWidth({}, 32, 20, { ...LIST_GRID_CHROME, isSelectionClosed: true }),
    computeGridMinWidth({}, 32, 20, { ...LIST_GRID_CHROME, isSelectionClosed: false }) - 20 - 32 + (32 - 20),
  );

  // Provider grip on wide lists has no dead zone above maxWidth - bonus: saturated saved widths
  // start at the effective ceiling so shrinking left moves the rendered column immediately.
  const wideGrip = requestColumnGrip('provider', { provider: 450 }, new Set(), 2200);
  assert.deepEqual(wideGrip, {
    min: 120,
    max: 360,
    start: 360,
    rendered: 480,
    renderedMin: 240,
    renderedMax: 480,
  });
  const wideDefaultGrip = requestColumnGrip('provider', {}, new Set(), 2200);
  assert.deepEqual(wideDefaultGrip, {
    min: 120,
    max: 360,
    start: 168,
    rendered: 288,
    renderedMin: 240,
    renderedMax: 480,
  });

  // Fractional container widths floor available growth so persisting the advertised max never folds a column.
  const fractionalClientBounds = requestResizeBounds('client', {}, new Set(), 1600.5);
  assert.deepEqual(fractionalClientBounds, { min: 80, max: 158 });
  const serializedClient = serializeUsageEventsColumns({ client: fractionalClientBounds.max });
  assert.deepEqual(foldedAt(1600.5, serializedClient), [], 'persisting the fractional-width max keeps Client visible');

  // Grips face the model: a column before it is resized from its right edge, one after it from
  // its left, so the boundary under the pointer is the one that moves. The model has no grip.
  const edges = resolveResizeEdges();
  assert.deepEqual(
    REQUEST_COLUMN_IDS.map((id) => edges.get(id) ?? '-').join(' '),
    'end end end - start start start start start start start start',
  );
  assert.ok(
    [...resolveResizeEdges(REQUEST_COLUMN_IDS, new Set(['model'])).values()].every((edge) => edge === 'end'),
    'with the model hidden the trailing track is the remainder, so every grip is on a right edge',
  );
  const modelFirst = moveRequestColumn(REQUEST_COLUMN_IDS, 'model', 'time', 'before');
  assert.ok([...resolveResizeEdges(modelFirst).values()].every((edge) => edge === 'start'));

  // A grip goes only as far as the row can spare: dragging a column wider takes room from the model
  // down to its minimum and never folds a column, so the row does not reshape itself under a drag.
  assert.deepEqual(requestResizeBounds('provider', {}, new Set(), 1600), { min: 120, max: 168 + 46 });
  assert.deepEqual(requestResizeBounds('tps', {}, new Set(), 1700), { min: 88, max: 140 }, 'capped at the column maximum');
  assert.deepEqual(requestResizeBounds('provider', {}, new Set(), 1554), { min: 120, max: 168 }, 'no room, no growth');
  assert.deepEqual(requestResizeBounds('provider', {}, new Set(), null), { min: 120, max: 480 });
  assert.deepEqual(foldedAt(1600, { provider: 168 + 46 }), [], 'a drag to its limit leaves every column standing');
  const roomAfterFolding = requestResizeBounds('provider', {}, new Set(['client']), 1450);
  assert.deepEqual(roomAfterFolding, { min: 120, max: 168 + 1450 - (1554 - 128) });

  // Column visibility & ordering preference parsing, sanitization, and serialization
  const legacyPref = parseUsageEventsColumnPreference({ provider: 220, latency: 104 });
  assert.deepEqual(legacyPref.widths, { provider: 220, latency: 104 });
  assert.deepEqual(legacyPref.hidden, []);
  assert.equal(legacyPref.order, REQUEST_COLUMN_IDS);
  assert.deepEqual(parseUsageEventsColumnsDoc({ provider: 220 }), { provider: 220 });
  assert.equal(parseUsageEventsColumnsDoc(null), undefined);

  const richPref = parseUsageEventsColumnPreference({
    provider: 260,
    hidden: ['client', 'unknown_col', 'key', 'client'],
    order: ['key', 'time', 'unknown_col', 'key'],
  });
  assert.deepEqual(richPref.widths, { provider: 260 });
  assert.deepEqual(richPref.hidden, ['key', 'client']);
  assert.equal(richPref.order[0], 'key');
  assert.equal(richPref.order[1], 'time');
  assert.equal(richPref.order.length, REQUEST_COLUMNS.length);

  // Hiding every column falls back to showing all columns so the table never renders empty.
  const allHiddenPref = parseUsageEventsColumnPreference({ hidden: [...REQUEST_COLUMN_IDS], provider: 240 });
  assert.deepEqual(allHiddenPref.hidden, []);
  assert.deepEqual(allHiddenPref.widths, { provider: 240 });

  // Serialization omits empty hidden / default order and preserves widths independently.
  assert.deepEqual(serializeUsageEventsColumns({ provider: 240 }, [], REQUEST_COLUMN_IDS), { provider: 240 });
  assert.deepEqual(
    serializeUsageEventsColumns({ provider: 240 }, ['client', 'key'], REQUEST_COLUMN_IDS),
    { provider: 240, hidden: ['key', 'client'] },
  );
  const reorderedIds = moveRequestColumn(REQUEST_COLUMN_IDS, 'cost', 'model', 'after');
  assert.equal(reorderedIds.indexOf('cost'), reorderedIds.indexOf('model') + 1);
  assert.deepEqual(
    serializeUsageEventsColumns({ provider: 240 }, ['client'], reorderedIds),
    { provider: 240, hidden: ['client'], order: [...reorderedIds] },
  );
  // Stepping back to canonical order returns the default reference and omits `order` on serialize.
  const stepped = stepRequestColumn(REQUEST_COLUMN_IDS, 'result', -1);
  assert.equal(stepped[0], 'result');
  assert.equal(stepped[1], 'time');
  assert.equal(stepRequestColumn(stepped, 'result', 1), REQUEST_COLUMN_IDS);

  // At-least-one-visible invariant on visibility toggles.
  const elevenHidden = REQUEST_COLUMN_IDS.filter((id) => id !== 'model');
  assert.equal(canHideRequestColumn(elevenHidden, 'model'), false);
  assert.equal(canHideRequestColumn(elevenHidden, 'time'), true);
  assert.deepEqual(setRequestColumnHidden(elevenHidden, 'model', true), elevenHidden);
  assert.deepEqual(setRequestColumnHidden(elevenHidden, 'time', false), elevenHidden.filter((id) => id !== 'time'));

  // Custom order controls track order in the grid template.
  const customOrderGrid = buildGridTemplateColumns({}, SHEET_GRID_CHROME, new Set(), stepped);
  assert.ok(customOrderGrid.startsWith('76px 108px '));

  // Request-row scalar cells stay on one line and keep CSS/TS layout constants in lockstep.
  const requestListCss = fs.readFileSync(new URL('../../src/features/usage/components/RequestList.css', import.meta.url), 'utf8');
  const usageEventsCss = fs.readFileSync(new URL('../../src/features/usage/UsageEventsPage.css', import.meta.url), 'utf8');
  for (const selector of ['.req-time-text', '.req-tps-val', '.req-latency-val', '.req-ttft-val', '.req-tokens-total', '.req-cost-val', '.req-cache-pill']) {
    const escaped = selector.replace('.', '\\.');
    const block = new RegExp(`${escaped}\\s*\\{([^}]*)\\}`).exec(requestListCss)?.[1] ?? '';
    assert.match(block, /white-space:\s*nowrap;/, `${selector} stays single-line`);
    assert.match(block, /overflow:\s*hidden;/, `${selector} clips within its track`);
  }
  assert.match(requestListCss, /\.req-cache-bullet\s*\{[^}]*flex-shrink:\s*0;/);
  assert.match(usageEventsCss, new RegExp(`--req-grid-gap:\\s*${REQUEST_GRID_GAP}px;`));
  assert.match(usageEventsCss, new RegExp(`--req-pad-inline:\\s*${REQUEST_PAD_INLINE}px;`));
  assert.match(usageEventsCss, new RegExp(`--req-min-width:\\s*${computeGridMinWidth({})}px;`));

  // User-hidden columns compose with automatic width folding without mutating user choices.
  assert.deepEqual(
    [...foldRequestColumns(1300, {}, new Set(['tokens', 'latency', 'cost']))],
    [],
    'hiding wide columns frees enough room so foldable columns unfold automatically',
  );
  assert.deepEqual(
    [...foldRequestColumns(1250, {}, new Set(['client']))],
    ['key', 'cache'],
    'auto-folding skips columns already hidden by the user',
  );
  assert.deepEqual(
    [...foldRequestColumns(REQUEST_STACK_WIDTH + 1, { client: 320 }, new Set(REQUEST_COLUMN_IDS.filter((id) => id !== 'client')))],
    [],
    'auto-folding never folds the last remaining visible column',
  );

  // Dynamic seam calculation adapts to hidden and reordered columns.
  assert.deepEqual(resolveSeamColumns(), ['model', 'key']);
  assert.deepEqual(resolveSeamColumns(new Set(['key'])), ['model', 'client']);
  assert.deepEqual(resolveSeamColumns(new Set(['provider'])), ['key']);
  assert.deepEqual(resolveSeamColumns(new Set(), moveRequestColumn(REQUEST_COLUMN_IDS, 'key', 'time', 'before')), ['model', 'client']);
  assert.deepEqual(resolveSeamColumns(new Set(), moveRequestColumn(REQUEST_COLUMN_IDS, 'model', 'provider', 'before')), ['provider', 'key']);



  // successRateTone: the console's one published band, read by every surface that shows a success
  // rate - the dashboard's request tile and its provider rows. Three fixed colours, so the same rate
  // cannot be green in one place and amber in another.
  assert.equal(successRateTone(null), 'neutral', 'a null rate carries no verdict');
  assert.equal(successRateTone(undefined), 'neutral', 'a missing rate carries no verdict');
  assert.equal(successRateTone(Number.NaN), 'neutral', 'an unreadable rate carries no verdict');
  assert.equal(successRateTone(Number.POSITIVE_INFINITY), 'neutral', 'an infinite rate carries no verdict');
  // The healthy boundary, and both sides of it.
  assert.equal(
    successRateTone(SUCCESS_RATE_HEALTHY_PERCENT),
    'success',
    'the healthy boundary itself is green',
  );
  assert.equal(successRateTone(SUCCESS_RATE_HEALTHY_PERCENT + 0.01), 'success', 'just above healthy');
  assert.equal(successRateTone(100), 'success', 'a clean window is green');
  assert.equal(successRateTone(99.99), 'success', 'routine upstream noise stays green');
  assert.equal(
    successRateTone(SUCCESS_RATE_HEALTHY_PERCENT - 0.01),
    'warn',
    'just below the healthy boundary is amber',
  );
  // The degraded boundary, and both sides of it.
  assert.equal(
    successRateTone(SUCCESS_RATE_DEGRADED_PERCENT),
    'warn',
    'the degraded boundary itself is amber',
  );
  assert.equal(
    successRateTone(SUCCESS_RATE_DEGRADED_PERCENT - 0.01),
    'danger',
    'just below the degraded boundary is red',
  );
  assert.equal(successRateTone(0), 'danger', 'a measured total outage is red, not neutral');
  // A measured zero is an outage; an absent rate is not a measurement at all. They must not paint
  // the same colour, which is what defaulting the rate to zero would do.
  assert.notEqual(successRateTone(0), successRateTone(null), 'an outage is not the same as no traffic');
  // The bands are ordered, so a rate can never fall through the scale.
  assert.ok(
    SUCCESS_RATE_HEALTHY_PERCENT > SUCCESS_RATE_DEGRADED_PERCENT &&
      SUCCESS_RATE_DEGRADED_PERCENT > 0,
    'the healthy band sits above the degraded band',
  );

  // The duration ramp is continuous, so it answers "how far along" rather than "which band".
  for (const value of [null, undefined, Number.NaN, Number.NEGATIVE_INFINITY, -1]) {
    assert.equal(durationScalePosition(value), null, `${value} is not a duration reading`);
    assert.equal(durationScaleMix(value), null, `${value} has no ramp to sit on`);
  }
  assert.equal(durationScalePosition(0), 0, 'an instant is the green end, not an absent reading');
  assert.equal(durationScalePosition(DURATION_SCALE_MAX_MS), 1, 'a minute reaches the orange end');
  assert.equal(durationScalePosition(DURATION_SCALE_MAX_MS * 100), 1, 'past a minute the ramp has nothing left to say');
  // A non-finite duration is a broken reading rather than a slow one, so it keeps the plain ink.
  assert.equal(durationScalePosition(Number.POSITIVE_INFINITY), null, 'an unreadable duration has no position');
  // Continuous: every reading in what used to be the green band now differs from its neighbour.
  assert.notEqual(durationScalePosition(1_000), durationScalePosition(14_999), 'duration is not banded');
  assert.ok(durationScalePosition(15_000)! > durationScalePosition(14_999)!, 'the ramp never reverses');
  assert.deepEqual(
    durationScaleMix(0),
    { from: 'var(--timing-green)', to: 'var(--timing-orange)', fromShare: '100%' },
    'an instant is entirely the green stop',
  );
  assert.equal(durationScaleMix(30_000)?.fromShare, '50%', 'half a minute is halfway between the stops');
  assert.equal(durationScaleMix(DURATION_SCALE_MAX_MS)?.fromShare, '0%', 'a minute is entirely the orange stop');
  assert.notEqual(durationScaleMix(0)?.from, durationScaleMix(0)?.to, 'the ramp is not one colour');

  // Both ramps share one mixer, so the cache rate's arithmetic and the duration's cannot drift apart.
  assert.deepEqual(twoStopMix('a', 'b', 0), { from: 'a', to: 'b', fromShare: '100%' });
  assert.deepEqual(twoStopMix('a', 'b', 1), { from: 'a', to: 'b', fromShare: '0%' });
  assert.deepEqual(twoStopMix('a', 'b', 0.375), { from: 'a', to: 'b', fromShare: '62.5%' });
  assert.deepEqual(twoStopMix('a', 'b', -1), twoStopMix('a', 'b', 0), 'a position below the scale clamps to its low end');
  assert.deepEqual(twoStopMix('a', 'b', 2), twoStopMix('a', 'b', 1), 'a position above the scale clamps to its high end');
  assert.deepEqual(twoStopMix('a', 'b', Number.NaN), twoStopMix('a', 'b', 0), 'a broken reading sits at the low end');
});

test('a recorded protocol keeps its own mark while archived API-key connections retain theirs', () => {
  const customIcon = 'custom:0123456789abcdef0123456789abcdef';
  const providerKey = 'openai-compatible-subq ai';
  const { archive, credentials, configuredProviders } = getIdentityDirectoryProjection({
    providers: [],
    credentials: [],
    plugins: [],
    provider_icons: {},
    archived_credentials: [
      { auth_index: 'subq-key', kind: 'apikey', provider_key: 'codex', provider_family: 'codex', provider_name: 'SubQ AI', icon_id: customIcon },
      { auth_index: 'deepseek-key', kind: 'apikey', provider_key: 'codex', provider_family: 'codex', provider_name: 'DeepSeek', icon_id: 'DeepSeek' },
    ],
    archived_providers: [
      { provider_key: providerKey, kind: 'ai_provider', name: 'SubQ AI', family: 'openai-compatibility', icon_id: customIcon },
    ],
    catalog_status: { providers_known: true, credentials_known: true, plugins_known: true },
  });
  const mark = (record: Pick<UsageEvent, 'provider'> & Partial<UsageEvent>) =>
    resolveProviderInfo(record as UsageEvent, credentials, {}, configuredProviders, {}, false, undefined, undefined, archive).iconId;

  assert.equal(mark({ provider: 'codex' }), 'Codex', 'a provider facet has no credential index');
  assert.equal(mark({ provider: 'codex', auth_index: 'subq-key', auth_type: 'apikey' }), customIcon);
  assert.equal(mark({ provider: 'codex', auth_index: 'deepseek-key', auth_type: 'apikey' }), 'DeepSeek');
  assert.equal(mark({ provider: providerKey }), customIcon, 'a provider snapshot names the archived connection');
});

test('archived providers and credentials preserve names, custom marks, portals, and key masks after deletion', async () => {
  const archivedCredentials = [
    {
      auth_index: 'aaaa1111bbbb2222',
      kind: 'oauth' as const,
      provider_key: 'qoder',
      oauth_provider: 'qoder-cn',
      provider_family: 'qoder',
      file_name: 'codex-ar•••r@example.org.json',
      display_name: 'CN Seat',
      masked_account: 'ar•••r@example.org',
    },
    {
      auth_index: 'idx-inception-v1',
      kind: 'apikey' as const,
      provider_key: 'openai-compatible-inception',
      provider_family: 'openai-compatibility',
      provider_name: 'Inception',
      upstream_name: 'inception',
      base_url: 'https://api.inceptionlabs.ai/v1',
      icon_id: 'custom:inc-mark',
      key_mask: 'sk-incep••••••••mega',
    },
  ];
  const archivedProviders = new Map([
    [
      'openai-compatible-inception',
      {
        provider_key: 'openai-compatible-inception',
        kind: 'ai_provider' as const,
        name: 'Inception',
        upstream_name: 'inception',
        family: 'openai-compatibility',
        base_url: 'https://api.inceptionlabs.ai/v1',
        icon_id: 'custom:inc-mark',
      },
    ],
  ]);
  const archive = {
    archivedCredentials: new Map(archivedCredentials.map((item) => [item.auth_index, item])),
    archivedProviders,
    archivedProviderIcons: new Map([['openai-compatible-inception', 'custom:inc-mark']]),
  };

  // Live catalogs are empty (both the provider and OAuth credential were deleted).
  const credentials = indexCredentialFiles([], archivedCredentials);
  const pluginLogos = { 'qoder-cn': 'data:image/svg+xml,%3Csvg%20id%3D%22qoder-cn%22/%3E' };
  const pluginTitles = new Map([['qoder-cn', 'Qoder CN']]);
  const multiPortalKeys = new Set(['qoder', 'qoder-cn']);

  const deletedCompatEvent = {
    provider: 'openai-compatible-inception',
    auth_type: 'apikey',
    auth_index: 'idx-inception-v1',
  } as UsageEvent;

  const compatResolved = resolveProviderInfo(
    deletedCompatEvent,
    credentials,
    {},
    [],
    pluginLogos,
    false,
    pluginTitles,
    multiPortalKeys,
    archive,
  );
  assert.equal(compatResolved.title, 'Inception', 'deleted OpenAI-compatible provider resolves custom name instead of openai-compatible-inception');
  assert.equal(compatResolved.iconId, 'custom:inc-mark', 'deleted OpenAI-compatible provider retains its custom icon');
  assert.equal(compatResolved.credential, 'sk-incep••••••••mega');

  const routingTarget = targetIdentity(deletedCompatEvent, {
    credentials,
    providerIcons: {},
    configuredProviders: [],
    pluginLogos,
    pluginTitles,
    multiPortalKeys,
    archive,
  });
  assert.equal(routingTarget.title, 'Inception');
  assert.equal(routingTarget.credential, 'sk-incep••••••••mega');
  assert.equal(routingTarget.iconId, 'custom:inc-mark');

  const nameResolver = createProviderNameResolver([], pluginTitles, archivedProviders);
  assert.equal(nameResolver('openai-compatible-inception'), 'Inception');

  const deletedOAuthEvent = {
    provider: 'qoder',
    auth_type: 'oauth',
    auth_index: 'aaaa1111bbbb2222',
  } as UsageEvent;
  const oauthResolved = resolveProviderInfo(
    deletedOAuthEvent,
    credentials,
    {},
    [],
    pluginLogos,
    false,
    pluginTitles,
    multiPortalKeys,
    archive,
  );
  assert.equal(oauthResolved.isOAuth, true);
  assert.equal(oauthResolved.title, 'Qoder CN', 'deleted OAuth credential retains its portal title');
  assert.equal(oauthResolved.credential, 'CN Seat', 'deleted OAuth credential retains operator display name instead of hex auth_index');
  assert.equal(oauthResolved.logo, 'data:image/svg+xml,%3Csvg%20id%3D%22qoder-cn%22/%3E');

  // Historical event.resource_name carrying an unmasked account or project ID must still be masked
  // through the archived entry (including when provider mismatches drop attribution).
  const unnamedArchived = indexCredentialFiles([], [
    {
      auth_index: 'aaaa1111bbbb2222',
      kind: 'oauth',
      provider_key: 'codex',
      provider_family: 'codex',
      file_name: 'codex-ar•••r@example.org.json',
      masked_account: 'ar•••r@example.org',
    },
    {
      auth_index: 'auth-vertex-del',
      kind: 'oauth',
      provider_key: 'vertex',
      provider_family: 'vertex',
      file_name: 'vertex-acm•••od.json',
      masked_account: 'ru•••r@acme-prod.iam.gserviceaccount.com',
    },
  ]);
  assert.deepEqual(
    resolveCredential(
      { provider: 'codex', auth_index: 'aaaa1111bbbb2222', resource_name: 'codex-architect.operator@example.org.json' } as UsageEvent,
      unnamedArchived,
    ),
    {
      name: 'codex-architect.operator@example.org.json',
      displayName: 'ar•••r@example.org',
      kind: 'resource',
    },
  );
  assert.equal(
    resolveCredential(
      { provider: 'claude', auth_index: 'aaaa1111bbbb2222', resource_name: 'codex-architect.operator@example.org.json' } as UsageEvent,
      unnamedArchived,
    ).displayName,
    'codex-ar•••r@example.org.json',
    'a provider mismatch on an archived credential still masks historical resource_name',
  );
  assert.equal(
    resolveCredential(
      { provider: 'claude', auth_index: 'auth-vertex-del', resource_name: 'vertex-acme-prod.json' } as UsageEvent,
      unnamedArchived,
    ).displayName,
    'vertex-acm•••od.json',
    'archived project-ID filename template masks non-email historical resource_name',
  );
  assert.equal(
    resolveCredential(
      { provider: 'claude', auth_index: 'aaaa1111bbbb2222', resource_name: 'seat alice!@example.org' } as UsageEvent,
      unnamedArchived,
    ).displayName,
    'seat al•••!@example.org',
    'RFC 5322 punctuation in local parts is masked in fallback labels',
  );

  // Two deleted credentials sharing the same masked_account and lacking file_name keep distinct bucket identities.
  const sameMaskArchived = indexCredentialFiles([], [
    { auth_index: 'idx-seat-a', kind: 'oauth', provider_key: 'codex', masked_account: 'al•••e@acme.test' },
    { auth_index: 'idx-seat-b', kind: 'oauth', provider_key: 'codex', masked_account: 'al•••e@acme.test' },
  ]);
  const seatA = resolveCredential({ provider: 'codex', auth_index: 'idx-seat-a' } as UsageEvent, sameMaskArchived);
  const seatB = resolveCredential({ provider: 'codex', auth_index: 'idx-seat-b' } as UsageEvent, sameMaskArchived);
  assert.notEqual(seatA.name, seatB.name, 'distinct deleted credentials keep distinct bucket keys');
  assert.equal(seatA.displayName, 'al•••e@acme.test');
  assert.equal(seatB.displayName, 'al•••e@acme.test');

  // Ambiguous live configured providers must never fall back to an unambiguous archived record.
  const conflictingLiveProviders = [
    { id: 'openai-compat-0', name: 'Live One', auth_indexes: ['idx-inception-v1'] },
    { id: 'openai-compat-1', name: 'Live Two', auth_indexes: ['idx-inception-v1'] },
  ];
  const conflictedResolved = resolveProviderInfo(
    deletedCompatEvent,
    credentials,
    {},
    conflictingLiveProviders,
    pluginLogos,
    false,
    pluginTitles,
    multiPortalKeys,
    archive,
  );
  assert.equal(conflictedResolved.title, 'openai-compatible-inception');
  assert.notEqual(conflictedResolved.iconId, 'custom:inc-mark', 'conflicting live providers must not borrow archived custom artwork');

  // Merged plugin logos preserve a null prototype so keys like "constructor" remain usable.
  const { buildMergedPluginLogos } = await import('../../src/shared/hooks/useIdentityDirectory.ts');
  const logosDict = buildMergedPluginLogos({
    providers: [],
    credentials: [],
    plugins: [],
    provider_icons: {},
    archived_credentials: [],
    archived_providers: [
      {
        provider_key: 'constructor',
        kind: 'oauth_plugin',
        logo: 'data:image/svg+xml,%3Csvg/%3E',
      },
    ],
    catalog_status: { providers_known: true, credentials_known: true, plugins_known: true },
  });
  assert.equal(Object.getPrototypeOf(logosDict), null);
  assert.equal(logosDict['constructor'], 'data:image/svg+xml,%3Csvg/%3E');
});

test('file-backed API-key plugin credentials keep isOAuth false while resolving profile, title, and mark', () => {
  const zaiLogo = 'https://cdn.example.test/zai.svg';
  const zaiCnLogo = 'https://cdn.example.test/zai-cn.svg';
  const plugins = [{
    id: 'zai',
    configured: true,
    registered: true,
    enabled: true,
    effective_enabled: true,
    supports_oauth: true,
    oauth_providers: ['zai', 'zai-cn'],
    logo: zaiLogo,
    metadata: { name: 'Z.ai Suite' },
    oauth_provider_entries: [
      { identifier: 'zai', name: 'Z.ai', logo: zaiLogo },
      { identifier: 'zai-cn', name: 'Z.ai CN', logo: zaiCnLogo },
    ],
    config_fields: [],
  }];
  const pluginLogos = pluginOAuthProviderLogos(plugins);
  const pluginTitles = pluginOAuthProviderTitles(plugins);
  const multiPortalKeys = pluginMultiPortalKeys(plugins);
  const files = [
    { name: 'zai-work.json', auth_index: 'idx-zai-work', provider: 'zai', type: 'zai', display_name: 'Work Plan' },
    { name: 'zai-personal.json', auth_index: 'idx-zai-personal', provider: 'zai', type: 'apikey' },
    { name: 'zai-cn.json', auth_index: 'idx-zai-cn', provider: 'zai', type: 'zai', oauth_provider: 'zai-cn', display_name: 'CN Plan' },
    { name: 'config-runtime.json', auth_index: 'idx-runtime', provider: 'zai', type: 'zai', runtime_only: true },
  ];
  const archived = [
    {
      auth_index: 'idx-zai-deleted-named',
      kind: 'oauth' as const,
      provider_key: 'zai',
      provider_family: 'zai',
      file_name: 'zai-retired.json',
      display_name: 'Retired Plan',
    },
    {
      auth_index: 'idx-zai-deleted-unnamed',
      kind: 'oauth' as const,
      provider_key: 'zai',
      provider_family: 'zai',
      file_name: 'zai-legacy.json',
    },
  ];
  const credentials = indexCredentialFiles(files, archived);
  const resolve = (
    event: Partial<UsageEvent>,
    configuredProviders: { id: string; name: string; family?: string; auth_index?: string; auth_indexes?: string[] }[] = [],
  ) => resolveProviderInfo(
    event as UsageEvent,
    credentials,
    {},
    configuredProviders,
    pluginLogos,
    false,
    pluginTitles,
    multiPortalKeys,
  );

  // Live file-backed API-key plugin credential on CPA v8.1.25+ (`auth_type: "apikey"`).
  const named = resolve({ provider: 'zai', auth_type: 'apikey', auth_index: 'idx-zai-work', source: 'zai-work.json' });
  assert.equal(named.isOAuth, false);
  assert.equal(named.isFileCredential, true);
  assert.equal(named.title, 'Z.ai');
  assert.equal(named.credential, 'Work Plan');
  assert.equal(named.logo, zaiLogo);
  assert.equal(named.authFile, 'Work Plan');

  // Unnamed auth file with `type: "apikey"` still matches provider and falls back to file name.
  const unnamed = resolve({ provider: 'zai', auth_type: 'api_key', auth_index: 'idx-zai-personal' });
  assert.equal(unnamed.isOAuth, false);
  assert.equal(unnamed.isFileCredential, true);
  assert.equal(unnamed.title, 'Z.ai');
  assert.equal(unnamed.credential, 'zai-personal.json');
  assert.equal(unnamed.logo, zaiLogo);

  // Explicit `auth_type: "apikey"` stays non-OAuth even when the auth file names a portal.
  const portal = resolve({ provider: 'zai', auth_type: 'apikey', auth_index: 'idx-zai-cn' });
  assert.equal(portal.isOAuth, false);
  assert.equal(portal.isFileCredential, true);
  assert.equal(portal.title, 'Z.ai CN');
  assert.equal(portal.credential, 'CN Plan');
  assert.equal(portal.logo, zaiCnLogo);

  // Credential facet lookups omit `auth_type` and still resolve the file-backed brand mark.
  const facet = resolve({ provider: 'zai', auth_index: 'idx-zai-work' });
  assert.equal(facet.isOAuth, false);
  assert.equal(facet.isFileCredential, true);
  assert.equal(facet.logo, zaiLogo);
  assert.equal(facet.title, 'Z.ai');

  // Deleted (archived) file-backed API-key credentials keep `isOAuth: false` and retain labels/filenames.
  const deletedNamed = resolve({ provider: 'zai', auth_type: 'apikey', auth_index: 'idx-zai-deleted-named' });
  assert.equal(deletedNamed.isOAuth, false);
  assert.equal(deletedNamed.isFileCredential, true);
  assert.equal(deletedNamed.title, 'Z.ai');
  assert.equal(deletedNamed.credential, 'Retired Plan');
  assert.equal(deletedNamed.logo, zaiLogo);

  const deletedUnnamed = resolve({ provider: 'zai', auth_type: 'apikey', auth_index: 'idx-zai-deleted-unnamed' });
  assert.equal(deletedUnnamed.isOAuth, false);
  assert.equal(deletedUnnamed.isFileCredential, true);
  assert.equal(deletedUnnamed.title, 'Z.ai');
  assert.equal(deletedUnnamed.credential, 'zai-legacy.json');

  // Live configured provider claims and ambiguous live claims still take precedence over auth files.
  const claimed = resolve(
    { provider: 'zai', auth_type: 'apikey', auth_index: 'idx-zai-work' },
    [{ id: 'zai-0', name: 'Configured Z.ai', family: 'zai', auth_indexes: ['idx-zai-work'] }],
  );
  assert.equal(claimed.isOAuth, false);
  assert.equal(claimed.isFileCredential, undefined);
  assert.equal(claimed.title, 'Configured Z.ai');
  assert.equal(claimed.credential, undefined);

  const ambiguous = resolve(
    { provider: 'zai', auth_type: 'apikey', auth_index: 'idx-zai-work' },
    [
      { id: 'zai-0', name: 'Configured A', family: 'zai', auth_indexes: ['idx-zai-work'] },
      { id: 'zai-1', name: 'Configured B', family: 'zai', auth_indexes: ['idx-zai-work'] },
    ],
  );
  assert.equal(ambiguous.isOAuth, false);
  assert.equal(ambiguous.isFileCredential, undefined);
  assert.equal(ambiguous.title, 'zai');
  assert.equal(ambiguous.credential, undefined);

  // Runtime-only synthetic credential entries never pretend to be file-backed profiles.
  const runtimeOnly = resolve({ provider: 'zai', auth_type: 'apikey', auth_index: 'idx-runtime' });
  assert.equal(runtimeOnly.isOAuth, false);
  assert.equal(runtimeOnly.isFileCredential, undefined);
  assert.equal(runtimeOnly.title, 'zai');
  assert.equal(runtimeOnly.credential, undefined);

  // While the configured provider catalog is unsettled, a non-OAuth matched auth file keeps
  // isIdentityUnknown true until configuredProviders proves no config.yaml entry claims it.
  assert.equal(named.isIdentityUnknown, false);
  const unsettledFile = resolveProviderInfo(
    { provider: 'zai', auth_type: 'apikey', auth_index: 'idx-zai-work', source: 'zai-work.json' } as UsageEvent,
    credentials,
    {},
    [],
    pluginLogos,
    true,
    pluginTitles,
    multiPortalKeys,
  );
  assert.equal(unsettledFile.isOAuth, false);
  assert.equal(unsettledFile.isFileCredential, true);
  assert.equal(unsettledFile.isIdentityUnknown, true);
  assert.equal(unsettledFile.title, 'Z.ai');
  assert.equal(unsettledFile.credential, 'Work Plan');

  // Live routing agrees with the request row for file-backed API-key plugin credentials.
  const routing = targetIdentity(
    { provider: 'zai', auth_type: 'apikey', auth_index: 'idx-zai-work' } as UsageEvent,
    { credentials, providerIcons: {}, configuredProviders: [], pluginLogos, pluginTitles, multiPortalKeys },
  );
  assert.equal(routing.title, 'Z.ai');
  assert.equal(routing.credential, 'Work Plan');
  assert.equal(routing.logo, zaiLogo);

  // When an older record's resource_name differs from a newly renamed live file at the same
  // auth_index, resolveProviderInfo preserves resolveCredential's guard instead of adopting
  // the new file's display_name or email/project_id account identity.
  const renamedWithAccount = indexCredentialFiles([
    { name: 'zai-work.json', auth_index: 'idx-zai-work', type: 'apikey', display_name: 'Work Plan', email: 'new@example.com' },
  ]);
  const renamedFile = resolveProviderInfo(
    { provider: 'zai', auth_type: 'apikey', auth_index: 'idx-zai-work', resource_name: 'zai-history.json' } as UsageEvent,
    renamedWithAccount,
    {},
    [],
    pluginLogos,
    false,
    pluginTitles,
    multiPortalKeys,
  );
  assert.equal(renamedFile.isOAuth, false);
  assert.equal(renamedFile.isFileCredential, true);
  assert.equal(renamedFile.title, 'Z.ai');
  assert.equal(renamedFile.credential, 'zai-history.json');
  assert.equal(renamedFile.accountIdentity, undefined);

  // Matching resource_name and absent resource_name still retain accountIdentity.
  const matchedResource = resolveProviderInfo(
    { provider: 'zai', auth_type: 'apikey', auth_index: 'idx-zai-work', resource_name: 'zai-work.json' } as UsageEvent,
    renamedWithAccount,
    {},
    [],
    pluginLogos,
    false,
    pluginTitles,
    multiPortalKeys,
  );
  assert.equal(matchedResource.accountIdentity, 'new@example.com');
  const absentResource = resolveProviderInfo(
    { provider: 'zai', auth_type: 'apikey', auth_index: 'idx-zai-work' } as UsageEvent,
    renamedWithAccount,
    {},
    [],
    pluginLogos,
    false,
    pluginTitles,
    multiPortalKeys,
  );
  assert.equal(absentResource.accountIdentity, 'new@example.com');
});

test('account_id query params round-trip cleanly and facets validation requires account_ids', () => {
  const params = new URLSearchParams('preset=24h&account_id=acct-prod&account_id=acct-staging');
  const query = readEventQuery(params);
  assert.deepEqual(query.filters?.account_id, ['acct-prod', 'acct-staging']);
  const wire = usageEventParams(query);
  assert.equal(wire.includes('account_id=acct-prod'), true);
  assert.equal(wire.includes('account_id=acct-staging'), true);

  const completeFacets = Object.fromEntries(USAGE_FACET_KEYS.map((key) => [key, []]));
  assert.equal(isUsageFacetsResponse({ window: { from: 0, to: 1, bucket_ms: 1 }, facets: completeFacets }), true);
  const { account_ids: _omitted, ...missingAccountIDs } = completeFacets;
  assert.equal(isUsageFacetsResponse({ window: { from: 0, to: 1, bucket_ms: 1 }, facets: missingAccountIDs }), false);

  // Supplementary Unicode code points count as 1 character each (matching Go's 256-rune limit),
  // not 2 UTF-16 code units.
  const supplementary129 = '😀'.repeat(129); // 258 UTF-16 code units, 129 Unicode code points
  const supplementary257 = '😀'.repeat(257);
  assert.deepEqual(rejectedEventParams(new URLSearchParams([['account_id', supplementary129]])), []);
  assert.deepEqual(rejectedEventParams(new URLSearchParams([['account_id', supplementary257]])), ['account_id']);

  // Regex filters validate only the pattern after the first colon against Go's 256-byte limit,
  // trimming the complete parameter first (matching readEventQuery) while keeping leading pattern spaces.
  assert.deepEqual(rejectedEventParams(new URLSearchParams([['regex', `model:${'a'.repeat(256)}`]])), []);
  assert.deepEqual(rejectedEventParams(new URLSearchParams([['regex', `model:${'a'.repeat(250)}${' '.repeat(7)}`]])), []);
  assert.deepEqual(rejectedEventParams(new URLSearchParams([['regex', ` model: ${'a'.repeat(255)} `]])), []);
  assert.deepEqual(rejectedEventParams(new URLSearchParams([['regex', `model:${'a'.repeat(257)}`]])), ['regex']);
  assert.deepEqual(rejectedEventParams(new URLSearchParams([['regex', `model:${'😀'.repeat(64)}`]])), []);
  assert.deepEqual(rejectedEventParams(new URLSearchParams([['regex', `model:${'😀'.repeat(100)}`]])), ['regex']);
  assert.deepEqual(rejectedEventParams(new URLSearchParams([['regex', 'unknown:abc']])), ['regex']);
});
