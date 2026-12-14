import React from 'react';
import { formatErrorCode } from '../../shared/utils/format';
import { cn } from '@/shared/lib/utils';
import { Button } from '@/shared/components/ui/button';
import { Checkbox } from '@/shared/components/ui/checkbox';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/shared/components/ui/dropdown-menu';
import { useConfirmModal } from '../../shared/components/feedback';
import { CredentialRenewalBadge } from './credentials/CredentialRenewalBadge';
import { renewalDetail, renewalLabel } from './credentials/credentialRecovery';
import {
  deriveAuthFileIdentity,
  hasAuthFileStatusWarning,
  isAuthFileDisabled,
  isAuthFileProblem,
  summarizeAuthFileStatusMessage,
} from './credentials/authFileLogic';
import { SIWC_BADGE_LABEL_KEYS, type SIWCBadgeState } from './credentials/siwcBadge';
import { CredentialWarmupBadge } from './credentials/CredentialWarmupBadge';
import type { CredentialWarmup } from './credentials/warmupStatus';
import { InlineNameEditor, RenameButton, inlineNameEditableClass } from '../../shared/components/common/InlineName';
import { PriorityBadge } from '../../shared/components/common/PriorityBadge';
import { StatusLabel } from '../../shared/components/common/StatusLabel';
import { Tooltip } from '../../shared/components/common/Tooltip';
import {
  AppstoreOutlined,
  CheckOutlined,
  CheckSquareOutlined,
  DeleteOutlined,
  DisconnectOutlined,
  DownloadOutlined,
  EditOutlined,
  LinkOutlined,
  LoginOutlined,
  MoreOutlined,
  NoteOutlined,
  PlusOutlined,
  ProfileOutlined,
  RightOutlined,
  RenameOutlined,
  RollbackOutlined,
  StopOutlined,
  SyncOutlined,
  TimerResetOutlined,
  WarningOutlined,
} from '../../shared/components/icons';
import { useT, type TFunc } from '../../shared/i18n';
import { maskAccount } from '../../shared/utils/maskAccount';
import { formatGatewayTimestamp } from '../../shared/utils/time';
import {
  claudeResetGrantTotalLeft,
  formatCodexResetCreditExpiry,
  formatObservedAgo,
  formatResetReadError,
  formatTimeWithCountdown,
  orderClaudeResetGrants,
  orderCodexResetCredits,
  quotaPlanLabel,
} from '../quota/quotaFormat';
import type { TipCard, TipRow } from '../../shared/components/common/tipCard';
import { Switch } from '../../shared/components/common/Switch';
import { Tag } from '../../shared/components/common/Tag';
import { outlivedResetLine, refreshFailureLine } from '../quota/quotaAttempt';
import { describeQuotaCooldown } from '../quota/quotaCooldown';
import { describeAutoPause } from '../../shared/types/quotaAutoPause';
import { RedeemResetCreditDialog } from '../quota/RedeemResetCreditDialog';
import { isRangeCheckboxClick } from '../../shared/types/rowSelection';
import { quotaPartialExhaustionOf } from '../../shared/types/quotaPolicy';
import { credentialStatusOf, quotaLinesOf, type CredentialStatus, type QuotaLine } from './credentialSections';
import { maskedCredentialLabel, type OAuthWorkspaceRecord } from './oauthWorkspaceLogic';
import styles from './CredentialParts.module.css';

export type DetailSection = 'overview' | 'renewal' | 'configuration' | 'models';

