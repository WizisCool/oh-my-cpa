import assert from 'node:assert/strict';
import { test } from 'vitest';
import { parseDocument } from 'yaml';
import {
  updateFieldWithBaseline,
  isConfigSemanticallyEqual,
  areValuesSemanticallyEqual,
  getFieldSemanticValue,
} from '../../src/features/config/components/configDirty.ts';
import { ALL_CONFIG_FIELDS, type ConfigFieldDefinition } from '../../src/shared/types/configSchema.ts';

function schemaField(id: string): ConfigFieldDefinition {
  const found = ALL_CONFIG_FIELDS.find((item) => item.id === id);
  assert.ok(found, id);
  return found;
}

const testFields: ConfigFieldDefinition[] = [
  { id: 'host', sectionId: 'network', labelKey: 'cfg.f_host', yamlPath: ['host'], type: 'string', defaultValue: '' },
  { id: 'port', sectionId: 'network', labelKey: 'cfg.f_port', yamlPath: ['port'], type: 'number', defaultValue: 8317 },
  { id: 'debug', sectionId: 'logging', labelKey: 'cfg.debug', yamlPath: ['debug'], type: 'switch', defaultValue: false },
  { id: 'tlsEnable', sectionId: 'network', labelKey: 'cfg.f_tls_enable', yamlPath: ['tls', 'enable'], type: 'switch', defaultValue: false },
  { id: 'tlsCert', sectionId: 'network', labelKey: 'cfg.f_tls_cert', yamlPath: ['tls', 'cert'], type: 'string', defaultValue: '' },
];

// A mixed setting's word states are not booleans. `Boolean('chat')` is true, so comparing
// truthiness alone would read "disabled everywhere" and "disabled in chat only" as the same
// state and never save the switch between them.
test('A mixed setting distinguishes its word states from its boolean ones', () => {
  assert.equal(areValuesSemanticallyEqual(true, 'chat'), false, 'a disabled-everywhere switch is not the chat-only mode');
  assert.equal(areValuesSemanticallyEqual(false, 'passthrough'), false);
  assert.equal(areValuesSemanticallyEqual('chat', 'chat'), true);
  assert.equal(areValuesSemanticallyEqual(false, undefined), true, 'an absent switch is off');
  assert.equal(areValuesSemanticallyEqual('true', true), true);
});

test('The image-generation picker reads all four modes as the states CPA stores', () => {
  const imageGeneration = schemaField('disableImageGeneration');
  for (const [optionKey, stored] of [['false', false], ['true', true], ['chat', 'chat'], ['passthrough', 'passthrough']] as const) {
    const doc = parseDocument(`multimedia:\n    disable-image-generation: ${JSON.stringify(stored)}\n`);
    const value = getFieldSemanticValue(doc, imageGeneration);
    assert.equal(value, stored, optionKey);
    const option = imageGeneration.options?.find((item) => item.value === optionKey);
    assert.equal(option?.yamlValue ?? option?.value, stored, `${optionKey} writes ${String(stored)}`);
  }
});

// The editor owns several lists (trusted proxies, sensitive words). Clearing one has to leave
// the document byte-identical to the server's, not merely semantically equal.
test('An emptied list is the same fact as an absent one', () => {
  assert.equal(areValuesSemanticallyEqual([], undefined), true);
  assert.equal(areValuesSemanticallyEqual([], []), true);
  assert.equal(areValuesSemanticallyEqual(['a'], []), false);
});

test('An emptied string-map equals absence, while an empty-string replacement entry remains distinct', () => {
  assert.equal(areValuesSemanticallyEqual({}, undefined), true);
  assert.equal(areValuesSemanticallyEqual({}, {}), true);
  assert.equal(areValuesSemanticallyEqual({ phrase: '' }, {}), false);
  assert.equal(areValuesSemanticallyEqual({ phrase: '' }, undefined), false);
  assert.equal(areValuesSemanticallyEqual({ phrase: '' }, { phrase: '' }), true);
  assert.equal(areValuesSemanticallyEqual({ phrase: '' }, { phrase: 'other' }), false);
  assert.equal(areValuesSemanticallyEqual({ a: '1', b: '2' }, { b: '2', a: '1' }), true);

  const originalYaml = 'server:\n    port: 8317\n';
  const serverDoc = parseDocument(originalYaml);
  const currentDoc = parseDocument(originalYaml);
  const agReplace = schemaField('antigravitySensitiveWordsReplace');

  updateFieldWithBaseline(currentDoc, serverDoc, agReplace, { 'Claude Code': '' });
  assert.equal(currentDoc.hasIn(['oauth', 'providers', 'antigravity', 'sensitive-words-replace']), true);
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, ALL_CONFIG_FIELDS), false);

  updateFieldWithBaseline(currentDoc, serverDoc, agReplace, {});
  assert.equal(currentDoc.has('oauth'), false);
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, ALL_CONFIG_FIELDS), true);
});

