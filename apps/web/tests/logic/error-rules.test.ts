import { buildConnectionPool, readConnectionPoolDraft, connectionPoolEdit, isConnectionPoolValid } from '../../src/features/apiConnections/components/connectionPool.ts';
import assert from 'node:assert/strict';
import { test } from 'vitest';

import {
  buildErrorRules,
  createErrorRuleDraft,
  errorRuleProblem,
  firstErrorRuleProblem,
  moveErrorRule,
  readErrorRuleDrafts,
  type ErrorRuleDraft,
} from '../../src/shared/components/policy/errorRules.ts';
import {
  EMPTY_BEHAVIOR_DRAFT,
  EMPTY_RUNTIME_POLICY_DRAFT,
  buildBehavior,
  buildRuntimePolicy,
  countPolicyOverrides,
  imageGenerationOverrideOptions,
  keyDisableImageGenerationEdit,
  readBehaviorDraft,
  readRuntimePolicyDraft,
  runtimePolicyProblem,
} from '../../src/features/apiConnections/components/runtimePolicy.ts';
import { PROVIDER_FAMILIES } from '../../src/shared/types/providerFamilies.ts';
import {
  OAUTH_ERROR_RULE_LIMIT,
  oauthErrorRuleDraftsEqual,
  oauthErrorRuleProblem,
  validateOAuthErrorRuleDrafts,
} from '../../src/features/oauth/credentials/oauthRequestScopedErrorsLogic.ts';
import {
  DISABLE_IMAGE_GENERATION_MODES,
  type ProviderErrorRule,
  type ProviderItem,
} from '../../src/shared/types/providers.ts';

const storedRules: ProviderErrorRule[] = [
  { status: 429, match: ['quota'], match_regex: ['rate.?limit'], action: 'stop-and-cooldown' },
  { status: 500, match: ['overloaded'], action: 'continue' },
];

function draftWith(overrides: Partial<ErrorRuleDraft>): ErrorRuleDraft {
  return { ...createErrorRuleDraft('rule-new'), status: '429', matches: [{ id: 'm', kind: 'text', value: 'quota' }], ...overrides };
}

test('a stored rule CPA would skip is not refused while it is left untouched', () => {
  const [draft] = readErrorRuleDrafts([{ status: 429, action: 'continue' }]);
  assert.equal(errorRuleProblem(draft), null);
  assert.equal(errorRuleProblem({ ...draft, status: '430' }), 'no_match');
});

test('an untouched rule is sent back exactly as it was read', () => {
  const built = buildErrorRules(readErrorRuleDrafts(storedRules));
  assert.deepEqual(built, storedRules);
  assert.equal(built[0], storedRules[0]);
});

test('an edited rule is rebuilt from the draft with its patterns split by kind', () => {
  const drafts = readErrorRuleDrafts(storedRules);
  drafts[1] = {
    ...drafts[1],
    status: ' 503 ',
    matches: [
      { id: 'a', kind: 'regex', value: 'busy|overloaded' },
      { id: 'b', kind: 'text', value: 'try again' },
    ],
  };
  assert.deepEqual(buildErrorRules(drafts)[1], {
    status: 503,
    match: ['try again'],
    match_regex: ['busy|overloaded'],
    action: 'continue',
  });
});

test('the form refuses every rule CPA would store and never run', () => {
  assert.equal(errorRuleProblem(draftWith({})), null);
  assert.equal(errorRuleProblem(draftWith({ status: '' })), 'status');
  assert.equal(errorRuleProblem(draftWith({ status: '42' })), 'status');
  assert.equal(errorRuleProblem(draftWith({ status: '600' })), 'status');
  assert.equal(errorRuleProblem(draftWith({ status: '4x9' })), 'status');
  assert.equal(errorRuleProblem(draftWith({ action: 'retry' })), 'action');
  assert.equal(errorRuleProblem(draftWith({ matches: [] })), 'no_match');
  assert.equal(errorRuleProblem(draftWith({ matches: [{ id: 'm', kind: 'text', value: '' }] })), 'empty_match');
  // A pattern is matched literally, so whitespace alone is a real pattern.
  assert.equal(errorRuleProblem(draftWith({ matches: [{ id: 'm', kind: 'text', value: ' ' }] })), null);
});

test('the first problem carries the position of the rule that has it', () => {
  const drafts = [draftWith({}), draftWith({ id: 'second', matches: [] })];
  assert.deepEqual(firstErrorRuleProblem(drafts), { position: 1, problem: 'no_match' });
  assert.equal(firstErrorRuleProblem([draftWith({})]), null);
});

