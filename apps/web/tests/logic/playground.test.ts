import { createID as sharedCreateID } from '../../src/shared/utils/ids';
import assert from 'node:assert/strict';
import { test } from 'vitest';
import {
  actualRequest, applyEvent, buildChatRequest, buildCurl, buildHistory, buildPythonSnippet, buildTypeScriptSnippet, coalesceEvents,
  createID, DEFAULT_PLAYGROUND_PARAMETERS, editedTurn, hasCustomParameters, hasOmittedImage, inspectRequest, isTurnRecordDue, effectiveModel, MAX_EVENTS,
  parametersFromSession, parsePlaygroundSession, playgroundTpsEvidence, playgroundUserAgent, readCustomBody, replyJSON, rerunSiblings,
  rerunTurn, retriedTurn, sanitizeTurnsForStorage, sessionDocument, STORED_IMAGE_URL_LIMIT, usageLink, utf8ByteLength, withLiveTurn,
} from '../../src/features/playground/state.ts';
import {
  canSavePreset, isPresetEdited, matchingPreset, MAX_PLAYGROUND_PRESETS, parametersFromPreset, parsePlaygroundPresets,
  PLAYGROUND_PRESETS_PREFERENCE, presetFromParameters, withoutPreset, withPreset,
} from '../../src/features/playground/presets.ts';
import { diagnoseError } from '../../src/features/playground/errors.ts';
import { segmentColor, telemetryText, thoughtDurationMS, turnTimeline } from '../../src/features/playground/telemetry.ts';
import { createRunStore, RUN_STORE_MIN_COMMIT_MS, shallowEqual } from '../../src/shared/components/workspace/runStore.ts';
import { hasDocumentReferences, mendTail, splitMarkdownBlocks } from '../../src/shared/components/workspace/markdownBlocks.ts';
import { parseRecentModels, RECENT_MODELS_LIMIT, withRecentModel } from '../../src/shared/components/workspace/recentModels.ts';
import { EFFORT_LEVELS, isValidReasoningEffort, MAX_REASONING_EFFORT_LENGTH } from '../../src/shared/theme/effortScale.ts';
import { groupCallPointsByMaker, OTHER_MAKERS } from '../../src/shared/types/modelSquare.ts';
import type { Turn } from '../../src/features/playground/state.ts';
import { readEventQuery } from '../../src/shared/types/usageEventQuery.ts';
import { calculateTokensPerSecond, outputTotalWithReasoning } from '../../src/shared/types/tpsCalculation.ts';

function makeTurn(): Turn {
  const user = { role: 'user' as const, content: [{ type: 'text' as const, text: 'hello' }] };
  return { id: 'test', request: { model: 'alias/model', client_key_fingerprint: 'fingerprint', messages: [user] },
    user, reply: '', status: 'running', startedAt: 1000000, keyLabel: 'test key', events: [], eventBytes: 0, isTruncated: false };
}

test('completion, partial failures, and retries do not smuggle partial answers into context', () => {
  const running = applyEvent(makeTurn(), { type: 'delta', content: 'partial' }, 1000100);
  const failed = applyEvent(running, { type: 'error', code: 'stream_incomplete' }, 1000200);
  assert.equal(failed.reply, 'partial'); assert.equal(buildHistory([failed]).length, 1);
  assert.equal(applyEvent(failed, { type: 'done' }).status, 'error');
  const complete = applyEvent(running, { type: 'done', finish_reason: 'stop', first_content_ms: 42, duration_ms: 200 }, 1000200);
  assert.equal(buildHistory([complete]).length, 2); assert.equal(complete.firstContentMS, 42);
  assert.equal(complete.usage, undefined);
});

test('reasoning is under way from its announcement, before any of its text', () => {
  const at = (turn: Turn, event: Parameters<typeof applyEvent>[1], offset: number) => applyEvent(turn, event, turn.startedAt + offset);
  const announced = at(makeTurn(), { type: 'thought' }, 500);
  assert.equal(announced.thought, '');
  assert.equal(thoughtDurationMS(announced), undefined);
  // The server had the request 3 s after the browser sent it, so its own offsets are that much shorter.
  const answered = at(announced, { type: 'delta', content: 'answer', first_content_ms: 5_500 }, 8_500);
  assert.equal(answered.thought, '');
  assert.equal(thoughtDurationMS(answered), 8_000);
  // A block announced after the answer began, with no text, is not reasoning worth a row.
  assert.equal(at(at(makeTurn(), { type: 'delta', content: 'answer' }, 10), { type: 'thought' }, 20).thought, undefined);
});

test('thought events accumulate and TPS evidence separates reasoning from answer boundaries', () => {
  let turn = makeTurn();
  turn = applyEvent(turn, { type: 'thought', content: 'thinking step 1; ' });
  turn = applyEvent(turn, { type: 'thought', content: 'step 2.' });
  assert.equal(turn.thought, 'thinking step 1; step 2.');
  assert.equal(turn.reply, '');
  assert.deepEqual(playgroundTpsEvidence(turn), { reasoningTokens: undefined, firstTokenKind: 'non_reasoning' },
    'a thought channel without a count leaves the output scope unknown, but reply timing still begins after reasoning');
  assert.deepEqual(playgroundTpsEvidence({ ...turn, usage: { reasoning_tokens: 3 } }), { reasoningTokens: 3, firstTokenKind: 'non_reasoning' });
  assert.deepEqual(playgroundTpsEvidence({ ...turn, usage: { reasoning_tokens: 0 } }), { reasoningTokens: undefined, firstTokenKind: 'non_reasoning' },
    'reasoning text with a zero count is contradictory evidence, not a visible-only rate');
  assert.deepEqual(playgroundTpsEvidence(makeTurn()), { reasoningTokens: 0, firstTokenKind: 'non_reasoning' });

  const inline = { ...makeTurn(), reply: '<think>hidden chain</think>answer' };
  assert.deepEqual(playgroundTpsEvidence(inline), { reasoningTokens: undefined, firstTokenKind: undefined },
    'inline reasoning shares the content clock, so the first delta is not an answer boundary');
  assert.deepEqual(playgroundTpsEvidence({ ...inline, usage: { reasoning_tokens: 4 } }), { reasoningTokens: 4, firstTokenKind: undefined });
  assert.deepEqual(playgroundTpsEvidence({ ...inline, usage: { reasoning_tokens: 0 } }), { reasoningTokens: undefined, firstTokenKind: undefined });
  assert.deepEqual(playgroundTpsEvidence({ ...makeTurn(), reply: '<think>still thinking' }), { reasoningTokens: undefined, firstTokenKind: undefined });
  assert.deepEqual(playgroundTpsEvidence({ ...inline, thought: '' }), { reasoningTokens: undefined, firstTokenKind: 'non_reasoning' },
    'an empty separate channel still keeps reply tags literal and its first delta after reasoning');

  const inlineUsage = { prompt_tokens: 10, completion_tokens: 20, total_tokens: 30, reasoning_tokens: 4 };
  const inlineEvidence = playgroundTpsEvidence({ ...inline, usage: inlineUsage });
  const inlineOutput = outputTotalWithReasoning({
    inputTokens: inlineUsage.prompt_tokens,
    outputTokens: inlineUsage.completion_tokens,
    reasoningTokens: inlineEvidence.reasoningTokens,
    totalTokens: inlineUsage.total_tokens,
  });
  assert.equal(calculateTokensPerSecond({
    outputTokens: inlineOutput.outputTokens,
    reasoningTokens: inlineEvidence.reasoningTokens,
    isAccountingValid: inlineOutput.isAccountingValid,
    durationMS: 100,
    firstTokenMS: 10,
    firstTokenKind: inlineEvidence.firstTokenKind,
  }, 'exclude_ttft').basis, 'unavailable_reasoning',
  'inline reasoning cannot use the shared content clock as a non-reasoning boundary');
});

