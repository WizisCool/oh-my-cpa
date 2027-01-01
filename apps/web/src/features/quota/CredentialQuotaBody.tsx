import { useTimeZone } from '../../shared/utils/TimeZoneProvider';
import { formatQuotaError } from '../../shared/utils/quotaRefresh';
import { cn } from '@/shared/lib/utils';
import { MetaLine } from '../../shared/components/common/MetaLine';
import React from 'react';
import { BookOpenOutlined, CodeOutlined, InsightsOutlined, SyncOutlined } from '../../shared/components/icons';
import { useT } from '../../shared/i18n';
import type { QuotaItem } from '../../shared/types/quota';
import {
  claudeResetGrantTotalLeft,
  formatObservedAgo,
  formatQuotaMetric,
  formatQuotaMoney,
  formatSnapshotRenewalBound,
  formatTimeWithCountdown,
  quotaEmptyStateKey,
  quotaPayloadSummary,
  quotaPlanLabel,
} from './quotaFormat';
import { QuotaWindowCards } from './QuotaWindowCards';
import { QuotaResetCards } from './QuotaResetCards';
import QuotaCapacityDialog from './QuotaCapacityDialog';
import { useOpenQuotaLedger, useQuotaCapacityBlocked, type QuotaCapacityOwner } from './QuotaCapacityButton';
import { quotaSubscriptionPeriodKey } from './quotaCapacity';
import { ToolButton } from '../../shared/components/common/ToolButton';
import { AppModal } from '../../shared/components/common/AppModal';
import { isEstimableQuotaWindow, orderQuotaWindows } from './quotaWindowSelection';
import styles from './QuotaPresentation.module.css';
import { SectionHeading } from '../../shared/components/common/SectionHeading';
import { Tag } from '../../shared/components/common/Tag';

interface CredentialQuotaBodyProps {
  item: QuotaItem;
  /** How the credential is named where its details open, already masked as the page masks it. */
  credentialLabel: string;
  /** The credential's brand mark, for the details a window opens. */
  credentialMark?: React.ReactNode;
  nowMS: number;
  isDemo: boolean;
  isRefreshing?: boolean;
  onRefresh?: (authIndex: string) => void;
  onRedeemCredit?: (authIndex: string, creditId?: string) => unknown | Promise<unknown>;
}

/**
 * The native quota reading: every window the provider published, in group order, with plan,
 * credits, per-window reset actions and the raw diagnostics. The drawer's overview renders it under
 * the credential's own conditions (`credentialFacts`), which say what state the credential is in,
 * what explains it and what puts it right; this section holds the numbers and nothing about them.
 */