test('Pattern rules preserve order sensitivity, explicit empty replacements, and clean deletion on clear', () => {
  const ruleA = { pattern: 'foo', replacement: '' };
  const ruleB = { pattern: 'bar', replacement: 'baz' };
  assert.equal(areValuesSemanticallyEqual([ruleA, ruleB], [ruleB, ruleA]), false);
  assert.equal(areValuesSemanticallyEqual([ruleA], undefined), false);
  assert.equal(areValuesSemanticallyEqual([ruleA], []), false);
  assert.equal(areValuesSemanticallyEqual([ruleA, ruleB], [ruleA, ruleB]), true);

  const originalYaml = 'server:\n    port: 8317\n';
  const serverDoc = parseDocument(originalYaml);
  const currentDoc = parseDocument(originalYaml);
  const agPatterns = schemaField('antigravitySensitivePatternsReplace');

  updateFieldWithBaseline(currentDoc, serverDoc, agPatterns, [ruleA, ruleB]);
  assert.equal(currentDoc.hasIn(['oauth', 'providers', 'antigravity', 'sensitive-patterns-replace']), true);
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, ALL_CONFIG_FIELDS), false);

  updateFieldWithBaseline(currentDoc, serverDoc, agPatterns, []);
  assert.equal(currentDoc.has('oauth'), false);
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, ALL_CONFIG_FIELDS), true);
});

test('Clearing a list the server did not have returns the editor to the server bytes', () => {
  const originalYaml = 'server:\n    port: 8317\n';
  const serverDoc = parseDocument(originalYaml);
  const currentDoc = parseDocument(originalYaml);
  const trustedProxies = schemaField('trustedProxies');

  updateFieldWithBaseline(currentDoc, serverDoc, trustedProxies, ['127.0.0.1']);
  assert.equal(currentDoc.hasIn(['server', 'trusted-proxies']), true);
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, ALL_CONFIG_FIELDS), false);

  updateFieldWithBaseline(currentDoc, serverDoc, trustedProxies, []);
  assert.equal(currentDoc.hasIn(['server', 'trusted-proxies']), false);
  // The editor drops the whole draft and reloads the server document once nothing differs, so
  // semantic equality here is what makes the cleared list byte-identical for the operator.
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, ALL_CONFIG_FIELDS), true);
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, ALL_CONFIG_FIELDS) ? originalYaml : currentDoc.toString(), originalYaml);
});

test('Omitted switch toggle ON then OFF restores exact clean YAML', () => {
  const originalYaml = `host: "127.0.0.1"\nport: 8317\n`;
  const serverDoc = parseDocument(originalYaml);
  const currentDoc = parseDocument(originalYaml);

  // Turn debug ON
  updateFieldWithBaseline(currentDoc, serverDoc, testFields[2], true);
  assert.equal(currentDoc.get('debug'), true);
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, testFields), false);

  // Turn debug OFF
  updateFieldWithBaseline(currentDoc, serverDoc, testFields[2], false);
  assert.equal(currentDoc.has('debug'), false);
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, testFields), true);
  assert.equal(currentDoc.toString().trim(), originalYaml.trim());
});

test('Omitted nested field toggle ON then OFF cleans up empty parent and restores clean YAML', () => {
  const originalYaml = `host: "127.0.0.1"\nport: 8317\n`;
  const serverDoc = parseDocument(originalYaml);
  const currentDoc = parseDocument(originalYaml);

  // Turn tls.enable ON
  updateFieldWithBaseline(currentDoc, serverDoc, testFields[3], true);
  assert.equal(currentDoc.hasIn(['tls', 'enable']), true);
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, testFields), false);

  // Turn tls.enable OFF
  updateFieldWithBaseline(currentDoc, serverDoc, testFields[3], false);
  assert.equal(currentDoc.has('tls'), false);
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, testFields), true);
  assert.equal(currentDoc.toString().trim(), originalYaml.trim());
});

test('Number change 8317 -> 9000 -> 8317 restores clean YAML', () => {
  const originalYaml = `host: "127.0.0.1"\nport: 8317\n`;
  const serverDoc = parseDocument(originalYaml);
  const currentDoc = parseDocument(originalYaml);

  // Change port to 9000
  updateFieldWithBaseline(currentDoc, serverDoc, testFields[1], 9000);
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, testFields), false);

  // Revert port to 8317
  updateFieldWithBaseline(currentDoc, serverDoc, testFields[1], 8317);
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, testFields), true);
  assert.equal(currentDoc.toString().trim(), originalYaml.trim());
});

