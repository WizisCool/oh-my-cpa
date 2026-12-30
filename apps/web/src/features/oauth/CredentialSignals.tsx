import type { ReactNode } from 'react';
import { cn } from '@/shared/lib/utils';
import { Button } from '@/shared/components/ui/button';
import { Popover, PopoverContent, PopoverTrigger } from '@/shared/components/ui/popover';
import { FactList } from '../../shared/components/common/FactList';
import { GlyphBadge } from '../../shared/components/common/GlyphBadge';
import { PriorityBadge } from '../../shared/components/common/PriorityBadge';
import { StatusLabel } from '../../shared/components/common/StatusLabel';
import { Tooltip } from '../../shared/components/common/Tooltip';
import type { TipCard, TipRow } from '../../shared/components/common/tipCard';
import { ClockCircleOutlined, ExternalLinkOutlined, LinkOutlined, RightOutlined, RollbackOutlined, WarningOutlined } from '../../shared/components/icons';
import { useT, type TFunc } from '../../shared/i18n';
import { planLabelForProvider } from '../../shared/types/providerMetadata';
import type { MessageKey } from '../../shared/i18n/catalog';
import {
  formatCodexResetCreditExpiry,
  formatObservedAgo,
  formatTimeWithCountdown,
  orderClaudeResetGrants,
  orderCodexResetCredits,
  quotaPlanLabel,
} from '../quota/quotaFormat';
import { renewalFacts, resetReadErrorOf, type CredentialActions, type CredentialCondition, type CredentialFacts, type CredentialFix, type CredentialNotice, type CredentialVerdict } from './credentialFacts';
import { CredentialWarmupBadge } from './credentials/CredentialWarmupBadge';
import { renewalLabel } from './credentials/credentialRecovery';
import { SIWC_BADGE_LABEL_KEYS } from './credentials/siwcBadge';
import { useRecordPopover } from './credentials/useRecordPopover';
import type { OAuthWorkspaceRecord } from './oauthWorkspaceLogic';
import styles from './CredentialSignals.module.css';

/*
 * How a credential's facts are drawn, one form for each kind (`credentialFacts.ts`): the verdict as a
 * pip and a word with its cause under it, notices as a line of words beside it, features as a strip of
 * quiet marks. The list, the cards and the drawer place these and never draw a condition of their own.
 */

const FIX_LABELS: Record<CredentialFix, MessageKey> = {
  signin: 'omc.reauthenticate',
  refresh: 'quota.btn_refresh_quota',
  'clear-cooldown': 'quota.clear_cooldown',
  renewal: 'recovery.view_details',
  siwc: 'siwc.rebind',
  warmup: 'warmup.manage',
};

/** Formats a valid JSON upstream payload with indentation so the expandable raw block stays readable. */
function formatRawUpstream(raw: string): string {
  const trimmed = raw.trim();
  if (!trimmed.startsWith('{') && !trimmed.startsWith('[')) return raw;
  try {
    return JSON.stringify(JSON.parse(trimmed), null, 2);
  } catch {
    return raw;
  }
}

/** What each fix does from a row or a card. */
function runFix(fix: CredentialFix, record: OAuthWorkspaceRecord, actions: CredentialActions): void {
  switch (fix) {
    case 'signin': actions.onReauthenticate(record); break;
    case 'refresh': actions.onRefreshQuota(record); break;
    case 'clear-cooldown': actions.onClearCooldown(record); break;
    case 'renewal': actions.onOpen(record, 'renewal'); break;
    case 'siwc': actions.onOpenSIWC(record); break;
    case 'warmup': actions.onManageWarmup?.(record); break;
  }
}

interface RecordSignalProps {
  record: OAuthWorkspaceRecord;
  facts: CredentialFacts;
  actions: CredentialActions;
}

/**
 * Conditions as a list: each one's name, what explains it, and the button that puts it right. The
 * popover of a row's notices and the head of the drawer's overview are the same list.
 */
