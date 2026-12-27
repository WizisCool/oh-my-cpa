export { createID } from '../../shared/utils/ids';
export type { IDSource } from '../../shared/utils/ids';
import { extractThinking } from '../../shared/utils/thinking';
export { extractThinking };
export { effectiveModel } from '../../shared/types/requestModel';
export { MAX_IMAGE_BYTES, MAX_IMAGES, IMAGE_TYPES, readImage, readAgentImage } from '../../shared/components/workspace/imageAttachments';
export type { ImageAttachment } from '../../shared/components/workspace/imageAttachments';
import { DEFAULT_INFERENCE_ENDPOINT, INFERENCE_ENDPOINT_PATHS, parseInferenceEndpoint } from '../../shared/types/inferenceEndpoints';
import type { InferenceEndpoint } from '../../shared/types/inferenceEndpoints';
import { usageEventParams } from '../../shared/types/usageEvents';
import type { UsageEventQuery } from '../../shared/types/usageEvents';

export const MAX_REQUEST_BYTES = 32 * 1024 * 1024;
export const MAX_EVENTS = 500;
export const MAX_EVENT_BYTES = 1024 * 1024;
export const PLAYGROUND_SESSION_PREFERENCE = 'playground_session';

/** The Playground's names for the shared endpoint vocabulary (`shared/types/inferenceEndpoints.ts`). */
export type PlaygroundEndpoint = InferenceEndpoint;
export const DEFAULT_PLAYGROUND_ENDPOINT = DEFAULT_INFERENCE_ENDPOINT;
export const PLAYGROUND_ENDPOINT_PATHS = INFERENCE_ENDPOINT_PATHS;
export const parsePlaygroundEndpoint = parseInferenceEndpoint;
/** Mirrors `gateway.messagesMaxTokens`: the Messages schema requires a limit, and reasoning counts against it. */
function messagesMaxTokens(effort: string | undefined): number {
  return ['high', 'xhigh', 'max', 'ultra'].includes(effort?.trim().toLowerCase() ?? '') ? 64000 : 32768;
}
/** Mirrors `gateway.MESSAGES_VERSION`. */
const MESSAGES_VERSION = '2023-06-01';

/** What a message is sent to: the key, the model and the endpoint. */
export interface PlaygroundTarget {
  fingerprint: string;
  model: string;
  endpoint: PlaygroundEndpoint;
}

/**
 * The default User-Agent for a deployment, mirroring `gateway.UserAgentForVersion`.
 *
 * The version comes from the runtime config the server injects, not a constant here: a
 * second copy of the number would drift from `OMCPA_VERSION`, and the panel and the wire
 * would then name different builds. This is only the placeholder and the copied cURL,
 * though - the server resolves the value that actually leaves the process, so a client
 * that never loaded this config still sends the right one.
 * The token rule matches the server's: a version that is not a valid product token falls
 * back to the default rather than being mangled into one, so a copied cURL cannot describe
 * a header the server would never send.
 */
export function playgroundUserAgent(version?: string): string {
  const trimmed = (version ?? '').trim().replace(/^v/, '');
  if (!/^[A-Za-z0-9][A-Za-z0-9._+-]*$/.test(trimmed)) return 'Oh-My-CPA/0.1.0';
  return `Oh-My-CPA/${trimmed}`;
}

/**
 * The generation settings the next request is built from.
 *
 * `null` and the empty string mean "not set": the field is omitted from the request, so the
 * model's own default applies. That is a different claim from any value the control could show,
 * which is why an unset number is never displayed as zero or as a midpoint.
 */
export interface PlaygroundParameters {
  systemPrompt: string;
  reasoningEffort: string;
  temperature: number | null;
  topP: number | null;
  maxTokens: number | null;
  userAgent: string;
  customBody: string;
}

export const DEFAULT_PLAYGROUND_PARAMETERS: PlaygroundParameters = {
  systemPrompt: '',
  reasoningEffort: '',
  temperature: null,
  topP: null,
  maxTokens: null,
  userAgent: '',
  customBody: '',
};

/** The parameters a stored session carries, with every absent field at its default. */
export function parametersFromSession(session: PlaygroundSession): PlaygroundParameters {
  return {
    systemPrompt: session.system_prompt ?? '',
    reasoningEffort: session.reasoning_effort ?? '',
    temperature: session.temperature ?? null,
    topP: session.top_p ?? null,
    maxTokens: session.max_tokens ?? null,
    userAgent: session.user_agent ?? '',
    customBody: session.custom_body ?? '',
  };
}

/**
 * Whether any parameter of the panel differs from the model's defaults, which is what "Reset"
 * undoes. Reasoning effort is chosen in the composer, beside the model, so the panel's reset
 * neither counts nor clears it.
 */
export function hasCustomParameters(parameters: PlaygroundParameters): boolean {
  return (Object.keys(DEFAULT_PLAYGROUND_PARAMETERS) as (keyof PlaygroundParameters)[])
    .some(key => key !== 'reasoningEffort' && parameters[key] !== DEFAULT_PLAYGROUND_PARAMETERS[key]);
}

/** The single stored session: the target, the parameters, and the conversation's bounded turns. */
export function sessionDocument(
  target: PlaygroundTarget,
  parameters: PlaygroundParameters,
  turns: Turn[],
  lastRunID?: string,
): PlaygroundSession {
  return {
    client_key_fingerprint: target.fingerprint || undefined,
    model: target.model || undefined,
    ...(target.endpoint !== DEFAULT_PLAYGROUND_ENDPOINT ? { endpoint: target.endpoint } : {}),
    system_prompt: parameters.systemPrompt || undefined,
    temperature: parameters.temperature,
    top_p: parameters.topP,
    max_tokens: parameters.maxTokens,
    reasoning_effort: parameters.reasoningEffort || undefined,
    user_agent: parameters.userAgent || undefined,
    custom_body: parameters.customBody || undefined,
    turns: sanitizeTurnsForStorage(turns),
    ...(lastRunID ? { last_run_id: lastRunID } : {}),
  };
}