test('Modifying field A and field B, then reverting field A preserves field B', () => {
  const originalYaml = `host: "127.0.0.1"\nport: 8317\n`;
  const serverDoc = parseDocument(originalYaml);
  const currentDoc = parseDocument(originalYaml);

  updateFieldWithBaseline(currentDoc, serverDoc, testFields[0], '0.0.0.0');
  updateFieldWithBaseline(currentDoc, serverDoc, testFields[1], 9000);

  // Revert host to 127.0.0.1
  updateFieldWithBaseline(currentDoc, serverDoc, testFields[0], '127.0.0.1');
  assert.equal(currentDoc.get('port'), 9000);
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, testFields), false);
});

const apiKeysField: ConfigFieldDefinition = {
  id: 'apiKeys',
  sectionId: 'connectivity',
  labelKey: 'cfg.f_api_keys',
  yamlPath: ['api-keys'],
  type: 'api_keys',
  defaultValue: [],
};

// A YAML sequence reaches the AST as a node whose items only appear through
// toJSON(). Reading the node directly yields an object, so a populated list is
// indistinguishable from an empty one and a populated config renders as "0 keys".
test('A populated sequence reads back as its items, not as an opaque node', () => {
  const doc = parseDocument(`api-keys:\n  - sk-one\n  - sk-two\n`);
  const value = getFieldSemanticValue(doc, apiKeysField);
  assert.equal(Array.isArray(value), true, `expected an array, got ${typeof value}`);
  assert.deepEqual(value, ['sk-one', 'sk-two']);
});

test('An absent sequence field falls back to the schema default', () => {
  const doc = parseDocument(`host: "127.0.0.1"\n`);
  assert.deepEqual(getFieldSemanticValue(doc, apiKeysField), []);
});

test('Editing the key list round-trips through the document unchanged', () => {
  const originalYaml = `host: "127.0.0.1"\napi-keys:\n  - sk-existing\n`;
  const serverDoc = parseDocument(originalYaml);
  const currentDoc = parseDocument(originalYaml);

  updateFieldWithBaseline(currentDoc, serverDoc, apiKeysField, ['sk-existing', 'sk-added']);
  assert.deepEqual(getFieldSemanticValue(currentDoc, apiKeysField), ['sk-existing', 'sk-added']);

  // Reverting to the server's list must restore the document byte for byte.
  updateFieldWithBaseline(currentDoc, serverDoc, apiKeysField, ['sk-existing']);
  assert.equal(currentDoc.toString().trim(), originalYaml.trim());
});

for (const [fieldId, exampleValue] of [['requestRetry', 3], ['maxRetryInterval', 30]] as const) {
  test(`${fieldId} reads an omitted CPA setting as zero and persists an explicit example value`, () => {
    const field = schemaField(fieldId);
    const originalYaml = '# Keep unrelated settings intact.\nserver:\n  port: 8317\n';
    const serverDoc = parseDocument(originalYaml);
    const currentDoc = parseDocument(originalYaml);

    assert.equal(getFieldSemanticValue(serverDoc, field), 0);
    updateFieldWithBaseline(currentDoc, serverDoc, field, exampleValue);
    assert.equal(getFieldSemanticValue(currentDoc, field), exampleValue);
    assert.equal(currentDoc.hasIn(field.yamlPath), true);
    assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, [field]), false);

    updateFieldWithBaseline(currentDoc, serverDoc, field, 0);
    assert.equal(currentDoc.hasIn(field.yamlPath), false);
    assert.equal(currentDoc.toString(), serverDoc.toString());
  });

  test(`${fieldId} keeps an explicit zero and restores an existing value with its comment`, () => {
    const field = schemaField(fieldId);
    const originalYaml = `routing:\n  retry:\n    ${field.yamlPath.at(-1)}: ${exampleValue} # Explicit policy.\n`;
    const serverDoc = parseDocument(originalYaml);
    const currentDoc = parseDocument(originalYaml);

    assert.equal(getFieldSemanticValue(serverDoc, field), exampleValue);
    updateFieldWithBaseline(currentDoc, serverDoc, field, 0);
    assert.equal(getFieldSemanticValue(currentDoc, field), 0);
    assert.equal(currentDoc.hasIn(field.yamlPath), true);
    assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, [field]), false);

    updateFieldWithBaseline(currentDoc, serverDoc, field, exampleValue);
    assert.equal(currentDoc.toString(), serverDoc.toString());
  });
}

