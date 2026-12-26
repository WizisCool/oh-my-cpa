/**
 * What a configuration save sends (apps/web/src/features/config/components/configPatch.ts), and
 * the schema it is computed over.
 */
import assert from 'node:assert/strict';
import { test } from 'vitest';
import { parseDocument } from 'yaml';

import { getFieldSemanticValue, isConfigSemanticallyEqual, updateFieldWithBaseline } from '../../src/features/config/components/configDirty.ts';
import { computeConfigChanges, rebaseDraft } from '../../src/features/config/components/configPatch.ts';
import { visualDiff } from '../../src/features/config/components/configDiff.ts';
import {
  findRe2PatternProblem,
  patternRulesRowsToWire,
  rebasePatternRulesDraft,
  reconcileWirePatternRows,
  validatePatternRuleRows,
} from '../../src/features/config/components/PatternRulesEditor.tsx';
import { validateGoRe2Pattern } from '../../src/features/config/components/goRegex.ts';
import {
  parseGoDurationNs,
  parseStrictFiniteNumber,
  trimGoSpace,
  validateConfigScalarFields,
  validateConfigStringFields,
  validateCooldownStatusCode,
  validateHttpHeaderValue,
  validateMin100msDuration,
  validateTrimmedPositiveDuration,
  validateUnitInterval,
  validateWholeSecondDuration,
} from '../../src/features/config/components/goDuration.ts';
import { rebaseStringMapDraft, stringMapRowsToWire } from '../../src/features/config/components/StringMapEditor.tsx';
import {
  generateServerId,
  isValidServerId,
  reconcileServerIdDraft,
  validateServerIdInput,
} from '../../src/features/config/components/ServerIdField.tsx';
import { writePayloadCategory } from '../../src/features/config/components/payloadRules.ts';
import { CONFIG_UNCHANGED_SENTINEL } from '../../src/features/config/components/configRedaction.ts';
import {
  configControlWidth,
  configField,
  configFieldChanges,
  describeConfigValue,
  searchConfigFields,
} from '../../src/features/config/components/configFields.ts';
import {
  GOOGLE_ULTRA_PRESETS,
  getGoogleUltraPreset,
  matchGoogleUltraPreset,
} from '../../src/features/config/components/googleUltraPresets.ts';
import { clientIconId } from '../../src/shared/types/clientAgents.ts';
import {
  ALL_CONFIG_FIELDS,
  ANTIGRAVITY_REFRESH_MODES,
  CONFIG_GROUPS,
  KV_STORE_SYNC_MODES,
  type ConfigFieldDefinition,
} from '../../src/shared/types/configSchema.ts';

// The top-level sections CPA v8 accepts. A name outside them is refused by CPA as
// an unknown section or a legacy field, so an editor field placed there could
// never be saved.
const V8_SECTIONS = new Set([
  'models', 'server', 'management', 'access', 'credentials', 'routing', 'requests', 'oauth',
  'multimedia', 'observability', 'plugins', 'quota-exceeded', 'api-keys', 'client', 'upstream',
]);

function field(id: string): ConfigFieldDefinition {
  const found = ALL_CONFIG_FIELDS.find((item) => item.id === id);
  assert.ok(found, id);
  return found;
}

const SERVER_YAML = `# gateway
server:
    port: 8317
observability:
    logs:
        debug: false
access:
    api-keys:
        - __OMC_SECRET_SENTINEL_1__
requests:
    payload:
        default:
            - models:
                - name: gpt-5
              params:
                temperature: 0.2
`;

test('every editor field lives in a CPA v8 section', () => {
  for (const item of ALL_CONFIG_FIELDS) {
    for (const yamlPath of [item.yamlPath, ...(item.legacyYamlPath ? [item.legacyYamlPath] : [])]) {
      assert.ok(V8_SECTIONS.has(yamlPath[0]), `${item.id} is placed at ${yamlPath.join('.')}`);
      assert.ok(yamlPath.length >= 2, `${item.id} names a whole section`);
    }
  }
});

test('an untouched draft sends nothing, and formatting alone is not a change', () => {
  const server = parseDocument(SERVER_YAML);
  assert.deepEqual(computeConfigChanges(server, parseDocument(SERVER_YAML)), []);
  const reformatted = parseDocument(`access: {api-keys: [__OMC_SECRET_SENTINEL_1__]}
server: {port: 8317}
observability: {logs: {debug: false}}
requests:
  payload:
    default:
      - params: {temperature: 0.2}
        models: [{name: gpt-5}]
`);
  assert.deepEqual(computeConfigChanges(server, reformatted), []);
});

test('an edited setting is sent at its own path and nothing else is', () => {
  const server = parseDocument(SERVER_YAML);
  const draft = parseDocument(SERVER_YAML);
  updateFieldWithBaseline(draft, server, field('debug'), true);
  updateFieldWithBaseline(draft, server, field('requestRetry'), 5);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['observability', 'logs', 'debug'], value: true },
    // The fixture has no routing section, so the whole new section is one value.
    { path: ['routing'], value: { retry: { 'request-retry': 5 } } },
  ]);
});

test('a cleared setting is removed so CPA falls back to its default', () => {
  const server = parseDocument(SERVER_YAML);
  const draft = parseDocument(SERVER_YAML);
  draft.deleteIn(['server', 'port']);
  assert.deepEqual(computeConfigChanges(server, draft), [{ path: ['server', 'port'], remove: true }]);
});

test('a list is replaced whole, sentinels included, for the server to restore', () => {
  const server = parseDocument(SERVER_YAML);
  const draft = parseDocument(SERVER_YAML);
  updateFieldWithBaseline(draft, server, field('apiKeys'), ['__OMC_SECRET_SENTINEL_1__', 'sk-new']);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['access', 'api-keys'], value: ['__OMC_SECRET_SENTINEL_1__', 'sk-new'] },
  ]);
});

test('payload rules are sent per category, and map key order is not a change', () => {
  const server = parseDocument(SERVER_YAML);
  const draft = parseDocument(SERVER_YAML);
  writePayloadCategory(draft, 'default', [{ params: { temperature: 0.2 }, models: [{ name: 'gpt-5' }] }]);
  assert.deepEqual(computeConfigChanges(server, draft), []);
  writePayloadCategory(draft, 'filter', [{ models: [{ name: 'gpt-5' }], params: ['metadata'] }]);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['requests', 'payload', 'filter'], value: [{ models: [{ name: 'gpt-5' }], params: ['metadata'] }] },
  ]);
});

test('a section the server did not have is sent as one value', () => {
  const server = parseDocument('server:\n    port: 8317\n');
  const draft = parseDocument('server:\n    port: 8317\n');
  updateFieldWithBaseline(draft, server, field('debug'), true);
  assert.deepEqual(computeConfigChanges(server, draft), [{ path: ['observability'], value: { logs: { debug: true } } }]);
});

// A save names its path as deeply as the server already nests a map: only the maps both sides
// hold are descended into, and a map the server never had travels whole.
test('an OAuth provider switch is sent at the deepest path the server already has', () => {
  const bare = parseDocument(SERVER_YAML);
  const bareDraft = parseDocument(SERVER_YAML);
  updateFieldWithBaseline(bareDraft, bare, field('codexLiveEnabled'), true);
  assert.deepEqual(computeConfigChanges(bare, bareDraft), [
    { path: ['oauth'], value: { providers: { codex: { 'live-media-relay': { enabled: true } } } } },
  ]);

  const providerYaml = `${SERVER_YAML}oauth:\n    providers:\n        codex:\n            header-defaults:\n                user-agent: codex\n`;
  const provider = parseDocument(providerYaml);
  const providerDraft = parseDocument(providerYaml);
  updateFieldWithBaseline(providerDraft, provider, field('codexLiveEnabled'), true);
  assert.deepEqual(computeConfigChanges(provider, providerDraft), [
    { path: ['oauth', 'providers', 'codex', 'live-media-relay'], value: { enabled: true } },
  ]);

  const relayYaml = `${SERVER_YAML}oauth:\n    providers:\n        codex:\n            live-media-relay:\n                max-sessions: 32\n`;
  const relay = parseDocument(relayYaml);
  const relayDraft = parseDocument(relayYaml);
  updateFieldWithBaseline(relayDraft, relay, field('codexLiveEnabled'), true);
  assert.deepEqual(computeConfigChanges(relay, relayDraft), [
    { path: ['oauth', 'providers', 'codex', 'live-media-relay', 'enabled'], value: true },
  ]);
});

for (const setting of [
  {
    id: 'trustedProxies',
    groupId: 'grp_service',
    path: ['server', 'trusted-proxies'],
    yaml: 'server:\n    trusted-proxies: [127.0.0.1]\n',
    initial: ['127.0.0.1'],
    edited: ['127.0.0.1', '10.0.0.0/8'],
  },
  {
    id: 'claudeHeaderNativeEntrypoints',
    groupId: 'grp_claude_headers',
    path: ['upstream', 'claude', 'header-defaults', 'native-entrypoints'],
    yaml: `${SERVER_YAML}upstream:
    claude:
        tool-search: false
        header-defaults:
            user-agent: claude-cli/2.1.0
            stabilize-device-profile: true
            native-entrypoints: [custom-ide]
            anthropic-beta-strip: [cache-diagnosis-2026-04-07]
            anthropic-beta-append: [context-1m-2025-08-07]
            inject-diagnostics: false
            client-request-id: passthrough
            operator-extra: retained # unmodeled sibling
`,
    initial: ['custom-ide'],
    // CPA owns case folding and deduplication; the editor must transport free-form labels.
    edited: ['custom-ide', 'T3-Code', 't3-code'],
  },
  {
    id: 'routingSessionAffinityRebindOnModels',
    groupId: 'grp_routing_affinity',
    path: ['routing', 'session-affinity-rebind-on-models'],
    yaml: `${SERVER_YAML}routing:
    strategy: round-robin
    session-affinity: true
    session-affinity-ttl: 1h
    session-affinity-rebind-on: quota
    session-affinity-rebind-on-models: [claude-fable-5-2] # keep pinned
`,
    initial: ['claude-fable-5-2'],
    // CPA owns case folding and thinking-suffix normalization; transport raw model IDs.
    edited: ['claude-fable-5-2', 'Claude-Opus-4-6(high)'],
  },
  {
    id: 'codexExtraUserAgents',
    groupId: 'grp_codex_behavior',
    path: ['client', 'codex', 'extra-user-agents'],
    yaml: `${SERVER_YAML}client:
    codex:
        optimize-multi-agent-v2: true
        enable-apply-patch: true
        extra-user-agents: [orca_desktop] # keep sibling settings
`,
    initial: ['orca_desktop'],
    // CPA handles trimming, deduplication, and case-insensitive prefix matching.
    edited: ['orca_desktop', 'orca_desktop/'],
  },
]) {
  test(`${setting.id} reads, replaces and clears a list without changing sibling settings`, () => {
    const listField = field(setting.id);
    assert.equal(listField.type, 'string_list');
    assert.ok(CONFIG_GROUPS.find((group) => group.id === setting.groupId)?.fieldIds.includes(listField.id));
    const server = parseDocument(setting.yaml);
    const draft = server.clone();
    assert.deepEqual(getFieldSemanticValue(server, listField), setting.initial);
    assert.deepEqual(computeConfigChanges(server, draft), []);

    updateFieldWithBaseline(draft, server, listField, setting.edited);
    assert.deepEqual(computeConfigChanges(server, draft), [{ path: setting.path, value: setting.edited }]);
    const readback = parseDocument(draft.toString());
    assert.deepEqual(getFieldSemanticValue(readback, listField), setting.edited);
    const expected = server.clone();
    expected.setIn(setting.path, setting.edited);
    assert.deepEqual(readback.toJS(), expected.toJS());

    const cleared = readback.clone();
    updateFieldWithBaseline(cleared, readback, listField, []);
    assert.deepEqual(computeConfigChanges(readback, cleared), [{ path: setting.path, remove: true }]);
    expected.deleteIn(setting.path);
    assert.deepEqual(parseDocument(cleared.toString()).toJS(), expected.toJS());

    const absent = parseDocument(cleared.toString());
    const empty = absent.clone();
    updateFieldWithBaseline(empty, absent, listField, []);
    assert.deepEqual(computeConfigChanges(absent, empty), [], 'an absent list stays unconfigured');
    updateFieldWithBaseline(empty, absent, listField, setting.edited);
    assert.deepEqual(computeConfigChanges(absent, empty), [{ path: setting.path, value: setting.edited }]);

    updateFieldWithBaseline(draft, server, listField, setting.initial);
    assert.equal(draft.toString(), server.toString(), 'reverting restores the original nodes and comments');
  });
}

test('codexExtraUserAgents sits beside client.codex fields, omits empty defaults, and removes the key when cleared', () => {
  const extraUaField = field('codexExtraUserAgents');
  assert.equal(extraUaField.sectionId, 'providers');
  assert.equal(extraUaField.type, 'string_list');
  assert.equal(extraUaField.labelKey, 'cfg.f_codex_extra_user_agents');
  assert.equal(extraUaField.descKey, 'cfg.f_codex_extra_user_agents_desc');
  assert.deepEqual(extraUaField.yamlPath, ['client', 'codex', 'extra-user-agents']);
  assert.equal(extraUaField.legacyYamlPath, undefined);
  assert.equal(extraUaField.defaultValue, undefined);
  assert.equal(extraUaField.placeholder, 'orca_desktop');
  assert.ok(extraUaField.keywords?.includes('codex'));
  assert.ok(extraUaField.keywords?.includes('user-agent'));
  assert.ok(extraUaField.keywords?.includes('originator'));

  const codexGroup = CONFIG_GROUPS.find((group) => group.id === 'grp_codex_behavior');
  assert.ok(codexGroup);
  assert.equal(
    codexGroup.fieldIds.indexOf('codexExtraUserAgents'),
    codexGroup.fieldIds.indexOf('codexEnableApplyPatch') + 1,
  );

  // Absent client section materializes client.codex on add and prunes empty ancestors on clear.
  const bareServer = parseDocument(SERVER_YAML);
  const bareDraft = bareServer.clone();
  assert.equal(getFieldSemanticValue(bareServer, extraUaField), undefined);
  updateFieldWithBaseline(bareDraft, bareServer, extraUaField, []);
  assert.deepEqual(computeConfigChanges(bareServer, bareDraft), []);
  assert.equal(bareDraft.toString(), bareServer.toString());

  updateFieldWithBaseline(bareDraft, bareServer, extraUaField, ['orca_desktop', 'orca_desktop/']);
  assert.deepEqual(computeConfigChanges(bareServer, bareDraft), [
    { path: ['client'], value: { codex: { 'extra-user-agents': ['orca_desktop', 'orca_desktop/'] } } },
  ]);
  updateFieldWithBaseline(bareDraft, bareServer, extraUaField, []);
  assert.equal(bareDraft.has('client'), false);
  assert.equal(bareDraft.toString(), bareServer.toString());

  // Existing explicit empty list stays clean until modified, and clearing removes the key.
  const explicitEmptyYaml = 'client:\n  codex:\n    extra-user-agents: []\n';
  const emptyServer = parseDocument(explicitEmptyYaml);
  const emptyDraft = emptyServer.clone();
  assert.deepEqual(getFieldSemanticValue(emptyServer, extraUaField), []);
  assert.equal(isConfigSemanticallyEqual(emptyDraft, emptyServer, ALL_CONFIG_FIELDS), true);
  updateFieldWithBaseline(emptyDraft, emptyServer, extraUaField, []);
  assert.equal(emptyDraft.toString(), explicitEmptyYaml);
  assert.deepEqual(computeConfigChanges(emptyServer, emptyDraft), []);
});

test('a draft is carried over onto a newer baseline without undoing what it did not see', () => {
  const base = parseDocument(SERVER_YAML);
  const draft = parseDocument(SERVER_YAML);
  updateFieldWithBaseline(draft, base, field('debug'), true);
  // Another session changed the port, and CPA added a default when it converted the file.
  const newer = SERVER_YAML.replace('port: 8317', 'port: 9000') + 'server-extra: true\n';
  const rebased = parseDocument(rebaseDraft(base, draft, newer) ?? '');
  assert.equal(rebased.getIn(['server', 'port']), 9000);
  assert.equal(rebased.get('server-extra'), true);
  assert.equal(rebased.getIn(['observability', 'logs', 'debug']), true);
  // Against its new baseline, the carried-over draft sends only its own edit.
  assert.deepEqual(computeConfigChanges(parseDocument(newer), rebased), [
    { path: ['observability', 'logs', 'debug'], value: true },
  ]);
});

test('a new nested map merges into a newer baseline without dropping siblings', () => {
  const base = parseDocument(SERVER_YAML);
  const draft = parseDocument(SERVER_YAML);
  updateFieldWithBaseline(draft, base, field('kvStorePath'), '/data/cpa/kv.db');
  const newer = SERVER_YAML.replace(
    'port: 8317',
    'port: 8317\n    kv-store:\n        disabled: true\n        operator-extra: retained',
  );

  const rebased = parseDocument(rebaseDraft(base, draft, newer) ?? '');
  assert.equal(rebased.getIn(['server', 'port']), 8317, 'the newer server map is retained');
  assert.equal(rebased.getIn(['server', 'kv-store', 'disabled']), true, 'a newer sibling is retained');
  assert.equal(rebased.getIn(['server', 'kv-store', 'operator-extra']), 'retained');
  assert.equal(rebased.getIn(['server', 'kv-store', 'path']), '/data/cpa/kv.db');
  assert.deepEqual(computeConfigChanges(parseDocument(newer), rebased), [
    { path: ['server', 'kv-store', 'path'], value: '/data/cpa/kv.db' },
  ]);

  // The same merge applies when the whole parent map is new.
  const nestedBase = parseDocument(SERVER_YAML.replace('server:\n    port: 8317\n', ''));
  const nestedDraft = parseDocument(nestedBase.toString());
  updateFieldWithBaseline(nestedDraft, nestedBase, field('kvStorePath'), '/nested/kv.db');
  const nested = parseDocument(rebaseDraft(nestedBase, nestedDraft, newer) ?? '');
  assert.equal(nested.getIn(['server', 'port']), 8317);
  assert.equal(nested.getIn(['server', 'kv-store', 'disabled']), true);
  assert.equal(nested.getIn(['server', 'kv-store', 'operator-extra']), 'retained');
  assert.equal(nested.getIn(['server', 'kv-store', 'path']), '/nested/kv.db');
  assert.deepEqual(computeConfigChanges(parseDocument(newer), nested), [
    { path: ['server', 'kv-store', 'path'], value: '/nested/kv.db' },
  ]);
});

test('rebase keeps newer siblings beside an existing map edit, its removal and a type replacement', () => {
  const configured = SERVER_YAML.replace(
    'port: 8317',
    'port: 8317\n    kv-store:\n        disabled: true\n        path: /old/kv.db',
  );
  const base = parseDocument(configured);
  const draft = parseDocument(configured);
  updateFieldWithBaseline(draft, base, field('kvStorePath'), '/new/kv.db');
  const newer = configured.replace('/old/kv.db', '/concurrent/kv.db').replace(
    'disabled: true',
    'disabled: true\n        operator-extra: retained',
  );

  const rebased = parseDocument(rebaseDraft(base, draft, newer) ?? '');
  assert.equal(rebased.getIn(['server', 'kv-store', 'path']), '/new/kv.db');
  assert.equal(rebased.getIn(['server', 'kv-store', 'disabled']), true);
  assert.equal(rebased.getIn(['server', 'kv-store', 'operator-extra']), 'retained');
  assert.deepEqual(computeConfigChanges(parseDocument(newer), rebased), [
    { path: ['server', 'kv-store', 'path'], value: '/new/kv.db' },
  ]);

  const removeBase = parseDocument(newer);
  const removeDraft = parseDocument(newer);
  updateFieldWithBaseline(removeDraft, removeBase, field('kvStorePath'), '');
  const removed = parseDocument(rebaseDraft(removeBase, removeDraft, newer) ?? '');
  assert.equal(removed.hasIn(['server', 'kv-store', 'path']), false);
  assert.equal(removed.getIn(['server', 'kv-store', 'disabled']), true);
  assert.equal(removed.getIn(['server', 'kv-store', 'operator-extra']), 'retained');
  assert.deepEqual(computeConfigChanges(parseDocument(newer), removed), [
    { path: ['server', 'kv-store', 'path'], remove: true },
  ]);

  const replaced = parseDocument(rebaseDraft(
    parseDocument('server:\n    kv-store:\n        path: /old/kv.db\n'),
    parseDocument('server:\n    kv-store: false\n'),
    'server:\n    kv-store:\n        disabled: true\n        operator-extra: retained\n',
  ) ?? '');
  assert.equal(replaced.getIn(['server', 'kv-store']), false, 'a value that is not a map still replaces whole');
});

test('a draft without edits takes the newer baseline as it is', () => {
  const newer = SERVER_YAML.replace('port: 8317', 'port: 9000');
  assert.equal(rebaseDraft(parseDocument(SERVER_YAML), parseDocument(SERVER_YAML), newer), newer);
});

