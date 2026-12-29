import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, describeError } from '../../../shared/api/client';
import { SettingRow } from '../../../shared/components/common/SettingRow';
import { SettingsGroup } from '../../../shared/components/common/SettingsGroup';
import { Switch } from '../../../shared/components/common/Switch';
import { LoadFailure, useToast } from '../../../shared/components/feedback';
import { usePreference } from '../../../shared/hooks/usePreference';
import { useT } from '../../../shared/i18n';
import { invalidateSwrScopes } from '../../../shared/performance/swrContract';
import { omcSettingRowId } from '../../../shared/types/omcSettings';
import {
  DEFAULT_QUOTA_AUTO_REFRESH,
  QUOTA_AUTO_REFRESH_INTERVALS,
  QUOTA_AUTO_REFRESH_PREFERENCE,
  parseQuotaAutoRefresh,
  type QuotaAutoRefreshSettings,
} from '../../../shared/types/quotaAutoRefresh';
import { PRICING_QUERY_KEYS } from '../../pricing/components/pricingQueries';
import { DataRetentionRow } from './DataRetentionRow';
import { IntervalSelect } from './IntervalSelect';

const PRICING_SYNC_INTERVALS = [0, 1, 6, 12, 24, 72, 168] as const;

/** What the server keeps current on its own, and how long it keeps what it recorded. */
export function DataSettings() {
  const t = useT();
  const quota = usePreference<QuotaAutoRefreshSettings>(
    QUOTA_AUTO_REFRESH_PREFERENCE,
    DEFAULT_QUOTA_AUTO_REFRESH,
    parseQuotaAutoRefresh,
  );
  return (
    <SettingsGroup testId="omc-data-settings">
      <SettingRow
        id={omcSettingRowId('quota-refresh')}
        label={t('omc.quota_auto_refresh_interval')}
        controlWidth="short"
        control={(
          <IntervalSelect
            label={t('omc.quota_auto_refresh_interval')}
            unit="minute"
            value={quota.value.interval_minutes}
            presets={QUOTA_AUTO_REFRESH_INTERVALS}
            isDisabled={!quota.loaded}
            onChange={(minutes) => { void quota.set({ ...quota.value, interval_minutes: minutes }); }}
          />
        )}
      />
      <SettingRow
        id={omcSettingRowId('quota-refresh-on-reset')}
        label={t('omc.quota_refresh_on_reset')}
        hint={t('omc.quota_refresh_on_reset_desc')}
        controlWidth="fit"
        control={(
          <Switch
            checked={quota.value.refresh_on_reset}
            disabled={!quota.loaded}
            onChange={(isOn) => { void quota.set({ ...quota.value, refresh_on_reset: isOn }); }}
            aria-label={t('omc.quota_refresh_on_reset')}
          />
        )}
      />
      <PricingSyncRow />
      <DataRetentionRow />
    </SettingsGroup>
  );
}

/** The pricing schedule lives with the price book rather than among the preferences. */
function PricingSyncRow() {
  const t = useT();
  const toast = useToast();
  const queryClient = useQueryClient();
  const schedule = useQuery({
    queryKey: PRICING_QUERY_KEYS.syncSchedule,
    queryFn: api.getPricingSyncSchedule,
    staleTime: 30_000,
  });
  const save = useMutation({
    mutationFn: (intervalHours: number) => api.updatePricingSyncSchedule(intervalHours),
    onSuccess: async (saved) => {
      await queryClient.cancelQueries({ queryKey: PRICING_QUERY_KEYS.syncSchedule });
      queryClient.setQueryData(PRICING_QUERY_KEYS.syncSchedule, saved);
      void invalidateSwrScopes(queryClient, 'pricing');
      toast.success(t('pricing.sync.schedule_updated'));
    },
    onError: (error) => { toast.error(describeError(error)); },
  });
  return (
    <>
      <SettingRow
        id={omcSettingRowId('pricing-sync')}
        label={t('omc.pricing_auto_sync_interval')}
        hint={t('omc.pricing_auto_sync_interval_desc')}
        controlWidth="short"
        control={(
          <IntervalSelect
            label={t('omc.pricing_auto_sync_interval')}
            unit="hour"
            value={schedule.data?.interval_hours}
            presets={PRICING_SYNC_INTERVALS}
            isDisabled={save.isPending}
            onChange={(hours) => save.mutate(hours)}
          />
        )}
      />
      {schedule.isError && !schedule.data && (
        <div className="settings-inline-notice">
          <LoadFailure
            title={t('common.load_failed_title')}
            error={schedule.error}
            onRetry={() => { void schedule.refetch(); }}
          />
        </div>
      )}
    </>
  );
}