test('Antigravity AICode endpoint mode normalizes padded/mixed-case server values and round-trips cleanly', () => {
  const field = schemaField('antigravityAICodeEndpointMode');
  const paddedYaml = 'oauth:\n  providers:\n    antigravity:\n      aicode-endpoint-mode: " V1ALPHA "\n';
  const serverDoc = parseDocument(paddedYaml);
  const currentDoc = parseDocument(paddedYaml);

  assert.equal(getFieldSemanticValue(serverDoc, field), 'v1alpha');
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, [field]), true);

  updateFieldWithBaseline(currentDoc, serverDoc, field, 'auto');
  assert.equal(getFieldSemanticValue(currentDoc, field), 'auto');
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, [field]), false);

  // Reverting to the normalized baseline value restores the original server node cleanly.
  updateFieldWithBaseline(currentDoc, serverDoc, field, 'v1alpha');
  assert.equal(currentDoc.toString(), serverDoc.toString());
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, [field]), true);

  // An omitted setting defaults to v1internal and cleans up empty ancestors on revert.
  const emptyYaml = 'server:\n  port: 8317\n';
  const emptyServer = parseDocument(emptyYaml);
  const emptyDraft = parseDocument(emptyYaml);
  assert.equal(getFieldSemanticValue(emptyServer, field), 'v1internal');
  updateFieldWithBaseline(emptyDraft, emptyServer, field, 'v1alpha');
  assert.equal(emptyDraft.getIn(field.yamlPath), 'v1alpha');
  updateFieldWithBaseline(emptyDraft, emptyServer, field, 'v1internal');
  assert.equal(emptyDraft.has('oauth'), false);
  assert.equal(emptyDraft.toString(), emptyServer.toString());
});

test('Antigravity skip-refresh-on-tos-violation toggles and restores clean baseline', () => {
  const field = schemaField('antigravitySkipRefreshOnTOSViolation');
  const originalYaml = 'server:\n  port: 8317\n';
  const serverDoc = parseDocument(originalYaml);
  const currentDoc = parseDocument(originalYaml);

  assert.equal(getFieldSemanticValue(serverDoc, field), false);
  updateFieldWithBaseline(currentDoc, serverDoc, field, true);
  assert.equal(currentDoc.getIn(field.yamlPath), true);
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, [field]), false);

  updateFieldWithBaseline(currentDoc, serverDoc, field, false);
  assert.equal(currentDoc.has('oauth'), false);
  assert.equal(currentDoc.toString(), serverDoc.toString());
});

test('Session-affinity never-rebind models prunes absent routing parent and treats explicit empty list cleanly', () => {
  const field = schemaField('routingSessionAffinityRebindOnModels');
  const absentYaml = 'server:\n  port: 8317\n';
  const absentServer = parseDocument(absentYaml);
  const absentDraft = parseDocument(absentYaml);

  updateFieldWithBaseline(absentDraft, absentServer, field, ['claude-fable-5-2', 'gpt-5.4']);
  assert.deepEqual(getFieldSemanticValue(absentDraft, field), ['claude-fable-5-2', 'gpt-5.4']);
  assert.equal(isConfigSemanticallyEqual(absentDraft, absentServer, ALL_CONFIG_FIELDS), false);

  updateFieldWithBaseline(absentDraft, absentServer, field, []);
  assert.equal(absentDraft.has('routing'), false);
  assert.equal(absentDraft.toString(), absentYaml);
  assert.equal(isConfigSemanticallyEqual(absentDraft, absentServer, ALL_CONFIG_FIELDS), true);

  const explicitEmptyYaml = 'routing:\n  session-affinity-rebind-on-models: []\n';
  const emptyServer = parseDocument(explicitEmptyYaml);
  const emptyDraft = parseDocument(explicitEmptyYaml);
  assert.deepEqual(getFieldSemanticValue(emptyServer, field), []);
  assert.equal(isConfigSemanticallyEqual(emptyDraft, emptyServer, ALL_CONFIG_FIELDS), true);

  updateFieldWithBaseline(emptyDraft, emptyServer, field, []);
  assert.equal(emptyDraft.toString(), explicitEmptyYaml);
  assert.equal(isConfigSemanticallyEqual(emptyDraft, emptyServer, ALL_CONFIG_FIELDS), true);
});