test('an edit that no longer fits the newer document is reported, not dropped', () => {
  const base = parseDocument(SERVER_YAML);
  const draft = parseDocument(SERVER_YAML);
  updateFieldWithBaseline(draft, base, field('debug'), true);
  assert.equal(rebaseDraft(base, draft, 'observability: disabled\n'), null);
});

const CODEX_BEHAVIOR_FIELDS = [
  { id: 'codexOptimizeMultiAgentV2', path: ['client', 'codex', 'optimize-multi-agent-v2'], key: 'optimize-multi-agent-v2' },
  { id: 'codexOrphanDelegationCompatibility', path: ['upstream', 'codex', 'orphan-delegation-compatibility'], key: 'orphan-delegation-compatibility' },
];

for (const setting of CODEX_BEHAVIOR_FIELDS) {
  const canonicalYaml = `${setting.path[0]}:\n  codex:\n    ${setting.key}: true # enabled\n`;
  const historicalYaml = `oauth:\n  providers:\n    codex:\n      ${setting.key}: true # enabled\n`;
  const historicalPath = ['oauth', 'providers', 'codex', setting.key];

  test(`${setting.id} reads and edits CPA's canonical path without creating an alias`, () => {
    const baseline = parseDocument(canonicalYaml);
    const draft = parseDocument(canonicalYaml);
    assert.equal(getFieldSemanticValue(baseline, field(setting.id)), true);
    updateFieldWithBaseline(draft, baseline, field(setting.id), false);
    assert.equal(getFieldSemanticValue(draft, field(setting.id)), false);
    assert.deepEqual(computeConfigChanges(baseline, draft), [{ path: setting.path, value: false }]);
    assert.equal(draft.hasIn(historicalPath), false);
    const reloaded = parseDocument(draft.toString());
    assert.equal(getFieldSemanticValue(reloaded, field(setting.id)), false);
    updateFieldWithBaseline(draft, baseline, field(setting.id), true);
    assert.equal(draft.toString(), baseline.toString(), 'returning to baseline preserves its comments and style');
  });

  test(`${setting.id} keeps early CPA v8 read and write compatibility`, () => {
    const baseline = parseDocument(historicalYaml);
    const draft = parseDocument(historicalYaml);
    assert.equal(getFieldSemanticValue(baseline, field(setting.id)), true);
    updateFieldWithBaseline(draft, baseline, field(setting.id), false);
    assert.deepEqual(computeConfigChanges(baseline, draft), [{ path: historicalPath, value: false }]);
    assert.equal(draft.hasIn(setting.path), false);
    updateFieldWithBaseline(draft, baseline, field(setting.id), true);
    assert.equal(draft.toString(), baseline.toString());
  });

  test(`${setting.id} gives canonical false and null precedence over historical true`, () => {
    for (const value of ['false', 'null']) {
      const yaml = canonicalYaml.replace('true # enabled', value) + historicalYaml;
      const baseline = parseDocument(yaml);
      const draft = parseDocument(yaml);
      assert.equal(getFieldSemanticValue(baseline, field(setting.id)), false);
      updateFieldWithBaseline(draft, baseline, field(setting.id), true);
      assert.deepEqual(computeConfigChanges(baseline, draft), [{ path: setting.path, value: true }]);
      assert.equal(draft.getIn(historicalPath), true);
      updateFieldWithBaseline(draft, baseline, field(setting.id), false);
      assert.equal(draft.toString(), baseline.toString());
    }
  });

  test(`${setting.id} uses the canonical path when omitted and prunes a reverted edit`, () => {
    const baseline = parseDocument('server: {port: 8317}\n');
    const draft = parseDocument(baseline.toString());
    assert.equal(getFieldSemanticValue(baseline, field(setting.id)), false);
    updateFieldWithBaseline(draft, baseline, field(setting.id), true);
    assert.equal(draft.getIn(setting.path), true);
    assert.equal(draft.hasIn(historicalPath), false);
    updateFieldWithBaseline(draft, baseline, field(setting.id), false);
    assert.equal(draft.toString(), baseline.toString());
  });

  test(`${setting.id} edits a path relocated in source without undoing its relocation`, () => {
    for (const [baselineYaml, sourceYaml] of [
      [historicalYaml, canonicalYaml],
      [canonicalYaml, historicalYaml],
      [historicalYaml, canonicalYaml + historicalYaml],
      ['server: {port: 8317}\n', historicalYaml.replace('true # enabled', 'false # disabled')],
    ]) {
      const baseline = parseDocument(baselineYaml);
      const source = parseDocument(sourceYaml);
      const draft = source.clone();
      const originalValue = getFieldSemanticValue(source, field(setting.id));
      updateFieldWithBaseline(draft, baseline, field(setting.id), !originalValue);
      assert.equal(getFieldSemanticValue(draft, field(setting.id)), !originalValue);
      const sourcePath = source.hasIn(setting.path) ? setting.path : historicalPath;
      assert.equal(draft.getIn(sourcePath), !originalValue);
      assert.equal(draft.hasIn(setting.path), source.hasIn(setting.path));
      assert.equal(draft.hasIn(historicalPath), source.hasIn(historicalPath));
      updateFieldWithBaseline(draft, baseline, field(setting.id), originalValue);
      assert.equal(getFieldSemanticValue(draft, field(setting.id)), originalValue);
      assert.equal(draft.toString(), source.toString(), 'visual revert preserves the independent source relocation');
    }
  });

  test(`${setting.id} carries a later edit onto CPA's canonical readback`, () => {
    const sentDraft = parseDocument(historicalYaml);
    const laterDraft = parseDocument(historicalYaml);
    updateFieldWithBaseline(laterDraft, sentDraft, field(setting.id), false);
    const nextYaml = canonicalYaml + 'server: {port: 9000}\n';
    const rebased = parseDocument(rebaseDraft(sentDraft, laterDraft, nextYaml) ?? '');
    assert.equal(getFieldSemanticValue(rebased, field(setting.id)), false);
    assert.equal(rebased.hasIn(historicalPath), false);
    assert.equal(rebased.getIn(['server', 'port']), 9000);
    assert.deepEqual(computeConfigChanges(parseDocument(nextYaml), rebased), [{ path: setting.path, value: false }]);
  });

  test(`${setting.id} carries an edit from an omitted setting onto a canonical readback`, () => {
    const baseline = parseDocument('server: {port: 8317}\n');
    const draft = parseDocument(baseline.toString());
    updateFieldWithBaseline(draft, baseline, field(setting.id), true);
    const nextYaml = canonicalYaml.replace('true # enabled', 'false') + 'server: {port: 9000}\n';
    const rebased = parseDocument(rebaseDraft(baseline, draft, nextYaml) ?? '');
    assert.equal(getFieldSemanticValue(rebased, field(setting.id)), true);
    assert.equal(rebased.hasIn(historicalPath), false);
    assert.deepEqual(computeConfigChanges(parseDocument(nextYaml), rebased), [{ path: setting.path, value: true }]);
  });
}

test('claudeHeaderMinNativeVersion sits beside claudeHeaderUserAgent and round-trips across canonical and legacy paths', () => {
  const minVerField = field('claudeHeaderMinNativeVersion');
  const canonicalPath = ['upstream', 'claude', 'header-defaults', 'min-native-version'];
  const legacyPath = ['oauth', 'providers', 'claude', 'header-defaults', 'min-native-version'];

  assert.equal(minVerField.sectionId, 'providers');
  assert.equal(minVerField.type, 'string');
  assert.equal(minVerField.labelKey, 'cfg.f_claude_min_native_version');
  assert.equal(minVerField.descKey, 'cfg.f_claude_min_native_version_desc');
  assert.deepEqual(minVerField.yamlPath, canonicalPath);
  assert.deepEqual(minVerField.legacyYamlPath, legacyPath);
  assert.equal(minVerField.placeholder, '2.1.321');
  assert.equal(minVerField.defaultValue, undefined);
  assert.equal(minVerField.stringValidation, undefined);
  assert.equal(configControlWidth(minVerField), 'long');

  const claudeHeadersGroup = CONFIG_GROUPS.find((group) => group.id === 'grp_claude_headers');
  assert.ok(claudeHeadersGroup);
  assert.equal(
    claudeHeadersGroup.fieldIds.indexOf('claudeHeaderMinNativeVersion'),
    claudeHeadersGroup.fieldIds.indexOf('claudeHeaderUserAgent') + 1,
  );

  // Discoverable through search by YAML path, keywords, or localized label/description.
  const t = ((key: string) => key) as Parameters<typeof searchConfigFields>[1];
  const findIds = (query: string) => searchConfigFields(query, t).flatMap((group) => group.matchedFieldIds);
  for (const query of ['min-native-version', 'upstream.claude.header-defaults.min-native-version', 'claude passthrough']) {
    assert.ok(findIds(query).includes('claudeHeaderMinNativeVersion'), `expected search "${query}" to match`);
  }

  // Canonical path present: read, edit, change summary, clear/remove, and lossless revert.
  const canonicalYaml = `${SERVER_YAML}upstream:
    claude:
        header-defaults:
            user-agent: "claude-cli/2.1.354 (external, cli)" # keep baseline
            min-native-version: "2.1.321" # floor
`;
  const canonicalServer = parseDocument(canonicalYaml);
  const canonicalDraft = canonicalServer.clone();
  assert.equal(getFieldSemanticValue(canonicalServer, minVerField), '2.1.321');
  assert.deepEqual(computeConfigChanges(canonicalServer, canonicalDraft), []);

  updateFieldWithBaseline(canonicalDraft, canonicalServer, minVerField, '2.1.345');
  assert.deepEqual(computeConfigChanges(canonicalServer, canonicalDraft), [
    { path: canonicalPath, value: '2.1.345' },
  ]);
  assert.equal(canonicalDraft.hasIn(legacyPath), false);
  const canonicalEditSummary = configFieldChanges(canonicalDraft, canonicalServer, new Set());
  assert.deepEqual(
    canonicalEditSummary.map(({ field: f, before, after }) => [
      f.id,
      describeConfigValue(f, before, t),
      describeConfigValue(f, after, t),
    ]),
    [['claudeHeaderMinNativeVersion', '2.1.321', '2.1.345']],
  );

  const canonicalCleared = canonicalServer.clone();
  updateFieldWithBaseline(canonicalCleared, canonicalServer, minVerField, '');
  assert.deepEqual(computeConfigChanges(canonicalServer, canonicalCleared), [
    { path: canonicalPath, remove: true },
  ]);
  assert.equal(canonicalCleared.getIn(['upstream', 'claude', 'header-defaults', 'user-agent']), 'claude-cli/2.1.354 (external, cli)');
  assert.deepEqual(
    configFieldChanges(canonicalCleared, canonicalServer, new Set()).map(({ field: f, before, after }) => [
      f.id,
      describeConfigValue(f, before, t),
      describeConfigValue(f, after, t),
    ]),
    [['claudeHeaderMinNativeVersion', '2.1.321', 'cfg.value_unset']],
  );

  updateFieldWithBaseline(canonicalDraft, canonicalServer, minVerField, '2.1.321');
  assert.equal(canonicalDraft.toString(), canonicalServer.toString(), 'reverting restores comments and quoting');

  // Explicit empty string in canonical or legacy YAML stays clean until edited and reverts losslessly.
  for (const [label, emptyYaml, path] of [
    ['canonical', 'upstream:\n  claude:\n    header-defaults:\n      min-native-version: "" # default\n', canonicalPath],
    ['legacy', 'oauth:\n  providers:\n    claude:\n      header-defaults:\n        min-native-version: "" # default\n', legacyPath],
  ] as const) {
    const emptyServer = parseDocument(emptyYaml);
    const emptyDraft = emptyServer.clone();
    assert.equal(getFieldSemanticValue(emptyServer, minVerField), '', `${label} empty string reads as empty`);
    assert.equal(isConfigSemanticallyEqual(emptyDraft, emptyServer, ALL_CONFIG_FIELDS), true);
    updateFieldWithBaseline(emptyDraft, emptyServer, minVerField, '');
    assert.equal(emptyDraft.toString(), emptyYaml);
    assert.deepEqual(computeConfigChanges(emptyServer, emptyDraft), []);

    updateFieldWithBaseline(emptyDraft, emptyServer, minVerField, '2.1.321');
    assert.deepEqual(computeConfigChanges(emptyServer, emptyDraft), [{ path: [...path], value: '2.1.321' }]);
    updateFieldWithBaseline(emptyDraft, emptyServer, minVerField, '');
    assert.equal(emptyDraft.toString(), emptyYaml, `${label} revert restores explicit empty node`);
  }

  // Legacy path present: read, edit, change summary, clear/remove, and lossless revert without writing canonical.
  const legacyYaml = `${SERVER_YAML}oauth:
    providers:
        claude:
            header-defaults:
                user-agent: "claude-cli/2.1.354 (external, cli)" # keep baseline
                min-native-version: "2.1.321" # legacy floor
`;
  const legacyServer = parseDocument(legacyYaml);
  const legacyDraft = legacyServer.clone();
  assert.equal(getFieldSemanticValue(legacyServer, minVerField), '2.1.321');

  updateFieldWithBaseline(legacyDraft, legacyServer, minVerField, '2.1.345');
  assert.deepEqual(computeConfigChanges(legacyServer, legacyDraft), [
    { path: legacyPath, value: '2.1.345' },
  ]);
  assert.equal(legacyDraft.hasIn(canonicalPath), false);
  assert.deepEqual(
    configFieldChanges(legacyDraft, legacyServer, new Set()).map(({ field: f, before, after }) => [
      f.id,
      describeConfigValue(f, before, t),
      describeConfigValue(f, after, t),
    ]),
    [['claudeHeaderMinNativeVersion', '2.1.321', '2.1.345']],
  );

  const legacyCleared = legacyServer.clone();
  updateFieldWithBaseline(legacyCleared, legacyServer, minVerField, '');
  assert.deepEqual(computeConfigChanges(legacyServer, legacyCleared), [
    { path: legacyPath, remove: true },
  ]);
  assert.equal(legacyCleared.getIn(['oauth', 'providers', 'claude', 'header-defaults', 'user-agent']), 'claude-cli/2.1.354 (external, cli)');
  updateFieldWithBaseline(legacyDraft, legacyServer, minVerField, '2.1.321');
  assert.equal(legacyDraft.toString(), legacyServer.toString());

  // Canonical presence (even empty/null) wins over legacy spelling.
  for (const canonicalLiteral of ['""', 'null']) {
    const mixedYaml = `upstream:\n  claude:\n    header-defaults:\n      min-native-version: ${canonicalLiteral}\noauth:\n  providers:\n    claude:\n      header-defaults:\n        min-native-version: "2.1.321"\n`;
    const mixedServer = parseDocument(mixedYaml);
    const mixedDraft = mixedServer.clone();
    assert.equal(getFieldSemanticValue(mixedServer, minVerField), canonicalLiteral === '""' ? '' : undefined);
    updateFieldWithBaseline(mixedDraft, mixedServer, minVerField, '2.1.345');
    assert.deepEqual(computeConfigChanges(mixedServer, mixedDraft), [{ path: canonicalPath, value: '2.1.345' }]);
    assert.equal(mixedDraft.getIn(legacyPath), '2.1.321');
  }

  // Omitted under existing canonical header-defaults writes a single-key canonical patch rather than an alias subtree.
  const existingCanonicalYaml = `${SERVER_YAML}oauth:
    providers:
        claude:
            oauth-include-create-api-key: true
upstream:
    claude:
        header-defaults:
            user-agent: "claude-cli/2.1.354 (external, cli)"
`;
  const existingServer = parseDocument(existingCanonicalYaml);
  const existingDraft = existingServer.clone();
  assert.equal(getFieldSemanticValue(existingServer, minVerField), undefined);
  updateFieldWithBaseline(existingDraft, existingServer, minVerField, '2.1.321');
  assert.deepEqual(computeConfigChanges(existingServer, existingDraft), [
    { path: canonicalPath, value: '2.1.321' },
  ]);
  assert.equal(existingDraft.hasIn(['oauth', 'providers', 'claude', 'header-defaults']), false);
  assert.deepEqual(
    configFieldChanges(existingDraft, existingServer, new Set()).map(({ field: f, before, after }) => [
      f.id,
      describeConfigValue(f, before, t),
      describeConfigValue(f, after, t),
    ]),
    [['claudeHeaderMinNativeVersion', 'cfg.value_unset', '2.1.321']],
  );
  updateFieldWithBaseline(existingDraft, existingServer, minVerField, '');
  assert.equal(existingDraft.toString(), existingServer.toString());

  // Omitted under bare config materializes canonical upstream and prunes empty ancestors when cleared.
  const bareServer = parseDocument(SERVER_YAML);
  const bareDraft = bareServer.clone();
  updateFieldWithBaseline(bareDraft, bareServer, minVerField, '2.1.321');
  assert.deepEqual(computeConfigChanges(bareServer, bareDraft), [
    { path: ['upstream'], value: { claude: { 'header-defaults': { 'min-native-version': '2.1.321' } } } },
  ]);
  assert.equal(bareDraft.has('oauth'), false);
  updateFieldWithBaseline(bareDraft, bareServer, minVerField, '');
  assert.equal(bareDraft.has('upstream'), false);
  assert.equal(bareDraft.toString(), bareServer.toString());

  // Rebase carries a later edit from a legacy baseline onto CPA's canonicalized readback.
  const laterLegacyDraft = legacyServer.clone();
  updateFieldWithBaseline(laterLegacyDraft, legacyServer, minVerField, '2.1.345');
  const canonicalReadback = `${canonicalYaml.replace('port: 8317', 'port: 9000')}`;
  const rebased = parseDocument(rebaseDraft(legacyServer, laterLegacyDraft, canonicalReadback) ?? '');
  assert.equal(getFieldSemanticValue(rebased, minVerField), '2.1.345');
  assert.equal(rebased.hasIn(legacyPath), false);
  assert.equal(rebased.getIn(['server', 'port']), 9000);
  assert.deepEqual(computeConfigChanges(parseDocument(canonicalReadback), rebased), [
    { path: canonicalPath, value: '2.1.345' },
  ]);

  // Editing an omitted min-native-version alongside a canonical-only upstream.claude setting
  // combines both under one canonical upstream change instead of splitting across oauth and upstream.
  const combinedDraft = bareServer.clone();
  updateFieldWithBaseline(combinedDraft, bareServer, minVerField, '2.1.321');
  updateFieldWithBaseline(combinedDraft, bareServer, field('claudeToolSearch'), true);
  assert.deepEqual(computeConfigChanges(bareServer, combinedDraft), [
    {
      path: ['upstream'],
      value: {
        claude: {
          'header-defaults': { 'min-native-version': '2.1.321' },
          'tool-search': true,
        },
      },
    },
  ]);
  assert.equal(combinedDraft.has('oauth'), false);
});

test('KV store defaults remain omitted through unrelated saves and reverted edits', () => {
  const disabled = field('kvStoreDisabled');
  const path = field('kvStorePath');
  const server = parseDocument(SERVER_YAML);
  const draft = server.clone();
  assert.equal(disabled.type, 'switch');
  assert.equal(path.type, 'string');
  for (const setting of [disabled, path]) {
    assert.ok(CONFIG_GROUPS.find((group) => group.id === 'grp_service')?.fieldIds.includes(setting.id));
  }
  assert.equal(getFieldSemanticValue(server, disabled), false);
  assert.equal(getFieldSemanticValue(server, path), '');

  updateFieldWithBaseline(draft, server, disabled, false);
  updateFieldWithBaseline(draft, server, path, '');
  assert.equal(draft.toString(), server.toString());
  assert.deepEqual(computeConfigChanges(server, draft), []);

  updateFieldWithBaseline(draft, server, field('debug'), true);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['observability', 'logs', 'debug'], value: true },
  ]);
  assert.equal(draft.hasIn(['server', 'kv-store']), false);
  updateFieldWithBaseline(draft, server, field('debug'), false);

  updateFieldWithBaseline(draft, server, disabled, true);
  updateFieldWithBaseline(draft, server, path, '/data/cpa/kv.db');
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['server', 'kv-store'], value: { disabled: true, path: '/data/cpa/kv.db' } },
  ]);
  updateFieldWithBaseline(draft, server, disabled, false);
  updateFieldWithBaseline(draft, server, path, '');
  assert.deepEqual(computeConfigChanges(server, draft), []);
  assert.equal(draft.toString(), server.toString());
});