/** Everything the workspace can do to one credential, wired once by the page for both views. */
export interface CredentialActions {
  isBusy: (record: OAuthWorkspaceRecord) => boolean;
  /**
   * Whether a write to the credential's file is under way - a delete, a batch refresh. Only that
   * holds its switch: a quota refresh reads the provider and does not touch whether CPA may use it.
   */
  isFileBusy?: (record: OAuthWorkspaceRecord) => boolean;
  isTogglingStatus?: (record: OAuthWorkspaceRecord) => boolean;
  isRefreshingQuota: (record: OAuthWorkspaceRecord) => boolean;
  siwcBadge: (record: OAuthWorkspaceRecord) => SIWCBadgeState | undefined;
  onSelect: (records: OAuthWorkspaceRecord[], isSelected: boolean) => void;
  /** Picks one credential, or with `isRange` the run from the last one picked to it. */
  onPick: (record: OAuthWorkspaceRecord, isRange: boolean) => void;
  onToggle: (record: OAuthWorkspaceRecord) => void;
  onDownload: (record: OAuthWorkspaceRecord) => void;
  onDelete: (record: OAuthWorkspaceRecord) => void;
  onOpen: (record: OAuthWorkspaceRecord, section: DetailSection) => void;
  /** Saves the credential's own name; resolves false when it was not saved. */
  onRename: (record: OAuthWorkspaceRecord, displayName: string) => Promise<boolean>;
  onRefreshQuota: (record: OAuthWorkspaceRecord) => void;
  onClearCooldown: (record: OAuthWorkspaceRecord) => void;
  onReleaseSessionAffinity?: (record: OAuthWorkspaceRecord) => void;
  onRedeemCredit: (record: OAuthWorkspaceRecord, creditId?: string) => unknown | Promise<unknown>;
  onReauthenticate: (record: OAuthWorkspaceRecord) => void;
  onOpenSIWC: (record: OAuthWorkspaceRecord) => void;
  /** Opens the provider's model rules on the disabled-models tab, at this credential's provider. */
  onOpenModelRules: (record: OAuthWorkspaceRecord) => void;
  /** The credential's warmup tasks and what they amount to; absent when it has none. */
  warmup?: (record: OAuthWorkspaceRecord) => CredentialWarmup | undefined;
  /** Opens the warmup settings at this credential's tasks. */
  onManageWarmup?: (record: OAuthWorkspaceRecord) => void;
}

/**
 * What both views say about a credential, derived once: its name and account, its one state and
 * why, its limits, and which actions it can take now.
 */
export interface CredentialFacts {
  displayName: string;
  account: string;
  /** The headline before the account is revealed: the operator's name, the masked account, or the file. */
  headline: string;
  isDisabled: boolean;
  status: CredentialStatus;
  /** Why the state is what it is, when the state alone does not say. */
  explanation: string | null;
  failure: string | null;
  warning?: string;
  /** The credential's limits, a family to a line, as the quota tracks draw them. */
  quotaLines: QuotaLine[];
  siwc?: SIWCBadgeState;
  warmup?: CredentialWarmup;
  credits: number;
  resetReadError: string | null;
  canRename: boolean;
  isBusy: boolean;
  isFileBusy: boolean;
  isTogglingStatus: boolean;
  isRefreshing: boolean;
  /** The reading is out of date or failed, and a refresh is the operator's fix. */
  needsRefresh: boolean;
  /** Stale and disabled readings are drawn faded: the numbers are not being acted on. */
  isQuotaMuted: boolean;
}