test('Claude cloak entrypoint normalizes padded/mixed-case/blank server values and round-trips cleanly', () => {
  const field = schemaField('claudeCloakEntrypoint');
  const paddedYaml = 'upstream:\n  claude:\n    cloak:\n      entrypoint: " SDK-CLI "\n';
  const serverDoc = parseDocument(paddedYaml);
  const currentDoc = parseDocument(paddedYaml);

  assert.equal(getFieldSemanticValue(serverDoc, field), 'sdk-cli');
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, [field]), true);

  updateFieldWithBaseline(currentDoc, serverDoc, field, 'cli');
  assert.equal(getFieldSemanticValue(currentDoc, field), 'cli');
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, [field]), false);

  // Reverting to the normalized baseline value restores the original server node cleanly.
  updateFieldWithBaseline(currentDoc, serverDoc, field, 'sdk-cli');
  assert.equal(currentDoc.toString(), serverDoc.toString());
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, [field]), true);

  // A blank string falls back to cli without marking the draft dirty.
  const blankYaml = 'upstream:\n  claude:\n    cloak:\n      entrypoint: "   "\n';
  const blankDoc = parseDocument(blankYaml);
  assert.equal(getFieldSemanticValue(blankDoc, field), 'cli');
  assert.equal(isConfigSemanticallyEqual(blankDoc.clone(), blankDoc, [field]), true);

  // An omitted setting defaults to cli and prunes empty ancestors on revert.
  const emptyYaml = 'server:\n  port: 8317\n';
  const emptyServer = parseDocument(emptyYaml);
  const emptyDraft = parseDocument(emptyYaml);
  assert.equal(getFieldSemanticValue(emptyServer, field), 'cli');
  updateFieldWithBaseline(emptyDraft, emptyServer, field, 'sdk-cli');
  assert.equal(emptyDraft.getIn(field.yamlPath), 'sdk-cli');
  updateFieldWithBaseline(emptyDraft, emptyServer, field, 'cli');
  assert.equal(emptyDraft.has('upstream'), false);
  assert.equal(emptyDraft.toString(), emptyServer.toString());
});

test('Claude cloak system-prompt prefix and prefix file round-trip and prune empty ancestors cleanly', () => {
  const prefixField = schemaField('claudeCloakSystemPromptPrefix');
  const fileField = schemaField('claudeCloakSystemPromptPrefixFile');
  const originalYaml = 'server:\n  port: 8317\n';
  const serverDoc = parseDocument(originalYaml);
  const currentDoc = parseDocument(originalYaml);

  const multilinePrefix = 'Line 1: internal policy\nLine 2: keep answers concise';
  assert.equal(getFieldSemanticValue(serverDoc, prefixField), undefined);
  updateFieldWithBaseline(currentDoc, serverDoc, prefixField, multilinePrefix);
  assert.equal(getFieldSemanticValue(currentDoc, prefixField), multilinePrefix);
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, [prefixField]), false);

  const jsonBlocks = '[{"type":"text","text":"Workspace instruction"}]';
  updateFieldWithBaseline(currentDoc, serverDoc, prefixField, jsonBlocks);
  assert.equal(getFieldSemanticValue(currentDoc, prefixField), jsonBlocks);

  updateFieldWithBaseline(currentDoc, serverDoc, prefixField, '');
  assert.equal(currentDoc.has('upstream'), false);
  assert.equal(currentDoc.toString(), serverDoc.toString());

  updateFieldWithBaseline(currentDoc, serverDoc, fileField, '/etc/cliproxyapi/claude-prefix.txt');
  assert.equal(getFieldSemanticValue(currentDoc, fileField), '/etc/cliproxyapi/claude-prefix.txt');
  assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, [fileField]), false);

  updateFieldWithBaseline(currentDoc, serverDoc, fileField, '');
  assert.equal(currentDoc.has('upstream'), false);
  assert.equal(currentDoc.toString(), serverDoc.toString());
});

test('Claude cloak cache TTL normalizes padded/mixed-case/blank server values, clears, and prunes cleanly', () => {
  const field = schemaField('claudeCloakCacheTTL');
  for (const [raw, expected] of [['" 5M "', '5m'], ['" 1H "', '1h']] as const) {
    const paddedYaml = `upstream:\n  claude:\n    cloak:\n      cache-ttl: ${raw}\n`;
    const serverDoc = parseDocument(paddedYaml);
    const currentDoc = parseDocument(paddedYaml);

    assert.equal(getFieldSemanticValue(serverDoc, field), expected);
    assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, [field]), true);

    const nextValue = expected === '5m' ? '1h' : '5m';
    updateFieldWithBaseline(currentDoc, serverDoc, field, nextValue);
    assert.equal(getFieldSemanticValue(currentDoc, field), nextValue);
    assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, [field]), false);

    // Reverting to the normalized baseline value restores the original server node cleanly.
    updateFieldWithBaseline(currentDoc, serverDoc, field, expected);
    assert.equal(currentDoc.toString(), serverDoc.toString());
    assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, [field]), true);

    // Resetting a configured TTL to default ('') removes the key and marks dirty.
    updateFieldWithBaseline(currentDoc, serverDoc, field, '');
    assert.equal(currentDoc.hasIn(field.yamlPath), false);
    assert.equal(getFieldSemanticValue(currentDoc, field), '');
    assert.equal(isConfigSemanticallyEqual(currentDoc, serverDoc, [field]), false);
  }

  // Blank or empty strings normalize to '' without marking the draft dirty.
  for (const blank of ['""', '"   "']) {
    const blankYaml = `upstream:\n  claude:\n    cloak:\n      cache-ttl: ${blank}\n`;
    const blankDoc = parseDocument(blankYaml);
    assert.equal(getFieldSemanticValue(blankDoc, field), '');
    assert.equal(isConfigSemanticallyEqual(blankDoc.clone(), blankDoc, [field]), true);
  }

  // An omitted setting defaults to '' and prunes empty ancestors when reset.
  const emptyYaml = 'server:\n  port: 8317\n';
  const emptyServer = parseDocument(emptyYaml);
  const emptyDraft = parseDocument(emptyYaml);
  assert.equal(getFieldSemanticValue(emptyServer, field), '');
  updateFieldWithBaseline(emptyDraft, emptyServer, field, '5m');
  assert.equal(emptyDraft.getIn(field.yamlPath), '5m');
  assert.equal(isConfigSemanticallyEqual(emptyDraft, emptyServer, [field]), false);

  updateFieldWithBaseline(emptyDraft, emptyServer, field, '');
  assert.equal(emptyDraft.has('upstream'), false);
  assert.equal(emptyDraft.toString(), emptyServer.toString());
  assert.equal(isConfigSemanticallyEqual(emptyDraft, emptyServer, [field]), true);
});

