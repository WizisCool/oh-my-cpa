import type { MessageKey } from '../../shared/i18n/catalog';
import type { TFunc } from '../../shared/i18n';
import { describeAutoPause } from '../../shared/types/quotaAutoPause';
import { quotaPartialExhaustionOf, quotaRecoveryAtMS } from '../../shared/types/quotaPolicy';
import { formatErrorCode } from '../../shared/utils/format';
import { formatCredentialAccount } from '../../shared/types/credentialIdentity';
import type { QuotaMetric } from '../../shared/types/quota';
import { ACCOUNT_MASK, maskAccountIn } from '../../shared/utils/maskAccount';
import { formatGatewayTimestamp } from '../../shared/utils/time';
import { formatQuotaError } from '../../shared/utils/quotaRefresh';
import { outlivedResetLine, refreshFailureLine } from '../quota/quotaAttempt';
import { describeQuotaCooldown } from '../quota/quotaCooldown';
import { quotaWindowParts } from '../quota/quotaWindowSelection';
import { claudeResetGrantTotalLeft, formatCountdown, formatObservedAgo, formatResetReadError, formatTimeWithCountdown } from '../quota/quotaFormat';
import { credentialStatusOf, quotaLinesOf, type CredentialStatus, type QuotaLine } from './credentialSections';
import {
  deriveAuthFileIdentity,
  deriveAuthFileTOSAppeal,
  hasAuthFileStatusWarning,
  isAccountRestricted,
  isAuthFileDisabled,
  isAuthFileProblem,
  summarizeAuthFileStatusMessage,
  type AuthFileTOSAppeal,
} from './credentials/authFileLogic';
import { renewalDetail, renewalKind } from './credentials/credentialRecovery';
import { SIWC_BADGE_LABEL_KEYS, type SIWCBadgeState } from './credentials/siwcBadge';
import type { CredentialWarmup } from './credentials/warmupStatus';
import type { OAuthWorkspaceRecord } from './oauthWorkspaceLogic';

/**
 * What the workspace says about a credential, derived once for every place that draws it.
 *
 * A credential collects conditions from many sources - the account, the gateway, the quota reading,
 * renewal, SIWC, warmup - and each used to bring its own mark to the row. They are sorted here by
 * what they ask of the operator instead, and each kind has one form wherever it is drawn:
 *
 * - the verdict: the one state that decides whether the credential serves, and its cause;
 * - notices: everything else that needs a look, in words, each with its fix: what waits for the
 *   operator first, then what passes by itself;
 * - features: what is set up and working, which the view draws as quiet marks and never colours.
 *
 * A condition the verdict already states is not a notice as well. Something new to say about a
 * credential is one more entry in `NOTICES` or one more mark, never a new place on the row.
 */

export type DetailSection = 'overview' | 'renewal' | 'configuration' | 'models' | 'excluded';

/** Everything the workspace can do to one credential, wired once by the page for every view. */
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
  /** The credential's warmup tasks and what they amount to; absent when it has none. */
  warmup?: (record: OAuthWorkspaceRecord) => CredentialWarmup | undefined;
  /** Opens the warmup settings at this credential's tasks. */
  onManageWarmup?: (record: OAuthWorkspaceRecord) => void;
}

/** What puts a condition right, as an action the views already have. */
export type CredentialFix = 'signin' | 'refresh' | 'clear-cooldown' | 'renewal' | 'siwc' | 'warmup';

/** A condition in words: what it is, what explains it and what puts it right. */
export interface CredentialCondition {
  title: string;
  /** Sentences that explain it, most telling first. */
  details: readonly string[];
  facts?: readonly { key: string; label: string; value: string }[];
  /** The upstream's own body, when `details` only summarises it. */
  raw?: string;
  link?: AuthFileTOSAppeal;
  fix?: CredentialFix;
}

export type CredentialNoticeId =
  | 'account-message'
  | 'duplicate-file'
  | 'siwc-rebind'
  | 'refresh-failed'
  | 'warmup-issue'
  | 'subscription-inactive'
  | 'reset-read-failed'
  | 'cooldown'
  | 'pool-exhausted'
  | 'model-cooldown'
  | 'renewal-retry';

/** Something that needs a look without deciding whether the credential serves. */
export interface CredentialNotice extends CredentialCondition {
  id: CredentialNoticeId;
  /** It ends without the operator: CPA retries it, or its time runs out. */
  isPassing: boolean;
}