export const CredentialQuotaBody: React.FC<CredentialQuotaBodyProps> = ({
  item,
  credentialLabel,
  credentialMark,
  nowMS,
  isDemo,
  isRefreshing,
  onRefresh,
  onRedeemCredit,
}) => {
  useTimeZone();
  const t = useT();
  const [isDiagnosticsOpen, setIsDiagnosticsOpen] = React.useState(false);
  const [isSubscriptionOpen, setIsSubscriptionOpen] = React.useState(false);
  const [hasOpenedSubscription, setHasOpenedSubscription] = React.useState(false);
  const [prevAuthIndex, setPrevAuthIndex] = React.useState(item.auth_index);
  if (prevAuthIndex !== item.auth_index) {
    setPrevAuthIndex(item.auth_index);
    setIsSubscriptionOpen(false);
    setHasOpenedSubscription(false);
  }
  const onOpenLedger = useOpenQuotaLedger();
  const isCapacityBlocked = useQuotaCapacityBlocked();
  React.useEffect(() => {
    if (isCapacityBlocked && isSubscriptionOpen) setIsSubscriptionOpen(false);
  }, [isCapacityBlocked, isSubscriptionOpen]);
  const windows = orderQuotaWindows(item.windows ?? []);
  const standardCapacityWindows = windows.filter((window) => window.scope === 'standard' && isEstimableQuotaWindow(window));
  const subscriptionPeriodKey = quotaSubscriptionPeriodKey(item, nowMS);
  const hasSubscriptionCycle = subscriptionPeriodKey !== null;
  const owner: QuotaCapacityOwner = {
    authIndex: item.auth_index,
    credentialName: credentialLabel,
    mark: credentialMark,
    subscriptionPeriodKey,
  };
  const planLabel = quotaPlanLabel(item.plan, t);
  const availableCredits = item.reset_credits?.available_count ?? 0;
  const availableClaudeResets = claudeResetGrantTotalLeft(item.reset_grants, nowMS);
  const normalizedProvider = item.provider?.trim().toLowerCase();
  const isObserved = !item.disabled
    && item.status !== 'idle'
    && item.status !== 'loading'
    && (windows.length > 0 || Boolean(item.plan) || Boolean(item.reset_credits) || item.reset_grants_observed === true || (item.reset_grants?.length ?? 0) > 0 || item.status === 'unpublished');
  const hasCodexResetEvidence = item.reset_credits != null;
  const hasClaudeResetEvidence = item.reset_grants_observed === true || Array.isArray(item.reset_grants);
  const showCodexZeroReset = isObserved && normalizedProvider === 'codex' && hasCodexResetEvidence && availableCredits === 0 && !item.reset_credits?.error;
  const showClaudeZeroReset = isObserved && normalizedProvider === 'claude' && hasClaudeResetEvidence && availableClaudeResets === 0 && !item.reset_grants_error;
  const creditBalanceText = item.plan?.credits?.unlimited
    ? t('quota.credits_unlimited')
    : item.plan?.credits?.balance;
  const extraUsage = item.plan?.extra_usage;
  const balances = item.plan?.balances ?? [];
  const usageBreakdown = item.plan?.usage_breakdown ?? [];
  const metrics = item.plan?.metrics ?? [];
  const isSnapshotBound = item.plan?.expires_source === 'credential_snapshot';
  // Upstream's applicable count is not the UI gate: it refines which credits apply right
  // now, and the consume response states the outcome. The bank of credits decides whether
  // the redemption request is offered at all.
  const canRedeem = Boolean(
    onRedeemCredit
      && item.capabilities?.reset_credit_supported
      && availableCredits > 0
      && !item.disabled,
  );
  const rawSignals = {
    ...(item.quota?.signals ?? {}),
    ...(item.raw_signals ?? {}),
  };
  // A plugin publishes no upstream signals; what it sent is the diagnostic it has.
  const payloadSummary = quotaPayloadSummary(item);
  const hasDiagnostics = Object.keys(rawSignals).length > 0
    || payloadSummary.length > 0
    || Object.keys(item.model_quotas ?? {}).length > 0
    || Boolean(item.error)
    || Boolean(item.last_refresh);
  const hasMeta = Boolean(item.plan?.expires_at_ms || creditBalanceText || extraUsage || metrics.length > 0
    || showCodexZeroReset || showClaudeZeroReset);

  return (
    <div
      className={styles['quota-body']}
      data-quota-body={item.auth_index}
      data-quota-density="expanded"
      data-quota-window-count={windows.length}
      data-quota-unsupported={!item.capabilities?.refresh_supported ? 'true' : undefined}
    >
      <div className={styles['quota-status-row']}>
        <div className={styles['quota-heading']}>
          <span className={styles['quota-title']}>{t('omc.tab_quota')}</span>
          {planLabel && (
            <Tag size="small">
              <span className="sr-only">{t('quota.col_plan')}</span>
              <span className="glyph-label truncate" data-tip={planLabel} data-tip-overflow="">{planLabel}</span>
            </Tag>
          )}
          {!item.capabilities?.refresh_supported && <Tag size="small">{t('omc.quota_unsupported')}</Tag>}
        </div>
        <div className={styles['quota-tools']}>
          <span className={styles['card-meta-time']}>{formatObservedAgo(item.observed_at_ms, nowMS, t)}</span>
          {onOpenLedger && windows.some(isEstimableQuotaWindow) && (
            <ToolButton size="sm" variant="ghost" icon={<BookOpenOutlined />} label={t('quota.ledger_title')}
              aria-haspopup="dialog" onClick={() => onOpenLedger(item.auth_index)} />
          )}
          {hasSubscriptionCycle && (
            <ToolButton
              size="sm"
              variant="ghost"
              icon={<InsightsOutlined />}
              label={t('quota.subscription_cycle_open')}
              aria-haspopup="dialog"
              onClick={() => {
                if (isCapacityBlocked) return;
                setHasOpenedSubscription(true);
                setIsSubscriptionOpen(true);
              }}
            />
          )}
          {hasDiagnostics && (
            <ToolButton size="sm" variant="ghost" icon={<CodeOutlined />} label={t('omc.quota_diagnostics')} onClick={() => setIsDiagnosticsOpen(true)} />
          )}
          {onRefresh && (
            <ToolButton
              size="sm"
              variant="ghost"
              icon={<SyncOutlined spin={isRefreshing} />}
              label={t('quota.btn_refresh_quota')}
              disabled={item.disabled || isRefreshing || !item.capabilities?.refresh_supported}
              onClick={() => onRefresh(item.auth_index)}
            />
          )}
        </div>
      </div>

      {hasMeta && (
        <dl className={styles['meta-row']}>
          {item.plan?.expires_at_ms && (
            <div data-renewal-source={item.plan.expires_source ?? 'unknown'}>
              <dt>{t('quota.col_renewal')}</dt>
              <dd>
                <span>
                  {isSnapshotBound
                    ? formatSnapshotRenewalBound(item.plan.expires_at_ms)
                    : formatTimeWithCountdown(item.plan.expires_at_ms, nowMS, t)}
                </span>
                {isSnapshotBound && (
                  <span className={styles['meta-tag']} data-tip={t('quota.renewal_snapshot_hint')}>
                    {t('quota.renewal_snapshot')}
                  </span>
                )}
                {item.plan.auto_renews === false && (
                  <span className={styles['meta-tag']} data-renewal-not-renewing="true" data-tip={t('quota.renewal_not_renewing_hint')}>
                    {t('quota.renewal_not_renewing')}
                  </span>
                )}
              </dd>
            </div>
          )}
          {creditBalanceText && (
            <div data-credit-balance="true">
              <dt>{t('quota.col_credit_balance')}</dt>
              <dd>{creditBalanceText}</dd>
            </div>
          )}
          {extraUsage && (
            <div data-extra-usage={extraUsage.is_enabled ? 'on' : 'off'}>
              <dt>{t('quota.col_extra_usage')}</dt>
              <dd>
                {extraUsage.is_enabled
                  ? t('quota.extra_usage_spent', {
                    used: formatQuotaMoney(extraUsage.used_credits_cents / 100, extraUsage.currency),
                    limit: formatQuotaMoney(extraUsage.monthly_limit_cents / 100, extraUsage.currency),
                  })
                  : t('quota.extra_usage_off')}
                {extraUsage.spend_limit_reached && (
                  <span className={styles['meta-tag']}>{t('quota.extra_usage_limit_reached')}</span>
                )}
                {extraUsage.user_disabled && (
                  <span className={styles['meta-tag']}>{t('quota.extra_usage_user_disabled')}</span>
                )}
                {extraUsage.disabled_reason && (
                  <span className={styles['meta-tag']} data-tip={t('quota.extra_usage_reason')}>{extraUsage.disabled_reason}</span>
                )}
              </dd>
            </div>
          )}
          {metrics.map((metric, index) => (
            <div key={`${metric.key}-${index}`} data-quota-metric={metric.key}>
              <dt>{metric.label}</dt>
              <dd>{formatQuotaMetric(metric)}</dd>
            </div>
          ))}
          {showCodexZeroReset && (
            <div data-reset-zero="codex">
              <dt>{t('quota.reset_credits_title')}</dt>
              <dd>0</dd>
            </div>
          )}
          {showClaudeZeroReset && (
            <div data-reset-zero="claude">
              <dt>{t('quota.resets_title')}</dt>
              <dd>0</dd>
            </div>
          )}
        </dl>
      )}

      {windows.length > 0 ? (
        <QuotaWindowCards
          windows={windows}
          nowMS={nowMS}
          provider={item.provider}
          observedAtMS={item.observed_at_ms}
          owner={owner}
        />
      ) : (
        <div className={styles['no-window']}>{t(quotaEmptyStateKey(item))}</div>
      )}

      {hasOpenedSubscription && (
        <QuotaCapacityDialog
          open={isSubscriptionOpen && !isCapacityBlocked}
          onClose={() => setIsSubscriptionOpen(false)}
          owner={owner}
          onOpenLedger={onOpenLedger}
          window={standardCapacityWindows[0]}
          windows={standardCapacityWindows}
          initialTab="subscription_cycle"
        />
      )}

      <QuotaResetCards
        key={item.auth_index}
        credits={item.reset_credits}
        grants={item.reset_grants}
        grantsError={item.reset_grants_error}
        credentialLabel={credentialLabel}
        nowMS={nowMS}
        isDemo={isDemo}
        isRedeeming={isRefreshing}
        onRedeem={canRedeem ? (creditId) => onRedeemCredit?.(item.auth_index, creditId) : undefined}
      />

      {balances.length > 0 && (
        <div className={styles.section} data-quota-balances="true">
          <SectionHeading level="label" as="div" title={t('quota.balances_title')} />
          <div className={styles['reset-list']}>
            {balances.map((balance) => (
              <div className={styles['reset-row']} key={balance.id}>
                <span className={styles['meta-label']} data-tip={balance.id}>
                  {balance.id === 'iguana_necktie' ? t('quota.balance_cloud_session_credits') : balance.id}
                </span>
                <span className={styles['balance-reading']}>
                  <span className={styles['meta-value']}>{t('quota.balance_remaining', { amount: formatQuotaMoney(balance.remaining_usd) })}</span>
                  <MetaLine className={styles['balance-detail']}>
                    {t('quota.balance_spent', { used: formatQuotaMoney(balance.used_usd), limit: formatQuotaMoney(balance.limit_usd) })}
                    {balance.reset_at_ms ? formatTimeWithCountdown(balance.reset_at_ms, nowMS, t) : ''}
                  </MetaLine>
                </span>
              </div>
            ))}
          </div>
        </div>
      )}

      {usageBreakdown.length > 0 && (
        <div className={styles.section} data-quota-usage-breakdown="true">
          <SectionHeading level="label" as="div" title={t('quota.usage_breakdown_title')} />
          <div className={styles['reset-list']}>
            {usageBreakdown.map((share, index) => (
              <div className={styles['reset-row']} key={`${share.name}-${index}`}>
                <span className={styles['meta-label']}>{share.name}</span>
                <span className={styles['meta-value']}>
                  {share.share_percent == null ? t('quota.usage_share_unavailable') : `${Math.round(share.share_percent * 10) / 10}%`}
                </span>
              </div>
            ))}
          </div>
        </div>
      )}

      {hasDiagnostics && (
        <AppModal open={isDiagnosticsOpen} onCancel={() => setIsDiagnosticsOpen(false)} footer={null} size="medium" title={t('omc.quota_diagnostics')}>
          <div className={styles['quota-diagnostics']}>
          {item.error && <div className={styles['diagnostic-line']}>{formatQuotaError(item.error, t)}</div>}
          {item.last_refresh && (
            <div className={styles['diagnostic-line']}>
              <span className={styles['meta-label']}>{t('quota.last_refresh_at')}</span>
              <MetaLine>
                {formatObservedAgo(item.last_refresh.attempted_at_ms, nowMS, t)}
                <b className={item.last_refresh.outcome === 'failed' ? 'text-danger' : undefined}>
                  {t(item.last_refresh.outcome === 'failed' ? 'quota.last_refresh_outcome_failed' : 'quota.last_refresh_outcome_succeeded')}
                </b>
              </MetaLine>
            </div>
          )}
          {Object.entries(rawSignals).map(([key, value]) => (
            <div className={styles['diagnostic-line']} key={`signal-${key}`}>
              <span className={styles['meta-label']}>{key}</span>
              <span className="terminal-mono">{value}</span>
            </div>
          ))}
          {payloadSummary.map(([label, value], index) => (
            <div className={styles['diagnostic-line']} key={`payload-${index}`} data-quota-payload-line="true">
              <span className={styles['meta-label']}>{label}</span>
              <span className={cn('terminal-mono', styles['diagnostic-values'])}>{value}</span>
            </div>
          ))}
          {Object.entries(item.model_quotas ?? {}).map(([model, observation]) => (
            <div className={styles['diagnostic-line']} key={`model-${model}`}>
              <span className={cn(styles['meta-label'], 'terminal-mono')}>{model}</span>
              <span className={cn('terminal-mono', styles['diagnostic-values'])}>
                {Object.entries(observation.signals ?? {}).length === 0
                  ? '—'
                  : Object.entries(observation.signals ?? {}).map(([key, value]) => <span key={key}>{key}: {value}</span>)}
              </span>
            </div>
          ))}
          </div>
        </AppModal>
      )}

    </div>
  );
};