export type CustomBodyReading =
  | { ok: true; value?: Record<string, unknown> }
  | { ok: false };

/**
 * Reads the custom body field: empty is "no override", and anything else must be one JSON object.
 *
 * Checked as the operator types rather than on send, so the field can say it is invalid while it
 * is still in view instead of refusing the message after the fact.
 */
export function readCustomBody(text: string): CustomBodyReading {
  const trimmed = text.trim();
  if (!trimmed) return { ok: true };
  try {
    const parsed: unknown = JSON.parse(trimmed);
    return typeof parsed === 'object' && parsed !== null && !Array.isArray(parsed)
      ? { ok: true, value: parsed as Record<string, unknown> }
      : { ok: false };
  } catch {
    return { ok: false };
  }
}

/** The request for the next message: the snapshot a turn keeps, and what retry replays. */
export function buildChatRequest(
  target: PlaygroundTarget,
  parameters: PlaygroundParameters,
  customBody: Record<string, unknown> | undefined,
  history: Message[],
  user: Message,
): ChatRequest {
  return {
    client_key_fingerprint: target.fingerprint,
    // Left out for Chat Completions, so a stored turn from before the endpoint could be chosen
    // and a new one read the same.
    ...(target.endpoint !== DEFAULT_PLAYGROUND_ENDPOINT ? { endpoint: target.endpoint } : {}),
    model: target.model,
    messages: [...history, user],
    ...(parameters.systemPrompt.trim() ? { system_prompt: parameters.systemPrompt } : {}),
    ...(parameters.reasoningEffort.trim() ? { reasoning_effort: parameters.reasoningEffort.trim() } : {}),
    ...(parameters.temperature !== null ? { temperature: parameters.temperature } : {}),
    ...(parameters.topP !== null ? { top_p: parameters.topP } : {}),
    ...(parameters.maxTokens !== null ? { max_tokens: parameters.maxTokens } : {}),
    ...(parameters.userAgent.trim() ? { user_agent: parameters.userAgent.trim() } : {}),
    ...(customBody ? { custom_body: customBody } : {}),
  };
}

/** The status tone a turn earns, in the console's semantic palette. */
export function turnTone(status: Turn['status']): 'success' | 'processing' | 'warning' | 'error' | 'default' {
  switch (status) {
    case 'success': return 'success';
    case 'running': return 'processing';
    case 'error': return 'error';
    default: return 'default';
  }
}

/** A retry replays the snapshot; everything the previous attempt observed is cleared. */
export function retriedTurn(turn: Turn, id: string, now: number): Turn {
  return {
    id,
    request: turn.request,
    keyLabel: turn.keyLabel,
    user: turn.user,
    reply: '',
    status: 'running',
    startedAt: now,
    events: [],
    eventBytes: 0,
    isTruncated: false,
    hasOmittedHistory: turn.hasOmittedHistory,
    ...(turn.rerunOf ? { rerunOf: turn.rerunOf } : {}),
  };
}

/** Who a re-run asks instead: a call point, and the key it is reached through. */
export interface RerunTarget {
  fingerprint: string;
  model: string;
  /** How the key is named in the transcript. */
  keyLabel: string;
}

/**
 * The same question asked of another model, appended after the turn it repeats so both answers
 * stay in view with their own measurements.
 *
 * It replays the turn's request snapshot - history, parameters, images, endpoint - with only the
 * key and the model replaced. A `model` in the custom body would outrank the new choice and make
 * the comparison a repeat, so it is dropped. Every member of a re-run family names the first
 * turn it repeats (`rerunOf`), which is how the inspector finds siblings to compare and how the
 * next message's history keeps only one answer to the question.
 */
export function rerunTurn(turn: Turn, target: RerunTarget, id: string, now: number): Turn {
  const { model: _model, ...customBody } = turn.request.custom_body ?? {};
  const request: ChatRequest = {
    ...turn.request,
    client_key_fingerprint: target.fingerprint,
    model: target.model,
    ...(turn.request.custom_body ? { custom_body: customBody } : {}),
  };
  if (turn.request.custom_body && Object.keys(customBody).length === 0) delete request.custom_body;
  return {
    ...retriedTurn(turn, id, now),
    request,
    keyLabel: target.keyLabel,
    rerunOf: turn.rerunOf ?? turn.id,
  };
}

/** The family a turn belongs to: the turn every re-run of it names. */
export function rerunFamily(turn: Pick<Turn, 'id' | 'rerunOf'>): string {
  return turn.rerunOf ?? turn.id;
}

/** The other settled answers to the same question as `turn`, oldest first. */
export function rerunSiblings(turns: readonly Turn[], turn: Turn): Turn[] {
  const family = rerunFamily(turn);
  return turns.filter(item => item.id !== turn.id && rerunFamily(item) === family && item.status !== 'running');
}

/**
 * The last turn asked again with its text changed: the same request snapshot - key, model,
 * parameters, history, and the images that went with the message - with only the message's text
 * replaced. Editing is a retry with different words, not a new turn after the old one.
 */
export function editedTurn(turn: Turn, text: string, id: string, now: number): Turn {
  const images = turn.user.content.filter(part => part.type === 'image_url');
  const user: Message = { role: 'user', content: [...(text.trim() ? [{ type: 'text' as const, text }] : []), ...images] };
  // Different words are a different question, so an edited re-run leaves its family.
  const { rerunOf: _rerunOf, ...replayed } = retriedTurn(turn, id, now);
  return { ...replayed, user, request: { ...turn.request, messages: [...turn.request.messages.slice(0, -1), user] } };
}

/** Whether a stored turn lost an image to storage redaction, so its request can no longer be replayed. */
export function hasOmittedImage(turn: Turn): boolean {
  return turn.request.messages.some(message => message.content.some(part =>
    part.type === 'image_url' && !part.image_url.url.startsWith('data:')));
}

