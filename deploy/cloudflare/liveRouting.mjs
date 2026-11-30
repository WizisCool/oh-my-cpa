/**
 * The demonstration's live traffic.
 *
 * Every other answer the demonstration gives is a capture re-based onto the viewer's
 * clock, and for a report that is enough. The live routing panel is not a report: it
 * plays each request as it lands, and it only learns that one landed when a read
 * returns a record newer than the last. A capture re-based on every read never does, so
 * the panel sat still - a map of a minute in which nothing ever happened.
 *
 * So this module is a small gateway that is always busy. Traffic is a pure function of
 * the wall clock: time is cut into slots, and each slot's requests come from a generator
 * seeded with the slot's number. Two reads - by one viewer seconds apart, or by two
 * viewers anywhere - therefore agree on every request in the overlap, which is what lets
 * the console's `after` cursor and its rolling minute work against it exactly as they
 * work against CPA. There is no state to keep and nothing to drift.
 *
 * What it imitates is a small team's gateway, told as a slow rotation so the map is never a
 * tangle. One route always runs - the Codex CLI on gpt-6-astra, spread over two Codex
 * accounts - and beside it a cast of short routes takes turns: every 36 seconds one
 * starts and the one before it falls quiet. A route that falls quiet stays on the map
 * until its last request leaves the rolling minute and then fades, so at any moment the
 * map holds the standing route and the last three turns: at most three clients, three
 * models and four credentials. Between them the turns show a client joining and leaving,
 * one model spread over two credentials and two models sharing one. Every request
 * succeeds: the demonstration shows routing, not upstream incidents.
 */

/** The window the panel holds, as CPA's routing read reports it. */
export const WINDOW_MS = 60_000;

/** One slot of the clock; each holds at most one request start. */
const SLOT_MS = 500;

/**
 * The longest a request can take. A read looks back this far past the window, so a
 * request that started before the window but finished inside it is still found.
 */
const MAX_REQUEST_MS = 6_000;

/**
 * The credentials, as the rest of the dataset names them: the auth indexes are the ones
 * the credential list and the provider list carry, so the panel resolves each to the
 * same name, icon and key mask a visitor sees on those pages.
 */
const CREDENTIALS = {
  'auth-ds-01': {
    provider: 'openai-compatible-deepseek',
    auth_type: 'api_key',
    provider_key_mask: 'relay-de••••••••mary',
  },
  'auth-claude-01': { provider: 'claude', auth_type: 'oauth' },
  'auth-antigravity-01': { provider: 'antigravity', auth_type: 'oauth' },
  'auth-codex-01': { provider: 'codex', auth_type: 'oauth' },
  'auth-codex-02': { provider: 'codex', auth_type: 'oauth' },
};

/**
 * The models callers ask for and the shape of a typical answer. Prices are per million
 * tokens, taken from the price book the demonstration serves; a model the book does not
 * list is recorded as unpriced, as it would be on a real deployment.
 */
const MODELS = {
  'claude-opus-5.5': {
    latency: [1400, 4600],
    ttftShare: [0.25, 0.45],
    input: [9000, 42000],
    output: [400, 2600],
    reasoningEffort: 'xhigh',
    price: { input: 4, output: 20, cacheRead: 0.2, cacheWrite: 5, versionId: 20 },
  },
  'gpt-6-astra': {
    latency: [900, 3800],
    ttftShare: [0.2, 0.4],
    input: [6000, 36000],
    output: [300, 2200],
    reasoningEffort: 'high',
    price: { input: 10, output: 50, cacheRead: 1, cacheWrite: 12.5, versionId: 28 },
  },
  'gemini-4-hydrogen': {
    latency: [800, 3200],
    ttftShare: [0.15, 0.35],
    input: [5000, 30000],
    output: [300, 2000],
  },
  'deepseek-v4.1-flash-1017': {
    latency: [450, 1900],
    ttftShare: [0.15, 0.3],
    input: [3000, 24000],
    output: [200, 1800],
    price: { input: 0.15, output: 0.6, cacheRead: 0.003, cacheWrite: 0.15, versionId: 12 },
  },
};

/** A route: who calls, which model, and the credentials CPA spreads it over. */
const STANDING_ROUTE = { client: 'codex-cli', model: 'gpt-6-astra', pool: ['auth-codex-01', 'auth-codex-02'] };

/**
 * The routes that take turns beside the standing one, in order. Any three in a row, with
 * the standing route, stay within three clients, three models and four credentials.
 */