test('Claude cloak caller-system-as-reminder switch preserves plain-bool semantics across absent, false, and true states', () => {
  const field = schemaField('claudeCloakCallerSystemAsReminder');

  // Absent setting defaults to false, stays omitted when set false, and prunes empty ancestors on revert.
  const emptyYaml = 'server:\n  port: 8317\n';
  const emptyServer = parseDocument(emptyYaml);
  const emptyDraft = parseDocument(emptyYaml);
  assert.equal(getFieldSemanticValue(emptyServer, field), false);
  updateFieldWithBaseline(emptyDraft, emptyServer, field, false);
  assert.equal(emptyDraft.has('upstream'), false);
  assert.equal(emptyDraft.toString(), emptyYaml);

  updateFieldWithBaseline(emptyDraft, emptyServer, field, true);
  assert.equal(emptyDraft.getIn(field.yamlPath), true);
  assert.equal(isConfigSemanticallyEqual(emptyDraft, emptyServer, [field]), false);

  updateFieldWithBaseline(emptyDraft, emptyServer, field, false);
  assert.equal(emptyDraft.has('upstream'), false);
  assert.equal(emptyDraft.toString(), emptyYaml);
  assert.equal(isConfigSemanticallyEqual(emptyDraft, emptyServer, [field]), true);

  // Explicit false on server reads clean and restores the original node on revert.
  const falseYaml = 'upstream:\n  claude:\n    cloak:\n      caller-system-as-reminder: false\n';
  const falseServer = parseDocument(falseYaml);
  const falseDraft = parseDocument(falseYaml);
  assert.equal(getFieldSemanticValue(falseServer, field), false);
  assert.equal(isConfigSemanticallyEqual(falseDraft, falseServer, [field]), true);
  updateFieldWithBaseline(falseDraft, falseServer, field, true);
  assert.equal(falseDraft.getIn(field.yamlPath), true);
  updateFieldWithBaseline(falseDraft, falseServer, field, false);
  assert.equal(falseDraft.toString(), falseYaml);

  // Explicit true toggled off writes explicit false (plain bool) rather than deleting the key.
  const trueYaml = 'upstream:\n  claude:\n    cloak:\n      caller-system-as-reminder: true\n';
  const trueServer = parseDocument(trueYaml);
  const trueDraft = parseDocument(trueYaml);
  assert.equal(getFieldSemanticValue(trueServer, field), true);
  updateFieldWithBaseline(trueDraft, trueServer, field, false);
  assert.equal(trueDraft.hasIn(field.yamlPath), true);
  assert.equal(trueDraft.getIn(field.yamlPath), false);
  assert.equal(isConfigSemanticallyEqual(trueDraft, trueServer, [field]), false);
});