/** The credential's one state, with the short cause a row prints under it. */
export interface CredentialVerdict extends CredentialCondition {
  status: CredentialStatus;
  /** Why, or until when, in a few words; null when the state says it all. */
  cause: string | null;
}

export interface CredentialFacts {
  displayName: string;
  account: string;
  /** The account as shown beside a custom name: unmasked for WorkBuddy usernames, masked otherwise. */
  accountLabel: string;
  /** The headline before the account is revealed: the operator's name, the account label, or the file. */
  headline: string;
  isDisabled: boolean;
  verdict: CredentialVerdict;
  notices: readonly CredentialNotice[];
  /** Full subsystem notices for the detail drawer, including operational entries suppressed on disabled rows. */
  drawerNotices: readonly CredentialNotice[];
  /** Why there is no reading to draw, when the credential knows. */
  missingQuotaReason: string | null;
  /** The credential's limits, a family to a line, as the quota tracks draw them. */
  quotaLines: QuotaLine[];
  /** A plugin's summary figures that no bar already shows. */
  quotaMetrics: QuotaMetric[];
  siwc?: SIWCBadgeState;
  warmup?: CredentialWarmup;
  credits: number;
  canRename: boolean;
  isBusy: boolean;
  isFileBusy: boolean;
  isTogglingStatus: boolean;
  isRefreshing: boolean;
  /** The reading is out of date or failed, and a refresh is the operator's fix. */
  needsRefresh: boolean;
  /** Stale, failed and disabled readings step back: the numbers are not being acted on. */
  isQuotaMuted: boolean;
}

interface NoticeContext {
  record: OAuthWorkspaceRecord;
  status: CredentialStatus;
  /** The line for a refresh that failed after the reading on screen, if one did. */
  failure: string | null;
  siwc?: SIWCBadgeState;
  warmup?: CredentialWarmup;
  canManageWarmup: boolean;
  /** Banked resets the credential is known to hold. */
  credits: number;
  nowMS: number;
  t: TFunc;
}

const STATUS_REASON_KEYS: ReadonlyMap<string, MessageKey> = new Map<string, MessageKey>([
  ['invalid_grant', 'af.reason_invalid_grant'],
  ['token_revoked', 'af.reason_token_revoked'],
  ['token_expired', 'af.reason_token_expired'],
  ['refresh_token_expired', 'af.reason_token_expired'],
  ['refresh_token_invalidated', 'af.reason_invalid_grant'],
  ['refresh_token_reused', 'af.reason_invalid_grant'],
  ['invalid_refresh_token', 'af.reason_invalid_grant'],
  ['rate_limited', 'af.reason_rate_limited'],
  ['resource_exhausted', 'af.reason_rate_limited'],
  ['http_429', 'af.reason_rate_limited'],
  ['tos_violation', 'af.reason_tos_violation'],
  ['account_on_hold', 'af.reason_account_on_hold'],
]);

function localizeStatusCause(cause: string, t: TFunc): string {
  const key = cause.trim().toLowerCase().replace(/[\s-]+/g, '_');
  const messageKey = STATUS_REASON_KEYS.get(key);
  return messageKey ? t(messageKey) : cause;
}

/**
 * The status message CPA keeps on a credential and the account's appeal link. They explain the
 * verdict, whatever it is, so they are read as part of it; only a runtime credential, whose verdict
 * is no state at all, carries its message as a notice.
 */
function accountMessageOf({ file }: OAuthWorkspaceRecord, t: TFunc): Pick<CredentialCondition, 'details' | 'raw' | 'link'> | null {
  const message = hasAuthFileStatusWarning(file) ? file.status_message?.trim() : undefined;
  const link = deriveAuthFileTOSAppeal(file, t('af.tos_appeal_action'));
  if (!message && !link) return null;
  const summary = message ? summarizeAuthFileStatusMessage(message) : undefined;
  // CPA words a credential it switched off as `disabled (reason)`; under a verdict that already says
  // so, only the reason is news.
  const news = summary && isAuthFileDisabled(file) ? withoutDisabledWord(summary) : summary;
  const localized = news ? localizeStatusCause(news, t) : undefined;
  const hasRaw = Boolean(message && (summary !== message || (news && localized !== news)));
  return { details: localized ? [localized] : [], raw: hasRaw ? message : undefined, link };
}

