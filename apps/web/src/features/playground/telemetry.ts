import { formatDuration } from '../../shared/components/workspace/conversationLabels';
import { durationScaleMix } from '../../shared/theme/durationScale';
import type { Turn } from './state';

/** A moment in a turn's life, in ms after the request was sent. */
export type TimingMarkKey = 'sent' | 'accepted' | 'first_thought' | 'first_content' | 'done';

export interface TimingMark {
  key: TimingMarkKey;
  atMS: number;
}

export interface TimingSegment {
  /** The mark the segment ends at; it names what was being waited for. */
  key: Exclude<TimingMarkKey, 'sent'>;
  startMS: number;
  endMS: number;
}

export interface TurnTimeline {
  marks: TimingMark[];
  segments: TimingSegment[];
  totalMS: number;
}

/**
 * The turn's waterfall: request sent, accepted by the gateway (`meta`), first reasoning, first
 * content, done. Offsets come from when the browser received each event (`at_ms`); where the
 * server measured the same moment - first content and the total - the server's figure wins,
 * because the browser's clock also counts the network between them. A moment the turn never
 * reached is left out rather than drawn at zero.
 */
export function turnTimeline(turn: Pick<Turn, 'events' | 'firstContentMS' | 'durationMS' | 'endedAt' | 'startedAt' | 'status'>): TurnTimeline {
  const firstAt = (type: string) => turn.events.find(event => event.type === type && event.at_ms !== undefined)?.at_ms;
  const endEvent = turn.events.find(event => (event.type === 'done' || event.type === 'error') && event.at_ms !== undefined)?.at_ms;
  const done = turn.status === 'running'
    ? undefined
    : turn.durationMS ?? endEvent ?? (turn.endedAt !== undefined ? turn.endedAt - turn.startedAt : undefined);
  const candidates: [TimingMarkKey, number | undefined][] = [
    ['sent', 0],
    ['accepted', firstAt('meta')],
    ['first_thought', firstAt('thought')],
    ['first_content', turn.firstContentMS ?? firstAt('delta')],
    ['done', done],
  ];
  const marks = candidates
    .filter((entry): entry is [TimingMarkKey, number] => entry[1] !== undefined && Number.isFinite(entry[1]) && entry[1] >= 0)
    .map(([key, atMS]) => ({ key, atMS }));
  // A mark measured by a different clock can land before its predecessor; it is held at the
  // predecessor so the bars never run backwards.
  for (let index = 1; index < marks.length; index += 1) {
    if (marks[index].atMS < marks[index - 1].atMS) marks[index] = { ...marks[index], atMS: marks[index - 1].atMS };
  }
  const segments: TimingSegment[] = [];
  for (let index = 1; index < marks.length; index += 1) {
    segments.push({ key: marks[index].key as TimingSegment['key'], startMS: marks[index - 1].atMS, endMS: marks[index].atMS });
  }
  return { marks, segments, totalMS: marks.at(-1)?.atMS ?? 0 };
}

/**
 * How long the model reasoned before it answered or stopped; undefined while it still may be. Both
 * ends are the browser's own stamps: the server counts from when it has the whole request, which an
 * attached image can put seconds after the browser began to count.
 */
export function thoughtDurationMS({ events }: Pick<Turn, 'events'>): number | undefined {
  const start = events.find(event => event.type === 'thought')?.at_ms;
  const end = events.find(event => event.type === 'delta' || event.type === 'done' || event.type === 'error')?.at_ms;
  return start === undefined || end === undefined ? undefined : end - start;
}

/** The segment's ink on the console's duration ramp: a measurement, never a verdict. */
export function segmentColor(durationMS: number): string | undefined {
  const mix = durationScaleMix(durationMS);
  return mix ? `color-mix(in oklch, ${mix.from} ${mix.fromShare}, ${mix.to})` : undefined;
}

export interface TelemetryFact {
  label: string;
  value: string;
}

/** The telemetry facts as plain lines, one label and value each, for the clipboard. */
export function telemetryText(facts: readonly TelemetryFact[]): string {
  return facts.map(fact => `${fact.label}: ${fact.value}`).join('\n');
}

/** A millisecond figure as the console prints a duration. */
export function durationText(milliseconds: number | undefined): string | undefined {
  return milliseconds === undefined || !Number.isFinite(milliseconds) ? undefined : formatDuration(Math.max(0, milliseconds));
}