test('bounded diagnostic events do not truncate the actual answer', () => {
  let turn = makeTurn();
  for (let i = 0; i < MAX_EVENTS + 2; i++) turn = applyEvent(turn, { type: 'delta', content: 'x' });
  assert.equal(turn.events.length, MAX_EVENTS); assert.equal(turn.isTruncated, true); assert.equal(turn.reply.length, MAX_EVENTS + 2);
  const large = applyEvent(makeTurn(), { type: 'delta', content: 'x'.repeat(1024 * 1024) });
  assert.equal(large.events.length, 0); assert.equal(large.isTruncated, true);
});

test('inspection and cURL omit secret identity and image payload, preserve the request snapshot', () => {
  const turn = makeTurn(); turn.request.system_prompt = 'system instruction';
  turn.request.reasoning_effort = 'ultra';
  turn.request.custom_body = { seed: 42 };
  turn.request.messages[0].content.push({ type: 'image_url', image_url: { url: 'data:image/png;base64,aW1hZ2UtYnl0ZXM=' } });
  const snapshot = JSON.stringify(turn.request);
  const inspected = JSON.stringify(inspectRequest(turn.request)); const command = buildCurl(turn.request, playgroundUserAgent());
  for (const value of [inspected, command]) { assert.ok(!value.includes('fingerprint')); assert.ok(!value.includes('aW1hZ2UtYnl0ZXM=')); }
  assert.ok(command.includes('$CPA_API_KEY')); assert.ok(command.includes('$CPA_BASE_URL'));
  assert.ok(command.includes('"reasoning_effort": "ultra"'));
  assert.ok(command.includes('"seed": 42'));
  assert.ok(command.includes('User-Agent: Oh-My-CPA/0.1.0'));
  assert.equal(JSON.stringify(turn.request), snapshot);
  assert.equal(inspectRequest(turn.request).messages[0].role, 'system');
  assert.equal(inspectRequest(turn.request).reasoning_effort, 'ultra');
  assert.equal((inspectRequest(turn.request) as Record<string, unknown>).seed, 42);
});

test('custom_body overrides any request fields with highest priority', () => {
  const turn = makeTurn();
  turn.request.model = 'base-model';
  turn.request.temperature = 0.9;
  turn.request.custom_body = {
    model: 'custom-override-model',
    temperature: 0.1,
    top_p: 0.5,
  };
  const inspected = inspectRequest(turn.request) as Record<string, unknown>;
  assert.equal(inspected.model, 'custom-override-model');
  assert.equal(inspected.temperature, 0.1);
  assert.equal(inspected.top_p, 0.5);
});

test('user_agent is a transport header, never a payload field', () => {
  // The server sets the outbound User-Agent header from this field and does not
  // forward it inside the chat payload, so the diagnostic must agree: body without
  // it, cURL with it. Asserting only one of the two let them disagree before.
  const turn = makeTurn();
  turn.request.user_agent = 'CustomClient/2.0';
  const inspected = inspectRequest(turn.request) as Record<string, unknown>;
  assert.equal('user_agent' in inspected, false, 'body must not carry user_agent');
  assert.equal(buildCurl(turn.request, playgroundUserAgent()).includes("User-Agent: CustomClient/2.0"), true);

  // Absent or blank means the product's own default, in the header only.
  delete turn.request.user_agent;
  assert.equal('user_agent' in (inspectRequest(turn.request) as Record<string, unknown>), false);
  assert.equal(buildCurl(turn.request, playgroundUserAgent()).includes(`User-Agent: ${playgroundUserAgent()}`), true);
  turn.request.user_agent = '   ';
  assert.equal(buildCurl(turn.request, playgroundUserAgent()).includes(`User-Agent: ${playgroundUserAgent()}`), true);
});

test("request drill-down names the turn's own request id within its window", () => {
  let turn = applyEvent(makeTurn(), { type: "meta", started_at_ms: 5_000_000 });
  turn = applyEvent(turn, { type: "request", request_id: "01a2b806-8d9b-76fc-869d-fe0f855d8a50" });
  turn = applyEvent(turn, { type: "done", first_content_ms: 35, duration_ms: 2_000 }, 1003000);
  assert.equal(turn.requestID, "01a2b806-8d9b-76fc-869d-fe0f855d8a50");
  const url = new URL(usageLink(turn)!, "http://local");
  const query = readEventQuery(url.searchParams);
  assert.equal(url.pathname, "/usage/events");
  assert.equal(query.text?.request_id, "01a2b806-8d9b-76fc-869d-fe0f855d8a50");
  // The id is exact; key, model and User-Agent would only repeat it, and a mismatch would hide it.
  assert.equal(url.searchParams.has("api_key"), false);
  assert.equal(url.searchParams.has("model"), false);
  assert.equal(url.searchParams.has("ua"), false);
  assert.equal(url.searchParams.has("preset"), false);
  // Server time anchors the window, which bounds the read rather than telling two requests apart.
  assert.equal(query.from, 5_000_000 - 5 * 60_000);
  assert.equal(query.to, 5_000_000 + 2_000 + 5 * 60_000);
});

test("a turn CPA gave no request id has no drill-down at all", () => {
  let turn = applyEvent(makeTurn(), { type: "meta", started_at_ms: 5_000_000 });
  turn = applyEvent(turn, { type: "done", duration_ms: 2_000 }, 1003000);
  assert.equal(turn.requestID, undefined);
  assert.equal(usageLink(turn), undefined);
});

test("a request CPA rejected is still found by the id on its error", () => {
  const failed = applyEvent(makeTurn(), { type: "error", code: "upstream_rate_limited", upstream_status: 429, request_id: "0000002b" }, 1_001_000);
  assert.equal(failed.requestID, "0000002b");
  assert.equal(new URL(usageLink(failed)!, "http://local").searchParams.get("request_id"), "0000002b");
  // The id announced first is the request's; a later error cannot rename it.
  const streamed = applyEvent(applyEvent(makeTurn(), { type: "request", request_id: "0000002c" }), { type: "error", code: "stream_incomplete", request_id: "ffffffff" });
  assert.equal(streamed.requestID, "0000002c");
});

test("a turn restored without server timings is placed by the browser clock", () => {
  const turn = { ...makeTurn(), requestID: "01a2b806-8d9b-76fc-869d-fe0f855d8a50", endedAt: 1_001_000 };
  const query = readEventQuery(new URL(usageLink(turn)!, "http://local").searchParams);
  assert.equal(query.from, 1_000_000 - 5 * 60_000);
  assert.equal(query.to, 1_001_000 + 5 * 60_000);
});

test("a turn that just finished stays open-ended until its record can have been ingested", () => {
  let turn = applyEvent(makeTurn(), { type: "meta", started_at_ms: 9_000_000 });
  turn = applyEvent(turn, { type: "request", request_id: "01a2b806-8d9b-76fc-869d-fe0f855d8a50" });
  turn = applyEvent(turn, { type: "done", duration_ms: 1_000 }, 9_001_000);
  const fresh = new URL(usageLink(turn, 9_010_000)!, "http://local").searchParams;
  assert.equal(fresh.get("from"), String(9_000_000 - 5 * 60_000));
  assert.equal(fresh.has("to"), false);
  // The browser saw the turn end at 9_001_000; its record is waited for no longer than the grace.
  assert.equal(isTurnRecordDue(turn, 9_001_000 + 59_999), true);
  assert.equal(isTurnRecordDue(turn, 9_001_000 + 60_000), false);
  const settled = new URL(usageLink(turn, 9_000_000 + 1_000 + 5 * 60_000 + 60_000)!, "http://local").searchParams;
  assert.equal(settled.get("to"), String(9_000_000 + 1_000 + 5 * 60_000));
});

test("a turn without an end stays open-ended however long ago it started", () => {
  const started = applyEvent(makeTurn(), { type: "meta", started_at_ms: 2_000_000 });
  const link = usageLink(applyEvent(started, { type: "request", request_id: "01a2b806-8d9b-76fc-869d-fe0f855d8a50" }), 2_000_000 + 24 * 3_600_000);
  const params = new URL(link!, "http://local").searchParams;
  assert.equal(params.has("to"), false);
  assert.equal(readEventQuery(params).from, 2_000_000 - 5 * 60_000);
});