function withoutDisabledWord(summary: string): string | undefined {
  const match = /^disabled\b\s*(.*)$/i.exec(summary.trim());
  if (!match) return summary;
  let rest = match[1].trim();
  if (rest.startsWith('(') && rest.endsWith(')')) {
    let depth = 0;
    let wrapsWhole = true;
    for (let i = 0; i < rest.length - 1; i++) {
      if (rest[i] === '(') depth++;
      else if (rest[i] === ')') depth--;
      if (depth === 0) {
        wrapsWhole = false;
        break;
      }
    }
    if (wrapsWhole) rest = rest.slice(1, -1).trim();
  } else {
    rest = rest.replace(/^[:\-–]\s*/, '').trim();
  }
  return rest || undefined;
}

/** Why CPA rests the whole credential, until when, and what lifts it: the verdict's reading, or a notice's. */
function cooldownReading({ record, nowMS, t }: NoticeContext): Pick<CredentialCondition, 'details' | 'facts' | 'fix'> & { endsAtMS?: number } {
  const { quota } = record;
  const cooldown = quota?.active_cooldown;
  const recoverAt = cooldown?.recover_at_ms ?? quota?.next_recover_at_ms;
  const retryAt = cooldown?.retry_at_ms;
  return {
    endsAtMS: recoverAt ?? retryAt,
    details: [describeQuotaCooldown(cooldown?.reason, t('quota.cooldown_active_desc'))],
    facts: [
      recoverAt && { key: 'recover', label: t('quota.recover_at'), value: formatTimeWithCountdown(recoverAt, nowMS, t) },
      retryAt && retryAt !== recoverAt && { key: 'retry', label: t('quota.retry_at'), value: formatTimeWithCountdown(retryAt, nowMS, t) },
      cooldown?.backoff_level && { key: 'backoff', label: t('quota.backoff_level'), value: String(cooldown.backoff_level) },
    ].filter((fact) => typeof fact === 'object'),
    fix: record.canClearCooldown ? 'clear-cooldown' : undefined,
  };
}

interface NoticeEntry {
  id: CredentialNoticeId;
  /** What it is called: its title, unless the condition has better words, and its entry in the filter. */
  name: (t: TFunc) => string;
  isPassing?: boolean;
  /**
   * Only structural notices that still matter while the credential is switched off (such as a file
   * name collision) stay visible on disabled rows; operational notices stay quiet while off.
   */
  isWhileDisabled?: boolean;
  read: (context: NoticeContext) => (Omit<CredentialCondition, 'title'> & { title?: string }) | null;
}

/**
 * Every notice a credential can carry. What waits for the operator comes first, most pressing at the
 * top, then what passes by itself; the row prints the first in words. The same list names the
 * notices for the workspace's filter, so one added here can be found by as well.
 */