export function CredentialConditionList({ conditions, isBusy, isQuiet = false, onFix, className }: {
  conditions: readonly (CredentialCondition | CredentialNotice | CredentialVerdict)[];
  isBusy: boolean;
  /** The credential is off: what would wait on the operator waits until it is on, as its row says. */
  isQuiet?: boolean;
  onFix: (fix: CredentialFix) => void;
  className?: string;
}) {
  const t = useT();
  return (
    <ul className={cn(styles.conditions, className)}>
      {conditions.map((condition) => {
        const isPassing = 'isPassing' in condition && condition.isPassing;
        return (
          <li className={styles.condition} key={'id' in condition ? condition.id : 'verdict'} data-credential-condition={'id' in condition ? condition.id : 'verdict'}>
            <div className={styles['condition-head']}>
              {'status' in condition ? (
                <StatusLabel tone={condition.status.tone} className={styles['condition-title']}>{condition.title}</StatusLabel>
              ) : (
                // A notice keeps the glyph and the ink it has in the row.
                <span className={cn(styles['condition-title'], styles['condition-notice'], (isPassing || isQuiet) && styles['notice-quiet'])}>
                  <span className={cn(styles['condition-notice-icon'], 'glyph-lead')} aria-hidden="true">
                    {isPassing ? <ClockCircleOutlined /> : <WarningOutlined />}
                  </span>
                  <span className="glyph-label">{condition.title}</span>
                </span>
              )}
              {(condition.fix || condition.link) && (
                <div className={styles['condition-actions']}>
                  {condition.link && (
                    <Button size="sm" icon={<ExternalLinkOutlined />} href={condition.link.url} target="_blank" rel="noreferrer noopener" className={styles['condition-link']} data-testid="auth-file-tos-appeal">
                      <span className="glyph-label is-clipped" data-tip={condition.link.label} data-tip-overflow="">{condition.link.label}</span>
                    </Button>
                  )}
                  {condition.fix && (
                    <Button size="sm" disabled={isBusy} onClick={() => onFix(condition.fix!)} data-credential-fix={condition.fix}>
                      {t(FIX_LABELS[condition.fix])}
                    </Button>
                  )}
                </div>
              )}
            </div>
            {condition.details.map((detail) => <p className={styles['condition-detail']} key={detail}>{detail}</p>)}
            {condition.facts && condition.facts.length > 0 && <FactList emphasis="quiet" className={styles['condition-facts']} facts={condition.facts} />}
            {condition.raw && (
              <details className={styles['condition-raw']}>
                <summary>{t('af.warning_raw')}</summary>
                <pre>{formatRawUpstream(condition.raw)}</pre>
              </details>
            )}
          </li>
        );
      })}
    </ul>
  );
}

/**
 * Conditions behind the words that name them: pressing the words opens the list with its fixes. The
 * row or card around them opens the credential, so a press stops here.
 */
function ConditionPopover({ record, facts, actions, conditions, tip, testId, children, ...trigger }: RecordSignalProps & {
  conditions: readonly (CredentialNotice | CredentialVerdict)[];
  /** What the words alone do not say, on hover while the list is closed. */
  tip?: TipCard;
  testId: string;
  className: string;
  children: ReactNode;
  'aria-label'?: string;
  [data: `data-${string}`]: string | undefined;
}) {
  const { isOpen, onOpenChange } = useRecordPopover();
  const button = (
    <button type="button" {...trigger} onClick={(event) => event.stopPropagation()}>
      {children}
    </button>
  );
  return (
    <Popover open={isOpen} onOpenChange={onOpenChange}>
      <PopoverTrigger render={tip ? <Tooltip card={tip} open={isOpen ? false : undefined}>{button}</Tooltip> : button} />
      <PopoverContent
        placement="bottomLeft"
        className={styles.popover}
        aria-label={conditions.map((condition) => condition.title).join(', ')}
        data-testid={testId}
        onClick={(event) => event.stopPropagation()}
      >
        <CredentialConditionList
          conditions={conditions}
          isBusy={facts.isBusy}
          isQuiet={facts.isDisabled}
          onFix={(fix) => {
            onOpenChange(false);
            runFix(fix, record, actions);
          }}
        />
      </PopoverContent>
    </Popover>
  );
}

/**
 * The verdict as a pip and a word. When something can be done about it the word is the way there:
 * straight to the sign-in it asks for, or to what explains it with the button that puts it right.
 */
