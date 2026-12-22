/**
 * Logic-level tests for API Connections helpers and their shared contracts.
 */
import assert from 'node:assert/strict';
import { QueryClient } from '@tanstack/react-query';
import { QUERY_KEYS } from '../../src/shared/api/queryKeys.ts';
import { filterModelOptions, modelOptionsFor, modelsToAdd } from '../../src/shared/utils/modelOptions.ts';
import { isSafeExternalURL, safeExternalURL } from '../../src/shared/utils/externalUrl.ts';
import { parseProviderID, providerStatusPayload, FAMILY_BY_PROVIDER_ID_PREFIX } from '../../src/shared/types/providerId.ts';
import { PROVIDER_FAMILIES, lookupProviderFamily, matchProviderFamily } from '../../src/shared/types/providerFamilies.ts';
import {
  providerIconIdPrefix,
  resolveProviderIcon,
  shiftProviderIconsAfterDelete,
} from '../../src/shared/types/providerIcons.ts';
import {
  DEFAULT_API_CONNECTION_FILTERS,
  findAddressedConnection,
  matchesApiConnectionSearch,
  needsAttention,
  apiConnectionAccountIDs,
  apiConnectionKeyAccountItems,
  editKeyAccountId,
  transitionKeysAccountIDForFamily,
  resolveProviderAccountIdEdit,
  resolveKeyAccountIdEdit,
  apiConnectionHealth,
  apiConnectionCallPoints,
  apiConnectionTrafficById,
  summarizeApiConnections,
  totalApiConnectionTraffic,
  sortApiConnections,
  parseApiConnectionListView,
  DEFAULT_API_CONNECTION_LIST_VIEW,
} from '../../src/features/apiConnections/components/apiConnectionOverview.ts';
import {
  isOpenCodeEndpoint,
  openCodeSessionState,
  withOpenCodeSessionHeader,
} from '../../src/features/apiConnections/components/opencodeSession.ts';
import {
  isOfficialProviderEndpoint,
  recognizeOfficialProvider,
} from '../../src/shared/types/knownProviders.ts';
import {
  balanceKeyEdit,
  buildApiConnectionKeyReadout,
  formatBalanceObservedTime,
  filterEnabledConnectionBalances,
  isStoredConnectionDisabled,
  mergeApiConnectionBalancesResponse,
  summarizeBalanceRefresh,
  summarizeApiConnectionBalanceBadge,
  updateApiConnectionBalancesCache,
} from '../../src/features/apiConnections/components/apiConnectionBalances.ts';
import enProviders from '../../src/shared/i18n/locales/en/apiConnections.ts';
import type { FormHeaderItem } from '../../src/features/apiConnections/components/apiConnectionModels.ts';
import type { ProviderBalanceItem, ProviderBalancesResponse, ProviderItem } from '../../src/shared/types/providers.ts';
import { movedPin } from '../../src/features/apiConnections/components/useApiConnectionBalancePins.ts';
import { buildBehavior, EMPTY_BEHAVIOR_DRAFT } from '../../src/features/apiConnections/components/runtimePolicy.ts';
import { applyAuthoritativeSafeSnapshot } from '../../src/shared/hooks/useEventSource.ts';
import { reconcilePreferenceKeys } from '../../src/shared/hooks/usePreference.ts';
import { createRouteScopedQueryClient } from '../../src/shared/utils/progressSources.ts';
import { api } from '../../src/shared/api/client.ts';
import { test } from 'vitest';
import { deepSeekPricingPeriod } from '../../src/features/apiConnections/components/deepSeekPricingPeriod.ts';