test('playground session preference parses all configuration and turns safely', () => {
  const raw = {
    client_key_fingerprint: 'hmac:fp',
    model: 'claude-3-7-sonnet',
    system_prompt: 'Be concise',
    temperature: 0.7,
    top_p: 0.9,
    max_tokens: 4096,
    reasoning_effort: 'ultra',
    custom_body: '{"seed": 42}',
    turns: [
      {
        id: 'turn-1',
        request: { model: 'claude-3-7-sonnet', client_key_fingerprint: 'hmac:fp', messages: [] },
        keyLabel: 'Default',
        user: { role: 'user', content: [{ type: 'text', text: 'hi' }] },
        reply: 'hello',
        thought: 'greeting',
        status: 'running',
        startedAt: 1000,
        events: [],
        eventBytes: 0,
        isTruncated: false,
      },
    ],
  };
  const parsed = parsePlaygroundSession(raw);
  assert.ok(parsed);
  assert.equal(parsed.client_key_fingerprint, 'hmac:fp');
  assert.equal(parsed.model, 'claude-3-7-sonnet');
  assert.equal(parsed.system_prompt, 'Be concise');
  assert.equal(parsed.temperature, 0.7);
  assert.equal(parsed.top_p, 0.9);
  assert.equal(parsed.max_tokens, 4096);
  assert.equal(parsed.reasoning_effort, 'ultra');
  assert.equal(parsed.custom_body, '{"seed": 42}');
  assert.equal(parsed.turns?.length, 1);
  assert.equal(parsed.turns?.[0].status, 'cancelled'); // running converted to cancelled on restore

  // Test turn sanitization for images
  const turnWithHugeImage: Turn = {
    ...makeTurn(),
    user: {
      role: 'user',
      content: [
        { type: 'text', text: 'look at this' },
        { type: 'image_url', image_url: { url: 'data:image/png;base64,' + 'A'.repeat(20000) } },
      ],
    },
  };
  const sanitized = sanitizeTurnsForStorage([turnWithHugeImage]);
  assert.equal(sanitized[0].user.content[1].type, 'image_url');
  if (sanitized[0].user.content[1].type === 'image_url') {
    assert.equal(sanitized[0].user.content[1].image_url.url, '<image omitted>');
  }
});

test('the default user-agent names the running build, not a literal', () => {
  // The version is the server's; a second copy here would drift from OMCPA_VERSION and
  // the panel would name a build the deployment is not.
  assert.equal(playgroundUserAgent('v0.1.0-dev'), 'Oh-My-CPA/0.1.0-dev');
  assert.equal(playgroundUserAgent('v1.2.3'), 'Oh-My-CPA/1.2.3');
  assert.equal(playgroundUserAgent('1.2.3'), 'Oh-My-CPA/1.2.3', 'a leading v is a tag spelling');
  assert.equal(playgroundUserAgent('v0.1.0-demo'), 'Oh-My-CPA/0.1.0-demo', 'a build suffix survives');
  // An absent or non-token version falls back rather than emitting a header a parser cannot
  // read back or, worse, forging a second product pair with a `/`.
  for (const value of [undefined, '', '   ', 'v', 'bad value', 'bad/1.0', 'v1\u0000', 'v1\nX-Injected: 1', '-1.0']) {
    assert.equal(playgroundUserAgent(value), 'Oh-My-CPA/0.1.0', `value=${JSON.stringify(value)}`);
  }
  // The separators releases actually use stay legal.
  assert.equal(playgroundUserAgent('v1.2.3-rc.1+build.7'), 'Oh-My-CPA/1.2.3-rc.1+build.7');
});

test('the effective model follows the override everywhere it is named', () => {
  // The selector is not always the model that was called: `custom_body` outranks it. Every
  // surface that names or filters by the model reads this, so a turn cannot be labelled with
  // one model and filtered by another.
  const request = { ...makeTurn().request, model: 'selected', custom_body: { model: 'overridden' } as Record<string, unknown> };
  assert.equal(effectiveModel(request), 'overridden');

  // A blank or non-string override is not a model, so the selection stands.
  for (const override of ['   ', 42, null, undefined, {}]) {
    assert.equal(effectiveModel({ ...request, custom_body: { model: override } as Record<string, unknown> }), 'selected', JSON.stringify(override));
  }
  // No override at all is the ordinary case.
  assert.equal(effectiveModel(makeTurn().request), 'alias/model');
});

test('a stored session carries no oversized image bytes anywhere in the turn', () => {
  // Redacting only `turn.user.content` left the same bytes in `turn.request.messages`, which
  // is the snapshot the turn was built from and carries every earlier turn's images as
  // history - so the copies that weighed the most were the ones that were kept.
  const oversized = 'data:image/png;base64,' + 'A'.repeat(STORED_IMAGE_URL_LIMIT + 1);
  const small = 'data:image/png;base64,' + 'B'.repeat(64);
  const turn = {
    ...makeTurn(),
    user: { role: 'user' as const, content: [{ type: 'text' as const, text: 'hi' }, { type: 'image_url' as const, image_url: { url: oversized } }] },
    request: {
      ...makeTurn().request,
      messages: [{ role: 'user' as const, content: [{ type: 'image_url' as const, image_url: { url: oversized } }] }],
      custom_body: { nested: { deep: oversized } } as Record<string, unknown>,
    },
  };
  const stored = JSON.stringify(sanitizeTurnsForStorage([turn]));
  assert.equal(stored.includes('A'.repeat(STORED_IMAGE_URL_LIMIT + 1)), false, 'oversized bytes must not survive anywhere');
  assert.equal(stored.includes('"<image omitted>"'), true, 'the placeholder marks where an image was');

  // A small image is still stored, so a retry against it keeps working.
  const withSmall = { ...turn, user: { role: 'user' as const, content: [{ type: 'image_url' as const, image_url: { url: small } }] }, request: { ...turn.request, messages: [], custom_body: undefined } };
  const storedSmall = JSON.stringify(sanitizeTurnsForStorage([withSmall]));
  assert.equal(storedSmall.includes(small), true, 'an image under the limit is kept');
});

test('a restored conversation replays without unusable image URLs', () => {
  // A redacted placeholder is not a URL. Replaying it would make the gateway reject the whole
  // request as `invalid_image`, so the image is dropped - and a turn that was only an image is
  // dropped with it, because a message with no content is not a message.
  const oversized = 'data:image/png;base64,' + 'A'.repeat(STORED_IMAGE_URL_LIMIT + 1);
  const textTurn = {
    ...makeTurn(), status: 'success' as const, reply: 'answer',
    user: { role: 'user' as const, content: [{ type: 'text' as const, text: 'hi' }, { type: 'image_url' as const, image_url: { url: oversized } }] },
  };
  const imageOnlyTurn = { ...makeTurn(), id: 'only-image', user: { role: 'user' as const, content: [{ type: 'image_url' as const, image_url: { url: oversized } }] } };
  const history = buildHistory(sanitizeTurnsForStorage([textTurn, imageOnlyTurn]));
  const types = history.flatMap(message => message.content.map(part => part.type));
  assert.equal(types.includes('image_url'), false, 'no unusable image URL is replayed');
  assert.equal(types.includes('text'), true, 'the text that is still available is replayed');
  for (const message of history) assert.notEqual(message.content.length, 0, 'no empty message is replayed');
  // In memory, before redaction, the image is still replayed: the drop is about restoration.
  assert.equal(buildHistory([textTurn]).some(message => message.content.some(part => part.type === 'image_url')), true);
});

