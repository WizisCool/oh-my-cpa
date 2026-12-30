import { cn } from '@/shared/lib/utils';
import { RightOutlined } from '../../shared/components/icons';
import { Meter } from '../../shared/components/common/Meter';
import { useT } from '../../shared/i18n';
import type { QuotaWindow } from '../../shared/types/quota';
import { useTokenDisplayStyle } from '../../shared/types/tokenDisplayContext';
import { compactQuotaCapacity } from './quotaCapacity';
import { QuotaCapacityButton, type QuotaCapacityOwner } from './QuotaCapacityButton';
import { isUnusedFullCodexFiveHourWindow, quotaRemainingPercent, quotaRemainingText, quotaResetCountdown, quotaResetText, quotaWindowDescription } from './quotaFormat';
import { quotaRemainingStroke } from './quotaThresholds';
import { quotaWindowGroupName } from './quotaWindowSelection';
import { quotaDetailWindowFullName, quotaDetailWindowName } from '../oauth/credentialSections';
import styles from './QuotaWindowCards.module.css';

export interface QuotaWindowCardsProps {
  windows: QuotaWindow[];
  nowMS: number;
  /** The credential whose recorded consumption and forecasts the details show. */
  owner?: QuotaCapacityOwner;
  provider?: string;
  observedAtMS?: number;
}

/**
 * A credential's limits, two to a line. Limits of one model group share a heading, so the group is
 * read once and every limit names only its period. Native remaining shares and reset times
 * lead; recorded consumption and model-conditioned forecasts live in the details.
 */
export function QuotaWindowCards({ windows, nowMS, owner, provider, observedAtMS }: QuotaWindowCardsProps) {
  const t = useT();
  const groups: Array<{ name: string | null; windows: QuotaWindow[] }> = [];
  for (const window of windows) {
    const name = quotaWindowGroupName(window);
    const last = groups.at(-1);
    if (last && last.name === name) last.windows.push(window);
    else groups.push({ name, windows: [window] });
  }
  return (
    <div className={styles.groups}>
      {groups.map((group, index) => (
        <section key={`${group.name ?? 'plan'}-${index}`} className={styles.group} aria-label={group.name ?? undefined}>
          {group.name && <div className={styles['group-name']}>{group.name}</div>}
          <div className={styles.grid}>
            {group.windows.map((window) => (
              <QuotaWindowCard key={window.id} window={window} siblings={group.windows} name={quotaDetailWindowName(window, t, group.windows)} nowMS={nowMS} owner={owner} provider={provider} observedAtMS={observedAtMS} />
            ))}
          </div>
        </section>
      ))}
    </div>
  );
}

function QuotaWindowCard({ window, siblings, name, nowMS, owner, provider, observedAtMS }: {
  window: QuotaWindow;
  siblings: readonly QuotaWindow[];
  name: string;
  nowMS: number;
  owner?: QuotaWindowCardsProps['owner'];
  provider?: string;
  observedAtMS?: number;
}) {
  const t = useT();
  const { style: tokenStyle } = useTokenDisplayStyle();
  const remaining = quotaRemainingPercent(window);
  const stroke = quotaRemainingStroke(remaining);
  const isUnusedWindow = isUnusedFullCodexFiveHourWindow(provider, window, observedAtMS, nowMS);
  const reset = isUnusedWindow ? t('quota.duration_hours', { n: 5 }) : quotaResetCountdown(window, nowMS, t);
  const resetTitle = window.reset_accuracy && window.reset_accuracy !== 'exact' ? t('quota.reset_estimated_hint') : quotaResetText(window, nowMS, t);
  const forecastLabel = owner ? compactQuotaCapacity(window, tokenStyle, t) : null;
  const description = quotaWindowDescription(window, t);
  // Consumption details stay available on the card while usage is accumulating.
  const hasDetails = Boolean(owner && (forecastLabel || window.usage || window.capacity_unavailable));
  const content = (
    <>
      <span className={styles.head}>
        <span className={styles.period}>
          <span className={cn(styles.name, 'glyph-label is-clipped')} data-tip={quotaDetailWindowFullName(window, t, siblings)} data-tip-overflow="">{name}</span>
          {hasDetails && <RightOutlined className={styles.chevron} aria-hidden />}
        </span>
        <span className={styles.value}>
          {!window.unlimited && <span className={styles['value-prefix']}>{t('omc.quota_remaining_prefix')}</span>}
          <b style={!window.unlimited && remaining != null && remaining < 70 ? { color: stroke } : undefined}>
            {window.unlimited ? t('quota.credits_unlimited') : quotaRemainingText(window)}
          </b>
        </span>
      </span>
      {!window.unlimited && <Meter value={remaining ?? 0} color={stroke} />}
      {description && <span className={styles.description} data-tip={description} data-tip-overflow="">{description}</span>}
      {(forecastLabel || reset) && (
        <span className={styles.foot}>
          {forecastLabel && <span>{forecastLabel}</span>}
          {reset && <span className={styles.reset} data-tip={resetTitle}>{isUnusedWindow || reset === t('quota.recovered') ? reset : t('quota.capacity_resets', { when: reset })}</span>}
        </span>
      )}
    </>
  );
  if (hasDetails && owner) {
    return (
      <QuotaCapacityButton className={styles.limit} owner={owner} window={window} windows={siblings}>
        {content}
      </QuotaCapacityButton>
    );
  }
  return <div className={styles.limit}>{content}</div>;
}
