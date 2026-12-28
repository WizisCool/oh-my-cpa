/**
 * The demonstration's replays, asserted without a browser.
 *
 * A replay stands where a model request does, so what it has to get right is the contract the
 * console reads: the events fold into exactly the turn the run then stores, a message with no
 * recording is refused before it is accepted, and nothing in a recording is a fixed date. A
 * browser probe shows the page drawing a replay; this suite proves what it is drawing.
 */
import assert from 'node:assert/strict';
import { afterEach, describe, test } from 'vitest';
import { applyAgentEvent, EMPTY_FRAME } from '../../src/features/agent/conversation/runReducer.ts';
import type { AgentRunRequest } from '../../src/features/agent/conversation/protocol.ts';
import { DEMO_REPLAY_ONLY, replayAgentRun } from '../../src/features/demo/agentReplay.ts';
import agentRecording from '../../src/features/demo/agentRecording.json' with { type: 'json' };
import { programOf } from '../../src/features/agent/conversation/openui/program.ts';
import { chunkText, recordingLanguage } from '../../src/features/demo/pacing.ts';
import { replayPlaygroundChat } from '../../src/features/demo/playgroundReplay.ts';
import playgroundRecording from '../../src/features/demo/playgroundRecording.json' with { type: 'json' };
import { resolveRecording } from '../../src/features/demo/recordingTemplate.ts';
import {
  buildSandboxIdentityArchive,
  countDemoSandboxChanges,
  interceptDemoRequest,
  resetDemoSandbox,
  subscribeDemoSandbox,
  type DemoSandboxState,
} from '../../src/features/demo/sandbox.ts';
import { readDemoConversation, resetDemoConversation, writeDemoQuestion } from '../../src/features/demo/session.ts';
import { applyEvent } from '../../src/features/playground/state.ts';
import type { ChatRequest, StreamEvent, Turn } from '../../src/features/playground/state.ts';
import { canonicalDisplayProviderKey } from '../../src/shared/types/credentialIdentity.ts';
import type { ManagementAuthFilesResponse } from '../../src/shared/types/managementAuthFile.ts';
import { runTestResetters } from '../../src/shared/utils/testReset.ts';

const instant = async () => {};
const QUESTION = agentRecording.turn.user;

function runRequest(content: string, language = 'zh'): AgentRunRequest {
  return {
    threadId: 'thread-1',
    runId: 'run-1',
    message: { id: 'message-1', content },
    tools: [],
    language,
    forwardedProps: { revision: 0, model: 'demo-model', client_key_fingerprint: 'hmac:demo' },
  };
}

async function fold(request: AgentRunRequest) {
  let frame = EMPTY_FRAME;
  const types: string[] = [];
  for await (const event of replayAgentRun(request, new AbortController().signal, instant)) {
    types.push(event.type);
    frame = applyAgentEvent(frame, event);
  }
  return { frame, types };
}

test('a replayed run folds into the turn it then stores', async () => {
  const { frame, types } = await fold(runRequest(QUESTION.zh));
  assert.equal(frame.isAccepted, true);
  assert.equal(frame.isFinished, true);
  assert.equal(frame.errorCode, '');
  const stored = frame.snapshot?.turns.at(-1);
  assert.ok(stored, 'the run reports the conversation it ended with');
  // The live transcript is replaced by the stored turn when the run ends; equal parts are
  // what keeps anything on screen from moving at that moment.
  assert.deepEqual(frame.parts, stored.parts);
  assert.deepEqual(frame.traces, stored.traces);
  assert.equal(frame.turnId, stored.id);
  assert.equal(stored.user, QUESTION.zh);
  assert.equal(stored.traces.length, stored.calls);
  assert.equal(types.filter(type => type === 'STEP_STARTED').length, stored.rounds);
  assert.equal(types.at(-1), 'RUN_FINISHED');
  assert.deepEqual(readDemoConversation(), frame.snapshot);
});