test('session restoration rejects malformed nested turns without crashing later consumers', () => {
  const valid = makeTurn();
  for (const bad of [
    { ...valid, user: null }, { ...valid, user: { role: 'user', content: [{}] } },
    { ...valid, request: {} }, { ...valid, request: { ...valid.request, messages: [null] } },
    { ...valid, status: 'invented' }, { ...valid, usage: { total_tokens: 'wrong' } },
    { ...valid, reply: {} }, { ...valid, thought: {} }, { ...valid, requestID: 42 },
  ]) assert.equal(parsePlaygroundSession({ turns: [bad, valid] })?.turns?.length, 1);
  const withReasoning = { ...valid, usage: { completion_tokens: 10, reasoning_tokens: 7, total_tokens: 20 } };
  assert.equal(parsePlaygroundSession({ turns: [withReasoning] })?.turns?.[0].usage?.reasoning_tokens, 7);
  // A restored turn keeps the id its drill-down needs.
  const withID = { ...valid, requestID: '0000002a', events: [{ type: 'request', request_id: '0000002a' }, { type: 'request', request_id: 42 }] };
  const restored = parsePlaygroundSession(JSON.parse(JSON.stringify({ turns: [withID] })))?.turns?.[0];
  assert.equal(restored?.requestID, '0000002a');
  assert.deepEqual(restored?.events, [{ type: 'request', request_id: '0000002a' }]);
});
test('storage redacts diagnostics and avoids quadratic historical snapshots', () => {
  const turns = Array.from({ length: 10 }, (_, index) => ({ ...makeTurn(), id: String(index), request: { ...makeTurn().request, messages: Array(index + 1).fill(makeTurn().user) } }));
  turns[0].events = [{ type: 'delta', content: 'data:image/png;base64,' + 'A'.repeat(STORED_IMAGE_URL_LIMIT + 1) }];
  const stored = sanitizeTurnsForStorage(turns);
  assert.equal(stored[0].events[0].content, '<image omitted>');
  assert.equal(stored[8].request.messages.length, 1);
  assert.equal(stored[8].hasOmittedHistory, true);
  assert.equal(stored[9].request.messages.length, 10);
  assert.equal(turns[8].request.messages.length, 9);
});

test('the custom body is one JSON object or nothing, and says which as it is typed', () => {
  assert.deepEqual(readCustomBody(''), { ok: true });
  assert.deepEqual(readCustomBody('   '), { ok: true });
  assert.deepEqual(readCustomBody('{"seed": 42}'), { ok: true, value: { seed: 42 } });
  for (const invalid of ['[1, 2]', '42', 'null', '"text"', '{"seed":', 'seed: 42']) {
    assert.deepEqual(readCustomBody(invalid), { ok: false }, invalid);
  }
});

test('an unset parameter is left out of the request so the model default applies', () => {
  const user = { role: 'user' as const, content: [{ type: 'text' as const, text: 'hi' }] };
  const target = { fingerprint: 'hmac:key', model: 'alias', endpoint: 'chat' as const };
  const minimal = buildChatRequest(target, DEFAULT_PLAYGROUND_PARAMETERS, undefined, [], user);
  // Chat Completions is the default and is left out, so a turn stored before the endpoint could
  // be chosen and a new one read the same.
  assert.deepEqual(Object.keys(minimal).sort(), ['client_key_fingerprint', 'messages', 'model']);
  assert.equal(buildChatRequest({ ...target, endpoint: 'responses' }, DEFAULT_PLAYGROUND_PARAMETERS, undefined, [], user).endpoint, 'responses');
  const full = buildChatRequest(target, {
    systemPrompt: 'be brief', reasoningEffort: ' high ', temperature: 0, topP: 0.5, maxTokens: 64, userAgent: ' Client/1 ', customBody: '{"seed":1}',
  }, { seed: 1 }, [], user);
  // Zero is a value, not an absence: a temperature of 0 must reach the gateway.
  assert.equal(full.temperature, 0);
  assert.equal(full.reasoning_effort, 'high');
  assert.equal(full.user_agent, 'Client/1');
  assert.deepEqual(full.custom_body, { seed: 1 });
});

test('the stored session round-trips the parameters, and reset means every field is at its default', () => {
  const parameters = { ...DEFAULT_PLAYGROUND_PARAMETERS, systemPrompt: 'sys', temperature: 0.2, customBody: '{}' };
  const stored = parsePlaygroundSession(JSON.parse(JSON.stringify(sessionDocument({ fingerprint: 'fp', model: 'm', endpoint: 'messages' }, parameters, []))));
  assert.ok(stored);
  assert.deepEqual(parametersFromSession(stored), parameters);
  assert.equal(stored.client_key_fingerprint, 'fp');
  assert.equal(stored.endpoint, 'messages');
  assert.equal(parsePlaygroundSession({ endpoint: '/v1/embeddings' })?.endpoint, undefined);
  assert.equal(hasCustomParameters(parameters), true);
  assert.equal(hasCustomParameters(DEFAULT_PLAYGROUND_PARAMETERS), false);
  // Effort is chosen in the composer, so the panel's reset neither counts nor clears it.
  assert.equal(hasCustomParameters({ ...DEFAULT_PLAYGROUND_PARAMETERS, reasoningEffort: 'high' }), false);
});

test('the inspected request is the body its endpoint receives', () => {
  const image = 'data:image/png;base64,AAAA';
  const base = {
    client_key_fingerprint: 'fp', model: 'alias', system_prompt: 'be brief', reasoning_effort: 'high', max_tokens: 64, temperature: 0,
    messages: [
      { role: 'user' as const, content: [{ type: 'text' as const, text: 'look' }, { type: 'image_url' as const, image_url: { url: image } }] },
      { role: 'assistant' as const, content: [{ type: 'text' as const, text: 'seen' }] },
      { role: 'user' as const, content: [{ type: 'text' as const, text: 'again' }] },
    ],
    custom_body: { metadata: { trace: 'a' } },
  };

  const responses = actualRequest({ ...base, endpoint: 'responses' }) as Record<string, any>;
  assert.equal(responses.instructions, 'be brief');
  assert.equal(responses.max_output_tokens, 64);
  assert.equal(responses.temperature, 0);
  assert.deepEqual(responses.reasoning, { effort: 'high', summary: 'auto' });
  assert.deepEqual(responses.input[0].content, [{ type: 'input_text', text: 'look' }, { type: 'input_image', image_url: image }]);
  assert.equal(responses.input[1].content[0].type, 'output_text');
  assert.equal(responses.messages, undefined);
  assert.deepEqual(responses.metadata, { trace: 'a' });

  const messages = actualRequest({ ...base, endpoint: 'messages' }) as Record<string, any>;
  assert.equal(messages.system, 'be brief');
  assert.equal(messages.max_tokens, 64);
  assert.deepEqual(messages.thinking, { type: 'adaptive', display: 'summarized' });
  assert.deepEqual(messages.output_config, { effort: 'high' });
  assert.deepEqual(messages.messages[0].content[1], { type: 'image', source: { type: 'base64', media_type: 'image/png', data: 'AAAA' } });
  assert.equal(messages.messages.length, 3);
  // The schema requires a limit, and "none" is the one effort that means thinking is off.
  const bare = actualRequest({ ...base, endpoint: 'messages', max_tokens: undefined, reasoning_effort: 'none' }) as Record<string, any>;
  assert.equal(bare.max_tokens, 32768);
  assert.equal((actualRequest({ ...base, endpoint: 'messages', max_tokens: undefined }) as Record<string, any>).max_tokens, 64000);
  assert.deepEqual(bare.thinking, { type: 'disabled' });
  assert.equal(bare.output_config, undefined);

  // Image bytes never reach the panel, in either schema's spelling of an image.
  for (const endpoint of ['responses', 'messages'] as const) {
    const inspected = JSON.stringify(inspectRequest({ ...base, endpoint }));
    assert.equal(inspected.includes('AAAA'), false, endpoint);
    assert.equal(inspected.includes('base64 omitted'), true, endpoint);
  }
  const responsesCurl = buildCurl({ ...base, endpoint: 'responses' }, playgroundUserAgent());
  assert.equal(responsesCurl.includes('"$CPA_BASE_URL/v1/responses"'), true);
  assert.equal(responsesCurl.includes('anthropic-version'), false);
  const messagesCurl = buildCurl({ ...base, endpoint: 'messages' }, playgroundUserAgent());
  assert.equal(messagesCurl.includes('"$CPA_BASE_URL/v1/messages"') && messagesCurl.includes("-H 'anthropic-version: 2023-06-01'"), true);
  assert.equal(buildCurl(base, playgroundUserAgent()).includes('"$CPA_BASE_URL/v1/chat/completions"'), true);
});

