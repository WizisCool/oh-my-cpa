import assert from 'node:assert/strict';
import { test } from 'vitest';

import {
  countLogFacets,
  canPreviewLog,
  DEFAULT_LOG_FILTERS,
  isManagementLine,
  isViewableRequestId,
  logViewerFileName,
  matchesLogFilters,
  MAX_LOG_PATH_FILTERS,
  MAX_LOG_PREVIEW_BYTES,
  parseLogFilters,
  parseLogLine,
  shouldExitLogFullscreen,
  type LogFilters,
} from '../../src/shared/types/logs.ts';

// "Hide management traffic" must hide this console's own polling on either CPA
// generation: a v8 gateway serves its reads on the grouped /v8/management routes.
test('management traffic is recognised on both API generations', () => {
  const line = (path: string) => `[2026-09-27 23:30:48] [00000000] [info ] [gin_logger.go:101] 200 |  1ms | 127.0.0.1 | GET "${path}"`;
  assert.equal(isManagementLine(line('/v0/management/logs?limit=2000')), true);
  assert.equal(isManagementLine(line('/v8/management/observability/logs?limit=2000')), true);
  assert.equal(isManagementLine(line('/v1/responses')), false);
});

const requestLine = (method: string, path: string, status = 200) =>
  parseLogLine(`[2026-09-27 23:30:48] [00000000] [info ] [gin_logger.go:101] ${status} |  1ms | 127.0.0.1 | ${method} "${path}"`);
const startupLine = parseLogLine('[2026-09-27 23:30:00] [--------] [info ] [main.go:10] server started');
const withFilters = (overrides: Partial<LogFilters>): LogFilters => ({ ...DEFAULT_LOG_FILTERS, ...overrides });

test('a long-running gateway request keeps its duration and IPv6 address out of the message', () => {
  const line = parseLogLine('[2026-12-15 11:59:26] [83f21b80] [info] [gin_logger.go:101] 200 | 20m20s | 2001:db8::1 | GET "/v1/responses" | stream closed');
  assert.equal(line.latency, '20m20s');
  assert.equal(line.ip, '2001:db8::1');
  assert.equal(line.message, 'stream closed');

  const bracketed = parseLogLine('[2026-12-15 11:59:26] [83f21b80] [warn] [proxy.go:42] 502 | 12ms | 2001:db8::1]:443/upstream');
  assert.equal(bracketed.ip, undefined);
  assert.equal(bracketed.message, '2001:db8::1]:443/upstream');

  const secondIp = parseLogLine('[2026-12-15 11:59:26] [83f21b80] [info] [gin_logger.go:101] 200 | 1ms | 2001:db8::1 | GET "/v1/responses" | 2001:db8::2 | 5s');
  assert.equal(secondIp.latency, '1ms');
  assert.equal(secondIp.ip, '2001:db8::1');
  assert.equal(secondIp.message, '2001:db8::2 | 5s');

  const secondIpv4 = parseLogLine('[2026-12-15 11:59:26] [83f21b80] [info] [gin_logger.go:101] 200 | 1ms | 127.0.0.1 | GET "/v1/responses" | 10.0.0.2');
  assert.equal(secondIpv4.ip, '127.0.0.1');
  assert.equal(secondIpv4.message, '10.0.0.2');
});

test('a method or path filter keeps only the requests it names', () => {
  const post = requestLine('POST', '/v1/responses?stream=true');
  assert.equal(matchesLogFilters(post, withFilters({ methods: ['POST'] })), true);
  assert.equal(matchesLogFilters(post, withFilters({ methods: ['GET'] })), false);
  // The path is compared without its query string.
  assert.equal(matchesLogFilters(post, withFilters({ paths: ['/v1/responses'] })), true);
  assert.equal(matchesLogFilters(post, withFilters({ paths: ['/v1/models'] })), false);
  // A line that is not a request has neither, so either filter drops it.
  assert.equal(matchesLogFilters(startupLine, withFilters({})), true);
  assert.equal(matchesLogFilters(startupLine, withFilters({ methods: ['POST'] })), false);
  assert.equal(matchesLogFilters(startupLine, withFilters({ paths: ['/v1/responses'] })), false);
});

