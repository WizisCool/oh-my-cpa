import React from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../shared/api/client';
import { RefreshButton } from '../../shared/components/common/RefreshButton';
import { useToast, type ToastItem } from '../../shared/components/feedback';
import { useT } from '../../shared/i18n';
import { isModelCatalogRefreshResult, type ModelCatalogRefreshOutcome, type ModelCatalogRefreshResult } from '../../shared/types/modelSquare';
import { joinPhrases } from '../../shared/utils/format';

/**
 * The page's one refresh: has CPA fetch its model catalogs, then re-reads everything they feed.
 *
 * CPA decides which catalogs it refreshes and which its configuration skips, so the report names
 * a catalog only when its outcome needs the operator's attention: a failure, or a skip beside a
 * refresh. The page owns its own readings and passes them in as `onReread`; the model-rule
 * catalogs elsewhere in the console are invalidated here.
 */
export const CatalogRefresh: React.FC<{ onReread: () => Promise<unknown> }> = ({ onReread }) => {
  const t = useT();
  const toast = useToast();
  const queryClient = useQueryClient();
  // Inactive reads are only marked stale, so a model-rule drawer opened later reads the new catalog.
  const reread = () => Promise.allSettled([
    onReread(),
    queryClient.invalidateQueries({ queryKey: ['management-oauth-provider-models'] }),
    queryClient.invalidateQueries({ queryKey: ['auth-file-models'] }),
  ]);
  const report = (result: ModelCatalogRefreshResult) => {
    const catalogName = (catalog: ModelCatalogRefreshOutcome['catalog']) => t(`models.catalog_name.${catalog}`);
    const failed = result.catalogs.filter(outcome => outcome.status === 'error');
    const skipped = result.catalogs.filter(outcome => outcome.status === 'skipped');
    if (failed.length > 0) {
      // Failures lead, each with its reason; the catalogs that refreshed or were skipped follow
      // under their own headings, so the operator sees exactly which ones need attention.
      const items: ToastItem[] = [...failed, ...result.catalogs.filter(outcome => outcome.status !== 'error')].map(outcome => ({
        name: catalogName(outcome.catalog),
        group: t(`models.catalog_status.${outcome.status}`),
        reason: outcome.error_code && t(`models.catalog_error.${outcome.error_code}`),
      }));
      const isTotal = failed.length === result.catalogs.length;
      (isTotal ? toast.error : toast.warning)(t(isTotal ? 'models.catalogs_failed' : 'models.catalogs_partial'), { items });
      return;
    }
    // `ok` is the verdict: a success is reported only when the server vouches for the whole refresh.
    if (!result.ok) {
      toast.warning(t('models.catalogs_unconfirmed'));
      return;
    }
    if (skipped.length === result.catalogs.length) {
      toast.info(t('models.catalogs_all_skipped'));
      return;
    }
    if (skipped.length > 0) {
      const catalogs = joinPhrases(t, skipped.map(outcome => catalogName(outcome.catalog)));
      toast.info(t('models.catalogs_refreshed_with_skips'), { detail: t('models.catalogs_skipped_by_config', { catalogs }) });
      return;
    }
    toast.success(t('models.catalogs_refreshed'));
  };
  const refresh = useMutation({
    // Every outcome re-reads: CPA may have refreshed some catalogs even when no readable report
    // came back. The re-read belongs to the mutation, so the button stays busy until the page
    // shows what the refresh left behind and a second click cannot send a second POST.
    mutationFn: async () => {
      try {
        return await api.refreshModelCatalogs();
      } finally {
        await reread();
      }
    },
    onSuccess: report,
    onError: error => {
      if (error instanceof ApiError && error.status === 502 && isModelCatalogRefreshResult(error.data)) report(error.data);
      else if (error instanceof ApiError && error.status === 501) toast.warning(t('models.catalogs_unsupported'));
      else toast.error(t('models.catalogs_failed'), { error });
    },
  });
  return <RefreshButton label={t('models.refresh_catalogs')} isRefreshing={refresh.isPending} disabled={refresh.isPending} onRefresh={() => refresh.mutate()} />;
};