test('a retry replays the snapshot and forgets what the failed attempt observed', () => {
  const failed = applyEvent(applyEvent(makeTurn(), { type: 'delta', content: 'partial' }), { type: 'error', code: 'upstream_timeout' });
  const retried = retriedTurn(failed, 'retry-id', 2000000);
  assert.equal(retried.request, failed.request);
  assert.equal(retried.status, 'running');
  assert.equal(retried.reply, '');
  assert.equal(retried.error, undefined);
  assert.equal(retried.startedAt, 2000000);
});

test('a turn whose image did not survive storage is recognised as unreplayable', () => {
  const turn = makeTurn();
  assert.equal(hasOmittedImage(turn), false);
  turn.request.messages[0].content.push({ type: 'image_url', image_url: { url: '<image omitted>' } });
  assert.equal(hasOmittedImage(turn), true);
});

test('the Playground compatibility export shares the neutral ID generator', () => {
  assert.equal(createID, sharedCreateID);
});

test('a machine error reads as one phrase: code, status in parentheses, then the parameter', async () => {
  const { formatErrorCode } = await import('../../src/shared/utils/format.ts');
  assert.equal(formatErrorCode({ code: 'invalid_request', status: 400, parameter: 'max_tokens' }), 'invalid_request (HTTP 400): max_tokens');
  assert.equal(formatErrorCode({ code: 'invalid_grant' }), 'invalid_grant');
  assert.equal(formatErrorCode({ status: 502 }), 'HTTP 502');
  assert.equal(formatErrorCode({ parameter: 'model' }), 'model');
});

// ── streaming infrastructure ─────────────────────────────────────────────────

function fakeScheduler() {
  let now = 0;
  let hidden = false;
  let nextHandle = 1;
  const frames = new Map<number, (time: number) => void>();
  const visibility = new Set<() => void>();
  return {
    scheduler: {
      requestFrame: (callback: (time: number) => void) => { const handle = nextHandle++; frames.set(handle, callback); return handle; },
      cancelFrame: (handle: number) => { frames.delete(handle); },
      now: () => now,
      isHidden: () => hidden,
      onVisibilityChange: (listener: () => void) => { visibility.add(listener); return () => visibility.delete(listener); },
    },
    /** Advances the clock by one 16ms frame and runs the frames that were waiting for it. */
    frame() {
      now += 16;
      const due = [...frames.entries()];
      frames.clear();
      for (const [, callback] of due) callback(now);
    },
    setHidden(value: boolean) { hidden = value; for (const listener of visibility) listener(); },
    pendingFrames: () => frames.size,
  };
}

test('a run store folds every event but commits at most once per 33ms frame window', () => {
  const clock = fakeScheduler();
  const store = createRunStore<string, string>((state, event) => state + event, '', clock.scheduler);
  let commits = 0;
  store.subscribe(() => { commits += 1; });
  for (const token of ['a', 'b', 'c']) store.dispatch(token);
  assert.equal(store.getSnapshot(), '', 'nothing is committed before a frame');
  assert.equal(store.getState(), 'abc', 'every event is folded at once');
  clock.frame();
  assert.equal(store.getSnapshot(), 'abc');
  assert.equal(commits, 1, 'three events, one commit');
  store.dispatch('d');
  clock.frame();
  assert.equal(store.getSnapshot(), 'abc', 'a frame inside the floor waits');
  clock.frame();
  assert.equal(store.getSnapshot(), 'abcd', 'the frame about 33ms after the last commit commits');
  assert.equal(commits, 2);
  assert.ok(RUN_STORE_MIN_COMMIT_MS >= 33);
  clock.frame();
  assert.equal(clock.pendingFrames(), 0, 'an idle store schedules no frames');
});

test('a hidden page commits nothing until it is shown, and flush and reset commit at once', () => {
  const clock = fakeScheduler();
  const store = createRunStore<number, number>((state, event) => state + event, 0, clock.scheduler);
  const stop = store.subscribe(() => {});
  clock.setHidden(true);
  store.dispatch(1);
  store.dispatch(2);
  clock.frame();
  assert.equal(store.getSnapshot(), 0, 'a background tab paints nothing');
  assert.equal(clock.pendingFrames(), 0);
  clock.setHidden(false);
  assert.equal(store.getSnapshot(), 3, 'becoming visible commits the trailing state');
  store.dispatch(4);
  store.flush();
  assert.equal(store.getSnapshot(), 7, 'a settle never loses its last frame');
  store.reset(100);
  assert.equal(store.getSnapshot(), 100);
  const identity = store.getSnapshot();
  store.flush();
  assert.equal(store.getSnapshot(), identity);
  stop();
  store.dispose();
});

test('shallow equality compares one level of keys', () => {
  assert.equal(shallowEqual({ a: 1, b: 'x' }, { a: 1, b: 'x' }), true);
  assert.equal(shallowEqual({ a: 1 }, { a: 2 }), false);
  assert.equal(shallowEqual([1, 2], [1, 2]), true);
  assert.equal(shallowEqual({ a: {} }, { a: {} }), false);
});

test('markdown splits into finished blocks only where a split cannot change the document', () => {
  const answer = '# Title\n\nFirst paragraph.\n\n```js\nconst a = 1;\n\nconst b = 2;\n```\n\n| a | b |\n| - | - |\n| 1 | 2 |\n\nTail still arr';
  const { stable, tail } = splitMarkdownBlocks(answer);
  assert.deepEqual(stable, ['# Title', 'First paragraph.', '```js\nconst a = 1;\n\nconst b = 2;\n```', '| a | b |\n| - | - |\n| 1 | 2 |']);
  assert.equal(tail, 'Tail still arr');
  assert.equal([...stable, tail].join('\n\n'), answer, 'blocks and tail reassemble the answer');

  assert.deepEqual(splitMarkdownBlocks('```\nopen fence\n\nstill code').stable, [], 'a blank line inside an open fence is not a boundary');
  assert.deepEqual(splitMarkdownBlocks('- one\n\n- two\n\nAfter\n').stable, ['- one\n\n- two'], 'a loose list stays one list');
  assert.deepEqual(splitMarkdownBlocks('1. step\n\n   continued\n\nNext\n').stable, ['1. step\n\n   continued'], 'indentation continues the item');
  assert.deepEqual(splitMarkdownBlocks('- item\n\n1').stable, [], 'after a list, a line still arriving decides nothing');
  assert.deepEqual(splitMarkdownBlocks('Para\n\n  1').stable, [], 'an indented line continues whatever it is');
  assert.deepEqual(splitMarkdownBlocks('> quote\n\nText\nmore').stable, ['> quote']);
  const growing = 'One.\n\nTwo.\n\nThr';
  const earlier = splitMarkdownBlocks(growing.slice(0, 9)).stable;
  assert.deepEqual(splitMarkdownBlocks(growing).stable.slice(0, earlier.length), earlier, 'finished blocks never change as text arrives');
  assert.equal(hasDocumentReferences('See [the docs][1].\n\n[1]: https://example.com'), true);
  assert.equal(hasDocumentReferences('A footnote[^1].'), true);
  assert.equal(hasDocumentReferences('Plain [link](https://example.com).'), false);
});

