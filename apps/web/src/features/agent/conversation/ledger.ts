import { callDuration } from './callFacts';
import type { RunFrame } from './runReducer';
import { isOpenUITool, PRESENT_HTML } from './types';
import type { Trace, TurnPart } from './types';

/**
 * The run ledger as plain facts: which steps belong together, how long they took, where each one
 * sits on the shared time axis, and what the run is doing right now. The view (`RunLedger`) draws
 * these and decides nothing itself.
 */

/** Calls the model asked for in one step. A batch of one is an ordinary call. */
export interface LedgerBatch {
  type: 'batch';
  key: string;
  traces: Trace[];
}

/** A step of the ledger: a stretch of reasoning, or a batch of calls. */
export type LedgerEntry = LedgerBatch | { type: 'thought'; content: string };

/** A run of consecutive reasoning and calls, broken by answer text or a drawn interface. */
export interface LedgerGroup {
  entries: LedgerEntry[];
}

/**
 * What puts two neighbouring calls in one batch: the model round the server recorded. A turn stored
 * before rounds were recorded has none, and then neighbours with nothing between them are read as
 * one request, which is how a model emits them. The transcript groups its rows by the same key.
 */
export function batchKey(round: number | undefined): string {
  return round === undefined ? 'adjacent' : `round-${round}`;
}

/** A drawn interface, form or page is the answer itself, never a step of the working above it. */
export function isDrawnCall(name: string): boolean {
  return isOpenUITool(name) || name === PRESENT_HTML;
}

/** Splits a turn's parts into ledgers, and each ledger into its reasoning and call batches. */
export function ledgerGroups(parts: readonly TurnPart[], traces: readonly Trace[]): LedgerGroup[] {
  const byID = new Map(traces.map(trace => [trace.id, trace]));
  const groups: LedgerGroup[] = [];
  let open: LedgerGroup | undefined;
  const entriesOf = () => {
    if (!open) groups.push(open = { entries: [] });
    return open.entries;
  };
  for (const part of parts) {
    if (part.type === 'text') {
      if (part.content) open = undefined;
      continue;
    }
    if (part.type === 'thought') {
      if (part.content) entriesOf().push({ type: 'thought', content: part.content });
      continue;
    }
    const trace = part.trace_id ? byID.get(part.trace_id) : undefined;
    if (!trace) continue;
    if (isDrawnCall(trace.name)) {
      open = undefined;
      continue;
    }
    const entries = entriesOf();
    const key = batchKey(trace.round);
    const last = entries.at(-1);
    if (last?.type === 'batch' && last.key === key) last.traces.push(trace);
    else entries.push({ type: 'batch', key, traces: [trace] });
  }
  return groups;
}

export interface LedgerSummary {
  calls: number;
  failed: number;
  /**
   * How long capabilities were at work: the time covered by at least one call. Calls that ran side
   * by side are counted once, so the figure never exceeds what the operator waited.
   */
  busyMS: number | undefined;
}

export function ledgerSummary(traces: readonly Trace[]): LedgerSummary {
  const spans = traces
    .flatMap(trace => (trace.started_at_ms && trace.ended_at_ms ? [[trace.started_at_ms, Math.max(trace.started_at_ms, trace.ended_at_ms)] as const] : []))
    .sort((left, right) => left[0] - right[0]);
  let busyMS = 0;
  let coveredUntil = Number.NEGATIVE_INFINITY;
  for (const [start, end] of spans) {
    busyMS += Math.max(0, end - Math.max(start, coveredUntil));
    coveredUntil = Math.max(coveredUntil, end);
  }
  return {
    calls: traces.length,
    failed: traces.filter(trace => trace.result.status === 'error' && trace.result.code !== 'cancelled').length,
    busyMS: spans.length > 0 ? busyMS : undefined,
  };
}

/** The time a ledger's bars share, from its first start to its last end. */
export interface LedgerAxis {
  startMS: number;
  spanMS: number;
}

/**
 * The shared axis of a set of calls, or `undefined` until one has settled: a bar needs both ends.
 *
 * The gap between two rounds is the model thinking, not a call, and it can be many times longer
 * than the calls around it; it stays on the axis, because where the time went is what is being read.
 */
export function axisOf(traces: readonly Trace[]): LedgerAxis | undefined {
  let startMS = Number.POSITIVE_INFINITY;
  let endMS = Number.NEGATIVE_INFINITY;
  for (const { started_at_ms: start, ended_at_ms: end } of traces) {
    if (!start || !end) continue;
    startMS = Math.min(startMS, start);
    endMS = Math.max(endMS, end);
  }
  return Number.isFinite(startMS) ? { startMS, spanMS: Math.max(1, endMS - startMS) } : undefined;
}

/** Where one settled call sits on the axis, as fractions of it. */
export function barOf(trace: Trace, axis: LedgerAxis | undefined): { offset: number; width: number } | undefined {
  const duration = callDuration(trace);
  if (!axis || duration === undefined || !trace.started_at_ms) return undefined;
  const offset = Math.min(1, Math.max(0, (trace.started_at_ms - axis.startMS) / axis.spanMS));
  return { offset, width: Math.min(1 - offset, duration / axis.spanMS) };
}

/**
 * What a run is doing now. `answering` is an answer or an interface arriving, which is its own
 * signal, so nothing else says the run is alive while it lasts.
 */
export type RunPhase =
  | { kind: 'connecting' | 'thinking' | 'answering' }
  | { kind: 'retrying'; retry: number }
  | { kind: 'calling'; name: string; argumentsText: string | undefined }
  | { kind: 'batch'; count: number };

export function runPhase(frame: Pick<RunFrame, 'parts' | 'traces' | 'retry'>): RunPhase {
  if (frame.retry) return { kind: 'retrying', retry: frame.retry };
  const running = frame.traces.filter(trace => trace.result.status === 'running');
  if (running.some(trace => isDrawnCall(trace.name))) return { kind: 'answering' };
  if (running.length > 1) return { kind: 'batch', count: running.length };
  if (running.length === 1) return { kind: 'calling', name: running[0].name, argumentsText: running[0].arguments };
  const last = frame.parts.at(-1);
  if (last?.type === 'thought') return { kind: 'thinking' };
  if (last?.type === 'text' && last.content) return { kind: 'answering' };
  return { kind: 'connecting' };
}

/** The reader's own toggle wins; otherwise a ledger is open while it is being written or decided. */
export function isLedgerOpen(chosen: boolean | undefined, isActive: boolean, needsOperator: boolean): boolean {
  return chosen ?? (isActive || needsOperator);
}