export interface PlaygroundSession {
  last_run_id?: string;
  client_key_fingerprint?: string;
  model?: string;
  endpoint?: PlaygroundEndpoint;
  system_prompt?: string;
  temperature?: number | null;
  top_p?: number | null;
  max_tokens?: number | null;
  reasoning_effort?: string | null;
  user_agent?: string;
  custom_body?: string;
  turns?: Turn[];
}

export const DEFAULT_PLAYGROUND_SESSION: PlaygroundSession = {};

function isObject(value: unknown): value is Record<string, unknown> { return typeof value === 'object' && value !== null && !Array.isArray(value); }
function isStoredMessage(value: unknown): value is Message {
  if (!isObject(value) || !['user', 'assistant', 'system'].includes(String(value.role)) || !Array.isArray(value.content)) return false;
  return value.content.every(part => isObject(part) && (part.type === 'text' && typeof part.text === 'string' || part.type === 'image_url' && isObject(part.image_url) && typeof part.image_url.url === 'string'));
}
function isStoredEvent(value: unknown): value is StreamEvent {
  if (!isObject(value) || !(PLAYGROUND_EVENT_TYPES as readonly string[]).includes(String(value.type))) return false;
  for (const field of ['content', 'model', 'finish_reason', 'code', 'parameter', 'request_id']) if (value[field] !== undefined && typeof value[field] !== 'string') return false;
  for (const field of ['started_at_ms', 'duration_ms', 'upstream_status', 'cost_nanos', 'at_ms']) if (value[field] !== undefined && (typeof value[field] !== 'number' || !Number.isFinite(value[field]))) return false;
  if (value.priced !== undefined && typeof value.priced !== 'boolean') return false;
  return value.usage === undefined || isStoredUsage(value.usage);
}
function isStoredUsage(value: unknown): value is Usage {
  return isObject(value) && ['prompt_tokens', 'completion_tokens', 'total_tokens', 'reasoning_tokens'].every(key => value[key] === undefined || typeof value[key] === 'number' && Number.isFinite(value[key]) && value[key] >= 0);
}
function isStoredTurn(value: unknown): value is Turn {
  if (!isObject(value) || typeof value.id !== 'string' || typeof value.reply !== 'string' || typeof value.keyLabel !== 'string' || !isStoredMessage(value.user) || value.user.role !== 'user') return false;
  if (!['running', 'success', 'error', 'cancelled'].includes(String(value.status)) || typeof value.startedAt !== 'number' || !Number.isFinite(value.startedAt)) return false;
  if (typeof value.eventBytes !== 'number' || !Number.isFinite(value.eventBytes) || typeof value.isTruncated !== 'boolean') return false;
  for (const field of ['serverStartedAt', 'endedAt', 'firstContentMS', 'durationMS', 'costNanos']) if (value[field] !== undefined && (typeof value[field] !== 'number' || !Number.isFinite(value[field]))) return false;
  for (const field of ['thought', 'finishReason', 'requestID', 'rerunOf']) if (value[field] !== undefined && typeof value[field] !== 'string') return false;
  if (value.isPriced !== undefined && typeof value.isPriced !== 'boolean') return false;
  if (value.usage !== undefined && !isStoredUsage(value.usage) || value.error !== undefined && !isStoredEvent(value.error)) return false;
  const request = value.request;
  if (!isObject(request) || typeof request.model !== 'string' || typeof request.client_key_fingerprint !== 'string' || !Array.isArray(request.messages) || !request.messages.every(isStoredMessage)) return false;
  for (const field of ['temperature', 'top_p', 'max_tokens']) if (request[field] !== undefined && (typeof request[field] !== 'number' || !Number.isFinite(request[field]))) return false;
  for (const field of ['system_prompt', 'reasoning_effort', 'user_agent']) if (request[field] !== undefined && typeof request[field] !== 'string') return false;
  if (request.custom_body !== undefined && !isObject(request.custom_body)) return false;
  if (request.endpoint !== undefined && !parsePlaygroundEndpoint(request.endpoint)) return false;
  return true;
}

/** Parse the persisted single latest playground session. */
export function parsePlaygroundSession(raw: unknown): PlaygroundSession | undefined {
  if (typeof raw !== 'object' || raw === null) return undefined;
  const value = raw as Record<string, unknown>;
  const clientKeyFingerprint = typeof value.client_key_fingerprint === 'string' ? value.client_key_fingerprint.trim() : undefined;
  const model = typeof value.model === 'string' ? value.model.trim() : undefined;
  const endpoint = parsePlaygroundEndpoint(value.endpoint);
  const systemPrompt = typeof value.system_prompt === 'string' ? value.system_prompt : undefined;
  const temperature = typeof value.temperature === 'number' && Number.isFinite(value.temperature) ? value.temperature : null;
  const topP = typeof value.top_p === 'number' && Number.isFinite(value.top_p) ? value.top_p : null;
  const maxTokens = typeof value.max_tokens === 'number' && Number.isFinite(value.max_tokens) ? value.max_tokens : null;
  const reasoningEffort = typeof value.reasoning_effort === 'string' && value.reasoning_effort.trim() ? value.reasoning_effort.trim() : undefined;
  const userAgent = typeof value.user_agent === 'string' ? value.user_agent.trim() : undefined;
  const customBody = typeof value.custom_body === 'string' ? value.custom_body : undefined;

  let turns: Turn[] | undefined = undefined;
  if (Array.isArray(value.turns)) {
    turns = value.turns.filter((turn): turn is Turn => {
      return isStoredTurn(turn);
    }).map(turn => ({
      ...turn,
      status: turn.status === 'running' ? 'cancelled' : turn.status,
      events: Array.isArray(turn.events) ? turn.events.filter(isStoredEvent).slice(-50) : [],
    }));
  }

  return {
    ...(typeof value.last_run_id === 'string' ? { last_run_id: value.last_run_id } : {}),
    ...(clientKeyFingerprint ? { client_key_fingerprint: clientKeyFingerprint } : {}),
    ...(model ? { model } : {}),
    ...(endpoint ? { endpoint } : {}),
    ...(systemPrompt !== undefined ? { system_prompt: systemPrompt } : {}),
    ...(temperature !== null ? { temperature } : {}),
    ...(topP !== null ? { top_p: topP } : {}),
    ...(maxTokens !== null ? { max_tokens: maxTokens } : {}),
    ...(reasoningEffort ? { reasoning_effort: reasoningEffort } : {}),
    ...(userAgent ? { user_agent: userAgent } : {}),
    ...(customBody !== undefined ? { custom_body: customBody } : {}),
    ...(turns ? { turns } : {}),
  };
}