test('Claude upstream request compression switch preserves plain-bool semantics across absent, false, and true states', () => {
  const field = schemaField('claudeUpstreamRequestCompression');

  // Absent setting defaults to false, stays omitted when set false, and prunes empty ancestors on revert.
  const emptyYaml = 'server:\n  port: 8317\n';
  const emptyServer = parseDocument(emptyYaml);
  const emptyDraft = parseDocument(emptyYaml);
  assert.equal(getFieldSemanticValue(emptyServer, field), false);
  updateFieldWithBaseline(emptyDraft, emptyServer, field, false);
  assert.equal(emptyDraft.has('upstream'), false);
  assert.equal(emptyDraft.toString(), emptyYaml);

  updateFieldWithBaseline(emptyDraft, emptyServer, field, true);
  assert.equal(emptyDraft.getIn(field.yamlPath), true);
  assert.equal(isConfigSemanticallyEqual(emptyDraft, emptyServer, [field]), false);

  updateFieldWithBaseline(emptyDraft, emptyServer, field, false);
  assert.equal(emptyDraft.has('upstream'), false);
  assert.equal(emptyDraft.toString(), emptyYaml);
  assert.equal(isConfigSemanticallyEqual(emptyDraft, emptyServer, [field]), true);

  // Explicit false on server reads clean and restores the original node on revert.
  const falseYaml = 'upstream:\n  claude:\n    upstream-request-compression: false # default\n';
  const falseServer = parseDocument(falseYaml);
  const falseDraft = parseDocument(falseYaml);
  assert.equal(getFieldSemanticValue(falseServer, field), false);
  assert.equal(isConfigSemanticallyEqual(falseDraft, falseServer, [field]), true);
  updateFieldWithBaseline(falseDraft, falseServer, field, true);
  assert.equal(falseDraft.getIn(field.yamlPath), true);
  updateFieldWithBaseline(falseDraft, falseServer, field, false);
  assert.equal(falseDraft.toString(), falseYaml);

  // Explicit true toggled off writes explicit false rather than deleting the key.
  const trueYaml = 'upstream:\n  claude:\n    upstream-request-compression: true\n';
  const trueServer = parseDocument(trueYaml);
  const trueDraft = parseDocument(trueYaml);
  assert.equal(getFieldSemanticValue(trueServer, field), true);
  updateFieldWithBaseline(trueDraft, trueServer, field, false);
  assert.equal(trueDraft.hasIn(field.yamlPath), true);
  assert.equal(trueDraft.getIn(field.yamlPath), false);
  assert.equal(isConfigSemanticallyEqual(trueDraft, trueServer, [field]), false);
});

test('Codex video reads switch preserves plain-bool semantics across absent, false, and true states', () => {
  const field = schemaField('codexVideo');

  // Absent setting defaults to false, stays omitted when set false, and prunes empty multimedia on revert.
  const emptyYaml = 'server:\n  port: 8317\n';
  const emptyServer = parseDocument(emptyYaml);
  const emptyDraft = parseDocument(emptyYaml);
  assert.equal(getFieldSemanticValue(emptyServer, field), false);
  updateFieldWithBaseline(emptyDraft, emptyServer, field, false);
  assert.equal(emptyDraft.has('multimedia'), false);
  assert.equal(emptyDraft.toString(), emptyYaml);

  updateFieldWithBaseline(emptyDraft, emptyServer, field, true);
  assert.equal(emptyDraft.getIn(field.yamlPath), true);
  assert.equal(isConfigSemanticallyEqual(emptyDraft, emptyServer, [field]), false);

  updateFieldWithBaseline(emptyDraft, emptyServer, field, false);
  assert.equal(emptyDraft.has('multimedia'), false);
  assert.equal(emptyDraft.toString(), emptyYaml);
  assert.equal(isConfigSemanticallyEqual(emptyDraft, emptyServer, [field]), true);

  // Explicit false on server reads clean and restores the original node on revert.
  const falseYaml = 'multimedia:\n  codex-video: false # opt-in default\n';
  const falseServer = parseDocument(falseYaml);
  const falseDraft = parseDocument(falseYaml);
  assert.equal(getFieldSemanticValue(falseServer, field), false);
  assert.equal(isConfigSemanticallyEqual(falseDraft, falseServer, [field]), true);
  updateFieldWithBaseline(falseDraft, falseServer, field, true);
  assert.equal(falseDraft.getIn(field.yamlPath), true);
  updateFieldWithBaseline(falseDraft, falseServer, field, false);
  assert.equal(falseDraft.toString(), falseYaml);

  // Explicit true toggled off writes explicit false rather than deleting the key.
  const trueYaml = 'multimedia:\n  codex-video: true\n';
  const trueServer = parseDocument(trueYaml);
  const trueDraft = parseDocument(trueYaml);
  assert.equal(getFieldSemanticValue(trueServer, field), true);
  updateFieldWithBaseline(trueDraft, trueServer, field, false);
  assert.equal(trueDraft.hasIn(field.yamlPath), true);
  assert.equal(trueDraft.getIn(field.yamlPath), false);
  assert.equal(isConfigSemanticallyEqual(trueDraft, trueServer, [field]), false);
});

