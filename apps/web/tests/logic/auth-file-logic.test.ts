import assert from 'node:assert/strict';
import { test } from 'vitest';
import {
  isValidAuthFileName,
  normalizeAuthFileName,
  readPastedAuthJson,
} from '../../src/features/oauth/credentials/pasteAuthJson.ts';
import {
  credentialNameProblem,
  MAX_CREDENTIAL_NAME_LENGTH,
  isAuthFileDisabled,
  isAuthFileProblem,
  isAuthFileHealthy,
  hasAuthFileStatusWarning,
  summarizeAuthFileStatusMessage,
  deriveAuthFileIdentity,
  deriveAuthFileTOSAppeal,
  sortAuthFiles,
  filterAuthFiles,
  executeBatchStatus,
  chunkItems,
} from '../../src/features/oauth/credentials/authFileLogic.ts';
import type { ManagementAuthFile } from '../../src/shared/types/managementAuthFile.ts';

const baseFile: ManagementAuthFile = {
  name: 'claude-1.json',
  disabled: false,
  unavailable: false,
  runtime_only: false,
  success: 10,
  failed: 1,
};

test('Status classification: disabled takes precedence', () => {
  const disabledFile: ManagementAuthFile = {
    ...baseFile,
    disabled: true,
    unavailable: true,
    status: 'error',
    status_message: 'token expired',
  };
  assert.equal(isAuthFileDisabled(disabledFile), true);
  assert.equal(isAuthFileProblem(disabledFile), false, 'Deliberately disabled files must not be classified as problem');
  assert.equal(isAuthFileHealthy(disabledFile), false);
});

test('Status classification: problem detects unavailable, error status, or warning message', () => {
  const unavailableFile: ManagementAuthFile = { ...baseFile, unavailable: true };
  assert.equal(isAuthFileProblem(unavailableFile), true);
  assert.equal(isAuthFileHealthy(unavailableFile), false);

  const errorStatusFile: ManagementAuthFile = { ...baseFile, status: 'error' };
  assert.equal(isAuthFileProblem(errorStatusFile), true);

  const warningMsgFile: ManagementAuthFile = { ...baseFile, status_message: 'Rate limit exceeded' };
  assert.equal(hasAuthFileStatusWarning(warningMsgFile), true);
  assert.equal(isAuthFileProblem(warningMsgFile), true);

  const healthyMsgFile: ManagementAuthFile = { ...baseFile, status_message: 'healthy' };
  assert.equal(hasAuthFileStatusWarning(healthyMsgFile), false);
  assert.equal(isAuthFileProblem(healthyMsgFile), false);
  assert.equal(isAuthFileHealthy(healthyMsgFile), true);
});

test('Identity derivation: account-first display', () => {
  const emailFile: ManagementAuthFile = { ...baseFile, email: 'user@example.com' };
  const identity1 = deriveAuthFileIdentity(emailFile);
  assert.equal(identity1.primary, 'user@example.com');
  assert.equal(identity1.isAccountPrimary, true);

  const projectFile: ManagementAuthFile = { ...baseFile, project_id: 'gcp-proj-123' };
  const identity2 = deriveAuthFileIdentity(projectFile);
  assert.equal(identity2.primary, 'gcp-proj-123');

  const plainFile: ManagementAuthFile = { ...baseFile };
  const identity3 = deriveAuthFileIdentity(plainFile);
  assert.equal(identity3.primary, 'claude-1.json');
  assert.equal(identity3.isAccountPrimary, false);
});