/**
 * storedImageURLsLargerThan is the size past which an inline image is not stored.
 *
 * A preference document is not an image store: one screenshot is orders of magnitude larger
 * than every other field combined. Anything past this is replaced with a placeholder, and the
 * conversation replay treats that placeholder as an image it no longer has.
 */
export const STORED_IMAGE_URL_LIMIT = 16384;

/**
 * redactStoredImages replaces oversized inline image payloads anywhere in a stored turn.
 *
 * Recursive on purpose. Redacting only `turn.user.content` left the same bytes in
 * `turn.request.messages` - which is the snapshot the turn was built from, and which carries
 * every earlier turn's images as history - so a "large images are not stored" claim was false
 * for the copies that actually weighed the most.
 */
function redactStoredImages(value: unknown): any {
  if (typeof value === 'string') {
    return value.startsWith('data:image/') && value.length > STORED_IMAGE_URL_LIMIT
      ? '<image omitted>'
      : value;
  }
  if (Array.isArray(value)) return value.map(redactStoredImages);
  if (value !== null && typeof value === 'object') {
    return Object.fromEntries(Object.entries(value).map(([key, entry]) => [key, redactStoredImages(entry)]));
  }
  return value;
}

/**
 * sanitizeTurnsForStorage bounds what a stored session can weigh.
 *
 * It redacts the whole turn, then caps the diagnostic event log: the events are a debugging
 * aid, and 50 of them is enough to explain a turn without letting a long stream dominate the
 * document.
 */
export function sanitizeTurnsForStorage(turns: Turn[]): Turn[] {
  const stored = turns.map((turn, index) => {
    const redacted = redactStoredImages(turn) as Turn;
    const shouldOmitHistory = index < turns.length - 1 && redacted.request.messages.length > 1;
    return { ...redacted, request: shouldOmitHistory ? { ...redacted.request, messages: [redacted.user] } : redacted.request,
      hasOmittedHistory: redacted.hasOmittedHistory || shouldOmitHistory, events: redacted.events.slice(-50) };
  });
  while (stored.length > 1 && JSON.stringify(stored).length > 512 * 1024) stored.shift();
  return stored;
}

export type Content = { type: 'text'; text: string } | { type: 'image_url'; image_url: { url: string } };
export interface Message { role: 'user' | 'assistant' | 'system'; content: Content[] }
export interface ChatRequest {
  client_key_fingerprint: string;
  /** Absent for Chat Completions. */
  endpoint?: PlaygroundEndpoint;
  model: string;
  system_prompt?: string;
  messages: Message[];
  temperature?: number;
  top_p?: number;
  max_tokens?: number;
  reasoning_effort?: string;
  user_agent?: string;
  custom_body?: Record<string, unknown>;
}
export interface Usage { prompt_tokens?: number; completion_tokens?: number; total_tokens?: number; reasoning_tokens?: number }

export interface PlaygroundTpsEvidence {
  reasoningTokens?: number;
  /** The first content timestamp is a body boundary only when reasoning did not arrive in `reply`. */
  firstTokenKind?: 'non_reasoning';
}

/**
 * Separates the token and timing evidence available from a Playground turn. Inline reasoning
 * shares the content stream, so its first delta cannot prove when visible output began.
 */
export function playgroundTpsEvidence(turn: Pick<Turn, 'thought' | 'reply' | 'usage'>): PlaygroundTpsEvidence {
  // A separate thought channel makes reply literal text, even when it contains a tag that
  // looks like inline reasoning.
  const hasThoughtChannel = turn.thought !== undefined;
  const inline = hasThoughtChannel ? undefined : extractThinking(turn.reply);
  const hasInlineReasoning = inline?.thought !== undefined || inline?.isThinking === true;
  const hasReasoning = hasThoughtChannel || hasInlineReasoning;
  const reported = turn.usage?.reasoning_tokens;
  return {
    reasoningTokens: hasReasoning && (reported === undefined || reported === 0) ? undefined : reported ?? 0,
    firstTokenKind: hasInlineReasoning ? undefined : 'non_reasoning',
  };
}