for (const setting of [
  { disabled: false, path: '', pinDays: 0, editedPath: '/data/cpa/kv.db' },
  { disabled: true, path: '/data/cpa/kv.db', pinDays: 21, editedPath: '' },
]) {
  test(`KV store edits preserve siblings and retention with disabled=${setting.disabled} and path=${JSON.stringify(setting.path)}`, () => {
    const disabled = field('kvStoreDisabled');
    const path = field('kvStorePath');
    const server = parseDocument(`${SERVER_YAML}upstream:
    claude:
        session-date-pin-days: ${setting.pinDays} # retained policy
`);
    server.setIn(['server', 'kv-store'], server.createNode({
      disabled: setting.disabled,
      path: setting.path,
      'operator-extra': 'retained',
    }));
    assert.equal(getFieldSemanticValue(server, disabled), setting.disabled);
    assert.equal(getFieldSemanticValue(server, path), setting.path);

    const unrelated = server.clone();
    updateFieldWithBaseline(unrelated, server, field('debug'), true);
    assert.deepEqual(computeConfigChanges(server, unrelated), [
      { path: ['observability', 'logs', 'debug'], value: true },
    ]);

    const draft = server.clone();
    updateFieldWithBaseline(draft, server, disabled, !setting.disabled);
    updateFieldWithBaseline(draft, server, path, setting.editedPath);
    assert.deepEqual(computeConfigChanges(server, draft), [
      { path: ['server', 'kv-store', 'disabled'], value: !setting.disabled },
      setting.editedPath === ''
        ? { path: ['server', 'kv-store', 'path'], remove: true }
        : { path: ['server', 'kv-store', 'path'], value: setting.editedPath },
    ]);
    const expected = server.clone();
    expected.setIn(['server', 'kv-store', 'disabled'], !setting.disabled);
    if (setting.editedPath === '') expected.deleteIn(['server', 'kv-store', 'path']);
    else expected.setIn(['server', 'kv-store', 'path'], setting.editedPath);

    const readback = parseDocument(draft.toString());
    assert.deepEqual(readback.toJS(), expected.toJS());
    assert.equal(getFieldSemanticValue(readback, disabled), !setting.disabled);
    assert.equal(getFieldSemanticValue(readback, path), setting.editedPath);
    assert.equal(getFieldSemanticValue(readback, field('claudeSessionDatePinDays')), setting.pinDays);
    assert.equal(readback.toString().includes('# retained policy'), true);

    updateFieldWithBaseline(draft, server, disabled, setting.disabled);
    updateFieldWithBaseline(draft, server, path, setting.path);
    assert.deepEqual(computeConfigChanges(server, draft), []);
    assert.deepEqual(draft.toJS(), server.toJS());
  });
}

// In memory mode, CPA holds the Claude session date pin as a pointer (`*int`): an
// absent key is its 7-day default, while an explicit 0 is a different setting — the legacy
// continuity-scoped pin. The schema default therefore has to reproduce the absent
// key, not stand in for a value, so an untouched gateway is never written, and a
// zero the operator typed has to survive the save and the readback instead of
// reading as "unset".
const CLAUDE_SESSION_YAML = `${SERVER_YAML}upstream:
    claude:
        tool-search: false # unrelated
`;

test('an untouched Claude session date pin sends nothing, and an explicit zero is a saved value', () => {
  const pinDays = field('claudeSessionDatePinDays');
  const server = parseDocument(CLAUDE_SESSION_YAML);
  assert.equal(getFieldSemanticValue(server, pinDays), 7, 'an absent key reads as the default of 7 days');

  const untouched = parseDocument(CLAUDE_SESSION_YAML);
  updateFieldWithBaseline(untouched, server, pinDays, 7);
  assert.equal(untouched.toString(), server.toString(), 'the default reproduces the absent key');
  assert.deepEqual(computeConfigChanges(server, untouched), []);

  const draft = parseDocument(CLAUDE_SESSION_YAML);
  updateFieldWithBaseline(draft, server, pinDays, 0);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['upstream', 'claude', 'session-date-pin-days'], value: 0 },
  ]);
  assert.equal(draft.getIn(['upstream', 'claude', 'tool-search']), false, 'the sibling setting is untouched');
  assert.equal(draft.toString().includes('# unrelated'), true, 'the rest of the file keeps its text');

  const readback = parseDocument(draft.toString());
  assert.equal(getFieldSemanticValue(readback, pinDays), 0, 'the explicit zero is not read back as the default');
  const reopened = parseDocument(draft.toString());
  updateFieldWithBaseline(reopened, readback, pinDays, 0);
  assert.deepEqual(computeConfigChanges(readback, reopened), [], 'reopening on the zero leaves the field clean');
});

test('the Claude session date pin reads and edits only the canonical path', () => {
  const pinDays = field('claudeSessionDatePinDays');
  const server = parseDocument(CLAUDE_SESSION_YAML);
  const draft = parseDocument(CLAUDE_SESSION_YAML);
  updateFieldWithBaseline(draft, server, pinDays, 4);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['upstream', 'claude', 'session-date-pin-days'], value: 4 },
  ]);
  assert.equal(draft.hasIn(['oauth']), false, 'the pre-relocation spelling is never written');
});

test('a gateway with no Claude settings at all gets the canonical upstream path, not the relocated alias', () => {
  const server = parseDocument(SERVER_YAML);
  const draft = parseDocument(SERVER_YAML);
  updateFieldWithBaseline(draft, server, field('claudeSessionDatePinDays'), 0);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['upstream'], value: { claude: { 'session-date-pin-days': 0 } } },
  ]);
  assert.equal(draft.hasIn(['oauth']), false, 'the pre-relocation spelling is never written');
});

test('clearing the Claude session date pin restores the omitted key instead of storing a zero', () => {
  const pinDays = field('claudeSessionDatePinDays');
  const server = parseDocument(CLAUDE_SESSION_YAML);
  const draft = parseDocument(CLAUDE_SESSION_YAML);
  updateFieldWithBaseline(draft, server, pinDays, null);
  assert.equal(draft.toString(), server.toString(), 'a cleared box leaves the key absent');
  assert.deepEqual(computeConfigChanges(server, draft), []);

  // An explicit 0 is a setting, so clearing it removes the override the only way a number
  // can state its default: CPA drops a written 7 as its known default on the way to disk.
  const configuredYaml = CLAUDE_SESSION_YAML.replace(
    'tool-search: false # unrelated',
    "tool-search: false\n        session-date-pin-days: 0",
  );
  const configured = parseDocument(configuredYaml);
  const cleared = parseDocument(configuredYaml);
  updateFieldWithBaseline(cleared, configured, pinDays, null);
  assert.deepEqual(computeConfigChanges(configured, cleared), [
    { path: ['upstream', 'claude', 'session-date-pin-days'], value: 7 },
  ]);
});

const WEB_SEARCH_CACHE_YAML = `client:
    codex:
        optimize-multi-agent-v2: true
        web-search-result-cache:
            enabled: true # opted in
            ttl: 1800
`;

test('the web search result cache edits one leaf at a time beside its siblings', () => {
  const server = parseDocument(WEB_SEARCH_CACHE_YAML);
  assert.equal(getFieldSemanticValue(server, field('codexWebSearchCacheEnabled')), true);
  assert.equal(getFieldSemanticValue(server, field('codexWebSearchCacheTtl')), 1800);
  assert.equal(getFieldSemanticValue(server, field('codexWebSearchCacheLimit')), 1024, 'an omitted limit reads as the default');

  const draft = parseDocument(WEB_SEARCH_CACHE_YAML);
  updateFieldWithBaseline(draft, server, field('codexWebSearchCacheLimit'), 1024);
  assert.deepEqual(computeConfigChanges(server, draft), [], 'confirming the default limit writes nothing');

  updateFieldWithBaseline(draft, server, field('codexWebSearchCacheEnabled'), false);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['client', 'codex', 'web-search-result-cache', 'enabled'], value: false },
  ], 'an explicit false is written at its own path and leaves the TTL in place');

  updateFieldWithBaseline(draft, server, field('codexWebSearchCacheEnabled'), true);
  updateFieldWithBaseline(draft, server, field('codexWebSearchCacheTtl'), '');
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['client', 'codex', 'web-search-result-cache', 'ttl'], remove: true },
  ], 'a cleared TTL drops the key so CPA reads its 24h default');
});

test('the web search result cache writes the TTL as text and the limit as an integer', () => {
  // CPA's decoder refuses a non-integer limit and accepts the TTL as a string or
  // whole seconds, so typed seconds must reach the YAML as text, not as a float.
  const server = parseDocument('client:\n    codex:\n        optimize-multi-agent-v2: true\n');
  const draft = parseDocument('client:\n    codex:\n        optimize-multi-agent-v2: true\n');
  updateFieldWithBaseline(draft, server, field('codexWebSearchCacheTtl'), '1800');
  updateFieldWithBaseline(draft, server, field('codexWebSearchCacheLimit'), 0);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['client', 'codex', 'web-search-result-cache'], value: { ttl: '1800', limit: 0 } },
  ]);
  const reloaded = parseDocument(draft.toString());
  assert.equal(reloaded.getIn(['client', 'codex', 'web-search-result-cache', 'ttl']), '1800');
  assert.equal(getFieldSemanticValue(reloaded, field('codexWebSearchCacheLimit')), 0, 'an explicit zero survives readback rather than reading as the default');
  assert.equal(reloaded.getIn(['client', 'codex', 'optimize-multi-agent-v2']), true);
});

test('compression settings keep omitted defaults and send only canonical overrides', () => {
  const yaml = `${SERVER_YAML}upstream:\n    codex:\n        response-steering: true\n`;
  const baseline = parseDocument(yaml);
  const draft = parseDocument(yaml);
  const settings = [
    ['responseCompressionEnabled', true, false],
    ['responseCompressionMinBytes', 1024, 0],
    ['codexUpstreamRequestCompression', false, true],
    ['codexUpstreamRequestCompressionMinBytes', 1024, 0],
    ['codexWebsocketCompression', true, false],
  ] as const;

  assert.deepEqual(settings.map(([id]) => getFieldSemanticValue(baseline, field(id))), [true, 1024, false, 1024, true]);
  for (const [id, defaultValue] of settings) updateFieldWithBaseline(draft, baseline, field(id), defaultValue);
  assert.deepEqual(computeConfigChanges(baseline, draft), []);

  for (const [id, , value] of settings) updateFieldWithBaseline(draft, baseline, field(id), value);
  assert.deepEqual(computeConfigChanges(baseline, draft), [
    { path: ['server', 'response-compression'], value: { enabled: false, 'min-bytes': 0 } },
    { path: ['upstream', 'codex', 'upstream-request-compression'], value: true },
    { path: ['upstream', 'codex', 'upstream-request-compression-min-bytes'], value: 0 },
    { path: ['upstream', 'codex', 'websocket-compression'], value: false },
  ]);

  const readback = parseDocument(draft.toString());
  assert.deepEqual(settings.map(([id]) => getFieldSemanticValue(readback, field(id))), [false, 0, true, 0, false]);
  for (const [id, defaultValue] of settings) updateFieldWithBaseline(draft, baseline, field(id), defaultValue);
  assert.deepEqual(draft.toJS(), baseline.toJS());
});

const CLAUDE_CLIENT_YAML = `client:
    codex:
        optimize-multi-agent-v2: true
`;

test('the Claude Codex commentary setting edits client.claude beside existing client settings', () => {
  const commentaryField = field('claudeShowCodexCommentary');
  const server = parseDocument(CLAUDE_CLIENT_YAML);
  assert.equal(getFieldSemanticValue(server, commentaryField), false, 'an absent setting defaults to false');

  const draft = parseDocument(CLAUDE_CLIENT_YAML);
  updateFieldWithBaseline(draft, server, commentaryField, false);
  assert.deepEqual(computeConfigChanges(server, draft), [], 'confirming the omitted false writes nothing');
  assert.equal(draft.toString(), server.toString());

  updateFieldWithBaseline(draft, server, commentaryField, true);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['client', 'claude'], value: { 'show-codex-commentary': true } },
  ]);
  assert.equal(draft.getIn(['client', 'codex', 'optimize-multi-agent-v2']), true, 'unrelated codex settings are preserved');

  const reloaded = parseDocument(draft.toString());
  assert.equal(getFieldSemanticValue(reloaded, commentaryField), true);
  assert.equal(reloaded.getIn(['client', 'claude', 'show-codex-commentary']), true);

  // Returning to baseline leaves document clean
  updateFieldWithBaseline(draft, server, commentaryField, false);
  assert.deepEqual(computeConfigChanges(server, draft), []);
  assert.equal(draft.toString(), server.toString());

  // When client.claude already exists on the server, editing changes the leaf key
  const serverWithClaude = parseDocument('client:\n    codex:\n        optimize-multi-agent-v2: true\n    claude:\n        show-codex-commentary: false\n');
  const draftWithClaude = parseDocument(serverWithClaude.toString());
  updateFieldWithBaseline(draftWithClaude, serverWithClaude, commentaryField, true);
  assert.deepEqual(computeConfigChanges(serverWithClaude, draftWithClaude), [
    { path: ['client', 'claude', 'show-codex-commentary'], value: true },
  ]);
});

test('explicitly configured false for Claude Codex commentary is preserved against true', () => {
  const commentaryField = field('claudeShowCodexCommentary');
  const configuredYaml = `client:
    claude:
        show-codex-commentary: true
`;
  const server = parseDocument(configuredYaml);
  assert.equal(getFieldSemanticValue(server, commentaryField), true);

  const draft = parseDocument(configuredYaml);
  updateFieldWithBaseline(draft, server, commentaryField, false);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['client', 'claude', 'show-codex-commentary'], value: false },
  ]);
  const reloaded = parseDocument(draft.toString());
  assert.equal(getFieldSemanticValue(reloaded, commentaryField), false);
  assert.equal(reloaded.getIn(['client', 'claude', 'show-codex-commentary']), false);
});

test('Claude server-side fallback sits beside tool-search, defaults to false, and writes only canonical upstream.claude', () => {
  const fallbackField = field('claudeServerSideFallback');
  assert.equal(fallbackField.type, 'switch');
  assert.equal(fallbackField.legacyYamlPath, undefined);
  assert.ok(fallbackField.keywords?.includes('claude-opus-5-6'));
  const t = ((key: string) => key) as Parameters<typeof searchConfigFields>[1];
  for (const query of ['opus-5-6', 'claude-opus-5-6', '5.6', 'opus 5.6']) {
    assert.ok(
      searchConfigFields(query, t).flatMap((result) => result.matchedFieldIds).includes('claudeServerSideFallback'),
      `expected configuration search for "${query}" to match claudeServerSideFallback`,
    );
  }
  const claudeGroup = CONFIG_GROUPS.find((group) => group.id === 'grp_claude_behavior');
  assert.ok(claudeGroup);
  assert.equal(
    claudeGroup.fieldIds.indexOf('claudeServerSideFallback'),
    claudeGroup.fieldIds.indexOf('claudeToolSearch') + 1,
  );

  const server = parseDocument(CLAUDE_SESSION_YAML);
  assert.equal(getFieldSemanticValue(server, fallbackField), false);

  const draft = parseDocument(CLAUDE_SESSION_YAML);
  updateFieldWithBaseline(draft, server, fallbackField, false);
  assert.deepEqual(computeConfigChanges(server, draft), []);
  assert.equal(draft.toString(), server.toString());

  updateFieldWithBaseline(draft, server, fallbackField, true);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['upstream', 'claude', 'server-side-fallback'], value: true },
  ]);
  assert.equal(draft.getIn(['upstream', 'claude', 'tool-search']), false);

  const readback = parseDocument(draft.toString());
  assert.equal(getFieldSemanticValue(readback, fallbackField), true);

  // Explicit false overrides an enabled server value; reverting restores server bytes.
  const disabledDraft = readback.clone();
  updateFieldWithBaseline(disabledDraft, readback, fallbackField, false);
  assert.deepEqual(computeConfigChanges(readback, disabledDraft), [
    { path: ['upstream', 'claude', 'server-side-fallback'], value: false },
  ]);

  updateFieldWithBaseline(draft, server, fallbackField, false);
  assert.equal(draft.toString(), server.toString());
});

test('Claude upstream request compression sits beside server-side-fallback, has no min-bytes sibling, and writes only canonical upstream.claude', () => {
  const compressionField = field('claudeUpstreamRequestCompression');
  assert.equal(compressionField.sectionId, 'providers');
  assert.equal(compressionField.type, 'switch');
  assert.equal(compressionField.defaultValue, false);
  assert.equal(compressionField.descKey, 'cfg.f_claude_upstream_request_compression_desc');
  assert.deepEqual(compressionField.yamlPath, ['upstream', 'claude', 'upstream-request-compression']);
  assert.equal(compressionField.legacyYamlPath, undefined);
  assert.deepEqual(compressionField.keywords, ['claude', 'compression', 'gzip', 'request', 'anthropic']);

  const claudeGroup = CONFIG_GROUPS.find((group) => group.id === 'grp_claude_behavior');
  assert.ok(claudeGroup);
  assert.equal(
    claudeGroup.fieldIds.indexOf('claudeUpstreamRequestCompression'),
    claudeGroup.fieldIds.indexOf('claudeServerSideFallback') + 1,
  );
  assert.equal(
    ALL_CONFIG_FIELDS.some(
      (item) => item.yamlPath.slice(0, 2).join('.') === 'upstream.claude' && item.yamlPath.at(-1)?.includes('min-bytes'),
    ),
    false,
  );

  // Absent setting under existing upstream.claude defaults to false and stays omitted unless enabled.
  const server = parseDocument(CLAUDE_SESSION_YAML);
  assert.equal(getFieldSemanticValue(server, compressionField), false);

  const draft = parseDocument(CLAUDE_SESSION_YAML);
  updateFieldWithBaseline(draft, server, compressionField, false);
  assert.deepEqual(computeConfigChanges(server, draft), []);
  assert.equal(draft.toString(), server.toString());

  updateFieldWithBaseline(draft, server, compressionField, true);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['upstream', 'claude', 'upstream-request-compression'], value: true },
  ]);
  assert.equal(draft.getIn(['upstream', 'claude', 'tool-search']), false);

  const readback = parseDocument(draft.toString());
  assert.equal(getFieldSemanticValue(readback, compressionField), true);

  // Explicit false overrides an enabled server value; reverting restores server bytes.
  const disabledDraft = readback.clone();
  updateFieldWithBaseline(disabledDraft, readback, compressionField, false);
  assert.deepEqual(computeConfigChanges(readback, disabledDraft), [
    { path: ['upstream', 'claude', 'upstream-request-compression'], value: false },
  ]);

  updateFieldWithBaseline(draft, server, compressionField, false);
  assert.equal(draft.toString(), server.toString());

  // Absent upstream section materializes upstream.claude on enable and prunes empty ancestors on revert.
  const bareServer = parseDocument(SERVER_YAML);
  const bareDraft = bareServer.clone();
  updateFieldWithBaseline(bareDraft, bareServer, compressionField, true);
  assert.deepEqual(computeConfigChanges(bareServer, bareDraft), [
    { path: ['upstream'], value: { claude: { 'upstream-request-compression': true } } },
  ]);
  updateFieldWithBaseline(bareDraft, bareServer, compressionField, false);
  assert.equal(bareDraft.has('upstream'), false);
  assert.equal(bareDraft.toString(), bareServer.toString());
});

test('Codex video reads sits beside video-result-auth-cache-ttl, invents no sibling key, and writes multimedia.codex-video', () => {
  const codexVideoField = field('codexVideo');
  assert.equal(codexVideoField.sectionId, 'network');
  assert.equal(codexVideoField.type, 'switch');
  assert.equal(codexVideoField.defaultValue, false);
  assert.equal(codexVideoField.labelKey, 'cfg.f_codex_video');
  assert.equal(codexVideoField.descKey, 'cfg.f_codex_video_desc');
  assert.deepEqual(codexVideoField.yamlPath, ['multimedia', 'codex-video']);
  assert.equal(codexVideoField.legacyYamlPath, undefined);
  assert.deepEqual(codexVideoField.keywords, ['codex', 'video', 'mp4', 'files', 'experimental']);

  const networkFlagsGroup = CONFIG_GROUPS.find((group) => group.id === 'grp_network_flags');
  assert.ok(networkFlagsGroup);
  assert.equal(
    networkFlagsGroup.fieldIds.indexOf('codexVideo'),
    networkFlagsGroup.fieldIds.indexOf('videoResultAuthCacheTTL') + 1,
  );
  assert.deepEqual(
    ALL_CONFIG_FIELDS.filter((item) => item.yamlPath[0] === 'multimedia').map((item) => item.yamlPath.join('.')),
    [
      'multimedia.disable-image-generation',
      'multimedia.gpt-image-2-base-model',
      'multimedia.video-result-auth-cache-ttl',
      'multimedia.codex-video',
    ],
  );

  // Absent multimedia section materializes multimedia.codex-video on enable and prunes empty ancestor on revert.
  const bareServer = parseDocument(SERVER_YAML);
  const bareDraft = bareServer.clone();
  assert.equal(getFieldSemanticValue(bareServer, codexVideoField), false);
  updateFieldWithBaseline(bareDraft, bareServer, codexVideoField, false);
  assert.deepEqual(computeConfigChanges(bareServer, bareDraft), []);
  assert.equal(bareDraft.toString(), bareServer.toString());

  updateFieldWithBaseline(bareDraft, bareServer, codexVideoField, true);
  assert.deepEqual(computeConfigChanges(bareServer, bareDraft), [
    { path: ['multimedia'], value: { 'codex-video': true } },
  ]);
  updateFieldWithBaseline(bareDraft, bareServer, codexVideoField, false);
  assert.equal(bareDraft.has('multimedia'), false);
  assert.equal(bareDraft.toString(), bareServer.toString());

  // Existing multimedia siblings stay intact while leaf edits patch only multimedia.codex-video.
  const multimediaYaml = `${SERVER_YAML}multimedia:
    video-result-auth-cache-ttl: 3h # keep sibling
`;
  const server = parseDocument(multimediaYaml);
  const draft = server.clone();
  updateFieldWithBaseline(draft, server, codexVideoField, true);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['multimedia', 'codex-video'], value: true },
  ]);
  assert.equal(draft.getIn(['multimedia', 'video-result-auth-cache-ttl']), '3h');
  assert.equal(draft.toString().includes('# keep sibling'), true);

  const readback = parseDocument(draft.toString());
  assert.equal(getFieldSemanticValue(readback, codexVideoField), true);

  const disabledDraft = readback.clone();
  updateFieldWithBaseline(disabledDraft, readback, codexVideoField, false);
  assert.deepEqual(computeConfigChanges(readback, disabledDraft), [
    { path: ['multimedia', 'codex-video'], value: false },
  ]);

  updateFieldWithBaseline(draft, server, codexVideoField, false);
  assert.equal(draft.toString(), server.toString());
});

