import React from 'react';
import { formatBytes, formatErrorCode } from '../../shared/utils/format';
import { DeclarativeTabs } from '@/shared/components/common/DeclarativeTabs';
import { Button } from '@/shared/components/ui/button';
import { Segmented } from '@/shared/components/ui/segmented';
import { Select } from '@/shared/components/ui/select';
import { ExternalLinkOutlined, FileTextOutlined, RightOutlined } from '../../shared/components/icons';
import { CodeBody } from '../../shared/components/common/CodeBody';
import { CodeFrame } from '../../shared/components/common/CodeFrame';
import { CopyButton } from '../../shared/components/common/CopyButton';
import { FactList } from '../../shared/components/common/FactList';
import { Fold } from '../../shared/components/common/Fold';
import { InfoHint } from '../../shared/components/common/InfoHint';
import { MetaLine } from '../../shared/components/common/MetaLine';
import { StatusLabel } from '../../shared/components/common/StatusLabel';
import { ToolButton } from '../../shared/components/common/ToolButton';
import { Tooltip } from '../../shared/components/common/Tooltip';
import { workspaceStatusTone } from '../../shared/components/workspace/conversationLabels';
import { useRunSelector } from '../../shared/components/workspace/runStore';
import workspace from '../../shared/components/workspace/Workspace.module.css';
import { useI18n } from '../../shared/i18n';
import type { MessageKey } from '../../shared/i18n';
import {
  buildCurl, buildPythonSnippet, buildTypeScriptSnippet, coalesceEvents, effectiveModel, extractThinking, inspectRequest,
  rerunSiblings, turnTone,
} from './state';
import type { EventRow, Turn } from './state';
import { diagnoseError } from './errors';
import { durationText, segmentColor, turnTimeline } from './telemetry';
import type { TimingSegment } from './telemetry';
import { FactValue, useTurnFacts } from './TurnTelemetry';
import type { TurnFact } from './TurnTelemetry';
import type { PlaygroundLiveStore } from './usePlaygroundRun';
import styles from './PlaygroundPage.module.css';
import { Notice } from '../../shared/components/feedback';

/** How often the inspector redraws a turn that is still streaming: four times a second. */
export const INSPECT_STREAM_INTERVAL_MS = 250;
/** Rows the event timeline draws before the rest wait behind `Show all`. */
const EVENT_ROW_LIMIT = 200;

/** The value, at most once per `intervalMS`, always ending on the newest one. */
function useThrottledValue<T>(value: T, intervalMS: number): T {
  const [shown, setShown] = React.useState(value);
  const lastRef = React.useRef(0);
  React.useEffect(() => {
    if (intervalMS <= 0) return undefined;
    const wait = lastRef.current + intervalMS - Date.now();
    if (wait <= 0) {
      lastRef.current = Date.now();
      setShown(value);
      return undefined;
    }
    const timer = setTimeout(() => {
      lastRef.current = Date.now();
      setShown(value);
    }, wait);
    return () => clearTimeout(timer);
  }, [value, intervalMS]);
  return intervalMS <= 0 ? value : shown;
}

export interface InspectPanelProps {
  /** The selected turn as the settled conversation holds it. */
  turn: Turn | undefined;
  live: PlaygroundLiveStore;
  /** The settled conversation, for the re-runs a turn can be compared with. */
  turns: readonly Turn[];
  defaultUserAgent: string;
  onOpenRecord: (turn: Turn) => void;
  onOpenRequests: (turn: Turn) => void;
}

/**
 * The selected turn, as the gateway saw it.
 *
 * A streaming turn is read from the run store at most four times a second and through a deferred
 * value, so inspecting a live answer never competes with the transcript or the composer; the
 * documents are derived from what changed - the request is a snapshot and never re-serialises.
 */