/** Every event the playground route streams; anything else is a malformed response. */
export const PLAYGROUND_EVENT_TYPES = ['meta', 'request', 'delta', 'thought', 'usage', 'done', 'error'] as const;
export interface StreamEvent {
  type: typeof PLAYGROUND_EVENT_TYPES[number];
  content?: string;
  model?: string;
  started_at_ms?: number;
  first_content_ms?: number | null;
  duration_ms?: number;
  usage?: Usage;
  finish_reason?: string;
  code?: string;
  upstream_status?: number;
  parameter?: string;
  /** CPA's id for the request, on `request` and on an `error` for a request CPA rejected. */
  request_id?: string;
  /**
   * On `done`: what the server's price book quotes for the turn's usage, in USD nanos, and whether
   * a price existed at all. An absent `priced` is a server that does not report cost yet.
   */
  cost_nanos?: number;
  priced?: boolean;
  /** When the browser received the event, in ms after the turn started; stamped by `applyEvent`. */
  at_ms?: number;
}
export interface Turn {
  id: string;
  request: ChatRequest;
  keyLabel: string;
  user: Message;
  reply: string;
  /** The reasoning, when the model reasoned apart from its answer; empty when none of it was sent. */
  thought?: string;
  status: 'running' | 'success' | 'error' | 'cancelled';
  startedAt: number;
  serverStartedAt?: number;
  /** CPA's `request_id` for this turn: the key its request record is found by. */
  requestID?: string;
  endedAt?: number;
  firstContentMS?: number;
  durationMS?: number;
  finishReason?: string;
  usage?: Usage;
  error?: StreamEvent;
  events: StreamEvent[];
  eventBytes: number;
  isTruncated: boolean;
  hasOmittedHistory?: boolean;
  /** The server's estimated cost of the turn in USD nanos, when it was priced. */
  costNanos?: number;
  /** False when the price book had no price for the model; absent when the server did not say. */
  isPriced?: boolean;
  /** The turn this one re-ran with another model (`rerunTurn`): its family's first member. */
  rerunOf?: string;
}
export function buildHistory(turns: Turn[]): Message[] {
  // Re-runs answer the same question side by side; the conversation carries one of those answers
  // forward - the newest successful reply, or the newest attempt if none succeeded - so a failed
  // or cancelled re-run never erases an earlier answer and no question is asked twice.
  const lastOfFamily = new Map<string, string>();
  const answeredOfFamily = new Map<string, string>();
  for (const turn of turns) {
    const family = rerunFamily(turn);
    lastOfFamily.set(family, turn.id);
    if (turn.status === 'success' && turn.reply) answeredOfFamily.set(family, turn.id);
  }
  return turns.flatMap(turn => {
    const family = rerunFamily(turn);
    if ((answeredOfFamily.get(family) ?? lastOfFamily.get(family)) !== turn.id) return [];
    // A restored turn may hold a redacted placeholder where an image used to be
    // (`sanitizeTurnsForStorage`). Replaying it would send an unusable URL and the gateway
    // would reject the whole request as `invalid_image`, so the image is dropped rather than
    // faked - and a turn whose only content was that image is dropped with it, because a
    // message with no content is not a message.
    const content = turn.user.content.filter(part =>
      part.type === 'text' || part.image_url.url.startsWith('data:'),
    );
    if (content.length === 0) return [];
    return [
      { ...turn.user, content },
      ...(turn.status === 'success' && turn.reply
        ? [{ role: 'assistant' as const, content: [{ type: 'text' as const, text: turn.reply }] }]
        : []),
    ];
  });
}
/**
 * The UTF-8 size of a string, counted rather than encoded: a stream applies one event per token,
 * and allocating an encoder and a byte array for each was the hot path's main garbage.
 */
export function utf8ByteLength(text: string): number {
  let bytes = 0;
  for (let index = 0; index < text.length; index += 1) {
    const code = text.charCodeAt(index);
    if (code < 0x80) bytes += 1;
    else if (code < 0x800) bytes += 2;
    else if (code >= 0xd800 && code <= 0xdbff && index + 1 < text.length) {
      const low = text.charCodeAt(index + 1);
      if (low >= 0xdc00 && low <= 0xdfff) { bytes += 4; index += 1; } else bytes += 3;
    } else bytes += 3;
  }
  return bytes;
}

export function applyEvent(turn: Turn, event: StreamEvent, now = Date.now()): Turn {
  if (turn.status !== 'running') return turn;
  // Only a kept event is measured: once the log is full nothing more is serialised.
  const canTry = !turn.isTruncated && turn.events.length < MAX_EVENTS;
  const stamped: StreamEvent = canTry ? { ...event, at_ms: Math.max(0, now - turn.startedAt) } : event;
  const eventBytes = canTry ? utf8ByteLength(JSON.stringify(stamped)) : 0;
  const canKeep = canTry && turn.eventBytes + eventBytes <= MAX_EVENT_BYTES;
  const next = { ...turn, events: canKeep ? [...turn.events, stamped] : turn.events,
    eventBytes: canKeep ? turn.eventBytes + eventBytes : turn.eventBytes, isTruncated: turn.isTruncated || !canKeep };
  if (event.type === 'meta' && event.started_at_ms !== undefined) next.serverStartedAt = event.started_at_ms;
  if ((event.type === 'request' || event.type === 'error') && event.request_id) next.requestID ??= event.request_id;
  // Reasoning is announced before it has any text, so an empty `thought` is a model that is
  // reasoning. Announced after the answer has begun it says nothing new.
  if (event.type === 'thought' && (event.content || !next.reply)) {
    next.thought = (next.thought ?? '') + (event.content ?? '');
  }
  if (event.type === 'delta' && event.content) {
    next.reply += event.content;
    next.firstContentMS ??= event.first_content_ms ?? undefined;
  }
  if (event.type === 'usage') next.usage = event.usage;
  if (event.type === 'done') {
    next.status = 'success'; next.endedAt = now; next.durationMS = event.duration_ms;
    next.firstContentMS = event.first_content_ms ?? undefined; next.finishReason = event.finish_reason;
    if (typeof event.priced === 'boolean') next.isPriced = event.priced;
    if (event.priced !== false && typeof event.cost_nanos === 'number' && Number.isFinite(event.cost_nanos)) next.costNanos = event.cost_nanos;
  }
  if (event.type === 'error') { next.status = event.code === 'cancelled' ? 'cancelled' : 'error'; next.error = event; next.endedAt = now; next.durationMS = event.duration_ms ?? now - turn.startedAt; next.firstContentMS ??= event.first_content_ms ?? undefined; }
  return next;
}

/**
 * The newest version of each turn: a running turn's events live in the store until it settles,
 * so the settled list holds the version it was started with. A settled turn always wins, so a
 * reader one frame behind can never draw a finished answer as still running.
 */
export function withLiveTurn(turns: readonly Turn[], live: Turn | undefined): Turn[] {
  if (!live) return turns as Turn[];
  let isReplaced = false;
  const next = turns.map(turn => {
    if (turn.id !== live.id || turn.status !== 'running') return turn;
    isReplaced = true;
    return live;
  });
  return isReplaced ? next : turns as Turn[];
}

