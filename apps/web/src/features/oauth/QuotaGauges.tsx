import { cn } from '@/shared/lib/utils';
import { Meter } from '../../shared/components/common/Meter';
import { useT } from '../../shared/i18n';
import type { QuotaMetric } from '../../shared/types/quota';
import { useTokenDisplayStyle } from '../../shared/types/tokenDisplayContext';
import { compactQuotaCapacity } from '../quota/quotaCapacity';
import { QuotaCapacityButton, type QuotaCapacityOwner } from '../quota/QuotaCapacityButton';
import { formatQuotaMetric, isUnusedFullCodexFiveHourWindow, quotaRemainingPercent, quotaRemainingText, quotaResetCountdown, quotaWindowDescription } from '../quota/quotaFormat';
import { QUOTA_LOW_PERCENT, quotaRemainingStroke } from '../quota/quotaThresholds';
import { packQuotaLines, quotaDetailWindowFullName, quotaReadingName, type QuotaLine, type QuotaLineCell } from './credentialSections';
import styles from './QuotaGauges.module.css';

/**
 * A credential's limits in two tracks: the first line's short limit - nearly every provider's five
 * hours - in the first and its long one - the week - in the second, so those two stand in the same
 * place on every credential. Further limits follow two to a line, and a limit left alone draws
 * across both tracks as one long bar.
 */
export function QuotaLines({ lines, provider, providerName, observedAtMS, isMuted, isRefreshing = false, nowMS, owner }: {
  lines: QuotaLine[];
  provider: string;
  /** The heading the credential is listed under, which a reading need not repeat. */
  providerName?: string;
  observedAtMS?: number;
  isMuted: boolean;
  /** A live read of this credential is out; its bars breathe until the reading lands. */
  isRefreshing?: boolean;
  nowMS: number;
  owner?: QuotaCapacityOwner;
}) {
  const t = useT();
  const allWindows = lines.flatMap((line) => line.cells.map((cell) => cell.window));
  return (
    <div className={styles.lines} data-refreshing={isRefreshing ? 'true' : undefined} aria-busy={isRefreshing || undefined}>
      {packQuotaLines(lines).map(({ line, cell }) => (
        <QuotaReading
          key={cell.key}
          cell={cell}
          siblings={allWindows}
          // Every reading names itself, so "5 hours Gemini" and "Weekly Gemini 4 Argon" cannot be
          // mistaken for each other without a header to read them by.
          name={quotaReadingName(line, cell, t, { key: provider, heading: providerName })}
          provider={provider}
          observedAtMS={observedAtMS}
          isMuted={isMuted}
          nowMS={nowMS}
          owner={owner}
        />
      ))}
    </div>
  );
}

/**
 * One reading: its name and the native share left, the bar, consumption details and reset time.
 * Unstarted Codex five-hour readings show the window duration; active cycles (even when usage
 * rounds to 0%) keep the countdown. The details open the window's consumption history.
 */
function QuotaReading({ cell, siblings, name, provider, observedAtMS, isMuted, nowMS, owner }: {
  cell: QuotaLineCell;
  siblings: readonly QuotaLineCell['window'][];
  name: string;
  provider: string;
  observedAtMS?: number;
  isMuted: boolean;
  nowMS: number;
  owner?: QuotaCapacityOwner;
}) {
  const t = useT();
  const { style: tokenStyle } = useTokenDisplayStyle();
  const { window } = cell;
  const remaining = quotaRemainingPercent(window);
  const reset = isUnusedFullCodexFiveHourWindow(provider, window, observedAtMS, nowMS)
    ? t('quota.duration_hours', { n: 5 })
    : quotaResetCountdown(window, nowMS, t);
  const forecastLabel = owner ? compactQuotaCapacity(window, tokenStyle, t) : null;
  const hasForecast = Boolean(forecastLabel);
  const hasDialogEvidence = Boolean(owner && (hasForecast || window.usage || window.capacity_unavailable));
  const description = quotaWindowDescription(window, t);
  const detailsLabel = forecastLabel ?? description;
  const accessibleName = quotaDetailWindowFullName(window, t, siblings);
  return (
    <div
      className={cn(
        styles.cell,
        cell.spans ? styles['slot-span'] : cell.slot === 'long' ? styles['slot-long'] : styles['slot-short'],
        isMuted && styles.muted,
      )}
      data-quota-column={cell.key}
      data-quota-window-label={window.label}
      data-quota-spans={cell.spans ? 'true' : undefined}
    >
      <div className={styles.reading} role="group" aria-label={accessibleName}>
        <span className={styles.name} data-tip={name} data-tip-overflow="">{name}</span>
        <span className={styles.value}>
          {!window.unlimited && <span className={styles['value-prefix']}>{t('omc.quota_remaining_prefix')}</span>}
          {/* The bar carries the tone; the figure takes it only once the window is nearly spent. */}
          <b style={!isMuted && !window.unlimited && remaining != null && remaining < QUOTA_LOW_PERCENT ? { color: quotaRemainingStroke(remaining) } : undefined}>
            {window.unlimited ? t('quota.credits_unlimited') : quotaRemainingText(window)}
          </b>
        </span>
        {!window.unlimited && <Meter className={styles.bar} value={remaining ?? 0} color={quotaRemainingStroke(remaining)} label={remaining == null ? undefined : accessibleName} />}
        {hasDialogEvidence && owner ? (
          <span className={styles.estimate}>
            <QuotaCapacityButton owner={owner} window={window} windows={siblings} hasTrigger={hasForecast}>
              {forecastLabel}
            </QuotaCapacityButton>
            {!hasForecast && description}
          </span>
        ) : detailsLabel ? (
          <span className={styles.estimate}>{detailsLabel}</span>
        ) : null}
        {reset && <span className={styles.reset}>{reset}</span>}
      </div>
    </div>
  );
}

/**
 * A plugin's summary figures - credit balances, gift tokens - as quiet facts. Under the readings
 * they are footnotes in the readings' small type, often restating a bar's own words; alone, they
 * are the credential's reading and take the readings' name-and-figure line instead.
 */
export function QuotaMetrics({ metrics, isMuted, isStandalone }: {
  metrics: QuotaMetric[];
  isMuted: boolean;
  isStandalone: boolean;
}) {
  return (
    <div className={cn(styles.metrics, isMuted && styles.muted)} data-standalone={isStandalone ? 'true' : undefined}>
      {metrics.map((metric, index) => (
        <span key={`${metric.key}-${index}`} className={styles.metric} data-quota-metric={metric.key}>
          <span className={styles['metric-label']}>{metric.label}</span>
          <b className={styles['metric-value']}>{formatQuotaMetric(metric)}</b>
        </span>
      ))}
    </div>
  );
}

/** Twelve hours of traffic as bars, failures stacked in the danger ink; nothing when none was reported. */
export function ActivitySpark({ buckets, failures, label }: { buckets: number[]; failures: number[]; label: string }) {
  if (buckets.length === 0) return null;
  const peak = Math.max(1, ...buckets);
  return (
    <span className={styles.spark} role="img" aria-label={label}>
      {buckets.map((count, index) => {
        const failed = failures[index] ?? 0;
        return (
          <span key={index} className={styles['spark-bar']} style={{ height: `${Math.max(8, (count / peak) * 100)}%` }} data-empty={count === 0 ? 'true' : undefined}>
            {failed > 0 && <span className={styles['spark-failed']} style={{ height: `${(failed / count) * 100}%` }} />}
          </span>
        );
      })}
    </span>
  );
}