export function InspectPanel({ turn, live, turns, defaultUserAgent, onOpenRecord, onOpenRequests }: InspectPanelProps) {
  const liveTurn = useRunSelector(
    live,
    state => (state && turn && state.id === turn.id && turn.status === 'running' ? state : undefined),
    Object.is,
    { isTransition: true },
  );
  const current = liveTurn ?? turn;
  const throttled = useThrottledValue(current, current?.status === 'running' ? INSPECT_STREAM_INTERVAL_MS : 0);
  const deferred = React.useDeferredValue(throttled);
  return <InspectView turn={deferred} turns={turns} defaultUserAgent={defaultUserAgent} onOpenRecord={onOpenRecord} onOpenRequests={onOpenRequests} />;
}

type SnippetFormat = 'json' | 'curl' | 'python' | 'typescript';
const SNIPPET_FORMATS: { value: SnippetFormat; label: string; lang: string }[] = [
  { value: 'json', label: 'JSON', lang: 'json' },
  { value: 'curl', label: 'cURL', lang: 'bash' },
  { value: 'python', label: 'Python', lang: 'python' },
  { value: 'typescript', label: 'TypeScript', lang: 'typescript' },
];

interface InspectViewProps {
  turn: Turn | undefined;
  turns: readonly Turn[];
  defaultUserAgent: string;
  onOpenRecord: (turn: Turn) => void;
  onOpenRequests: (turn: Turn) => void;
}

const InspectView = React.memo(function InspectView({ turn, turns, defaultUserAgent, onOpenRecord, onOpenRequests }: InspectViewProps) {
  const { t } = useI18n();
  const [tab, setTab] = React.useState('request');
  if (!turn) {
    return (
      <div className={workspace['panel']}>
        <section className={workspace['panel-section']}>
          <p className={workspace['field-hint']}>{t('pg.no_turn')}</p>
        </section>
      </div>
    );
  }
  const siblings = rerunSiblings(turns, turn);
  const shownTab = tab === 'compare' && siblings.length === 0 ? 'request' : tab;

  return (
    <div className={workspace['panel']}>
      <InspectHead turn={turn} onOpenRecord={onOpenRecord} onOpenRequests={onOpenRequests} />
      <DeclarativeTabs
        className={styles['inspect-tabs']}
        size="sm"
        destroyOnHidden
        activeKey={shownTab}
        onChange={setTab}
        items={[
          { key: 'request', label: t('pg.request'), children: <RequestTab turn={turn} defaultUserAgent={defaultUserAgent} /> },
          { key: 'events', label: t('pg.inspect.events'), children: <EventsTab turn={turn} /> },
          { key: 'response', label: t('pg.response'), children: <ResponseTab turn={turn} /> },
          { key: 'timing', label: t('pg.inspect.timing'), children: <TimingTab turn={turn} /> },
          ...(siblings.length > 0 ? [{ key: 'compare', label: t('pg.inspect.compare'), children: <CompareTab turn={turn} siblings={siblings} /> }] : []),
        ]}
      />
    </div>
  );
});

function InspectHead({ turn, onOpenRecord, onOpenRequests }: Pick<InspectPanelProps, 'onOpenRecord' | 'onOpenRequests'> & { turn: Turn }) {
  const { t } = useI18n();
  const facts = useTurnFacts(turn);
  const diagnosis = turn.error && turn.status === 'error' ? diagnoseError(turn.error, false) : undefined;
  return (
    <section className={workspace['panel-section']}>
      <div className={styles['inspect-head']}>
        <div className={styles['inspect-target']}>
          <code className={styles['inspect-model']}>{effectiveModel(turn.request)}</code>
          <span className={styles['inspect-key']}>{turn.keyLabel}</span>
        </div>
        <StatusLabel variant="chip" tone={workspaceStatusTone(turnTone(turn.status))}>
          {t(`pg.status.${turn.status}`)}
        </StatusLabel>
      </div>
      <FactList
        className={styles['inspect-facts']}
        facts={facts.map(fact => ({ key: fact.key, label: <FactLabel fact={fact} />, value: <FactValue fact={fact} /> }))}
      />
      {turn.error && diagnosis && (
        <Notice
          tone="error"
          title={t(diagnosis.sentence, { model: effectiveModel(turn.request) })}
          description={<code>{formatErrorCode({ code: turn.error.code, status: turn.error.upstream_status, parameter: turn.error.parameter })}</code>}
        />
      )}
      <div className={styles['related']}>
        {turn.requestID && (
          <span className={styles['request-id']}>
            <span className={styles['request-id-label']}>{t('pg.request_id')}</span>
            <code>{turn.requestID}</code>
            <CopyButton text={turn.requestID} label={`${t('common.copy')}: ${t('pg.request_id')}`} />
          </span>
        )}
        <Tooltip title={!turn.requestID ? t('pg.request_id_missing') : turn.status === 'running' ? t('pg.record_after_finish') : undefined}>
          <Button icon={<FileTextOutlined />} disabled={!turn.requestID || turn.status === 'running'} onClick={() => onOpenRecord(turn)}>{t('pg.record_details')}</Button>
        </Tooltip>
        <ToolButton variant="ghost" label={t('pg.view_requests')} icon={<ExternalLinkOutlined />} disabled={!turn.requestID} onClick={() => onOpenRequests(turn)} />
      </div>
    </section>
  );
}