test('Devin model-level cooling round-trips on the v8 path and restores omitted and explicit baselines', () => {
  const cooling = field('devinModelLevelCooling');
  const group = CONFIG_GROUPS.find((item) => item.id === 'grp_other_providers');
  const providerPath = ['oauth', 'providers', 'devin'];
  const coolingPath = [...providerPath, 'model-level-cooling'];
  assert.equal(cooling.sectionId, 'providers');
  assert.equal(cooling.type, 'switch');
  assert.deepEqual(cooling.yamlPath, coolingPath);
  assert.ok(group?.fieldIds.includes(cooling.id));

  for (const savedValue of [undefined, false, true]) {
    const baseline = parseDocument(`${SERVER_YAML}oauth:
    providers:
        devin:
            sensitive-words: [example] # keep this sibling
`);
    if (savedValue !== undefined) baseline.setIn(coolingPath, savedValue);
    const initial = savedValue ?? false;
    const draft = baseline.clone();
    assert.equal(getFieldSemanticValue(draft, cooling), initial);

    updateFieldWithBaseline(draft, baseline, cooling, !initial);
    assert.equal(isConfigSemanticallyEqual(draft, baseline, ALL_CONFIG_FIELDS), false);
    assert.deepEqual(computeConfigChanges(baseline, draft), [{ path: coolingPath, value: !initial }]);
    const readback = parseDocument(draft.toString());
    assert.equal(getFieldSemanticValue(readback, cooling), !initial);
    assert.deepEqual(getFieldSemanticValue(readback, field('devinSensitiveWords')), ['example']);
    assert.match(readback.toString(), /sensitive-words: \[[^\n]+\] # keep this sibling/);

    updateFieldWithBaseline(draft, baseline, cooling, initial);
    assert.equal(isConfigSemanticallyEqual(draft, baseline, ALL_CONFIG_FIELDS), true);
    assert.deepEqual(computeConfigChanges(baseline, draft), []);
    assert.equal(draft.toString(), baseline.toString());
  }
});

for (const setting of [
  {
    id: 'antigravitySensitiveWordsReplace',
    siblingId: 'antigravitySensitiveWords',
    groupId: 'grp_antigravity_behavior',
    path: ['oauth', 'providers', 'antigravity', 'sensitive-words-replace'],
    yaml: `${SERVER_YAML}oauth:
    providers:
        antigravity:
            sensitive-words: [claude]
            sensitive-words-replace:
                old/phrase: masked # retained comment
`,
    initial: { 'old/phrase': 'masked' },
    // Slash, dot, interior space, and empty-string deletion must travel inside one map replacement,
    // never as child configuration path segments.
    edited: { 'shared/api/v1.internal': 'public', 'Claude Code': '' },
  },
  {
    id: 'devinSensitiveWordsReplace',
    siblingId: 'devinSensitiveWords',
    groupId: 'grp_other_providers',
    path: ['oauth', 'providers', 'devin', 'sensitive-words-replace'],
    yaml: `${SERVER_YAML}oauth:
    providers:
        devin:
            sensitive-words: [secret-line]
            sensitive-words-replace:
                Devin internal: ""
`,
    initial: { 'Devin internal': '' },
    edited: { 'Devin internal': 'Assistant', 'drop\\phrase': '' },
  },
]) {
  test(`${setting.id} replaces and clears a phrase map atomically without splitting keys into path segments`, () => {
    const mapField = field(setting.id);
    assert.equal(mapField.type, 'string_map');
    const group = CONFIG_GROUPS.find((item) => item.id === setting.groupId);
    assert.ok(group);
    assert.equal(
      group.fieldIds.indexOf(setting.id),
      group.fieldIds.indexOf(setting.siblingId) + 1,
    );

    const server = parseDocument(setting.yaml);
    const draft = server.clone();
    assert.deepEqual(getFieldSemanticValue(server, mapField), setting.initial);
    assert.deepEqual(computeConfigChanges(server, draft), []);

    updateFieldWithBaseline(draft, server, mapField, setting.edited);
    assert.deepEqual(computeConfigChanges(server, draft), [
      { path: setting.path, value: setting.edited },
    ]);
    const readback = parseDocument(draft.toString());
    assert.deepEqual(getFieldSemanticValue(readback, mapField), setting.edited);

    const cleared = readback.clone();
    updateFieldWithBaseline(cleared, readback, mapField, {});
    assert.deepEqual(computeConfigChanges(readback, cleared), [
      { path: setting.path, remove: true },
    ]);

    const absent = parseDocument(cleared.toString());
    const empty = absent.clone();
    updateFieldWithBaseline(empty, absent, mapField, {});
    assert.deepEqual(computeConfigChanges(absent, empty), []);
    updateFieldWithBaseline(empty, absent, mapField, setting.edited);
    assert.deepEqual(computeConfigChanges(absent, empty), [
      { path: setting.path, value: setting.edited },
    ]);

    updateFieldWithBaseline(draft, server, mapField, setting.initial);
    assert.equal(draft.toString(), server.toString());
  });
}

test('rebasing a sensitive-words-replace edit preserves concurrent additions while applying draft edits and removals', () => {
  const mapField = field('antigravitySensitiveWordsReplace');
  const base = parseDocument(SERVER_YAML);
  const draft = parseDocument(SERVER_YAML);
  updateFieldWithBaseline(draft, base, mapField, { 'Claude Code': '' });

  const newer = `${SERVER_YAML}oauth:
    providers:
        antigravity:
            sensitive-words: [claude]
            sensitive-words-replace:
                concurrent: kept
`;
  const rebased = parseDocument(rebaseDraft(base, draft, newer) ?? '');
  assert.deepEqual((rebased.getIn(['oauth', 'providers', 'antigravity', 'sensitive-words']) as { toJSON(): unknown } | undefined)?.toJSON(), ['claude']);
  assert.deepEqual(getFieldSemanticValue(rebased, mapField), { concurrent: 'kept', 'Claude Code': '' });

  const existingYaml = `${SERVER_YAML}oauth:
    providers:
        antigravity:
            sensitive-words-replace:
                old: one
                drop: bye
`;
  const existingBase = parseDocument(existingYaml);
  const existingDraft = existingBase.clone();
  updateFieldWithBaseline(existingDraft, existingBase, mapField, { old: 'two', added: '' });
  const refreshedYaml = `${SERVER_YAML}oauth:
    providers:
        antigravity:
            sensitive-words-replace:
                old: one
                drop: bye
                concurrent: three
`;
  const rebasedExisting = parseDocument(rebaseDraft(existingBase, existingDraft, refreshedYaml) ?? '');
  assert.deepEqual(getFieldSemanticValue(rebasedExisting, mapField), {
    old: 'two',
    concurrent: 'three',
    added: '',
  });
  assert.deepEqual(computeConfigChanges(parseDocument(refreshedYaml), rebasedExisting), [
    {
      path: ['oauth', 'providers', 'antigravity', 'sensitive-words-replace'],
      value: { old: 'two', concurrent: 'three', added: '' },
    },
  ]);
});

test('stringMapRowsToWire trims target keys, keeps empty deletion values and __proto__ keys, and ignores blank draft rows', () => {
  const wire = stringMapRowsToWire([
    { key: '  Claude Code  ', value: '' },
    { key: '   ', value: '' },
    { key: 'target', value: '  literal  ' },
    { key: '__proto__', value: 'safe' },
  ]);
  assert.equal(Object.prototype.hasOwnProperty.call(wire, '__proto__'), true);
  assert.equal(wire['__proto__'], 'safe');
  assert.deepEqual(Object.entries(wire), [
    ['Claude Code', ''],
    ['target', '  literal  '],
    ['__proto__', 'safe'],
  ]);
});

test('rebaseStringMapDraft carries concurrent baseline entries into retained invalid rows while preserving unique row IDs', () => {
  const rebased = rebaseStringMapDraft(
    {
      rows: [
        // Pretend an earlier refresh allocated `smap_sync_concurrent`, which the operator then renamed to `b`.
        { id: 'smap_sync_concurrent', key: 'b', value: 'renamed' },
        { id: 'row-invalid', key: '', value: 'two' },
      ],
      baseWire: {},
    },
    { concurrent: 'kept' },
  );
  assert.equal(rebased.rows[0]?.id, 'smap_sync_concurrent');
  assert.equal(rebased.rows[1]?.id, 'row-invalid');
  assert.notEqual(rebased.rows[2]?.id, 'smap_sync_concurrent');
  assert.notEqual(rebased.rows[2]?.id, 'row-invalid');
  assert.deepEqual(
    rebased.rows.map(({ key, value }) => ({ key, value })),
    [
      { key: 'b', value: 'renamed' },
      { key: '', value: 'two' },
      { key: 'concurrent', value: 'kept' },
    ],
  );
});

for (const setting of [
  {
    id: 'antigravitySensitivePatternsReplace',
    siblingId: 'antigravitySensitiveWordsReplace',
    groupId: 'grp_antigravity_behavior',
    path: ['oauth', 'providers', 'antigravity', 'sensitive-patterns-replace'],
    yaml: `${SERVER_YAML}oauth:
    providers:
        antigravity:
            sensitive-words: [claude]
            sensitive-words-replace:
                Claude Code: ""
            sensitive-patterns-replace:
                - pattern: "(?i)claude\\\\s+code" # retained comment
                  replacement: ""
                - pattern: "internal/v1"
                  replacement: "public"
`,
    initial: [
      { pattern: '(?i)claude\\s+code', replacement: '' },
      { pattern: 'internal/v1', replacement: 'public' },
    ],
    // Order and duplicate patterns are significant in CPA's ordered rule sequence.
    edited: [
      { pattern: 'internal/v1', replacement: 'public' },
      { pattern: '(?i)claude\\s+code', replacement: '' },
      { pattern: 'internal/v1', replacement: 'edge' },
    ],
  },
  {
    id: 'devinSensitivePatternsReplace',
    siblingId: 'devinSensitiveWordsReplace',
    groupId: 'grp_other_providers',
    path: ['oauth', 'providers', 'devin', 'sensitive-patterns-replace'],
    yaml: `${SERVER_YAML}oauth:
    providers:
        devin:
            sensitive-words: [secret-line]
            sensitive-patterns-replace:
                - pattern: "(?m)^Devin internal.*$"
                  replacement: ""
`,
    initial: [{ pattern: '(?m)^Devin internal.*$', replacement: '' }],
    edited: [
      { pattern: 'foo ', replacement: '' },
      { pattern: '(?m)^Devin internal.*$', replacement: 'Assistant' },
    ],
  },
]) {
  test(`${setting.id} reads, replaces in order, and clears pattern rules while preserving siblings`, () => {
    const rulesField = field(setting.id);
    assert.equal(rulesField.type, 'pattern_rules');
    const group = CONFIG_GROUPS.find((item) => item.id === setting.groupId);
    assert.ok(group);
    assert.equal(
      group.fieldIds.indexOf(setting.id),
      group.fieldIds.indexOf(setting.siblingId) + 1,
    );

    const server = parseDocument(setting.yaml);
    const draft = server.clone();
    assert.deepEqual(getFieldSemanticValue(server, rulesField), setting.initial);
    assert.deepEqual(computeConfigChanges(server, draft), []);

    updateFieldWithBaseline(draft, server, rulesField, setting.edited);
    assert.deepEqual(computeConfigChanges(server, draft), [
      { path: setting.path, value: setting.edited },
    ]);
    const readback = parseDocument(draft.toString());
    assert.deepEqual(getFieldSemanticValue(readback, rulesField), setting.edited);

    const cleared = readback.clone();
    updateFieldWithBaseline(cleared, readback, rulesField, []);
    assert.deepEqual(computeConfigChanges(readback, cleared), [
      { path: setting.path, remove: true },
    ]);

    const absent = parseDocument(cleared.toString());
    const empty = absent.clone();
    updateFieldWithBaseline(empty, absent, rulesField, []);
    assert.deepEqual(computeConfigChanges(absent, empty), []);
    updateFieldWithBaseline(empty, absent, rulesField, setting.edited);
    assert.deepEqual(computeConfigChanges(absent, empty), [
      { path: setting.path, value: setting.edited },
    ]);

    updateFieldWithBaseline(draft, server, rulesField, setting.initial);
    assert.equal(draft.toString(), server.toString());
  });
}

test('rebasing a sensitive-patterns-replace edit preserves concurrent sibling settings', () => {
  const rulesField = field('antigravitySensitivePatternsReplace');
  const base = parseDocument(SERVER_YAML);
  const draft = parseDocument(SERVER_YAML);
  updateFieldWithBaseline(draft, base, rulesField, [{ pattern: '(?i)claude', replacement: '' }]);

  const newer = `${SERVER_YAML}oauth:
    providers:
        antigravity:
            sensitive-words: [claude]
            sensitive-words-replace:
                concurrent: kept
`;
  const rebased = parseDocument(rebaseDraft(base, draft, newer) ?? '');
  assert.deepEqual((rebased.getIn(['oauth', 'providers', 'antigravity', 'sensitive-words']) as { toJSON(): unknown } | undefined)?.toJSON(), ['claude']);
  assert.deepEqual((rebased.getIn(['oauth', 'providers', 'antigravity', 'sensitive-words-replace']) as { toJSON(): unknown } | undefined)?.toJSON(), { concurrent: 'kept' });
  assert.deepEqual(getFieldSemanticValue(rebased, rulesField), [{ pattern: '(?i)claude', replacement: '' }]);
  assert.deepEqual(computeConfigChanges(parseDocument(newer), rebased), [
    {
      path: ['oauth', 'providers', 'antigravity', 'sensitive-patterns-replace'],
      value: [{ pattern: '(?i)claude', replacement: '' }],
    },
  ]);

  // Concurrent refresh adding a rule while a valid local pattern_rules edit is pending preserves the added rule.
  const existingBase = parseDocument(`${SERVER_YAML}oauth:
    providers:
        antigravity:
            sensitive-patterns-replace:
                - pattern: a
                  replacement: one
`);
  const editedDraft = existingBase.clone();
  updateFieldWithBaseline(editedDraft, existingBase, rulesField, [{ pattern: 'a', replacement: 'edited' }]);
  const refreshedAdded = `${SERVER_YAML}oauth:
    providers:
        antigravity:
            sensitive-patterns-replace:
                - pattern: a
                  replacement: one
                - pattern: c
                  replacement: added
`;
  const rebasedAdded = parseDocument(rebaseDraft(existingBase, editedDraft, refreshedAdded) ?? '');
  assert.deepEqual(getFieldSemanticValue(rebasedAdded, rulesField), [
    { pattern: 'a', replacement: 'edited' },
    { pattern: 'c', replacement: 'added' },
  ]);

  // Overlapping edits to the same existing rule report a rebase conflict rather than silently dropping server changes.
  const conflictingNext = `${SERVER_YAML}oauth:
    providers:
        antigravity:
            sensitive-patterns-replace:
                - pattern: a
                  replacement: server-edited
`;
  assert.equal(rebaseDraft(existingBase, editedDraft, conflictingNext), null);
});

test('reconcileWirePatternRows preserves row IDs across prepended rules and duplicates', () => {
  let serial = 1;
  const alloc = () => `prule_wire_${serial++}`;
  const initial = reconcileWirePatternRows(
    [
      { pattern: 'dup', replacement: 'first' },
      { pattern: 'dup', replacement: 'first' },
      { pattern: 'target', replacement: 'keep' },
    ],
    [],
    alloc,
  );
  const shifted = reconcileWirePatternRows(
    [
      { pattern: 'prepended', replacement: '' },
      { pattern: 'dup', replacement: 'first' },
      { pattern: 'dup', replacement: 'first' },
      { pattern: 'target', replacement: 'keep' },
    ],
    initial,
    alloc,
  );
  assert.equal(shifted[1]?.id, initial[0]?.id);
  assert.equal(shifted[2]?.id, initial[1]?.id);
  assert.equal(shifted[3]?.id, initial[2]?.id);
  assert.equal(new Set(shifted.map((row) => row.id)).size, 4);
});

test('patternRulesRowsToWire preserves significant whitespace in patterns and empty deletions', () => {
  assert.deepEqual(
    patternRulesRowsToWire([
      { pattern: '  foo  ', replacement: '' },
      { pattern: '   ', replacement: '' },
      { pattern: '(?i)bar', replacement: '  baz  ' },
    ]),
    [
      { pattern: '  foo  ', replacement: '' },
      { pattern: '(?i)bar', replacement: '  baz  ' },
    ],
  );
});

test('findRe2PatternProblem and validatePatternRuleRows accept valid Go RE2 and flag blank or unsupported rules', () => {
  for (const valid of [
    '(?i)claude\\s+code',
    '(?P<word>foo|bar)',
    '\\Q(?=a)\\1\\E',
    '\\\\1',
    '\\0',
    '\\12',
    '\\123',
    '\\777',
    '\\123\\12',
    '\\(?=a)',
    '[(?=)]',
    '[[:alpha:]]+',
    '[]a]',
    '[^]a]',
  ]) {
    assert.equal(findRe2PatternProblem(valid), null, valid);
  }
  for (const unsupported of ['foo(?=bar)', 'foo(?!bar)', '(?<=a)b', '(?<!a)b', '(a)\\1', '\\18', '\\80', '\\9']) {
    assert.equal(findRe2PatternProblem(unsupported), 'unsupported_re2', unsupported);
  }
  assert.equal(findRe2PatternProblem('foo\\'), 'trailing_backslash');

  for (const valid of [
    '(?i)claude\\s+code',
    '(?P<word>foo|bar)',
    '\\Q(?=a)\\1\\E',
    '\\\\1',
    '\\0',
    '\\12',
    '\\123',
    '\\777',
    '\\123\\12',
    '\\(?=a\\)',
    '[(?=)]',
    '[[:alpha:]]+',
    '[]a]',
    '[^]a]',
    '(?<name>foo|bar)',
    'a{1,2}?',
    '\\Qunclosed',
    '{01}',
    'a{0,01}',
    'a(?i)*',
    'a*(?i)+',
    '\\p{Han}',
    '\\p{Cc}+',
    '\\p{cntrl}+',
    '\\p{Separator}+',
    '\\p{Kawi}',
    '\\p{Old_Italic}+',
    '\\p{Uppercase-Letter}',
    '\\p{Uppercase Letter}',
    '\\p{^Uppercase_Letter}',
    '\\pL',
    '\\A\\b\\w+\\z',
    '\\-',
    '[A-[:]]',
    '[A-[:alpha:]]',
    '[a-]',
    '(?:a{20}){40}',
    '((a{100}){0}b){11}',
    'a+\\Q\\E+',
    '\\Qa\\E*',
    `[${'[:'.repeat(200)}x]`,
    'é',
    '\\.',
  ]) {
    assert.equal(validateGoRe2Pattern(valid), null, valid);
  }
  for (const unsupported of [
    'foo(?=bar)',
    'foo(?!bar)',
    '(?<=a)b',
    '(?<!a)b',
    '(a)\\1',
    '\\18',
    '\\80',
    '\\9',
    '(?>abc)',
    '(?(1)a|b)',
    '(?x)abc',
    '\\u0041',
    '\\Z',
  ]) {
    assert.equal(validateGoRe2Pattern(unsupported), 'unsupported_re2', unsupported);
  }
  for (const invalidSyntax of [
    '\\(?=a)',
    '(?i)*',
    '\\q',
    '\\E',
    '[\\b]',
    '\\p{123}',
    '\\p{Leter}',
    '\\p{Garay}',
    '\\p{\u212Aawi}',
    '\\Q\\E*',
    '\\é',
    '[z-a]',
    '(?:a{40}){40}',
    '(?:(?:a{1000}){0,}){2}',
    '((a{100}){1}b){11}',
    '(a{100}(b)){11}',
    '((a{100})*b){11}',
    '((a{100})+b){11}',
    'a++',
    '[unclosed',
    'a{2,1}',
  ]) {
    assert.equal(validateGoRe2Pattern(invalidSyntax), 'invalid_syntax', invalidSyntax);
  }
  assert.equal(validateGoRe2Pattern('foo\\'), 'trailing_backslash');

  assert.deepEqual(validatePatternRuleRows([{ pattern: '', replacement: '' }]), {
    issue: null,
    rowErrors: [false],
  });
  assert.deepEqual(validatePatternRuleRows([{ pattern: '   ', replacement: '' }]), {
    issue: { kind: 'empty_pattern' },
    rowErrors: [true],
  });
  assert.deepEqual(validatePatternRuleRows([{ pattern: '', replacement: 'x' }]), {
    issue: { kind: 'empty_pattern' },
    rowErrors: [true],
  });
  assert.deepEqual(validatePatternRuleRows([{ pattern: 'a', replacement: '' }, { pattern: '(a)\\1', replacement: '' }]), {
    issue: { kind: 'unsupported_re2', pattern: '(a)\\1' },
    rowErrors: [false, true],
  });
});

test('rebasePatternRulesDraft carries concurrent baseline rules into retained incomplete rows without ID collisions', () => {
  const rebased = rebasePatternRulesDraft(
    {
      rows: [
        { id: 'prule_wire_0', pattern: 'a', replacement: 'one' },
        // Simulate an earlier refresh row that now sits at index 1 while index 0 changes on refresh.
        { id: 'prule_sync_0', pattern: 'kept', replacement: 'stay' },
        { id: 'prule_sync_1', pattern: '', replacement: 'two' },
      ],
      baseWire: [
        { pattern: 'a', replacement: 'one' },
        { pattern: 'kept', replacement: 'stay' },
      ],
    },
    [
      { pattern: 'updated', replacement: 'fresh' },
      { pattern: 'kept', replacement: 'stay' },
      { pattern: 'concurrent', replacement: 'kept' },
    ],
  );
  assert.equal(rebased.rows[1]?.id, 'prule_sync_0');
  assert.equal(rebased.rows[3]?.id, 'prule_sync_1');
  const ids = rebased.rows.map((row) => row.id);
  assert.equal(new Set(ids).size, ids.length);
  assert.deepEqual(
    rebased.rows.map(({ pattern, replacement }) => ({ pattern, replacement })),
    [
      { pattern: 'updated', replacement: 'fresh' },
      { pattern: 'kept', replacement: 'stay' },
      { pattern: 'concurrent', replacement: 'kept' },
      { pattern: '', replacement: 'two' },
    ],
  );

  // A pending blank row moved before an existing rule retains its relative precedence on refresh.
  const rebasedLeadingBlank = rebasePatternRulesDraft(
    {
      rows: [
        { id: 'prule_new_1', pattern: '', replacement: 'leading' },
        { id: 'prule_wire_0', pattern: 'a', replacement: 'one' },
      ],
      baseWire: [{ pattern: 'a', replacement: 'one' }],
    },
    [
      { pattern: 'a_updated', replacement: 'two' },
      { pattern: 'concurrent', replacement: 'kept' },
    ],
  );
  assert.deepEqual(
    rebasedLeadingBlank.rows.map(({ pattern, replacement }) => ({ pattern, replacement })),
    [
      { pattern: '', replacement: 'leading' },
      { pattern: 'a_updated', replacement: 'two' },
      { pattern: 'concurrent', replacement: 'kept' },
    ],
  );
});

test('shutdownTimeout sits in grp_service, preserves omitted defaults, writes positive budgets, and reverts to server bytes', () => {
  const shutdownField = field('shutdownTimeout');
  assert.equal(shutdownField.type, 'number');
  assert.equal(shutdownField.sectionId, 'connectivity');
  assert.deepEqual(shutdownField.yamlPath, ['server', 'shutdown-timeout']);
  assert.equal(shutdownField.legacyYamlPath, undefined);
  assert.equal(shutdownField.min, 0);
  assert.equal(shutdownField.max, undefined);
  assert.equal(shutdownField.defaultValue, 0);
  assert.equal(shutdownField.unitKey, 'cfg.unit_seconds');

  const serviceGroup = CONFIG_GROUPS.find((group) => group.id === 'grp_service');
  assert.ok(serviceGroup);
  assert.equal(serviceGroup.sectionId, 'connectivity');
  assert.equal(serviceGroup.variant, 'rows');
  assert.ok(serviceGroup.fieldIds.includes('shutdownTimeout'));

  // Omitted default stays absent through default confirmation, cleared input, and unrelated saves.
  const server = parseDocument(SERVER_YAML);
  const draft = server.clone();
  assert.equal(getFieldSemanticValue(server, shutdownField), 0);
  updateFieldWithBaseline(draft, server, shutdownField, 0);
  assert.equal(draft.hasIn(['server', 'shutdown-timeout']), false);
  assert.equal(draft.toString(), server.toString());
  updateFieldWithBaseline(draft, server, shutdownField, null);
  assert.equal(draft.hasIn(['server', 'shutdown-timeout']), false);
  assert.equal(draft.toString(), server.toString());

  updateFieldWithBaseline(draft, server, field('debug'), true);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['observability', 'logs', 'debug'], value: true },
  ]);
  assert.equal(draft.hasIn(['server', 'shutdown-timeout']), false);
  updateFieldWithBaseline(draft, server, field('debug'), false);

  // Positive drain budgets above 30s remain representable without client-side clamping.
  updateFieldWithBaseline(draft, server, shutdownField, 45);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['server', 'shutdown-timeout'], value: 45 },
  ]);
  assert.equal(getFieldSemanticValue(parseDocument(draft.toString()), shutdownField), 45);

  // Reverting an added value restores the original server bytes.
  updateFieldWithBaseline(draft, server, shutdownField, 0);
  assert.deepEqual(computeConfigChanges(server, draft), []);
  assert.equal(draft.toString(), server.toString());

  // Existing explicit positive value preserves comments on revert and allows explicit 0 override.
  const configuredYaml = `${SERVER_YAML.replace('port: 8317\n', 'port: 8317\n    shutdown-timeout: 45 # drain budget\n')}`;
  const configured = parseDocument(configuredYaml);
  assert.equal(getFieldSemanticValue(configured, shutdownField), 45);
  const zeroDraft = configured.clone();
  updateFieldWithBaseline(zeroDraft, configured, shutdownField, 0);
  assert.deepEqual(computeConfigChanges(configured, zeroDraft), [
    { path: ['server', 'shutdown-timeout'], value: 0 },
  ]);
  assert.equal(getFieldSemanticValue(parseDocument(zeroDraft.toString()), shutdownField), 0);
  updateFieldWithBaseline(zeroDraft, configured, shutdownField, 45);
  assert.deepEqual(computeConfigChanges(configured, zeroDraft), []);
  assert.equal(zeroDraft.toString(), configured.toString());

  // Rebase carries a shutdownTimeout edit onto a newer baseline without dropping concurrent changes.
  const rebasedDraft = server.clone();
  updateFieldWithBaseline(rebasedDraft, server, shutdownField, 60);
  const newerYaml = SERVER_YAML.replace('port: 8317', 'port: 9000');
  const rebased = parseDocument(rebaseDraft(server, rebasedDraft, newerYaml) ?? '');
  assert.equal(rebased.getIn(['server', 'port']), 9000);
  assert.equal(getFieldSemanticValue(rebased, shutdownField), 60);
  assert.deepEqual(computeConfigChanges(parseDocument(newerYaml), rebased), [
    { path: ['server', 'shutdown-timeout'], value: 60 },
  ]);
});