export function credentialFacts(record: OAuthWorkspaceRecord, actions: CredentialActions, nowMS: number, t: TFunc): CredentialFacts {
  const { file, quota } = record;
  const identity = deriveAuthFileIdentity(file);
  const account = identity.isAccountPrimary ? identity.primary : '';
  const displayName = file.display_name?.trim() ?? '';
  const isDisabled = isAuthFileDisabled(file);
  const status = credentialStatusOf(record, isDisabled, isAuthFileProblem(file));
  // A failed refresh leaves the last good reading standing, possibly under a status that still says
  // Normal; the credential has to say so, or whoever opens the page later trusts numbers nobody has.
  const failure = quota ? refreshFailureLine(quota, nowMS, t) : null;
  const autoPauseExplanation = isDisabled && quota?.auto_pause?.is_active
    ? describeAutoPause(quota.auto_pause, nowMS, t)
    : null;
  const partial = !isDisabled
    && (record.quotaCondition === 'warning' || record.quotaCondition === 'healthy')
    ? quotaPartialExhaustionOf(quota)
    : { exhaustedPools: [] as string[], hasKnownAvailable: false };
  const partialDescKey = partial.hasKnownAvailable ? 'quota.partial_exhausted_desc' : 'quota.partial_exhausted_unknown_desc';
  const isRestricted = status.labelKey === 'recovery.account_restricted';
  const restrictionHint = isRestricted ? t(renewalDetail(file)) : null;
  const explanation = restrictionHint
    ?? autoPauseExplanation
    ?? failure
    ?? (quota ? outlivedResetLine(quota, t) : null)
    ?? (record.quotaCondition === 'cooldown' ? describeQuotaCooldown(quota?.active_cooldown?.reason, t('quota.cooldown_active_desc')) : null)
    ?? (partial.exhaustedPools.length > 0 ? t(partialDescKey, { pools: partial.exhaustedPools.join(', ') }) : null);
  return {
    displayName,
    account,
    headline: displayName || (account ? maskAccount(account) : identity.primary),
    isDisabled,
    status,
    explanation,
    failure,
    warning: hasAuthFileStatusWarning(file) && file.status_message ? file.status_message : undefined,
    quotaLines: quotaLinesOf(record),
    siwc: actions.siwcBadge(record),
    warmup: actions.warmup?.(record),
    credits: (quota?.reset_credits?.available_count ?? 0) > 0
      ? (quota?.reset_credits?.available_count ?? 0)
      : claudeResetGrantTotalLeft(quota?.reset_grants, nowMS),
    resetReadError: quota?.reset_credits?.error?.trim() || quota?.reset_grants_error?.trim() || null,
    canRename: !file.runtime_only && record.hasUniqueFileName,
    isBusy: actions.isBusy(record),
    isFileBusy: actions.isFileBusy?.(record) ?? actions.isBusy(record),
    isTogglingStatus: actions.isTogglingStatus?.(record) ?? false,
    isRefreshing: actions.isRefreshingQuota(record),
    needsRefresh: !isRestricted && !status.needsReauth && (status.canRefreshFix || Boolean(failure)) && record.canRefreshQuota,
    isQuotaMuted: isDisabled || isRestricted || record.quotaCondition === 'stale'
      || record.quotaCondition === 'error' || record.quotaCondition === 'reauth',
  };
}

export function SelectBox({ record, isSelected, isBusy, actions }: {
  record: OAuthWorkspaceRecord;
  isSelected: boolean;
  isBusy: boolean;
  actions: CredentialActions;
}) {
  const t = useT();
  if (record.file.runtime_only) return <span className={styles['select-space']} />;
  return (
    <Checkbox
      checked={isSelected}
      disabled={isBusy || !record.canSelectForFileBatch}
      onCheckedChange={(_checked, details) => actions.onPick(record, isRangeCheckboxClick(details.event as MouseEvent))}
      onClick={(event) => event.stopPropagation()}
      aria-label={t('af.select_one', { name: record.file.name })}
    />
  );
}

/**
 * The credential's name: the operator's own when there is one, with the account it stands for on the
 * line under it, masked until asked for. A rename edits the name where it stands.
 */
export function CredentialName({ record, facts, isRenaming, onRename, onRenamed, actions, size = 'default' }: {
  record: OAuthWorkspaceRecord;
  facts: CredentialFacts;
  isRenaming: boolean;
  onRename: () => void;
  onRenamed: () => void;
  actions: CredentialActions;
  size?: 'default' | 'large';
}) {
  const t = useT();
  const { file } = record;
  // The account stays masked in the list; a click on it opens the credential, whose details show it whole.
  const accountToggle = facts.account ? (
    <span className={facts.displayName ? styles.account : cn(styles.primary, 'glyph-label is-clipped')}>{maskAccount(facts.account)}</span>
  ) : null;
  return (
    <div className={cn(styles.name, size === 'large' && styles['name-large'], facts.canRename && inlineNameEditableClass)}>
      <div className={styles['name-line']}>
        {isRenaming ? (
          <InlineNameEditor
            initial={facts.displayName}
            label={`${t('af.field_display_name')}: ${file.name}`}
            placeholder={t('af.display_name_placeholder')}
            data-testid="oauth-credential-name-input"
            onCommit={async (next) => {
              const isSaved = await actions.onRename(record, next);
              if (isSaved) onRenamed();
              return isSaved;
            }}
            onCancel={onRenamed}
          />
        ) : facts.displayName ? (
          <span className={cn(styles.primary, 'glyph-label is-clipped')} data-tip={facts.displayName} data-tip-overflow="" data-credential-display-name="true">{facts.displayName}</span>
        ) : accountToggle ?? <span className={cn(styles.primary, 'glyph-label is-clipped')} data-tip={file.name} data-tip-overflow="">{facts.headline}</span>}
        {file.note && !isRenaming && (
          <Tooltip title={<span className={styles['note-tip']}>{file.note}</span>}>
            <span className={styles.note} tabIndex={0} role="img" aria-label={`${t('af.field_note')}: ${file.note}`} data-credential-note="true">
              <NoteOutlined />
            </span>
          </Tooltip>
        )}
        {(facts.warning || !record.hasUniqueFileName) && (
          <Tooltip title={facts.warning ? summarizeAuthFileStatusMessage(facts.warning) : t('omc.duplicate_file_identity', { name: record.fileName })}>
            <span className={styles.warning} tabIndex={0} role="img" data-testid="oauth-credential-warning" aria-label={facts.warning ?? t('omc.duplicate_file_identity', { name: record.fileName })}>
              <WarningOutlined aria-hidden />
            </span>
          </Tooltip>
        )}
        {/* Last on the line: hidden, it holds its width after everything the line already shows. */}
        {facts.canRename && !isRenaming && (
          <RenameButton label={file.name} disabled={facts.isBusy} onClick={onRename} data-testid="oauth-credential-rename" />
        )}
      </div>
      {facts.displayName && accountToggle && <div className={styles['account-line']}>{accountToggle}</div>}
    </div>
  );
}

