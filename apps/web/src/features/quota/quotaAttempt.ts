import type { TFunc } from '../../shared/i18n';
import type { QuotaItem } from '../../shared/types/quota';
import { formatQuotaError } from '../../shared/utils/quotaRefresh';
import { formatObservedAgo } from './quotaFormat';

/**
 * Whether the latest refresh failure still explains the reading on screen.
 *
 * Mirrors Go's `quota.ApplyReadingHealth`: once a newer observation lands (for
 * example from live Codex/Claude response headers), an earlier failed refresh
 * attempt is superseded and no longer invalidates the displayed reading.
 */
function hasCurrentRefreshFailure(item: QuotaItem): boolean {
  if (item.last_refresh?.outcome !== 'failed') return false;
  const hasReading = (item.windows?.length ?? 0) > 0 || item.status === 'unpublished';
  if (hasReading && item.observed_at_ms > 0 && item.last_refresh.attempted_at_ms < item.observed_at_ms) {
    return false;
  }
  return true;
}

/**
 * The line a row prints when the last try to re-read the credential failed.
 *
 * The row presents the last successful reading, so without this line a failed refresh would leave
 * a reading days old under a status that claims to be current - the operator saw the toast, and
 * whoever looked at the page afterwards did not. The reason is the provider's own, already
 * redacted on the way in.
 */
export function refreshFailureLine(item: QuotaItem, nowMS: number, t: TFunc): string | null {
  if (!hasCurrentRefreshFailure(item)) return null;
  const attempt = item.last_refresh!;
  const reason = formatQuotaError(attempt.error || item.error, t) || t('quota.status_error');
  return t('quota.last_refresh_failed', {
    ago: formatObservedAgo(attempt.attempted_at_ms, nowMS, t),
    reason,
  });
}

/**
 * The line that explains a stale status no attempt explains: the reading announced a window
 * boundary that has since passed, so nobody has data about the cycle that began.
 */
export function outlivedResetLine(item: QuotaItem, t: TFunc): string | null {
  if (item.status !== 'stale' || hasCurrentRefreshFailure(item)) return null;
  return t('quota.reading_outlived_reset');
}
