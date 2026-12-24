import { useTimeZone } from '../../../shared/utils/TimeZoneProvider';
import { MetaLine } from '../../../shared/components/common/MetaLine';
import React from 'react';
import { Button } from '@/shared/components/ui/button';
import dayjs from '../../../shared/utils/time';
import { PauseCircleOutlined, PlayCircleOutlined } from '../../../shared/components/icons';
import { useT } from '../../../shared/i18n';
import { useIsPhoneViewport } from '../../../shared/hooks/useIsPhoneViewport';
import { useLocalPreference } from '../../../shared/hooks/useLocalPreference';
import { useServiceLogTail } from '../../../shared/hooks/useServiceLogTail';
import {
  DEFAULT_SERVICE_LOG_FILTERS, parseServiceLogFilters, SERVICE_LOG_FILTERS_PREFERENCE,
  SERVICE_LOG_LEVELS, type ServiceLogRecord,
} from '../../../shared/types/logs';
import { RefreshButton } from '../../../shared/components/common/RefreshButton';
import { LogList, LogWrapButton } from './LogList';
import styles from './Logs.module.css';
import { LoadFailure, Notice } from '../../../shared/components/feedback';
import { SearchInput } from '../../../shared/components/common/SearchInput';
import { Toolbar } from '../../../shared/components/common/Toolbar';
import './logs.css';
import { Tooltip } from '../../../shared/components/common/Tooltip';


/** How many fields a collapsed row shows before the rest wait for the expanded view. */
const INLINE_ATTRS = 4;

function recordJSON(record: ServiceLogRecord): string {
  const fields = Object.fromEntries((record.attrs ?? []).map((attr) => [attr.key, attr.value]));
  return JSON.stringify(
    { time: dayjs(record.logged_at_ms).format('YYYY-MM-DDTHH:mm:ss.SSSZ'), level: record.level, msg: record.message, ...fields },
    null,
    2,
  );
}

const ServiceLogLine: React.FC<{ record: ServiceLogRecord }> = ({ record }) => {
  useTimeZone();
  const attrs = record.attrs ?? [];
  return (
    <>
      <div className="log-header">
        <span className="log-time">{dayjs(record.logged_at_ms).format('MM-DD HH:mm:ss.SSS')}</span>
        <span className={`log-level is-${record.level}`}>{record.level}</span>
      </div>{' '}
      <div className="log-content">
        <span className={styles['service-message']}>{record.message}</span>
        {attrs.slice(0, INLINE_ATTRS).map((attr) => (
          <React.Fragment key={attr.key}>
            {' '}
            <span className={styles['service-attr']}>
              <span className={styles['service-attr-key']}>{attr.key}=</span>{attr.value}
            </span>
          </React.Fragment>
        ))}
        {' '}
        {attrs.length > INLINE_ATTRS && <span className={styles['service-attr']}>+{attrs.length - INLINE_ATTRS}</span>}
      </div>
    </>
  );
};

/**
 * ServiceLogPanel is Oh My CPA's own log - the records it writes to stderr - read from the
 * bounded copy the server keeps, so an operator can see what the console's backend did
 * without shell access to its container.
 */
export const ServiceLogPanel: React.FC = () => {
  useTimeZone();
  const t = useT();
  const filters = useLocalPreference(SERVICE_LOG_FILTERS_PREFERENCE, DEFAULT_SERVICE_LOG_FILTERS, parseServiceLogFilters);
  const tail = useServiceLogTail(filters.ready);
  const [search, setSearch] = React.useState('');
  const isPhone = useIsPhoneViewport();
  const { levels, wrapLines } = filters.value;
  const isWrapped = wrapLines ?? isPhone;

  const rows = React.useMemo(() => {
    const needle = search.trim().toLowerCase();
    return tail.records.filter((record) => {
      if (levels.length > 0 && !levels.includes(record.level)) return false;
      if (!needle) return true;
      if (record.message.toLowerCase().includes(needle)) return true;
      return (record.attrs ?? []).some((attr) => `${attr.key}=${attr.value}`.toLowerCase().includes(needle));
    });
  }, [levels, search, tail.records]);

  const isBlocked = tail.phase === 'off' || tail.phase === 'error';

  return (
    <section className={styles.panel}>
      <Toolbar variant="ruled" className="logs-toolbar">
        <SearchInput
          className="logs-search"
          label={t('logs.service_search')}
          value={search}
          onChange={setSearch}
        />
        <div className="logs-levels">
          {SERVICE_LOG_LEVELS.map((level) => {
            const isSelected = levels.includes(level);
            return (
              <button
                key={level}
                type="button"
                disabled={!filters.loaded}
                aria-pressed={isSelected}
                className={`log-level-chip is-${level}${isSelected ? ' is-active' : ''}`}
                onClick={() => void filters.set({
                  ...filters.value,
                  levels: isSelected ? levels.filter((item) => item !== level) : [...levels, level],
                })}
              >
                {level}
              </button>
            );
          })}
        </div>
        <div className={styles['toolbar-summary']}>
          <MetaLine className="logs-counts">
            <b>{t('logs.service_counts', { shown: rows.length, total: tail.records.length })}</b>
            {tail.capacity && tail.startedAtMS
              ? t('logs.service_retention', { capacity: tail.capacity, since: dayjs(tail.startedAtMS).format('MM-DD HH:mm') })
              : ''}
          </MetaLine>
          <div className={styles['toolbar-actions']}>
            <Tooltip title={tail.paused ? t('logs.resume') : t('logs.pause')}>
              <Button
                icon={tail.paused ? <PlayCircleOutlined /> : <PauseCircleOutlined />}
                disabled={isBlocked}
                onClick={() => tail.setPaused(!tail.paused)}
                aria-label={tail.paused ? t('logs.resume') : t('logs.pause')}
              />
            </Tooltip>
            <LogWrapButton
              isWrapped={isWrapped}
              disabled={!filters.loaded}
              onClick={() => void filters.set({ ...filters.value, wrapLines: !isWrapped })}
            />
            <RefreshButton label={t('logs.reload')} onRefresh={tail.reload} />
          </div>
        </div>
      </Toolbar>

      <div className="logs-tail">
        {filters.error != null && <LoadFailure className="logs-alert" title={t('common.load_failed_title')} error={filters.error} onRetry={filters.retry} />}
        {tail.phase === 'off' && <Notice className="logs-alert" tone="info" title={t('logs.service_off')} />}
        {tail.phase === 'error' && (
          <LoadFailure className="logs-alert" title={t('logs.service_failed')} detail={tail.message} onRetry={tail.reload} />
        )}
        {!isBlocked && (
          <LogList
            items={rows}
            itemKey={(record) => `${tail.startedAtMS ?? 0}-${record.seq}`}
            isLoading={tail.phase === 'pending' && tail.records.length === 0}
            isWrapped={isWrapped}
            emptyText={tail.records.length > 0 ? t('logs.filter_empty') : t('logs.service_empty')}
            header={tail.hasGap ? <div className={styles['service-gap']}>{t('logs.service_gap')}</div> : undefined}
            renderItem={(record) => <ServiceLogLine record={record} />}
            formatDetail={recordJSON}
            copyLabel={t('logs.copy_record')}
          />
        )}
      </div>
    </section>
  );
};