function buildResetBadgeTipCard(record: OAuthWorkspaceRecord, nowMS: number, t: TFunc): TipCard | null {
  const quota = record.quota;
  if (!quota) return null;
  const codexCredits = quota.reset_credits;
  if ((codexCredits?.available_count ?? 0) > 0 && codexCredits) {
    const ordered = orderCodexResetCredits(codexCredits.credits);
    const rows: TipRow[] = ordered.length > 0
      ? ordered.map((credit, index): TipRow => {
        const expiry = formatCodexResetCreditExpiry(credit, nowMS, t);
        const value = expiry.isExpired
          ? expiry.primary
          : credit.expires_at_ms
            ? formatTimeWithCountdown(credit.expires_at_ms, nowMS, t)
            : '—';
        return {
          label: t('quota.reset_credit_item', { n: index + 1 }),
          value,
          tone: expiry.isExpired ? 'danger' : undefined,
        };
      })
      : [{ label: t('quota.reset_credits_title'), value: String(codexCredits.available_count) }];
    const notes: string[] = [];
    if (codexCredits.applicable_available_count > 0 && codexCredits.applicable_available_count !== codexCredits.available_count) {
      notes.push(t('omc.quota_credit_applicable', { n: codexCredits.applicable_available_count }));
    }
    const errText = formatResetReadError(codexCredits.error, t);
    if (errText) notes.push(errText);
    return { heading: t('quota.reset_credits_title'), rows, notes: notes.length > 0 ? notes : undefined };
  }

  const liveGrants = orderClaudeResetGrants(quota.reset_grants, nowMS);
  if (liveGrants.length > 0) {
    const rows: TipRow[] = liveGrants.map((grant) => ({
      label: grant.label || t('quota.reset_grant_untitled'),
      value: grant.ends_at_ms
        ? t('quota.reset_grant_summary_until', {
          left: grant.resets_left,
          total: grant.resets_total,
          when: formatTimeWithCountdown(grant.ends_at_ms, nowMS, t),
        })
        : t('quota.reset_grant_summary', { left: grant.resets_left, total: grant.resets_total }),
    }));
    const errText = formatResetReadError(quota.reset_grants_error, t);
    return { heading: t('quota.resets_title'), rows, notes: errText ? [errText] : undefined };
  }
  return null;
}