test('antigravityTosPauseWindow sits in grp_antigravity_behavior, preserves omitted defaults, writes durations or disable words, and rebases beside siblings', () => {
  const pauseField = field('antigravityTosPauseWindow');
  assert.equal(pauseField.type, 'string');
  assert.equal(pauseField.sectionId, 'providers');
  assert.deepEqual(pauseField.yamlPath, ['oauth', 'providers', 'antigravity', 'tos-pause-window']);
  assert.equal(pauseField.placeholder, '0');

  const antigravityGroup = CONFIG_GROUPS.find((group) => group.id === 'grp_antigravity_behavior');
  assert.ok(antigravityGroup);
  assert.equal(antigravityGroup.sectionId, 'providers');
  assert.ok(antigravityGroup.fieldIds.includes('antigravityTosPauseWindow'));

  // Omitted default stays absent through empty confirmation and unrelated saves.
  const server = parseDocument(SERVER_YAML);
  const draft = server.clone();
  assert.equal(getFieldSemanticValue(server, pauseField), undefined);
  updateFieldWithBaseline(draft, server, pauseField, '');
  assert.equal(draft.hasIn(['oauth']), false);
  assert.equal(draft.toString(), server.toString());

  // Writing duration or disable words ("30m", "off", "0") emits the canonical path.
  for (const value of ['30m', 'off', '0']) {
    const edited = server.clone();
    updateFieldWithBaseline(edited, server, pauseField, value);
    assert.deepEqual(computeConfigChanges(server, edited), [
      { path: ['oauth'], value: { providers: { antigravity: { 'tos-pause-window': value } } } },
    ]);
    assert.equal(getFieldSemanticValue(parseDocument(edited.toString()), pauseField), value);
    updateFieldWithBaseline(edited, server, pauseField, '');
    assert.deepEqual(computeConfigChanges(server, edited), []);
    assert.equal(edited.toString(), server.toString());
  }

  // Existing explicit value preserves comments on revert and supports clearing to absent.
  const configuredYaml = `${SERVER_YAML}oauth:
    providers:
        antigravity:
            antigravity-credits: true # retained sibling
            tos-pause-window: 6h # explicit pool pause
`;
  const configured = parseDocument(configuredYaml);
  assert.equal(getFieldSemanticValue(configured, pauseField), '6h');

  const updatedDraft = configured.clone();
  updateFieldWithBaseline(updatedDraft, configured, pauseField, '2h');
  assert.deepEqual(computeConfigChanges(configured, updatedDraft), [
    { path: ['oauth', 'providers', 'antigravity', 'tos-pause-window'], value: '2h' },
  ]);
  updateFieldWithBaseline(updatedDraft, configured, pauseField, '6h');
  assert.equal(updatedDraft.toString(), configured.toString());

  const clearedDraft = configured.clone();
  updateFieldWithBaseline(clearedDraft, configured, pauseField, '');
  assert.deepEqual(computeConfigChanges(configured, clearedDraft), [
    { path: ['oauth', 'providers', 'antigravity', 'tos-pause-window'], remove: true },
  ]);
  assert.equal(clearedDraft.getIn(['oauth', 'providers', 'antigravity', 'antigravity-credits']), true);

  // Rebase carries an edit onto a newer baseline with concurrent sibling changes.
  const rebasedDraft = configured.clone();
  updateFieldWithBaseline(rebasedDraft, configured, pauseField, 'disabled');
  const newerYaml = configuredYaml.replace('antigravity-credits: true', 'antigravity-credits: false');
  const rebased = parseDocument(rebaseDraft(configured, rebasedDraft, newerYaml) ?? '');
  assert.equal(rebased.getIn(['oauth', 'providers', 'antigravity', 'antigravity-credits']), false);
  assert.equal(getFieldSemanticValue(rebased, pauseField), 'disabled');
  assert.deepEqual(computeConfigChanges(parseDocument(newerYaml), rebased), [
    { path: ['oauth', 'providers', 'antigravity', 'tos-pause-window'], value: 'disabled' },
  ]);
});

test('payloadReplaceRules schema registration, searchability, patch emission, and rebase preservation', () => {
  const replaceField = field('payloadReplaceRules');
  assert.equal(replaceField.sectionId, 'payload');
  assert.deepEqual(replaceField.yamlPath, ['requests', 'payload', 'replace']);
  assert.ok(replaceField.keywords?.includes('replace'));

  const payloadGroup = CONFIG_GROUPS.find((group) => group.id === 'grp_payload_rules');
  assert.ok(payloadGroup);
  assert.ok(payloadGroup.fieldIds.includes('payloadReplaceRules'));

  const server = parseDocument(SERVER_YAML);
  const draft = server.clone();
  const replaceValue = [
    {
      models: [{ name: '*', protocol: 'claude', 'from-protocol': 'openai' }],
      target: { role: 'system', positions: [1, 2] },
      replacements: [
        { 'you are hero': 'you are fool' },
        { pattern: '(?i)secret-(\\d+)', replacement: '[redacted-$1]' },
        { 'remove this phrase': '' },
      ],
    },
    {
      models: [{ name: 'gpt-*', protocol: 'codex' }],
      target: { paths: ['instructions', 'input.0.content'] },
      replacements: [{ pattern: '^prefix:\\s*', replacement: '' }],
    },
  ];
  writePayloadCategory(draft, 'replace', replaceValue);
  assert.deepEqual(computeConfigChanges(server, draft), [
    { path: ['requests', 'payload', 'replace'], value: replaceValue },
  ]);

  // Concurrent server update outside requests.payload.replace preserves the replace draft.
  const newer = SERVER_YAML.replace('port: 8317', 'port: 9000');
  const rebased = parseDocument(rebaseDraft(server, draft, newer) ?? '');
  assert.equal(rebased.getIn(['server', 'port']), 9000);
  assert.deepEqual(computeConfigChanges(parseDocument(newer), rebased), [
    { path: ['requests', 'payload', 'replace'], value: replaceValue },
  ]);

  // Clearing replace emits removal when server previously held replace rules.
  const populatedServer = parseDocument(draft.toString());
  const clearedDraft = populatedServer.clone();
  writePayloadCategory(clearedDraft, 'replace', []);
  assert.deepEqual(computeConfigChanges(populatedServer, clearedDraft), [
    { path: ['requests', 'payload', 'replace'], remove: true },
  ]);
});

test('Claude OAuth create_api_key scope switch stays omitted at default and persists explicit false', () => {
  const scopeField = field('claudeOAuthIncludeCreateAPIKey');
  assert.equal(scopeField.sectionId, 'providers');
  assert.equal(scopeField.type, 'switch');
  assert.equal(scopeField.defaultValue, true);
  assert.deepEqual(scopeField.yamlPath, ['oauth', 'providers', 'claude', 'oauth-include-create-api-key']);
  assert.equal(scopeField.legacyYamlPath, undefined);
  for (const keyword of ['claude', 'oauth', 'scope', 'create_api_key']) {
    assert.ok(scopeField.keywords?.includes(keyword), `expected keyword ${keyword}`);
  }
  const claudeGroup = CONFIG_GROUPS.find((group) => group.id === 'grp_claude_behavior');
  assert.ok(claudeGroup?.fieldIds.includes('claudeOAuthIncludeCreateAPIKey'));

  // Default install: omitted key reads as true and never writes a redundant line.
  const defaultServer = parseDocument(SERVER_YAML);
  const defaultDraft = defaultServer.clone();
  assert.equal(getFieldSemanticValue(defaultServer, scopeField), true);
  updateFieldWithBaseline(defaultDraft, defaultServer, scopeField, true);
  assert.deepEqual(computeConfigChanges(defaultServer, defaultDraft), []);
  assert.equal(defaultDraft.toString(), defaultServer.toString());

  // Toggling OFF writes explicit false; toggling back ON before save prunes empty ancestors.
  updateFieldWithBaseline(defaultDraft, defaultServer, scopeField, false);
  assert.deepEqual(computeConfigChanges(defaultServer, defaultDraft), [
    { path: ['oauth'], value: { providers: { claude: { 'oauth-include-create-api-key': false } } } },
  ]);
  updateFieldWithBaseline(defaultDraft, defaultServer, scopeField, true);
  assert.equal(defaultDraft.has('oauth'), false);
  assert.deepEqual(computeConfigChanges(defaultServer, defaultDraft), []);
  assert.equal(defaultDraft.toString(), defaultServer.toString());

  // Explicit false survives subsequent unrelated edits and reads back as false.
  const optedOutYaml = `${SERVER_YAML}oauth:
    providers:
        claude:
            oauth-include-create-api-key: false # org policy
        antigravity:
            tos-pause-window: 10m
`;
  const optedOutServer = parseDocument(optedOutYaml);
  const optedOutDraft = optedOutServer.clone();
  assert.equal(getFieldSemanticValue(optedOutServer, scopeField), false);
  updateFieldWithBaseline(optedOutDraft, optedOutServer, field('debug'), true);
  assert.deepEqual(computeConfigChanges(optedOutServer, optedOutDraft), [
    { path: ['observability', 'logs', 'debug'], value: true },
  ]);
  assert.equal(optedOutDraft.getIn(['oauth', 'providers', 'claude', 'oauth-include-create-api-key']), false);

  // Toggling explicit false back to true updates only the leaf key and reverting restores comments.
  const reenableDraft = optedOutServer.clone();
  updateFieldWithBaseline(reenableDraft, optedOutServer, scopeField, true);
  assert.deepEqual(computeConfigChanges(optedOutServer, reenableDraft), [
    { path: ['oauth', 'providers', 'claude', 'oauth-include-create-api-key'], value: true },
  ]);
  assert.equal(reenableDraft.getIn(['oauth', 'providers', 'antigravity', 'tos-pause-window']), '10m');
  updateFieldWithBaseline(reenableDraft, optedOutServer, scopeField, false);
  assert.equal(reenableDraft.toString(), optedOutServer.toString());

  // Explicit null in YAML matches Go *bool nil semantics (defaults to true).
  const nullServer = parseDocument('oauth:\n    providers:\n        claude:\n            oauth-include-create-api-key: null\n');
  assert.equal(getFieldSemanticValue(nullServer, scopeField), true);

  // Rebasing an opt-out onto a newer server baseline preserves sibling OAuth provider settings.
  const rebaseBase = parseDocument(SERVER_YAML);
  const rebaseEdit = rebaseBase.clone();
  updateFieldWithBaseline(rebaseEdit, rebaseBase, scopeField, false);
  const newerWithSibling = `${SERVER_YAML}oauth:
    providers:
        antigravity:
            tos-pause-window: 15m
`;
  const rebased = parseDocument(rebaseDraft(rebaseBase, rebaseEdit, newerWithSibling) ?? '');
  assert.equal(rebased.getIn(['oauth', 'providers', 'antigravity', 'tos-pause-window']), '15m');
  assert.equal(rebased.getIn(['oauth', 'providers', 'claude', 'oauth-include-create-api-key']), false);
  assert.deepEqual(computeConfigChanges(parseDocument(newerWithSibling), rebased), [
    { path: ['oauth', 'providers', 'claude'], value: { 'oauth-include-create-api-key': false } },
  ]);
});

test('model catalog source fields preserve absent default, emit canonical patches, clear cleanly, and rebase', () => {
  const catalogGroup = CONFIG_GROUPS.find((group) => group.id === 'grp_model_catalogs');
  assert.ok(catalogGroup);
  assert.equal(catalogGroup.sectionId, 'providers');
  assert.equal(catalogGroup.variant, 'rows');
  assert.deepEqual(catalogGroup.fieldIds, ['modelsCatalog', 'modelsCodexCatalog', 'modelsDevinCatalog']);

  const specs = [
    {
      id: 'modelsCatalog',
      key: 'catalog',
      values: ['https://mirror.example.test/models.json', '/etc/cpa/models.json'],
    },
    {
      id: 'modelsCodexCatalog',
      key: 'codex-catalog',
      values: ['https://mirror.example.test/codex_client_models.json', '/etc/cpa/codex.json'],
    },
    {
      id: 'modelsDevinCatalog',
      key: 'devin-catalog',
      values: ['https://mirror.example.test/devin_models.json', 'C:\\cpa\\devin_models.json'],
    },
  ] as const;

  const bareServer = parseDocument(SERVER_YAML);
  for (const spec of specs) {
    const catalogField = field(spec.id);
    assert.equal(catalogField.sectionId, 'providers');
    assert.equal(catalogField.type, 'string');
    assert.deepEqual(catalogField.yamlPath, ['models', spec.key]);
    assert.equal(catalogField.legacyYamlPath, undefined);

    // Unconfigured models stays absent so older CPA gateways remain untouched.
    const untouched = bareServer.clone();
    assert.equal(getFieldSemanticValue(bareServer, catalogField), undefined);
    updateFieldWithBaseline(untouched, bareServer, catalogField, '');
    assert.equal(untouched.hasIn(['models']), false);
    assert.equal(untouched.toString(), bareServer.toString());

    for (const value of spec.values) {
      const edited = bareServer.clone();
      updateFieldWithBaseline(edited, bareServer, catalogField, value);
      assert.deepEqual(computeConfigChanges(bareServer, edited), [
        { path: ['models'], value: { [spec.key]: value } },
      ]);
      assert.equal(getFieldSemanticValue(parseDocument(edited.toString()), catalogField), value);

      updateFieldWithBaseline(edited, bareServer, catalogField, '');
      assert.deepEqual(computeConfigChanges(bareServer, edited), []);
      assert.equal(edited.toString(), bareServer.toString());
    }
  }

  // Existing models section updates only the edited key, preserves sibling keys and comments,
  // and emits DELETE when a configured source is cleared.
  const configuredYaml = `${SERVER_YAML}models:
    catalog: https://custom.example.test/models.json # custom general catalog
    codex-catalog: /etc/cpa/codex_client_models.json
    devin-catalog: ""
`;
  const configured = parseDocument(configuredYaml);
  const generalField = field('modelsCatalog');
  const codexField = field('modelsCodexCatalog');
  const devinField = field('modelsDevinCatalog');
  assert.equal(getFieldSemanticValue(configured, generalField), 'https://custom.example.test/models.json');
  assert.equal(getFieldSemanticValue(configured, codexField), '/etc/cpa/codex_client_models.json');
  assert.equal(getFieldSemanticValue(configured, devinField), '');

  const updatedDraft = configured.clone();
  updateFieldWithBaseline(updatedDraft, configured, generalField, '/etc/cpa/custom-models.json');
  assert.deepEqual(computeConfigChanges(configured, updatedDraft), [
    { path: ['models', 'catalog'], value: '/etc/cpa/custom-models.json' },
  ]);
  updateFieldWithBaseline(updatedDraft, configured, generalField, 'https://custom.example.test/models.json');
  assert.equal(updatedDraft.toString(), configured.toString());

  const clearedDraft = configured.clone();
  updateFieldWithBaseline(clearedDraft, configured, codexField, '');
  assert.deepEqual(computeConfigChanges(configured, clearedDraft), [
    { path: ['models', 'codex-catalog'], remove: true },
  ]);
  assert.equal(clearedDraft.getIn(['models', 'catalog']), 'https://custom.example.test/models.json');

  // Rebase carries a models.devin-catalog edit onto a newer baseline with concurrent sibling changes.
  const rebaseDraftDoc = configured.clone();
  updateFieldWithBaseline(rebaseDraftDoc, configured, devinField, 'https://custom.example.test/devin.json');
  const newerYaml = configuredYaml.replace('/etc/cpa/codex_client_models.json', 'https://custom.example.test/codex.json');
  const rebased = parseDocument(rebaseDraft(configured, rebaseDraftDoc, newerYaml) ?? '');
  assert.equal(rebased.getIn(['models', 'codex-catalog']), 'https://custom.example.test/codex.json');
  assert.equal(getFieldSemanticValue(rebased, devinField), 'https://custom.example.test/devin.json');
  assert.deepEqual(computeConfigChanges(parseDocument(newerYaml), rebased), [
    { path: ['models', 'devin-catalog'], value: 'https://custom.example.test/devin.json' },
  ]);
});