const NOTICES: readonly NoticeEntry[] = [
  {
    id: 'account-message',
    name: (t) => t('af.warning_status'),
    isWhileDisabled: true,
    read: ({ record, t }) => {
      const message = record.file.runtime_only ? accountMessageOf(record, t) : null;
      // The upstream's own words name the trouble better than any label for it.
      return message && { ...message, title: message.details[0], details: [] };
    },
  },
  {
    id: 'duplicate-file',
    name: (t) => t('omc.duplicate_file_short'),
    isWhileDisabled: true,
    read: ({ record, t }) => (record.hasUniqueFileName ? null : { details: [t('omc.duplicate_file_identity', { name: record.fileName })] }),
  },
  {
    id: 'siwc-rebind',
    name: (t) => t('siwc.status_line', { state: t(SIWC_BADGE_LABEL_KEYS.rebind) }),
    read: ({ siwc, t }) => (siwc !== 'rebind' ? null : { details: [t('siwc.invalid_hint')], fix: 'siwc' }),
  },
  {
    id: 'refresh-failed',
    name: (t) => t('omc.status_refresh_failed'),
    read: ({ record, status, failure }) => (!failure || status.needsReauth || status.labelKey === 'omc.status_read_failed' ? null : {
      details: [failure],
      fix: record.canRefreshQuota ? 'refresh' : undefined,
    }),
  },
  {
    id: 'warmup-issue',
    name: (t) => t('warmup.notice'),
    read: ({ warmup, canManageWarmup, t }) => {
      if (!warmup?.hasIssue) return null;
      // Read from the runs, not the summary: a task running now must not hide another that failed.
      const runs = warmup.tasks.flatMap(({ task, latest }) => (
        task.enabled && (latest?.outcome === 'failed' || latest?.outcome === 'unknown') ? [latest] : []
      ));
      return {
        title: t(runs.some((run) => run.outcome === 'failed') ? 'warmup.badge_failed' : 'warmup.badge_unknown'),
        // Tasks that fail together usually fail for one reason, which is worth reading once.
        details: [...new Set(runs.flatMap((run) => (run.message ? [run.message] : [])))],
        fix: canManageWarmup ? 'warmup' : undefined,
      };
    },
  },
  {
    id: 'subscription-inactive',
    name: (t) => t('quota.subscription_inactive'),
    read: ({ record }) => (record.quota?.plan?.subscription_active !== false ? null : { details: [] }),
  },
  {
    // Resets still counted from an earlier read carry the failure as a remark where they are listed.
    id: 'reset-read-failed',
    name: (t) => t('quota.reset_read_failed_short'),
    read: ({ record, credits, t }) => {
      const error = credits > 0 ? null : resetReadErrorOf(record, t);
      return error ? { details: [error], fix: record.canRefreshQuota ? 'refresh' : undefined } : null;
    },
  },
  {
    // On a credential that is off, restricted or signed out, which is what its verdict says instead.
    id: 'cooldown',
    name: (t) => t('quota.status_cooldown'),
    isPassing: true,
    read: (context) => {
      if (context.record.quotaCondition !== 'cooldown' || context.status.labelKey === 'quota.status_cooldown') return null;
      const { details, facts, fix } = cooldownReading(context);
      return { details, facts, fix };
    },
  },
  {
    // A spent model group leaves the others serving until its window resets.
    id: 'pool-exhausted',
    name: (t) => t('quota.status_partial_exhausted'),
    isPassing: true,
    read: ({ record: { quota }, status, nowMS, t }) => {
      if (status.labelKey === 'quota.status_partial_exhausted') return null;
      const { exhaustedPools, hasKnownAvailable } = quotaPartialExhaustionOf(quota);
      if (!quota || exhaustedPools.length === 0) return null;
      const recoverAt = quotaRecoveryAtMS(quota);
      return {
        details: [t(hasKnownAvailable ? 'quota.partial_exhausted_desc' : 'quota.partial_exhausted_unknown_desc', { pools: exhaustedPools.join(', ') })],
        facts: recoverAt ? [{ key: 'recover', label: t('quota.recover_at'), value: formatTimeWithCountdown(recoverAt, nowMS, t) }] : undefined,
      };
    },
  },
  {
    id: 'model-cooldown',
    name: (t) => t('quota.model_cooldown_status'),
    isPassing: true,
    read: ({ record, nowMS, t }) => {
      const cooling = (record.quota?.model_cooldowns ?? []).filter((cooldown) => cooldown.is_active);
      if (cooling.length === 0) return null;
      return {
        details: [],
        facts: cooling.map((cooldown, index) => ({
          key: `${cooldown.model ?? ''}-${index}`,
          label: cooldown.model || '—',
          value: cooldown.recover_at_ms ? formatTimeWithCountdown(cooldown.recover_at_ms, nowMS, t) : '—',
        })),
        // While the whole credential cools, that condition offers the one action that clears both.
        fix: record.canClearCooldown && record.quotaCondition !== 'cooldown' ? 'clear-cooldown' : undefined,
      };
    },
  },
  {
    // Only a scheduled retry: a credential that needs signing in again, or is restricted, says so in its verdict.
    id: 'renewal-retry',
    name: (t) => t('recovery.notice_retry'),
    isPassing: true,
    read: ({ record: { file }, t }) => (renewalKind(file) !== 'retry' ? null : {
      details: [t(renewalDetail(file)), ...(file.recovery_stage === 'quota_blocked' ? [t('recovery.quota_blocked_hint')] : [])],
      facts: renewalFacts(file, t),
      fix: 'renewal',
    }),
  },
];

/** Why the credential's banked resets could not be read, if they could not. */
export function resetReadErrorOf({ quota }: OAuthWorkspaceRecord, t: TFunc): string | null {
  return formatResetReadError(quota?.reset_credits?.error?.trim() || quota?.reset_grants_error?.trim(), t);
}