/** The plan, routing priority, banked resets and warmup tag: the facts that sit beside a name. */
export function CredentialTraits({ record, facts, actions, nowMS, showResetError = true }: {
  record: OAuthWorkspaceRecord;
  facts: CredentialFacts;
  actions: CredentialActions;
  nowMS: number;
  /** Card view renders reset-read failures inline below the quota tracks instead of repeating them here. */
  showResetError?: boolean;
}) {
  const t = useT();
  const plan = record.quota?.plan;
  const planLabel = quotaPlanLabel(plan, t);
  const resetErrorText = showResetError ? formatResetReadError(facts.resetReadError ?? undefined, t) : null;
  const hasTraits = Boolean(planLabel) || record.file.priority !== undefined || (record.file.weight ?? 1) !== 1
    || plan?.subscription_active === false || facts.credits > 0 || Boolean(resetErrorText) || Boolean(facts.warmup);
  if (!hasTraits) return null;
  const resetCard = facts.credits > 0 ? buildResetBadgeTipCard(record, nowMS, t) : null;
  return (
    <div className={styles.traits}>
      {/* The plan says what the account can do, so it leads what is said about it. */}
      {planLabel && <Tag size="small">{planLabel}</Tag>}
      {plan?.subscription_active === false && (
        <StatusLabel size="small" tone="warn" data-subscription-inactive="true">{t('quota.subscription_inactive')}</StatusLabel>
      )}
      <PriorityBadge priority={record.file.priority} weight={record.file.weight} />
      {facts.credits > 0 && (
        <Tooltip card={resetCard ?? undefined} title={resetCard ? undefined : t('omc.quota_credit_available_hint')}>
          <button
            type="button"
            className={cn('tag is-small is-accent', styles.credits)}
            data-quota-credits={facts.credits}
            onClick={(event) => {
              event.stopPropagation();
              actions.onOpen(record, 'overview');
            }}
            aria-label={`${t('omc.reset_credits_count', { n: facts.credits })}: ${record.file.name}`}
          >
            <RollbackOutlined aria-hidden="true" />
            <span className="glyph-label">{t('omc.reset_credits_count', { n: facts.credits })}</span>
          </button>
        </Tooltip>
      )}
      {facts.credits === 0 && resetErrorText && (
        <Tooltip title={resetErrorText}>
          <button
            type="button"
            className={cn('tag is-small is-warn', styles['credits-warn'])}
            data-quota-reset-error="true"
            onClick={(event) => {
              event.stopPropagation();
              actions.onOpen(record, 'overview');
            }}
            aria-label={`${t('quota.reset_read_failed_short')}: ${record.file.name}`}
          >
            <WarningOutlined aria-hidden="true" />
            <span className="glyph-label">{t('quota.reset_read_failed_short')}</span>
          </button>
        </Tooltip>
      )}
      {facts.warmup && (
        <CredentialWarmupBadge
          warmup={facts.warmup}
          name={record.file.name}
          onManage={actions.onManageWarmup ? () => actions.onManageWarmup?.(record) : undefined}
        />
      )}
    </div>
  );
}

const SIWC_STATE_GLYPHS: Record<SIWCBadgeState, React.ReactNode> = {
  active: <CheckOutlined aria-hidden />,
  rebind: <WarningOutlined aria-hidden />,
  pending: <SyncOutlined spin aria-hidden />,
  off: <StopOutlined aria-hidden />,
  bind: <PlusOutlined aria-hidden />,
};

/**
 * The credential's one state, with what explains it in its tooltip. A state that asks for a sign-in
 * is itself the way to it. Renewal retries and a failed refresh sit beside it; SIWC, when the
 * provider offers it, follows as a quiet line that opens its settings.
 */