test('Sorting: handles name, requests, priority, weight', () => {
  const fA: ManagementAuthFile = { ...baseFile, name: 'a.json', success: 5, failed: 5, priority: 1, weight: 10 };
  const fB: ManagementAuthFile = { ...baseFile, name: 'b.json', success: 20, failed: 0, priority: 10, weight: 2 };

  const byNameAsc = sortAuthFiles([fB, fA], 'name-asc');
  assert.equal(byNameAsc[0].name, 'a.json');

  const byNameDesc = sortAuthFiles([fA, fB], 'name-desc');
  assert.equal(byNameDesc[0].name, 'b.json');

  const byPriority = sortAuthFiles([fA, fB], 'priority-desc');
  assert.equal(byPriority[0].name, 'b.json', 'b.json has priority 10 vs 1');

  const byWeight = sortAuthFiles([fB, fA], 'weight-desc');
  assert.equal(byWeight[0].name, 'a.json', 'a.json has weight 10 vs 2');
});

test('Filtering: matches query, provider, and status', () => {
  const f1: ManagementAuthFile = { ...baseFile, name: 'claude.json', provider: 'claude', email: 'alice@corp.com' };
  const f2: ManagementAuthFile = { ...baseFile, name: 'codex.json', provider: 'codex', disabled: true };
  const f3: ManagementAuthFile = { ...baseFile, name: 'gemini.json', provider: 'gemini', unavailable: true };

  const all = [f1, f2, f3];

  // Provider filter
  assert.equal(filterAuthFiles(all, '', 'claude', 'all').length, 1);
  assert.equal(filterAuthFiles(all, '', 'claude', 'all')[0].name, 'claude.json');

  // Status filter
  assert.equal(filterAuthFiles(all, '', 'all', 'enabled').length, 1);
  assert.equal(filterAuthFiles(all, '', 'all', 'disabled').length, 1);
  assert.equal(filterAuthFiles(all, '', 'all', 'problem').length, 1);

  // Text search
  assert.equal(filterAuthFiles(all, 'alice', 'all', 'all').length, 1);
  assert.equal(filterAuthFiles(all, 'none-such', 'all', 'all').length, 0);
});

test('Batch status execution: skips runtime-only and handles partial errors', async () => {
  const files: ManagementAuthFile[] = [
    { ...baseFile, name: 'f1.json', runtime_only: false },
    { ...baseFile, name: 'f2.json', runtime_only: true },
    { ...baseFile, name: 'f3.json', runtime_only: false },
  ];

  const calls: string[] = [];
  const setStatusFn = async (name: string, _disabled: boolean) => {
    calls.push(name);
    if (name === 'f3.json') {
      throw new Error('network timeout');
    }
  };

  const outcome = await executeBatchStatus(files, true, setStatusFn, 2);
  assert.deepEqual(calls, ['f1.json', 'f3.json'], 'f2.json must be skipped as runtime_only');
  assert.deepEqual(outcome.succeeded, ['f1.json']);
  assert.equal(outcome.failed.length, 1);
  assert.equal(outcome.failed[0].name, 'f3.json');
});

test('Batch status execution clamps invalid worker counts', async () => {
  const files: ManagementAuthFile[] = [
    { ...baseFile, name: 'f1.json' },
    { ...baseFile, name: 'f2.json' },
  ];
  const calls: string[] = [];
  const setStatusFn = async (name: string) => {
    calls.push(name);
  };

  await executeBatchStatus(files, true, setStatusFn, 0);
  await executeBatchStatus(files, true, setStatusFn, Number.NaN);
  assert.deepEqual(calls, ['f1.json', 'f2.json', 'f1.json', 'f2.json']);
});

test('Toggle calculation: handles status="disabled" string properly', () => {
  // Case 1: normal enabled file -> toggling disables it (nextDisabled = true)
  const activeFile: ManagementAuthFile = { ...baseFile, disabled: false, status: 'ok' };
  assert.equal(!isAuthFileDisabled(activeFile), true); // currently active, next disabled should be true

  // Case 2: status is "disabled" but boolean disabled is false -> toggling enables it (nextDisabled = false)
  const statusDisabledFile: ManagementAuthFile = { ...baseFile, disabled: false, status: 'disabled' };
  assert.equal(isAuthFileDisabled(statusDisabledFile), true);
  const nextDisabled = !isAuthFileDisabled(statusDisabledFile);
  assert.equal(nextDisabled, false, 'Next disabled flag must be false to enable it');
});