test('the streaming tail is mended for display without raw syntax flashing', () => {
  assert.equal(mendTail('```python\nprint(1)'), '```python\nprint(1)\n```');
  assert.equal(mendTail('~~~~\ncode\n'), '~~~~\ncode\n~~~~');
  assert.equal(mendTail('This is **bold'), 'This is **bold**');
  assert.equal(mendTail('Ends with **'), 'Ends with');
  assert.equal(mendTail('Some *italic'), 'Some *italic*');
  assert.equal(mendTail('* item one\n* item'), '* item one\n* item', 'list markers are not emphasis');
  assert.equal(mendTail('Run `npm'), 'Run `npm`');
  assert.equal(mendTail('See [the docs](https://exa'), 'See the docs');
  assert.equal(mendTail('See [the do'), 'See the do');
  assert.equal(mendTail('An image ![chart](https://'), 'An image');
  assert.equal(mendTail('Done [link](https://example.com) here'), 'Done [link](https://example.com) here');
  assert.equal(mendTail('snake_case_name stays'), 'snake_case_name stays');
  assert.equal(mendTail('Para one.\n\nTwo **b'), 'Para one.\n\nTwo **b**', 'only the open paragraph is mended');
});

test('recent models keep three call points, newest first, and read defensively', () => {
  assert.deepEqual(withRecentModel(['a', 'b', 'c'], 'b'), ['b', 'a', 'c']);
  assert.deepEqual(withRecentModel(['a', 'b', 'c'], 'd'), ['d', 'a', 'b']);
  assert.deepEqual(withRecentModel(['a'], '  '), ['a']);
  assert.deepEqual(parseRecentModels('["x","x",1,"y","z","w"]'), ['x', 'y', 'z']);
  assert.deepEqual(parseRecentModels('{"x":1}'), []);
  assert.deepEqual(parseRecentModels('not json'), []);
  assert.equal(RECENT_MODELS_LIMIT, 3);
});

// ── the cockpit ──────────────────────────────────────────────────────────────

test('events are stamped with receive offsets and sized without an encoder', () => {
  for (const text of ['ascii', 'é', '中文', '😀', 'mixed é 中 😀 end', '\ud800']) {
    assert.equal(utf8ByteLength(text), new TextEncoder().encode(text).byteLength, text);
  }
  let turn = makeTurn();
  turn = applyEvent(turn, { type: 'meta', started_at_ms: 1 }, turn.startedAt + 120);
  turn = applyEvent(turn, { type: 'delta', content: 'hé' }, turn.startedAt + 400);
  assert.deepEqual(turn.events.map(event => event.at_ms), [120, 400]);
  assert.equal(turn.eventBytes, turn.events.reduce((sum, event) => sum + new TextEncoder().encode(JSON.stringify(event)).byteLength, 0));
  const early = applyEvent(makeTurn(), { type: 'delta', content: 'x' }, 0);
  assert.equal(early.events[0].at_ms, 0, 'a clock behind the start never reads negative');
});

test('the server-quoted cost is kept, an unpriced turn says so, and both survive storage', () => {
  const priced = applyEvent(makeTurn(), { type: 'done', finish_reason: 'stop', duration_ms: 10, cost_nanos: 4_200_000, priced: true }, 1000100);
  assert.equal(priced.costNanos, 4_200_000);
  assert.equal(priced.isPriced, true);
  const unpriced = applyEvent(makeTurn(), { type: 'done', cost_nanos: 0, priced: false }, 1000100);
  assert.equal(unpriced.isPriced, false);
  assert.equal(unpriced.costNanos, undefined, 'an unpriced turn is not free');
  const silent = applyEvent(makeTurn(), { type: 'done' }, 1000100);
  assert.equal(silent.isPriced, undefined);
  assert.equal(silent.costNanos, undefined);

  const rerun = rerunTurn(priced, { fingerprint: 'fingerprint', model: 'other', keyLabel: 'k' }, 'r1', 1);
  const restored = parsePlaygroundSession(JSON.parse(JSON.stringify({ turns: [priced, unpriced, { ...rerun, status: 'success' }] })));
  assert.equal(restored?.turns?.[0].costNanos, 4_200_000);
  assert.equal(restored?.turns?.[0].events.at(-1)?.cost_nanos, 4_200_000);
  assert.equal(restored?.turns?.[0].events.at(-1)?.at_ms, 100);
  assert.equal(restored?.turns?.[1].isPriced, false);
  assert.equal(restored?.turns?.[2].rerunOf, 'test');
  const malformed = parsePlaygroundSession({ turns: [{ ...priced, costNanos: 'free' }, { ...priced, isPriced: 'yes' }, { ...priced, events: [{ type: 'done', priced: 'no' }] }] });
  assert.equal(malformed?.turns?.length, 1, 'malformed cost fields reject the turn');
  assert.deepEqual(malformed?.turns?.[0].events, [], 'a malformed event is dropped from a kept turn');
});

test('a re-run asks the same question of another model and keeps one answer in the history', () => {
  const first = { ...applyEvent(applyEvent(makeTurn(), { type: 'delta', content: 'A' }), { type: 'done' }), id: 'first' };
  first.request.custom_body = { model: 'pinned', seed: 1 };
  const rerun = rerunTurn(first, { fingerprint: 'other-key', model: 'model-b', keyLabel: 'Other key' }, 'second', 5);
  assert.equal(rerun.request.model, 'model-b');
  assert.equal(rerun.request.client_key_fingerprint, 'other-key');
  assert.deepEqual(rerun.request.custom_body, { seed: 1 }, 'a pinned model would make the comparison a repeat');
  assert.equal(effectiveModel(rerun.request), 'model-b');
  assert.equal(rerun.keyLabel, 'Other key');
  assert.equal(rerun.rerunOf, 'first');
  assert.deepEqual(rerun.request.messages, first.request.messages);
  assert.equal(rerun.reply, '');
  assert.equal(rerun.status, 'running');
  assert.equal(first.request.custom_body.model, 'pinned', 'the original snapshot is untouched');
  const onlyPinned = rerunTurn({ ...first, request: { ...first.request, custom_body: { model: 'x' } } }, { fingerprint: 'f', model: 'm', keyLabel: '' }, 'z', 1);
  assert.equal('custom_body' in onlyPinned.request, false);

  const second = { ...applyEvent(applyEvent(rerun, { type: 'delta', content: 'B' }), { type: 'done' }) };
  const third = rerunTurn(second, { fingerprint: 'f', model: 'model-c', keyLabel: '' }, 'third', 6);
  assert.equal(third.rerunOf, 'first', 'every member names the family\'s first turn');
  const history = buildHistory([first, second]);
  assert.equal(history.length, 2, 'the question is asked once');
  assert.deepEqual(history[1].content, [{ type: 'text', text: 'B' }], 'the newest answer carries the conversation on');
  assert.deepEqual(rerunSiblings([first, second, third], first).map(turn => turn.id), ['second'], 'running siblings are not compared yet');
  assert.equal(retriedTurn(second, 'again', 7).rerunOf, 'first', 'a retried re-run stays in its family');
  assert.equal(editedTurn(second, 'Other words', 'edited', 8).rerunOf, undefined, 'different words are a different question');
});

test('the live turn replaces its running placeholder, never a settled answer', () => {
  const placeholder = makeTurn();
  const other = { ...makeTurn(), id: 'other', status: 'success' as const };
  const live = applyEvent(placeholder, { type: 'delta', content: 'x' });
  const merged = withLiveTurn([other, placeholder], live);
  assert.equal(merged[0], other);
  assert.equal(merged[1], live);
  const settled = { ...live, status: 'success' as const };
  assert.equal(withLiveTurn([other, settled], live)[1], settled, 'a stale live frame never draws a finished answer as running');
  const turns = [other];
  assert.equal(withLiveTurn(turns, undefined), turns);
});