export function CredentialState({ record, facts, actions, nowMS, hasSIWC = true, isQuiet = false }: {
  record: OAuthWorkspaceRecord;
  facts: CredentialFacts;
  actions: CredentialActions;
  nowMS: number;
  hasSIWC?: boolean;
  /** Says only what needs the operator: a Normal state and a settled SIWC binding go unsaid. */
  isQuiet?: boolean;
}) {
  const t = useT();
  const { file, quota } = record;
  const { status, explanation, failure, siwc } = facts;
  const hasStatus = !isQuiet || status.tone !== 'success' || Boolean(explanation);
  const hasSIWCLine = hasSIWC && siwc && (!isQuiet || siwc === 'rebind' || siwc === 'pending');
  return (
    <div className={styles.state} data-testid="oauth-credential-status" data-credential-renewal>
      <div className={styles['state-main']}>
        {hasStatus && <Tooltip card={{
          heading: status.needsReauth ? t('omc.reauthenticate') : undefined,
          rows: [
            status.labelKey !== 'recovery.account_restricted' ? { label: t('recovery.renewal'), value: t(renewalLabel(file)) } : null,
            file.access_token_expires_at ? { label: t('recovery.access_expires'), value: formatGatewayTimestamp(file.access_token_expires_at) } : null,
            file.next_refresh_after ? { label: t('recovery.next_refresh'), value: formatGatewayTimestamp(file.next_refresh_after) } : null,
            file.refresh_error
              ? { label: t('recovery.refresh_error'), value: formatErrorCode({ code: file.refresh_error.code, status: file.refresh_error.http_status }), tone: 'danger' as const }
              : null,
          ].filter((row) => row !== null),
          notes: [explanation, quota?.observed_at_ms ? formatObservedAgo(quota.observed_at_ms, nowMS, t) : null],
        }}>
          {status.needsReauth ? (
            <button
              type="button"
              className={styles.reauth}
              onClick={(event) => {
                event.stopPropagation();
                actions.onReauthenticate(record);
              }}
              aria-label={`${t('omc.reauthenticate')}: ${t(status.labelKey)}`}
              data-status-explained={explanation ? 'true' : undefined}
            >
              <StatusLabel tone={status.tone} trailing={<RightOutlined />}>{t(status.labelKey)}</StatusLabel>
            </button>
          ) : (
            <StatusLabel tone={status.tone} tabIndex={0} data-status-explained={explanation ? 'true' : undefined}>{t(status.labelKey)}</StatusLabel>
          )}
        </Tooltip>}
        <CredentialRenewalBadge file={file} onOpen={() => actions.onOpen(record, 'renewal')} />
        {failure && !status.needsReauth && (
          <span className={styles.failed} data-tip={failure} data-quota-failure-line="failed">{t('omc.status_refresh_failed')}</span>
        )}
      </div>
      {hasSIWCLine && (
        <button
          type="button"
          className={cn(styles.siwc, styles[`siwc-${siwc}`])}
          data-siwc-badge={siwc}
          onClick={(event) => {
            event.stopPropagation();
            actions.onOpenSIWC(record);
          }}
          aria-label={t('siwc.badge_aria', { name: file.name })}
        >
          {SIWC_STATE_GLYPHS[siwc]}
          <span>{t('siwc.status_line', { state: t(SIWC_BADGE_LABEL_KEYS[siwc]) })}</span>
        </button>
      )}
    </div>
  );
}

/**
 * Whether the gateway may use the credential: a column of its own in the list, the card's head corner.
 *
 * The switch is small, and it sits on a row whose body opens the credential, so a press that landed a
 * few pixels off it used to open the drawer instead - the switch read as one that could not be hit.
 * Its target is therefore the whole box it stands in: a press anywhere in it flips the switch, and
 * never reaches the row.
 */
export function CredentialSwitch({ record, facts, actions, className }: {
  record: OAuthWorkspaceRecord;
  facts: CredentialFacts;
  actions: CredentialActions;
  className?: string;
}) {
  const t = useT();
  const { file } = record;
  const switchRef = React.useRef<HTMLButtonElement>(null);
  const isDisabled = facts.isFileBusy || file.runtime_only || !record.canSelectForFileBatch;
  return (
    <span
      className={cn(styles['switch-hit'], isDisabled && styles['switch-hit-disabled'], className)}
      data-control-hit=""
      onClick={(event) => {
        event.stopPropagation();
        if (event.target === event.currentTarget && !isDisabled) switchRef.current?.click();
      }}
    >
      <Switch
        ref={switchRef}
        size="small"
        checked={!facts.isDisabled}
        aria-busy={facts.isTogglingStatus || undefined}
        disabled={isDisabled}
        onChange={() => actions.onToggle(record)}
        aria-label={t('af.status_toggle_label', { name: file.name })}
      />
    </span>
  );
}

/** The configuration glyph: the credential's settings, one click from its row. */
export function EditCredentialButton({ record, facts, actions }: { record: OAuthWorkspaceRecord; facts: CredentialFacts; actions: CredentialActions }) {
  const t = useT();
  return (
    <Tooltip title={t('omc.fleet_action_configure')}>
      <Button
        variant="ghost"
        size="sm"
        className={styles['icon-action']}
        icon={<EditOutlined />}
        disabled={facts.isBusy || !record.canSelectForFileBatch}
        onClick={(event) => {
          event.stopPropagation();
          actions.onOpen(record, 'configuration');
        }}
        aria-label={`${t('omc.fleet_action_configure')}: ${record.file.name}`}
        data-testid="oauth-credential-configure"
      />
    </Tooltip>
  );
}