function FactLabel({ fact }: { fact: TurnFact }) {
  if (!fact.hint) return <>{fact.label}</>;
  return (
    <span className={styles['label-with-hint']}>
      <span className="glyph-label">{fact.label}</span>
      <InfoHint content={fact.hint} target={fact.label} />
    </span>
  );
}

function RequestTab({ turn, defaultUserAgent }: { turn: Turn; defaultUserAgent: string }) {
  const { t } = useI18n();
  const [format, setFormat] = React.useState<SnippetFormat>('json');
  const request = turn.request;
  const code = React.useMemo(() => {
    switch (format) {
      case 'curl': return buildCurl(request, defaultUserAgent);
      case 'python': return buildPythonSnippet(request, defaultUserAgent);
      case 'typescript': return buildTypeScriptSnippet(request, defaultUserAgent);
      default: return JSON.stringify(inspectRequest(request), null, 2);
    }
  }, [defaultUserAgent, format, request]);
  const shown = SNIPPET_FORMATS.find(item => item.value === format) ?? SNIPPET_FORMATS[0];
  return (
    <div className={styles['document']}>
      <div className={styles['document-actions']}>
        <Segmented size="sm" aria-label={t('pg.inspect.format')} options={SNIPPET_FORMATS.map(({ value, label }) => ({ value, label }))} value={format} onChange={setFormat} />
        {format !== 'json' && format !== 'curl' && <InfoHint content={t('pg.inspect.sdk_hint')} />}
      </div>
      {turn.hasOmittedHistory && <Notice tone="info" title={t('pg.history_omitted')} />}
      <CodeFrame code={code} label={shown.label}>
        <CodeBody code={code} lang={shown.lang} />
      </CodeFrame>
    </div>
  );
}

function eventSummary(row: EventRow, t: ReturnType<typeof useI18n>['t']): React.ReactNode {
  if (row.kind === 'chunks') {
    const start = durationText(row.startMS);
    const end = durationText(row.endMS);
    return (
      <MetaLine tone="quiet">
        {t('pg.inspect.chunks', { count: String(row.count) })}
        {formatBytes(row.bytes)}
        {start && end && start !== end ? t('pg.inspect.span', { start, end }) : ''}
      </MetaLine>
    );
  }
  const { event } = row;
  switch (event.type) {
    case 'meta': return event.model ? <code>{event.model}</code> : '';
    case 'request': return event.request_id ? <code>{event.request_id}</code> : '';
    case 'usage': return (
      <MetaLine tone="quiet">
        {event.usage?.prompt_tokens !== undefined && `${t('pg.telemetry.input')} ${event.usage.prompt_tokens}`}
        {event.usage?.completion_tokens !== undefined && `${t('pg.telemetry.output')} ${event.usage.completion_tokens}`}
      </MetaLine>
    );
    case 'done': return (
      <MetaLine tone="quiet">
        {event.finish_reason && <code>{event.finish_reason}</code>}
        {durationText(event.duration_ms) ?? ''}
      </MetaLine>
    );
    case 'error': return <code>{formatErrorCode({ code: event.code, status: event.upstream_status, parameter: event.parameter })}</code>;
    default: return '';
  }
}