test('SDK snippets reproduce the request on the vendor SDK, reading the key from the environment', () => {
  const turn = makeTurn();
  turn.request.system_prompt = 'Be brief';
  turn.request.temperature = 0.2;
  turn.request.custom_body = { seed: 7, flag: true, nothing: null };
  turn.request.messages[0].content.push({ type: 'image_url', image_url: { url: 'data:image/png;base64,aW1hZ2UtYnl0ZXM=' } });
  for (const endpoint of [undefined, 'responses', 'messages'] as const) {
    const request = { ...turn.request, ...(endpoint ? { endpoint } : {}) };
    for (const snippet of [buildPythonSnippet(request, playgroundUserAgent()), buildTypeScriptSnippet(request, playgroundUserAgent())]) {
      assert.ok(snippet.includes('OMC_API_KEY'), 'the key is an environment variable');
      assert.ok(snippet.includes('OMC_BASE_URL'));
      assert.ok(!snippet.includes('fingerprint'), 'the console identity never leaves');
      assert.ok(!snippet.includes('aW1hZ2UtYnl0ZXM='), 'image bytes are omitted');
      assert.ok(snippet.includes('Oh-My-CPA/0.1.0'), 'the User-Agent the server sends');
    }
  }
  const chat = buildPythonSnippet(turn.request, playgroundUserAgent());
  assert.ok(chat.includes('from openai import OpenAI'));
  assert.ok(chat.includes('client.chat.completions.create('));
  assert.ok(chat.includes('"/v1"'));
  assert.ok(chat.includes('extra_body={'), 'fields without an SDK argument ride in extra_body');
  assert.ok(chat.includes('"seed": 7') && chat.includes('"flag": True') && chat.includes('"nothing": None'), 'JSON becomes Python literals');
  assert.ok(chat.includes('"stream_options"'));
  const responses = buildPythonSnippet({ ...turn.request, endpoint: 'responses' }, playgroundUserAgent());
  assert.ok(responses.includes('client.responses.create(') && responses.includes('input=['));
  assert.ok(responses.includes('"instructions": "Be brief"'));
  const messages = buildPythonSnippet({ ...turn.request, endpoint: 'messages', max_tokens: 900 }, playgroundUserAgent());
  assert.ok(messages.includes('from anthropic import Anthropic'));
  assert.ok(messages.includes('max_tokens=900'));
  assert.ok(!messages.includes('"max_tokens"'), 'max_tokens is the SDK argument, not an extra field');
  assert.ok(!messages.includes('+ "/v1"'), 'the Anthropic SDK adds /v1 itself');
  const typescript = buildTypeScriptSnippet({ ...turn.request, endpoint: 'messages' }, playgroundUserAgent());
  assert.ok(typescript.includes("import Anthropic from '@anthropic-ai/sdk';"));
  assert.ok(typescript.includes('"stream": true'));
  const openai = buildTypeScriptSnippet(turn.request, 'Custom/1');
  assert.ok(openai.includes("import OpenAI from 'openai';") && openai.includes('client.chat.completions.create({'));
  assert.ok(openai.includes('"seed": 7'));
});

test('the event timeline folds streamed text into runs with their size and span', () => {
  let turn = makeTurn();
  turn = applyEvent(turn, { type: 'meta', model: 'm' }, turn.startedAt + 50);
  turn = applyEvent(turn, { type: 'thought', content: 'hm' }, turn.startedAt + 100);
  turn = applyEvent(turn, { type: 'delta', content: 'Hé' }, turn.startedAt + 410);
  turn = applyEvent(turn, { type: 'delta', content: 'llo' }, turn.startedAt + 900);
  turn = applyEvent(turn, { type: 'delta', content: '!' }, turn.startedAt + 3200);
  turn = applyEvent(turn, { type: 'done', finish_reason: 'stop' }, turn.startedAt + 3300);
  const rows = coalesceEvents(turn.events);
  assert.deepEqual(rows.map(row => row.kind === 'chunks' ? `${row.type}x${row.count}` : row.event.type), ['meta', 'thoughtx1', 'deltax3', 'done']);
  const delta = rows[2];
  assert.ok(delta.kind === 'chunks');
  assert.equal(delta.text, 'Héllo!');
  assert.equal(delta.bytes, 7);
  assert.equal(delta.startMS, 410);
  assert.equal(delta.endMS, 3200);
  assert.equal(delta.index, 2, 'a run is keyed by its first event');
  assert.deepEqual(coalesceEvents([]), []);
});

test('a reply that is JSON offers a JSON view; prose does not', () => {
  assert.equal(replyJSON('{"a":1,"b":[true]}'), '{\n  "a": 1,\n  "b": [\n    true\n  ]\n}');
  assert.equal(replyJSON('```json\n[1, 2]\n```'), '[\n  1,\n  2\n]');
  assert.equal(replyJSON('```\n{"k": "v"}\n```'), '{\n  "k": "v"\n}');
  assert.equal(replyJSON('Here is JSON: {"a":1}'), undefined);
  assert.equal(replyJSON('42'), undefined, 'a bare value is not structured output');
  assert.equal(replyJSON('{broken'), undefined);
  assert.equal(replyJSON('```json\n{"a":1}\n```\nand more'), undefined);
});

test('the timing waterfall prefers the server clock and never runs backwards', () => {
  let turn = makeTurn();
  turn = applyEvent(turn, { type: 'meta' }, turn.startedAt + 80);
  turn = applyEvent(turn, { type: 'thought', content: 't' }, turn.startedAt + 300);
  turn = applyEvent(turn, { type: 'delta', content: 'a', first_content_ms: 250 }, turn.startedAt + 700);
  turn = applyEvent(turn, { type: 'done', duration_ms: 1500, first_content_ms: 250 }, turn.startedAt + 1600);
  const timeline = turnTimeline(turn);
  assert.deepEqual(timeline.marks.map(mark => [mark.key, mark.atMS]), [['sent', 0], ['accepted', 80], ['first_thought', 300], ['first_content', 300], ['done', 1500]]);
  assert.deepEqual(timeline.segments.map(segment => [segment.key, segment.endMS - segment.startMS]), [['accepted', 80], ['first_thought', 220], ['first_content', 0], ['done', 1200]]);
  assert.equal(timeline.totalMS, 1500);
  const running = turnTimeline(applyEvent(makeTurn(), { type: 'meta' }, 1000050));
  assert.deepEqual(running.marks.map(mark => mark.key), ['sent', 'accepted'], 'a running turn has no done mark');
  assert.ok(segmentColor(500)?.startsWith('color-mix('));
  assert.equal(telemetryText([{ label: 'TTFT', value: '412ms' }, { label: 'Total', value: '6.2s' }]), 'TTFT: 412ms\nTotal: 6.2s');
});

test('a failure names its fix: model, conversation, key, wait or setup', () => {
  assert.deepEqual(diagnoseError({ code: 'model_not_found' }, true), { sentence: 'pg.diagnosis.model', action: 'choose_model' });
  assert.equal(diagnoseError({ code: 'context_length_exceeded' }, true).action, 'new_chat');
  assert.equal(diagnoseError({ code: 'upstream_rejected', upstream_status: 401 }, true).action, 'manage_keys');
  assert.equal(diagnoseError({ code: 'gateway_auth_failed' }, true).action, 'manage_keys');
  assert.equal(diagnoseError({ code: 'upstream_rate_limited' }, true).action, 'retry');
  assert.equal(diagnoseError({ code: 'upstream_rejected', upstream_status: 429 }, false).action, undefined, 'retry needs a replayable turn');
  assert.equal(diagnoseError({ code: 'invalid_json' }, true).action, 'open_setup');
  assert.equal(diagnoseError({ code: 'invalid_parameters' }, true).action, 'open_setup');
  assert.equal(diagnoseError({ code: 'invalid_image' }, true).action, undefined);
  assert.deepEqual(diagnoseError({ code: 'stream_incomplete' }, true), { sentence: 'pg.error.incomplete', action: 'retry' });
});

