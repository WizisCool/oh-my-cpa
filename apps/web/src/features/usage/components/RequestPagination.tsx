
import { MetaLine } from '../../../shared/components/common/MetaLine';
import React from 'react';
import { Select } from '@/shared/components/ui/select';
import { Button } from '@/shared/components/ui/button';
import { LeftOutlined, RightOutlined } from '../../../shared/components/icons';

import { useT } from '../../../shared/i18n';
import { Tooltip } from '../../../shared/components/common/Tooltip';
import { RequestRestoreButton } from './RequestFoldControls';
import type { ViewFlag } from './viewFlag';

interface RequestPaginationProps {
  collapse?: ViewFlag;
  onRestoreHeader?: () => void;
  /** The last successful page is on screen while a newer one is in flight. */
  stale: boolean;
  isPlaceholderData: boolean;
  /** 1-based, counted from the cursor stack the reader has walked. */
  page: number;
  count: number;
  limit: number;
  isFetching: boolean;
  isError: boolean;
  hasMore: boolean;
  hasNextCursor: boolean;
  hasPrev: boolean;
  onPageSizeChange: (limit: number) => void;
  onPrev: () => void;
  onNext: () => void;
  /** Floats over the list's foot (the selection bar). Hung from this footer, it rides the header
   *  fold with it instead of the stream's offset, so it always stands just above the footer. */
  dock?: React.ReactNode;
}

/**
 * The request list's footer: which page is on screen, how big a page is, and the
 * two cursor steps.
 *
 * Paging is by cursor rather than by offset, so "previous" is the reader walking
 * back down the stack they already walked up: the control states come from that
 * stack, not from a total count the list never asks the server for.
 */
export const RequestPagination = React.memo(function RequestPagination({
  collapse,
  onRestoreHeader,
  stale,
  isPlaceholderData,
  page,
  count,
  limit,
  isFetching,
  isError,
  hasMore,
  hasNextCursor,
  hasPrev,
  onPageSizeChange,
  onPrev,
  onNext,
  dock,
}: RequestPaginationProps) {
  const t = useT();

  return (

        <footer className="request-pagination">
          {dock && <div className="request-selection-dock">{dock}</div>}
          <span aria-live="polite">
            <MetaLine>
              {stale
                ? t('events.previous_results')
                : t('events.page_loaded', { page, n: count })}
              {isPlaceholderData && t('events.updating')}
            </MetaLine>
          </span>
          <div className="request-actions">
            {collapse && onRestoreHeader && (
              <RequestRestoreButton collapse={collapse} onRestore={onRestoreHeader} />
            )}
            <Select
              aria-label={t('events.page_size')}
              value={limit}
              onChange={onPageSizeChange}
              options={Array.from(new Set([25, 50, 100, 250, 500, limit]))
                .sort((a, b) => a - b)
                .map((value) => ({ value, label: t('events.per_page', { n: value }) }))}
            />
            <Tooltip title={t('events.prev_page')}>
              <Button
                aria-label={t('events.prev_page')}
                icon={<LeftOutlined className="rtl-mirror" />}
                disabled={!hasPrev || isFetching}
                onClick={onPrev}
              />
            </Tooltip>
            <Tooltip title={t('events.next_page')}>
              <Button
                aria-label={t('events.next_page')}
                icon={<RightOutlined className="rtl-mirror" />}
                disabled={!hasMore || !hasNextCursor || isFetching || isError}
                onClick={onNext}
              />
            </Tooltip>
          </div>
        </footer>
  );
});