/** The endpoint a turn's request was sent to. */
export function endpointOf(request: ChatRequest): PlaygroundEndpoint {
  return request.endpoint ?? DEFAULT_PLAYGROUND_ENDPOINT;
}

/**
 * The body the gateway receives, written the way `gateway.BuildPayload` writes it for the
 * request's endpoint: the diagnostics panel and the copied cURL show what left the process, so
 * this mirrors the server field for field rather than showing the console's own request.
 */
export function actualRequest(request: ChatRequest) {
  // `user_agent` is the one playground field that is not part of the payload: the server reads
  // it to set the outbound `User-Agent` header and never forwards it as a body field. It is
  // therefore excluded here and rendered by `buildCurl` as a header instead.
  const { client_key_fingerprint: _fingerprint, endpoint: _endpoint, system_prompt: systemPrompt, custom_body: customBody, user_agent: _userAgent, ...fields } = request;
  const sampling = {
    ...(fields.temperature !== undefined ? { temperature: fields.temperature } : {}),
    ...(fields.top_p !== undefined ? { top_p: fields.top_p } : {}),
  };
  const effort = fields.reasoning_effort;
  if (request.endpoint === 'responses') {
    return {
      model: fields.model,
      input: fields.messages.map(message => ({
        type: 'message',
        role: message.role,
        content: message.content.map(part => part.type === 'image_url'
          ? { type: 'input_image', image_url: part.image_url.url }
          : { type: message.role === 'assistant' ? 'output_text' : 'input_text', text: part.text }),
      })),
      stream: true,
      ...(systemPrompt ? { instructions: systemPrompt } : {}),
      ...sampling,
      ...(fields.max_tokens !== undefined ? { max_output_tokens: fields.max_tokens } : {}),
      ...(effort !== undefined ? { reasoning: { effort, summary: 'auto' } } : {}),
      ...(customBody ?? {}),
    };
  }
  if (request.endpoint === 'messages') {
    return {
      model: fields.model,
      messages: fields.messages.map(message => ({
        role: message.role,
        content: message.content.map(part => {
          if (part.type !== 'image_url') return { type: 'text', text: part.text };
          const [header, data = ''] = part.image_url.url.split(',', 2);
          return { type: 'image', source: { type: 'base64', media_type: header.replace(/^data:/, '').replace(/;base64$/, ''), data } };
        }),
      })),
      max_tokens: fields.max_tokens ?? messagesMaxTokens(effort),
      stream: true,
      ...(systemPrompt ? { system: systemPrompt } : {}),
      ...sampling,
      ...(effort === undefined ? {} : effort.trim() === 'none'
        ? { thinking: { type: 'disabled' } }
        : { thinking: { type: 'adaptive', display: 'summarized' }, output_config: { effort: effort.trim() } }),
      ...(customBody ?? {}),
    };
  }
  return {
    ...fields,
    messages: [...(systemPrompt ? [{ role: 'system' as const, content: [{ type: 'text' as const, text: systemPrompt }] }] : []), ...fields.messages],
    stream: true,
    stream_options: { include_usage: true },
    ...(customBody ?? {}),
  };
}
export function inspectRequest(request: ChatRequest) {
  return redactImageData(actualRequest(request));
}

/**
 * redactImageData replaces inline image payloads with a placeholder, at any depth.
 *
 * A recursive walk, rather than mapping `messages[].content[]`, because
 * `custom_body` may legitimately override `messages` with the string-content form the
 * OpenAI schema also accepts (`{"role":"user","content":"hi"}`). The shape is
 * whatever the operator typed, so a walk that assumes arrays either crashes the
 * diagnostics panel or renders a multi-megabyte base64 string into the DOM.
 *
 * `JSON.parse(JSON.stringify())` is not enough: it would copy the payload whole.
 */