test('moving a rule reorders within bounds and leaves the edges alone', () => {
  const drafts = readErrorRuleDrafts(storedRules);
  assert.deepEqual(moveErrorRule(drafts, 'rule-0', 1).map((rule) => rule.status), ['500', '429']);
  assert.equal(moveErrorRule(drafts, 'rule-0', -1), drafts);
  assert.equal(moveErrorRule(drafts, 'rule-1', 1), drafts);
});

test('a provider without a reported policy reads its cooling from the single switch', () => {
  const legacy = { disable_cooling: true } as ProviderItem;
  assert.deepEqual(readRuntimePolicyDraft(legacy), { ...EMPTY_RUNTIME_POLICY_DRAFT, cooling: 'disabled' });
  const current = {
    disable_cooling: true,
    runtime_policy: { cooling: 'enabled', request_retry: 0, error_rules: storedRules },
  } as ProviderItem;
  const draft = readRuntimePolicyDraft(current);
  assert.equal(draft.cooling, 'enabled');
  assert.equal(draft.requestRetry, 0);
  assert.equal(draft.errorRules.length, 2);
});

test('inherit is the absence of a retry count, and zero is a real override', () => {
  assert.deepEqual(buildRuntimePolicy(EMPTY_RUNTIME_POLICY_DRAFT, true), { cooling: 'inherit' });
  assert.deepEqual(buildRuntimePolicy({ ...EMPTY_RUNTIME_POLICY_DRAFT, requestRetry: 0 }, true), {
    cooling: 'inherit',
    request_retry: 0,
  });
});

test('a family without error rules neither validates nor sends them', () => {
  const draft = { ...EMPTY_RUNTIME_POLICY_DRAFT, errorRules: [draftWith({ matches: [] })] };
  assert.deepEqual(runtimePolicyProblem(draft, true), { kind: 'rule', position: 0, problem: 'no_match' });
  assert.equal(runtimePolicyProblem(draft, false), null);
  assert.deepEqual(buildRuntimePolicy(draft, false), { cooling: 'inherit' });
});

test('a negative or fractional retry count is a problem before any rule is', () => {
  const rules = [draftWith({ matches: [] })];
  assert.deepEqual(runtimePolicyProblem({ cooling: 'inherit', requestRetry: -1, errorRules: rules }, true), { kind: 'retry' });
  assert.deepEqual(runtimePolicyProblem({ cooling: 'inherit', requestRetry: 1.5, errorRules: [] }, true), { kind: 'retry' });
});

test('behaviour names only the switches the family has', () => {
  const draft = { ...EMPTY_BEHAVIOR_DRAFT, alpha_search: true, support_prompt_cache_key: true };
  assert.deepEqual(buildBehavior(draft, ['alpha_search', 'codex_cloaking']), { alpha_search: true, codex_cloaking: 'inherit' });
  assert.equal(buildBehavior(draft, undefined), undefined);
  assert.equal(buildBehavior(draft, []), undefined);
});

test('allow_vertex_signatures is gated exclusively to gemini and interactions families', () => {
  const allowed = PROVIDER_FAMILIES
    .filter((family) => family.behaviorSwitches?.includes('allow_vertex_signatures'))
    .map((family) => family.id);
  assert.deepEqual(allowed, ['gemini', 'interactions']);
  assert.deepEqual(
    buildBehavior({ ...EMPTY_BEHAVIOR_DRAFT, allow_vertex_signatures: true }, ['allow_vertex_signatures']),
    { allow_vertex_signatures: true },
  );
  assert.equal(
    countPolicyOverrides(
      EMPTY_RUNTIME_POLICY_DRAFT,
      { ...EMPTY_BEHAVIOR_DRAFT, allow_vertex_signatures: true },
      ['allow_vertex_signatures'],
    ),
    1,
  );
});

test('stream_function_call_arguments is gated exclusively to vertex family', () => {
  const allowed = PROVIDER_FAMILIES
    .filter((family) => family.behaviorSwitches?.includes('stream_function_call_arguments'))
    .map((family) => family.id);
  assert.deepEqual(allowed, ['vertex']);
  assert.deepEqual(
    buildBehavior({ ...EMPTY_BEHAVIOR_DRAFT, stream_function_call_arguments: true }, ['stream_function_call_arguments']),
    { stream_function_call_arguments: true },
  );
  assert.equal(
    countPolicyOverrides(
      EMPTY_RUNTIME_POLICY_DRAFT,
      { ...EMPTY_BEHAVIOR_DRAFT, stream_function_call_arguments: true },
      ['stream_function_call_arguments'],
    ),
    1,
  );
});

