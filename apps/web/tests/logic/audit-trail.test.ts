import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { test } from 'vitest';

import { auditActionLabel } from '../../src/features/audit/components/auditText.ts';

import {
  auditFacets,
  auditSearchParams,
  categoryOf,
  DEFAULT_AUDIT_FILTERS,
  readAuditFilters,
  selectedCategory,
  writeAuditFilters,
  type AuditBucket,
  formatDetailValue,
  parseAuditSource,
  readableTarget,
  resultTone,
  type AuditEvent,
} from '../../src/shared/types/audit.ts';

const event = (fields: Partial<AuditEvent>): AuditEvent => ({
  id: 1,
  occurred_at_ms: 0,
  action: 'provider.update',
  target_type: 'provider',
  target_id: 'gemini',
  result: 'success',
  request_id: 'req-1',
  source_summary: '',
  ...fields,
});

test('a category covers every action prefix it names, and nothing that merely starts alike', () => {
  assert.equal(categoryOf('oauth_model_alias.update'), 'credentials');
  assert.equal(categoryOf('oauth_excluded_models.update'), 'credentials');
  assert.equal(categoryOf('oauth_request_scoped_errors.update'), 'credentials');
  assert.equal(categoryOf('auth_file.delete'), 'credentials');
  // The gateway credential a plugin page inherits is the console's own credential read.
  assert.equal(categoryOf('cpa_credential.reveal'), 'credentials');
  assert.equal(categoryOf('model_catalog.refresh'), 'providers');
  assert.equal(categoryOf('auth.login'), 'access');
  assert.equal(categoryOf('capability.usage_aggregate'), 'agent');
  assert.equal(categoryOf('system.maintenance.checkpoint'), 'system');
  assert.equal(categoryOf('apixkey.create'), undefined);
});

/*
 * The trail prints an action's code when the console has no sentence for it, and a dash when it
 * has no category, so a server action added without copy shows up as a raw identifier among
 * translated rows. Every action the server writes as a literal must read as a sentence and sit
 * in a category; the open-ended families (`capability.*`, `system.maintenance.*`) are templates.
 */
