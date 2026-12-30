import React from 'react';
import { cn } from '@/shared/lib/utils';
import { Button } from '@/shared/components/ui/button';
import { useT } from '../../shared/i18n';
import { RightOutlined, ThunderboltOutlined } from '../../shared/components/icons';
import { MetaLine } from '../../shared/components/common/MetaLine';
import type { ClaudeResetGrant, CodexResetCreditsInfo } from '../../shared/types/quota';
import {
  formatCodexResetCreditExpiry,
  formatResetReadError,
  formatTimeWithCountdown,
  isCodexResetCreditEligible,
  orderClaudeResetGrants,
  orderCodexResetCredits,
  resolveSelectedCodexResetCredit,
} from './quotaFormat';
import { RedeemResetCreditDialog } from './RedeemResetCreditDialog';
import styles from './QuotaWindowCards.module.css';

export interface QuotaResetCardsProps {
  credits?: CodexResetCreditsInfo;
  grants?: ClaudeResetGrant[];
  grantsError?: string;
  /** The credential the credits belong to, as the redemption dialog names it. */
  credentialLabel: string;
  nowMS: number;
  isDemo: boolean;
  isRedeeming?: boolean;
  /** Present when a credit can be spent from here; receives the chosen credit ID when listed. */
  onRedeem?: (creditId?: string) => unknown | Promise<unknown>;
}

/**
 * A Codex card opens the same confirmation as Reset quota, starting on that card instead of
 * the earliest expiry. Claude grants are readings only. A read error accompanies a retained
 * balance; with nothing to show, it belongs to the credential's notices instead.
 */
export function QuotaResetCards({ credits, grants = [], grantsError, credentialLabel, nowMS, isDemo, isRedeeming = false, onRedeem }: QuotaResetCardsProps) {
  const t = useT();
  const creditsHeadingId = React.useId();
  const [redemption, setRedemption] = React.useState<{ creditId?: string } | null>(null);
  const liveGrants = orderClaudeResetGrants(grants, nowMS);
  const hasCredits = credits && credits.available_count > 0;
  if (!hasCredits && liveGrants.length === 0) return null;
  const readError = (error: string | undefined) => {
    const text = formatResetReadError(error, t);
    return text && <span className={styles.detail} data-quota-reset-error="">{text}</span>;
  };

  const creditRows = hasCredits ? orderCodexResetCredits(credits.credits) : [];
  const { defaultCredit, eligibleCount } = resolveSelectedCodexResetCredit(creditRows, null, nowMS);
  const hasApplicableNote = Boolean(
    hasCredits && credits.applicable_available_count > 0 && credits.applicable_available_count !== credits.available_count,
  );
  const hasListedButNoneEligible = creditRows.length > 0 && eligibleCount === 0;
  const isRedeemDisabled = isDemo || isRedeeming || hasListedButNoneEligible;
  const redeemTip = isDemo
    ? t('demo.blocked')
    : hasListedButNoneEligible
      ? t('quota.reset_credit_none_eligible')
      : undefined;

  const until = (atMS: number) => formatTimeWithCountdown(atMS, nowMS, t);
  return (
    <>
      {hasCredits && (
        <section className={styles.group} data-quota-reset="credits" aria-labelledby={creditsHeadingId}>
          <div className={styles['reset-bar']}>
            <div className={styles['reset-bar-info']}>
              <span id={creditsHeadingId} className={styles['group-name']}>{t('quota.reset_credits_title')}</span>
              <MetaLine className={styles['reset-bar-meta']}>
                <span>
                  {t('quota.reset_available')} <b>{credits.available_count}</b>
                </span>
                {hasApplicableNote && (
                  <span>{t('omc.quota_credit_applicable', { n: credits.applicable_available_count })}</span>
                )}
              </MetaLine>
            </div>
            {onRedeem && (
              <Button
                size="sm"
                icon={<ThunderboltOutlined />}
                loading={isRedeeming}
                disabled={isRedeemDisabled}
                data-tip={redeemTip}
                aria-haspopup="dialog"
                onClick={() => setRedemption({})}
              >
                {t('quota.btn_reset_quota')}
              </Button>
            )}
          </div>
          {readError(credits.error)}
          {creditRows.length > 0 && (
            <div className={styles.credits} data-quota-reset-list="credits">
              {creditRows.map((credit, index) => {
                const expiry = formatCodexResetCreditExpiry(credit, nowMS, t);
                const isCardInteractive = Boolean(onRedeem && !isDemo && isCodexResetCreditEligible(credit, nowMS));
                const isSoonest = eligibleCount > 1 && credit === defaultCredit && expiry.hasExpiry;
                const facts = (
                  <>
                    <span className={styles['credit-head']}>
                      <span className={cn(styles['credit-label'], 'glyph-label')}>{t('quota.reset_credit_item', { n: index + 1 })}</span>
                      {isSoonest && <span className="glyph-label">{t('quota.reset_credit_soonest')}</span>}
                      {isCardInteractive && <RightOutlined className={styles.chevron} aria-hidden />}
                    </span>
                    <span className={styles['credit-expiry']}>
                      <span className={styles['credit-primary']} data-expired={expiry.isExpired || undefined}>
                        {expiry.primary}
                      </span>
                      {expiry.dateText && <span>{expiry.dateText}</span>}
                    </span>
                  </>
                );
                const creditKey = credit.id || String(index);
                const reactKey = `${credit.id || 'credit'}-${index}`;
                return isCardInteractive ? (
                  <button
                    key={reactKey}
                    type="button"
                    className={styles.credit}
                    data-quota-reset-credit={creditKey}
                    aria-haspopup="dialog"
                    disabled={isRedeeming}
                    onClick={() => setRedemption({ creditId: credit.id })}
                  >
                    {facts}
                  </button>
                ) : (
                  <div key={reactKey} className={styles.credit} data-quota-reset-credit={creditKey}>{facts}</div>
                );
              })}
            </div>
          )}
          {onRedeem && (
            <RedeemResetCreditDialog
              open={redemption !== null}
              initialCreditId={redemption?.creditId}
              credits={credits}
              targetName={credentialLabel}
              nowMS={nowMS}
              onConfirm={onRedeem}
              onClose={() => setRedemption(null)}
            />
          )}
        </section>
      )}
      {liveGrants.length > 0 && (
        <section className={styles.group} data-quota-reset="grants" aria-label={t('quota.resets_title')}>
          <div className={styles['group-name']}>{t('quota.resets_title')}</div>
          {readError(grantsError)}
          <div className={styles.grid}>
            {/* A grant is named by the provider's own label and nothing else: what it restores is the
                provider's entitlement to state, and a guess could promise a reset it does not give. */}
            {liveGrants.map((grant) => (
              <div className={styles.limit} key={grant.id} data-quota-reset="grant" data-quota-reset-grant={grant.id}>
                <span className={styles.head}>
                  <span className={styles['grant-name']} data-tip={grant.label} data-tip-overflow="">{grant.label || t('quota.reset_grant_untitled')}</span>
                  <span className={styles.value}>
                    <span className={styles['value-prefix']}>{t('quota.reset_available')}</span>
                    <b>{grant.resets_left}</b>
                    <span className={styles['value-prefix']}>/ {grant.resets_total}</span>
                  </span>
                </span>
                {grant.ends_at_ms && <span className={styles.detail}>{t('quota.reset_grant_until', { when: until(grant.ends_at_ms) })}</span>}
              </div>
            ))}
          </div>
        </section>
      )}
    </>
  );
}