/** Renewal's own figures, for a notice about it and for the verdict's tooltip. */
export function renewalFacts(file: OAuthWorkspaceRecord['file'], t: TFunc): { key: string; label: string; value: string }[] {
  return [
    file.last_refresh && { key: 'last-refresh', label: t('recovery.last_refreshed'), value: formatGatewayTimestamp(file.last_refresh) },
    file.access_token_expires_at && { key: 'access', label: t('recovery.access_expires'), value: formatGatewayTimestamp(file.access_token_expires_at) },
    file.next_refresh_after && { key: 'next', label: t('recovery.next_refresh'), value: formatGatewayTimestamp(file.next_refresh_after) },
    file.refresh_error && { key: 'error', label: t('recovery.refresh_error'), value: formatErrorCode({ code: file.refresh_error.code, status: file.refresh_error.http_status }) },
  ].filter((fact): fact is { key: string; label: string; value: string } => Boolean(fact));
}

type VerdictReading = Pick<CredentialVerdict, 'cause' | 'details' | 'facts' | 'fix'>;

/** What stands behind each state: the few words under it, the sentences that explain it, and its fix. */
function verdictReading(context: NoticeContext): VerdictReading {
  const { record, status, failure, nowMS, t } = context;
  const { file, quota } = record;
  const recovers = (atMS: number | undefined) => {
    const countdown = atMS ? formatCountdown(atMS, nowMS, t) : null;
    return countdown ? t('quota.recovery_countdown', { when: countdown }) : null;
  };
  const observedAgo = quota?.observed_at_ms ? formatObservedAgo(quota.observed_at_ms, nowMS, t) : null;
  const readings: Partial<Record<MessageKey, () => VerdictReading>> = {
    'recovery.account_restricted': () => ({ cause: null, details: [t(renewalDetail(file))] }),
    'recovery.sign_in_required': () => ({ cause: null, details: [t(renewalDetail(file)), ...(failure ? [failure] : [])], fix: 'signin' }),
    'omc.status_reauth': () => ({ cause: null, details: failure ? [failure] : [], fix: 'signin' }),
    'auto_pause.status_paused': () => ({
      cause: recovers(quota?.auto_pause?.recover_at_ms),
      details: [describeAutoPause(quota!.auto_pause!, nowMS, t)],
    }),
    'quota.status_cooldown': () => {
      const { endsAtMS, ...reading } = cooldownReading(context);
      return { cause: recovers(endsAtMS), ...reading };
    },
    'quota.status_exceeded': () => {
      const recoverAt = quota ? quotaRecoveryAtMS(quota) : undefined;
      const cause = recovers(recoverAt);
      return {
        cause,
        details: [],
        facts: cause && recoverAt ? [{ key: 'recover', label: t('quota.recover_at'), value: formatTimeWithCountdown(recoverAt, nowMS, t) }] : undefined,
      };
    },
    'quota.status_partial_exhausted': () => {
      const { exhaustedPools, hasKnownAvailable } = quotaPartialExhaustionOf(quota);
      const recoverAt = quota ? quotaRecoveryAtMS(quota) : undefined;
      const cause = recovers(recoverAt);
      return {
        cause,
        details: exhaustedPools.length > 0
          ? [t(hasKnownAvailable ? 'quota.partial_exhausted_desc' : 'quota.partial_exhausted_unknown_desc', { pools: exhaustedPools.join(', ') })]
          : [],
        facts: recoverAt ? [{ key: 'recover', label: t('quota.recover_at'), value: formatTimeWithCountdown(recoverAt, nowMS, t) }] : undefined,
      };
    },
    'omc.status_read_failed': () => ({
      cause: quota?.last_refresh ? formatObservedAgo(quota.last_refresh.attempted_at_ms, nowMS, t) : null,
      details: failure ? [failure] : [],
      fix: record.canRefreshQuota ? 'refresh' : undefined,
    }),
    'quota.status_stale': () => ({
      cause: observedAgo,
      details: [quota ? outlivedResetLine(quota, t) ?? '' : ''].filter(Boolean),
      fix: record.canRefreshQuota ? 'refresh' : undefined,
    }),
  };
  return readings[status.labelKey]?.() ?? { cause: null, details: [] };
}

function credentialVerdict(context: NoticeContext): CredentialVerdict {
  const { record, status, t } = context;
  const reading = verdictReading(context);
  const message = record.file.runtime_only ? null : accountMessageOf(record, t);
  return {
    status,
    title: t(status.labelKey),
    ...reading,
    // A state with nothing of its own to add under it takes the upstream's words for why.
    cause: reading.cause ?? message?.details[0] ?? null,
    details: [...new Set([...reading.details, ...(message?.details ?? [])])],
    raw: message?.raw,
    link: message?.link,
  };
}

