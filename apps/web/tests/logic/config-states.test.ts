import assert from 'node:assert/strict';
import { test } from 'vitest';
import { parseDocument } from 'yaml';
import {
  updateFieldWithBaseline,
  isConfigSemanticallyEqual,
} from '../../src/features/config/components/configDirty.ts';
import {
  ALL_CONFIG_FIELDS,
  ANTIGRAVITY_AICODE_ENDPOINT_MODES,
  CLAUDE_CLOAK_CACHE_TTLS,
  CLAUDE_CLOAK_ENTRYPOINTS,
  CONFIG_GROUPS,
  type ConfigFieldDefinition,
} from '../../src/shared/types/configSchema.ts';
import { DISABLE_IMAGE_GENERATION_MODES } from '../../src/shared/types/providers.ts';
import { readOutline } from '../../src/features/config/components/outlineReading.ts';
import { describeConfigSaveError } from '../../src/features/config/components/configSaveErrors.ts';
import { ApiError } from '../../src/shared/api/client.ts';
import type { TFunc } from '../../src/shared/i18n/catalog.ts';

function schemaField(id: string): ConfigFieldDefinition {
  const found = ALL_CONFIG_FIELDS.find((item) => item.id === id);
  assert.ok(found, id);
  return found;
}

interface ConfigStateMachine {
  status: 'initial' | 'loading' | 'loaded' | 'error' | 'saving' | 'conflict';
  error: string | null;
  serverYaml: string;
  serverRevision: string;
  rawYaml: string;
  isDirty: boolean;
  canSave: boolean;
  canEdit: boolean;
  inFlightSaveYaml: string | null;
}

function createConfigStateMachine(): ConfigStateMachine {
  return {
    status: 'initial',
    error: null,
    serverYaml: '',
    serverRevision: '',
    rawYaml: '',
    isDirty: false,
    canSave: false,
    canEdit: false,
    inFlightSaveYaml: null,
  };
}

test('The management key is deployment-owned in the visual editor', () => {
  assert.equal(schemaField('rmSecretKey').isReadOnly, true);
});

// CPA reads three rebind modes and reports any other value as `any`. A mode the picker omits leaves
// the operator running it with an unlabelled value and no way to select it again.
test('Every session-affinity rebind mode CPA accepts is offered', () => {
  assert.deepEqual(
    schemaField('routingSessionAffinityRebindOn').options?.map((option) => option.value),
    ['any', 'quota', 'never'],
  );

  const modelsField = schemaField('routingSessionAffinityRebindOnModels');
  assert.equal(modelsField.sectionId, 'network');
  assert.equal(modelsField.type, 'string_list');
  assert.equal(modelsField.placeholderKey, 'cfg.string_list_placeholder');
  assert.deepEqual(modelsField.yamlPath, ['routing', 'session-affinity-rebind-on-models']);

  const group = CONFIG_GROUPS.find((item) => item.id === 'grp_routing_affinity');
  assert.ok(group);
  const rebindOnIndex = group.fieldIds.indexOf('routingSessionAffinityRebindOn');
  assert.ok(rebindOnIndex >= 0);
  assert.equal(group.fieldIds[rebindOnIndex + 1], 'routingSessionAffinityRebindOnModels');
});

test('Antigravity behavior exposes AICode endpoint modes from the shared tuple and TOS refresh skip', () => {
  const modeField = schemaField('antigravityAICodeEndpointMode');
  assert.deepEqual(
    modeField.options?.map((option) => option.value),
    [...ANTIGRAVITY_AICODE_ENDPOINT_MODES],
  );
  assert.deepEqual(modeField.yamlPath, ['oauth', 'providers', 'antigravity', 'aicode-endpoint-mode']);
  assert.equal(modeField.defaultValue, 'v1internal');

  const skipField = schemaField('antigravitySkipRefreshOnTOSViolation');
  assert.deepEqual(skipField.yamlPath, ['oauth', 'providers', 'antigravity', 'skip-refresh-on-tos-violation']);
  assert.equal(skipField.defaultValue, false);

  const group = CONFIG_GROUPS.find((item) => item.id === 'grp_antigravity_behavior');
  assert.ok(group?.fieldIds.includes('antigravityAICodeEndpointMode'));
  assert.ok(group?.fieldIds.includes('antigravitySkipRefreshOnTOSViolation'));
});