const ACTION_CALL = /(?:recordAudit\(\w+, |recordAuditWithoutRequest\(|WithAudit\(\w+, \w+, |writeWarmupAudit\(\w+, |\baudit\(|Action: +|action :?= )"([a-z_]+(?:\.[a-z_]+)+)"/g;

function goSources(directory: string): string[] {
  return readdirSync(directory, { withFileTypes: true }).flatMap((entry) => {
    const full = path.join(directory, entry.name);
    if (entry.isDirectory()) return goSources(full);
    return entry.name.endsWith('.go') && !entry.name.endsWith('_test.go') ? [full] : [];
  });
}

test('every audit action the server records reads as a sentence in a category', () => {
  const internal = fileURLToPath(new URL('../../../../internal', import.meta.url));
  const actions = new Set<string>();
  for (const file of goSources(internal)) {
    for (const [, action] of readFileSync(file, 'utf8').matchAll(ACTION_CALL)) actions.add(action!);
  }
  assert.ok(actions.size > 50, `found only ${actions.size} audit actions; the pattern no longer matches the server`);
  const t = (key: string, values?: Record<string, unknown>) => `${key}${values ? JSON.stringify(values) : ''}`;
  const raw = [...actions].filter((action) => auditActionLabel(action, t) === action);
  const uncategorised = [...actions].filter((action) => categoryOf(action) === undefined);
  assert.deepEqual({ raw, uncategorised }, { raw: [], uncategorised: [] });
});

test('a target is printed only when it names something a reader recognises', () => {
  assert.equal(readableTarget(event({ target_id: 'gemini' })), 'gemini');
  assert.equal(readableTarget(event({ target_id: 'list' })), undefined);
  assert.equal(readableTarget(event({ target_type: 'capability_operation', target_id: 'c4776c6d228a7bf0512d03e9' })), undefined);
  assert.equal(readableTarget(event({ target_id: 'client_key_alias:hmac:abc' })), undefined);
  assert.equal(readableTarget(event({ target_id: '0d1d9ba8837eb3270d1d9ba8837eb327' })), '0d1d9ba8…');
});

test('the source summary splits into its network and its client, the client keeping its spaces', () => {
  assert.deepEqual(parseAuditSource('ip=203.0.113.0/24 ua=Mozilla/5.0 (X11; Linux)'), {
    ip: '203.0.113.0/24',
    userAgent: 'Mozilla/5.0 (X11; Linux)',
  });
  assert.deepEqual(parseAuditSource(''), {});
});

test('an unfinished attempt is a warning and an unknown result carries no verdict', () => {
  assert.equal(resultTone('attempt'), 'warn');
  assert.equal(resultTone('failure'), 'danger');
  assert.equal(resultTone('checked'), 'success');
  assert.equal(resultTone('something-new'), 'neutral');
});

test('filters become the query the server reads, and defaults send nothing', () => {
  assert.equal(auditSearchParams({ categories: [], outcome: 'all', search: '  ', range: 'all' }).toString(), '');
  assert.equal(
    auditSearchParams({ categories: ['api_key', 'client_key'], outcome: 'failed', search: ' gem ', range: 'all' }).toString(),
    'category=api_key%2Cclient_key&outcome=failed&q=gem',
  );
  // A relative range is resolved against the moment of the request.
  assert.equal(
    auditSearchParams({ categories: [], outcome: 'unfinished', search: '', range: '24h' }, 90_000_000).toString(),
    `outcome=unfinished&since_ms=${90_000_000 - 86_400_000}`,
  );
});

test('the page URL round-trips its filters and refuses values it does not know', () => {
  const filters = readAuditFilters(new URLSearchParams('category=keys&outcome=failed&q=%20gem%20&range=7d'));
  assert.deepEqual(filters, { categories: ['api_key', 'client_key'], outcome: 'failed', search: 'gem', range: '7d' });
  assert.equal(writeAuditFilters(filters).toString(), 'category=keys&outcome=failed&q=gem&range=7d');
  assert.equal(selectedCategory(filters), 'keys');
  assert.deepEqual(readAuditFilters(new URLSearchParams('category=api_key&outcome=sideways&range=1y')), DEFAULT_AUDIT_FILTERS);
  assert.equal(writeAuditFilters(DEFAULT_AUDIT_FILTERS).toString(), '');
});

test('each facet counts under the other facet\'s selection, never its own', () => {
  const buckets: AuditBucket[] = [
    { prefix: 'api_key', outcome: 'succeeded', count: 3 },
    { prefix: 'api_key', outcome: 'failed', count: 1 },
    { prefix: 'provider', outcome: 'unfinished', count: 2 },
    { prefix: 'capability', outcome: 'other', count: 4 },
    { prefix: 'unknown', outcome: 'failed', count: 5 },
  ];
  const everything = auditFacets(buckets, DEFAULT_AUDIT_FILTERS);
  assert.equal(everything.total, 15);
  assert.deepEqual(everything.outcomes, { all: 15, succeeded: 3, failed: 6, unfinished: 2 });
  assert.equal(everything.categories.keys, 4);
  assert.equal(everything.categories.agent, 4);

  const keysFailed = auditFacets(buckets, { ...DEFAULT_AUDIT_FILTERS, categories: ['api_key', 'client_key'], outcome: 'failed' });
  assert.deepEqual(keysFailed.outcomes, { all: 4, succeeded: 3, failed: 1, unfinished: 0 });
  assert.equal(keysFailed.categories.keys, 1);
  assert.equal(keysFailed.categories.providers, 0);
  assert.equal(keysFailed.total, 15);
});

test('detail values read as text, and structures as JSON', () => {
  assert.equal(formatDetailValue(['proxy_url', 'priority']), 'proxy_url, priority');
  assert.equal(formatDetailValue({ a: 1 }), '{"a":1}');
  assert.equal(formatDetailValue(null), '—');
  assert.equal(formatDetailValue(false), 'false');
});
