import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { CheckOutlined, CloseOutlined, LoadingOutlined, QuoteOutlined, RightOutlined, WarningOutlined } from '../../../shared/components/icons';
import { CodeFrame } from '../../../shared/components/common/CodeFrame';
import { FactList } from '../../../shared/components/common/FactList';
import type { Fact } from '../../../shared/components/common/FactList';
import { StatusLabel } from '../../../shared/components/common/StatusLabel';
import { Tag } from '../../../shared/components/common/Tag';
import { LiveElapsed } from '../../../shared/components/workspace/LiveElapsed';
import { workspaceStatusTone } from '../../../shared/components/workspace/conversationLabels';
import workspace from '../../../shared/components/workspace/Workspace.module.css';
import { useI18n } from '../../../shared/i18n';
import { capabilityTitle } from '../../../shared/i18n/capabilities';
import { translateOr } from '../../../shared/i18n/catalog';
import { toBrowserTime } from '../../../shared/types/serverClock';
import { formatErrorCode } from '../../../shared/utils/format';
import { barOf } from '../conversation/ledger';
import type { LedgerAxis } from '../conversation/ledger';
import type { Trace } from '../conversation/types';
import { argumentSummary, callDuration, callStatusKey, formatClock, formatDuration, statusTone } from '../state';
import { useAgentActions } from './AgentViewContext';
import styles from '../AgentPage.module.css';

/** The time axis the rows of one ledger share. A call drawn outside a ledger has none and no bar. */
export const LedgerAxisContext = React.createContext<LedgerAxis | undefined>(undefined);

/** How much of a receipt is quoted back to the model: enough to ask about, small enough to edit around. */
const QUOTED_RESULT_CHARS = 4000;

export interface CapabilityCallProps {
  trace: Trace;
  /** What the registry says the capability may do; absent for one the registry no longer lists. */
  permission?: string;
  /** Drawn under the row: an approval card. */
  children?: React.ReactNode;
}

function prettyJSON(text: string | undefined): string {
  if (!text) return '{}';
  try {
    return JSON.stringify(JSON.parse(text), null, 2);
  } catch {
    return text;
  }
}

/** Where a settled call sits on the ledger's axis, coloured by how long it took. */
function DurationBar({ trace }: { trace: Trace }) {
  // A call that waits on the operator did nothing yet; how long it took to prepare is not its time.
  const bar = barOf(trace, React.useContext(LedgerAxisContext));
  const duration = callDuration(trace);
  const isAwaiting = trace.result.status === 'pending';
  return (
    <span className={styles['call-bar']} data-idle={isAwaiting || undefined} aria-hidden="true">
      {!isAwaiting && bar && duration !== undefined && (
        <span
          className={styles['call-bar-fill']}
          style={{
            insetInlineStart: `${bar.offset * 100}%`,
            width: `${bar.width * 100}%`,
            '--call-seconds': duration / 1000,
          } as React.CSSProperties}
        />
      )}
    </span>
  );
}

/**
 * One capability call as a disclosure: a row an operator scans, and under it, on
 * request, what was sent and what came back.
 *
 * The row is a status mark, the call's title in the operator's language, its arguments in brief,
 * how long it took and where that stretch sits among the other calls. It appears the moment the
 * call starts, before it has a result, so a slow capability reads as running rather than as nothing
 * happening. Opening it shows the request and the receipt in place, so the answer the call belongs
 * to stays beside what is being read.
 *
 * The receipt is the exact JSON the model was given. A database query has none here: its rows stay
 * on the server, and the model is handed a reference to them.
 */