function redactImageData(value: unknown): any {
  if (typeof value === 'string') {
    const match = /^data:([^;,]+)[^,]*,/.exec(value);
    return match ? `<${match[1]}; base64 omitted>` : value;
  }
  if (Array.isArray(value)) return value.map(redactImageData);
  if (value !== null && typeof value === 'object') {
    // A Messages image carries its bytes bare, beside the media type, not as a data URL.
    const source = value as { type?: unknown; media_type?: unknown; data?: unknown };
    if (source.type === 'base64' && typeof source.data === 'string') {
      return { ...source, data: `<${typeof source.media_type === 'string' ? source.media_type : 'image'}; base64 omitted>` };
    }
    return Object.fromEntries(Object.entries(value).map(([key, entry]) => [key, redactImageData(entry)]));
  }
  return value;
}
export function buildCurl(request: ChatRequest, defaultUserAgent: string): string {
  const json = JSON.stringify(inspectRequest(request), null, 2);
  // The delimiter must not be supplied by a prompt: otherwise copying a prompt
  // containing shell syntax could turn a diagnostic command into code execution.
  let delimiter = 'OMC_REQUEST_JSON';
  while (json.split('\n').includes(delimiter)) delimiter += '_';
  // The UA is a header on the outbound request, not a body field, so the command has
  // to set it explicitly to reproduce the same wire request. The default is passed in
  // rather than held here, because the server resolves the value that is actually sent
  // and this function only renders it.
  const userAgent = (request.user_agent?.trim() || defaultUserAgent).replace(/'/g, `'\\''`);
  return `cat > request.json <<'${delimiter}'\n${json}\n${delimiter}\ncurl "$CPA_BASE_URL${PLAYGROUND_ENDPOINT_PATHS[endpointOf(request)]}" \\\n  -H "Authorization: Bearer $CPA_API_KEY" \\\n  -H 'Content-Type: application/json' \\\n${request.endpoint === 'messages' ? `  -H 'anthropic-version: ${MESSAGES_VERSION}' \\\n` : ''}  -H 'User-Agent: ${userAgent}' \\\n  --no-buffer --data-binary @request.json`;
}
/**
 * How far either side of a turn's own span its request record is looked for.
 *
 * CPA's request id names the record on its own; the window is there because every read of the
 * records has one. The record's time is stamped by CPA's clock and the turn's by OMC's (or, for a
 * turn restored without server timings, the browser's), so the margin absorbs skew between them.
 */
const TURN_RECORD_MARGIN_MS = 5 * 60_000;
/**
 * How long a finished turn's record may still be on its way into OMC. CPA publishes a record when
 * the request finishes and ingest drains it on its own cadence.
 */
const TURN_RECORD_INGEST_GRACE_MS = 60_000;

/** Whether the record of a finished turn may still arrive, as of `now`. */
export function isTurnRecordDue(turn: Turn, now: number): boolean {
  return turn.endedAt !== undefined && now < turn.endedAt + TURN_RECORD_INGEST_GRACE_MS;
}

/**
 * turnRecordQuery finds the one request record this turn made, or returns undefined when the turn
 * never learned CPA's id for it.
 *
 * There is deliberately no fallback to matching by key, model and time, which lists neighbouring
 * requests as if they were this one.
 */
export function turnRecordQuery(turn: Turn, now = Date.now()): UsageEventQuery | undefined {
  if (!turn.requestID) return undefined;
  const started = turn.serverStartedAt ?? turn.startedAt;
  const span = turn.durationMS
    ?? (turn.endedAt !== undefined ? turn.endedAt - turn.startedAt : undefined);
  const query: UsageEventQuery = {
    from: Math.max(0, Math.floor(started - TURN_RECORD_MARGIN_MS)),
    text: { request_id: turn.requestID },
  };
  // A turn still running, or cut off without a `done`, has no known end: its record may land at any
  // later time. A closed window is frozen and never re-read, so it closes only once the record has
  // had time to arrive.
  if (span !== undefined) {
    const to = Math.ceil(started + Math.max(0, span) + TURN_RECORD_MARGIN_MS);
    if (now >= to + TURN_RECORD_INGEST_GRACE_MS) query.to = to;
  }
  return query;
}

/** usageLink opens the request records on the one request this turn made. */
export function usageLink(turn: Turn, now = Date.now()): string | undefined {
  const query = turnRecordQuery(turn, now);
  return query && `/usage/events?${usageEventParams(query)}`;
}

// ── SDK snippets ────────────────────────────────────────────────────────────

/** The environment variables an SDK snippet reads: never a literal key. */
export const SNIPPET_KEY_VARIABLE = 'OMC_API_KEY';
export const SNIPPET_BASE_URL_VARIABLE = 'OMC_BASE_URL';

/** The keys an SDK call names on its own; everything else of the body rides as extra fields. */
function conversationKey(endpoint: PlaygroundEndpoint): 'messages' | 'input' {
  return endpoint === 'responses' ? 'input' : 'messages';
}

function pythonLiteral(value: unknown, depth = 0): string {
  const indent = '    '.repeat(depth + 1);
  const closing = '    '.repeat(depth);
  if (value === null || value === undefined) return 'None';
  if (value === true) return 'True';
  if (value === false) return 'False';
  if (typeof value === 'number') return Number.isFinite(value) ? String(value) : 'None';
  if (typeof value === 'string') return JSON.stringify(value);
  if (Array.isArray(value)) {
    if (value.length === 0) return '[]';
    return `[\n${value.map(item => `${indent}${pythonLiteral(item, depth + 1)}`).join(',\n')},\n${closing}]`;
  }
  const entries = Object.entries(value as Record<string, unknown>);
  if (entries.length === 0) return '{}';
  return `{\n${entries.map(([key, item]) => `${indent}${JSON.stringify(key)}: ${pythonLiteral(item, depth + 1)}`).join(',\n')},\n${closing}}`;
}

function indentLines(text: string, prefix: string): string {
  return text.split('\n').map((line, index) => (index === 0 ? line : `${prefix}${line}`)).join('\n');
}

/** Splits the body a turn sent into what an SDK call names and what it passes through untouched. */
function snippetBody(request: ChatRequest) {
  const endpoint = endpointOf(request);
  const body = inspectRequest(request) as Record<string, unknown>;
  const key = conversationKey(endpoint);
  const { model, stream: _stream, [key]: conversation, ...rest } = body;
  const maxTokens = endpoint === 'messages' ? rest.max_tokens : undefined;
  if (endpoint === 'messages') delete rest.max_tokens;
  return { endpoint, key, model, conversation, maxTokens, rest };
}

/**
 * The turn's request as a Python script on the vendor SDK its endpoint speaks: OpenAI's for Chat
 * Completions and Responses, Anthropic's for Messages. Fields the SDK has no argument for ride in
 * `extra_body`, so the script sends the body the gateway received, field for field.
 */
export function buildPythonSnippet(request: ChatRequest, defaultUserAgent: string): string {
  const { endpoint, key, model, conversation, maxTokens, rest } = snippetBody(request);
  const userAgent = request.user_agent?.trim() || defaultUserAgent;
  const extra = Object.keys(rest).length > 0 ? `    extra_body=${indentLines(pythonLiteral(rest, 1), '')},\n` : '';
  if (endpoint === 'messages') {
    return [
      'import os',
      '',
      'from anthropic import Anthropic',
      '',
      'client = Anthropic(',
      `    base_url=os.environ[${JSON.stringify(SNIPPET_BASE_URL_VARIABLE)}],`,
      `    api_key=os.environ[${JSON.stringify(SNIPPET_KEY_VARIABLE)}],`,
      `    default_headers={"User-Agent": ${JSON.stringify(userAgent)}},`,
      ')',
      '',
      'stream = client.messages.create(',
      `    model=${pythonLiteral(model, 1)},`,
      `    max_tokens=${pythonLiteral(maxTokens ?? messagesMaxTokens(request.reasoning_effort), 1)},`,
      `    messages=${pythonLiteral(conversation, 1)},`,
      '    stream=True,',
      `${extra})`,
      '',
      'for event in stream:',
      '    if event.type == "content_block_delta" and event.delta.type == "text_delta":',
      '        print(event.delta.text, end="", flush=True)',
      '',
    ].join('\n');
  }
  const call = endpoint === 'responses' ? 'client.responses.create' : 'client.chat.completions.create';
  const loop = endpoint === 'responses'
    ? ['for event in stream:', '    if event.type == "response.output_text.delta":', '        print(event.delta, end="", flush=True)']
    : ['for chunk in stream:', '    if chunk.choices and chunk.choices[0].delta.content:', '        print(chunk.choices[0].delta.content, end="", flush=True)'];
  return [
    'import os',
    '',
    'from openai import OpenAI',
    '',
    'client = OpenAI(',
    `    base_url=os.environ[${JSON.stringify(SNIPPET_BASE_URL_VARIABLE)}] + "/v1",`,
    `    api_key=os.environ[${JSON.stringify(SNIPPET_KEY_VARIABLE)}],`,
    `    default_headers={"User-Agent": ${JSON.stringify(userAgent)}},`,
    ')',
    '',
    `stream = ${call}(`,
    `    model=${pythonLiteral(model, 1)},`,
    `    ${key}=${pythonLiteral(conversation, 1)},`,
    '    stream=True,',
    `${extra})`,
    '',
    ...loop,
    '',
  ].join('\n');
}

/** The same request on the vendor's TypeScript SDK; the body is spread as the gateway received it. */
export function buildTypeScriptSnippet(request: ChatRequest, defaultUserAgent: string): string {
  const { endpoint } = snippetBody(request);
  const body = inspectRequest(request) as Record<string, unknown>;
  const userAgent = request.user_agent?.trim() || defaultUserAgent;
  const json = indentLines(JSON.stringify({ ...body, stream: true }, null, 2), '');
  if (endpoint === 'messages') {
    return [
      "import Anthropic from '@anthropic-ai/sdk';",
      '',
      'const client = new Anthropic({',
      `  baseURL: process.env.${SNIPPET_BASE_URL_VARIABLE},`,
      `  apiKey: process.env.${SNIPPET_KEY_VARIABLE},`,
      `  defaultHeaders: { 'User-Agent': ${JSON.stringify(userAgent)} },`,
      '});',
      '',
      `const stream = await client.messages.create(${json});`,
      '',
      'for await (const event of stream) {',
      "  if (event.type === 'content_block_delta' && event.delta.type === 'text_delta') {",
      '    process.stdout.write(event.delta.text);',
      '  }',
      '}',
      '',
    ].join('\n');
  }
  const call = endpoint === 'responses' ? 'client.responses.create' : 'client.chat.completions.create';
  const loop = endpoint === 'responses'
    ? ['for await (const event of stream) {', "  if (event.type === 'response.output_text.delta') process.stdout.write(event.delta);", '}']
    : ['for await (const chunk of stream) {', "  process.stdout.write(chunk.choices[0]?.delta?.content ?? '');", '}'];
  return [
    "import OpenAI from 'openai';",
    '',
    'const client = new OpenAI({',
    `  baseURL: \`\${process.env.${SNIPPET_BASE_URL_VARIABLE}}/v1\`,`,
    `  apiKey: process.env.${SNIPPET_KEY_VARIABLE},`,
    `  defaultHeaders: { 'User-Agent': ${JSON.stringify(userAgent)} },`,
    '});',
    '',
    `const stream = await ${call}(${json});`,
    '',
    ...loop,
    '',
  ].join('\n');
}