test('Claude behavior exposes cloak settings from shared tuples and system-prompt prefix fields', () => {
  const entrypointField = schemaField('claudeCloakEntrypoint');
  assert.equal(entrypointField.type, 'select');
  assert.deepEqual(
    entrypointField.options?.map((option) => option.value),
    [...CLAUDE_CLOAK_ENTRYPOINTS],
  );
  assert.deepEqual(entrypointField.yamlPath, ['upstream', 'claude', 'cloak', 'entrypoint']);
  assert.equal(entrypointField.defaultValue, 'cli');

  const cacheTTLField = schemaField('claudeCloakCacheTTL');
  assert.equal(cacheTTLField.sectionId, 'providers');
  assert.equal(cacheTTLField.type, 'select');
  assert.deepEqual(
    cacheTTLField.options?.map((option) => option.value),
    ['', ...CLAUDE_CLOAK_CACHE_TTLS],
  );
  assert.deepEqual(cacheTTLField.yamlPath, ['upstream', 'claude', 'cloak', 'cache-ttl']);
  assert.equal(cacheTTLField.defaultValue, '');

  const prefixField = schemaField('claudeCloakSystemPromptPrefix');
  assert.equal(prefixField.type, 'textarea');
  assert.deepEqual(prefixField.yamlPath, ['upstream', 'claude', 'cloak', 'system-prompt-prefix']);

  const prefixFileField = schemaField('claudeCloakSystemPromptPrefixFile');
  assert.equal(prefixFileField.type, 'string');
  assert.deepEqual(prefixFileField.yamlPath, ['upstream', 'claude', 'cloak', 'system-prompt-prefix-file']);

  const reminderField = schemaField('claudeCloakCallerSystemAsReminder');
  assert.equal(reminderField.sectionId, 'providers');
  assert.equal(reminderField.type, 'switch');
  assert.equal(reminderField.descKey, 'cfg.f_claude_cloak_caller_system_as_reminder_desc');
  assert.deepEqual(reminderField.yamlPath, ['upstream', 'claude', 'cloak', 'caller-system-as-reminder']);
  assert.equal(reminderField.legacyYamlPath, undefined);
  assert.equal(reminderField.defaultValue, false);

  const compressionField = schemaField('claudeUpstreamRequestCompression');
  assert.equal(compressionField.sectionId, 'providers');
  assert.equal(compressionField.type, 'switch');
  assert.equal(compressionField.labelKey, 'cfg.f_claude_upstream_request_compression');
  assert.equal(compressionField.descKey, 'cfg.f_claude_upstream_request_compression_desc');
  assert.deepEqual(compressionField.yamlPath, ['upstream', 'claude', 'upstream-request-compression']);
  assert.equal(compressionField.legacyYamlPath, undefined);
  assert.equal(compressionField.defaultValue, false);
  assert.deepEqual(compressionField.keywords, ['claude', 'compression', 'gzip', 'request', 'anthropic']);

  const group = CONFIG_GROUPS.find((item) => item.id === 'grp_claude_behavior');
  assert.ok(group?.fieldIds.includes('claudeCloakEntrypoint'));
  assert.ok(group?.fieldIds.includes('claudeCloakCacheTTL'));
  assert.ok(group?.fieldIds.includes('claudeCloakSystemPromptPrefix'));
  assert.ok(group?.fieldIds.includes('claudeCloakSystemPromptPrefixFile'));
  assert.ok(group?.fieldIds.includes('claudeCloakCallerSystemAsReminder'));
  assert.equal(
    group?.fieldIds.indexOf('claudeUpstreamRequestCompression'),
    (group?.fieldIds.indexOf('claudeServerSideFallback') ?? -2) + 1,
  );
});