function CredentialVerdictLabel({ record, facts, actions, nowMS }: RecordSignalProps & { nowMS: number }) {
  const t = useT();
  const { file, quota } = record;
  const { status, details, facts: readings = [], title, fix, link, raw } = facts.verdict;
  const card: TipCard = {
    heading: status.needsReauth ? t('omc.reauthenticate') : undefined,
    rows: [
      ...readings.map(({ label, value }): TipRow => ({ label, value })),
      ...(status.labelKey === 'recovery.account_restricted' ? [] : [{ label: t('recovery.renewal'), value: t(renewalLabel(file)) }]),
      ...renewalFacts(file, t).map(({ key, label, value }): TipRow => ({ label, value, tone: key === 'error' ? 'danger' : undefined })),
    ],
    notes: [...details, quota?.observed_at_ms ? formatObservedAgo(quota.observed_at_ms, nowMS, t) : null],
  };
  const isExplained = details.length > 0 || readings.length > 0 ? 'true' : undefined;
  if (status.needsReauth) {
    return (
      <Tooltip card={card}>
        <button
          type="button"
          className={styles.verdict}
          onClick={(event) => {
            event.stopPropagation();
            actions.onReauthenticate(record);
          }}
          aria-label={`${t('omc.reauthenticate')}: ${title}`}
          data-status-explained={isExplained}
        >
          <StatusLabel tone={status.tone} trailing={<RightOutlined className="rtl-mirror" />}>{title}</StatusLabel>
        </button>
      </Tooltip>
    );
  }
  if (fix || link || raw || status.labelKey === 'quota.status_partial_exhausted') {
    return (
      <ConditionPopover
        record={record}
        facts={facts}
        actions={actions}
        conditions={[facts.verdict]}
        tip={card}
        testId="oauth-credential-verdict-detail"
        className={styles.verdict}
        data-status-explained={isExplained}
        data-testid="oauth-credential-verdict"
      >
        <StatusLabel tone={status.tone}>{title}</StatusLabel>
      </ConditionPopover>
    );
  }
  return (
    <Tooltip card={card}>
      <StatusLabel tone={status.tone} tabIndex={0} data-status-explained={isExplained}>{title}</StatusLabel>
    </Tooltip>
  );
}

/**
 * The credential's state: its verdict, why or until when, and whatever else needs a look. All three
 * are words on fixed lines, so a row says what is wrong without being hovered.
 */
export function CredentialState({ record, facts, actions, nowMS, isQuiet = false, isInline = false }: RecordSignalProps & {
  nowMS: number;
  /** Runs the three along one line that wraps, where the state has a row to itself. */
  isInline?: boolean;
  /** Leaves a healthy verdict unsaid, where a phone has no room for what is as it should be. */
  isQuiet?: boolean;
}) {
  const { verdict, notices } = facts;
  const hasVerdict = !isQuiet || verdict.status.tone !== 'success';
  if (!hasVerdict && notices.length === 0) return null;
  return (
    <div className={cn(styles.state, isInline && styles['state-inline'])} data-testid="oauth-credential-status">
      {hasVerdict && (
        <div className={styles['verdict-group']}>
          <CredentialVerdictLabel record={record} facts={facts} actions={actions} nowMS={nowMS} />
          {verdict.cause && (
            <span className={styles.cause} data-tip={verdict.cause} data-tip-overflow="" data-credential-cause="">{verdict.cause}</span>
          )}
        </div>
      )}
      {notices.length > 0 && <CredentialNotices record={record} facts={facts} actions={actions} />}
    </div>
  );
}

/**
 * The most pressing notice in words and how many more there are; it opens all of them with their
 * fixes. The warning ink is for what waits on the operator: a notice that passes by itself is told
 * as quietly as the reason under a verdict.
 */
function CredentialNotices({ record, facts, actions }: RecordSignalProps) {
  const { notices } = facts;
  const [first] = notices;
  const more = notices.length - 1;
  return (
    <ConditionPopover
      record={record}
      facts={facts}
      actions={actions}
      conditions={notices}
      testId="oauth-credential-notices"
      className={cn(styles.notice, (first.isPassing || facts.isDisabled) && styles['notice-quiet'])}
      aria-label={`${notices.map((notice) => notice.title).join(', ')}: ${record.file.name}`}
      data-testid="oauth-credential-notice"
      data-credential-notice={first.id}
    >
      {first.isPassing ? <ClockCircleOutlined aria-hidden /> : <WarningOutlined aria-hidden />}
      <span className={cn(styles['notice-title'], 'glyph-label is-clipped')}>{first.title}</span>
      {more > 0 && <span className={styles['notice-more']}><span className="glyph-label">+{more}</span></span>}
    </ConditionPopover>
  );
}

/**
 * The plan and, after it, a mark for everything set up on the credential, always in this order and
 * always in neutral ink: routing, banked resets, warmup, SIWC. What is off, paused or not yet set up
 * is drawn fainter, and a mark keeps its own glyph whatever its feature is doing.
 * A feature in trouble keeps its mark here and says so in the notices, so a mark never appears,
 * changes colour or moves because something went wrong.
 */
