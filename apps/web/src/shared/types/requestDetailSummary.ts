import type { MessageKey } from '../i18n/catalog';
import { isUpstreamTransport, type UpstreamTransport, type UsageEvent, type UsageEventDetail } from './usageEvents';
import { outputTotalWithReasoning } from './tpsCalculation';

/**
 * What a failed request most likely ran into, in the operator's terms rather than the upstream's
 * status line, read from the request's own explicit classification or status. The cause chooses
 * the plain-language explanation the drawer leads with; the status and body stay beside it, so a misread
 * cause never hides the evidence.
 */
export type RequestFailureCause =
  | 'request_scoped'
  | 'stream_truncated'
  | 'forced_cooldown'
  | 'rate_limited'
  | 'auth'
  | 'forbidden'
  | 'not_found'
  | 'bad_request'
  | 'timeout'
  | 'unavailable'
  | 'upstream'
  | 'unknown';

export function requestFailureCause(status: number | null | undefined, code?: string | null): RequestFailureCause {
  if (code === 'request_scoped' || code === 'stream_truncated') return code;
  if (code === 'force_cooldown') return 'forced_cooldown';
  if (!status) return 'unknown';
  if (status === 429) return 'rate_limited';
  if (status === 401) return 'auth';
  if (status === 403) return 'forbidden';
  if (status === 404) return 'not_found';
  if (status === 408 || status === 504) return 'timeout';
  if (status === 503) return 'unavailable';
  if (status >= 500) return 'upstream';
  if (status >= 400) return 'bad_request';
  return 'unknown';
}

export interface ObservedUpstreamTarget {
  origin?: string;
  endpoint?: string;
  transport?: UpstreamTransport;
}

/**
 * Extracts CPA's observed upstream hop evidence when present. Returns null when
 * no target field was recorded (older CPA build or rejected target); callers
 * must keep absence unknown and never substitute a configured provider base URL.
 */
export function observedUpstreamTarget(
  event?: Pick<UsageEventDetail['event'], 'upstream_origin' | 'upstream_endpoint' | 'upstream_transport'> | null,
): ObservedUpstreamTarget | null {
  const origin = event?.upstream_origin?.trim() || undefined;
  const endpoint = event?.upstream_endpoint?.trim() || undefined;
  const transport = isUpstreamTransport(event?.upstream_transport) ? event.upstream_transport : undefined;
  if (!origin && !endpoint && !transport) return null;
  return { origin, endpoint, transport };
}

export function upstreamTransportLabelKey(transport: UpstreamTransport): MessageKey {
  switch (transport) {
    case 'http': return 'events.upstream_transport_http';
    case 'websocket': return 'events.upstream_transport_websocket';
    case 'websocket_relay': return 'events.upstream_transport_websocket_relay';
  }
}

export type TokenSegmentKey = 'cache_read' | 'input' | 'reasoning' | 'output';

export const TOKEN_SEGMENT_LABELS: Readonly<Record<TokenSegmentKey, MessageKey>> = {
  cache_read: 'events.token_seg_cache_read',
  input: 'events.token_seg_input',
  reasoning: 'events.token_seg_reasoning',
  output: 'events.token_seg_output',
};

/** A segment's colour as a CSS value, for a swatch drawn outside the bar (`RequestList.css`). */
export function tokenSegmentColor(key: TokenSegmentKey): string {
  return `var(--token-seg-${key.replace('_', '-')})`;
}

export interface TokenSegment {
  key: TokenSegmentKey;
  value: number;
}

export interface TokenComposition {
  /** Drawn segments, in reading order, each with a positive count. */
  segments: TokenSegment[];
  /** Reasoning the record reports but whose place in the totals cannot be proven; shown, not drawn. */
  unplacedReasoning: number;
  /** True when the drawn segments reconcile cleanly to the reported total with no unplaced reasoning. */
  isReconciled: boolean;
}

/**
 * Where a request's tokens went, as parts that add up without double counting.
 *
 * Cache reads follow the cache-rate badge's convention (`eventCacheRate`): inside the input count
 * unless they exceed it, in which case the provider reported them beside it. Reasoning follows the
 * TPS rule (`outputTotalWithReasoning`): split out of the output only when the totals prove whether
 * it was inside or beside it. When they prove neither, it is listed but not drawn, because a bar
 * that guessed would show a share the record never established.
 */
export function tokenComposition(tokens: UsageEvent['tokens'] | undefined): TokenComposition {
  if (!tokens) return { segments: [], unplacedReasoning: 0, isReconciled: false };
  const input = Math.max(0, tokens.input || 0);
  const output = Math.max(0, tokens.output || 0);
  const reasoning = Math.max(0, tokens.reasoning || 0);
  const cacheRead = Math.max(0, tokens.cache_read || tokens.cached || 0);
  const freshInput = cacheRead <= input ? input - cacheRead : input;

  let textOutput = output;
  let placedReasoning = 0;
  let unplacedReasoning = 0;
  if (reasoning > 0) {
    const scope = outputTotalWithReasoning({
      // Cache reads reported beside the input are part of the prompt the total counts.
      inputTokens: cacheRead > input ? input + cacheRead : input,
      outputTokens: output,
      reasoningTokens: reasoning,
      totalTokens: tokens.total,
    });
    if (scope.isAccountingValid && scope.outputTokens === output && reasoning <= output) {
      // Inside the output: the visible text is what remains of it.
      textOutput = output - reasoning;
      placedReasoning = reasoning;
    } else if (scope.isAccountingValid && scope.outputTokens === output + reasoning) {
      placedReasoning = reasoning;
    } else {
      unplacedReasoning = reasoning;
    }
  }

  const segments: TokenSegment[] = [
    { key: 'cache_read' as const, value: cacheRead },
    { key: 'input' as const, value: freshInput },
    { key: 'reasoning' as const, value: placedReasoning },
    { key: 'output' as const, value: textOutput },
  ].filter((segment) => segment.value > 0);
  const drawnTotal = segments.reduce((sum, segment) => sum + segment.value, 0);
  const reportedTotal = Math.max(0, tokens.total || 0);
  const isReconciled = drawnTotal > 0 && unplacedReasoning === 0 && drawnTotal === reportedTotal;
  return { segments, unplacedReasoning, isReconciled };
}