test('a facet is counted without its own filter and with every other one', () => {
  const lines = [
    requestLine('POST', '/v1/responses'),
    requestLine('POST', '/v1/responses?stream=true', 500),
    requestLine('GET', '/v1/models'),
    requestLine('GET', '/v8/management/config'),
    startupLine,
  ];
  const facets = countLogFacets(lines, withFilters({ methods: ['GET'] }));
  // Management traffic is hidden by default, so its GET is not counted.
  assert.deepEqual(facets.methods, { POST: 2, GET: 1 });
  assert.deepEqual(facets.paths, [{ path: '/v1/models', count: 1 }]);

  const narrowed = countLogFacets(lines, withFilters({ paths: ['/v1/responses'], statusClass: 'server' }));
  assert.deepEqual(narrowed.methods, { POST: 1 });
  assert.deepEqual(narrowed.paths, [{ path: '/v1/responses', count: 1 }]);
});

test('a selected path stays offered when the buffer no longer carries it', () => {
  const facets = countLogFacets([requestLine('GET', '/v1/models')], withFilters({ paths: ['/v1/gone'] }));
  assert.deepEqual(facets.paths, [{ path: '/v1/models', count: 1 }, { path: '/v1/gone', count: 0 }]);
});

test('stored filters are validated and never keep a query string', () => {
  const parsed = parseLogFilters({
    methods: ['POST', 'TRACE', 7, 'GET'],
    paths: ['/v1/models?key=sk-secret', '/v1/models', '', 42, ...Array.from({ length: 40 }, (_unused, position) => `/p/${position}`)],
    wrapLines: 'yes',
  });
  assert.deepEqual(parsed?.methods, ['GET', 'POST']);
  assert.equal(parsed?.paths[0], '/v1/models');
  assert.equal(parsed?.paths.length, MAX_LOG_PATH_FILTERS);
  assert.equal(parsed?.paths.some((path) => path.includes('?')), false);
  assert.equal(parsed?.wrapLines, undefined);
  assert.equal(parseLogFilters({ wrapLines: false })?.wrapLines, false);
  // A preference written before these fields existed reads as "no request filter".
  assert.deepEqual(parseLogFilters({ hideManagement: false }), { ...DEFAULT_LOG_FILTERS, hideManagement: false });
});

test('Escape leaves fullscreen only when nothing inside it claims the key', () => {
  assert.equal(shouldExitLogFullscreen('Escape', false, false), true);
  assert.equal(shouldExitLogFullscreen('Escape', false, true), false);
  assert.equal(shouldExitLogFullscreen('Escape', true, false), false);
  assert.equal(shouldExitLogFullscreen('Enter', false, false), false);
});

// A request refused before a credential was chosen is named only by the id on its log line.
test('the id on a gateway line names the request log it opens', () => {
  const refused = parseLogLine('[2026-10-11 09:18:25] [41dbb9ee] [error] [gin_logger.go:104] 503 |          15ms |      172.19.0.8 | POST    "/v1/messages"');
  assert.equal(refused.requestId, '41dbb9ee');
  assert.equal(isViewableRequestId(refused.requestId), true);
  assert.equal(logViewerFileName({ kind: 'request', requestId: '41dbb9ee' }), 'request-41dbb9ee.log');
  assert.equal(
    logViewerFileName({ kind: 'file', file: { name: 'error-v1-messages-2026-10-11T091825-41dbb9ee.log', size: 1, modified: 0 } }),
    'error-v1-messages-2026-10-11T091825-41dbb9ee.log',
  );
  assert.equal(logViewerFileName({ kind: 'usageEvent', eventId: 42, requestId: '41dbb9ee' }), 'request-41dbb9ee.log');
  assert.equal(logViewerFileName({ kind: 'usageEvent', eventId: 42, requestId: '../unsafe/id' }), 'request-unsafe-id.log');
  // A line outside any request carries CPA's placeholder, which is not an id at all.
  assert.equal(isViewableRequestId(startupLine.requestId), false);
  // Only a plain token is offered: the server resolves the id as a filename suffix.
  for (const id of ['', '../etc', 'a/b', 'a.log', '-leading', 'a b', 'x'.repeat(129)]) {
    assert.equal(isViewableRequestId(id), false, id);
  }
  assert.equal(isViewableRequestId('01a129f7-2024-7074-8b8c-1ceb0ec5e76b'), true);
});

test('a log is drawn in the page up to the preview limit and offered as a download past it', () => {
  assert.equal(canPreviewLog(0), true);
  assert.equal(canPreviewLog(MAX_LOG_PREVIEW_BYTES), true);
  assert.equal(canPreviewLog(MAX_LOG_PREVIEW_BYTES + 1), false);
});