test('a generated interface arrives as a draft before it settles', async () => {
  const drafts: string[] = [];
  let frame = EMPTY_FRAME;
  for await (const event of replayAgentRun(runRequest(QUESTION.en, 'en'), new AbortController().signal, instant)) {
    frame = applyAgentEvent(frame, event);
    const display = frame.traces.find(trace => trace.name === 'present_openui');
    if (display?.result.status === 'running') drafts.push(display.arguments ?? '');
  }
  assert.ok(drafts.length > 10, 'the program is written over many frames');
  // The program is readable from the argument stream, which is what draws it while it is written.
  assert.ok(drafts.some(draft => /^root = Card\(/.test(programOf(draft))), 'a program is drawn before its call ends');
  assert.match(programOf(frame.traces.find(trace => trace.name === 'present_openui')?.arguments), /^root = Card\([\s\S]*KpiGrid/);
});

test('a message with no recording is refused before it is accepted', async () => {
  const before = readDemoConversation();
  const { frame, types } = await fold(runRequest('What is my quota?'));
  assert.deepEqual(types, ['RUN_ERROR']);
  assert.equal(frame.isAccepted, false);
  assert.equal(frame.errorCode, DEMO_REPLAY_ONLY);
  assert.equal(readDemoConversation(), before);
});

test('the question is accepted as the page offers it in a third reading language', async () => {
  const offered = 'Kira permintaan dan kadar kegagalan setiap hari bagi 7 hari terakhir.';
  assert.equal((await fold(runRequest(offered, 'ms'))).frame.errorCode, DEMO_REPLAY_ONLY);
  writeDemoQuestion(offered);
  const { frame } = await fold(runRequest(offered, 'ms'));
  assert.equal(frame.errorCode, '');
  // A reader in a language the recording is not written in reads the English answer.
  assert.match(programOf(frame.snapshot?.turns.at(-1)?.traces.at(-1)?.arguments), /failure rate/);
  writeDemoQuestion('');
});

test('a second replay continues the conversation and a reset empties it', async () => {
  await fold(runRequest(QUESTION.zh));
  const current = readDemoConversation();
  assert.ok(current);
  const { frame } = await fold(runRequest(QUESTION.zh));
  assert.equal(frame.snapshot?.turns.length, current.turns.length + 1);
  assert.equal(frame.snapshot?.revision, current.revision + 1);
  const reset = resetDemoConversation(frame.snapshot!);
  assert.deepEqual(reset.turns, []);
  assert.equal(reset.revision, frame.snapshot!.revision + 1);
  assert.equal(readDemoConversation(), reset);
});

test('a stopped replay ends as a cancelled request does', async () => {
  const controller = new AbortController();
  const abortingPace = async () => {
    controller.abort();
    throw new DOMException('Aborted', 'AbortError');
  };
  await assert.rejects(async () => {
    for await (const _event of replayAgentRun(runRequest(QUESTION.zh), controller.signal, abortingPace)) { /* drained */ }
  }, { name: 'AbortError' });
});

test('a recording is measured from the moment it is replayed', () => {
  const anchorMS = Date.UTC(2031, 0, 3, 9, 5, 0);
  for (const language of ['zh', 'en'] as const) {
    const resolved = JSON.stringify(resolveRecording(agentRecording.turn, anchorMS, language));
    assert.doesNotMatch(resolved, /\{\{/, 'every placeholder resolves');
    assert.match(resolved, /2030-12-27/, 'the window opens seven days before the anchor');
    assert.match(resolved, /2031-01-03/);
    assert.match(resolved, /09:05/);
  }
  // The window an answer names is the window it was asked about: the card states it in the reader's language.
  const zh = resolveRecording<{ traces: { arguments: { ui: string } }[] }>(agentRecording.turn, anchorMS, 'zh');
  assert.match(zh.traces.at(-1)!.arguments.ui, /2030 年 12 月 27 日 09:05 – 1 月 3 日 09:05/);
  const en = resolveRecording<{ traces: { arguments: { ui: string } }[] }>(agentRecording.turn, anchorMS, 'en');
  assert.match(en.traces.at(-1)!.arguments.ui, /From Dec 27, 2030 09:05 to Jan 3 09:05/);
  // Fields that hold instants are numbers on the wire, not digits in a string.
  const call = resolveRecording<{ traces: { arguments: { from_ms: unknown; to_ms: unknown } }[] }>(agentRecording.turn, anchorMS, 'en').traces[0];
  assert.equal(call.arguments.to_ms, anchorMS);
  assert.equal(call.arguments.from_ms, anchorMS - 7 * 24 * 3_600_000);
});

test('the recorded figures agree with each other', () => {
  // The demonstration cannot read rows it did not receive, so its program carries them; the card
  // derives every figure from them rather than restating a number nobody checked.
  const uiByLang = agentRecording.turn.traces.at(-1)!.arguments.ui!;
  const rows = [...uiByLang.en.matchAll(/\{day: "[^"]+", requests: (\d+), failures: (\d+), failure_rate: ([\d.]+)\}/g)]
    .map(([, requests, failures, rate]) => ({ requests: Number(requests), failures: Number(failures), rate: Number(rate) }));
  assert.equal(rows.length, 8, 'one row per day of the window');
  const requests = rows.reduce((sum, row) => sum + row.requests, 0);
  const failures = rows.reduce((sum, row) => sum + row.failures, 0);
  assert.equal(requests, 1632);
  assert.equal(failures, 88);
  for (const row of rows) assert.equal(row.rate, Math.round(1e4 * row.failures / row.requests) / 1e4);
  for (const language of ['zh', 'en'] as const) {
    const program = uiByLang[language];
    assert.ok(program.includes('@Sum(rows.requests)'), `${language}: the total is read from the rows`);
    assert.ok(program.includes('@Round(100 * @Sum(rows.failures) / @Sum(rows.requests), 1)'), `${language}: the rate is read from the rows`);
  }
});

test('text is cut on whole characters', () => {
  assert.deepEqual(chunkText('a😀b中', 2), ['a😀', 'b中']);
  assert.equal(recordingLanguage('zh-Hant'), 'zh');
  assert.equal(recordingLanguage('ms'), 'en');
  assert.equal(recordingLanguage(undefined), 'en');
});

test('a replayed Playground answer folds into a finished turn', async () => {
  const request = { model: 'demo-model', client_key_fingerprint: 'hmac:demo', messages: [] } as unknown as ChatRequest;
  for (const language of ['zh', 'en'] as const) {
    let turn = { id: 'turn-1', request, keyLabel: '', user: { role: 'user', content: [] }, reply: '', status: 'running', startedAt: Date.now(), events: [], eventBytes: 0, isTruncated: false } as unknown as Turn;
    const events: StreamEvent[] = [];
    await replayPlaygroundChat(request, new AbortController().signal, event => {
      events.push(event);
      turn = applyEvent(turn, event);
    }, language, instant);
    assert.equal(turn.status, 'success');
    assert.equal(turn.reply, playgroundRecording.reply[language]);
    assert.equal(turn.thought, playgroundRecording.thought);
    assert.deepEqual(turn.usage, playgroundRecording.usage);
    assert.equal(events[0].type, 'meta');
    assert.equal(events[0].model, 'demo-model');
    assert.equal(events.at(-1)?.type, 'done');
  }
});

test('demo sandbox isolates provider, api key, routing, and reset state', async () => {
  resetDemoSandbox();
  try {
    assert.equal(countDemoSandboxChanges(), 0);

  const baselineFixtures: Record<string, unknown> = {
    '/management/api-keys?include_keys=true': {
      keys: [{ key: 'sk-omc-baseline-1234', fingerprint: 'fp-1', usage_fingerprint: 'ufp-1' }],
      total: 1,
    },
    '/management/providers?include_keys=true': {
      providers: [
        {
          id: 'openai-compatibility-0',
          family: 'openai-compatibility',
          name: 'DeepSeek Direct',
          upstream_name: 'DeepSeek Direct',
          base_url: 'https://api.deepseek.com/v1',
          disabled: false,
          priority: 1,
          models: ['deepseek-v4.1-flash-1017'],
          model_entries: [{ name: 'deepseek-v4.1-flash-1017', alias: 'deepseek-flash' }],
          api_key_entries: [{ id: 'k-0', api_key: 'sk-ds-demo', mask: 'sk-ds•••demo' }],
        },
      ],
      total: 1,
    },
    '/management/auth-files': {
      files: [
        {
          name: 'antigravity-studio.json',
          auth_index: 'auth-antigravity-01',
          type: 'antigravity',
          provider: 'antigravity',
          disabled: false,
          unavailable: false,
          runtime_only: false,
          success: 120,
          failed: 1,
          priority: 10,
          weight: 5,
          models: [{ id: 'gemini-4-hydrogen', display_name: 'Gemini 4 Hydrogen' }],
        },
      ],
    },
    '/management/routing': {
      revision: 'rev-1',
      settings: {
        strategy: 'priority',
        session_affinity: true,
        session_affinity_ttl: 300,
        request_retry: 2,
        max_retry_credentials: 2,
        max_retry_interval: 10,
        disable_cooling: false,
        transient_error_cooldown_seconds: 60,
        cooldown_status_code: 0,
      },
      tiers: [
        {
          priority: 10,
          members: [{ key: 'credential:antigravity-studio.json', kind: 'credential', label: 'Antigravity Ultra', priority: 10, weights: [] }],
        },
      ],
    },
    '/management/model-square': {
      models: [{ id: 'deepseek-flash', call_point: 'deepseek-flash', vision: 'unknown' }],
      routes: [{ provider_id: 'openai-compatibility-0', upstream_model: 'deepseek-v4.1-flash-1017', call_point: 'deepseek-flash' }],
    },
    '/preferences': { preferences: {}, time_zone: { server_timezone: 'UTC' } },
    '/management/audit/events': { events: [], next_cursor: '' },
    '/management/config': { scalars: {}, supported_keys: [], revision: 'demo-rev-1', safe_yaml: 'server:\n  port: 8317\n' },
    '/management/config/source': { yaml: 'server:\n  port: 8317\n', revision: 'demo-rev-1', size_bytes: 20 },
    '/management/config/backups': { backups: [], settings: { retention: 10 } },
  };

  const fetchBaseline = async (path: string) => {
    const body = baselineFixtures[path] ?? baselineFixtures[path.split('?')[0]];
    if (!body) return new Response(JSON.stringify({ error: 'not found' }), { status: 404 });
    return new Response(JSON.stringify(body), { status: 200, headers: { 'Content-Type': 'application/json' } });
  };

  // Create API key & verify readback excludes raw secret
  const submittedSecretKey = 'demo-test-caller-key-123';
  const createKeyRes = await interceptDemoRequest(
    '/management/api-keys',
    { method: 'POST', body: JSON.stringify({ key: submittedSecretKey }) },
    fetchBaseline,
  );
  assert.ok(createKeyRes && createKeyRes.status === 200);
  const keysAfterRes = await interceptDemoRequest('/management/api-keys?include_keys=true', { method: 'GET' }, fetchBaseline);
  const keysAfter = (await keysAfterRes!.json()) as { keys: Array<{ key: string }> };
  assert.equal(keysAfter.keys.length, 2);
  assert.ok(!keysAfter.keys.some((k) => k.key === submittedSecretKey), 'sandbox must never retain submitted raw caller keys');

  // Create provider and verify Model Square automatically picks up its model
  const createProvRes = await interceptDemoRequest(
    '/management/providers',
    {
      method: 'POST',
      body: JSON.stringify({
        family: 'openai-compatibility',
        name: 'Antigravity Edge Mirror',
        base_url: 'https://antigravity.example/v1',
        priority: 3,
        disabled: false,
        keys: [{ api_key: 'demo-test-provider-key-1' }],
        model_entries: [{ name: 'gemini-4-hydrogen', alias: 'g4-hydrogen-edge' }],
      }),
    },
    fetchBaseline,
  );
  assert.ok(createProvRes && createProvRes.status === 200);
  const createdProvPayload = (await createProvRes!.json()) as { id: string };

  // Deleting the highest-numbered provider and creating another must not reuse the deleted ID
  const deleteProvRes = await interceptDemoRequest(
    `/management/providers/${encodeURIComponent(createdProvPayload.id)}`,
    { method: 'DELETE' },
    fetchBaseline,
  );
  assert.ok(deleteProvRes && deleteProvRes.status === 200);
  const recreateProvRes = await interceptDemoRequest(
    '/management/providers',
    {
      method: 'POST',
      body: JSON.stringify({
        family: 'openai-compatibility',
        name: 'Antigravity Edge Mirror 2',
        base_url: 'https://antigravity.example/v1',
        priority: 3,
        disabled: false,
        keys: [{ api_key: 'demo-test-provider-key-2' }],
        model_entries: [{ name: 'gemini-4-hydrogen', alias: 'g4-hydrogen-edge' }],
      }),
    },
    fetchBaseline,
  );
  assert.ok(recreateProvRes && recreateProvRes.status === 200);
  const recreatedProvPayload = (await recreateProvRes!.json()) as { id: string };
  assert.notEqual(recreatedProvPayload.id, createdProvPayload.id);

  // Verify submitted provider secrets (including active recreated provider) are masked and never retained verbatim
  const providersAfterRes = await interceptDemoRequest('/management/providers?include_keys=true', { method: 'GET' }, fetchBaseline);
  const providersAfterText = await providersAfterRes!.text();
  assert.ok(!providersAfterText.includes('demo-test-provider-key-1') && !providersAfterText.includes('demo-test-provider-key-2'));

  // Proxy URL userinfo is redacted
  const proxyRes = await interceptDemoRequest(
    '/management/outbound-proxy',
    { method: 'PUT', body: JSON.stringify({ mode: 'proxy', url: 'http://demo-user:demo-pass@proxy.local:7890', no_proxy: '' }) },
    fetchBaseline,
  );
  assert.ok(proxyRes && proxyRes.status === 200);
  const proxyJson = (await proxyRes!.json()) as { address: string; has_credentials: boolean };
  assert.equal(proxyJson.address, 'http://••••@proxy.local:7890');
  assert.equal(proxyJson.has_credentials, true);

  // Custom icons accept bare base64 PNG and reject spoofed RIFF non-WebP
  const pngBase64 = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=';
  const iconOk = await interceptDemoRequest(
    '/custom-icons',
    { method: 'POST', body: JSON.stringify({ name: 'test-png', data: pngBase64 }) },
    fetchBaseline,
  );
  assert.ok(iconOk && iconOk.status === 200);
  const createdIcon = (await iconOk!.json()) as { id: string };
  await interceptDemoRequest(
    '/preferences/model_icons',
    { method: 'PUT', body: JSON.stringify({ 'gpt-5': `custom:${createdIcon.id}`, 'claude-3-7': 'Claude' }) },
    fetchBaseline,
  );
  const iconDeleted = await interceptDemoRequest(`/custom-icons/${createdIcon.id}`, { method: 'DELETE' }, fetchBaseline);
  assert.ok(iconDeleted && iconDeleted.status === 200);
  const prefsAfterIconDelete = await interceptDemoRequest('/preferences', { method: 'GET' }, fetchBaseline);
  const prefsAfterIconJson = (await prefsAfterIconDelete!.json()) as { preferences?: { model_icons?: Record<string, string> } };
  assert.deepEqual(prefsAfterIconJson.preferences?.model_icons, { 'claude-3-7': 'Claude' });
  const riffWavBase64 = 'UklGRiQAAABXQVZFZm10IBAAAAABAAEAQB8AAEAfAAABAAgAZGF0YQAAAAA=';
  const iconBad = await interceptDemoRequest(
    '/custom-icons',
    { method: 'POST', body: JSON.stringify({ name: 'bad-riff', data: riffWavBase64 }) },
    fetchBaseline,
  );
  assert.ok(iconBad && iconBad.status === 400);

  // OAuth callback accepts matching waiting state once and rejects duplicate/stale callbacks
  const oauthStart = await interceptDemoRequest(
    '/management/oauth/start',
    { method: 'POST', body: JSON.stringify({ provider: 'codex' }) },
    fetchBaseline,
  );
  const started = (await oauthStart!.json()) as { state: string };
  const cbUrl = `http://localhost:1455/auth/callback?code=ok&state=${encodeURIComponent(started.state)}`;
  const cbFirst = await interceptDemoRequest(
    '/management/oauth/callback',
    { method: 'POST', body: JSON.stringify({ provider: 'codex', redirect_url: cbUrl }) },
    fetchBaseline,
  );
  assert.ok(cbFirst && cbFirst.status === 200);
  const cbDuplicate = await interceptDemoRequest(
    '/management/oauth/callback',
    { method: 'POST', body: JSON.stringify({ provider: 'codex', redirect_url: cbUrl }) },
    fetchBaseline,
  );
  assert.ok(cbDuplicate && cbDuplicate.status === 409);

  // Device-flow targeted recovery (e.g. Copilot) persists recovered state and audit trail
  const realDateNow = Date.now;
  let sandboxSavedCount = 0;
  const unsubscribe = subscribeDemoSandbox(() => { sandboxSavedCount += 1; });
  try {
    const startTime = realDateNow();
    Date.now = () => startTime;
    const copilotStart = await interceptDemoRequest(
      '/management/oauth/start',
      { method: 'POST', body: JSON.stringify({ provider: 'copilot', name: 'copilot-work.json', auth_index: 'auth-copilot-01', verify: true }) },
      fetchBaseline,
    );
    const copilotStarted = (await copilotStart!.json()) as { state: string; flow?: string; user_code?: string };
    assert.equal(copilotStarted.flow, 'device');
    assert.ok(copilotStarted.user_code);
    Date.now = () => startTime + 2500;
    const copilotStatus = await interceptDemoRequest(
      `/management/oauth/status?state=${encodeURIComponent(copilotStarted.state)}`,
      { method: 'GET' },
      fetchBaseline,
    );
    assert.equal(((await copilotStatus!.json()) as { status: string }).status, 'success');
    assert.equal(sandboxSavedCount, 1, 'device recovery completion must persist sandbox state via saveState');
  } finally {
    Date.now = realDateNow;
    unsubscribe();
  }

  // Google AI Ultra config patch redacts client-secret in demo sandbox storage and starts a redirect flow
  const ultraPatch = await interceptDemoRequest(
    '/management/config',
    {
      method: 'PATCH',
      body: JSON.stringify({
        changes: [
          { path: ['oauth', 'providers', 'google-ultra', 'client-id'], value: 'demo-ultra-id' },
          { path: ['oauth', 'providers', 'google-ultra', 'client-secret'], value: 'demo-ultra-raw-secret' },
          { path: ['oauth', 'providers', 'google-ultra', 'client-version'], value: '1.0.0' },
        ],
      }),
    },
    fetchBaseline,
  );
  assert.ok(ultraPatch && ultraPatch.status === 200);
  const ultraPatchBody = (await ultraPatch.json()) as { safe_yaml: string };
  assert.ok(!ultraPatchBody.safe_yaml.includes('demo-ultra-raw-secret'), 'sandbox must never retain raw google-ultra client-secret');
  assert.ok(ultraPatchBody.safe_yaml.includes('__OMCPA_UNCHANGED__'));
  const ultraSourceRes = await interceptDemoRequest('/management/config/source', { method: 'GET' }, fetchBaseline);
  assert.ok(ultraSourceRes && ultraSourceRes.status === 200);
  const ultraSourceText = await ultraSourceRes.text();
  assert.ok(!ultraSourceText.includes('demo-ultra-raw-secret'), 'stored config source must never retain raw google-ultra client-secret');
  assert.ok(ultraSourceText.includes('__OMCPA_UNCHANGED__'));
  const ultraStart = await interceptDemoRequest(
    '/management/oauth/start',
    { method: 'POST', body: JSON.stringify({ provider: 'google-ultra' }) },
    fetchBaseline,
  );
  const ultraStarted = (await ultraStart!.json()) as { state: string; flow?: string; user_code?: string };
  assert.equal(ultraStarted.flow, 'redirect');
  assert.equal(ultraStarted.user_code, undefined);

  // Auth JSON upload & Vertex import are intercepted locally with zero secret retention
  const authUploadRes = await interceptDemoRequest(
    '/management/auth-files?name=custom-oauth.json',
    { method: 'POST', body: JSON.stringify({ provider: 'codex', access_token: 'demo-test-tok', refresh_token: 'demo-test-ref' }) },
    fetchBaseline,
  );
  assert.ok(authUploadRes && authUploadRes.status === 200);
  const vertexImportRes = await interceptDemoRequest(
    '/management/auth-files/vertex-import?location=us-central1',
    { method: 'POST', body: JSON.stringify({ project_id: 'demo-proj', client_email: 'sa@demo-proj.iam.gserviceaccount.com', private_key: 'demo-test-pk-body' }) },
    fetchBaseline,
  );
  assert.ok(vertexImportRes && vertexImportRes.status === 200);
  const authListRes = await interceptDemoRequest('/management/auth-files', { method: 'GET' }, fetchBaseline);
  const authListText = await authListRes!.text();
  assert.ok(!authListText.includes('demo-test-tok') && !authListText.includes('demo-test-pk-body'));
  const { files } = JSON.parse(authListText) as ManagementAuthFilesResponse;
  const connected = files.find((file) => file.name.startsWith('codex-sandbox-'));
  assert.ok(connected);
  assert.equal(canonicalDisplayProviderKey(connected), 'codex');

  baselineFixtures['/management/auth-files/safe-fields'] = {
    name: 'antigravity-studio.json', priority: 10, header_names: ['X-Keep', 'X-Remove'],
  };
  const headerRes = await interceptDemoRequest(
    '/management/auth-files/fields',
    { method: 'PATCH', body: JSON.stringify({
      name: 'antigravity-studio.json', headers: { 'X-Remove': '', 'X-Route': 'private-route' },
      proxy_url: 'socks5h://demo:private-pass@proxy.example.test:1080?token=private-query',
    }) },
    fetchBaseline,
  );
  const headerReadback = await headerRes!.json() as { fields: { priority: number; header_names: string[]; proxy_url: string } };
  assert.deepEqual(headerReadback.fields.header_names, ['X-Keep', 'X-Route']);
  assert.equal(headerReadback.fields.priority, 10);
  assert.equal(headerReadback.fields.proxy_url, 'socks5h://%5Bredacted%5D@proxy.example.test:1080');
  assert.ok(!JSON.stringify(headerReadback).includes('private-route'));

  // Database backup automation strips passphrases/options and export job has kind=export & state=ready
  const autoSaveRes = await interceptDemoRequest(
    '/management/system/database-backup-automation',
    {
      method: 'PUT',
      body: JSON.stringify({
        enabled: true,
        daily_at_minute: 120,
        keep_local: 7,
        keep_remote: 14,
        passphrase: 'demo-test-passphrase',
        destinations: [{ id: 'd1', name: 'S3', provider: 's3', root: 'bucket', options: { secret_key: 'demo-test-s3-opt' } }],
      }),
    },
    fetchBaseline,
  );
  assert.ok(autoSaveRes && autoSaveRes.status === 200);
  const autoSavedText = await autoSaveRes!.text();
  assert.ok(!autoSavedText.includes('demo-test-passphrase') && !autoSavedText.includes('demo-test-s3-opt'));

  const exportRes = await interceptDemoRequest(
    '/management/system/database-backups',
    { method: 'POST', body: JSON.stringify({ passphrase: 'export-passphrase' }) },
    fetchBaseline,
  );
  assert.ok(exportRes && exportRes.status === 200);
  const exportJob = (await exportRes!.json()) as { id: string; kind: string; state: string };
  assert.equal(exportJob.kind, 'export');
  assert.equal(exportJob.state, 'ready');
  const exportDownloadRes = await interceptDemoRequest(
    `/management/system/database-backups/${encodeURIComponent(exportJob.id)}/download`,
    { method: 'GET' },
    fetchBaseline,
  );
  assert.ok(exportDownloadRes && exportDownloadRes.status === 200);

  const squareRes = await interceptDemoRequest('/management/model-square', { method: 'GET' }, fetchBaseline);
  const square = (await squareRes!.json()) as { models: Array<{ call_point: string }> };
  assert.ok(square.models.some((m) => m.call_point === 'g4-hydrogen-edge'));

  // Audit trail captures sandbox actions
  const auditRes = await interceptDemoRequest('/management/audit/events', { method: 'GET' }, fetchBaseline);
  const audit = (await auditRes!.json()) as { events: Array<{ action: string }> };
  assert.ok(audit.events.some((e) => e.action === 'provider.create'));
  assert.ok(audit.events.some((e) => e.action === 'oauth.recover_sandbox'));
  assert.ok(countDemoSandboxChanges() >= 2);

    const pendingSave = interceptDemoRequest(
      '/management/auth-files/fields',
      { method: 'PATCH', body: JSON.stringify({ name: 'antigravity-studio.json', priority: 3 }) },
      fetchBaseline,
    );
    resetDemoSandbox();
    assert.equal((await pendingSave)?.status, 409);
    assert.equal(countDemoSandboxChanges(), 0);
    const keysResetRes = await interceptDemoRequest('/management/api-keys?include_keys=true', { method: 'GET' }, fetchBaseline);
    const keysReset = (await keysResetRes!.json()) as { keys: Array<{ key: string }> };
    assert.equal(keysReset.keys.length, 1);
  } finally {
    resetDemoSandbox();
  }
});

test('sandbox archive marks conflicting deleted baseline providers ambiguous without persisted snapshots', () => {
  const emptyState: DemoSandboxState = {
    version: 1,
    revisionSeq: 1,
    preferences: {},
    apiKeys: { aliasesByFingerprint: {} },
    providers: {
      byId: {},
      deletedIds: ['openai-compat-0', 'openai-compat-1'],
      statusOverrides: {},
      nameOverrides: {},
    },
    config: { backupYamlById: {} },
    authFiles: {
      created: [],
      deletedNames: [],
      statusOverrides: {},
      displayNameOverrides: {},
      safeFieldsOverrides: {},
      recoveredNames: {},
      siwcOverrides: {},
    },
    routing: { settingsOverrides: {}, memberOverrides: {} },
    plugins: { enabledOverrides: {}, deletedIds: [], installed: [], configs: {} },
    pricing: { modelOverrides: {}, channelModelOverrides: {}, dismissedCandidates: {}, channelOverrides: {} },
    quota: { clearedCooldowns: {}, refreshedAt: {}, resetAt: {}, redeemedCredits: {}, warmupRunsAdded: [] },
    customIcons: { created: [], updated: {}, deletedIds: [], dataUrls: {} },
    fonts: { deletedIds: [] },
    system: {},
    auditTrail: [],
    extraLogLines: [],
  };

  const provBase = {
    total: 2,
    providers: [
      {
        id: 'openai-compat-0',
        family: 'openai-compatibility',
        name: 'Relay',
        upstream_name: 'relay',
        protocol: 'OpenAI Chat Completions',
        base_url: 'https://relay-alpha.example/v1',
        auth_indexes: ['idx-shared'],
        disabled: false,
        key_configured: true,
        api_key: 'sk-alpha-1111',
        proxy_configured: false,
      },
      {
        id: 'openai-compat-1',
        family: 'openai-compatibility',
        name: 'Relay',
        upstream_name: 'relay',
        protocol: 'OpenAI Chat Completions',
        base_url: 'https://relay-beta.example/v1',
        auth_indexes: ['idx-shared'],
        disabled: false,
        key_configured: true,
        api_key: 'sk-beta-2222',
        proxy_configured: false,
      },
    ],
  };

  const conflictArchive = buildSandboxIdentityArchive(undefined, provBase, undefined, emptyState, {});
  assert.equal(conflictArchive.archivedProviders.length, 1);
  assert.equal(conflictArchive.archivedProviders[0].provider_key, 'openai-compatible-relay');
  assert.equal(conflictArchive.archivedProviders[0].is_ambiguous, true);
  assert.equal(conflictArchive.archivedCredentials.length, 1);
  assert.equal(conflictArchive.archivedCredentials[0].auth_index, 'idx-shared');
  assert.equal(conflictArchive.archivedCredentials[0].is_ambiguous, true);

  // Single renamed baseline provider matching baseDir immutable claim retains its sandbox name without false ambiguity.
  const singleRenamedState: DemoSandboxState = {
    ...emptyState,
    providers: {
      ...emptyState.providers,
      deletedIds: ['openai-compat-0'],
      nameOverrides: { 'openai-compat-0': 'Relay Custom' },
    },
  };
  const baseDir = {
    providers: [],
    credentials: [],
    plugins: [],
    provider_icons: {},
    archived_credentials: [],
    archived_providers: [
      {
        provider_key: 'openai-compatible-relay',
        kind: 'ai_provider' as const,
        name: 'Relay',
        upstream_name: 'relay',
        family: 'openai-compatibility',
        base_url: 'https://relay-alpha.example/v1',
      },
    ],
    catalog_status: { providers_known: true, credentials_known: true, plugins_known: true },
  };
  const singleArchive = buildSandboxIdentityArchive(
    baseDir,
    { total: 1, providers: [provBase.providers[0]] },
    undefined,
    singleRenamedState,
    {},
  );
  assert.equal(singleArchive.archivedProviders.length, 1);
  assert.equal(singleArchive.archivedProviders[0].name, 'Relay Custom');
  assert.ok(!singleArchive.archivedProviders[0].is_ambiguous);
});

describe('sandbox verify cooldown behavior', () => {
  afterEach(() => {
    resetDemoSandbox();
  });

  test('sandbox verify releases credential cooldown, recomputes quota summary, and preserves force cooldowns', async () => {
  resetDemoSandbox();
  const nowMS = Date.now();
  const modelRecoverMS = nowMS + 10_000;
  const modelRetryMS = nowMS + 30_000;
  const futureMS = nowMS + 60_000;
  const windowResetMS = nowMS + 120_000;
  let rebaseDeltaMS = 0;
  let activeQuotaDeadlineMS = futureMS;
  let activeQuotaReason = 'credential_quota';
  let quotaErrText = '401 unauthorized';
  let failAuthBaseline = false;

  const baselineAuthFiles = {
    total: 3,
    files: [
      {
        name: 'codex-quota.json',
        auth_index: 'idx-quota',
        type: 'codex',
        provider: 'codex',
        status: 'error',
        disabled: false,
        unavailable: true,
      },
      {
        name: 'codex-force.json',
        auth_index: 'idx-force',
        type: 'codex',
        provider: 'codex',
        status: 'error',
        disabled: false,
        unavailable: true,
        last_refresh: '2026-10-01T00:00:00Z',
      },
      {
        name: 'codex-err.json',
        auth_index: 'idx-err',
        type: 'codex',
        provider: 'codex',
        status: 'error',
        disabled: false,
        unavailable: true,
      },
    ],
  };
  const buildBaselineQuota = () => ({
    summary: {
      total_credentials: 3,
      healthy_count: 0,
      warning_count: 0,
      exhausted_count: 0,
      cooldown_count: 3,
      attention_count: 3,
      soonest_recovery_ms: futureMS,
    },
    total: 3,
    quotas: [
      {
        auth_index: 'idx-quota',
        name: 'codex-quota.json',
        type: 'codex',
        provider: 'codex',
        disabled: false,
        status: 'cooldown',
        observed_at_ms: nowMS - 10_000 + rebaseDeltaMS,
        windows: [{ key: '5h', label: '5h', used_percent: 10, remaining_percent: 90, reset_at_ms: windowResetMS + rebaseDeltaMS }],
        active_cooldown: {
          is_active: true,
          reason: activeQuotaReason,
          recover_at_ms: activeQuotaDeadlineMS + rebaseDeltaMS,
          correlated_at_ms: nowMS - 5_000 + rebaseDeltaMS,
        },
        model_cooldowns: [
          { is_active: true, reason: 'quota', model: 'gpt-5-pro', recover_at_ms: modelRecoverMS + rebaseDeltaMS, retry_at_ms: modelRetryMS + rebaseDeltaMS },
        ],
        recommendation: { status: 'cooldown', priority: 'high', action: 'clear_cooldown', reason: activeQuotaReason },
        capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: false, auto_pause_supported: true },
        quota_exceeded: true,
        quota_reason: activeQuotaReason,
        next_recover_at_ms: activeQuotaDeadlineMS + rebaseDeltaMS,
      },
      {
        auth_index: 'idx-force',
        name: 'codex-force.json',
        type: 'codex',
        provider: 'codex',
        disabled: false,
        status: 'cooldown',
        observed_at_ms: nowMS - 10_000 + rebaseDeltaMS,
        windows: [{ key: '5h', label: '5h', used_percent: 10, remaining_percent: 90, reset_at_ms: windowResetMS + rebaseDeltaMS }],
        active_cooldown: { is_active: true, reason: 'force_cooldown', recover_at_ms: futureMS + rebaseDeltaMS },
        recommendation: { status: 'cooldown', priority: 'high', action: 'clear_cooldown', reason: 'force_cooldown' },
        capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: false, auto_pause_supported: true },
        quota_exceeded: true,
        quota_reason: 'force_cooldown',
        next_recover_at_ms: futureMS + rebaseDeltaMS,
      },
      {
        auth_index: 'idx-err',
        name: 'codex-err.json',
        type: 'codex',
        provider: 'codex',
        disabled: false,
        status: 'cooldown',
        observed_at_ms: nowMS - 10_000 + rebaseDeltaMS,
        windows: [{ key: '5h', label: '5h', used_percent: 10, remaining_percent: 90, reset_at_ms: windowResetMS + rebaseDeltaMS }],
        error: quotaErrText,
        active_cooldown: { is_active: true, reason: 'credential_quota', recover_at_ms: futureMS + rebaseDeltaMS },
        recommendation: { status: 'cooldown', priority: 'high', action: 'clear_cooldown', reason: 'credential_quota' },
        capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: false, auto_pause_supported: true },
        quota_exceeded: true,
        quota_reason: 'credential_quota',
        next_recover_at_ms: futureMS,
      },
    ],
  });
  const buildBaselineRouting = () => ({
    as_of_ms: Date.now(),
    window_ms: 60_000,
    records: [],
    has_more: false,
    cooldowns: [
      { auth_index: 'idx-quota', provider: 'codex', quota_exceeded: true, until_at_ms: activeQuotaDeadlineMS },
      // Force cooldowns also carry quota_exceeded: true on the wire from SQLite.
      { auth_index: 'idx-force', provider: 'codex', quota_exceeded: true, until_at_ms: futureMS },
    ],
  });

  const fetchBaseline = async (urlPath: string): Promise<Response> => {
    if (urlPath.startsWith('/management/auth-files')) {
      if (failAuthBaseline) return new Response('{}', { status: 503 });
      return new Response(JSON.stringify(baselineAuthFiles), { status: 200, headers: { 'Content-Type': 'application/json' } });
    }
    if (urlPath.startsWith('/management/quota')) {
      return new Response(JSON.stringify(buildBaselineQuota()), { status: 200, headers: { 'Content-Type': 'application/json' } });
    }
    if (urlPath.startsWith('/usage/routing')) {
      return new Response(JSON.stringify(buildBaselineRouting()), { status: 200, headers: { 'Content-Type': 'application/json' } });
    }
    return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } });
  };

  // Mismatched name/auth_index must fail with 404.
  const mismatch = await interceptDemoRequest(
    '/management/auth-files/verify',
    { method: 'POST', body: JSON.stringify({ name: 'codex-quota.json', auth_index: 'idx-force' }) },
    fetchBaseline,
  );
  assert.equal(mismatch?.status, 404);

  // Verify all three credentials: quota cooldowns clear, force_cooldown stays intact, read error stays visible.
  for (const body of [
    { auth_index: 'idx-quota' },
    { name: 'codex-force.json' },
    { name: 'codex-err.json' },
  ]) {
    const res = await interceptDemoRequest(
      '/management/auth-files/verify',
      { method: 'POST', body: JSON.stringify(body) },
      fetchBaseline,
    );
    assert.equal(res?.status, 200);
  }

  // Inference verification alone must not fabricate or overwrite last_refresh; explicit refresh sets it.
  const verifiedAuthRes = await interceptDemoRequest('/management/auth-files', { method: 'GET' }, fetchBaseline);
  assert.equal(verifiedAuthRes?.status, 200);
  const verifiedAuthPayload = (await verifiedAuthRes!.json()) as {
    files: Array<{ name: string; last_refresh?: string; inference_verified?: boolean }>;
  };
  const verifiedQuotaFile = verifiedAuthPayload.files.find((f) => f.name === 'codex-quota.json');
  const verifiedForceFile = verifiedAuthPayload.files.find((f) => f.name === 'codex-force.json');
  assert.equal(verifiedQuotaFile?.inference_verified, true);
  assert.equal(verifiedQuotaFile?.last_refresh, undefined);
  assert.equal(verifiedForceFile?.last_refresh, '2026-10-01T00:00:00Z');

  const refreshRes = await interceptDemoRequest(
    '/management/auth-files/refresh',
    { method: 'POST', body: JSON.stringify({ name: 'codex-quota.json' }) },
    fetchBaseline,
  );
  assert.equal(refreshRes?.status, 200);
  const refreshedAuthRes = await interceptDemoRequest('/management/auth-files', { method: 'GET' }, fetchBaseline);
  const refreshedAuthPayload = (await refreshedAuthRes!.json()) as {
    files: Array<{ name: string; last_refresh?: string }>;
  };
  const refreshedQuotaFile = refreshedAuthPayload.files.find((f) => f.name === 'codex-quota.json');
  assert.match(refreshedQuotaFile?.last_refresh ?? '', /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}/);

  const quotaRes = await interceptDemoRequest('/management/quota', { method: 'GET' }, fetchBaseline);
  assert.equal(quotaRes?.status, 200);
  const quotaPayload = (await quotaRes!.json()) as {
    summary: {
      healthy_count: number;
      warning_count: number;
      cooldown_count: number;
      attention_count: number;
      soonest_recovery_ms?: number;
    };
    quotas: Array<{
      auth_index: string;
      status: string;
      active_cooldown?: { is_active: boolean };
      recommendation: { status: string; action: string; reason: string };
      quota_exceeded: boolean;
      next_recover_at_ms?: number;
    }>;
  };
  const verifiedItem = quotaPayload.quotas.find((q) => q.auth_index === 'idx-quota');
  const forceItem = quotaPayload.quotas.find((q) => q.auth_index === 'idx-force');
  const errItem = quotaPayload.quotas.find((q) => q.auth_index === 'idx-err');
  assert.equal(verifiedItem?.status, 'healthy');
  assert.equal(verifiedItem?.active_cooldown, undefined);
  assert.equal(verifiedItem?.quota_exceeded, false);
  assert.equal(verifiedItem?.next_recover_at_ms, undefined);
  assert.equal(verifiedItem?.recommendation.reason, 'Quota healthy');
  assert.equal(forceItem?.status, 'cooldown');
  assert.equal(forceItem?.active_cooldown?.is_active, true);
  // Quota read error outranks healthy windows after cooldown release.
  assert.equal(errItem?.status, 'error');
  assert.equal(errItem?.active_cooldown, undefined);
  assert.equal(errItem?.recommendation.status, 'needs_reauth');
  assert.equal(errItem?.recommendation.action, 'reauth');
  // Model cooldown uses the later of recover_at_ms (10s) and retry_at_ms (30s) for soonest_recovery_ms.
  assert.equal(quotaPayload.summary.soonest_recovery_ms, modelRetryMS);
  assert.equal(quotaPayload.summary.cooldown_count, 1);
  assert.equal(quotaPayload.summary.warning_count, 1);
  assert.equal(quotaPayload.summary.attention_count, 3);

  // Simulated live routing rests have no shared event identity with the captured quota
  // baseline, so verification keeps them visible; explicit clear-cooldown still suppresses them.
  const routingRes = await interceptDemoRequest('/usage/routing', { method: 'GET' }, fetchBaseline);
  assert.equal(routingRes?.status, 200);
  const routingPayload = (await routingRes!.json()) as { cooldowns: Array<{ auth_index: string }> };
  assert.deepEqual(routingPayload.cooldowns.map((c) => c.auth_index), ['idx-quota', 'idx-force']);

  // Cloudflare Worker timestamp rebasing shifts every *_at_ms uniformly: verified cooldown stays cleared.
  rebaseDeltaMS = 5_000;
  const rebasedQuotaRes = await interceptDemoRequest('/management/quota', { method: 'GET' }, fetchBaseline);
  const rebasedQuota = (await rebasedQuotaRes!.json()) as {
    quotas: Array<{ auth_index: string; status: string; active_cooldown?: { is_active: boolean } }>;
  };
  assert.equal(rebasedQuota.quotas.find((q) => q.auth_index === 'idx-quota')?.status, 'healthy');
  assert.equal(rebasedQuota.quotas.find((q) => q.auth_index === 'idx-quota')?.active_cooldown, undefined);
  rebaseDeltaMS = 0;

  // Substring inside another token must not be misclassified as an authentication failure.
  quotaErrText = 'proxy_unauthorized_banner timeout';
  const nonAuthErrRes = await interceptDemoRequest('/management/quota', { method: 'GET' }, fetchBaseline);
  const nonAuthErrPayload = (await nonAuthErrRes!.json()) as {
    quotas: Array<{ auth_index: string; recommendation: { status: string; action: string } }>;
  };
  assert.equal(nonAuthErrPayload.quotas.find((q) => q.auth_index === 'idx-err')?.recommendation.status, 'warning');
  assert.equal(nonAuthErrPayload.quotas.find((q) => q.auth_index === 'idx-err')?.recommendation.action, 'refresh');
  quotaErrText = '401 unauthorized';

  // Even with the exact same deadline, a later force_cooldown stays visible in quota.
  activeQuotaReason = 'force_cooldown';
  const sameDeadlineForceQuotaRes = await interceptDemoRequest('/management/quota', { method: 'GET' }, fetchBaseline);
  const sameDeadlineForceQuota = (await sameDeadlineForceQuotaRes!.json()) as {
    quotas: Array<{ auth_index: string; status: string; active_cooldown?: { is_active: boolean } }>;
  };
  assert.equal(sameDeadlineForceQuota.quotas.find((q) => q.auth_index === 'idx-quota')?.status, 'cooldown');
  activeQuotaReason = 'credential_quota';

  // A newer baseline cooldown with a different deadline offset surfaces again in quota.
  activeQuotaDeadlineMS = futureMS + 30_000;
  const newerQuotaRes = await interceptDemoRequest('/management/quota', { method: 'GET' }, fetchBaseline);
  const newerQuotaPayload = (await newerQuotaRes!.json()) as {
    quotas: Array<{ auth_index: string; status: string; active_cooldown?: { is_active: boolean } }>;
  };
  const relapsedItem = newerQuotaPayload.quotas.find((q) => q.auth_index === 'idx-quota');
  assert.equal(relapsedItem?.status, 'cooldown');
  assert.equal(relapsedItem?.active_cooldown?.is_active, true);
  activeQuotaDeadlineMS = futureMS;

  // Unavailable auth-files baseline returns temporary 503 instead of misleading 404.
  resetDemoSandbox();
  failAuthBaseline = true;
  const unavailableRes = await interceptDemoRequest(
    '/management/auth-files/verify',
    { method: 'POST', body: JSON.stringify({ auth_index: 'idx-quota' }) },
    fetchBaseline,
  );
  assert.equal(unavailableRes?.status, 503);
  failAuthBaseline = false;

  // Resetting the sandbox while verify awaits cold baseline discards the stale completion with 409
  // and does not repopulate baselineCache with the pre-reset response for the next verification.
  resetDemoSandbox();
  let releaseAuthBaseline!: () => void;
  let authFetchCalls = 0;
  const coldFetch = async (urlPath: string): Promise<Response> => {
    if (urlPath.startsWith('/management/auth-files')) {
      authFetchCalls += 1;
      if (authFetchCalls === 1) {
        await new Promise<void>((resolve) => {
          releaseAuthBaseline = resolve;
        });
        return new Response(JSON.stringify({ total: 0, files: [] }), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
    }
    return fetchBaseline(urlPath);
  };
  const pendingVerify = interceptDemoRequest(
    '/management/auth-files/verify',
    { method: 'POST', body: JSON.stringify({ auth_index: 'idx-quota' }) },
    coldFetch,
  );
  // Seed an unrelated sandbox edit before reset, then reset while verify is in flight.
  await interceptDemoRequest('/preferences/theme', { method: 'PUT', body: JSON.stringify({ value: 'paper' }) }, fetchBaseline);
  resetDemoSandbox();
  releaseAuthBaseline();
  const staleRes = await pendingVerify;
  assert.equal(staleRes?.status, 409);
  assert.equal(countDemoSandboxChanges(), 0);
  // Next verify must re-fetch fresh baseline (200) rather than reading the stale empty pre-reset response (404).
  const retryRes = await interceptDemoRequest(
    '/management/auth-files/verify',
    { method: 'POST', body: JSON.stringify({ auth_index: 'idx-quota' }) },
    coldFetch,
  );
  assert.equal(retryRes?.status, 200);
  assert.equal(authFetchCalls, 2);

  // Clearing a cooldown on an Antigravity credential with Gemini > 0% and Claude & GPT = 0%
  // recomputes to partial exhaustion (warning) rather than exhausted.
  resetDemoSandbox();
  const agBaselineQuota = {
    summary: { total_credentials: 1, healthy_count: 0, warning_count: 0, exhausted_count: 0, cooldown_count: 1, attention_count: 1 },
    total: 1,
    quotas: [{
      auth_index: 'idx-ag',
      name: 'ag.json',
      type: 'antigravity',
      provider: 'antigravity',
      disabled: false,
      status: 'cooldown',
      observed_at_ms: nowMS,
      windows: [
        { id: 'ag_gem_5h', label: 'Gemini Models · 5小时限制 (5-Hour)', scope: 'group', remaining_percent: 100 },
        { id: 'ag_claude_5h', label: 'Claude and GPT models · 5小时限制 (5-Hour)', scope: 'group', remaining_percent: 0 },
      ],
      active_cooldown: { is_active: true, reason: 'credential_quota', recover_at_ms: futureMS },
      recommendation: { status: 'cooldown', priority: 'high', action: 'clear_cooldown', reason: 'credential_quota' },
      capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: false, auto_pause_supported: true },
      quota_exceeded: true,
    }],
  };
  const agFetch = async (urlPath: string): Promise<Response> => {
    if (urlPath.startsWith('/management/auth-files')) {
      return new Response(JSON.stringify({ total: 1, files: [{ name: 'ag.json', auth_index: 'idx-ag', type: 'antigravity', provider: 'antigravity', disabled: false, unavailable: false }] }), { status: 200, headers: { 'Content-Type': 'application/json' } });
    }
    if (urlPath.startsWith('/management/quota')) {
      return new Response(JSON.stringify(agBaselineQuota), { status: 200, headers: { 'Content-Type': 'application/json' } });
    }
    return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } });
  };
  const clearAg = await interceptDemoRequest('/management/quota/clear-cooldown', { method: 'POST', body: JSON.stringify({ auth_index: 'idx-ag' }) }, agFetch);
  assert.equal(clearAg?.status, 200);
  const agQuotaRes = await interceptDemoRequest('/management/quota', { method: 'GET' }, agFetch);
  const agPayload = (await agQuotaRes!.json()) as {
    summary: { exhausted_count: number; warning_count: number };
    quotas: Array<{ status: string; quota_exceeded: boolean; exhausted_pools?: string[] }>;
  };
  assert.equal(agPayload.quotas[0]?.status, 'warning');
  assert.equal(agPayload.quotas[0]?.quota_exceeded, false);
  assert.deepEqual(agPayload.quotas[0]?.exhausted_pools, ['Claude and GPT models']);
  assert.equal(agPayload.summary.exhausted_count, 0);
  assert.equal(agPayload.summary.warning_count, 1);

  // When the peer pool has no readable remainder, sandbox recompute does not claim it is available.
  resetDemoSandbox();
  const agUnknownPeerBaseline = {
    ...agBaselineQuota,
    quotas: [{
      ...agBaselineQuota.quotas[0]!,
      windows: [
        { id: 'ag_gem_5h', label: 'Gemini Models · 5小时限制 (5-Hour)', scope: 'group' },
        { id: 'ag_claude_5h', label: 'Claude and GPT models · 5小时限制 (5-Hour)', scope: 'group', remaining_percent: 0 },
      ],
    }],
  };
  const agUnknownFetch = async (urlPath: string): Promise<Response> => {
    if (urlPath.startsWith('/management/quota')) {
      return new Response(JSON.stringify(agUnknownPeerBaseline), { status: 200, headers: { 'Content-Type': 'application/json' } });
    }
    return agFetch(urlPath);
  };
  await interceptDemoRequest('/management/quota/clear-cooldown', { method: 'POST', body: JSON.stringify({ auth_index: 'idx-ag' }) }, agUnknownFetch);
  const agUnknownRes = await interceptDemoRequest('/management/quota', { method: 'GET' }, agUnknownFetch);
  const agUnknownPayload = (await agUnknownRes!.json()) as {
    quotas: Array<{ status: string; quota_exceeded: boolean; exhausted_pools?: string[]; recommendation: { reason: string; priority: string } }>;
  };
  assert.equal(agUnknownPayload.quotas[0]?.status, 'warning');
  assert.equal(agUnknownPayload.quotas[0]?.quota_exceeded, false);
  assert.deepEqual(agUnknownPayload.quotas[0]?.exhausted_pools, ['Claude and GPT models']);
  assert.equal(agUnknownPayload.quotas[0]?.recommendation.priority, 'low');
  assert.match(agUnknownPayload.quotas[0]?.recommendation.reason ?? '', /unknown/i);
  });

  test('legacy persisted recoveredNames.refreshedAt is not projected as last_refresh', async () => {
    const store = new Map<string, string>();
    store.set('omc-demo-sandbox:v1', JSON.stringify({
      version: 1,
      authFiles: {
        recoveredNames: {
          'codex-legacy.json': { refreshedAt: '2026-10-05T00:00:00Z', verified: true },
        },
      },
    }));
    const prevWindow = (globalThis as { window?: unknown }).window;
    Object.defineProperty(globalThis, 'window', {
      configurable: true,
      writable: true,
      value: {
        localStorage: {
          getItem: (key: string) => store.get(key) ?? null,
          setItem: (key: string, value: string) => { store.set(key, value); },
          removeItem: (key: string) => { store.delete(key); },
        },
        addEventListener: () => {},
        removeEventListener: () => {},
      },
    });
    runTestResetters();
    try {
      const baseline: ManagementAuthFilesResponse = {
        total: 1,
        files: [{
          name: 'codex-legacy.json',
          auth_index: 'idx-legacy',
          type: 'codex',
          provider: 'codex',
          status: 'ready',
          disabled: false,
          unavailable: false,
          runtime_only: false,
          success: 1,
          failed: 0,
        }],
      };
      const res = await interceptDemoRequest('/management/auth-files', { method: 'GET' }, async () =>
        new Response(JSON.stringify(baseline), { status: 200, headers: { 'Content-Type': 'application/json' } }),
      );
      assert.equal(res?.status, 200);
      const payload = (await res!.json()) as ManagementAuthFilesResponse;
      assert.equal(payload.files[0]?.inference_verified, true);
      assert.equal(payload.files[0]?.last_refresh, undefined);
    } finally {
      runTestResetters();
      if (prevWindow === undefined) {
        delete (globalThis as { window?: unknown }).window;
      } else {
        Object.defineProperty(globalThis, 'window', { configurable: true, writable: true, value: prevWindow });
      }
    }
  });

  test('sandbox Codex key update keeps matched retained override and defaults new keys to inherit', async () => {
    resetDemoSandbox();
    const providersFetch = async (urlPath: string): Promise<Response> => {
      if (urlPath.startsWith('/management/providers')) {
        return new Response(JSON.stringify({
          total: 1,
          providers: [{
            id: 'codex-0',
            family: 'codex',
            name: 'Azure Codex',
            protocol: 'OpenAI Responses',
            base_url: 'https://azure.test/v1',
            disabled: false,
            key_configured: true,
            behavior: { disable_image_generation: 'inherit' },
            key_entries: [
              { index: 0, api_key: 'sk-a••••1111', disable_image_generation: 'false', weight: 1 },
              { index: 1, api_key: 'sk-b••••2222', disable_image_generation: 'chat', weight: 1 },
            ],
          }],
        }), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } });
    };

    // Delete key A (index 0), retain key B (source_index: 1), and add new key C (no source_index).
    const updateRes = await interceptDemoRequest(
      '/management/providers/codex-0?connection=true',
      {
        method: 'PUT',
        body: JSON.stringify({
          family: 'codex',
          name: 'Azure Codex',
          base_url: 'https://azure.test/v1',
          keys: [
            { api_key: '', source_index: 1, weight: 1 },
            { api_key: 'sk-c-brand-new-3333', weight: 1 },
          ],
        }),
      },
      providersFetch,
    );
    assert.equal(updateRes?.status, 200);

    const listRes = await interceptDemoRequest('/management/providers?include_keys=true&connection=true', { method: 'GET' }, providersFetch);
    const listed = (await listRes!.json()) as {
      providers: Array<{ id: string; key_entries?: Array<{ disable_image_generation?: string }> }>;
    };
    const codex = listed.providers.find((p) => p.id === 'codex-0');
    assert.deepEqual(
      codex?.key_entries?.map((k) => k.disable_image_generation),
      ['chat', 'inherit'],
    );
  });

  test('sandbox SIWC field PATCH keeps use_siwc false across subsequent safe-fields and list reads', async () => {
    resetDemoSandbox();
    const codexName = 'codex-siwc-demo.json';
    const baseFetch = async (urlPath: string): Promise<Response> => {
      if (urlPath.startsWith('/management/auth-files/safe-fields')) {
        return new Response(JSON.stringify({ name: codexName, use_siwc: false }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (urlPath.startsWith('/management/auth-files')) {
        return new Response(JSON.stringify({
          total: 1,
          files: [{ name: codexName, auth_index: 'idx-siwc', type: 'codex', provider: 'codex', use_siwc: false }],
        }), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      return new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } });
    };

    const bindRes = await interceptDemoRequest(
      '/management/oauth/siwc/bind',
      { method: 'POST', body: JSON.stringify({ name: codexName, auth_index: 'idx-siwc' }) },
      baseFetch,
    );
    const { state: bindState } = (await bindRes!.json()) as { state: string };
    await interceptDemoRequest(
      `/management/oauth/siwc/callback?state=${encodeURIComponent(bindState)}`,
      { method: 'POST', body: JSON.stringify({ callback_url: 'http://127.0.0.1:1455/callback?code=ok&client_id=c' }) },
      baseFetch,
    );

    const patchRes = await interceptDemoRequest(
      '/management/auth-files/fields',
      { method: 'PATCH', body: JSON.stringify({ name: codexName, auth_index: 'idx-siwc', use_siwc: false }) },
      baseFetch,
    );
    assert.equal(patchRes?.status, 200);

    const safeRes = await interceptDemoRequest(`/management/auth-files/safe-fields?name=${codexName}`, { method: 'GET' }, baseFetch);
    const safeFields = (await safeRes!.json()) as { use_siwc?: boolean };
    assert.equal(safeFields.use_siwc, false);

    const listRes = await interceptDemoRequest('/management/auth-files', { method: 'GET' }, baseFetch);
    const listed = (await listRes!.json()) as { files: Array<{ name: string; use_siwc?: boolean }> };
    assert.equal(listed.files.find((f) => f.name === codexName)?.use_siwc, false);

    // Rebinding re-enables SIWC; a subsequent note-only PATCH must not replay the earlier false.
    const rebindRes = await interceptDemoRequest(
      '/management/oauth/siwc/bind',
      { method: 'POST', body: JSON.stringify({ name: codexName, auth_index: 'idx-siwc' }) },
      baseFetch,
    );
    const { state: rebindState } = (await rebindRes!.json()) as { state: string };
    await interceptDemoRequest(
      `/management/oauth/siwc/callback?state=${encodeURIComponent(rebindState)}`,
      { method: 'POST', body: JSON.stringify({ callback_url: 'http://127.0.0.1:1455/callback?code=ok2&client_id=c' }) },
      baseFetch,
    );
    const notePatchRes = await interceptDemoRequest(
      '/management/auth-files/fields',
      { method: 'PATCH', body: JSON.stringify({ name: codexName, auth_index: 'idx-siwc', note: 'keep siwc' }) },
      baseFetch,
    );
    assert.equal(notePatchRes?.status, 200);
    const notePatchBody = (await notePatchRes!.json()) as { fields?: { use_siwc?: boolean; note?: string } };
    assert.equal(notePatchBody.fields?.use_siwc, true);
    assert.equal(notePatchBody.fields?.note, 'keep siwc');
    const safeAfterNoteRes = await interceptDemoRequest(`/management/auth-files/safe-fields?name=${codexName}`, { method: 'GET' }, baseFetch);
    const safeAfterNote = (await safeAfterNoteRes!.json()) as { use_siwc?: boolean; note?: string };
    assert.equal(safeAfterNote.use_siwc, true);
    assert.equal(safeAfterNote.note, 'keep siwc');
    const listAfterNoteRes = await interceptDemoRequest('/management/auth-files', { method: 'GET' }, baseFetch);
    const listAfterNote = (await listAfterNoteRes!.json()) as { files: Array<{ name: string; use_siwc?: boolean }> };
    assert.equal(listAfterNote.files.find((f) => f.name === codexName)?.use_siwc, true);
  });

  test('demo sandbox synchronizes routing.cooldown.status-code bidirectionally between Config and Routing', async () => {
    resetDemoSandbox();

    const baseFetch = async (urlPath: string) => {
      if (urlPath === '/management/routing') {
        return new Response(JSON.stringify({
          revision: 'rev-1',
          settings: {
            strategy: 'round-robin',
            session_affinity: false,
            session_affinity_ttl: '',
            request_retry: 0,
            max_retry_credentials: 0,
            max_retry_interval: 0,
            disable_cooling: false,
            transient_error_cooldown_seconds: 0,
            cooldown_status_code: 0,
            force_model_prefix: false,
          },
          members: [],
          partial: [],
        }), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      if (urlPath === '/management/config') {
        return new Response(JSON.stringify({
          scalars: {},
          supported_keys: [],
          revision: 'cfg-1',
          safe_yaml: 'server:\n  port: 8317\n',
        }), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      if (urlPath === '/management/config/source') {
        return new Response(JSON.stringify({
          yaml: 'server:\n  port: 8317\n',
          revision: 'cfg-1',
          size_bytes: 20,
        }), { status: 200, headers: { 'Content-Type': 'application/json' } });
      }
      if (urlPath === '/management/config/backups') {
        return new Response(JSON.stringify({ backups: [], settings: { retention: 10 } }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response(JSON.stringify({ providers: [], total: 0, files: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    };

    // 1. Routing PATCH writes 529 and reflects in both Routing and Config YAML.
    const routePatch = await interceptDemoRequest(
      '/management/routing',
      { method: 'PATCH', body: JSON.stringify({ revision: 'rev-1', settings: { cooldown_status_code: 529 } }) },
      baseFetch,
    );
    assert.equal(routePatch?.status, 200);
    const cfgAfterRoute = (await (await interceptDemoRequest('/management/config', { method: 'GET' }, baseFetch))!.json()) as { safe_yaml: string };
    assert.ok(cfgAfterRoute.safe_yaml.includes('status-code: 529'));

    // 2. Config PATCH updates to 503 and overrides the earlier Routing write.
    const cfgPatch503 = await interceptDemoRequest(
      '/management/config',
      { method: 'PATCH', body: JSON.stringify({ changes: [{ path: ['routing', 'cooldown', 'status-code'], value: 503 }] }) },
      baseFetch,
    );
    assert.equal(cfgPatch503?.status, 200);
    const boardAfter503 = (await (await interceptDemoRequest('/management/routing', { method: 'GET' }, baseFetch))!.json()) as {
      settings: { cooldown_status_code: number };
    };
    assert.equal(boardAfter503.settings.cooldown_status_code, 503);

    // 3. Config PATCH removing the key resets Routing back to 0 (default 429).
    const cfgRemove = await interceptDemoRequest(
      '/management/config',
      { method: 'PATCH', body: JSON.stringify({ changes: [{ path: ['routing', 'cooldown', 'status-code'], remove: true }] }) },
      baseFetch,
    );
    assert.equal(cfgRemove?.status, 200);
    const boardAfterRemove = (await (await interceptDemoRequest('/management/routing', { method: 'GET' }, baseFetch))!.json()) as {
      settings: { cooldown_status_code: number };
    };
    assert.equal(boardAfterRemove.settings.cooldown_status_code, 0);

    // 4. Out-of-range Routing PATCH is rejected with 400 invalid_parameters.
    const badRoutePatch = await interceptDemoRequest(
      '/management/routing',
      { method: 'PATCH', body: JSON.stringify({ revision: 'rev-1', settings: { cooldown_status_code: 200 } }) },
      baseFetch,
    );
    assert.equal(badRoutePatch?.status, 400);
  });
});