// ── reading a turn ──────────────────────────────────────────────────────────

/**
 * The reply as JSON, formatted, when it is JSON: the whole answer parses as an object or array, or
 * the answer is one fenced block that does. Anything else is prose and has no JSON view.
 */
export function replyJSON(reply: string): string | undefined {
  const trimmed = reply.trim();
  if (!trimmed) return undefined;
  const fenced = /^(`{3,}|~{3,})[ \t]*(?:json|jsonc|json5)?[ \t]*\n([\s\S]*?)\n\1[ \t]*$/i.exec(trimmed);
  const candidate = (fenced ? fenced[2] : trimmed).trim();
  if (!/^[[{]/.test(candidate)) return undefined;
  try {
    const value: unknown = JSON.parse(candidate);
    return typeof value === 'object' && value !== null ? JSON.stringify(value, null, 2) : undefined;
  } catch {
    return undefined;
  }
}

/** One row of the event timeline: a run of streamed text, or one event as it arrived. */
export type EventRow =
  | {
    kind: 'chunks';
    /** Position of the run's first event in the turn's log, a stable key. */
    index: number;
    type: 'delta' | 'thought';
    count: number;
    bytes: number;
    text: string;
    startMS?: number;
    endMS?: number;
  }
  | { kind: 'event'; index: number; event: StreamEvent; atMS?: number };

/**
 * The stream as rows a person can read: consecutive `delta` (or `thought`) events fold into one
 * row with their count, size and time span, and every other event stands alone.
 */
export function coalesceEvents(events: readonly StreamEvent[]): EventRow[] {
  const rows: EventRow[] = [];
  let run: Extract<EventRow, { kind: 'chunks' }> | undefined;
  let parts: string[] = [];
  const close = () => {
    if (!run) return;
    run.text = parts.join('');
    run.bytes = utf8ByteLength(run.text);
    rows.push(run);
    run = undefined;
    parts = [];
  };
  events.forEach((event, index) => {
    if (event.type === 'delta' || event.type === 'thought') {
      if (!run || run.type !== event.type) {
        close();
        run = { kind: 'chunks', index, type: event.type, count: 0, bytes: 0, text: '', startMS: event.at_ms, endMS: event.at_ms };
      }
      run.count += 1;
      if (event.at_ms !== undefined) {
        run.startMS ??= event.at_ms;
        run.endMS = event.at_ms;
      }
      parts.push(event.content ?? '');
      return;
    }
    close();
    rows.push({ kind: 'event', index, event, atMS: event.at_ms });
  });
  close();
  return rows;
}