/** The refresh glyph: the action an operator takes most, marked when a refresh is the fix. */
export function RefreshQuotaButton({ record, facts, actions }: { record: OAuthWorkspaceRecord; facts: CredentialFacts; actions: CredentialActions }) {
  const t = useT();
  if (!record.canRefreshQuota) return <span className={styles['action-space']} aria-hidden="true" />;
  const label = facts.needsRefresh
    ? `${t('quota.btn_refresh_quota')}: ${record.file.name} (${t('omc.refresh_needed')})`
    : `${t('quota.btn_refresh_quota')}: ${record.file.name}`;
  return (
    <Tooltip title={t('quota.btn_refresh_quota')} card={facts.needsRefresh ? { heading: t('quota.btn_refresh_quota'), notes: [t('omc.refresh_needed')] } : null}>
      <Button
        variant="ghost"
        size="sm"
        className={cn(styles['icon-action'], facts.needsRefresh && styles['refresh-needed'])}
        icon={<SyncOutlined spin={facts.isRefreshing} />}
        disabled={facts.isBusy || facts.isRefreshing}
        onClick={(event) => {
          event.stopPropagation();
          actions.onRefreshQuota(record);
        }}
        aria-label={label}
        data-testid="oauth-credential-refresh"
        data-needs-refresh={facts.needsRefresh ? 'true' : undefined}
      />
    </Tooltip>
  );
}

type ActionKey =
  | 'details' | 'refresh' | 'select' | 'edit' | 'models' | 'model-rules' | 'rename' | 'reauth' | 'clear-cooldown' | 'release-affinity' | 'redeem' | 'siwc' | 'download' | 'delete';

/**
 * Every action one credential can take, in one order, behind a row's or card's ellipsis. What
 * cannot be done now is offered disabled rather than hidden, so the menu does not change shape
 * between credentials.
 */
function actionList(record: OAuthWorkspaceRecord, facts: CredentialFacts, t: TFunc, hasRefresh: boolean) {
  const { file } = record;
  const canFile = record.canSelectForFileBatch;
  return [
    { key: 'details' as const, icon: <ProfileOutlined />, label: t('common.details'), disabled: facts.isBusy },
    {
      key: 'refresh' as const, icon: <SyncOutlined />, label: t('quota.btn_refresh_quota'),
      disabled: facts.isBusy || facts.isRefreshing, hidden: !hasRefresh || !record.canRefreshQuota,
    },
    { key: 'select' as const, icon: <CheckSquareOutlined />, label: t('omc.fleet_action_select'), disabled: facts.isBusy || !canFile },
    { key: 'edit' as const, icon: <EditOutlined />, label: t('omc.fleet_action_configure'), disabled: facts.isBusy || !canFile },
    { key: 'models' as const, icon: <AppstoreOutlined />, label: t('af.models_btn'), disabled: facts.isBusy || file.runtime_only },
    { key: 'model-rules' as const, icon: <StopOutlined />, label: t('af.rules_disable_models'), disabled: facts.isBusy },
    { key: 'rename' as const, icon: <RenameOutlined />, label: t('af.rename'), disabled: facts.isBusy || !facts.canRename },
    { key: 'reauth' as const, icon: <LoginOutlined />, label: t('omc.reauthenticate'), disabled: facts.isBusy || !record.canEditFile, hidden: !record.authorizationProviderId },
    { key: 'clear-cooldown' as const, icon: <TimerResetOutlined />, label: t('quota.clear_cooldown'), disabled: facts.isBusy || !record.canClearCooldown, hidden: !record.canClearCooldown },
    { key: 'release-affinity' as const, icon: <DisconnectOutlined />, label: t('orch.release_affinity'), disabled: facts.isBusy || !record.canReleaseSessionAffinity, hidden: !record.canReleaseSessionAffinity },
    { key: 'redeem' as const, icon: <RollbackOutlined />, label: t('omc.fleet_action_redeem'), disabled: facts.isBusy || !record.canRedeemCredit, hidden: !record.canRedeemCredit },
    { key: 'siwc' as const, icon: <LinkOutlined />, label: t('siwc.menu'), disabled: facts.isBusy, hidden: !facts.siwc },
    { key: 'download' as const, icon: <DownloadOutlined />, label: t('af.download_credential'), disabled: facts.isBusy || file.runtime_only || !canFile },
    { key: 'delete' as const, icon: <DeleteOutlined />, label: t('af.delete_credential'), disabled: facts.isBusy || file.runtime_only || !canFile, danger: true },
  ].filter((action) => !action.hidden);
}

