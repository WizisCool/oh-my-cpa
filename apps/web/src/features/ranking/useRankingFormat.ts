import React from 'react';
import { useI18n } from '../../shared/i18n';
import { useDisplayCurrency } from '../../shared/types/CurrencyDisplayContext';
import { useTokenDisplayStyle } from '../../shared/types/tokenDisplayContext';
import {
  BOARD_METRIC_KIND,
  formatRankingExactMetric,
  formatRankingMetric,
  type RankingBoard,
} from '../../shared/types/ranking';

export interface RankingReading {
  shown: string;
  /** The exact value behind a rounded, compact or converted reading. */
  tip?: string;
}

/**
 * How the page writes one board's reading, in the reader's token style and display currency. A
 * reading under its board's own heading may drop the points unit the heading already implies, and
 * a narrow place reads spend compact from a thousand.
 */
export function useRankingFormat() {
  const { t, lang } = useI18n();
  const { style } = useTokenDisplayStyle();
  const { currency } = useDisplayCurrency();
  const pointsUnit = t('ranking.boards.points_unit');
  return React.useCallback((
    board: RankingBoard,
    raw: string | null | undefined,
    hasUnit = true,
    isNarrow = false,
  ): RankingReading => {
    const kind = BOARD_METRIC_KIND[board];
    const unit = hasUnit ? pointsUnit : undefined;
    const shown = formatRankingMetric(raw, kind, { style, lang, pointsUnit: unit, currency, isNarrow });
    const exact = formatRankingExactMetric(raw, kind, unit);
    return { shown, tip: raw && exact !== shown ? exact : undefined };
  }, [currency, lang, pointsUnit, style]);
}