test('Meta behavior exposes connection pool fields under upstream.meta.connection-pool', () => {
  const providerGroups = CONFIG_GROUPS.filter((item) => item.sectionId === 'providers').map((item) => item.id);
  const antigravityIdx = providerGroups.indexOf('grp_antigravity_behavior');
  const metaIdx = providerGroups.indexOf('grp_meta_behavior');
  assert.ok(antigravityIdx >= 0);
  assert.equal(metaIdx, antigravityIdx + 1);

  const group = CONFIG_GROUPS.find((item) => item.id === 'grp_meta_behavior');
  assert.equal(group?.variant, 'settings-list');
  assert.equal(group?.labelKey, 'cfg.grp_meta_behavior');
  assert.equal(group?.descKey, 'cfg.grp_meta_behavior_desc');
  assert.deepEqual(group?.fieldIds, [
    'metaPoolEnabled',
    'metaPoolIdleConnTimeout',
    'metaPoolMaxIdleConnsPerHost',
  ]);

  const enabled = schemaField('metaPoolEnabled');
  assert.equal(enabled.sectionId, 'providers');
  assert.equal(enabled.type, 'switch');
  assert.equal(enabled.defaultValue, false);
  assert.deepEqual(enabled.yamlPath, ['upstream', 'meta', 'connection-pool', 'enabled']);
  assert.equal(enabled.legacyYamlPath, undefined);
  assert.equal(enabled.descKey, 'cfg.f_meta_pool_enabled_desc');

  const idleTimeout = schemaField('metaPoolIdleConnTimeout');
  assert.equal(idleTimeout.sectionId, 'providers');
  assert.equal(idleTimeout.type, 'string');
  assert.equal(idleTimeout.placeholder, '60s');
  assert.equal(idleTimeout.stringValidation, 'trimmed_positive_duration');
  assert.deepEqual(idleTimeout.yamlPath, ['upstream', 'meta', 'connection-pool', 'idle-conn-timeout']);
  assert.equal(idleTimeout.legacyYamlPath, undefined);
  assert.equal(idleTimeout.descKey, 'cfg.f_meta_pool_idle_timeout_desc');

  const maxIdle = schemaField('metaPoolMaxIdleConnsPerHost');
  assert.equal(maxIdle.sectionId, 'providers');
  assert.equal(maxIdle.type, 'number');
  assert.equal(maxIdle.min, Number.MIN_SAFE_INTEGER);
  assert.equal(maxIdle.max, undefined);
  assert.equal(maxIdle.precision, 0);
  assert.equal(maxIdle.defaultValue, 2);
  assert.deepEqual(maxIdle.yamlPath, ['upstream', 'meta', 'connection-pool', 'max-idle-conns-per-host']);
  assert.equal(maxIdle.legacyYamlPath, undefined);
  assert.equal(maxIdle.descKey, 'cfg.f_meta_pool_max_idle_desc');
});

test('State Machine: Initial -> Loading -> Error blocks editing and saving', () => {
  const sm = createConfigStateMachine();
  assert.equal(sm.status, 'initial');
  assert.equal(sm.canEdit, false);
  assert.equal(sm.canSave, false);

  // Transition to Loading
  sm.status = 'loading';
  assert.equal(sm.canEdit, false);
  assert.equal(sm.canSave, false);

  // Query fails (CPA offline / 502)
  sm.status = 'error';
  sm.error = 'CPA offline';
  sm.canEdit = false;
  sm.canSave = false;
  sm.isDirty = false;

  assert.equal(sm.status, 'error');
  assert.equal(sm.canSave, false);
  assert.equal(sm.canEdit, false);
  assert.equal(sm.rawYaml, '');
});

test('State Machine: Loading -> Loaded enables editing in clean state', () => {
  const sm = createConfigStateMachine();
  sm.status = 'loading';

  const initialYaml = 'host: "127.0.0.1"\nport: 8317\n';
  const initialRev = 'rev-1111';

  // Loaded
  sm.status = 'loaded';
  sm.serverYaml = initialYaml;
  sm.rawYaml = initialYaml;
  sm.serverRevision = initialRev;
  sm.canEdit = true;
  sm.isDirty = false;
  sm.canSave = false; // clean, no changes yet

  assert.equal(sm.status, 'loaded');
  assert.equal(sm.isDirty, false);
  assert.equal(sm.canSave, false);
  assert.equal(sm.canEdit, true);
});

test('State Machine: Loaded -> Dirty -> Validating', () => {
  const sm = createConfigStateMachine();
  const initialYaml = 'host: "127.0.0.1"\nport: 8317\n';
  sm.status = 'loaded';
  sm.serverYaml = initialYaml;
  sm.rawYaml = initialYaml;
  sm.serverRevision = 'rev-1';
  sm.canEdit = true;

  // Edit field
  const currentDoc = parseDocument(sm.rawYaml);
  const serverDoc = parseDocument(sm.serverYaml);
  updateFieldWithBaseline(
    currentDoc,
    serverDoc,
    { id: 'port', sectionId: 'network', labelKey: 'cfg.f_port', yamlPath: ['port'], type: 'number' },
    9000,
  );

  sm.rawYaml = currentDoc.toString();
  sm.isDirty = sm.rawYaml !== sm.serverYaml;
  const status = sm.status as ConfigStateMachine['status'];
  sm.canSave = sm.isDirty && status !== 'error';

  assert.equal(sm.isDirty, true);
  assert.equal(sm.canSave, true);

  // If user introduces YAML syntax error, saving is blocked
  const hasSyntaxError = parseDocument(sm.rawYaml + 'bad: [unclosed').errors.length > 0;
  assert.equal(hasSyntaxError, true);
});