test('Production chunkItems splits lists correctly for batch operations', () => {
  const largeBatch: string[] = [];
  for (let i = 0; i < 250; i++) {
    largeBatch.push(`file-${i}.json`);
  }
  const chunks = chunkItems(largeBatch, 100);
  assert.equal(chunks.length, 3);
  assert.equal(chunks[0].length, 100);
  assert.equal(chunks[1].length, 100);
  assert.equal(chunks[2].length, 50);

  // Edge cases
  assert.deepEqual(chunkItems([]), []);
  assert.deepEqual(chunkItems(['single']), [['single']]);
});

test('Status message summary lifts the sentence out of an upstream JSON error body', () => {
  const body = '{"error":{"type":"usage_limit_reached","message":"The usage limit has been reached","plan_type":"plus","resets_at":1790593718,"eligible_promo":null,"limit_window_minutes":300,"resets_in_seconds":3668}}';
  assert.equal(summarizeAuthFileStatusMessage(body), 'The usage limit has been reached');
  assert.equal(summarizeAuthFileStatusMessage(`429 Too Many Requests: ${body}`), '429 Too Many Requests: The usage limit has been reached');
  assert.equal(summarizeAuthFileStatusMessage('{"error":{"type":"rate_limited"}}'), 'rate_limited');
  assert.equal(summarizeAuthFileStatusMessage('{"error":"token expired"}'), 'token expired');
  assert.equal(summarizeAuthFileStatusMessage('token expired'), 'token expired');
  assert.equal(summarizeAuthFileStatusMessage('{not json'), '{not json');
  assert.equal(summarizeAuthFileStatusMessage('{"unrelated":true}'), '{"unrelated":true}');
  // Google/Antigravity multi-line, array-wrapped, nested, trailing-text, and truncated JSON error bodies.
  assert.equal(
    summarizeAuthFileStatusMessage('{\n  "error": {\n    "code": 429,\n    "message": "Resource has been exhausted.",\n    "status": "RESOURCE_EXHAUSTED"\n  }\n}'),
    'Resource has been exhausted.',
  );
  assert.equal(
    summarizeAuthFileStatusMessage('{ "error": { "code": 429, "messag'),
    'HTTP 429',
  );
  assert.equal(
    summarizeAuthFileStatusMessage('{ "error": { "code": 429, "message": "You have exhausted your capacity on this model'),
    'You have exhausted your capacity on this model',
  );
  assert.equal(
    summarizeAuthFileStatusMessage('{ "error": { "code": 429, "message": "Quota exceeded\\'),
    'Quota exceeded',
  );
  assert.equal(
    summarizeAuthFileStatusMessage('[{"error":{"code":429,"message":"Quota exceeded","status":"RESOURCE_EXHAUSTED"}}]'),
    'Quota exceeded',
  );
  assert.equal(
    summarizeAuthFileStatusMessage('{"error":{"code":429,"message":"{\\"error\\":{\\"code\\":429,\\"message\\":\\"Rate limit exceeded\\"}}"}}'),
    'Rate limit exceeded',
  );
  assert.equal(
    summarizeAuthFileStatusMessage('429: {"error":{"message":"Quota exceeded"}} (retry later)'),
    '429: Quota exceeded',
  );
  assert.equal(
    summarizeAuthFileStatusMessage('upstream={"message":"Quota exceeded"}'),
    'upstream: Quota exceeded',
  );
  assert.equal(
    summarizeAuthFileStatusMessage('status [429]: {"error":{"message":"Quota exceeded"}}'),
    'status [429]: Quota exceeded',
  );
  assert.equal(
    summarizeAuthFileStatusMessage('{"error":{"code":429,"status":"RESOURCE_EXHAUSTED"}}'),
    'RESOURCE_EXHAUSTED',
  );
});