test('server.server-id validates nonzero hyphenated UUIDs, generates valid v4 IDs, and stays omitted when untouched', () => {
  const serviceGroup = CONFIG_GROUPS.find((group) => group.id === 'grp_service');
  assert.ok(serviceGroup?.fieldIds.includes('serverId'));

  const serverIdField = field('serverId');
  assert.deepEqual(serverIdField.yamlPath, ['server', 'server-id']);
  assert.equal(serverIdField.type, 'server_id');
  assert.equal(serverIdField.defaultValue, undefined);

  // Validation matches CPA's nonzero hyphenated 36-char UUID rule.
  assert.equal(isValidServerId('20fb88e4-73ab-44db-b5b5-4e7120ba3368'), true);
  assert.equal(isValidServerId('  20FB88E4-73AB-44DB-B5B5-4E7120BA3368  '), true);
  assert.equal(isValidServerId('00000000-0000-0000-0000-000000000000'), false);
  assert.equal(isValidServerId('20fb88e473ab44dbb5b54e7120ba3368'), false);
  assert.equal(isValidServerId('not-a-uuid'), false);
  assert.equal(isValidServerId(''), false);
  assert.deepEqual(validateServerIdInput('   '), { kind: 'empty' });
  assert.deepEqual(validateServerIdInput('00000000-0000-0000-0000-000000000000'), { kind: 'invalid_uuid' });
  assert.equal(validateServerIdInput('20fb88e4-73ab-44db-b5b5-4e7120ba3368'), null);

  // Generated UUIDs are always lowercase, valid, and nonzero (including getRandomValues fallback).
  const generated = generateServerId();
  assert.equal(isValidServerId(generated), true);
  assert.equal(generated, generated.toLowerCase());

  const originalRandomUUID = globalThis.crypto?.randomUUID;
  if (globalThis.crypto) {
    Object.defineProperty(globalThis.crypto, 'randomUUID', { value: undefined, configurable: true });
    try {
      const fallback = generateServerId();
      assert.equal(isValidServerId(fallback), true);
      assert.equal(fallback, fallback.toLowerCase());
      assert.equal(fallback[14], '4');
    } finally {
      Object.defineProperty(globalThis.crypto, 'randomUUID', { value: originalRandomUUID, configurable: true });
    }
  }

  // Omitted server.server-id stays omitted during unrelated edits.
  const bareServer = parseDocument(SERVER_YAML);
  const editedPort = bareServer.clone();
  updateFieldWithBaseline(editedPort, bareServer, field('port'), 8318);
  assert.equal(getFieldSemanticValue(bareServer, serverIdField), undefined);
  assert.deepEqual(computeConfigChanges(bareServer, editedPort), [
    { path: ['server', 'port'], value: 8318 },
  ]);

  // Explicit server.server-id edit emits only server.server-id and rebases cleanly across concurrent sibling edits.
  const withIdYaml = 'server:\n  server-id: 11111111-1111-4111-8111-111111111111\n  port: 8317\n';
  const baseDoc = parseDocument(withIdYaml);
  const draftDoc = baseDoc.clone();
  updateFieldWithBaseline(draftDoc, baseDoc, serverIdField, '20FB88E4-73AB-44DB-B5B5-4E7120BA3368');
  assert.deepEqual(computeConfigChanges(baseDoc, draftDoc), [
    { path: ['server', 'server-id'], value: '20FB88E4-73AB-44DB-B5B5-4E7120BA3368' },
  ]);

  const concurrentYaml = 'server:\n  server-id: 11111111-1111-4111-8111-111111111111\n  port: 9000\n';
  const rebased = parseDocument(rebaseDraft(baseDoc, draftDoc, concurrentYaml) ?? '');
  assert.equal(rebased.getIn(['server', 'port']), 9000);
  assert.equal(getFieldSemanticValue(rebased, serverIdField), '20FB88E4-73AB-44DB-B5B5-4E7120BA3368');

  // Reconciling a draft advances rollback when it tracked the old baseline, while keeping pre-edit unsaved values.
  const idA = '11111111-1111-4111-8111-111111111111';
  const idB = '22222222-2222-4222-8222-222222222222';
  const idC = '33333333-3333-4333-8333-333333333333';
  assert.deepEqual(
    reconcileServerIdDraft({ isEditing: true, inputValue: 'bad', previousValue: idA }, idA, idB),
    { isEditing: true, inputValue: 'bad', previousValue: idB },
  );
  assert.deepEqual(
    reconcileServerIdDraft({ isEditing: true, inputValue: 'bad', previousValue: idC }, idA, idB),
    { isEditing: true, inputValue: 'bad', previousValue: idC },
  );
});

test('upstream.claude.cloak fields patch, clear, rebase, and preserve sibling settings', () => {
  const entrypointField = field('claudeCloakEntrypoint');
  const cacheTTLField = field('claudeCloakCacheTTL');
  const prefixField = field('claudeCloakSystemPromptPrefix');
  const fileField = field('claudeCloakSystemPromptPrefixFile');
  const reminderField = field('claudeCloakCallerSystemAsReminder');

  // Creating cloak defaults under an existing upstream.claude section sends only the new cloak map.
  const baseClaudeYaml = `${SERVER_YAML}upstream:
    claude:
        disable-claude-cloak-mode: false
        session-date-pin-days: 7
`;
  const baseClaude = parseDocument(baseClaudeYaml);
  const createdDraft = baseClaude.clone();
  updateFieldWithBaseline(createdDraft, baseClaude, entrypointField, 'sdk-cli');
  updateFieldWithBaseline(createdDraft, baseClaude, cacheTTLField, '1h');
  updateFieldWithBaseline(createdDraft, baseClaude, prefixField, 'Follow workspace policy.\nStay concise.');
  updateFieldWithBaseline(createdDraft, baseClaude, reminderField, true);
  assert.deepEqual(computeConfigChanges(baseClaude, createdDraft), [
    {
      path: ['upstream', 'claude', 'cloak'],
      value: {
        entrypoint: 'sdk-cli',
        'cache-ttl': '1h',
        'system-prompt-prefix': 'Follow workspace policy.\nStay concise.',
        'caller-system-as-reminder': true,
      },
    },
  ]);

  // Concurrent sibling addition under upstream.claude.cloak merges cleanly on rebase.
  const concurrentYaml = `${SERVER_YAML}upstream:
    claude:
        disable-claude-cloak-mode: false
        session-date-pin-days: 7
        cloak:
            system-prompt-prefix-file: /etc/cliproxyapi/prefix.txt
`;
  const rebased = parseDocument(rebaseDraft(baseClaude, createdDraft, concurrentYaml) ?? '');
  assert.equal(getFieldSemanticValue(rebased, entrypointField), 'sdk-cli');
  assert.equal(getFieldSemanticValue(rebased, cacheTTLField), '1h');
  assert.equal(getFieldSemanticValue(rebased, prefixField), 'Follow workspace policy.\nStay concise.');
  assert.equal(getFieldSemanticValue(rebased, fileField), '/etc/cliproxyapi/prefix.txt');
  assert.equal(getFieldSemanticValue(rebased, reminderField), true);

  // Editing and clearing individual cloak settings emits targeted paths and preserves siblings/comments.
  const fullCloakYaml = `${SERVER_YAML}upstream:
    claude:
        disable-claude-cloak-mode: false
        cloak:
            entrypoint: " SDK-CLI "
            cache-ttl: " 5M "
            system-prompt-prefix: "Existing prefix"
            system-prompt-prefix-file: /etc/cliproxyapi/prefix.txt
            caller-system-as-reminder: true
            operator-extra: retained # unmodeled sibling
`;
  const fullServer = parseDocument(fullCloakYaml);
  const editedDraft = fullServer.clone();
  assert.deepEqual(computeConfigChanges(fullServer, editedDraft), []);

  updateFieldWithBaseline(editedDraft, fullServer, cacheTTLField, '');
  updateFieldWithBaseline(editedDraft, fullServer, prefixField, '');
  updateFieldWithBaseline(editedDraft, fullServer, fileField, '/opt/cpa/custom-prefix.txt');
  updateFieldWithBaseline(editedDraft, fullServer, reminderField, false);
  assert.deepEqual(computeConfigChanges(fullServer, editedDraft), [
    { path: ['upstream', 'claude', 'cloak', 'cache-ttl'], remove: true },
    { path: ['upstream', 'claude', 'cloak', 'system-prompt-prefix'], remove: true },
    { path: ['upstream', 'claude', 'cloak', 'system-prompt-prefix-file'], value: '/opt/cpa/custom-prefix.txt' },
    { path: ['upstream', 'claude', 'cloak', 'caller-system-as-reminder'], value: false },
  ]);

  const readback = parseDocument(editedDraft.toString());
  assert.equal(getFieldSemanticValue(readback, entrypointField), 'sdk-cli');
  assert.equal(getFieldSemanticValue(readback, cacheTTLField), '');
  assert.equal(getFieldSemanticValue(readback, prefixField), undefined);
  assert.equal(getFieldSemanticValue(readback, fileField), '/opt/cpa/custom-prefix.txt');
  assert.equal(getFieldSemanticValue(readback, reminderField), false);
  assert.equal(readback.getIn(['upstream', 'claude', 'cloak', 'operator-extra']), 'retained');
  assert.equal(readback.getIn(['upstream', 'claude', 'disable-claude-cloak-mode']), false);

  // Rebase preserves a concurrent cache-ttl and caller-system-as-reminder change alongside another session's sibling update.
  const ttlEdited = fullServer.clone();
  updateFieldWithBaseline(ttlEdited, fullServer, cacheTTLField, '1h');
  updateFieldWithBaseline(ttlEdited, fullServer, reminderField, false);
  const concurrentEntrypoint = fullCloakYaml.replace('" SDK-CLI "', 'cli');
  const rebasedTTL = parseDocument(rebaseDraft(fullServer, ttlEdited, concurrentEntrypoint) ?? '');
  assert.equal(getFieldSemanticValue(rebasedTTL, entrypointField), 'cli');
  assert.equal(getFieldSemanticValue(rebasedTTL, cacheTTLField), '1h');
  assert.equal(getFieldSemanticValue(rebasedTTL, reminderField), false);
  assert.deepEqual(computeConfigChanges(parseDocument(concurrentEntrypoint), rebasedTTL), [
    { path: ['upstream', 'claude', 'cloak', 'cache-ttl'], value: '1h' },
    { path: ['upstream', 'claude', 'cloak', 'caller-system-as-reminder'], value: false },
  ]);
});

test('server.kv-store.thought-signature-ttl sits beside kvStorePath, preserves defaults and siblings, and rebases cleanly', () => {
  const serviceGroup = CONFIG_GROUPS.find((group) => group.id === 'grp_service');
  assert.ok(serviceGroup);
  assert.equal(
    serviceGroup.fieldIds.indexOf('thoughtSignatureTTL'),
    serviceGroup.fieldIds.indexOf('kvStorePath') + 1,
  );

  const ttlField = field('thoughtSignatureTTL');
  assert.equal(ttlField.sectionId, 'connectivity');
  assert.equal(ttlField.type, 'string');
  assert.equal(ttlField.defaultValue, '');
  assert.equal(ttlField.placeholder, '168h');
  assert.equal(ttlField.stringValidation, 'whole_second_duration');
  assert.deepEqual(ttlField.yamlPath, ['server', 'kv-store', 'thought-signature-ttl']);
  assert.equal(ttlField.legacyYamlPath, undefined);

  // Absent setting reads as empty string, stays omitted on unrelated edits, and prunes empty parent maps on revert.
  const bareServer = parseDocument(SERVER_YAML);
  const bareDraft = bareServer.clone();
  assert.equal(getFieldSemanticValue(bareServer, ttlField), '');
  updateFieldWithBaseline(bareDraft, bareServer, ttlField, '');
  assert.equal(bareDraft.hasIn(['server', 'kv-store']), false);
  assert.equal(bareDraft.toString(), bareServer.toString());

  updateFieldWithBaseline(bareDraft, bareServer, ttlField, '24h');
  assert.deepEqual(computeConfigChanges(bareServer, bareDraft), [
    { path: ['server', 'kv-store'], value: { 'thought-signature-ttl': '24h' } },
  ]);
  updateFieldWithBaseline(bareDraft, bareServer, ttlField, '');
  assert.equal(bareDraft.hasIn(['server', 'kv-store']), false);
  assert.equal(bareDraft.toString(), bareServer.toString());

  // Existing kv-store updates leaf path only, removes cleanly on clear, preserves siblings/comments, and rebases.
  const configuredYaml = `${SERVER_YAML.replace(
    'port: 8317',
    'port: 8317\n    kv-store:\n        disabled: false\n        path: /data/cpa/kv.db\n        thought-signature-ttl: 48h # retention\n        operator-extra: retained',
  )}`;
  const server = parseDocument(configuredYaml);
  assert.equal(getFieldSemanticValue(server, ttlField), '48h');

  const updated = server.clone();
  updateFieldWithBaseline(updated, server, ttlField, '720h');
  assert.deepEqual(computeConfigChanges(server, updated), [
    { path: ['server', 'kv-store', 'thought-signature-ttl'], value: '720h' },
  ]);
  updateFieldWithBaseline(updated, server, ttlField, '48h');
  assert.equal(updated.toString(), server.toString(), 'reverting restores original node and comment');

  const cleared = server.clone();
  updateFieldWithBaseline(cleared, server, ttlField, '');
  assert.deepEqual(computeConfigChanges(server, cleared), [
    { path: ['server', 'kv-store', 'thought-signature-ttl'], remove: true },
  ]);
  assert.equal(cleared.getIn(['server', 'kv-store', 'path']), '/data/cpa/kv.db');
  assert.equal(cleared.getIn(['server', 'kv-store', 'operator-extra']), 'retained');

  const concurrent = configuredYaml.replace('/data/cpa/kv.db', '/srv/cpa/kv.db');
  const rebaseEdit = server.clone();
  updateFieldWithBaseline(rebaseEdit, server, ttlField, '12h');
  const rebased = parseDocument(rebaseDraft(server, rebaseEdit, concurrent) ?? '');
  assert.equal(rebased.getIn(['server', 'kv-store', 'path']), '/srv/cpa/kv.db');
  assert.equal(rebased.getIn(['server', 'kv-store', 'thought-signature-ttl']), '12h');
  assert.deepEqual(computeConfigChanges(parseDocument(concurrent), rebased), [
    { path: ['server', 'kv-store', 'thought-signature-ttl'], value: '12h' },
  ]);
});

test('whole-second Go duration validation matches CPA parseThoughtSignatureTTL rules', () => {
  // Absent, blank, and valid whole-second durations >= 1s are accepted.
  for (const valid of [
    undefined,
    null,
    '',
    '   ',
    '1s',
    '+1s',
    '24h',
    '168h',
    '720h',
    ' 48h ',
    '\u008524h\u0085',
    '1h30m',
    '1h30m45s',
    '1.5m',
    '0.5h',
    '.5m',
    '1.s',
    '1.000s',
    '1000ms',
    '500ms500ms',
    '1000000us',
    '1000000\u00b5s',
    '1000000\u03bcs',
    '1000000000ns',
    '2562047h47m16s',
  ]) {
    assert.equal(validateWholeSecondDuration(valid), null, `expected valid: ${JSON.stringify(valid)}`);
  }

  // Zero, negative, and sub-1s durations fail minimum 1s.
  for (const tooShort of [
    '0',
    '+0',
    '-0',
    '0s',
    '0h0m0s',
    '-1s',
    '-5m',
    '500ms',
    '999ms',
    '500us',
    '500\u00b5s',
    '500ns',
    '0.5s',
    '-2562047h47m16s',
    0,
  ]) {
    assert.deepEqual(
      validateWholeSecondDuration(tooShort),
      { kind: 'too_short' },
      `expected too_short: ${JSON.stringify(tooShort)}`,
    );
  }

  // Durations >= 1s with sub-second remainder fail whole-second precision.
  for (const subSecond of ['1500ms', '1.5s', '1m500ms', '1s1ns', '0.001h']) {
    assert.deepEqual(
      validateWholeSecondDuration(subSecond),
      { kind: 'sub_second' },
      `expected sub_second: ${JSON.stringify(subSecond)}`,
    );
  }

  // Malformed syntax, unknown/missing units, scientific notation, overflow, and non-scalar values are invalid.
  for (const invalid of [
    'invalid',
    '7d',
    '168',
    '1h 30m',
    '.',
    '.s',
    '+',
    '-',
    '1S',
    '1H',
    '1e3s',
    '1constructor',
    '1toString',
    '1__proto__',
    '\ufeff24h',
    '2562048h',
    '2562047h47m17s',
    '-2562048h',
    168,
    true,
    ['24h'],
  ]) {
    assert.deepEqual(
      validateWholeSecondDuration(invalid),
      { kind: 'invalid' },
      `expected invalid: ${JSON.stringify(invalid)}`,
    );
  }

  // Go-compatible whitespace trimming strips U+0085 NEL and preserves U+FEFF BOM.
  assert.equal(trimGoSpace('\u008524h\u0085'), '24h');
  assert.equal(trimGoSpace('\ufeff24h'), '\ufeff24h');

  // Exact Go int64 boundary check.
  assert.equal(parseGoDurationNs('2562047h47m16.854775807s'), (1n << 63n) - 1n);
  assert.equal(parseGoDurationNs('2562047h47m16.854775808s'), null);
  assert.equal(parseGoDurationNs('-2562047h47m16.854775808s'), -(1n << 63n));
  assert.equal(parseGoDurationNs('-9223372036854775808ns'), -(1n << 63n));
  assert.equal(parseGoDurationNs('9223372036854775808ns'), null);

  // Document-level validator surfaces field issues directly from YAML.
  assert.deepEqual(
    validateConfigStringFields(parseDocument('server:\n  kv-store:\n    thought-signature-ttl: 500ms\n')),
    { thoughtSignatureTTL: { kind: 'too_short' } },
  );
  assert.deepEqual(
    validateConfigStringFields(parseDocument('server:\n  kv-store:\n    thought-signature-ttl: 1500ms\n')),
    { thoughtSignatureTTL: { kind: 'sub_second' } },
  );
  assert.deepEqual(
    validateConfigStringFields(parseDocument('server:\n  kv-store:\n    thought-signature-ttl: 168h\n')),
    {},
  );
});

const ANTIGRAVITY_PATH = ['oauth', 'providers', 'antigravity'];
const ANTIGRAVITY_YAML = `# gateway
server:
  port: 8317
oauth:
  providers:
    antigravity:
      aicode-endpoint-mode: v1internal
      refresh-mode: 'proactive' # keep the operator's spelling
      connection-pool:
        enabled: true
        max-idle-conns-per-host: 4
`;