const TURNS = [
  { client: 'claude-code', model: 'claude-opus-5.5', pool: ['auth-claude-01'] },
  // Claude Opus now also reaches Antigravity: one model, two credentials.
  { client: 'claude-code', model: 'claude-opus-5.5', pool: ['auth-antigravity-01'] },
  // OpenCode joins on Gemini, which Antigravity also serves: two models, one credential.
  { client: 'opencode', model: 'gemini-4-hydrogen', pool: ['auth-antigravity-01'] },
  // OpenCode moves to the standing model: two clients on one model.
  { client: 'opencode', model: 'gpt-6-astra', pool: ['auth-codex-01'] },
  { client: 'python-httpx', model: 'deepseek-v4.1-flash-1017', pool: ['auth-ds-01'] },
  { client: 'python-httpx', model: 'gpt-6-astra', pool: ['auth-codex-02'] },
];

/**
 * How long each turn runs before the next starts. A minute's window, plus the longest a
 * request takes, must never reach back into a fourth turn: (60 + 6) / 36 < 2, so it
 * spans at most three.
 */
const TURN_MS = 36_000;

/** The share of requests the standing route carries. */
const STANDING_SHARE = 0.5;

/** mulberry32: small, fast, and good enough to make traffic look unplanned. */
function generator(seed) {
  let state = seed >>> 0;
  return () => {
    state = (state + 0x6d2b79f5) >>> 0;
    let mixed = state;
    mixed = Math.imul(mixed ^ (mixed >>> 15), mixed | 1);
    mixed ^= mixed + Math.imul(mixed ^ (mixed >>> 7), mixed | 61);
    return ((mixed ^ (mixed >>> 14)) >>> 0) / 4294967296;
  };
}

function seedOf(slot, salt) {
  // Slot numbers exceed 32 bits' worth of nothing in particular, so they are folded
  // with a multiplier rather than truncated: neighbouring slots must not share a seed.
  return Math.imul((slot % 0x7fffffff) ^ salt, 0x9e3779b1) ^ Math.floor(slot / 0x7fffffff);
}

const between = (random, [low, high]) => low + random() * (high - low);
const integerBetween = (random, range) => Math.round(between(random, range));
const pick = (random, items) => items[Math.floor(random() * items.length)];

/**
 * How busy the gateway is at an instant, as the chance that a slot starts a request.
 * Two slow waves on different periods make the rate drift between a trickle and a small
 * burst without ever repeating on a cycle a visitor would notice.
 */
function intensityAt(ms) {
  const slow = Math.sin((2 * Math.PI * ms) / 53_000);
  const quick = Math.sin((2 * Math.PI * ms) / 17_000 + 1.3);
  return Math.min(0.85, Math.max(0.18, 0.46 + 0.22 * slow + 0.12 * quick));
}

function turnAt(ms) {
  const index = Math.floor(ms / TURN_MS) % TURNS.length;
  return TURNS[(index + TURNS.length) % TURNS.length];
}

const callersByDataset = new WeakMap();

/** The callers by client, taken from the captured traffic so the keys match the key table. */
function callersOf(dataset) {
  const known = callersByDataset.get(dataset);
  if (known) return known;
  const captured = JSON.parse(dataset.responses['usage-routing'].body).records;
  const seen = new Map();
  for (const record of captured) {
    if (!record.api_group_key || seen.has(record.api_group_key)) continue;
    seen.set(record.api_group_key, {
      api_group_key: record.api_group_key,
      api_group_label: record.api_group_label,
      api_key_mask: record.api_key_mask,
      api_key_alias: record.api_key_alias,
      user_agent: record.user_agent,
      client_agent: record.client_agent,
      client_agent_category: record.client_agent_category,
    });
  }
  const callers = new Map([...seen.values()].map((caller) => [caller.client_agent, caller]));
  callersByDataset.set(dataset, callers);
  return callers;
}

/**
 * The record id of an attempt.
 *
 * CPA numbers records in the order they are stored, which is the order attempts finish,
 * and the console's cursor depends on that: it asks for everything after the newest id
 * it holds. So the id leads with the finishing instant, and the slot makes it
 * unique - two slots sixteen apart are eight seconds apart, longer than any two
 * latencies differ, so they cannot finish on the same millisecond.
 */
function recordIdOf(finishedMs, slot) {
  return finishedMs * 32 + (slot % 16) * 2;
}

function tokensFor(random, spec) {
  const input = integerBetween(random, spec.input);
  const output = integerBetween(random, spec.output);
  const cacheRead = Math.round(input * between(random, [0.3, 0.75]));
  const cacheCreation = Math.round(input * between(random, [0, 0.12]));
  return {
    input,
    output,
    reasoning: spec.reasoningEffort ? Math.round(output * between(random, [0.2, 0.5])) : 0,
    cached: cacheRead,
    cache_read: cacheRead,
    cache_creation: cacheCreation,
    total: input + output,
  };
}