test('Credential name validation counts code points, not UTF-16 units', () => {
  assert.equal(credentialNameProblem('Team seat'), null);
  assert.equal(credentialNameProblem('  '), null);
  // 64 astral characters are 128 UTF-16 units and still a legal name.
  const astral = '𝔞'.repeat(MAX_CREDENTIAL_NAME_LENGTH);
  assert.equal(astral.length, MAX_CREDENTIAL_NAME_LENGTH * 2);
  assert.equal(credentialNameProblem(astral), null);
  assert.equal(credentialNameProblem('名'.repeat(MAX_CREDENTIAL_NAME_LENGTH + 1)), 'too_long');
  assert.equal(credentialNameProblem('line\nbreak'), 'control');
  assert.equal(credentialNameProblem('seat\u202eevil'), 'control');
});

test('pasted credential JSON is named like a login and summarised without its tokens', () => {
  const now = new Date(1_700_000_000_000);
  const reading = readPastedAuthJson(JSON.stringify({
    type: ' codex ',
    email: 'dev@example.test',
    access_token: 'SECRET',
  }), now);
  assert.deepEqual(reading, { summary: { type: 'codex', email: 'dev@example.test', suggestedName: 'codex-dev@example.test.json' } });
  assert.equal(JSON.stringify(reading).includes('SECRET'), false);

  assert.equal(readPastedAuthJson('{"type":"claude"}', now).summary?.suggestedName, 'claude-1700000000000.json');
  assert.equal(readPastedAuthJson('{}', now).summary?.suggestedName, 'auth-1700000000000.json');
  assert.equal(readPastedAuthJson(JSON.stringify({ type: 'a/b', email: 'x:y\\z w' }), now).summary?.suggestedName, 'a-b-x-y-z-w.json');
  for (const text of ['not json', '[1]', 'null', '"x"']) {
    assert.equal(readPastedAuthJson(text, now).summary, undefined, text);
  }
});

test('an edited paste name gets the extension and the gateway selector rules', () => {
  assert.equal(normalizeAuthFileName(' codex-a '), 'codex-a.json');
  assert.equal(normalizeAuthFileName('codex-a.JSON'), 'codex-a.JSON');
  assert.equal(normalizeAuthFileName('  '), '');
  assert.equal(isValidAuthFileName('codex-a.json'), true);
  for (const name of ['', '.json', '../a.json', 'a\\b.json', 'c:a.json', 'a\nb.json', `${'a'.repeat(251)}.json`]) {
    assert.equal(isValidAuthFileName(name), false, name);
  }
});

test('TOS appeal link derivation preserves safe http(s) URLs, falls back on blank labels, and drops unsafe schemes', () => {
  assert.deepEqual(
    deriveAuthFileTOSAppeal(
      {
        tos_appeal_url: '  https://support.google.com/accounts/contact/suspended?hl=en  ',
        tos_appeal_url_text: '  Request review  ',
      },
      'Submit Appeal',
    ),
    {
      url: 'https://support.google.com/accounts/contact/suspended?hl=en',
      label: 'Request review',
    },
  );

  assert.deepEqual(
    deriveAuthFileTOSAppeal(
      {
        tos_appeal_url: 'http://appeal.example.test/review',
        tos_appeal_url_text: '   ',
      },
      'Submit Appeal',
    ),
    {
      url: 'http://appeal.example.test/review',
      label: 'Submit Appeal',
    },
  );

  for (const unsafe of ['javascript:alert(1)', 'data:text/html,hi', '/appeal', '', '   ']) {
    assert.equal(
      deriveAuthFileTOSAppeal({ tos_appeal_url: unsafe, tos_appeal_url_text: 'Appeal' }, 'Submit Appeal'),
      undefined,
      unsafe,
    );
  }
  assert.equal(deriveAuthFileTOSAppeal(null, 'Submit Appeal'), undefined);
});