test('Antigravity behavior fields use their v8 YAML paths without changing neighboring settings', () => {
  const scenarios = [
    { id: 'antigravityRefreshMode', path: ['refresh-mode'], fallback: 'proactive', value: 'lazy' },
    { id: 'antigravityRefreshLead', path: ['refresh-lead'], fallback: undefined, value: '500ms' },
    { id: 'antigravityGzipRequestMinBytes', path: ['gzip-request-min-bytes'], fallback: -1, value: 0 },
    { id: 'antigravityPreserveStreamUsageMetadata', path: ['preserve-stream-usage-metadata'], fallback: false, value: true },
    { id: 'antigravityUserAgentPlatform', path: ['user-agent-platform'], fallback: undefined, value: 'host' },
    { id: 'antigravityStrictHubEnvelope', path: ['strict-hub-envelope'], fallback: false, value: true },
    { id: 'antigravityPoolReuseWithinTurn', path: ['connection-pool', 'reuse-within-turn'], fallback: false, value: true },
    { id: 'antigravityPoolShareWithProbes', path: ['connection-pool', 'share-with-probes'], fallback: false, value: true },
  ];
  const group = CONFIG_GROUPS.find(({ id }) => id === 'grp_antigravity_behavior');
  const baseline = parseDocument(ANTIGRAVITY_YAML);
  const omitted = parseDocument('server: {port: 8317}\n');
  for (const { id, path, fallback, value } of scenarios) {
    const setting = field(id);
    assert.ok(group?.fieldIds.includes(id));
    assert.equal(getFieldSemanticValue(omitted, setting), fallback, id);
    const draft = baseline.clone();
    updateFieldWithBaseline(draft, baseline, setting, value);
    assert.deepEqual(computeConfigChanges(baseline, draft), [{ path: [...ANTIGRAVITY_PATH, ...path], value }], id);
    updateFieldWithBaseline(draft, baseline, setting, fallback);
    assert.deepEqual(computeConfigChanges(baseline, draft), [], id);
    assert.equal(draft.toString(), baseline.toString(), id);

    // Editing and reverting against a wholly omitted provider leaves no new parent maps.
    const emptyDraft = omitted.clone();
    updateFieldWithBaseline(emptyDraft, omitted, setting, value);
    updateFieldWithBaseline(emptyDraft, omitted, setting, fallback);
    assert.equal(emptyDraft.toString(), omitted.toString(), id);
  }
});

test('Antigravity enum choices distinguish the gateway host from CPA defaults and gzip zero from unset', () => {
  assert.deepEqual(field('antigravityRefreshMode').options?.map(({ value }) => value), ANTIGRAVITY_REFRESH_MODES);
  const platform = field('antigravityUserAgentPlatform');
  const values = platform.options?.map(({ value }) => value);
  assert.deepEqual(values?.slice(0, 2), ['', 'host']);
  assert.equal(new Set(values).size, 49);
  for (const pair of ['darwin/arm64', 'linux/amd64', 'openbsd/riscv64', 'wasip1/wasm']) {
    assert.ok(values?.includes(pair), pair);
  }
  assert.ok(!values?.includes('windows/arm'));
  const gzip = field('antigravityGzipRequestMinBytes');
  assert.equal(gzip.min, -1);
  assert.equal(gzip.precision, 0);

  const baseline = parseDocument(ANTIGRAVITY_YAML);
  baseline.setIn(platform.yamlPath, 'darwin/arm64');
  baseline.setIn(gzip.yamlPath, 0);
  const draft = baseline.clone();
  updateFieldWithBaseline(draft, baseline, platform, '');
  updateFieldWithBaseline(draft, baseline, gzip, null);
  assert.deepEqual(computeConfigChanges(baseline, draft), [
    { path: platform.yamlPath, remove: true },
    { path: gzip.yamlPath, value: -1 },
  ]);
});

test('Antigravity refresh lead accepts positive Go durations without changing whole-second TTL validation', () => {
  const refresh = field('antigravityRefreshLead');
  const baseline = parseDocument(ANTIGRAVITY_YAML);
  const draft = baseline.clone();
  for (const valid of ['', '5m', '500ms', '+1h30m', '1ns']) {
    updateFieldWithBaseline(draft, baseline, refresh, valid);
    assert.deepEqual(validateConfigStringFields(draft), {}, valid);
  }
  for (const invalid of ['0', '-1s', '0.1ns', '5', '5d', ' 5m ', ' ', '2562048h']) {
    updateFieldWithBaseline(draft, baseline, refresh, invalid);
    assert.deepEqual(validateConfigStringFields(draft), { [refresh.id]: { kind: 'positive_duration' } }, invalid);
  }
  updateFieldWithBaseline(draft, baseline, refresh, '500ms');
  updateFieldWithBaseline(draft, baseline, field('thoughtSignatureTTL'), '500ms');
  assert.deepEqual(validateConfigStringFields(draft), { thoughtSignatureTTL: { kind: 'too_short' } });
});

test('server.kv-store sync-mode, sync-interval, and ttl-refresh-threshold preserve defaults, siblings, comments, and rebase cleanly', () => {
  const serviceGroup = CONFIG_GROUPS.find((group) => group.id === 'grp_service');
  assert.ok(serviceGroup);
  const ttlIndex = serviceGroup.fieldIds.indexOf('thoughtSignatureTTL');
  assert.deepEqual(
    serviceGroup.fieldIds.slice(ttlIndex + 1, ttlIndex + 4),
    ['kvStoreSyncMode', 'kvStoreSyncInterval', 'kvStoreTtlRefreshThreshold'],
  );

  const syncModeField = field('kvStoreSyncMode');
  assert.equal(syncModeField.sectionId, 'connectivity');
  assert.equal(syncModeField.type, 'select');
  assert.equal(syncModeField.defaultValue, '');
  assert.equal(syncModeField.validateOption, true);
  assert.deepEqual(syncModeField.yamlPath, ['server', 'kv-store', 'sync-mode']);
  assert.deepEqual(syncModeField.options?.map(({ value }) => value), ['', ...KV_STORE_SYNC_MODES]);

  const syncIntervalField = field('kvStoreSyncInterval');
  assert.equal(syncIntervalField.sectionId, 'connectivity');
  assert.equal(syncIntervalField.type, 'string');
  assert.equal(syncIntervalField.defaultValue, '');
  assert.equal(syncIntervalField.placeholder, '5s');
  assert.equal(syncIntervalField.stringValidation, 'min_100ms_duration');
  assert.deepEqual(syncIntervalField.yamlPath, ['server', 'kv-store', 'sync-interval']);

  const thresholdField = field('kvStoreTtlRefreshThreshold');
  assert.equal(thresholdField.sectionId, 'connectivity');
  assert.equal(thresholdField.type, 'number');
  assert.equal(thresholdField.defaultValue, undefined);
  assert.equal(thresholdField.allowEmpty, true);
  assert.equal(thresholdField.placeholder, '0');
  assert.equal(thresholdField.step, 0.1);
  assert.equal(thresholdField.numberValidation, 'unit_interval');
  assert.deepEqual(thresholdField.yamlPath, ['server', 'kv-store', 'ttl-refresh-threshold']);

  // Unset options stay omitted on bare/older configs even when unrelated settings are edited.
  const bareServer = parseDocument(SERVER_YAML);
  assert.equal(getFieldSemanticValue(bareServer, syncModeField), '');
  assert.equal(getFieldSemanticValue(bareServer, syncIntervalField), '');
  assert.equal(getFieldSemanticValue(bareServer, thresholdField), undefined);

  const unrelatedDraft = bareServer.clone();
  updateFieldWithBaseline(unrelatedDraft, bareServer, field('port'), 8318);
  assert.equal(unrelatedDraft.hasIn(['server', 'kv-store']), false);
  assert.deepEqual(computeConfigChanges(bareServer, unrelatedDraft), [
    { path: ['server', 'port'], value: 8318 },
  ]);

  // Setting explicit values writes only the new kv-store entries; explicit 0 is preserved, and clearing prunes empty maps.
  const addedDraft = bareServer.clone();
  updateFieldWithBaseline(addedDraft, bareServer, syncModeField, 'periodic');
  updateFieldWithBaseline(addedDraft, bareServer, syncIntervalField, '250ms');
  updateFieldWithBaseline(addedDraft, bareServer, thresholdField, 0);
  assert.deepEqual(computeConfigChanges(bareServer, addedDraft), [
    {
      path: ['server', 'kv-store'],
      value: {
        'sync-mode': 'periodic',
        'sync-interval': '250ms',
        'ttl-refresh-threshold': 0,
      },
    },
  ]);

  updateFieldWithBaseline(addedDraft, bareServer, syncModeField, '');
  updateFieldWithBaseline(addedDraft, bareServer, syncIntervalField, '');
  updateFieldWithBaseline(addedDraft, bareServer, thresholdField, null);
  assert.equal(addedDraft.hasIn(['server', 'kv-store']), false);
  assert.equal(addedDraft.toString(), bareServer.toString());

  // Existing kv-store normalizes mode case/whitespace, preserves siblings/comments, deletes cleared leaves, and rebases cleanly.
  const configuredYaml = `${SERVER_YAML.replace(
    'port: 8317',
    'port: 8317\n    kv-store:\n        disabled: false\n        path: /data/cpa/kv.db\n        thought-signature-ttl: 48h # retention\n        sync-mode: " Batch "\n        sync-interval: 10s # flush cadence\n        ttl-refresh-threshold: 0.5\n        operator-extra: retained',
  )}`;
  const configured = parseDocument(configuredYaml);
  assert.equal(getFieldSemanticValue(configured, syncModeField), 'batch');
  assert.equal(getFieldSemanticValue(configured, syncIntervalField), '10s');
  assert.equal(getFieldSemanticValue(configured, thresholdField), 0.5);

  // Confirming the normalized value preserves the stored node byte-identically.
  const untouched = configured.clone();
  updateFieldWithBaseline(untouched, configured, syncModeField, 'batch');
  assert.equal(untouched.toString(), configured.toString());

  const leafEdited = configured.clone();
  updateFieldWithBaseline(leafEdited, configured, syncIntervalField, '100ms');
  updateFieldWithBaseline(leafEdited, configured, thresholdField, 0.75);
  assert.deepEqual(computeConfigChanges(configured, leafEdited), [
    { path: ['server', 'kv-store', 'sync-interval'], value: '100ms' },
    { path: ['server', 'kv-store', 'ttl-refresh-threshold'], value: 0.75 },
  ]);
  updateFieldWithBaseline(leafEdited, configured, syncIntervalField, '10s');
  updateFieldWithBaseline(leafEdited, configured, thresholdField, 0.5);
  assert.equal(leafEdited.toString(), configured.toString());

  const cleared = configured.clone();
  updateFieldWithBaseline(cleared, configured, syncModeField, '');
  updateFieldWithBaseline(cleared, configured, syncIntervalField, '');
  updateFieldWithBaseline(cleared, configured, thresholdField, null);
  assert.deepEqual(computeConfigChanges(configured, cleared), [
    { path: ['server', 'kv-store', 'sync-mode'], remove: true },
    { path: ['server', 'kv-store', 'sync-interval'], remove: true },
    { path: ['server', 'kv-store', 'ttl-refresh-threshold'], remove: true },
  ]);
  assert.equal(cleared.getIn(['server', 'kv-store', 'thought-signature-ttl']), '48h');
  assert.equal(cleared.getIn(['server', 'kv-store', 'operator-extra']), 'retained');

  const concurrent = configuredYaml.replace('/data/cpa/kv.db', '/srv/cpa/kv.db');
  const localEdit = configured.clone();
  updateFieldWithBaseline(localEdit, configured, syncModeField, 'periodic');
  updateFieldWithBaseline(localEdit, configured, thresholdField, 0);
  const rebased = parseDocument(rebaseDraft(configured, localEdit, concurrent) ?? '');
  assert.equal(rebased.getIn(['server', 'kv-store', 'path']), '/srv/cpa/kv.db');
  assert.equal(rebased.getIn(['server', 'kv-store', 'sync-mode']), 'periodic');
  assert.equal(rebased.getIn(['server', 'kv-store', 'ttl-refresh-threshold']), 0);
  assert.deepEqual(computeConfigChanges(parseDocument(concurrent), rebased), [
    { path: ['server', 'kv-store', 'sync-mode'], value: 'periodic' },
    { path: ['server', 'kv-store', 'ttl-refresh-threshold'], value: 0 },
  ]);
});

test('KV store sync-mode, sync-interval (>=100ms), and ttl-refresh-threshold ([0, 1)) validation matches CPA rules without altering whole-second TTL checks', () => {
  // sync-interval accepts Go durations >= 100ms including sub-second and fractional forms.
  for (const valid of [
    undefined,
    null,
    '',
    '   ',
    '\u00855s\u0085',
    '100ms',
    ' 100ms ',
    '150ms',
    '250ms',
    '1.5s',
    '5s',
    '1m',
    '100000us',
    '100000\u00b5s',
    '100000\u03bcs',
    '100000000ns',
  ]) {
    assert.equal(validateMin100msDuration(valid), null, `expected valid interval: ${JSON.stringify(valid)}`);
  }

  for (const tooShort of ['0', '0s', '-1s', '-100ms', '99ms', '99.9ms', '50ms', '500us', 0]) {
    assert.deepEqual(
      validateMin100msDuration(tooShort),
      { kind: 'too_short_100ms' },
      `expected too_short_100ms: ${JSON.stringify(tooShort)}`,
    );
  }

  for (const invalid of ['invalid', '100', '5d', '1h 30m', '\ufeff5s', '2562048h', 100, true, ['5s']]) {
    assert.deepEqual(
      validateMin100msDuration(invalid),
      { kind: 'invalid_100ms_duration' },
      `expected invalid_100ms_duration: ${JSON.stringify(invalid)}`,
    );
  }

  // Sub-second durations >= 100ms stay valid for sync-interval while thought-signature-ttl keeps whole-second precision.
  const mixed = parseDocument(
    'server:\n  kv-store:\n    thought-signature-ttl: 168h\n    sync-mode: " Periodic "\n    sync-interval: 150ms\n    ttl-refresh-threshold: 0\n',
  );
  assert.deepEqual(validateConfigScalarFields(mixed), {});

  const ttlStillStrict = parseDocument(
    'server:\n  kv-store:\n    thought-signature-ttl: 1500ms\n    sync-interval: 150ms\n',
  );
  assert.deepEqual(validateConfigScalarFields(ttlStillStrict), {
    thoughtSignatureTTL: { kind: 'sub_second' },
  });

  // ttl-refresh-threshold accepts omitted/null and numbers in [0, 1), rejecting negatives, >=1, non-finite, and strings.
  for (const valid of [undefined, null, 0, -0, 0.01, 0.5, 0.75, 0.9999]) {
    assert.equal(validateUnitInterval(valid), null, `expected valid threshold: ${JSON.stringify(valid)}`);
  }
  for (const invalid of [-0.01, -0.1, 1, 1.0, 1.5, Number.NaN, Number.POSITIVE_INFINITY, Number.NEGATIVE_INFINITY, '0.5', '', true, ['0.5']]) {
    assert.deepEqual(
      validateUnitInterval(invalid),
      { kind: 'unit_interval' },
      `expected unit_interval error: ${JSON.stringify(invalid)}`,
    );
  }

  assert.deepEqual(
    validateConfigScalarFields(
      parseDocument(
        'server:\n  kv-store:\n    sync-mode: invalid\n    sync-interval: 50ms\n    ttl-refresh-threshold: 1\n',
      ),
    ),
    {
      kvStoreSyncMode: { kind: 'invalid_select_option' },
      kvStoreSyncInterval: { kind: 'too_short_100ms' },
      kvStoreTtlRefreshThreshold: { kind: 'unit_interval' },
    },
  );
  assert.deepEqual(
    validateConfigScalarFields(
      parseDocument('server:\n  kv-store:\n    sync-mode: true\n    ttl-refresh-threshold: "0.5"\n'),
    ),
    {
      kvStoreSyncMode: { kind: 'invalid_select_option' },
      kvStoreTtlRefreshThreshold: { kind: 'unit_interval' },
    },
  );
  assert.deepEqual(
    validateConfigScalarFields(
      parseDocument('server:\n  kv-store:\n    ttl-refresh-threshold: .nan\n'),
    ),
    {
      kvStoreTtlRefreshThreshold: { kind: 'unit_interval' },
    },
  );

  // Strict decimal parsing and raw unparsed threshold drafts (e.g. "." or "1e") override stale YAML state.
  assert.equal(parseStrictFiniteNumber('0.5'), 0.5);
  assert.equal(parseStrictFiniteNumber('.5'), 0.5);
  assert.equal(parseStrictFiniteNumber('0.'), 0);
  assert.equal(parseStrictFiniteNumber('-0'), 0);
  assert.equal(parseStrictFiniteNumber('1e-1'), 0.1);
  for (const unparsed of ['', '   ', '.', '-', '+', '-.', '1e', '1e-', 'abc', '0x0', 'NaN', 'Infinity', '1e309', `${'1'.repeat(40000)}x`]) {
    assert.equal(parseStrictFiniteNumber(unparsed), null, `expected unparsed null: ${JSON.stringify(unparsed)}`);
  }

  const validThresholdDoc = parseDocument('server:\n  kv-store:\n    ttl-refresh-threshold: 0.5\n');
  const clearedThresholdDoc = parseDocument('server:\n  port: 8317\n');
  for (const badDraft of ['.', '-', '-.', '1e', 'abc', '1', '-0.1']) {
    assert.deepEqual(
      validateConfigScalarFields(validThresholdDoc, { kvStoreTtlRefreshThreshold: badDraft }),
      { kvStoreTtlRefreshThreshold: { kind: 'unit_interval' } },
      `expected unit_interval draft error over valid YAML: ${JSON.stringify(badDraft)}`,
    );
    assert.deepEqual(
      validateConfigScalarFields(clearedThresholdDoc, { kvStoreTtlRefreshThreshold: badDraft }),
      { kvStoreTtlRefreshThreshold: { kind: 'unit_interval' } },
      `expected unit_interval draft error over cleared YAML: ${JSON.stringify(badDraft)}`,
    );
  }
  assert.deepEqual(
    validateConfigScalarFields(clearedThresholdDoc, { kvStoreTtlRefreshThreshold: '0.5' }),
    {},
  );
});

test('validateHttpHeaderValue rejects HTTP control characters for google-ultra client-version', () => {
  for (const valid of [undefined, null, '', '1.2.3', '\t1.0\t', '  1.2.3  ', 'gl-node/20.0.0 gax/4.0.0']) {
    assert.equal(validateHttpHeaderValue(valid), null, `expected valid: ${JSON.stringify(valid)}`);
  }
  for (const invalid of ['1.0\r\nX-Test: 1', '1.0\n2', '1\t0', '1.0\t2', '1.0\x00', '1.0\x1f', '1.0\x7f']) {
    assert.deepEqual(validateHttpHeaderValue(invalid), { kind: 'http_control_chars' });
  }
  const invalidDoc = parseDocument(
    'oauth:\n  providers:\n    google-ultra:\n      client-version: "1.0\\r\\nInjected: bad"\n',
  );
  assert.deepEqual(validateConfigScalarFields(invalidDoc), {
    googleUltraClientVersion: { kind: 'http_control_chars' },
  });
  const validDoc = parseDocument(
    'oauth:\n  providers:\n    google-ultra:\n      client-id: client-1\n      client-secret: __OMCPA_UNCHANGED__\n      client-version: "1.2.3"\n',
  );
  assert.deepEqual(validateConfigScalarFields(validDoc), {});
});

test('Google AI Ultra group sits right above Codex behavior and built-in presets match draft and redacted states', () => {
  const providerGroups = CONFIG_GROUPS.filter((g) => g.sectionId === 'providers').map((g) => g.id);
  const ultraIdx = providerGroups.indexOf('grp_google_ultra');
  const codexIdx = providerGroups.indexOf('grp_codex_behavior');
  assert.ok(ultraIdx > 0, 'expected grp_google_ultra after shared model catalogs');
  assert.equal(ultraIdx, codexIdx - 1, 'expected grp_google_ultra immediately above grp_codex_behavior');

  assert.deepEqual(
    GOOGLE_ULTRA_PRESETS.map((p) => p.id),
    ['opencode', 'openclaw', 'hermes', 'oh-my-pi', 'pi'],
  );
  assert.equal(getGoogleUltraPreset('oh-my-pi')?.label, 'Oh-My-Pi');
  for (const preset of GOOGLE_ULTRA_PRESETS) {
    if (preset.id !== 'oh-my-pi') {
      assert.ok(clientIconId(preset.id), `expected icon mapping for preset ${preset.id}`);
    }
    assert.match(preset.clientId, /^\d+-[a-z0-9]+\.apps\.googleusercontent\.com$/, preset.id);
    assert.equal(validateHttpHeaderValue(preset.clientVersion), null, preset.id);
    assert.match(preset.clientSecret, /^GOCSPX-[A-Za-z0-9_-]{28}$/, preset.id);
    assert.equal(
      matchGoogleUltraPreset({
        clientId: preset.clientId,
        clientVersion: preset.clientVersion,
        clientSecret: preset.clientSecret,
      })?.id,
      preset.id,
    );
    assert.equal(
      matchGoogleUltraPreset({
        clientId: preset.clientId,
        clientVersion: preset.clientVersion,
        clientSecret: CONFIG_UNCHANGED_SENTINEL,
      })?.id,
      preset.id,
    );
  }

  const openCode = getGoogleUltraPreset('opencode')!;
  assert.equal(matchGoogleUltraPreset({ clientId: '', clientVersion: '', clientSecret: '' }), undefined);
  assert.equal(
    matchGoogleUltraPreset({
      clientId: openCode.clientId,
      clientVersion: openCode.clientVersion,
      clientSecret: '',
    }),
    undefined,
  );
  assert.equal(
    matchGoogleUltraPreset({
      clientId: openCode.clientId,
      clientVersion: 'opencode/9.9.9',
      clientSecret: CONFIG_UNCHANGED_SENTINEL,
    }),
    undefined,
  );
  assert.equal(
    matchGoogleUltraPreset({
      clientId: openCode.clientId,
      clientVersion: openCode.clientVersion,
      clientSecret: 'custom-secret',
    }),
    undefined,
  );
});