function useRunAction(record: OAuthWorkspaceRecord, actions: CredentialActions, onRename: () => void, onRedeem: () => void) {
  const t = useT();
  const modal = useConfirmModal();
  return (key: ActionKey) => {
    switch (key) {
      case 'details': actions.onOpen(record, 'overview'); break;
      case 'refresh': actions.onRefreshQuota(record); break;
      case 'select': actions.onSelect([record], true); break;
      case 'edit': actions.onOpen(record, 'configuration'); break;
      case 'models': actions.onOpen(record, 'models'); break;
      case 'model-rules': actions.onOpenModelRules(record); break;
      case 'rename': onRename(); break;
      case 'reauth': actions.onReauthenticate(record); break;
      case 'clear-cooldown': actions.onClearCooldown(record); break;
      case 'release-affinity': actions.onReleaseSessionAffinity?.(record); break;
      case 'redeem': onRedeem(); break;
      case 'siwc': actions.onOpenSIWC(record); break;
      case 'download': actions.onDownload(record); break;
      case 'delete':
        modal.confirm({
          title: t('af.delete_one_title'),
          content: record.file.name,
          okText: t('common.delete'),
          cancelText: t('common.cancel'),
          okButtonProps: { danger: true },
          onOk: () => actions.onDelete(record),
        });
        break;
    }
  };
}

export function CredentialMenu({ record, facts, actions, onRename, hasRefresh = false }: {
  record: OAuthWorkspaceRecord;
  facts: CredentialFacts;
  actions: CredentialActions;
  onRename: () => void;
  /** Offers the quota refresh, for a row that has no refresh glyph of its own. */
  hasRefresh?: boolean;
}) {
  const t = useT();
  const [isRedeemOpen, setIsRedeemOpen] = React.useState(false);
  const run = useRunAction(record, actions, onRename, () => setIsRedeemOpen(true));
  const list = actionList(record, facts, t, hasRefresh);
  const splitIndex = list.findIndex((action) => action.key === 'download');
  const groups = splitIndex > 0 ? [list.slice(0, splitIndex), list.slice(splitIndex)] : [list];
  const [isOpen, setIsOpen] = React.useState(false);
  return (
    <>
      <DropdownMenu open={isOpen} onOpenChange={setIsOpen}>
        <DropdownMenuTrigger
          render={
            <Tooltip title={t('keys.actions_more')} open={isOpen ? false : undefined}>
              <Button
                variant="ghost"
                size="sm"
                className={styles['icon-action']}
                icon={<MoreOutlined />}
                onClick={(event) => event.stopPropagation()}
                aria-label={`${t('keys.actions_more')}: ${record.file.name}`}
              />
            </Tooltip>
          }
        />
        <DropdownMenuContent placement="bottomRight" onClick={(event) => event.stopPropagation()}>
          {groups.map((group, groupIndex) => (
            <React.Fragment key={group[0]?.key ?? groupIndex}>
              {groupIndex > 0 && <DropdownMenuSeparator />}
              <DropdownMenuGroup>
                {group.map((action) => (
                  <DropdownMenuItem
                    key={action.key}
                    icon={action.icon}
                    disabled={action.disabled}
                    danger={action.danger}
                    onClick={(event) => {
                      event.stopPropagation();
                      run(action.key as ActionKey);
                    }}
                  >
                    {action.label}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuGroup>
            </React.Fragment>
          ))}
        </DropdownMenuContent>
      </DropdownMenu>
      {(record.canRedeemCredit || isRedeemOpen) && (
        <RedeemResetCreditDialog
          open={isRedeemOpen}
          credits={record.quota?.reset_credits}
          targetName={maskedCredentialLabel(record)}
          onConfirm={(creditId) => actions.onRedeemCredit(record, creditId)}
          onClose={() => setIsRedeemOpen(false)}
        />
      )}
    </>
  );
}