test('presets are parsed defensively, capped, and know when the panel has drifted', () => {
  const parsed = parsePlaygroundPresets([
    { name: '  Terse  ', system_prompt: 'Be terse', temperature: 0.2, top_p: 'x', max_tokens: 100 },
    { name: 'Terse', system_prompt: 'duplicate' },
    { name: '' },
    'junk',
    { name: 'Body', custom_body: '{"seed":1}', user_agent: 'UA/1' },
  ]);
  assert.deepEqual(parsed, [
    { name: 'Terse', system_prompt: 'Be terse', temperature: 0.2, max_tokens: 100 },
    { name: 'Body', user_agent: 'UA/1', custom_body: '{"seed":1}' },
  ]);
  assert.equal(parsePlaygroundPresets({}), undefined);
  assert.equal(parsePlaygroundPresets(Array.from({ length: 30 }, (_, index) => ({ name: `p${index}` })))?.length, MAX_PLAYGROUND_PRESETS);

  const current = { ...DEFAULT_PLAYGROUND_PARAMETERS, reasoningEffort: 'high', temperature: 1.5 };
  const loaded = parametersFromPreset(parsed?.[0], current);
  assert.deepEqual(loaded, { ...DEFAULT_PLAYGROUND_PARAMETERS, reasoningEffort: 'high', systemPrompt: 'Be terse', temperature: 0.2, maxTokens: 100 },
    'every field the preset leaves out returns to the model default; the effort stays');
  assert.deepEqual(parametersFromPreset(undefined, current), { ...DEFAULT_PLAYGROUND_PARAMETERS, reasoningEffort: 'high' }, 'Model defaults is today\'s Reset');
  assert.equal(isPresetEdited(parsed?.[0], loaded), false);
  assert.equal(isPresetEdited(parsed?.[0], { ...loaded, temperature: 0.3 }), true);
  assert.equal(isPresetEdited(undefined, { ...DEFAULT_PLAYGROUND_PARAMETERS, reasoningEffort: 'low' }), false, 'effort is not part of a preset');
  assert.equal(matchingPreset(parsed ?? [], loaded)?.name, 'Terse');

  const saved = presetFromParameters(' Mine ', loaded);
  assert.deepEqual(saved, { name: 'Mine', system_prompt: 'Be terse', temperature: 0.2, max_tokens: 100 });
  const list = withPreset(parsed ?? [], saved);
  assert.deepEqual(list.map(preset => preset.name), ['Terse', 'Body', 'Mine']);
  assert.equal(withPreset(list, { name: 'Terse' })[0].system_prompt, undefined, 'saving under a name replaces in place');
  assert.deepEqual(withoutPreset(list, 'Body').map(preset => preset.name), ['Terse', 'Mine']);
  const full = Array.from({ length: MAX_PLAYGROUND_PRESETS }, (_, index) => ({ name: `p${index}` }));
  assert.equal(canSavePreset(full, 'new'), false);
  assert.equal(canSavePreset(full, 'p3'), true, 'replacing needs no free slot');
  assert.equal(canSavePreset([], '   '), false);
  assert.equal(PLAYGROUND_PRESETS_PREFERENCE, 'playground_presets');
});

test('buildHistory keeps an earlier successful reply when a later re-run fails or is cancelled', () => {
  const first: Turn = {
    ...makeTurn(),
    id: 'turn-1',
    status: 'success',
    reply: 'Good answer from model A',
  };
  const failedRerun: Turn = {
    ...makeTurn(),
    id: 'turn-2',
    rerunOf: 'turn-1',
    status: 'error',
    reply: '',
  };
  const cancelledRerun: Turn = {
    ...makeTurn(),
    id: 'turn-3',
    rerunOf: 'turn-1',
    status: 'cancelled',
    reply: 'partial',
  };
  const history = buildHistory([first, failedRerun, cancelledRerun]);
  assert.equal(history.length, 2);
  assert.equal(history[0].role, 'user');
  assert.equal(history[1].role, 'assistant');
  assert.equal(history[1].content[0].type === 'text' ? history[1].content[0].text : '', 'Good answer from model A');
});

test('runStore survives StrictMode dispose-then-resubscribe and never leaks listeners while unsubscribed', () => {
  let activeVisibilityListeners = 0;
  const clock = fakeScheduler();
  const trackedScheduler = {
    ...clock.scheduler,
    onVisibilityChange: (listener: () => void) => {
      activeVisibilityListeners += 1;
      const off = clock.scheduler.onVisibilityChange(listener);
      return () => { activeVisibilityListeners -= 1; off(); };
    },
  };
  const store = createRunStore<number, number>((state, event) => state + event, 0, trackedScheduler);
  assert.equal(activeVisibilityListeners, 0, 'unsubscribed store attaches no visibility listener');
  store.dispatch(1);
  assert.equal(activeVisibilityListeners, 0, 'dispatching without subscribers attaches no visibility listener');
  store.flush();
  const stop1 = store.subscribe(() => {});
  assert.equal(activeVisibilityListeners, 1);
  stop1();
  assert.equal(activeVisibilityListeners, 0);
  store.dispose();
  // StrictMode remounts and re-subscribes on the same store instance.
  let commits = 0;
  const stop2 = store.subscribe(() => { commits += 1; });
  assert.equal(activeVisibilityListeners, 1);
  clock.setHidden(true);
  store.dispatch(5);
  assert.equal(store.getSnapshot(), 1);
  clock.setHidden(false);
  assert.equal(store.getSnapshot(), 6, 'visibility listener re-attached after StrictMode dispose');
  assert.equal(commits, 1);
  stop2();
  assert.equal(activeVisibilityListeners, 0);
  store.dispose();
});

test('model picker groups call points by maker, newest generation first, and filters by name or maker', () => {
  const models = [
    'custom-b',
    'aistudio/gemini-3.5-flash-lite',
    'gemini-4-neon',
    'gemini-3.5-flash-lite',
    'gemini-2.5-pro',
    'claude-sonnet-4-6',
    'claude-opus-4-6',
    'deepseek-v4.1-flash',
    'openai/gpt-5.4',
    'gpt-5.4',
    'custom-a',
    'custom-b',
  ];
  const groups = groupCallPointsByMaker(models);
  assert.deepEqual(
    groups.map(group => [group.id, group.maker?.name, group.models]),
    [
      ['google', 'Google', ['gemini-4-neon', 'gemini-3.5-flash-lite', 'aistudio/gemini-3.5-flash-lite', 'gemini-2.5-pro']],
      ['anthropic', 'Anthropic', ['claude-opus-4-6', 'claude-sonnet-4-6']],
      ['openai', 'OpenAI', ['gpt-5.4', 'openai/gpt-5.4']],
      ['deepseek', 'DeepSeek', ['deepseek-v4.1-flash']],
      [OTHER_MAKERS, undefined, ['custom-a', 'custom-b']],
    ],
  );
  // Searching by maker name finds that maker's models without losing group identity.
  assert.deepEqual(
    groupCallPointsByMaker(models, 'google').map(group => [group.id, group.models]),
    [['google', ['gemini-4-neon', 'gemini-3.5-flash-lite', 'aistudio/gemini-3.5-flash-lite', 'gemini-2.5-pro']]],
  );
  // Searching keeps full-list maker order (Google leads DeepSeek even when both have 1 match) and drops emptied makers.
  assert.deepEqual(
    groupCallPointsByMaker(models, 'flash').map(group => [group.id, group.models]),
    [
      ['google', ['gemini-3.5-flash-lite', 'aistudio/gemini-3.5-flash-lite']],
      ['deepseek', ['deepseek-v4.1-flash']],
    ],
  );
  assert.deepEqual(groupCallPointsByMaker([], 'gpt'), []);
});

test('reasoning effort presets omit ultra, include minimal, and validate custom values to the gateway rule', () => {
  assert.deepEqual(EFFORT_LEVELS, ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']);
  assert.equal(isValidReasoningEffort('auto'), true);
  assert.equal(isValidReasoningEffort('  budget_4096  '), true);
  assert.equal(isValidReasoningEffort('a'.repeat(MAX_REASONING_EFFORT_LENGTH)), true);
  assert.equal(isValidReasoningEffort(''), false);
  assert.equal(isValidReasoningEffort('   '), false);
  assert.equal(isValidReasoningEffort('a'.repeat(MAX_REASONING_EFFORT_LENGTH + 1)), false);
  assert.equal(isValidReasoningEffort('极高'), false);
  assert.equal(isValidReasoningEffort('high\nX-Injected: 1'), false);
});