test('validateTrimmedPositiveDuration matches MetaConfig.Validate and preserves strict Antigravity rules', () => {
  for (const valid of [
    undefined,
    null,
    '',
    '   ',
    '\t\n\u0085',
    '60s',
    ' 60s ',
    '\u008590s\u0085',
    '500ms',
    '1.5s',
    '1ns',
    '+1h30m',
    '999s',
    '15m',
  ]) {
    assert.equal(validateTrimmedPositiveDuration(valid), null, `expected valid: ${JSON.stringify(valid)}`);
  }

  for (const invalid of [
    '0',
    '0s',
    '-5s',
    '-1ns',
    '5',
    '5d',
    '1h 30m',
    'bad',
    '\ufeff60s',
    '2562048h',
    60,
    true,
    ['60s'],
  ]) {
    assert.deepEqual(
      validateTrimmedPositiveDuration(invalid),
      { kind: 'positive_duration' },
      `expected positive_duration issue for: ${JSON.stringify(invalid)}`,
    );
  }

  // Whitespace around a positive duration is valid for Meta (strings.TrimSpace in CPA),
  // whereas antigravityRefreshLead keeps strict non-trimmed positive_duration validation.
  const mixedDoc = parseDocument(
    'oauth:\n  providers:\n    antigravity:\n      refresh-lead: " 5m "\nupstream:\n  meta:\n    connection-pool:\n      idle-conn-timeout: " 60s "\n',
  );
  assert.deepEqual(validateConfigStringFields(mixedDoc), {
    antigravityRefreshLead: { kind: 'positive_duration' },
  });

  const invalidMetaDoc = parseDocument(
    'upstream:\n  meta:\n    connection-pool:\n      idle-conn-timeout: "0s"\n',
  );
  assert.deepEqual(validateConfigScalarFields(invalidMetaDoc), {
    metaPoolIdleConnTimeout: { kind: 'positive_duration' },
  });
});

test('Meta upstream connection pool computes sparse patches and rebases cleanly around siblings', () => {
  const baseYaml = [
    'upstream:',
    '  claude:',
    '    cloak:',
    '      entrypoint: cli',
    '  meta:',
    '    connection-pool:',
    '      enabled: false',
    '      idle-conn-timeout: 60s',
    '      max-idle-conns-per-host: 2',
    '',
  ].join('\n');

  const draftDoc = parseDocument(baseYaml);
  const baseDoc = parseDocument(baseYaml);
  const enabled = ALL_CONFIG_FIELDS.find((f) => f.id === 'metaPoolEnabled')!;
  const idleTimeout = ALL_CONFIG_FIELDS.find((f) => f.id === 'metaPoolIdleConnTimeout')!;
  const maxIdle = ALL_CONFIG_FIELDS.find((f) => f.id === 'metaPoolMaxIdleConnsPerHost')!;

  updateFieldWithBaseline(draftDoc, baseDoc, enabled, true);
  updateFieldWithBaseline(draftDoc, baseDoc, idleTimeout, '');
  updateFieldWithBaseline(draftDoc, baseDoc, maxIdle, 0);

  const changes = computeConfigChanges(baseDoc, draftDoc);
  assert.deepEqual(changes, [
    { path: ['upstream', 'meta', 'connection-pool', 'enabled'], value: true },
    { path: ['upstream', 'meta', 'connection-pool', 'idle-conn-timeout'], remove: true },
    { path: ['upstream', 'meta', 'connection-pool', 'max-idle-conns-per-host'], value: 0 },
  ]);

  // Sibling edits landing upstream before rebase must survive alongside untouched fields.
  const remoteYaml = [
    'upstream:',
    '  claude:',
    '    cloak:',
    '      entrypoint: desktop',
    '  meta:',
    '    connection-pool:',
    '      enabled: false',
    '      idle-conn-timeout: 60s',
    '      max-idle-conns-per-host: 8',
    '',
  ].join('\n');
  const rebased = parseDocument(rebaseDraft(baseDoc, draftDoc, remoteYaml) ?? '');
  assert.equal(rebased.getIn(['upstream', 'claude', 'cloak', 'entrypoint']), 'desktop');
  assert.equal(rebased.getIn(enabled.yamlPath), true);
  assert.equal(rebased.hasIn(idleTimeout.yamlPath), false);
  assert.equal(rebased.getIn(maxIdle.yamlPath), 0);
});

test('visualDiff masks replaced, added, context, collection, caller-key, and proxy credentials without altering non-secret diffs', () => {
  const baseline = parseDocument([
    'access:',
    '  api-keys:',
    '    - sk-caller-key-context',
    'server:',
    '  port: 8317',
    '  github-token: __OMCPA_UNCHANGED__',
    'requests:',
    '  proxy-url: http://proxy.example:3128',
    'oauth:',
    '  providers:',
    '    google-ultra:',
    '      client-id: pub-client',
    '      client-secret: __OMCPA_UNCHANGED__',
    'upstream:',
    '  codex:',
    '    live-media-relay:',
    '      ice-servers:',
    '        - urls:',
    '            - turn:relay.example:3478',
    '          username: __OMCPA_UNCHANGED__',
    '          credential: __OMCPA_UNCHANGED__',
    '',
  ].join('\n'));

  const diff = visualDiff(baseline, [
    { path: ['server', 'port'], value: 8318 },
    { path: ['requests', 'proxy-url'], value: 'http://user:proxy-pass@proxy.example:3128?token=qsecret' },
    { path: ['oauth', 'providers', 'google-ultra', 'client-secret'], value: 'GOCSPX-plain-secret' },
    {
      path: ['upstream', 'codex', 'live-media-relay', 'ice-servers'],
      value: [
        { urls: ['turn:relay.example:3478'], username: '__OMCPA_UNCHANGED__', credential: 'turn-plain-secret' },
      ],
    },
  ]);

  const allText = diff.hunks.flat().map((line) => `${line.kind}:${line.text}`).join('\n');
  assert.ok(allText.includes('context:    - ••••••••'));
  assert.ok(allText.includes('removed:  port: 8317'));
  assert.ok(allText.includes('added:  port: 8318'));
  assert.ok(allText.includes('context:  github-token: ••••••••'));
  assert.ok(allText.includes('added:  proxy-url: http://••••••••@proxy.example:3128?••••••••'));
  assert.ok(allText.includes('removed:      client-secret: ••••••••'));
  assert.ok(allText.includes('added:      client-secret: ••••••••'));
  assert.ok(allText.includes('context:          username: ••••••••'));
  assert.ok(allText.includes('removed:          credential: ••••••••'));
  assert.ok(allText.includes('added:          credential: ••••••••'));
  for (const leaked of ['sk-caller-key-context', 'GOCSPX-plain-secret', 'turn-plain-secret', 'proxy-pass', 'qsecret', '__OMCPA_UNCHANGED__']) {
    assert.ok(!allText.includes(leaked), `preview leaked ${leaked}:\n${allText}`);
  }

  // Schemeless and malformed scheme-qualified proxy URLs keep host/scheme while masking credentials and query/fragment.
  const schemelessDiff = visualDiff(
    parseDocument('requests:\n  proxy-url: proxy.example:3128\n'),
    [{ path: ['requests', 'proxy-url'], value: 'proxy.example:3128?token=a@b-secret' }],
  );
  const schemelessText = schemelessDiff.hunks.flat().map((line) => `${line.kind}:${line.text}`).join('\n');
  assert.ok(schemelessText.includes('added:  proxy-url: proxy.example:3128?••••••••'));
  assert.ok(!schemelessText.includes('b-secret'));

  const malformedProxyDiff = visualDiff(
    parseDocument('requests:\n  proxy-url: http://proxy.example:3128\n'),
    [{ path: ['requests', 'proxy-url'], value: 'http://user:proxy-pass@host:bad/path?token=a@b-secret' }],
  );
  const malformedProxyText = malformedProxyDiff.hunks.flat().map((line) => `${line.kind}:${line.text}`).join('\n');
  assert.ok(malformedProxyText.includes('added:  proxy-url: http://••••••••@host:bad/path?••••••••'));
  assert.ok(!malformedProxyText.includes('proxy-pass'));
  assert.ok(!malformedProxyText.includes('b-secret'));

  // Legacy top-level caller api-keys stay masked in context while v8 provider maps keep non-secret fields readable.
  const legacyDiff = visualDiff(
    parseDocument('api-keys:\n  - sk-legacy-caller\nport: 8317\n'),
    [{ path: ['port'], value: 8318 }],
  );
  const legacyText = legacyDiff.hunks.flat().map((line) => line.text).join('\n');
  assert.ok(legacyText.includes('- ••••••••'));
  assert.ok(!legacyText.includes('sk-legacy-caller'));

  const v8ProvidersDiff = visualDiff(
    parseDocument('api-keys:\n  openai:\n    - api-key: __OMCPA_UNCHANGED__\n      base-url: https://api.example.com\n'),
    [{ path: ['api-keys', 'openai'], value: [{ 'api-key': 'sk-upstream-new', 'base-url': 'https://api2.example.com' }] }],
  );
  const v8ProvidersText = v8ProvidersDiff.hunks.flat().map((line) => `${line.kind}:${line.text}`).join('\n');
  assert.ok(v8ProvidersText.includes('added:      base-url: https://api2.example.com'));
  assert.ok(!v8ProvidersText.includes('sk-upstream-new'));

  // Non-map baselines and duplicate object references in a patch never throw or emit YAML anchors.
  const shared = { name: 'gpt-5' };
  const scalarDiff = visualDiff(parseDocument('scalar-baseline'), [{ path: ['items'], value: [shared, shared] }]);
  const scalarText = scalarDiff.hunks.flat().map((line) => line.text).join('\n');
  assert.ok(scalarText.includes('name: gpt-5'));
  assert.ok(!scalarText.includes('&a1'));
});

test('routing.cooldown.status-code schema, validation, patching, and rebasing match CPA semantics', () => {
  const networkGroup = CONFIG_GROUPS.find((group) => group.id === 'grp_proxy_retry');
  assert.ok(networkGroup);
  const transientIdx = networkGroup.fieldIds.indexOf('transientErrorCooldownSeconds');
  const statusIdx = networkGroup.fieldIds.indexOf('cooldownStatusCode');
  assert.equal(statusIdx, transientIdx + 1);

  const field = ALL_CONFIG_FIELDS.find((entry) => entry.id === 'cooldownStatusCode');
  assert.ok(field);
  assert.deepEqual(field.yamlPath, ['routing', 'cooldown', 'status-code']);
  assert.equal(field.allowEmpty, true);
  assert.equal(field.placeholder, '429');
  assert.equal(field.numberValidation, 'cooldown_status_code');

  for (const valid of [undefined, null, 0, -0, 400, 429, 529, 599]) {
    assert.equal(validateCooldownStatusCode(valid), null, `expected valid status code: ${JSON.stringify(valid)}`);
  }
  for (const invalid of [-1, 1, 200, 399, 600, 429.5, Number.NaN, Number.POSITIVE_INFINITY, '529', '', true, [529]]) {
    assert.deepEqual(
      validateCooldownStatusCode(invalid),
      { kind: 'cooldown_status_code' },
      `expected cooldown_status_code error: ${JSON.stringify(invalid)}`,
    );
  }

  // Raw unparsed drafts and out-of-range YAML values both trigger validation errors.
  const validDoc = parseDocument('routing:\n  cooldown:\n    status-code: 529\n');
  const omittedDoc = parseDocument('routing:\n  cooldown:\n    disable-cooling: false\n');
  assert.deepEqual(validateConfigScalarFields(validDoc), {});
  assert.deepEqual(validateConfigScalarFields(omittedDoc), {});
  assert.deepEqual(
    validateConfigScalarFields(parseDocument('routing:\n  cooldown:\n    status-code: 200\n')),
    { cooldownStatusCode: { kind: 'cooldown_status_code' } },
  );
  assert.deepEqual(
    validateConfigScalarFields(parseDocument('routing:\n  cooldown:\n    status-code: "529"\n')),
    { cooldownStatusCode: { kind: 'cooldown_status_code' } },
  );
  for (const badDraft of ['.', '-', 'abc', '200', '399', '600', '529.5']) {
    assert.deepEqual(
      validateConfigScalarFields(validDoc, { cooldownStatusCode: badDraft }),
      { cooldownStatusCode: { kind: 'cooldown_status_code' } },
      `expected draft error for ${JSON.stringify(badDraft)}`,
    );
  }
  assert.deepEqual(validateConfigScalarFields(omittedDoc, { cooldownStatusCode: '0' }), {});
  assert.deepEqual(validateConfigScalarFields(omittedDoc, { cooldownStatusCode: '529' }), {});

  // Visual updates patch only routing.cooldown.status-code, preserve siblings/comments, and rebase cleanly.
  const serverYaml = [
    'routing:',
    '  cooldown:',
    '    disable-cooling: false # keep comment',
    '    transient-error-cooldown-seconds: 30',
    '',
  ].join('\n');
  const serverDoc = parseDocument(serverYaml);
  const draftDoc = parseDocument(serverYaml);
  assert.equal(getFieldSemanticValue(serverDoc, field), undefined);

  updateFieldWithBaseline(draftDoc, serverDoc, field, 529);
  assert.deepEqual(computeConfigChanges(serverDoc, draftDoc), [
    { path: ['routing', 'cooldown', 'status-code'], value: 529 },
  ]);

  // Explicit 0 writes numeric 0; clearing reverts cleanly to baseline.
  updateFieldWithBaseline(draftDoc, serverDoc, field, 0);
  assert.deepEqual(computeConfigChanges(serverDoc, draftDoc), [
    { path: ['routing', 'cooldown', 'status-code'], value: 0 },
  ]);
  updateFieldWithBaseline(draftDoc, serverDoc, field, null);
  assert.equal(isConfigSemanticallyEqual(draftDoc, serverDoc, ALL_CONFIG_FIELDS), true);
  assert.equal(draftDoc.toString(), serverYaml);

  // Clearing an existing status-code emits a removal patch while preserving siblings.
  const configuredDoc = parseDocument('routing:\n  cooldown:\n    disable-cooling: false\n    status-code: 529\n');
  const clearedDoc = configuredDoc.clone();
  updateFieldWithBaseline(clearedDoc, configuredDoc, field, null);
  assert.deepEqual(computeConfigChanges(configuredDoc, clearedDoc), [
    { path: ['routing', 'cooldown', 'status-code'], remove: true },
  ]);

  // Rebasing preserves a local status-code edit alongside an external sibling change.
  const editedDoc = serverDoc.clone();
  updateFieldWithBaseline(editedDoc, serverDoc, field, 529);
  const newerServerYaml = serverYaml.replace('transient-error-cooldown-seconds: 30', 'transient-error-cooldown-seconds: 45');
  const rebasedYaml = rebaseDraft(serverDoc, editedDoc, newerServerYaml);
  assert.ok(rebasedYaml);
  const rebasedDoc = parseDocument(rebasedYaml);
  assert.equal(rebasedDoc.getIn(['routing', 'cooldown', 'transient-error-cooldown-seconds']), 45);
  assert.equal(rebasedDoc.getIn(['routing', 'cooldown', 'status-code']), 529);
  assert.ok(rebasedYaml.includes('# keep comment'));
});

test('a setting is found by its name, explanation or YAML path, in any order of words', () => {
  const t = ((key: string) => key) as Parameters<typeof searchConfigFields>[1];
  const found = (query: string) => searchConfigFields(query, t).flatMap((result) => result.matchedFieldIds);
  assert.ok(found('request-retry').includes('requestRetry'));
  assert.deepEqual(found('retry routing').sort(), found('routing retry').sort());
  assert.deepEqual(found('   '), []);
  assert.deepEqual(found('requestRetry nothing-is-called-this'), []);
});

test('the list of changes names each edited setting with what it replaces, and never a secret', () => {
  const t = ((key: string, params?: { n?: number }) => (params?.n === undefined ? key : `${key}:${params.n}`)) as Parameters<typeof describeConfigValue>[2];
  const stored = parseDocument('server:\n  port: 8317\n  trusted-proxies: [10.0.0.1]\n');
  const draft = parseDocument('server:\n  port: 9000\n  trusted-proxies: [10.0.0.1]\n');
  const changes = configFieldChanges(draft, stored, new Set(['serverId']));
  assert.deepEqual(changes.map(({ field, isSettled, before, after }) => [field.id, isSettled, before, after]), [
    ['port', true, 8317, 9000],
    // Text that is not a value yet still stops a save, so it is listed.
    ['serverId', false, undefined, undefined],
  ]);
  const secret = configField('googleUltraClientSecret')!;
  for (const value of [CONFIG_UNCHANGED_SENTINEL, 'GOCSPX-typed-just-now']) {
    assert.equal(describeConfigValue(secret, value, t), '••••••••');
    // Edited in a plain text box, but as secret here as the save dialog treats it.
    assert.equal(describeConfigValue(configField('githubToken')!, value, t), '••••••••');
  }
  assert.equal(describeConfigValue(configField('githubToken')!, '', t), 'cfg.value_unset');
  assert.equal(describeConfigValue(configField('proxyUrl')!, 'socks5://user:pass@10.0.0.2:1080', t), 'socks5://••••••••@10.0.0.2:1080');
  assert.equal(describeConfigValue(configField('proxyUrl')!, 'http://127.0.0.1:7890', t), 'http://127.0.0.1:7890');
  assert.equal(describeConfigValue(configField('trustedProxies')!, [], t), 'cfg.value_unset');
  assert.equal(describeConfigValue(configField('codexVideo')!, true, t), 'cfg.value_on');
});

test('a control is as wide as its value, so a duration never gets a box made for a URL', () => {
  assert.equal(configControlWidth(configField('routingSessionAffinityTTL')!), 'short');
  assert.equal(configControlWidth(configField('requestRetry')!), 'short');
  assert.equal(configControlWidth(configField('proxyUrl')!), 'long');
  assert.equal(configControlWidth(configField('routingStrategy')!), 'medium');
  assert.equal(configControlWidth(configField('wsAuth')!), 'fit');
});

test('a setting put back and edited again never writes through to the stored document', () => {
  const yaml = 'server:\n  host: 0.0.0.0\n  port: 8317 # keep me\n  trusted-proxies: [10.0.0.1]\n';
  const stored = parseDocument(yaml);
  const draft = parseDocument(yaml);
  const storedBefore = stored.toString();
  const port = configField('port')!;
  const proxies = configField('trustedProxies')!;
  updateFieldWithBaseline(draft, stored, configField('host')!, '127.0.0.1');
  for (const [field, first, original, second] of [[port, 9000, 8317, 9001], [proxies, ['10.0.0.2'], ['10.0.0.1'], ['10.0.0.3']]] as const) {
    updateFieldWithBaseline(draft, stored, field, first);
    updateFieldWithBaseline(draft, stored, field, original);
    updateFieldWithBaseline(draft, stored, field, second);
  }
  assert.equal(stored.toString(), storedBefore);
  assert.deepEqual(configFieldChanges(draft, stored, new Set()).map((change) => change.field.id), ['host', 'port', 'trustedProxies']);
  // The restored spelling still carries the comment the server had.
  updateFieldWithBaseline(draft, stored, port, 8317);
  assert.match(draft.toString(), /port: 8317 # keep me/);
});

test('no setting shows in the list of changes what the save dialog hides', () => {
  const t = ((key: string) => key) as Parameters<typeof describeConfigValue>[2];
  const secret = 'S3CR3T-value';
  const hidden: string[] = [];
  for (const field of ALL_CONFIG_FIELDS) {
    if (!['string', 'secret', 'textarea'].includes(field.type)) continue;
    for (const value of [secret, `http://${secret}:${secret}@10.0.0.2:1080/?token=${secret}`]) {
      const dialog = visualDiff(parseDocument('{}'), [{ path: field.yamlPath, value }]).hunks.flat().map((line) => line.text).join('\n');
      if (dialog.includes(secret)) continue;
      hidden.push(field.id);
      assert.equal(describeConfigValue(field, value, t).includes(secret), false, `${field.id} is masked in the save dialog but not in the list`);
    }
  }
  // The rule is worth something only while the dialog does hide the settings that hold secrets.
  for (const id of ['githubToken', 'googleUltraClientSecret', 'rmSecretKey', 'proxyUrl']) assert.ok(hidden.includes(id), id);
});