function pricingFor(spec, tokens) {
  if (!spec.price) return { pricing_status: 'unpriced' };
  const { price } = spec;
  const fresh = Math.max(0, tokens.input - tokens.cache_read - tokens.cache_creation);
  const cost = (fresh * price.input + tokens.output * price.output + tokens.cache_read * price.cacheRead
    + tokens.cache_creation * price.cacheWrite) / 1_000_000;
  return { pricing_status: 'priced', price_version_id: price.versionId, cost_usd: Math.round(cost * 1e8) / 1e8 };
}

/**
 * The request a slot starts, as the attempt CPA records for it, or nothing: the slot
 * draws from the rate, then between the standing route and the turn under way, then a
 * credential from the route's pool.
 */
function requestOfSlot(slot, callers) {
  const slotStartMs = slot * SLOT_MS;
  const random = generator(seedOf(slot, 0x2b7f));
  if (random() >= intensityAt(slotStartMs)) return [];
  const startedMs = slotStartMs + Math.floor(random() * SLOT_MS);
  const route = random() < STANDING_SHARE ? STANDING_ROUTE : turnAt(startedMs);
  const spec = MODELS[route.model];
  const caller = callers.get(route.client);
  const authIndex = pick(random, route.pool);
  const credential = CREDENTIALS[authIndex];
  const requestId = `req_live_${slot.toString(36)}`;
  const latencyMs = integerBetween(random, spec.latency);
  const tokens = tokensFor(random, spec);
  return [{
    id: recordIdOf(startedMs + latencyMs, slot),
    event_key: `${requestId}_0`,
    request_id: requestId,
    timestamp_ms: startedMs,
    latency_ms: latencyMs,
    ttft_ms: Math.round(latencyMs * between(random, spec.ttftShare)),
    model: route.model,
    response_model: route.model,
    provider: credential.provider,
    auth_index: authIndex,
    auth_type: credential.auth_type,
    provider_key_mask: credential.provider_key_mask,
    executor_type: 'gateway',
    ...caller,
    reasoning_effort: spec.reasoningEffort,
    service_tier: 'default',
    response_service_tier: 'default',
    resolved_service_tier: 'default',
    resolved_service_tier_source: credential.provider === 'codex' ? 'request' : 'response',
    failed: false,
    generate: true,
    stream: true,
    tokens,
    // The detail view answers from the captured record, so a live record offers none.
    has_request_log: false,
    ...pricingFor(spec, tokens),
  }];
}

/**
 * Every attempt that finished in [fromMs, toMs], newest first.
 *
 * An attempt still running at `toMs` is not returned: CPA records an attempt when it
 * ends, so a reader cannot know of it yet.
 */
export function attemptsBetween(fromMs, toMs, dataset) {
  const callers = callersOf(dataset);
  const records = [];
  const firstSlot = Math.floor((fromMs - MAX_REQUEST_MS) / SLOT_MS);
  const lastSlot = Math.floor(toMs / SLOT_MS);
  for (let slot = firstSlot; slot <= lastSlot; slot++) {
    for (const record of requestOfSlot(slot, callers)) {
      const finishedMs = record.timestamp_ms + record.latency_ms;
      if (finishedMs >= fromMs && finishedMs <= toMs) records.push(record);
    }
  }
  return records.sort((left, right) => right.id - left.id);
}

/**
 * The routing read: the last minute's attempts, or those recorded after `afterId` - the
 * shape `GET /usage/routing` answers with. No credential is ever resting.
 */
export function routingAt(nowMs, afterId, dataset) {
  const all = attemptsBetween(nowMs - WINDOW_MS, nowMs, dataset);
  const records = afterId === undefined ? all : all.filter((record) => record.id > afterId);
  return { as_of_ms: nowMs, window_ms: WINDOW_MS, records, has_more: false, cooldowns: [] };
}

/**
 * When the live stream tells the console to read, for the attempts recorded in
 * (fromMs, toMs], ascending.
 *
 * Like the gateway's coalescing hub, a burst costs one read: an attempt recorded at or
 * before a signal already scheduled is found by that signal's read, so it schedules
 * nothing, and the next signal waits at least `minGapMs` after the last.
 */
export function signalInstantsBetween(fromMs, toMs, dataset, minGapMs) {
  const recorded = attemptsBetween(fromMs, toMs, dataset)
    .map((record) => record.timestamp_ms + record.latency_ms)
    .filter((instant) => instant > fromMs)
    .sort((left, right) => left - right);
  const signals = [];
  let last = -Infinity;
  for (const instant of recorded) {
    if (instant <= last) continue;
    last = Math.max(instant, last + minGapMs);
    signals.push(last);
  }
  return signals;
}
