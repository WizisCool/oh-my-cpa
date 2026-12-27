import { useQuery } from '@tanstack/react-query';
import { Button } from '@/shared/components/ui/button';
import { api } from '../../shared/api/client';
import { ParagraphPlaceholder } from '../../shared/components/common/ContentPlaceholder';
import { EmptyState } from '../../shared/components/common/EmptyState';
import { LoadFailure } from '../../shared/components/feedback';
import { useProviderBranding } from '../../shared/hooks/useProviderBranding';
import { useI18n } from '../../shared/i18n';
import { usageEventParams } from '../../shared/types/usageEvents';
import { UsageEventDrawer } from '../usage/components/UsageEventDrawer';
import { isTurnRecordDue, turnRecordQuery } from './state';
import type { Turn } from './state';

/** How often a record still on its way into OMC is looked for again. */
const RECORD_POLL_MS = 2_000;

/**
 * The request record a turn left behind, opened over the conversation.
 *
 * It is the request list's own drawer, so a request reads the same from either place. A turn knows
 * CPA's request id and the drawer opens by record id, so the record is looked up first; one that
 * has only just finished may not have been ingested yet and is waited for.
 */
export function TurnRecordDrawer({ turn, onClose }: { turn: Turn | undefined; onClose: () => void }) {
  const { t } = useI18n();
  const {
    credentials, providerIcons, configuredProviders, pluginLogos, multiPortalKeys, pluginTitles, isProviderCatalogUnproven, archive,
  } = useProviderBranding();
  const lookup = useQuery({
    queryKey: ['playground-turn-record', turn?.requestID],
    queryFn: async ({ signal }) => {
      const query = turn && turnRecordQuery(turn);
      if (!query) return null;
      const page = await api.getUsageEvents(usageEventParams({ ...query, limit: 1 }), signal);
      return page.items[0]?.id ?? null;
    },
    enabled: turn !== undefined,
    // A record once found keeps its id; one not found is looked for again whenever it is asked for.
    staleTime: query => (query.state.data == null ? 0 : Infinity),
    refetchInterval: ({ state }) => (
      turn && state.status === 'success' && state.data === null && isTurnRecordDue(turn, state.dataUpdatedAt) ? RECORD_POLL_MS : false
    ),
    meta: { silent: true },
  });
  const isWaiting = turn !== undefined && isTurnRecordDue(turn, lookup.dataUpdatedAt);

  return (
    <UsageEventDrawer
      isOpen={turn !== undefined}
      eventId={turn ? lookup.data ?? null : null}
      onClose={onClose}
      credentials={credentials}
      providerIcons={providerIcons}
      configuredProviders={configuredProviders}
      pluginLogos={pluginLogos}
      multiPortalKeys={multiPortalKeys}
      pluginTitles={pluginTitles}
      isProviderCatalogUnknown={isProviderCatalogUnproven}
      archive={archive}
      placeholder={lookup.isPending ? (
        <ParagraphPlaceholder rows={12} />
      ) : lookup.isError ? (
        <LoadFailure title={t('events.load_error')} error={lookup.error} onRetry={() => void lookup.refetch()} />
      ) : isWaiting ? (
        <div role="status"><EmptyState title={t('pg.record_waiting')} /></div>
      ) : (
        <EmptyState title={t('pg.record_missing')} description={t('pg.record_missing_hint')}>
          <Button loading={lookup.isFetching} onClick={() => void lookup.refetch()}>{t('common.retry')}</Button>
        </EmptyState>
      )}
    />
  );
}