test('API Connections helpers', () => {
  // ---- provider ids: the list's key is not the API's family name ----

  // The OpenAI-compatible family is abbreviated in the list id but spelled out on
  // the wire. Forwarding the abbreviation would make the enable/disable toggle fail
  // for exactly that family while working for the other three, which is the kind of
  // asymmetry a click-through would not notice.
  assert.deepEqual(parseProviderID('openai-compat-0'), { family: 'openai-compatibility', index: 0 });
  assert.deepEqual(parseProviderID('openai-compat-12'), { family: 'openai-compatibility', index: 12 });
  assert.deepEqual(parseProviderID('codex-3'), { family: 'codex', index: 3 });
  assert.deepEqual(parseProviderID('claude-1'), { family: 'claude', index: 1 });
  assert.deepEqual(parseProviderID('gemini-0'), { family: 'gemini', index: 0 });
  assert.deepEqual(parseProviderID('meta-0'), { family: 'meta', index: 0 });
  assert.deepEqual(parseProviderID('xai-2'), { family: 'xai', index: 2 });
  assert.deepEqual(parseProviderID('vertex-0'), { family: 'vertex', index: 0 });
  assert.deepEqual(parseProviderID('interactions-1'), { family: 'interactions', index: 1 });
  assert.notEqual(
    FAMILY_BY_PROVIDER_ID_PREFIX['openai-compat'],
    'openai-compat',
    'the wire family must not be the list abbreviation',
  );

  // Anything unaddressable is refused rather than sent to an endpoint that would
  // reject it as an unsupported family.
  for (const bad of ['', '-1', 'openai-compat', 'openai-compat-', 'openai-compat-abc', 'openai-compat-1.5', 'nonsense-0', 'openai-compat--1']) {
    assert.equal(parseProviderID(bad), undefined, `${bad} must not parse`);
  }



  // ---- the enabled/disabled inversion ----

  // The control reasons in "is this provider on" and the endpoint takes the
  // opposite field. Getting this backwards inverts every toggle - switching a
  // provider off asks for it on, and the request succeeds while doing the reverse
  // of what was clicked - so the conversion is pinned rather than left inline.
  assert.deepEqual(providerStatusPayload('codex-0', true), {
    family: 'codex',
    index: 0,
    disabled: false,
  });
  assert.deepEqual(providerStatusPayload('codex-0', false), {
    family: 'codex',
    index: 0,
    disabled: true,
  });
  assert.deepEqual(providerStatusPayload('openai-compat-2', false), {
    family: 'openai-compatibility',
    index: 2,
    disabled: true,
  });

  // Switching a provider off must never ask for it to be switched on.
  assert.equal(providerStatusPayload('claude-1', false)?.disabled, true, 'enabled=false means disabled=true');
  assert.equal(providerStatusPayload('claude-1', true)?.disabled, false, 'enabled=true means disabled=false');
  assert.deepEqual(providerStatusPayload('meta-2', false), {
    family: 'meta',
    index: 2,
    disabled: true,
  });

  // An unaddressable id produces no request at all, rather than one against index
  // zero of a family nobody named.
  for (const bad of ['', 'openai-compat-', 'nonsense-0', 'codex-abc']) {
    assert.equal(providerStatusPayload(bad, true), undefined, `${bad} must not produce a payload`);
  }



  // ---- connection website: only a URL that can safely be an href ----

  // The scheme is the security boundary. A javascript: or data: URL rendered into
  // an href executes with the session's authority, so it must never be accepted.
  for (const unsafe of [
    'javascript:alert(1)',
    'JavaScript:alert(1)',
    ' javascript:alert(1) ',
    'data:text/html,<script>alert(1)</script>',
    'vbscript:msgbox(1)',
    'file:///etc/passwd',
    'ftp://example.test',
    'chrome://settings',
  ]) {
    assert.equal(isSafeExternalURL(unsafe), false, `${unsafe} must be refused`);
    assert.equal(safeExternalURL(unsafe), undefined, `${unsafe} must not become an href`);
  }

  // A scheme-relative or relative value would silently point at this console
  // instead of at the provider, so it is refused rather than resolved.
  for (const relative of ['//example.test', '/path', 'example.test', 'www.example.test', '?q=1', '#top']) {
    assert.equal(isSafeExternalURL(relative), false, `${relative} must be refused`);
  }

  // Absent is not an error, it is "no website": the row renders plain text.
  for (const empty of ['', '   ', null, undefined]) {
    assert.equal(isSafeExternalURL(empty), false);
    assert.equal(safeExternalURL(empty), undefined);
  }

  for (const safe of [
    'http://example.test',
    'https://example.test',
    'https://example.test/path?q=1#frag',
    '  https://example.test  ',
    'https://api.deepseek.com',
  ]) {
    assert.equal(isSafeExternalURL(safe), true, `${safe} must be accepted`);
    assert.equal(safeExternalURL(safe), safe.trim(), 'the href is the trimmed value');
  }

  assert.equal(safeExternalURL('https://example.test:8443/v1'), 'https://example.test:8443/v1');



  // ---- model input filter ----

  const MODELS = ['gpt-5.4', 'gpt-5.4-mini', 'GPT-4o', 'claude-sonnet-4', 'azure/gpt-5.4', 'deepseek-chat'];

  // An empty query is the opening state and the state a cleared field returns to.
  assert.deepEqual(filterModelOptions(MODELS, ''), MODELS);
  assert.deepEqual(filterModelOptions(MODELS, '   '), MODELS);
  assert.deepEqual(filterModelOptions([], 'gpt'), []);

  // Case-insensitive, and a substring rather than a prefix: on a relay both
  // `azure/gpt-5.4` and `gpt-5.4` are real ids and either may be the target.
  assert.deepEqual(filterModelOptions(MODELS, 'GPT'), ['gpt-5.4', 'gpt-5.4-mini', 'GPT-4o', 'azure/gpt-5.4']);
  assert.deepEqual(filterModelOptions(MODELS, 'gpt-5.4'), ['gpt-5.4', 'gpt-5.4-mini', 'azure/gpt-5.4']);
  assert.deepEqual(filterModelOptions(MODELS, 'SONNET'), ['claude-sonnet-4']);
  assert.deepEqual(filterModelOptions(MODELS, 'azure/'), ['azure/gpt-5.4']);
  assert.deepEqual(filterModelOptions(MODELS, 'nothing-matches'), []);

  // Surrounding whitespace is the operator's, not part of the model id.
  assert.deepEqual(filterModelOptions(MODELS, '  deepseek  '), ['deepseek-chat']);

  // The input list is never mutated: the fetched catalog is shared state.
  const original = [...MODELS];
  filterModelOptions(MODELS, 'gpt');
  assert.deepEqual(MODELS, original);



  // ---- already-configured suppression ----

  const configured = new Set(['gpt-5.4', 'claude-sonnet-4']);

  // A model configured on another row is not offered again: CPA would accept the
  // duplicate and the gateway would then have two entries competing for one model.
  assert.deepEqual(modelOptionsFor(MODELS, '', configured), [
    'gpt-5.4-mini',
    'GPT-4o',
    'azure/gpt-5.4',
    'deepseek-chat',
  ]);

  // The row's own value is kept even though it is in the configured set, or
  // editing an existing model would empty its own dropdown.
  assert.deepEqual(modelOptionsFor(MODELS, 'gpt-5.4', configured), [
    'gpt-5.4',
    'gpt-5.4-mini',
    'azure/gpt-5.4',
  ]);

  // Typing a value that is configured elsewhere re-offers it, because that is the
  // text the operator is entering and removing it would hide their own input.
  assert.deepEqual(modelOptionsFor(MODELS, 'claude-sonnet-4', configured), ['claude-sonnet-4']);

  // Suppression and the typed filter compose rather than one overriding the other:
  // a configured-elsewhere model stays hidden while narrowing.
  assert.deepEqual(modelOptionsFor(MODELS, 'gpt', configured), ['gpt-5.4-mini', 'GPT-4o', 'azure/gpt-5.4']);

  // With nothing configured elsewhere the two functions agree.
  assert.deepEqual(modelOptionsFor(MODELS, 'gpt', new Set()), filterModelOptions(MODELS, 'gpt'));

  // A refreshed catalog is filtered the same way, so refreshing does not resurrect
  // a duplicate: the suppression is applied at render, not baked into the fetch.
  assert.deepEqual(
    modelOptionsFor([...MODELS, 'gpt-5.4'], '', configured),
    ['gpt-5.4-mini', 'GPT-4o', 'azure/gpt-5.4', 'deepseek-chat'],
  );



  // ---- batch model pick: only new names become rows, in the order shown ----

  // The picker opens with configured models ticked, so its selection repeats them;
  // they must not come back as second rows, and whitespace does not disguise one.
  assert.deepEqual(
    modelsToAdd(['gpt-5.4', 'deepseek-chat', 'claude-opus', 'azure/gpt-5.4'], [' deepseek-chat ', 'gpt-5.4', '']),
    ['claude-opus', 'azure/gpt-5.4'],
  );
  // A name picked twice, or padded, is added once and trimmed; blanks are dropped.
  assert.deepEqual(modelsToAdd(['  o3 ', 'o3', '', '   '], []), ['o3']);
  // Nothing new means nothing to add, which the drawer reports instead of a no-op.
  assert.deepEqual(modelsToAdd(['gpt-5.4'], ['gpt-5.4']), []);



  // ---- provider families: the registry the connection list and its form share ----

  // The family ids are the console's half of a contract with the Go side: each one
  // must be a family CPA exposes as a credential list, because the form writes the
  // id straight to `POST/PUT /management/providers`. A typo here would create a row
  // the list can render and the gateway rejects.
  assert.deepEqual(
    PROVIDER_FAMILIES.map((family) => family.id),
    ['openai-compatibility', 'codex', 'claude', 'gemini', 'interactions', 'xai', 'meta', 'vertex'],
  );

  // Only the five standard protocol dialects appear by default in the picker;
  // vendor-specific drivers stay tucked behind "Show more".
  assert.deepEqual(
    PROVIDER_FAMILIES.filter((family) => !family.isSecondary).map((family) => family.id),
    ['openai-compatibility', 'codex', 'claude', 'gemini', 'interactions'],
  );
  assert.deepEqual(
    PROVIDER_FAMILIES.filter((family) => family.isSecondary).map((family) => family.id),
    ['xai', 'meta', 'vertex'],
  );

  // Base URL placeholders mirror CPA's exact path-joining rules: /v1 where CPA
  // appends the endpoint directly, bare host where CPA appends /v1 or /v1beta.
  assert.deepEqual(
    PROVIDER_FAMILIES.map((family) => [family.id, family.baseURLIncludesV1, family.baseURLPlaceholder]),
    [
      ['openai-compatibility', true, 'https://example.com/v1'],
      ['codex', true, 'https://example.com/v1'],
      ['claude', false, 'https://example.com'],
      ['gemini', false, 'https://example.com'],
      ['interactions', false, 'https://example.com'],
      ['xai', true, 'https://example.com/v1'],
      ['meta', true, 'https://example.com/v1'],
      ['vertex', false, 'https://example.com'],
    ],
  );

  // CPA discards a Codex-style entry without a base URL while answering the write
  // with success, so exactly those families make the field required in the form.
  assert.deepEqual(
    PROVIDER_FAMILIES.filter((family) => family.requiresBaseURL).map((family) => family.id),
    ['codex', 'xai'],
  );

  // CPA declares the image-endpoint flag only on the OpenAI-compatible model entry
  // and refuses any other family's list that carries it, so only that family's
  // form offers the checkbox.
  assert.deepEqual(
    PROVIDER_FAMILIES.filter((family) => family.supportsModelImage).map((family) => family.id),
    ['openai-compatibility'],
  );

  // Every provider family CPA exposes now declares request-scoped error rules,
  // including Vertex (CPA v8.1.4+).
  assert.equal(lookupProviderFamily('vertex')?.supportsErrorRules, true);
  assert.deepEqual(
    PROVIDER_FAMILIES.filter((family) => family.supportsErrorRules).map((family) => family.id),
    PROVIDER_FAMILIES.map((family) => family.id),
  );

  // The tag's border and fill are derived by appending hex alpha to this value, so a
  // non-hex colour would silently produce an invalid declaration rather than a
  // visible error. Asserting the form here is what keeps that invariant honest.
  for (const family of PROVIDER_FAMILIES) {
    assert.match(family.color, /^#[0-9a-f]{6}$/i, `${family.id} colour must be 6-digit hex, got ${family.color}`);
    assert.ok(family.labelKey.startsWith('pro.family_'), `${family.id} needs an i18n label key`);
    assert.ok(family.namePlaceholderKey.startsWith('pro.field_name_ph_'), `${family.id} needs a protocol name placeholder key`);
    assert.ok(family.iconId.length > 0, `${family.id} needs a brand mark`);
  }

  // Dense list rows pair the brand mark with the concise protocol/product name without repeating the vendor.
  assert.deepEqual(
    PROVIDER_FAMILIES.map((family) => [family.id, family.shortLabelKey ?? null]),
    [
      ['openai-compatibility', 'pro.family_short_openai_compat'],
      ['codex', 'pro.family_short_codex'],
      ['claude', 'pro.family_short_claude'],
      ['gemini', 'pro.family_short_gemini'],
      ['interactions', 'pro.family_short_interactions'],
      ['xai', 'pro.family_short_xai'],
      ['meta', 'pro.family_short_meta'],
      ['vertex', null],
    ],
  );

  // Resolution is exact on the family and best-effort on a bare protocol string, in
  // that order: a family tag CPA sent is authoritative, while a protocol description
  // is only a guess about which family served a row that carries no tag.
  assert.equal(lookupProviderFamily('codex')?.iconId, 'Codex');
  assert.equal(lookupProviderFamily('vertex')?.iconId, 'VertexAI');
  assert.equal(lookupProviderFamily('meta')?.iconId, 'Meta');
  assert.equal(lookupProviderFamily(' META ')?.id, 'meta');
  assert.equal(matchProviderFamily('gemini')?.id, 'gemini');
  assert.equal(matchProviderFamily(undefined, 'Chat Completions')?.id, 'openai-compatibility');
  assert.equal(matchProviderFamily(undefined, 'OpenAI Chat Completions')?.id, 'openai-compatibility');
  assert.equal(matchProviderFamily(undefined, 'Responses')?.id, 'codex');
  assert.equal(matchProviderFamily(undefined, 'OpenAI Responses')?.id, 'codex');
  assert.equal(matchProviderFamily(undefined, 'Messages')?.id, 'claude');
  assert.equal(matchProviderFamily(undefined, 'GenerateContent')?.id, 'gemini');
  assert.equal(matchProviderFamily(undefined, 'Interactions')?.id, 'interactions');
  assert.equal(matchProviderFamily(undefined, 'Grok')?.id, 'xai');
  assert.equal(matchProviderFamily(undefined, 'Muse')?.id, 'meta');
  assert.equal(matchProviderFamily(undefined, 'Vertex Generate Content')?.id, 'vertex');
  assert.equal(matchProviderFamily(undefined, 'Interactions API')?.id, 'interactions');
  assert.equal(lookupProviderFamily('xai')?.iconId, 'XAI');
  assert.equal(matchProviderFamily('unknown-family'), undefined);
  assert.equal(matchProviderFamily(undefined, undefined), undefined);



  // ---- provider icon overrides: keyed by the row the override belongs to ----

  // The row id is the identity and wins; the display name is only a fallback for an
  // override stored before the id was known. Resolution lives in one place because a
  // second copy of this order is a surface that can silently disagree with the rest.
  assert.equal(resolveProviderIcon({ 'codex-0': 'DeepSeek', relay: 'OpenAI' }, { id: 'codex-0', name: 'relay' }, 'Codex'), 'DeepSeek');
  assert.equal(resolveProviderIcon({ relay: 'OpenAI' }, { id: 'codex-0', name: 'relay' }, 'Codex'), 'OpenAI');
  assert.equal(resolveProviderIcon({}, { id: 'codex-0', name: 'relay' }, 'Codex'), 'Codex');
  assert.equal(resolveProviderIcon({ 'codex-0': 'DeepSeek' }, { name: 'relay' }, 'Codex'), 'Codex');
  assert.equal(resolveProviderIcon({ relay: 'OpenAI' }, {}, 'Codex'), 'Codex');



  // The positional prefix comes from the id rather than a family table, so a family
  // added on the Go side cannot be left out of the shift by forgetting to list it.
  assert.equal(providerIconIdPrefix('openai-compat-3'), 'openai-compat-');
  assert.equal(providerIconIdPrefix('meta-0'), 'meta-');
  assert.equal(providerIconIdPrefix('codex-12'), 'codex-');
  for (const bad of ['', 'codex', 'codex-', 'codex-abc', '-1', 'codex-1.5']) {
    assert.equal(providerIconIdPrefix(bad), undefined, `${bad} must not yield a prefix`);
  }

  // A delete drops the removed row's own override and moves every later one down with
  // it. Leaving the key behind is what made a deleted provider's brand mark reappear
  // on whichever credential inherited its index; a sibling family's ids must not move,
  // because the map is shared across families.
  assert.deepEqual(
    shiftProviderIconsAfterDelete(
      { 'codex-0': 'Zero', 'codex-1': 'One', 'codex-2': 'Two', 'meta-0': 'Untouched', relay: 'OpenAI' },
      'codex-',
      0,
    ),
    { 'codex-0': 'One', 'codex-1': 'Two', 'meta-0': 'Untouched', relay: 'OpenAI' },
  );
  // Deleting the last row only drops it - nothing below it moves.
  assert.deepEqual(
    shiftProviderIconsAfterDelete({ 'codex-0': 'Zero', 'codex-1': 'One' }, 'codex-', 1),
    { 'codex-0': 'Zero' },
  );
  // Deleting the only row leaves an empty map rather than a key nothing addresses.
  assert.deepEqual(shiftProviderIconsAfterDelete({ 'codex-0': 'Zero' }, 'codex-', 0), {});
  // An id this family cannot be addressed by is kept as it is rather than rewritten.
  assert.deepEqual(
    shiftProviderIconsAfterDelete({ 'codex-x': 'Odd', 'codex-2': 'Two' }, 'codex-', 0),
    { 'codex-x': 'Odd', 'codex-1': 'Two' },
  );



  // ---- the API Connections list overview: traffic join, attention and facet counts ----

  const overviewRows: ProviderItem[] = [
    // A renamed relay: CPA labels its traffic by the upstream name, not the operator's label.
    { id: 'openai-compat-0', family: 'openai-compatibility', name: 'My Relay', upstream_name: 'relay', protocol: 'OpenAI', base_url: 'https://relay.example/v1', disabled: false, key_configured: true, key_entries: [{}], model_entries: [{ name: 'gpt-5' }] } as ProviderItem,
    { id: 'openai-compat-1', family: 'openai-compatibility', name: 'Flaky', upstream_name: 'flaky', protocol: 'OpenAI', disabled: false, key_configured: true, key_entries: [{}] } as ProviderItem,
    { id: 'claude-0', family: 'claude', name: 'Claude', protocol: 'Anthropic Messages', disabled: false, key_configured: false } as ProviderItem,
    { id: 'gemini-0', family: 'gemini', name: 'Gemini', protocol: 'Gemini', disabled: true, key_configured: false } as ProviderItem,
  ];
  const overviewTraffic = apiConnectionTrafficById(overviewRows, [
    { id: 'relay', total: 10, success: 10, failure: 0, success_rate: 100 },
    { id: 'flaky', total: 10, success: 4, failure: 6, success_rate: 40, buckets: [{ start_ms: 3_600_000, total: 10, failure: 6 }] },
  ]);
  assert.ok(overviewTraffic, 'a readable window yields a traffic map');
  // The row's strip reads the same buckets the dashboard's provider panel draws.
  assert.deepEqual(overviewTraffic.get('openai-compat-1')?.buckets, [{ start_ms: 3_600_000, total: 10, failure: 6 }]);
  assert.equal(overviewTraffic.get('openai-compat-0')?.total, 10, 'traffic joins on the upstream name');
  assert.equal(overviewTraffic.get('claude-0')?.total, 0, 'a connection absent from the window served nothing');
  // An unreadable window is unknown, not zero: the page must not claim a connection was idle.
  assert.equal(apiConnectionTrafficById(overviewRows, undefined), undefined);
  assert.equal(totalApiConnectionTraffic(overviewRows, undefined), undefined);
  assert.deepEqual(totalApiConnectionTraffic(overviewRows, overviewTraffic), { total: 20, success: 14, successRate: 70 });

  // Attention is a switched-on row that cannot serve well: no key, or a rate below the healthy band.
  const enabledOf = (row: ProviderItem) => !row.disabled;
  assert.equal(needsAttention(overviewRows[0], true, overviewTraffic.get('openai-compat-0')), false);
  assert.equal(needsAttention(overviewRows[1], true, overviewTraffic.get('openai-compat-1')), true, 'a failing rate needs attention');
  assert.equal(needsAttention(overviewRows[2], true, overviewTraffic.get('claude-0')), true, 'a keyless enabled row needs attention');
  assert.equal(needsAttention(overviewRows[3], false, undefined), false, 'a switched-off row is a decision, not a fault');
  // The status column, phone card and tiles read one verdict; a degraded row carries its band's tone.
  assert.deepEqual(apiConnectionHealth(overviewRows[0], true, overviewTraffic.get('openai-compat-0')), { kind: 'healthy' });
  assert.deepEqual(apiConnectionHealth(overviewRows[1], true, overviewTraffic.get('openai-compat-1')), { kind: 'degraded', tone: 'danger' });
  assert.deepEqual(apiConnectionHealth(overviewRows[2], true, overviewTraffic.get('claude-0')), { kind: 'no-key' });
  assert.deepEqual(apiConnectionHealth(overviewRows[3], false, undefined), { kind: 'disabled' });

  // Search reaches the models and the endpoint as well as the name.
  assert.equal(matchesApiConnectionSearch(overviewRows[0], 'GPT-5'), true);
  assert.equal(matchesApiConnectionSearch(overviewRows[0], 'relay.example'), true);
  assert.equal(matchesApiConnectionSearch(overviewRows[0], 'claude'), false);

  // The list publishes call points, not request models: an entry behind an alias is named by the
  // alias a client requests, and the request model follows because that is what it maps onto. Two
  // entries can publish one upstream model under different aliases, which the names alone cannot
  // tell apart.
  assert.deepEqual(apiConnectionCallPoints(overviewRows[0]), [{ name: 'gpt-5' }], 'an entry without an alias publishes its request model');
  assert.deepEqual(
    apiConnectionCallPoints({
      ...overviewRows[0],
      model_entries: [{ name: 'gpt-5.6-luna', alias: 'gpt-5.6-luna' }, { name: 'gpt-5.6-luna', alias: 'codex-auto-review' }, { name: 'o3' }],
    }),
    [{ name: 'gpt-5.6-luna' }, { name: 'codex-auto-review', upstream: 'gpt-5.6-luna' }, { name: 'o3' }],
    'an alias is the call point, and only a differing one carries its request model',
  );
  // A row written before model entries existed still publishes its plain model list.
  assert.deepEqual(apiConnectionCallPoints({ ...overviewRows[1], models: ['gpt-5.4', 'claude-sonnet-4'] }), [{ name: 'gpt-5.4' }, { name: 'claude-sonnet-4' }]);
  assert.deepEqual(apiConnectionCallPoints(overviewRows[2]), [], 'a row with no models publishes none');

  // Each facet counts under the other facet's selection, so a tile says what choosing it shows.
  const everything = summarizeApiConnections(overviewRows, DEFAULT_API_CONNECTION_FILTERS, enabledOf, overviewTraffic);
  assert.deepEqual(everything.statusCounts, { all: 4, active: 3, disabled: 1, attention: 2 });
  assert.deepEqual(everything.familyCounts, { 'openai-compatibility': 2, claude: 1, gemini: 1 });
  assert.equal(everything.visible.length, 4);
  const attentionOnly = summarizeApiConnections(overviewRows, { ...DEFAULT_API_CONNECTION_FILTERS, status: 'attention' }, enabledOf, overviewTraffic);
  assert.deepEqual(attentionOnly.visible.map((row) => row.id), ['openai-compat-1', 'claude-0']);
  assert.deepEqual(attentionOnly.statusCounts, everything.statusCounts, 'the status filter does not change the status counts');
  assert.deepEqual(attentionOnly.familyCounts, { 'openai-compatibility': 1, claude: 1 });
  const relaysOnly = summarizeApiConnections(overviewRows, { ...DEFAULT_API_CONNECTION_FILTERS, family: 'openai-compatibility' }, enabledOf, overviewTraffic);
  assert.deepEqual(relaysOnly.statusCounts, { all: 2, active: 2, disabled: 0, attention: 1 });

  // ---- the list's order: the operator's own, or CPA's priority over it ----

  const ranked = [
    { ...overviewRows[0], id: 'a', priority: 1 },
    { ...overviewRows[0], id: 'b' },
    { ...overviewRows[0], id: 'c', priority: 5 },
    { ...overviewRows[0], id: 'd', priority: 1 },
    { ...overviewRows[0], id: 'e', priority: -2 },
  ];
  assert.deepEqual(sortApiConnections(ranked, 'custom').map((row) => row.id), ['a', 'b', 'c', 'd', 'e']);
  assert.deepEqual(
    sortApiConnections(ranked, 'priority-desc').map((row) => row.id),
    ['c', 'a', 'd', 'b', 'e'],
    'highest priority first, an unset priority is 0, and equal priorities keep the custom order',
  );
  assert.deepEqual(parseApiConnectionListView({ sort: 'priority-desc' }), { sort: 'priority-desc' });
  assert.deepEqual(parseApiConnectionListView({ sort: 'bogus' }), DEFAULT_API_CONNECTION_LIST_VIEW, 'an unknown order reads as the custom one');
  assert.equal(parseApiConnectionListView(['priority-desc']), undefined);



  // ---- OpenCode endpoints and the session header they require ----

  // OpenCode publishes one lane per base path and keeps adding them, so the lane is
  // recognized from the host rather than from a path list that goes stale. The host
  // is compared exactly: a relay whose *path* spells opencode.ai, a lookalike host
  // such as opencode.ai.example.test, and a subdomain are somebody else's endpoint.
  for (const lane of [
    'https://opencode.ai',
    'https://opencode.ai/',
    'https://opencode.ai/zen/v1',
    'https://opencode.ai/zen/go/v1',
    'https://opencode.ai/inference/go/openai/v1',
    'https://opencode.ai/lane-published-later/anthropic/v2',
    'https://OpenCode.AI/zen/v1',
    'https://opencode.ai./zen/v1',
    'https://opencode.ai:443/zen/v1',
    'https://opencode.ai/zen/v1?trace=1#models',
  ]) {
    assert.equal(isOpenCodeEndpoint(lane), true, `${lane} is an OpenCode endpoint`);
  }
  for (const notOpenCode of [
    '',
    '   ',
    'opencode.ai/zen/v1',
    'http://opencode.ai/zen/v1',
    'https://api.opencode.ai/zen/v1',
    'https://opencode.ai.example.test/zen/v1',
    'https://notopencode.ai/zen/v1',
    'https://relay.example/opencode.ai/zen/v1',
    'https://opencode.ai:bad/zen/v1',
    'javascript:alert(1)',
  ]) {
    assert.equal(isOpenCodeEndpoint(notOpenCode), false, `${JSON.stringify(notOpenCode)} is not an OpenCode endpoint`);
  }

  // The header list is read the way the save reads it: one map entry per trimmed
  // key, the last row naming a key wins, and HTTP matches the name case-insensitively.
  const header = (key: string, value: string, id = 'hdr'): FormHeaderItem => ({ id, key, value });
  assert.equal(openCodeSessionState([]), 'missing');
  assert.equal(openCodeSessionState([header('X-Team', '$CPA-SESSION-ID')]), 'missing');
  assert.equal(openCodeSessionState([header('x-opencode-session', '  ')]), 'missing');
  assert.equal(openCodeSessionState([header(' X-OpenCode-Session ', 'ses_operator')]), 'mapped');
  assert.equal(
    openCodeSessionState([header('x-opencode-session', '$CPA-SESSION-ID'), header('X-OpenCode-Session', '$CPA-SESSION-ID', 'hdr-2')]),
    'mapped',
    'the same id under two spellings is still one value',
  );
  // A filled row followed by a blank one saves the blank, so the guidance must stay.
  assert.equal(
    openCodeSessionState([header('x-opencode-session', 'ses_operator'), header('x-opencode-session', '', 'hdr-2')]),
    'missing',
  );
  assert.equal(
    openCodeSessionState([header('x-opencode-session', '', 'hdr-1'), header('x-opencode-session', '', 'hdr-2')]),
    'missing',
  );
  // Two different configured ids are the operator's decision, not the editor's.
  assert.equal(
    openCodeSessionState([header('x-opencode-session', 'ses_a', 'hdr-1'), header('X-OpenCode-Session', 'ses_b', 'hdr-2')]),
    'conflict',
  );

  const teamHeader = header('X-Team', 'alpha', 'hdr-team');
  const appended = withOpenCodeSessionHeader([teamHeader], 'hdr-new');
  assert.deepEqual(appended, [
    teamHeader,
    { id: 'hdr-new', key: 'x-opencode-session', value: '$CPA-SESSION-ID' },
  ]);
  assert.equal(appended[1].value, '$CPA-SESSION-ID', 'the suggestion is the placeholder CPA expands');
  // A second click is not a second header, and the draft it returns is the same
  // reference so React can bail out of the update.
  assert.equal(withOpenCodeSessionHeader(appended, 'hdr-other'), appended);
  // The operator's own id fills a blank row instead of being replaced by the placeholder.
  assert.deepEqual(
    withOpenCodeSessionHeader(
      [header('x-opencode-session', 'ses_operator'), header('x-opencode-session', ' ', 'hdr-2')],
      'hdr-new',
    ),
    [header('x-opencode-session', 'ses_operator'), header('x-opencode-session', 'ses_operator', 'hdr-2')],
  );
  // Every blank row is filled, because whichever one is last is the value the save keeps.
  assert.deepEqual(
    withOpenCodeSessionHeader(
      [header('x-opencode-session', '', 'hdr-1'), header('x-opencode-session', '', 'hdr-2')],
      'hdr-new',
    ),
    [header('x-opencode-session', '$CPA-SESSION-ID', 'hdr-1'), header('x-opencode-session', '$CPA-SESSION-ID', 'hdr-2')],
  );
  // Conflicting ids are left exactly as the operator wrote them.
  const conflicting = [header('x-opencode-session', 'ses_a', 'hdr-1'), header('X-OpenCode-Session', 'ses_b', 'hdr-2')];
  assert.equal(withOpenCodeSessionHeader(conflicting, 'hdr-new'), conflicting);

  // ---- Unified official provider detection and balance formatting ----

  assert.equal(recognizeOfficialProvider('https://api.deepseek.com')?.id, 'deepseek');
  assert.equal(recognizeOfficialProvider('https://api.deepseek.com/v1')?.id, 'deepseek');
  assert.equal(recognizeOfficialProvider('https://openrouter.ai/api/v1')?.id, 'openrouter');
  assert.equal(recognizeOfficialProvider('https://openrouter.ai/api')?.id, 'openrouter');
  assert.equal(recognizeOfficialProvider('https://opencode.ai/zen/v1')?.id, 'opencode');
  assert.equal(recognizeOfficialProvider('http://api.deepseek.com'), undefined);
  assert.equal(recognizeOfficialProvider('https://api.deepseek.com.evil.test'), undefined);
  assert.equal(isOfficialProviderEndpoint('deepseek', 'https://api.deepseek.com/v1'), true);
  assert.equal(isOfficialProviderEndpoint('openrouter', 'https://api.deepseek.com/v1'), false);
  assert.equal(recognizeOfficialProvider('https://api.deepseek.com')?.balanceKey, undefined);
  assert.equal(
    recognizeOfficialProvider('https://openrouter.ai/api/v1')?.balanceKey?.createURL,
    'https://openrouter.ai/settings/management-keys',
  );

  // The write-only balance key: a typed key replaces, a removal clears, an endpoint that reads
  // no balance key clears a leftover, and anything else leaves the stored key alone.
  assert.equal(balanceKeyEdit({ isRequired: true, draft: ' sk-or-v1-new ', isRemoved: false, isStored: true }), 'sk-or-v1-new');
  assert.equal(balanceKeyEdit({ isRequired: true, draft: '', isRemoved: false, isStored: true }), undefined);
  assert.equal(balanceKeyEdit({ isRequired: true, draft: '', isRemoved: true, isStored: true }), '');
  assert.equal(balanceKeyEdit({ isRequired: true, draft: 'sk-or-v1-new', isRemoved: true, isStored: true }), 'sk-or-v1-new');
  assert.equal(balanceKeyEdit({ isRequired: false, draft: '', isRemoved: false, isStored: true }), '');
  assert.equal(balanceKeyEdit({ isRequired: false, draft: '', isRemoved: false, isStored: false }), undefined);

  const tEn = (key: string, params?: Record<string, string | number>) => {
    const table = enProviders as Record<string, string>;
    let text = table[key] ?? (key === 'quota.just_now' ? 'just now' : key);
    if (params) {
      for (const [k, v] of Object.entries(params)) {
        text = text.split(`{${k}}`).join(String(v));
      }
    }
    return text;
  };

  const deepSeekItem: ProviderBalanceItem = {
    provider_id: 'openai-compat-0',
    official_provider: 'deepseek',
    display_name: 'DeepSeek Official',
    base_url: 'https://api.deepseek.com/v1',
    keys: [
      {
        key_index: 0,
        key_mask: 'sk-ds••••••••1234',
        status: 'ok',
        observed_at_ms: 1_700_000_000_000,
        deepseek: {
          is_available: true,
          balances: [
            { currency: 'CNY', total_balance: '110.00', granted_balance: '10.00', topped_up_balance: '100.00' },
          ],
        },
      },
    ],
  };
  const dsBadge = summarizeApiConnectionBalanceBadge(deepSeekItem, tEn);
  assert.deepEqual(dsBadge, {
    text: '¥110.00',
    staticText: '¥110.00',
    tone: undefined,
    status: 'ok',
    label: 'Account balance: ¥110.00',
    keyIndex: 0,
  });
  const unavailableDeepSeek: ProviderBalanceItem = {
    ...deepSeekItem,
    keys: [{
      ...deepSeekItem.keys[0],
      deepseek: {
        ...deepSeekItem.keys[0].deepseek!,
        is_available: false,
      },
    }],
  };
  assert.deepEqual(summarizeApiConnectionBalanceBadge(unavailableDeepSeek, tEn), {
    text: '¥110.00',
    staticText: '¥110.00 (Unavailable)',
    tone: 'danger',
    status: 'ok',
    label: 'Account balance: ¥110.00 (Unavailable)',
    keyIndex: 0,
  });
  // One credential's reading as the card draws it: the key's own figures, then when it was read.
  const dsTip = buildApiConnectionKeyReadout('deepseek', deepSeekItem.keys[0], tEn, 1_700_000_010_000);
  assert.equal(dsTip.rows.some((r) => r.label === 'Total balance' && r.value === '¥110.00'), true);
  assert.equal(dsTip.rows.some((r) => r.label === 'Topped-up' && r.value === '¥100.00'), true);
  assert.equal(dsTip.rows.some((r) => r.label === 'Granted' && r.value === '¥10.00'), true);
  assert.equal(formatBalanceObservedTime(1_700_000_000_000, 1_700_000_010_000, tEn), 'Updated just now (2023-11-14 22:13)');

  const multiUnavailableDeepSeek: ProviderBalanceItem = {
    ...deepSeekItem,
    keys: [
      { ...unavailableDeepSeek.keys[0], key_index: 0, key_mask: 'sk-ds••••••••1111' },
      { ...deepSeekItem.keys[0], key_index: 1, key_mask: 'sk-ds••••••••2222' },
    ],
  };
  // A reading of several credentials is browsed one at a time: the tag reports the pinned key, and
  // the card draws only that key's figures.
  const pinnedToSecond = summarizeApiConnectionBalanceBadge(multiUnavailableDeepSeek, tEn, 1);
  assert.equal(pinnedToSecond?.keyIndex, 1);
  assert.equal(pinnedToSecond?.staticText, '¥110.00');
  assert.equal(pinnedToSecond?.tone, undefined);
  const pinnedToFirst = summarizeApiConnectionBalanceBadge(multiUnavailableDeepSeek, tEn, 0);
  assert.equal(pinnedToFirst?.keyIndex, 0);
  assert.equal(pinnedToFirst?.staticText, '¥110.00 (Unavailable)');
  assert.equal(pinnedToFirst?.tone, 'danger');
  // A pin naming a key the reading no longer holds falls back to the automatic choice.
  assert.equal(summarizeApiConnectionBalanceBadge(multiUnavailableDeepSeek, tEn, 7)?.keyIndex, 0);
  const firstKeyReadout = buildApiConnectionKeyReadout('deepseek', multiUnavailableDeepSeek.keys[0], tEn, 1_700_000_010_000);
  assert.equal(firstKeyReadout.rows.some((r) => r.label === 'Total balance' && r.value === '¥110.00'), true);
  // A key that failed has no figures: the note carries the error, and no row of dashes stands in
  // for a reading the card does not have.
  const failedKeyReadout = buildApiConnectionKeyReadout(
    'deepseek',
    { key_index: 2, key_mask: 'sk-ds••••••••3333', status: 'error', http_status: 401, error: 'HTTP 401: unauthorized' },
    tEn,
    1_700_000_010_000,
  );
  assert.deepEqual(failedKeyReadout.rows, []);
  assert.deepEqual(failedKeyReadout.notes, ['HTTP 401: unauthorized']);

  const openRouterItem: ProviderBalanceItem = {
    provider_id: 'openai-compat-1',
    official_provider: 'openrouter',
    display_name: 'OpenRouter',
    base_url: 'https://openrouter.ai/api/v1',
    keys: [
      {
        key_index: 0,
        key_mask: 'sk-or-v1••••••••7890',
        status: 'ok',
        observed_at_ms: 1_700_000_000_000,
        openrouter: { total_credits: 100.5, total_usage: 25.75, remaining_credits: 74.75 },
      },
    ],
  };
  assert.equal(summarizeApiConnectionBalanceBadge(openRouterItem, tEn)?.text, '$74.75');
  const orTip = buildApiConnectionKeyReadout('openrouter', openRouterItem.keys[0], tEn, 1_700_000_010_000);
  assert.equal(orTip.rows.some((r) => r.label === 'Credits purchased' && r.value === '$100.50'), true);
  assert.equal(orTip.rows.some((r) => r.label === 'Credits used' && r.value === '$25.75'), true);
  const spentOpenRouter: ProviderBalanceItem = {
    ...openRouterItem,
    keys: [{ ...openRouterItem.keys[0], openrouter: { total_credits: 10, total_usage: 10, remaining_credits: 0 } }],
  };
  assert.equal(summarizeApiConnectionBalanceBadge(spentOpenRouter, tEn)?.tone, 'warn');

  // OpenCode Go reports usage limits on its Go lanes only; Zen on the same host has none.
  assert.equal(recognizeOfficialProvider('https://opencode.ai/zen/go/v1')?.supportsBalance, true);
  assert.equal(recognizeOfficialProvider('https://opencode.ai/inference/go/openai/v1')?.supportsBalance, true);
  assert.equal(recognizeOfficialProvider('https://opencode.ai/zen/v1')?.supportsBalance, false);
  assert.equal(recognizeOfficialProvider('https://opencode.ai/zen/gold/v1')?.supportsBalance, false);
  assert.equal(recognizeOfficialProvider('https://opencode.ai/zen/v1'), recognizeOfficialProvider('https://opencode.ai/'));

  const nowMS = 1_700_000_000_000;
  const openCodeItem: ProviderBalanceItem = {
    provider_id: 'openai-compat-2',
    official_provider: 'opencode',
    display_name: 'OpenCode Go',
    base_url: 'https://opencode.ai/zen/go/v1',
    keys: [{
      key_index: 0,
      key_mask: 'sk-oc••••••••4321',
      status: 'ok',
      observed_at_ms: nowMS,
      opencode_go: {
        rolling: { used_percent: 30, is_limited: false, resets_at_ms: nowMS + 2 * 3_600_000 },
        weekly: { used_percent: 90, is_limited: false, resets_at_ms: nowMS + 3 * 86_400_000 },
        monthly: { used_percent: 50, is_limited: false, resets_at_ms: nowMS + 20 * 86_400_000 },
      },
    }],
  };
  // The badge reads the 5-hour and monthly shares left; the weekly one joins only once it runs
  // low, and a figure takes a tone only when nearly gone or used up.
  assert.deepEqual(summarizeApiConnectionBalanceBadge(openCodeItem, tEn), {
    text: '5h 70%, Wk 10%, Mo 50%',
    segments: [
      { key: 'rolling', label: '5h', value: '70%', tone: undefined },
      { key: 'weekly', label: 'Wk', value: '10%', tone: 'warn' },
      { key: 'monthly', label: 'Mo', value: '50%', tone: undefined },
    ],
    staticText: '5h 70%, Wk 10%, Mo 50%',
    tone: undefined,
    status: 'ok',
    label: 'Usage left: 5h 70%, Wk 10%, Mo 50%',
    keyIndex: 0,
  });
  const quietWeekly: ProviderBalanceItem = {
    ...openCodeItem,
    keys: [{ ...openCodeItem.keys[0], opencode_go: { ...openCodeItem.keys[0].opencode_go!, weekly: { used_percent: 40, is_limited: false, resets_at_ms: nowMS + 86_400_000 } } }],
  };
  assert.equal(summarizeApiConnectionBalanceBadge(quietWeekly, tEn)?.text, '5h 70%, Mo 50%');
  // The tooltip has room for all three limits, each with its bar and reset.
  const ocTip = buildApiConnectionKeyReadout('opencode', openCodeItem.keys[0], tEn, nowMS);
  assert.deepEqual(ocTip.rows.map((row) => [row.label, row.value, row.meter?.value]), [
    ['quota.window_five_hour', '70%', 70],
    ['quota.window_weekly', '10%', 10],
    ['quota.window_monthly', '50%', 50],
  ]);
  assert.equal(ocTip.rows.every((row) => Boolean(row.share)), true);
  // A used-up limit is danger on its own figure; the healthy ones beside it stay quiet.
  const limitedOpenCode: ProviderBalanceItem = {
    ...openCodeItem,
    keys: [{
      ...openCodeItem.keys[0],
      opencode_go: {
        ...openCodeItem.keys[0].opencode_go!,
        monthly: { used_percent: 100, is_limited: true, resets_at_ms: nowMS + 86_400_000 },
      },
    }],
  };
  const limitedBadge = summarizeApiConnectionBalanceBadge(limitedOpenCode, tEn);
  assert.equal(limitedBadge?.tone, undefined);
  assert.deepEqual(limitedBadge?.segments?.map((segment) => [segment.key, segment.value, segment.tone]), [
    ['rolling', '70%', undefined],
    ['weekly', '10%', 'warn'],
    ['monthly', '0%', 'danger'],
  ]);
  // With several keys, the card shows one key's three limits with their bars and resets; a key that
  // failed says why instead, and the tag can be pinned to either.
  const multiKeyOpenCode: ProviderBalanceItem = {
    ...openCodeItem,
    keys: [
      { ...openCodeItem.keys[0], key_index: 0, key_mask: 'sk-oc-1111' },
      { key_index: 1, key_mask: 'sk-oc-2222', status: 'error', http_status: 403, error: 'HTTP 403: forbidden' },
    ],
  };
  assert.deepEqual(
    buildApiConnectionKeyReadout('opencode', multiKeyOpenCode.keys[0], tEn, nowMS).rows
      .map((row) => [row.label, row.value, row.meter?.value]),
    [
      ['quota.window_five_hour', '70%', 70],
      ['quota.window_weekly', '10%', 10],
      ['quota.window_monthly', '50%', 50],
    ],
  );
  const failedOcReadout = buildApiConnectionKeyReadout('opencode', multiKeyOpenCode.keys[1], tEn, nowMS);
  assert.deepEqual(failedOcReadout.rows, []);
  assert.deepEqual(failedOcReadout.notes, ['HTTP 403: forbidden']);
  assert.equal(summarizeApiConnectionBalanceBadge(multiKeyOpenCode, tEn)?.keyIndex, 0);
  assert.equal(summarizeApiConnectionBalanceBadge(multiKeyOpenCode, tEn, 1)?.text, 'Check failed');

  const deepseek_holidays = [{ year: 2027, off_days: ['2027-01-01'] }];
  const merged = mergeApiConnectionBalancesResponse(
    { providers: [deepSeekItem, openRouterItem], deepseek_holidays },
    { providers: [{ ...openRouterItem, display_name: 'Updated OR' }] },
    { provider_id: 'openai-compat-1' },
  );
  assert.equal(merged.providers.length, 2);
  assert.equal(merged.providers[0].display_name, 'DeepSeek Official');
  assert.equal(merged.providers[1].display_name, 'Updated OR');
  assert.deepEqual(merged.deepseek_holidays, deepseek_holidays);
  assert.deepEqual(mergeApiConnectionBalancesResponse(merged, { providers: [deepSeekItem] }).deepseek_holidays, deepseek_holidays);

  // Two refreshes of one provider can land in either order: an older reading of the same keys
  // never replaces a newer one, while a reading of different keys always does.
  const newer: ProviderBalanceItem = { ...openRouterItem, keys: [{ ...openRouterItem.keys[0], observed_at_ms: 2_000 }] };
  const older: ProviderBalanceItem = { ...openRouterItem, keys: [{ ...openRouterItem.keys[0], observed_at_ms: 1_000 }] };
  assert.equal(
    mergeApiConnectionBalancesResponse({ providers: [newer] }, { providers: [older] }, { provider_id: 'openai-compat-1' }).providers[0],
    newer,
  );
  const rotated: ProviderBalanceItem = { ...older, keys: [{ ...older.keys[0], key_mask: 'sk-or-v1••••••••0000' }] };
  assert.equal(
    mergeApiConnectionBalancesResponse({ providers: [newer] }, { providers: [rotated] }, { provider_id: 'openai-compat-1' }).providers[0],
    rotated,
  );

  // A full refresh finishing after a newer editor reading keeps that reading too.
  const fullMerge = mergeApiConnectionBalancesResponse({ providers: [newer] }, { providers: [older] });
  assert.equal(fullMerge.providers[0], newer);

  // A full refresh that started while a connection was disabled omits it. A targeted switch
  // refresh may land first; the later full response must not discard that newer reading.
  const switchedDeepSeek: ProviderBalanceItem = {
    ...deepSeekItem,
    keys: [{ ...deepSeekItem.keys[0], observed_at_ms: 3_000 }],
  };
  const afterSwitch = mergeApiConnectionBalancesResponse(
    { providers: [openRouterItem] },
    { providers: [switchedDeepSeek] },
    { provider_id: deepSeekItem.provider_id },
  );
  const afterStaleFullRefresh = mergeApiConnectionBalancesResponse(afterSwitch, { providers: [openRouterItem] });
  assert.equal(afterStaleFullRefresh.providers.length, 2);
  assert.equal(
    afterStaleFullRefresh.providers.find((item) => item.provider_id === deepSeekItem.provider_id),
    switchedDeepSeek,
  );

  const failedKey = { ...deepSeekItem.keys[0], status: 'error' as const, error: 'HTTP 401: unauthorized', http_status: 401 };
  assert.deepEqual(
    summarizeBalanceRefresh({ providers: [deepSeekItem, openRouterItem] }),
    { total: 2, failed: 0, okKeys: 2, failedKeys: 0, firstError: undefined },
  );
  assert.deepEqual(
    summarizeBalanceRefresh({ providers: [{ ...deepSeekItem, keys: [failedKey] }, openRouterItem] }),
    { total: 2, failed: 1, okKeys: 1, failedKeys: 1, firstError: failedKey },
  );
  // One good and one failed key on the only provider is a partial refresh, not a failed one.
  const mixed = summarizeBalanceRefresh({
    providers: [{ ...deepSeekItem, keys: [deepSeekItem.keys[0], { ...failedKey, key_index: 1 }] }],
  });
  assert.equal(mixed.failed, 1);
  assert.equal(mixed.okKeys > 0 && mixed.failedKeys > 0, true);

  // An optimistic enable can reuse a reading fetched while the row was disabled. Only the live
  // list decides which rows are enabled, so the reverse switch still hides a cached reading.
  const liveEnabledIds = new Set([deepSeekItem.provider_id, openRouterItem.provider_id]);
  const enabledMap = filterEnabledConnectionBalances(
    [deepSeekItem, { ...openRouterItem, disabled: true }, { ...openRouterItem, provider_id: 'openai-compat-2' }],
    liveEnabledIds,
  );
  assert.deepEqual([...enabledMap.keys()], [deepSeekItem.provider_id, openRouterItem.provider_id]);

  // Drawer balance-cache routing follows the current saved status rather than the snapshot
  // captured when the drawer opened.
  assert.equal(
    isStoredConnectionDisabled(
      { id: 'openai-compat-0', disabled: true },
      [{ id: 'openai-compat-0', disabled: false }],
    ),
    false,
  );
  assert.equal(
    isStoredConnectionDisabled(
      { id: 'openai-compat-0', disabled: false },
      [{ id: 'openai-compat-0', disabled: true }],
    ),
    true,
  );
  assert.equal(isStoredConnectionDisabled({ id: 'openai-compat-0', disabled: true }, []), true);
  assert.equal(isStoredConnectionDisabled(null, [{ id: 'openai-compat-0', disabled: true }]), false);
});

test('a stale balance list read cannot overwrite a manual refresh result', async () => {
  const client = new QueryClient();
  const key = QUERY_KEYS.providerBalances;
  const provider: ProviderBalanceItem = {
    provider_id: 'openai-compat-0',
    official_provider: 'deepseek',
    display_name: 'DeepSeek',
    base_url: 'https://api.deepseek.com/v1',
    keys: [{ key_index: 0, key_mask: 'masked', status: 'ok', observed_at_ms: 100 }],
  };
  const stale = { providers: [provider] };
  const fresh = { providers: [{ ...provider, keys: [{ ...provider.keys[0], observed_at_ms: 200 }] }] };
  client.setQueryData(key, stale);

  let releaseStale!: (value: ProviderBalancesResponse) => void;
  const held = new Promise<ProviderBalancesResponse>((resolve) => { releaseStale = resolve; });
  const inflight = client.fetchQuery({ queryKey: key, queryFn: () => held }).catch(() => undefined);
  try {
    await updateApiConnectionBalancesCache(client, fresh, { provider_id: provider.provider_id });
    releaseStale(stale);
    await inflight;
    assert.deepEqual(client.getQueryData(key), fresh);
  } finally {
    client.clear();
  }
});


test('DeepSeek price periods use Beijing windows, weekends, and the matching holiday year', () => {
  const calendars = [
    { year: 2026, off_days: ['2026-01-01'] },
    { year: 2027, off_days: ['2027-01-01', '2027-02-05'] },
  ];
  for (const [instant, expected] of [
    ['2026-12-31T01:00:00Z', 'peak'], // January 1 in the previous year does not carry over.
    ['2027-01-01T01:00:00Z', 'offPeak'],
    ['2027-01-04T00:59:59Z', 'offPeak'],
    ['2027-01-04T01:00:00Z', 'peak'],
    ['2027-01-04T03:59:59Z', 'peak'],
    ['2027-01-04T04:00:00Z', 'offPeak'],
    ['2027-01-04T06:00:00Z', 'peak'],
    ['2027-01-04T09:59:59Z', 'peak'],
    ['2027-01-04T10:00:00Z', 'offPeak'],
    ['2027-02-05T06:00:00Z', 'offPeak'], // Spring Festival on a Friday.
    ['2027-02-14T01:00:00Z', 'offPeak'], // Sunday makeup day.
    ['2028-01-03T01:00:00Z', 'unknown'],
    ['2028-01-03T04:00:00Z', 'offPeak'], // Lunch is off-peak even without the calendar.
  ]) {
    assert.equal(deepSeekPricingPeriod(Date.parse(instant), calendars), expected, instant);
  }
});

test('a saved pin follows its credential, and goes when that credential is removed', () => {
  // A key list saved in its own order keeps the pin where it was.
  assert.deepEqual(movedPin('1', [0, 1, 2]), null);
  // A credential above the pinned one was removed, so it moved up one place.
  assert.deepEqual(movedPin('1', [1, 2]), { index: 0 });
  // Rows were reordered around it.
  assert.deepEqual(movedPin('0', [2, 0, 1]), { index: 1 });
  // The pinned credential itself is gone: the pin goes with it rather than naming its inheritor.
  assert.equal(movedPin('1', [0, 2]), 'gone');
  assert.equal(movedPin('3', [0, 1]), 'gone');
  // A connection with no pin is left alone, and a draft row names no stored credential.
  assert.equal(movedPin(undefined, [0, 1]), null);
  assert.deepEqual(movedPin('0', [undefined, 0]), { index: 1 });
});

test('multi-key icon shifts, behavior diffing, and grouped SSE snapshot auth-index verification', () => {
  // Deleting a 2-key group at codex-1 drops codex-1 & codex-2 and shifts codex-3 -> codex-1.
  assert.deepEqual(
    shiftProviderIconsAfterDelete(
      { 'codex-0': 'OpenAI', 'codex-1': 'DeepSeek', 'codex-2': 'DeepSeek', 'codex-3': 'Anthropic', 'claude-0': 'Claude' },
      'codex-',
      1,
      2,
    ),
    { 'codex-0': 'OpenAI', 'codex-1': 'Anthropic', 'claude-0': 'Claude' },
  );

  // buildBehavior with previous omits unchanged switches and returns undefined when identical.
  const prev = { ...EMPTY_BEHAVIOR_DRAFT, websockets: true };
  assert.equal(buildBehavior(prev, ['websockets', 'alpha_search'], prev), undefined);
  assert.deepEqual(
    buildBehavior({ ...prev, alpha_search: true }, ['websockets', 'alpha_search'], prev),
    { alpha_search: true },
  );

  // applyAuthoritativeSafeSnapshot derives grouped connection disabled state from every member
  // and refuses to apply status when a member is missing or its auth_index changed.
  const client = new QueryClient();
  const baseGrouped: ProviderItem = {
    id: 'codex-0',
    connection_member_ids: ['codex-0', 'codex-1'],
    auth_index: 'ax-0',
    auth_indexes: ['ax-0', 'ax-1'],
    family: 'codex',
    name: 'Team',
    protocol: 'OpenAI Responses',
    disabled: false,
    key_configured: true,
  };
  const makeSnapshot = (statuses: Array<{ id: string; family: string; auth_index?: string; disabled: boolean }>) => ({
    revision: 'rev-1',
    stored_layout: 'v8',
    scalars: {} as never,
    supported_keys: [],
    client_keys_total: 0,
    provider_statuses: statuses,
    auth_file_statuses: [],
    oauth_model_aliases: {},
    oauth_excluded_models: {},
  });

  client.setQueryData(QUERY_KEYS.providers(true), { providers: [baseGrouped], total: 1 });
  // 1. All members disabled -> grouped connection becomes disabled.
  applyAuthoritativeSafeSnapshot(client, makeSnapshot([
    { id: 'codex-0', family: 'codex', auth_index: 'ax-0', disabled: true },
    { id: 'codex-1', family: 'codex', auth_index: 'ax-1', disabled: true },
  ]), 2);
  assert.equal(client.getQueryData<{ providers: ProviderItem[] }>(QUERY_KEYS.providers(true))?.providers[0].disabled, true);

  // 2. Mixed state (one enabled, one disabled) -> grouped connection becomes enabled (false).
  applyAuthoritativeSafeSnapshot(client, makeSnapshot([
    { id: 'codex-0', family: 'codex', auth_index: 'ax-0', disabled: true },
    { id: 'codex-1', family: 'codex', auth_index: 'ax-1', disabled: false },
  ]), 3);
  assert.equal(client.getQueryData<{ providers: ProviderItem[] }>(QUERY_KEYS.providers(true))?.providers[0].disabled, false);

  // 3. Reassigned auth_index on member 1 -> leaves cached status untouched for refetch.
  applyAuthoritativeSafeSnapshot(client, makeSnapshot([
    { id: 'codex-0', family: 'codex', auth_index: 'ax-0', disabled: true },
    { id: 'codex-1', family: 'codex', auth_index: 'ax-other', disabled: true },
  ]), 4);
  assert.equal(client.getQueryData<{ providers: ProviderItem[] }>(QUERY_KEYS.providers(true))?.providers[0].disabled, false);

  // 4. Missing member -> leaves cached status untouched.
  applyAuthoritativeSafeSnapshot(client, makeSnapshot([
    { id: 'codex-0', family: 'codex', auth_index: 'ax-0', disabled: true },
  ]), 5);
  assert.equal(client.getQueryData<{ providers: ProviderItem[] }>(QUERY_KEYS.providers(true))?.providers[0].disabled, false);
  client.clear();
});

test('reconcilePreferenceKeys reports honest completion across unloaded, failing, and overlapping reads', async () => {
  const originalGet = api.getPreferences;
  const client = new QueryClient();
  try {
    // Unloaded cache without loadIfMissing returns false without fetching.
    let fetchCount = 0;
    api.getPreferences = async () => {
      fetchCount++;
      return { provider_icons: { 'codex-0': 'OpenAI' } };
    };
    assert.equal(await reconcilePreferenceKeys(client, ['provider_icons']), false);
    assert.equal(fetchCount, 0);

    // With loadIfMissing: true, hydrates cache and returns true.
    assert.equal(await reconcilePreferenceKeys(client, ['provider_icons'], { loadIfMissing: true }), true);
    assert.equal(fetchCount, 1);
    assert.deepEqual(
      client.getQueryData<Record<string, unknown>>(QUERY_KEYS.preferences)?.provider_icons,
      { 'codex-0': 'OpenAI' },
    );

    // Fetch failure returns false.
    api.getPreferences = async () => { throw new Error('network down'); };
    assert.equal(await reconcilePreferenceKeys(client, ['provider_icons']), false);

    // Overlapping calls across root client and a route-scoped proxy share QueryCache bookkeeping:
    // first call waits for the superseding call and returns true only after the newer response lands.
    const routeClient = createRouteScopedQueryClient(client, '/model-square');
    const resolvers: Array<(v: Record<string, unknown>) => void> = [];
    api.getPreferences = () => new Promise<Record<string, unknown>>((resolve) => { resolvers.push(resolve); });
    const first = reconcilePreferenceKeys(client, ['provider_icons']);
    const second = reconcilePreferenceKeys(routeClient, ['provider_balance_pins']);
    resolvers[0]({ provider_icons: { 'codex-0': 'Stale' }, provider_balance_pins: { 'codex-0': '9' } });
    resolvers[1]({ provider_icons: { 'codex-0': 'Fresh' }, provider_balance_pins: { 'codex-0': '1' } });
    assert.deepEqual(await Promise.all([first, second]), [true, true]);
    assert.deepEqual(client.getQueryData<Record<string, unknown>>(QUERY_KEYS.preferences), {
      provider_icons: { 'codex-0': 'Fresh' },
      provider_balance_pins: { 'codex-0': '1' },
    });
  } finally {
    api.getPreferences = originalGet;
    client.clear();
  }
});

test('reconcilePreferenceKeys honors requiredKeys so non-required retries do not fail icon refresh and reconciles all positional orders', async () => {
  const client = new QueryClient();
  const originalGet = api.getPreferences;
  try {
    client.setQueryData(QUERY_KEYS.preferences, {
      provider_icons: { 'codex-1': 'Old' },
      provider_order: ['codex-0', 'codex-1'],
      provider_balance_pins: { 'codex-0': '0' },
    });
    api.getPreferences = async () => ({
      provider_icons: { 'codex-2': 'Shifted' },
      provider_order: ['codex-0', 'codex-2'],
      provider_balance_pins: { 'codex-0': '1' },
    });
    const ok = await reconcilePreferenceKeys(
      client,
      ['provider_icons', 'provider_balance_pins', 'provider_order'],
      { loadIfMissing: true, requiredKeys: ['provider_icons'] },
    );
    assert.equal(ok, true);
    assert.deepEqual(client.getQueryData<Record<string, unknown>>(QUERY_KEYS.preferences), {
      provider_icons: { 'codex-2': 'Shifted' },
      provider_order: ['codex-0', 'codex-2'],
      provider_balance_pins: { 'codex-0': '1' },
    });
  } finally {
    api.getPreferences = originalGet;
    client.clear();
  }
});

test('apiConnectionAccountIDs, key tooltip items, and search handle provider default, key overrides, and sanitized summaries', () => {
  const compat: ProviderItem = {
    id: 'openai-compat-0',
    family: 'openai-compatibility',
    name: 'Relay',
    protocol: 'OpenAI Chat Completions',
    account_id: 'org-default',
    disabled: false,
    key_configured: true,
    key_entries: [
      { index: 0, api_key: 'sk-1' },
      { index: 1, api_key: 'sk-2', account_id: 'org-override' },
    ],
  };
  assert.deepEqual(apiConnectionAccountIDs(compat), ['org-default', 'org-override']);
  assert.deepEqual(
    apiConnectionKeyAccountItems(compat, (n) => `Key #${n}`),
    ['Key #1: org-default', 'Key #2: org-override'],
  );
  assert.equal(matchesApiConnectionSearch(compat, 'override'), true);
  assert.equal(matchesApiConnectionSearch(compat, 'org-default'), true);

  const sanitizedNative: ProviderItem = {
    id: 'claude-0',
    family: 'claude',
    name: 'Team Claude',
    protocol: 'Anthropic Messages',
    key_account_ids: ['acct-alpha', 'acct-beta'],
    disabled: false,
    key_configured: true,
  };
  assert.deepEqual(apiConnectionAccountIDs(sanitizedNative), ['acct-alpha', 'acct-beta']);
  assert.deepEqual(apiConnectionKeyAccountItems(sanitizedNative, (n) => `Key #${n}`), ['acct-alpha', 'acct-beta']);
  assert.equal(matchesApiConnectionSearch(sanitizedNative, 'beta'), true);

  const noAccount: ProviderItem = {
    id: 'codex-0',
    family: 'codex',
    name: 'Plain Codex',
    protocol: 'OpenAI Responses',
    disabled: false,
    key_configured: true,
    key_entries: [{ index: 0, api_key: 'sk-plain' }],
  };
  assert.deepEqual(apiConnectionAccountIDs(noAccount), []);
  assert.equal(apiConnectionKeyAccountItems(noAccount, (n) => `Key #${n}`), undefined);

  // Untouched account_id fields are omitted on save (preventing stale-editor overwrites),
  // while compat -> native family changes preserve untouched inheritance and allow explicit clearing.
  assert.equal(
    resolveProviderAccountIdEdit({ draftAccountId: 'org-default', targetFamily: 'openai-compatibility', editingConnection: compat }),
    undefined,
  );
  assert.equal(
    resolveProviderAccountIdEdit({ draftAccountId: '  org-next  ', targetFamily: 'openai-compatibility', editingConnection: compat }),
    'org-next',
  );
  assert.equal(
    resolveProviderAccountIdEdit({ draftAccountId: '   ', targetFamily: 'openai-compatibility', editingConnection: compat }),
    '',
  );
  assert.equal(
    resolveProviderAccountIdEdit({ draftAccountId: 'org-default', targetFamily: 'claude', editingConnection: compat }),
    undefined,
  );
  // Editing the compatibility default before switching to native sends the move-time default edit separately.
  assert.equal(
    resolveProviderAccountIdEdit({ draftAccountId: '  org-v2  ', targetFamily: 'claude', editingConnection: compat }),
    'org-v2',
  );
  assert.equal(
    resolveProviderAccountIdEdit({ draftAccountId: '', targetFamily: 'claude', editingConnection: compat }),
    '',
  );

  const compatKeys = [
    { id: 'k0', apiKey: 'sk-1', accountId: '', storedAccountId: '', accountIdAction: 'inherit' as const, storedIndex: 0 },
    { id: 'k1', apiKey: 'sk-2', accountId: 'org-override', storedAccountId: 'org-override', accountIdAction: 'unchanged' as const, storedIndex: 1 },
  ];
  // Same-family unrelated edit omits both keys' account_id.
  assert.equal(
    resolveKeyAccountIdEdit(compatKeys[0], { isEditing: true, targetFamily: 'openai-compatibility', isMovingFromCompatToNative: false }),
    undefined,
  );
  assert.equal(
    resolveKeyAccountIdEdit(compatKeys[1], { isEditing: true, targetFamily: 'openai-compatibility', isMovingFromCompatToNative: false }),
    undefined,
  );

  // Switching compat -> claude materializes provider default onto blank inherited keys.
  const movedKeys = transitionKeysAccountIDForFamily(compatKeys, 'openai-compatibility', 'claude', 'org-default');
  assert.equal(movedKeys[0].accountId, 'org-default');
  assert.equal(movedKeys[0].accountIdAction, 'inherit');
  assert.equal(movedKeys[1].accountId, 'org-override');
  assert.equal(movedKeys[1].accountIdAction, 'unchanged');

  // Saving compat -> claude untouched omits account_id so backend applies any default edit only to keys still inheriting.
  assert.equal(
    resolveKeyAccountIdEdit(movedKeys[0], { isEditing: true, targetFamily: 'claude', isMovingFromCompatToNative: true }),
    undefined,
  );
  const editedDefaultMoved = transitionKeysAccountIDForFamily(compatKeys, 'openai-compatibility', 'claude', 'org-v2');
  assert.equal(
    resolveKeyAccountIdEdit(editedDefaultMoved[0], { isEditing: true, targetFamily: 'claude', isMovingFromCompatToNative: true }),
    undefined,
  );
  // Explicitly clearing the materialized inherited label sends "" to clear it.
  const clearedInherited = editKeyAccountId(movedKeys[0], '', 'claude');
  assert.equal(clearedInherited.accountIdAction, 'clear');
  assert.equal(
    resolveKeyAccountIdEdit(clearedInherited, { isEditing: true, targetFamily: 'claude', isMovingFromCompatToNative: true }),
    '',
  );
  // Newly added keys inheriting on compat -> native moves omit account_id while untouched so live
  // provider defaults govern, send "" when explicitly cleared, and stay "" if added after switching.
  const newCompatKey = { id: 'k-new', apiKey: 'sk-new', accountId: '', accountIdAction: 'inherit' as const };
  const newCompatKeyMoved = transitionKeysAccountIDForFamily([newCompatKey], 'openai-compatibility', 'claude', 'org-default')[0];
  assert.equal(
    resolveKeyAccountIdEdit(newCompatKeyMoved, { isEditing: true, targetFamily: 'claude', isMovingFromCompatToNative: true }),
    undefined,
  );
  assert.equal(
    resolveKeyAccountIdEdit(editKeyAccountId(newCompatKeyMoved, '', 'claude'), { isEditing: true, targetFamily: 'claude', isMovingFromCompatToNative: true }),
    '',
  );
  assert.equal(
    resolveKeyAccountIdEdit({ accountId: '', storedAccountId: undefined, accountIdAction: 'unchanged' }, { isEditing: true, targetFamily: 'claude', isMovingFromCompatToNative: true }),
    '',
  );
  assert.equal(
    resolveKeyAccountIdEdit(editKeyAccountId({ id: 'k-native', apiKey: 'sk-n', accountId: '', accountIdAction: 'unchanged' }, 'acct-new', 'claude'), { isEditing: true, targetFamily: 'claude', isMovingFromCompatToNative: true }),
    'acct-new',
  );
  // Switching back claude -> compat without editing restores blank inheritance.
  const restoredKeys = transitionKeysAccountIDForFamily(movedKeys, 'claude', 'openai-compatibility', 'org-default');
  assert.equal(restoredKeys[0].accountId, '');
  assert.equal(restoredKeys[0].accountIdAction, 'inherit');

  // Clearing a materialized default on native, switching back to compat (even with blank compat default),
  // and returning to native preserves the explicit clear independently of the provider default.
  const backOnCompat = transitionKeysAccountIDForFamily([clearedInherited, movedKeys[1]], 'claude', 'openai-compatibility', 'org-default');
  assert.equal(backOnCompat[0].accountId, '');
  assert.equal(backOnCompat[0].accountIdAction, 'clear');
  assert.equal(
    resolveKeyAccountIdEdit(backOnCompat[0], { isEditing: true, targetFamily: 'openai-compatibility', isMovingFromCompatToNative: false }),
    undefined,
  );
  const backToNativeNonEmpty = transitionKeysAccountIDForFamily(backOnCompat, 'openai-compatibility', 'claude', 'org-default');
  assert.equal(backToNativeNonEmpty[0].accountId, '');
  assert.equal(
    resolveKeyAccountIdEdit(backToNativeNonEmpty[0], { isEditing: true, targetFamily: 'claude', isMovingFromCompatToNative: true }),
    '',
  );
  const backToNativeBlankDefault = transitionKeysAccountIDForFamily(backOnCompat, 'openai-compatibility', 'claude', '');
  assert.equal(backToNativeBlankDefault[0].accountId, '');
  assert.equal(
    resolveKeyAccountIdEdit(backToNativeBlankDefault[0], { isEditing: true, targetFamily: 'claude', isMovingFromCompatToNative: true }),
    '',
  );

  // Clearing a stored per-key override on native, switching back to compat, and returning to native
  // also preserves the explicit clear instead of refilling with the compatibility default.
  const clearedOverride = editKeyAccountId(movedKeys[1], '', 'claude');
  assert.equal(clearedOverride.accountIdAction, 'clear');
  const overrideBackOnCompat = transitionKeysAccountIDForFamily([movedKeys[0], clearedOverride], 'claude', 'openai-compatibility', 'org-default');
  assert.equal(
    resolveKeyAccountIdEdit(overrideBackOnCompat[1], { isEditing: true, targetFamily: 'openai-compatibility', isMovingFromCompatToNative: false }),
    '',
  );
  const overrideBackOnNative = transitionKeysAccountIDForFamily(overrideBackOnCompat, 'openai-compatibility', 'claude', 'org-default');
  assert.equal(overrideBackOnNative[1].accountId, '');
  assert.equal(
    resolveKeyAccountIdEdit(overrideBackOnNative[1], { isEditing: true, targetFamily: 'claude', isMovingFromCompatToNative: true }),
    '',
  );

  // Native-origin round trip through openai-compatibility back to Claude submits the materialized
  // default instead of omitting it, because persisted Claude config has no compatibility default.
  const nativeKeys = [
    { id: 'n0', apiKey: 'sk-cl-1', accountId: '', storedAccountId: '', accountIdAction: 'unchanged' as const, storedIndex: 0 },
  ];
  const nativeToCompat = transitionKeysAccountIDForFamily(nativeKeys, 'claude', 'openai-compatibility', '');
  const backToClaude = transitionKeysAccountIDForFamily(nativeToCompat, 'openai-compatibility', 'claude', 'org-default');
  assert.equal(backToClaude[0].accountId, 'org-default');
  assert.equal(backToClaude[0].accountIdAction, 'inherit');
  assert.equal(
    resolveKeyAccountIdEdit(backToClaude[0], { isEditing: true, targetFamily: 'claude', isMovingFromCompatToNative: false }),
    'org-default',
  );
});

test('mergeApiConnectionBalancesResponse preserves distinct official providers sharing a grouped provider_id and filterEnabledConnectionBalances keeps anchor order', () => {
  const dsReading = {
    provider_id: 'codex-0',
    official_provider: 'deepseek' as const,
    display_name: 'Mixed',
    name: 'Mixed',
    base_url: 'https://api.deepseek.com/v1',
    keys: [{ key_index: 0, key_mask: 'sk-…1', status: 'ok' as const, observed_at_ms: 100 }],
  };
  const ocReading = {
    provider_id: 'codex-0',
    official_provider: 'opencode-go' as const,
    display_name: 'Mixed',
    name: 'Mixed',
    base_url: 'https://opencode.ai/zen/go/v1',
    keys: [{ key_index: 1, key_mask: 'sk-…2', status: 'ok' as const, observed_at_ms: 100 }],
  };
  const dsUpdated = {
    ...dsReading,
    keys: [{ key_index: 0, key_mask: 'sk-…1', status: 'ok' as const, observed_at_ms: 200 }],
  };
  const merged = mergeApiConnectionBalancesResponse(
    { providers: [dsReading, ocReading] },
    { providers: [dsUpdated] },
    { provider_id: 'codex-0', key_index: 0 },
  );
  assert.equal(merged.providers.length, 2);
  assert.equal(merged.providers[0].official_provider, 'deepseek');
  assert.equal(merged.providers[0].keys[0].observed_at_ms, 200);
  assert.equal(merged.providers[1].official_provider, 'opencode-go');

  const enabledMap = filterEnabledConnectionBalances(merged.providers, new Set(['codex-0']));
  assert.equal(enabledMap.get('codex-0')?.official_provider, 'deepseek');
});

test('an address opens the connection it was made for, not the one that took its place', () => {
  const connection = (id: string, rest: Partial<ProviderItem> = {}) => ({ id, name: '', family: 'openai-compatibility', ...rest }) as ProviderItem;
  const first = connection('openai-compatibility:0', { name: 'First', auth_index: 'auth-first' });
  const second = connection('openai-compatibility:1', { name: 'Second', auth_index: 'auth-second', auth_indexes: ['auth-second', 'auth-spare'] });
  assert.equal(findAddressedConnection([first, second], 'auth-second'), second);
  assert.equal(findAddressedConnection([first, second], 'AUTH-SPARE'), second);
  // The first one is removed, and the second moves up into its id.
  const moved = { ...second, id: first.id };
  assert.equal(findAddressedConnection([moved], 'auth-first'), undefined);
  assert.equal(findAddressedConnection([moved], 'auth-second'), moved);
  // A key two connections share tells neither from the other.
  assert.equal(findAddressedConnection([first, { ...second, auth_index: 'auth-first' }], 'auth-first'), undefined);
  // An exact id wins over an earlier connection that merely shares the word as its name.
  const namesake = connection('claude:0', { name: 'openai-compatibility:1' });
  assert.equal(findAddressedConnection([namesake, second], 'openai-compatibility:1'), second);
  assert.equal(findAddressedConnection([first, second], 'openai-compatibility'), first);
});