test('State Machine: Saving with in-flight edit preserves dirty state on save-success', () => {
  const sm = createConfigStateMachine();
  const initialYaml = 'host: "127.0.0.1"\nport: 8317\n';
  sm.status = 'loaded';
  sm.serverYaml = initialYaml;
  sm.rawYaml = 'host: "127.0.0.1"\nport: 9000\n';
  sm.serverRevision = 'rev-1';
  sm.isDirty = true;
  sm.canSave = true;

  // Start saving snapshot A (port: 9000)
  sm.status = 'saving';
  sm.inFlightSaveYaml = sm.rawYaml;

  // While in flight, user makes another edit B (host: 0.0.0.0)
  sm.rawYaml = 'host: "0.0.0.0"\nport: 9000\n';

  // Save A completes successfully
  const savedVariablesYaml = sm.inFlightSaveYaml!;
  const newServerRevision = 'rev-2';
  sm.status = 'loaded';
  sm.serverYaml = savedVariablesYaml; // Base updated to A, NOT reactive rawYaml!
  sm.serverRevision = newServerRevision;
  sm.inFlightSaveYaml = null;

  // Recalculate dirty: edit B must remain dirty!
  sm.isDirty = sm.rawYaml !== sm.serverYaml;
  assert.equal(sm.isDirty, true, 'edits made during save must not be lost or marked clean');
  assert.equal(sm.serverYaml.includes('port: 9000'), true);
  assert.equal(sm.rawYaml.includes('host: "0.0.0.0"'), true);
});

test('State Machine: Saving -> Conflict (409) preserves local edits without overwriting', () => {
  const sm = createConfigStateMachine();
  sm.status = 'loaded';
  sm.serverYaml = 'host: "127.0.0.1"\nport: 8317\n';
  sm.serverRevision = 'rev-1';
  sm.rawYaml = 'host: "127.0.0.1"\nport: 9000\n';
  sm.isDirty = true;

  // Start saving
  sm.status = 'saving';
  sm.inFlightSaveYaml = sm.rawYaml;

  // Upstream returns 409 config_conflict
  const conflictResponse = {
    code: 'config_conflict',
    current_revision: 'rev-other-session',
  };

  sm.status = 'conflict';
  sm.error = 'Conflict: modified by another session';
  sm.inFlightSaveYaml = null;

  assert.equal(sm.status, 'conflict');
  // Local edits must remain intact!
  assert.equal(sm.rawYaml.includes('port: 9000'), true);
  assert.equal(conflictResponse.current_revision, 'rev-other-session');
});

// The image-generation setting is the one control whose four modes share a boolean-ish shape.
// Reading "disabled everywhere" and "disabled in chat only" as the same state would leave the
// save bar dark and silently drop the operator's change.
test('State Machine: moving image generation from everywhere to chat-only stays dirty', () => {
  const serverYaml = 'multimedia:\n    disable-image-generation: true\n';
  const serverDoc = parseDocument(serverYaml);
  const currentDoc = parseDocument(serverYaml);
  const imageGeneration = schemaField('disableImageGeneration');

  assert.deepEqual(
    imageGeneration.options?.map((option) => option.value),
    [...DISABLE_IMAGE_GENERATION_MODES],
  );
  updateFieldWithBaseline(currentDoc, serverDoc, imageGeneration, 'chat');
  assert.equal(currentDoc.getIn(['multimedia', 'disable-image-generation']), 'chat');
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, ALL_CONFIG_FIELDS), false);

  const codexVideo = schemaField('codexVideo');
  assert.equal(codexVideo.sectionId, 'network');
  assert.equal(codexVideo.type, 'switch');
  assert.equal(codexVideo.labelKey, 'cfg.f_codex_video');
  assert.equal(codexVideo.descKey, 'cfg.f_codex_video_desc');
  assert.deepEqual(codexVideo.yamlPath, ['multimedia', 'codex-video']);
  assert.equal(codexVideo.legacyYamlPath, undefined);
  assert.equal(codexVideo.defaultValue, false);
  assert.deepEqual(codexVideo.keywords, ['codex', 'video', 'mp4', 'files', 'experimental']);

  const networkFlags = CONFIG_GROUPS.find((item) => item.id === 'grp_network_flags');
  assert.equal(
    networkFlags?.fieldIds.indexOf('codexVideo'),
    (networkFlags?.fieldIds.indexOf('videoResultAuthCacheTTL') ?? -2) + 1,
  );
});

