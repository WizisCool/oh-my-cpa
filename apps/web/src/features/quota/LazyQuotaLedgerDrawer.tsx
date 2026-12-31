import React from 'react';
import { OptionalSurfaceBoundary } from '@/shared/components/common/DeferredMount';
import { SuspenseFallback } from '@/shared/components/common/PageLoading';
import { useToast } from '@/shared/components/feedback';
import { useT } from '@/shared/i18n';
import { createOptionalChunkLoader } from '@/shared/utils/chunkRecovery';
import { createRouteLoader } from '@/shared/utils/routeLoader';
import type { QuotaLedgerDrawerProps } from './QuotaLedgerDrawer';

const importQuotaLedgerDrawer = createOptionalChunkLoader(
  () => import('./QuotaLedgerDrawer'),
  /\/assets\/QuotaLedgerDrawer-[^/]+\.js$/,
);
const loadQuotaLedgerDrawer = createRouteLoader(importQuotaLedgerDrawer);
let QuotaLedgerDrawerLazy = React.lazy(loadQuotaLedgerDrawer);

function LedgerLoadFailure({ onFail }: { onFail: () => void }) {
  const onFailRef = React.useRef(onFail);
  onFailRef.current = onFail;
  React.useEffect(() => {
    onFailRef.current();
  }, []);
  return null;
}

export interface LazyQuotaLedgerDrawerProps extends QuotaLedgerDrawerProps {
  onLoadError: () => void;
}

/**
 * Loads `QuotaLedgerDrawer` as a dedicated optional chunk contained by an error boundary
 * so a transient chunk failure notifies the operator and clears ledger state without
 * unmounting the calling page or discarding unsaved drafts.
 */
export function LazyQuotaLedgerDrawer({ onLoadError, ...props }: LazyQuotaLedgerDrawerProps) {
  const t = useT();
  const toast = useToast();
  const [attempt, setAttempt] = React.useState(0);
  // Keep the component chosen on mount so a drawer that suspended is never
  // remounted mid-session (which would drop closing transitions or pager state).
  const [Target, setTarget] = React.useState<React.ComponentType<QuotaLedgerDrawerProps>>(
    () => loadQuotaLedgerDrawer.loaded()?.default ?? QuotaLedgerDrawerLazy,
  );
  const handleFail = React.useCallback(() => {
    QuotaLedgerDrawerLazy = React.lazy(loadQuotaLedgerDrawer);
    setTarget(() => QuotaLedgerDrawerLazy);
    toast.error(t('common.load_failed_title'));
    setAttempt((n) => n + 1);
    onLoadError();
  }, [onLoadError, t, toast]);

  return (
    <OptionalSurfaceBoundary key={attempt} fallback={<LedgerLoadFailure onFail={handleFail} />}>
      <React.Suspense fallback={<SuspenseFallback>{null}</SuspenseFallback>}>
        <Target {...props} />
      </React.Suspense>
    </OptionalSurfaceBoundary>
  );
}
