import assert from 'node:assert/strict';
import { test } from 'vitest';

import {
  createOAuthModelAliasDrafts,
  emptyOAuthModelAliasDraft,
  oauthModelAliasDraftsEqual,
  validateOAuthModelAliasDrafts,
} from '../../src/features/oauth/credentials/oauthModelAliasLogic.ts';

test('provider aliases normalize to the CPA channel keys', () => {
  const valid = validateOAuthModelAliasDrafts('anti-gravity', [
    { rowKey: 'row-1', name: 'claude-sonnet-4', alias: 'sonnet-latest' },
  ]);
  assert.deepEqual(valid, {
    ok: true,
    provider: 'antigravity',
    aliases: [{ name: 'claude-sonnet-4', alias: 'sonnet-latest' }],
  });

  const xai = validateOAuthModelAliasDrafts('x.ai', [
    { rowKey: 'row-1', name: 'grok-4', alias: 'grok-latest' },
  ]);
  assert.equal(xai.ok, true);
  if (xai.ok) assert.equal(xai.provider, 'xai');

  const underscored = validateOAuthModelAliasDrafts('my_provider', [
    { rowKey: 'row-1', name: 'upstream-model', alias: 'client-model' },
  ]);
  assert.equal(underscored.ok, true);
  if (underscored.ok) assert.equal(underscored.provider, 'my-provider');

  for (const variant of ['google_ultra', 'google-ai-ultra', 'Google-Ultra']) {
    const ultra = validateOAuthModelAliasDrafts(variant, [
      { rowKey: 'row-1', name: 'gemini-3-pro', alias: 'ultra-pro' },
    ]);
    assert.equal(ultra.ok, true, `expected ${variant} to normalize`);
    if (ultra.ok) assert.equal(ultra.provider, 'google-ultra');
  }
});

test('model alias validation rejects shapes CPA silently drops', () => {
  assert.deepEqual(
    validateOAuthModelAliasDrafts('../codex', [{ rowKey: 'row-1', name: 'gpt-5', alias: 'fast' }]),
    { ok: false, error: 'provider' },
  );
  assert.deepEqual(
    validateOAuthModelAliasDrafts('a'.repeat(65), [{ rowKey: 'row-1', name: 'gpt-5', alias: 'fast' }]),
    { ok: false, error: 'provider' },
  );
  assert.deepEqual(
    validateOAuthModelAliasDrafts('codex', [{ rowKey: 'row-1', name: 'gpt-5', alias: 'gpt-5' }]),
    { ok: false, error: 'alias_same', alias: 'gpt-5' },
  );
  assert.deepEqual(
    validateOAuthModelAliasDrafts('zai', [{ rowKey: 'row-1', name: 'glm-5', alias: 'GLM-5' }]),
    { ok: true, provider: 'zai', aliases: [{ name: 'glm-5', alias: 'GLM-5' }] },
  );
  assert.deepEqual(
    validateOAuthModelAliasDrafts('zai', [
      { rowKey: 'row-1', name: 'glm-5', alias: 'GLM-5' },
      { rowKey: 'row-2', name: 'glm-5-pro', alias: 'glm-5' },
    ]),
    { ok: false, error: 'alias_duplicate', alias: 'glm-5' },
  );
  assert.deepEqual(
    validateOAuthModelAliasDrafts('codex', [
      { rowKey: 'row-1', name: 'gpt-5', alias: 'fast' },
      { rowKey: 'row-2', name: 'gpt-5.1', alias: 'FAST' },
    ]),
    { ok: false, error: 'alias_duplicate', alias: 'FAST' },
  );
  assert.deepEqual(
    validateOAuthModelAliasDrafts('codex', [{ rowKey: 'row-1', name: '', alias: 'fast' }]),
    { ok: false, error: 'name_alias_required' },
  );
});

test('dirty comparison ignores row identity but not mapping semantics', () => {
  const baseline = createOAuthModelAliasDrafts([
    { name: 'gpt-5', alias: 'fast', fork: true, display_name: 'Fast' },
  ]);
  const same = [{ ...baseline[0], rowKey: 'react-render-key' }];
  assert.equal(oauthModelAliasDraftsEqual(baseline, same), true);
  assert.equal(
    oauthModelAliasDraftsEqual(baseline, [{ ...same[0], force_mapping: true }]),
    false,
  );
  assert.equal(
    oauthModelAliasDraftsEqual(
      createOAuthModelAliasDrafts([{ name: 'glm-5', alias: 'GLM-5' }]),
      createOAuthModelAliasDrafts([{ name: 'glm-5', alias: 'Glm-5' }]),
    ),
    false,
  );
});

test('a new mapping preserves the upstream model unless the operator switches fork off', () => {
  const draft = { ...emptyOAuthModelAliasDraft('new'), name: 'gpt-5', alias: 'fast' };
  assert.deepEqual(validateOAuthModelAliasDrafts('codex', [draft]), {
    ok: true, provider: 'codex', aliases: [{ name: 'gpt-5', alias: 'fast', fork: true }],
  });
  assert.deepEqual(validateOAuthModelAliasDrafts('codex', [{ ...draft, fork: false }]), {
    ok: true, provider: 'codex', aliases: [{ name: 'gpt-5', alias: 'fast' }],
  });
});