function noticeContext(record: OAuthWorkspaceRecord, actions: NoticeSources, nowMS: number, t: TFunc): NoticeContext {
  const { file, quota } = record;
  return {
    record,
    status: credentialStatusOf(record, isAuthFileDisabled(file), isAuthFileProblem(file)),
    // A failed refresh leaves the last good reading standing, possibly under a status that still says
    // Normal; the credential has to say so, or whoever opens the page later trusts numbers nobody has.
    // Older records hold only the reading's own error, with no attempt recorded beside it.
    failure: quota
      ? refreshFailureLine(quota, nowMS, t) ?? (!quota.last_refresh ? formatQuotaError(quota.error, t) : null)
      : null,
    siwc: actions.siwcBadge(record),
    warmup: actions.warmup?.(record),
    canManageWarmup: Boolean(actions.onManageWarmup),
    credits: (quota?.reset_credits?.available_count ?? 0) > 0
      ? (quota?.reset_credits?.available_count ?? 0)
      : claudeResetGrantTotalLeft(quota?.reset_grants, nowMS),
    nowMS,
    t,
  };
}

function collectNotices(context: NoticeContext): { notices: CredentialNotice[]; drawerNotices: CredentialNotice[] } {
  const isOff = isAuthFileDisabled(context.record.file);
  const notices: CredentialNotice[] = [];
  const drawerNotices: CredentialNotice[] = [];
  for (const { id, name, isPassing = false, isWhileDisabled = false, read } of NOTICES) {
    const condition = read(context);
    if (!condition) continue;
    const notice: CredentialNotice = { ...condition, id, isPassing, title: condition.title ?? name(context.t) };
    drawerNotices.push(notice);
    if (!isOff || isWhileDisabled) notices.push(notice);
  }
  return { notices, drawerNotices };
}

/** What the notices read beyond the record itself. */
type NoticeSources = Pick<CredentialActions, 'siwcBadge' | 'warmup' | 'onManageWarmup'>;

/** A figure named like a bar's bucket ("Total credits") only restates the bar's own words. */
function metricsBesideReadings(metrics: QuotaMetric[], lines: readonly QuotaLine[]): QuotaMetric[] {
  const drawn = new Set(lines.flatMap((line) => line.cells.map(({ window }) => quotaWindowParts(window).name.trim().toLowerCase())));
  return metrics.filter((metric) => !drawn.has(metric.label.trim().toLowerCase()));
}

/** The notices a credential carries, by id, for finding credentials by one. */
export function credentialNoticeIds(record: OAuthWorkspaceRecord, sources: NoticeSources, nowMS: number, t: TFunc): CredentialNoticeId[] {
  return collectNotices(noticeContext(record, sources, nowMS, t)).notices.map((notice) => notice.id);
}

/** Every notice there is under its name, in the order the rows rank them. */
export function noticeNames(t: TFunc): { id: CredentialNoticeId; name: string }[] {
  return NOTICES.map(({ id, name }) => ({ id, name: name(t) }));
}

export function parseNoticeId(raw: string | null | undefined): CredentialNoticeId | undefined {
  return NOTICES.find((entry) => entry.id === raw)?.id;
}

export function credentialFacts(record: OAuthWorkspaceRecord, actions: CredentialActions, nowMS: number, t: TFunc): CredentialFacts {
  const { file } = record;
  const identity = deriveAuthFileIdentity(file);
  const account = identity.isAccountPrimary ? identity.primary : '';
  const displayName = file.display_name?.trim() ?? '';
  const isDisabled = isAuthFileDisabled(file);
  const context = noticeContext(record, actions, nowMS, t);
  const { status, failure, siwc, warmup, credits } = context;
  const verdict = credentialVerdict(context);
  const isRestricted = isAccountRestricted(file);
  const accountLabel = account ? formatCredentialAccount(account, file, record.displayProvider) : '';
  const quotaLines = quotaLinesOf(record);
  const { notices, drawerNotices } = collectNotices(context);
  return {
    displayName,
    account,
    accountLabel,
    // A short account masks to nothing at all, so its file, masked the same way, tells it apart.
    headline: displayName || (!account ? identity.primary : accountLabel !== ACCOUNT_MASK ? accountLabel : maskAccountIn(file.name, account)),
    isDisabled,
    verdict,
    notices,
    drawerNotices,
    missingQuotaReason: failure ?? verdict.details[0] ?? null,
    quotaLines,
    quotaMetrics: metricsBesideReadings(record.quota?.plan?.metrics ?? [], quotaLines),
    siwc,
    warmup,
    credits,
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