export const CapabilityCall = React.memo(function CapabilityCall({ trace, permission, children }: CapabilityCallProps) {
  const { t } = useI18n();
  const [isOpen, setIsOpen] = React.useState(false);
  // The panel's content is built on first opening and kept, so it is there to fold away.
  const [hasOpened, setHasOpened] = React.useState(false);
  const panelID = React.useId();
  const { status, code, detail } = trace.result;
  const isRunning = status === 'running';
  const tone = statusTone(status, code);
  const duration = callDuration(trace);
  const summary = argumentSummary(trace.arguments);
  const title = capabilityTitle(trace.name, t);
  return (
    <div className={styles['call']} data-testid="agent-trace" data-status={status} data-open={isOpen || undefined}>
      <button
        type="button"
        className={styles['call-row']}
        aria-label={t('agent.call.open', { name: title })}
        aria-expanded={isOpen}
        aria-controls={panelID}
        onClick={() => { setHasOpened(true); setIsOpen(value => !value); }}
      >
        <span className={styles['call-mark']} data-step-mark data-tone={tone} aria-hidden="true">
          {isRunning ? <LoadingOutlined /> : tone === 'warning' ? <WarningOutlined /> : tone === 'success' ? <CheckOutlined /> : tone === 'error' ? <CloseOutlined /> : null}
        </span>
        <span className={`${styles['call-title']} glyph-label is-clipped`}>{title}</span>
        <span className={`${styles['call-args']} glyph-label is-clipped`} data-tip={summary || undefined} data-tip-overflow="">{summary}</span>
        {status !== 'success' && !isRunning && !children && <span className={`${styles['call-status']} glyph-label`} data-tone={tone}>{t(callStatusKey(trace))}</span>}
        <span className={`${styles['call-duration']} glyph-label`}>
          {isRunning
            ? !!trace.started_at_ms && <LiveElapsed startedAtMS={toBrowserTime(trace.started_at_ms)} isRunning />
            : duration !== undefined && status !== 'pending' && formatDuration(duration)}
        </span>
        <DurationBar trace={trace} />
        <RightOutlined className={`rtl-mirror ${styles['call-caret']}`} aria-hidden="true" />
      </button>
      {status === 'error' && code && (
        <div className={styles['call-failure']}>
          <code>{formatErrorCode({ code })}</code>
          {detail && <span>{detail}</span>}
        </div>
      )}
      <div id={panelID} className={styles['fold']} data-open={isOpen || undefined} data-testid="agent-call-panel" role="region" aria-label={title}>
        <div className={styles['fold-inner']}>
          <div className={styles['fold-bleed']}>
            {hasOpened && <CallDetail trace={trace} title={title} permission={permission} duration={duration} />}
          </div>
        </div>
      </div>
      {children}
    </div>
  );
});

function CallDetail({ trace, title, permission, duration }: { trace: Trace; title: string; permission?: string; duration?: number }) {
  const { t, lang } = useI18n();
  const { composeMessage } = useAgentActions();
  const tone = statusTone(trace.result.status, trace.result.code);
  const isSettled = trace.result.status !== 'running' && trace.result.status !== 'pending';
  const isPrivateResult = trace.name === 'database_query';
  const received = isSettled && !isPrivateResult ? JSON.stringify(trace.result, null, 2) : undefined;
  const facts: Fact[] = [
    { key: 'capability', label: t('agent.mention.capability'), value: <code>{trace.name}</code> },
    ...(permission ? [{
      key: 'permission',
      label: t('agent.call.permission'),
      value: <Tag size="small" tone={permission === 'destructive' ? 'danger' : permission === 'write' ? 'warn' : undefined}>{translateOr(t, `agent.permission.${permission}`, permission)}</Tag>,
    }] : []),
    { key: 'status', label: t('agent.call.status'), value: <StatusLabel size="small" tone={workspaceStatusTone(tone)}>{t(callStatusKey(trace))}</StatusLabel> },
    ...(trace.started_at_ms ? [{ key: 'started', label: t('agent.foot.started'), value: formatClock(trace.started_at_ms, lang) }] : []),
    ...(duration !== undefined ? [{ key: 'duration', label: t('agent.call.duration'), value: formatDuration(duration) }] : []),
  ];
  const ask = () => {
    if (!received) return;
    const quoted = received.length > QUOTED_RESULT_CHARS ? `${received.slice(0, QUOTED_RESULT_CHARS)}\n…` : received;
    composeMessage(`${t('agent.call.ask_prompt', { name: title })}\n\n\`\`\`json\n${quoted}\n\`\`\`\n\n`);
  };
  return (
    <div className={styles['call-detail']} data-aui-quote-selectable>
      <FactList facts={facts} emphasis="quiet" className={styles['call-facts']} />
      <CodeFrame code={prettyJSON(trace.arguments)} label={t('agent.details.arguments')} lang="json" />
      {received && <CodeFrame code={received} label={t('agent.details.model_content')} lang="json" />}
      {isSettled && isPrivateResult && <p className={workspace['field-hint']}>{t('agent.call.private_result')}</p>}
      {received && (
        <Button size="sm" className={styles['call-ask']} icon={<QuoteOutlined />} onClick={ask}>{t('agent.call.ask')}</Button>
      )}
    </div>
  );
}
