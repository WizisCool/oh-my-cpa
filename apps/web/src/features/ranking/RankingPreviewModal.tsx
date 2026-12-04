import React from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../../shared/api/client';
import { QUERY_KEYS } from '../../shared/api/queryKeys';
import { AppModal } from '../../shared/components/common/AppModal';
import { EmptyState } from '../../shared/components/common/EmptyState';
import { MetaLine } from '../../shared/components/common/MetaLine';
import { LoadingRegion, Placeholder } from '../../shared/components/common/Placeholder';
import { ResponsiveSegmented } from '../../shared/components/common/ResponsiveSegmented';
import { LoadFailure } from '../../shared/components/feedback';
import { useI18n } from '../../shared/i18n';
import { useTokenDisplayStyle } from '../../shared/types/tokenDisplayContext';
import {
  computePreviewModelShares,
  formatRankingCount,
  formatRankingDuration,
  formatRankingExactCount,
  rankingUTCDayStaleTime,
  type PreviewModelShare,
} from '../../shared/types/ranking';
import { resolveRankingClient } from './rankingClients';
import styles from './RankingPage.module.css';

/**
 * What one UTC day reports, model by model: the name and its tokens on one line, the share of the
 * day as a bar, then the request count and measured latencies in the quiet ink.
 */
export function RankingPreviewRows({ shares }: { shares: readonly PreviewModelShare[] }) {
  const { t, lang } = useI18n();
  const { style: tokenStyle } = useTokenDisplayStyle();
  return (
    <ul className={styles['preview-list']} data-testid="ranking-preview-list">
      {shares.map(({ item, barRatio, sharePercent }) => (
        <li key={item.model} className={styles['preview-row']}>
          <span className={styles['preview-model']} data-tip={item.model} data-tip-overflow="">{item.model}</span>
          <span className={styles['preview-volume']}>
            <span data-tip={formatRankingExactCount(item.total_tokens)}>{formatRankingCount(item.total_tokens, tokenStyle, lang)}</span>
            <span className={styles['preview-share']}>{sharePercent}</span>
          </span>
          <span className={styles['preview-bar']} aria-hidden="true">
            <span style={{ transform: `scaleX(${barRatio})` }} />
          </span>
          <MetaLine className={styles['preview-meta']}>
            <span>{`${t('ranking.table.requests')} ${formatRankingExactCount(item.request_count)}`}</span>
            {item.ttft_avg_ms !== null && <span>{`${t('ranking.table.ttft')} ${formatRankingDuration(item.ttft_avg_ms)}`}</span>}
            {item.latency_avg_ms !== null && <span>{`${t('ranking.table.latency')} ${formatRankingDuration(item.latency_avg_ms)}`}</span>}
          </MetaLine>
        </li>
      ))}
    </ul>
  );
}

const PREVIEW_PLACEHOLDER_WIDTHS = ['52%', '38%', '46%'] as const;
const PREVIEW_STALE_TIME = rankingUTCDayStaleTime(15_000);

/** The preview rows' own shape, standing in while a day's report loads. */
function RankingPreviewPlaceholder() {
  return (
    <ul className={styles['preview-list']} aria-hidden="true">
      {PREVIEW_PLACEHOLDER_WIDTHS.map((width, index) => (
        <li key={width} className={styles['preview-row']}>
          <span className={styles['preview-pending']}>
            <Placeholder width={width} row={index} className="placeholder-line" />
          </span>
          <span className={styles['preview-pending']}>
            <Placeholder width={96} row={index} className="placeholder-line" />
          </span>
          <Placeholder width={`${88 - index * 24}%`} height={4} row={index} className={`is-mark ${styles['preview-bar']}`} />
          <span className={`${styles['preview-pending']} ${styles['preview-meta']}`}>
            <Placeholder width="44%" row={index} className="placeholder-line is-meta" />
          </span>
        </li>
      ))}
    </ul>
  );
}

interface RankingPreviewModalProps {
  open: boolean;
  onClose: () => void;
}

export function RankingPreviewModal({ open, onClose }: RankingPreviewModalProps) {
  const { t, lang } = useI18n();
  const { style: tokenStyle } = useTokenDisplayStyle();
  const [previewDay, setPreviewDay] = React.useState<'today' | 'yesterday'>('today');

  const previewQuery = useQuery({
    queryKey: QUERY_KEYS.rankingPreview(previewDay),
    queryFn: () => api.getRankingPreview(previewDay),
    enabled: open,
    staleTime: PREVIEW_STALE_TIME,
    placeholderData: (prev) => prev,
  });

  const preview = previewQuery.data;
  const previewClient = preview?.reporting_client ? resolveRankingClient(preview.reporting_client) : undefined;
  const previewShares = React.useMemo(
    () => computePreviewModelShares(preview?.items ?? []),
    [preview?.items],
  );

  return (
    <AppModal
      open={open}
      title={t('ranking.drawer.preview_section')}
      onCancel={onClose}
      size="large"
      footer={null}
      destroyOnHidden
      data-testid="ranking-preview-modal"
    >
      <div className={styles['preview']}>
        <div className={styles['preview-bar-row']}>
          <ResponsiveSegmented<'today' | 'yesterday'>
            size="sm"
            value={previewDay}
            onChange={setPreviewDay}
            options={[
              { value: 'today', label: t('ranking.periods.today') },
              { value: 'yesterday', label: t('ranking.periods.yesterday') },
            ]}
            data-testid="ranking-preview-day-tabs"
          />
          {preview && (
            <MetaLine tone="quiet">
              <span>{preview.utc_day}</span>
              <span>{`${t('ranking.table.tokens')} ${formatRankingCount(String(preview.total_tokens), tokenStyle, lang)}`}</span>
              {previewClient && (
                <span>{t('ranking.drawer.preview_client', { client: previewClient.name })}</span>
              )}
              {preview.is_detail_retained && (
                <span>
                  {preview.source === 'usage_facts_daily'
                    ? t('ranking.drawer.preview_source_facts')
                    : t('ranking.drawer.preview_source_events')}
                </span>
              )}
            </MetaLine>
          )}
        </div>

        <div data-fetching={previewQuery.isFetching && preview ? 'true' : undefined} className={styles['preview-body']}>
          {previewQuery.isError && !preview ? (
            <LoadFailure
              title={t('common.load_failed_title')}
              error={previewQuery.error}
              onRetry={() => void previewQuery.refetch()}
            />
          ) : !preview ? (
            <LoadingRegion>
              <RankingPreviewPlaceholder />
            </LoadingRegion>
          ) : previewShares.length > 0 ? (
            <RankingPreviewRows shares={previewShares} />
          ) : (
            <EmptyState size="compact" title={t('ranking.drawer.preview_empty')} />
          )}
        </div>
      </div>
    </AppModal>
  );
}
