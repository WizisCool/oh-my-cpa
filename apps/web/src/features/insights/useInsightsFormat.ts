import React from 'react';
import { useDisplayCurrency } from '../../shared/types/CurrencyDisplayContext';
import type { TokenNumberStyle } from '../../shared/types/tokenDisplay';
import type { CubeMetric } from '../../shared/types/insightsCube';
import { formatMetric as formatValue, formatMetricExact as formatExact } from '../../shared/types/insightsFormat';

export function useInsightsFormat() {
  const { currency } = useDisplayCurrency();
  const formatMetric = React.useCallback((metric: CubeMetric, value: number | null, style: TokenNumberStyle) => formatValue(metric, value, style, currency), [currency]);
  return { formatMetric, formatMetricExact: formatExact };
}