/** One row of the timeline; its body - the joined text or the event's JSON - is built on first open. */
const EventRowView = React.memo(function EventRowView({ row }: { row: EventRow }) {
  const { t } = useI18n();
  const [isOpen, setIsOpen] = React.useState(false);
  const bodyID = React.useId();
  const at = row.kind === 'chunks' ? row.startMS : row.atMS;
  const type = row.kind === 'chunks' ? row.type : row.event.type;
  const body = isOpen
    ? (row.kind === 'chunks' ? row.text : JSON.stringify(row.event, null, 2))
    : '';
  return (
    <li className={styles['event-row']}>
      <button type="button" className={styles['event-toggle']} aria-expanded={isOpen} aria-controls={bodyID} onClick={() => setIsOpen(value => !value)}>
        <span className={styles['event-at']}>{durationText(at) ?? ''}</span>
        <code className={styles['event-type']}>{type}</code>
        <span className={styles['event-summary']}>{eventSummary(row, t)}</span>
        <RightOutlined className={`rtl-mirror ${styles['event-caret']}`} aria-hidden="true" />
      </button>
      <Fold isOpen={isOpen} id={bodyID}>
        {body && (
          <CodeFrame code={body} label={row.kind === 'chunks' ? t('pg.inspect.text') : 'JSON'} className={styles['event-body']}>
            <CodeBody code={body} lang={row.kind === 'chunks' ? 'text' : 'json'} />
          </CodeFrame>
        )}
      </Fold>
    </li>
  );
});

function EventsTab({ turn }: { turn: Turn }) {
  const { t } = useI18n();
  const [isShowingAll, setIsShowingAll] = React.useState(false);
  const rows = React.useMemo(() => coalesceEvents(turn.events), [turn.events]);
  const shown = isShowingAll ? rows : rows.slice(0, EVENT_ROW_LIMIT);
  return (
    <div className={styles['document']}>
      {turn.isTruncated && <Notice tone="warning" title={t('pg.truncated')} />}
      {rows.length === 0 ? (
        <p className={workspace['field-hint']}>{t('pg.inspect.no_events')}</p>
      ) : (
        <ol className={styles['event-list']} data-testid="playground-events">
          {shown.map(row => <EventRowView key={row.index} row={row} />)}
        </ol>
      )}
      {rows.length > shown.length && (
        <Button size="sm" variant="ghost" onClick={() => setIsShowingAll(true)}>
          {t('pg.inspect.show_all', { count: String(rows.length) })}
        </Button>
      )}
    </div>
  );
}

function ResponseTab({ turn }: { turn: Turn }) {
  const { t } = useI18n();
  const inline = turn.thought === undefined ? extractThinking(turn.reply) : undefined;
  const reply = inline ? inline.reply : turn.reply;
  const thought = turn.thought ?? inline?.thought;
  return (
    <div className={styles['document']}>
      {reply ? (
        <CodeFrame code={reply} label={t('pg.inspect.reply')}>
          <CodeBody code={reply} lang="text" isStreaming={turn.status === 'running'} />
        </CodeFrame>
      ) : <p className={workspace['field-hint']}>{t('pg.no_content')}</p>}
      {thought && (
        <CodeFrame code={thought} label={t('conversation.thought_process')}>
          <CodeBody code={thought} lang="text" isStreaming={turn.status === 'running'} />
        </CodeFrame>
      )}
    </div>
  );
}

const TIMING_LABELS: Record<TimingSegment['key'], MessageKey> = {
  accepted: 'pg.timing.accepted',
  first_thought: 'pg.timing.first_thought',
  first_content: 'pg.timing.first_content',
  done: 'pg.timing.done',
};