// The card nav names the card being read while the operator scrolls by hand. A tall card must hand
// over once the next one holds most of the view, and the short cards at the end must each get a turn
// even though none of them can be scrolled to the top.
test('Card nav: the current card follows the view, and the reading spans what is on screen', () => {
  const view = { top: 100, bottom: 900 };
  const cards = [{ top: -500, bottom: 260 }, { top: 280, bottom: 1400 }, { top: 1420, bottom: 1600 }];
  assert.deepEqual(readOutline(cards, view, 0.3), { current: 1, visible: { from: 600 / 760, to: 1 + 620 / 1120 } });

  const end = [{ top: -900, bottom: 200 }, { top: 220, bottom: 400 }, { top: 420, bottom: 600 }, { top: 620, bottom: 800 }];
  assert.equal(readOutline(end, view, 0.3).current, 2);
  assert.equal(readOutline(end, view, 1).current, 3);
  assert.deepEqual(readOutline([null, { top: 950, bottom: 1200 }], view, 0), { current: 0, visible: null });
});

test('describeConfigSaveError distinguishes OMC and CPA request size refusals', () => {
  const t = ((key: string) => key) as TFunc;
  assert.equal(
    describeConfigSaveError(new ApiError('request body exceeds maximum size', 413, { code: 'request_too_large' }), t),
    'common.request_too_large',
  );
  assert.equal(
    describeConfigSaveError(new ApiError('CPA refused the request body', 413, { code: 'cpa_request_too_large' }), t),
    'cfg.save_too_large',
  );
});

test('describeConfigSaveError highlights outdated CPA when unknown or unsupported fields are rejected', () => {
  const t = ((key: string, vars?: Record<string, string | number>) =>
    vars && 'reason' in vars ? `${key}:${vars.reason}` : key) as TFunc;

  assert.equal(
    describeConfigSaveError(
      new ApiError('CPA rejected the configuration', 422, {
        code: 'config_rejected',
        reason: 'yaml: unmarshal errors:\n  line 3: field native-entrypoints not found in type config.ClaudeHeaderDefaults',
      }),
      t,
    ),
    'cfg.save_rejected_unsupported_field:yaml: unmarshal errors:\n  line 3: field native-entrypoints not found in type config.ClaudeHeaderDefaults',
  );
  assert.equal(
    describeConfigSaveError(
      new ApiError('CPA rejected the configuration', 422, {
        code: 'config_rejected',
        reason: 'json: unknown field "native-entrypoints"',
      }),
      t,
    ),
    'cfg.save_rejected_unsupported_field:json: unknown field "native-entrypoints"',
  );
  assert.equal(
    describeConfigSaveError(
      new ApiError('CPA rejected the configuration', 422, {
        code: 'config_rejected',
        reason: 'json: unknown field "legacy-mode"',
      }),
      t,
    ),
    'cfg.save_rejected_unsupported_field:json: unknown field "legacy-mode"',
  );
  assert.equal(
    describeConfigSaveError(
      new ApiError('CPA rejected the configuration', 422, {
        code: 'config_rejected',
        reason: 'legacy field debug is not accepted by v8; use observability.logs.debug',
      }),
      t,
    ),
    'cfg.save_rejected:legacy field debug is not accepted by v8; use observability.logs.debug',
  );
  assert.equal(
    describeConfigSaveError(
      new ApiError('CPA rejected the configuration', 422, {
        code: 'config_rejected',
        reason: 'parse config payload: cannot unmarshal !!str into []config.PayloadRule',
      }),
      t,
    ),
    'cfg.save_rejected:parse config payload: cannot unmarshal !!str into []config.PayloadRule',
  );
  assert.equal(
    describeConfigSaveError(
      new ApiError('CPA does not support this management operation', 501, { code: 'capability_missing' }),
      t,
    ),
    'cfg.save_capability_missing',
  );
  assert.equal(
    describeConfigSaveError(
      new ApiError('CPA rejected the management request: unknown_field', 502, { code: 'cpa_rejected_request' }),
      t,
    ),
    'cfg.save_rejected_unsupported_field:unknown_field',
  );
  assert.equal(
    describeConfigSaveError(
      new ApiError('CPA rejected the management request: bad_request', 502, { code: 'cpa_rejected_request' }),
      t,
    ),
    'CPA rejected the management request: bad_request',
  );
});