test('http_to_websockets is gated exclusively to codex family and diffs cleanly', () => {
  const allowed = PROVIDER_FAMILIES
    .filter((family) => family.behaviorSwitches?.includes('http_to_websockets'))
    .map((family) => family.id);
  assert.deepEqual(allowed, ['codex']);
  assert.deepEqual(
    buildBehavior({ ...EMPTY_BEHAVIOR_DRAFT, http_to_websockets: true }, ['websockets', 'http_to_websockets']),
    { websockets: false, http_to_websockets: true },
  );
  const opened = readBehaviorDraft({ behavior: { websockets: true, http_to_websockets: false } } as ProviderItem);
  assert.equal(opened.websockets, true);
  assert.equal(opened.http_to_websockets, false);
  assert.equal(buildBehavior(opened, ['websockets', 'http_to_websockets'], opened), undefined);
  assert.deepEqual(
    buildBehavior({ ...opened, http_to_websockets: true }, ['websockets', 'http_to_websockets'], opened),
    { http_to_websockets: true },
  );
  assert.equal(
    countPolicyOverrides(
      EMPTY_RUNTIME_POLICY_DRAFT,
      { ...EMPTY_BEHAVIOR_DRAFT, http_to_websockets: true },
      ['websockets', 'http_to_websockets'],
    ),
    1,
  );
});

test('disable_image_generation is gated exclusively to codex and preserves group/key diff semantics', () => {
  const allowed = PROVIDER_FAMILIES
    .filter((family) => family.behaviorSwitches?.includes('disable_image_generation'))
    .map((family) => family.id);
  assert.deepEqual(allowed, ['codex']);

  // Group and key selectors both derive directly from the shared mode tuple after 'inherit'.
  const groupOpts = imageGenerationOverrideOptions((key) => key, 'group');
  const keyOpts = imageGenerationOverrideOptions((key) => key, 'key');
  assert.deepEqual(groupOpts.map((opt) => opt.value), ['inherit', ...DISABLE_IMAGE_GENERATION_MODES]);
  assert.deepEqual(keyOpts.map((opt) => opt.value), ['inherit', ...DISABLE_IMAGE_GENERATION_MODES]);
  assert.equal(groupOpts[0].label, 'policy.override_inherit');
  assert.equal(keyOpts[0].label, 'pool.inherit_fields');

  // Explicit false is a real override (counted and emitted), while inherit is not counted.
  assert.equal(
    countPolicyOverrides(EMPTY_RUNTIME_POLICY_DRAFT, EMPTY_BEHAVIOR_DRAFT, ['disable_image_generation']),
    0,
  );
  for (const mode of DISABLE_IMAGE_GENERATION_MODES) {
    assert.equal(
      countPolicyOverrides(
        EMPTY_RUNTIME_POLICY_DRAFT,
        { ...EMPTY_BEHAVIOR_DRAFT, disable_image_generation: mode },
        ['disable_image_generation'],
      ),
      1,
    );
  }

  // Same-family diff omits untouched group override and emits only changes.
  const opened = readBehaviorDraft({ behavior: { disable_image_generation: 'chat' } } as ProviderItem);
  assert.equal(opened.disable_image_generation, 'chat');
  assert.equal(buildBehavior(opened, ['disable_image_generation'], opened), undefined);
  assert.deepEqual(
    buildBehavior({ ...opened, disable_image_generation: 'false' }, ['disable_image_generation'], opened),
    { disable_image_generation: 'false' },
  );

  // Per-key override omits untouched state, sends 'inherit' to clear, and is always omitted for non-Codex.
  assert.equal(keyDisableImageGenerationEdit('chat', 'chat', true), undefined);
  assert.equal(keyDisableImageGenerationEdit('inherit', undefined, true), undefined);
  assert.equal(keyDisableImageGenerationEdit('inherit', 'chat', true), 'inherit');
  assert.equal(keyDisableImageGenerationEdit('false', 'inherit', true), 'false');
  assert.equal(keyDisableImageGenerationEdit('false', 'inherit', false), undefined);
  assert.equal(keyDisableImageGenerationEdit('inherit', 'chat', false), undefined);
});

test('the section count is the number of settings that depart from the defaults', () => {
  assert.equal(countPolicyOverrides(EMPTY_RUNTIME_POLICY_DRAFT, EMPTY_BEHAVIOR_DRAFT, ['alpha_search', 'codex_cloaking']), 0);
  const policy = { cooling: 'disabled' as const, requestRetry: 0, errorRules: readErrorRuleDrafts(storedRules) };
  const behavior = { ...EMPTY_BEHAVIOR_DRAFT, alpha_search: true, codex_cloaking: 'disabled' as const, support_prompt_cache_key: true };
  assert.equal(countPolicyOverrides(policy, behavior, ['alpha_search', 'codex_cloaking']), 6);
});