export function CredentialFeatures({ record, facts, actions, nowMS, providerName, hasResets = true, className }: RecordSignalProps & {
  nowMS: number;
  /** The heading the credential is listed under, which its plan need not repeat. */
  providerName?: string;
  /** Off where the resets are listed in full beside the strip. */
  hasResets?: boolean;
  className?: string;
}) {
  const t = useT();
  const { file, quota } = record;
  const { credits, warmup, siwc } = facts;
  const plan = quotaPlanLabel(quota?.plan, t);
  // A plan named after its provider repeats the section heading above it.
  const planLabel = planLabelForProvider(plan, record.displayProvider, providerName);
  const marks: ReactNode[] = [];
  if (file.priority !== undefined || (file.weight ?? 1) !== 1) {
    marks.push(<PriorityBadge key="priority" priority={file.priority} weight={file.weight} />);
  }
  if (credits > 0 && hasResets) {
    const label = t('omc.reset_credits_count', { n: credits });
    marks.push(
      <GlyphBadge
        key="resets"
        glyph={<RollbackOutlined />}
        label={`${label}: ${file.name}`}
        card={resetTipCard(record, nowMS, t) ?? { heading: label, notes: [t('omc.quota_credit_available_hint')] }}
        onClick={(event) => {
          event.stopPropagation();
          actions.onOpen(record, 'overview');
        }}
        data-quota-credits={String(credits)}
      >
        {credits}
      </GlyphBadge>,
    );
  }
  if (warmup) {
    marks.push(
      <CredentialWarmupBadge key="warmup" warmup={warmup} name={file.name} onManage={actions.onManageWarmup ? () => actions.onManageWarmup?.(record) : undefined} />,
    );
  }
  // A credential that could bind SIWC but has not is an offer, which the menu makes.
  if (siwc && siwc !== 'bind') {
    const label = t('siwc.status_line', { state: t(SIWC_BADGE_LABEL_KEYS[siwc]) });
    marks.push(
      <GlyphBadge
        key="siwc"
        glyph={<LinkOutlined />}
        label={`${label}: ${file.name}`}
        card={{ heading: label }}
        isFaint={siwc === 'off' || siwc === 'pending'}
        onClick={(event) => {
          event.stopPropagation();
          actions.onOpenSIWC(record);
        }}
        data-siwc-badge={siwc}
      />,
    );
  }
  // Drawn even when empty: what follows it starts at the same place on every record.
  return (
    <div className={cn(styles.features, facts.isDisabled && styles['features-off'], className)}>
      {planLabel && <span className={styles.plan} data-tip={planLabel} data-tip-overflow="">{planLabel}</span>}
      {marks.length > 0 && <div className={styles.marks}>{marks}</div>}
    </div>
  );
}

/** When each banked reset expires, for the mark that only counts them. */
function resetTipCard(record: OAuthWorkspaceRecord, nowMS: number, t: TFunc): TipCard | null {
  const { quota } = record;
  // What is listed is the last bank that could be read.
  const readError = resetReadErrorOf(record, t);
  const credits = quota?.reset_credits;
  if (credits && credits.available_count > 0) {
    const rows = orderCodexResetCredits(credits.credits).map((credit, index): TipRow => {
      const expiry = formatCodexResetCreditExpiry(credit, nowMS, t);
      return {
        label: t('quota.reset_credit_item', { n: index + 1 }),
        value: expiry.isExpired ? expiry.primary : credit.expires_at_ms ? formatTimeWithCountdown(credit.expires_at_ms, nowMS, t) : '—',
        tone: expiry.isExpired ? 'danger' : undefined,
      };
    });
    const applicable = credits.applicable_available_count;
    return {
      heading: t('quota.reset_credits_title'),
      rows: rows.length > 0 ? rows : [{ label: t('quota.reset_available'), value: String(credits.available_count) }],
      notes: [applicable > 0 && applicable !== credits.available_count ? t('omc.quota_credit_applicable', { n: applicable }) : null, readError],
    };
  }
  const grants = orderClaudeResetGrants(quota?.reset_grants, nowMS);
  if (grants.length === 0) return null;
  return {
    heading: t('quota.resets_title'),
    rows: grants.map((grant): TipRow => ({
      label: grant.label || t('quota.reset_grant_untitled'),
      value: grant.ends_at_ms
        ? t('quota.reset_grant_summary_until', { left: grant.resets_left, total: grant.resets_total, when: formatTimeWithCountdown(grant.ends_at_ms, nowMS, t) })
        : t('quota.reset_grant_summary', { left: grant.resets_left, total: grant.resets_total }),
    })),
    notes: [readError],
  };
}