function TimingTab({ turn }: { turn: Turn }) {
  const { t } = useI18n();
  const timeline = React.useMemo(() => turnTimeline(turn), [turn]);
  if (timeline.segments.length === 0) {
    return <div className={styles['document']}><p className={workspace['field-hint']}>{t('pg.inspect.no_timing')}</p></div>;
  }
  const total = Math.max(1, timeline.totalMS);
  return (
    <div className={styles['document']}>
      <ol className={styles['waterfall']} data-testid="playground-timing">
        {timeline.segments.map(segment => {
          const duration = segment.endMS - segment.startMS;
          const style = {
            '--bar-start': `${(segment.startMS / total) * 100}%`,
            '--bar-width': `${(duration / total) * 100}%`,
            '--bar-color': segmentColor(duration),
          } as React.CSSProperties;
          return (
            <li key={segment.key} className={styles['waterfall-row']}>
              <span className={styles['waterfall-label']}>{t(TIMING_LABELS[segment.key])}</span>
              <Tooltip title={t('pg.timing.segment', { duration: durationText(duration) ?? '' })}>
                <span className={styles['waterfall-track']}>
                  <span className={styles['waterfall-bar']} style={style} />
                </span>
              </Tooltip>
              <span className={styles['waterfall-at']}>{durationText(segment.endMS)}</span>
            </li>
          );
        })}
      </ol>
      <p className={workspace['field-hint']}>{t('pg.timing.basis')}</p>
    </div>
  );
}

function CompareTab({ turn, siblings }: { turn: Turn; siblings: Turn[] }) {
  const { t } = useI18n();
  const [otherID, setOtherID] = React.useState(siblings.at(-1)?.id ?? '');
  const other = siblings.find(item => item.id === otherID) ?? siblings.at(-1);
  const facts = useTurnFacts(turn);
  const otherFacts = useTurnFacts(other ?? turn);
  if (!other) return null;
  const keys = [...new Set([...facts, ...otherFacts].map(fact => fact.key))];
  const byKey = (list: TurnFact[], key: string) => list.find(fact => fact.key === key);
  const otherReply = other.thought === undefined ? extractThinking(other.reply).reply : other.reply;
  const reply = turn.thought === undefined ? extractThinking(turn.reply).reply : turn.reply;
  return (
    <div className={styles['document']}>
      <div className={workspace['field']}>
        <label className={workspace['field-label']} htmlFor="playground-compare">{t('pg.inspect.compare_with')}</label>
        <Select
          id="playground-compare"
          value={other.id}
          options={siblings.map(item => ({ value: item.id, label: effectiveModel(item.request) }))}
          onChange={(id: string) => setOtherID(id)}
        />
      </div>
      <FactList
        className={styles['compare-facts']}
        facts={[
          {
            key: 'model',
            label: t('conversation.model'),
            value: <span className={styles['compare-pair']}><code>{effectiveModel(turn.request)}</code><code>{effectiveModel(other.request)}</code></span>,
          },
          ...keys.map(key => {
            const mine = byKey(facts, key);
            const theirs = byKey(otherFacts, key);
            return {
              key,
              label: (mine ?? theirs)?.label ?? key,
              value: (
                <span className={styles['compare-pair']}>
                  {mine ? <FactValue fact={mine} /> : <span className={styles['fact-value']} data-unavailable="">{t('pg.unavailable')}</span>}
                  {theirs ? <FactValue fact={theirs} /> : <span className={styles['fact-value']} data-unavailable="">{t('pg.unavailable')}</span>}
                </span>
              ),
            };
          }),
        ]}
      />
      <div className={styles['compare-replies']}>
        <CodeFrame code={reply} label={effectiveModel(turn.request)}>
          <CodeBody code={reply} lang="text" />
        </CodeFrame>
        <CodeFrame code={otherReply} label={effectiveModel(other.request)}>
          <CodeBody code={otherReply} lang="text" />
        </CodeFrame>
      </div>
    </div>
  );
}