test('Meta connection pool keeps absent-when-unset semantics and prunes empty ancestors', () => {
  const enabled = schemaField('metaPoolEnabled');
  const idleTimeout = schemaField('metaPoolIdleConnTimeout');
  const maxIdle = schemaField('metaPoolMaxIdleConnsPerHost');
  const metaFields = [enabled, idleTimeout, maxIdle];

  const baseYaml = 'server:\n  port: 8317\n';
  const serverDoc = parseDocument(baseYaml);
  const draftDoc = parseDocument(baseYaml);

  assert.equal(getFieldSemanticValue(serverDoc, enabled), false);
  assert.equal(getFieldSemanticValue(serverDoc, idleTimeout), undefined);
  assert.equal(getFieldSemanticValue(serverDoc, maxIdle), 2);
  assert.equal(isConfigSemanticallyEqual(draftDoc, serverDoc, metaFields), true);

  // Toggling to schema defaults stays clean and does not synthesize keys when absent on server.
  updateFieldWithBaseline(draftDoc, serverDoc, enabled, false);
  updateFieldWithBaseline(draftDoc, serverDoc, idleTimeout, '');
  updateFieldWithBaseline(draftDoc, serverDoc, maxIdle, 2);
  assert.equal(draftDoc.has('upstream'), false);
  assert.equal(draftDoc.toString(), baseYaml);

  // Explicit non-default values materialize upstream.meta.connection-pool.*; 0 disables idle pooling
  // and must stay distinct from both default 2 and omitted values.
  updateFieldWithBaseline(draftDoc, serverDoc, enabled, true);
  updateFieldWithBaseline(draftDoc, serverDoc, idleTimeout, '60s');
  updateFieldWithBaseline(draftDoc, serverDoc, maxIdle, 0);
  assert.equal(draftDoc.getIn(enabled.yamlPath), true);
  assert.equal(draftDoc.getIn(idleTimeout.yamlPath), '60s');
  assert.equal(draftDoc.getIn(maxIdle.yamlPath), 0);
  assert.equal(isConfigSemanticallyEqual(draftDoc, serverDoc, metaFields), false);

  // Reverting each control (including clearing maxIdle to null, which coerces to default 2) drops
  // the synthesized maps and returns the document byte-identical to the baseline.
  updateFieldWithBaseline(draftDoc, serverDoc, enabled, false);
  updateFieldWithBaseline(draftDoc, serverDoc, idleTimeout, '');
  updateFieldWithBaseline(draftDoc, serverDoc, maxIdle, null);
  assert.equal(draftDoc.has('upstream'), false);
  assert.equal(draftDoc.toString(), baseYaml);
  assert.equal(isConfigSemanticallyEqual(draftDoc, serverDoc, metaFields), true);

  // When CPA already persists explicit values with comments, editing and reverting restores the
  // exact server AST nodes and formatting.
  const configuredYaml = [
    'upstream:',
    '  meta:',
    '    connection-pool:',
    '      enabled: true # keep-alive pool',
    '      idle-conn-timeout: "90s"',
    '      max-idle-conns-per-host: 8',
    '',
  ].join('\n');
  const configuredServer = parseDocument(configuredYaml);
  const configuredDraft = parseDocument(configuredYaml);
  updateFieldWithBaseline(configuredDraft, configuredServer, enabled, false);
  updateFieldWithBaseline(configuredDraft, configuredServer, idleTimeout, '45s');
  updateFieldWithBaseline(configuredDraft, configuredServer, maxIdle, 0);
  assert.equal(isConfigSemanticallyEqual(configuredDraft, configuredServer, metaFields), false);

  updateFieldWithBaseline(configuredDraft, configuredServer, enabled, true);
  updateFieldWithBaseline(configuredDraft, configuredServer, idleTimeout, '90s');
  updateFieldWithBaseline(configuredDraft, configuredServer, maxIdle, 8);
  assert.equal(configuredDraft.toString(), configuredYaml);
  assert.equal(isConfigSemanticallyEqual(configuredDraft, configuredServer, metaFields), true);

  // Negative and >100 max-idle values accepted by CPA at runtime remain clean and revert cleanly.
  for (const loadedCount of [-1, 200]) {
    const edgeYaml = `upstream:\n  meta:\n    connection-pool:\n      max-idle-conns-per-host: ${loadedCount}\n`;
    const edgeServer = parseDocument(edgeYaml);
    const edgeDraft = parseDocument(edgeYaml);
    assert.equal(getFieldSemanticValue(edgeServer, maxIdle), loadedCount);
    assert.equal(isConfigSemanticallyEqual(edgeDraft, edgeServer, [maxIdle]), true);
    updateFieldWithBaseline(edgeDraft, edgeServer, maxIdle, 2);
    assert.equal(isConfigSemanticallyEqual(edgeDraft, edgeServer, [maxIdle]), false);
    updateFieldWithBaseline(edgeDraft, edgeServer, maxIdle, loadedCount);
    assert.equal(edgeDraft.toString(), edgeYaml);
    assert.equal(isConfigSemanticallyEqual(edgeDraft, edgeServer, [maxIdle]), true);
  }
});