test('Vertex policy counts only explicit routing overrides and a non-empty location', () => {
  const switches = ['interactions', 'openapi', 'openapi_location'] as const;
  const count = (behavior: typeof EMPTY_BEHAVIOR_DRAFT) => countPolicyOverrides(EMPTY_RUNTIME_POLICY_DRAFT, behavior, [...switches]);
  assert.equal(count(EMPTY_BEHAVIOR_DRAFT), 0);
  assert.equal(count({ ...EMPTY_BEHAVIOR_DRAFT, openapi_location: '   ' }), 0);
  assert.equal(count({ ...EMPTY_BEHAVIOR_DRAFT, openapi_location: 'global' }), 1);
  assert.equal(count({ ...EMPTY_BEHAVIOR_DRAFT, openapi: 'enabled' }), 1);
  assert.equal(count({ ...EMPTY_BEHAVIOR_DRAFT, openapi: 'disabled', openapi_location: 'global', interactions: true }), 3);
  assert.equal(
    countPolicyOverrides(
      { ...EMPTY_RUNTIME_POLICY_DRAFT, errorRules: readErrorRuleDrafts(storedRules) },
      { ...EMPTY_BEHAVIOR_DRAFT, openapi: 'disabled', openapi_location: 'global', interactions: true },
      [...switches],
    ),
    5,
  );
});

test('connection pool drafts keep opt-in presence, inheritance and explicit false/zero distinct', () => {
  assert.equal(buildConnectionPool(readConnectionPoolDraft(null)), null);
  assert.deepEqual(buildConnectionPool(readConnectionPoolDraft({})), {});
  const explicit = { enabled: false, idle_conn_timeout: '0s', max_idle_conns_per_host: 0 };
  assert.deepEqual(buildConnectionPool(readConnectionPoolDraft(explicit)), explicit);
  assert.equal(connectionPoolEdit(readConnectionPoolDraft(explicit), explicit), undefined);
  assert.deepEqual(connectionPoolEdit(readConnectionPoolDraft({}), null), {});
  assert.equal(connectionPoolEdit(readConnectionPoolDraft(null), {}), null);
});

test('connection pool numeric validation accepts signed integers and rejects fractional or unsafe numbers', () => {
  const draft = { ...readConnectionPoolDraft({}), idleConnTimeout: '-1s' };
  for (const maxIdleConnsPerHost of [null, 0, -1, 4]) assert.equal(isConnectionPoolValid({ ...draft, maxIdleConnsPerHost }), true);
  for (const maxIdleConnsPerHost of [1.5, NaN, Infinity, Number.MAX_SAFE_INTEGER + 1]) assert.equal(isConnectionPoolValid({ ...draft, maxIdleConnsPerHost }), false);
});

test('global OAuth error rule validation trims patterns, rejects whitespace-only patterns, and compares drafts cleanly', () => {
  const ok = validateOAuthErrorRuleDrafts(' Copilot ', [
    {
      id: 'r1',
      status: ' 429 ',
      action: ' STOP-AND-COOLDOWN ',
      matches: [
        { id: 'm1', kind: 'text', value: '  rate_limit_exceeded  ' },
        { id: 'm2', kind: 'regex', value: '  ^quota_.*$  ' },
      ],
    },
  ]);
  assert.deepEqual(ok, {
    ok: true,
    provider: 'copilot',
    rules: [{
      status: 429,
      action: 'stop-and-cooldown',
      match: ['rate_limit_exceeded'],
      match_regex: ['^quota_.*$'],
    }],
  });

  assert.deepEqual(validateOAuthErrorRuleDrafts('bad provider!', []), { ok: false, error: 'provider' });
  assert.deepEqual(validateOAuthErrorRuleDrafts('grok', []), { ok: true, provider: 'grok', rules: [] });
  assert.deepEqual(validateOAuthErrorRuleDrafts('xai', []), { ok: true, provider: 'xai', rules: [] });
  assert.equal(oauthErrorRuleProblem(draftWith({ matches: [{ id: 'm', kind: 'text', value: '   ' }] })), 'empty_match');
  assert.deepEqual(
    validateOAuthErrorRuleDrafts('copilot', [draftWith({ matches: [{ id: 'm', kind: 'text', value: '   ' }] })]),
    { ok: false, error: 'invalid_rule', position: 0, problem: 'empty_match' },
  );
  const tooMany = Array.from({ length: OAUTH_ERROR_RULE_LIMIT + 1 }, (_, i) => draftWith({ id: `r-${i}` }));
  assert.deepEqual(validateOAuthErrorRuleDrafts('copilot', tooMany), { ok: false, error: 'too_many' });

  const baseline = readErrorRuleDrafts(storedRules);
  const sameDifferentIds = baseline.map((rule, i) => ({ ...rule, id: `other-${i}` }));
  assert.equal(oauthErrorRuleDraftsEqual(baseline, sameDifferentIds), true);
  assert.equal(oauthErrorRuleDraftsEqual(baseline, moveErrorRule(baseline, 'rule-0', 1)), false);
});
