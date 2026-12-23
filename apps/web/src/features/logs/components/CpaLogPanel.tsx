import { useTimeZone } from '../../../shared/utils/TimeZoneProvider';
import { MetaLine } from '../../../shared/components/common/MetaLine';
import { formatGatewayTimestamp } from '../../../shared/utils/time';
import React from 'react';
import { createPortal } from 'react-dom';
import { DeclarativeTabs } from '@/shared/components/common/DeclarativeTabs';
import { Button } from '@/shared/components/ui/button';
import { Checkbox } from '@/shared/components/ui/checkbox';
import { Segmented } from '@/shared/components/ui/segmented';
import {
  ClearOutlined,
  DownloadOutlined,
  EyeOutlined,
  FilterOutlined,
  FullscreenExitOutlined,
  FullscreenOutlined,
  PauseCircleOutlined,
  PlayCircleOutlined,
  ReloadOutlined,
} from '../../../shared/components/icons';
import { keepPreviousData, useMutation, useQuery } from '@tanstack/react-query';
import dayjs from '../../../shared/utils/time';
import type { ColumnsType } from '@/shared/components/common/DataTable';
import { api, apiErrorCode, ApiError, describeError } from '../../../shared/api/client';
import { QUERY_KEYS } from '../../../shared/api/queryKeys';
import { useT } from '../../../shared/i18n';
import { useLogTail } from '../../../shared/hooks/useLogTail';
import { useIsRouteActive, useIsRoutePollingActive } from '../../../shared/performance/routeContract';
import { useLocalPreference } from '../../../shared/hooks/useLocalPreference';
import { useIsPhoneViewport } from '../../../shared/hooks/useIsPhoneViewport';
import { PhoneRow } from '../../../shared/components/common/PhoneRow';
import { RefreshButton } from '../../../shared/components/common/RefreshButton';
import { ResponsiveList } from '../../../shared/components/common/ResponsiveList';
import { saveBlob } from '../../../shared/utils/download';
import { formatBytes } from '../../../shared/utils/format';
import {
  countLogFacets,
  DEFAULT_LOG_FILTERS,
  isViewableRequestId,
  LOG_LEVELS,
  LOG_METHODS,
  LOG_STATUS_CLASSES,
  matchesLogFilters,
  MAX_LOG_PATH_FILTERS,
  parseLogFilters,
  shouldExitLogFullscreen,
  parseLogLine,
  statusTone,
  LOG_FILTERS_PREFERENCE,
  type ErrorLogFile,
  type LogFilters,
  type LogLineParts,
  type LogStatusClass,
  type LogViewerTarget,
} from '../../../shared/types/logs';
import { LogFileViewer } from './LogFileViewer';
import { LogList, LogWrapButton } from './LogList';
import styles from './Logs.module.css';
import { useToast } from '../../../shared/components/feedback';
import { LoadFailure, Notice } from '../../../shared/components/feedback';
import { ListLoading } from '../../../shared/components/common/PageLoading';
import { SearchInput } from '../../../shared/components/common/SearchInput';
import { SearchSelect } from '../../../shared/components/common/SearchSelect';
import { EmptyState } from '../../../shared/components/common/EmptyState';
import { ConfirmAction } from '../../../shared/components/common/ConfirmAction';
import { Toolbar } from '../../../shared/components/common/Toolbar';
import { Count } from '../../../shared/components/common/Count';
import './logs.css';
import { Tooltip } from '../../../shared/components/common/Tooltip';


// Status classes are shown as the numeric class, not as invented English words:
// the log line itself says 400, and a localized UI must not caption it SUCCESS
// under a different reading language.
/** Open overlays that Escape should dismiss before exiting the fullscreen viewer. */
const OPEN_OVERLAY_SELECTOR = [
  '[data-slot="select-content"][data-open]',
  '[data-slot="combobox-content"][data-open]',
  '[data-slot="popover-content"][data-open]',
  '[data-slot="dropdown-menu-content"][data-open]',
  '[data-slot="dialog-content"][data-open]',
  '[data-slot="alert-dialog-content"][data-open]',
  '[data-slot="sheet-content"][data-open]',
].join(', ');

const STATUS_CLASS_LABELS: Record<LogStatusClass, string> = {
  all: '',
  success: '2xx',
  client: '4xx',
  server: '5xx',
};

/**
 * CpaLogLine renders one gateway line and reveals its raw text on demand.
 *
 * Per-row expansion rather than a whole-list raw mode: structure for the hundred lines
 * being skimmed, raw text for the one line that matters, without losing the context.
 */
const CpaLogLine: React.FC<{
  parts: LogLineParts;
  /** Absent where a request log may not be read at all; the id is then plain text. */
  onViewRequest?: (requestId: string) => void;
}> = ({ parts, onViewRequest }) => {
  useTimeZone();
  const t = useT();
  const tone = statusTone(parts.status);
  const requestId = parts.requestId;
  return (
    <>
      <div className="log-header">
        {parts.timestamp && <span className="log-time">{formatGatewayTimestamp(parts.timestamp)}</span>}
        {parts.level && <span className={`log-level is-${parts.level}`}>{parts.level}</span>}
      </div>{' '}
      <div className="log-content">
        {requestId && (onViewRequest && isViewableRequestId(requestId) ? (
          <button
            type="button"
            className="log-req is-link"
            data-tip={t('logs.view_request', { id: requestId })}
            aria-label={t('logs.view_request', { id: requestId })}
            onClick={(event) => {
              event.stopPropagation();
              onViewRequest(requestId);
            }}
          >
            {requestId}
          </button>
        ) : <span className="log-req">{requestId}</span>)}{' '}
        {parts.status !== undefined && (
          <span className={`log-status${tone ? ` is-${tone}` : ''}`}>{parts.status}</span>
        )}{' '}
        {parts.latency && <span className="log-latency">{parts.latency}</span>}{' '}
        {parts.ip && <span className="log-ip">{parts.ip}</span>}{' '}
        {parts.method && <span className="log-method">{parts.method}&nbsp;</span>}
        {parts.path && <span className="log-path">{parts.path}</span>}{' '}
        {parts.message && <span className="log-msg">{parts.message}</span>}
      </div>
    </>
  );
};

const ErrorLogFiles: React.FC<{ onView: (file: ErrorLogFile) => void }> = ({ onView }) => {
  useTimeZone();
  const t = useT();
  const toast = useToast();
  const isPollingActive = useIsRoutePollingActive();
  const query = useQuery({
    queryKey: ['request-error-logs'],
    queryFn: api.getRequestErrorLogs,
    meta: { silent: true },
    staleTime: 10000,
    placeholderData: keepPreviousData,
    subscribed: isPollingActive,
  });

  if (query.isPending) return <ListLoading rows={4} className="log-files-state" />;
  if (query.isError) {
    const code = apiErrorCode(query.error);
    return (
      code === 'capability_missing'
        ? <Notice tone="warning" title={t('logs.errors_unsupported')} />
        : <LoadFailure tone="warning" title={t('logs.errors_failed')} onRetry={() => void query.refetch()} />
    );
  }
  if (query.data.files.length === 0) {
    return <EmptyState size="compact" title={t('logs.errors_empty')} />;
  }
  const columns: ColumnsType<ErrorLogFile> = [
    { title: t('logs.file_name'), dataIndex: 'name', key: 'name', ellipsis: true },
    {
      title: t('logs.file_size'),
      dataIndex: 'size',
      key: 'size',
      width: 96,
      render: (value: number) => formatBytes(value),
    },
    {
      title: t('logs.file_modified'),
      dataIndex: 'modified',
      key: 'modified',
      width: 150,
      render: (value: number) => (value ? dayjs.unix(value).format('MM-DD HH:mm:ss') : '—'),
    },
    {
      title: '',
      key: 'actions',
      width: 88,
      render: (_value, file) => (
        <span className={styles['file-actions']}>
          <Button
            size="sm"
            variant="ghost"
            icon={<EyeOutlined />}
            aria-label={`${t('logs.view_file')} ${file.name}`}
            data-tip={t('logs.view_file')}
            onClick={() => onView(file)}
          />
          <Button
            size="sm"
            variant="ghost"
            icon={<DownloadOutlined />}
            aria-label={`${t('logs.download')} ${file.name}`}
            onClick={async () => {
              try {
                saveBlob(await api.downloadRequestErrorLog(file.name), file.name);
              } catch (err: unknown) {
                toast.error(describeError(err));
              }
            }}
          />
        </span>
      ),
    },
  ];

  return (
    <ResponsiveList
      columns={columns}
      dataSource={query.data.files}
      rowKey="name"
      isLoading={false}
      emptyText={t('logs.errors_empty')}
      phone={{
        render: (file, cell) => (
          <PhoneRow
            identity={<span className={styles['file-name']}>{file.name}</span>}
            summary={(
              <div className={styles['file-summary']}>
                <MetaLine>{cell('size')}{cell('modified')}</MetaLine>
                {cell('actions')}
              </div>
            )}
          />
        ),
      }}
      tableProps={{ size: 'sm' }}
    />
  );
};

/** CpaLogPanel is the gateway's own log: CPA's file tail and its request error files. */
export const CpaLogPanel: React.FC = () => {
  useTimeZone();
  const t = useT();
  const toast = useToast();
  const { value: filters, ready: filtersReady, set: setFilters } = useLocalPreference<LogFilters>(
    LOG_FILTERS_PREFERENCE,
    DEFAULT_LOG_FILTERS,
    parseLogFilters,
  );
  const [search, setSearch] = React.useState('');
  const [tab, setTab] = React.useState<'tail' | 'errors'>('tail');
  const [viewerTarget, setViewerTarget] = React.useState<LogViewerTarget | null>(null);
  const viewRequest = React.useCallback(
    (requestId: string) => setViewerTarget({ kind: 'request', requestId }),
    [],
  );

  const isPollingActive = useIsRoutePollingActive();
  const status = useQuery({
    queryKey: QUERY_KEYS.logsStatus,
    queryFn: api.getLogsStatus,
    meta: { silent: true },
    staleTime: 30000,
    subscribed: isPollingActive,
  });
  // CPA answers 400 for a tail it cannot serve. Asking anyway would be one
  // doomed request per visit; the status answer gates the tail instead.
  const loggingDisabled = status.isSuccess && status.data.logging_to_file === false;
  const tail = useLogTail(tab === 'tail' && filtersReady && status.isSuccess && !loggingDisabled);

  const patchFilters = React.useCallback((next: Partial<LogFilters>) => setFilters({ ...filters, ...next }), [filters, setFilters]);
  // On a phone an unwrapped line shows its time and half a path, so the tail wraps there until the
  // operator chooses otherwise; a choice made on either screen is kept on both.
  const isPhone = useIsPhoneViewport();
  const isWrapped = filters.wrapLines ?? isPhone;

  const parsed = React.useMemo(
    () => tail.lines.map((line, index) => ({ ...parseLogLine(line), key: `${tail.dropped + index}-${line}` })),
    [tail.dropped, tail.lines],
  );

  const needle = search.trim().toLowerCase();
  const rows = React.useMemo(() => parsed.filter((line) => matchesLogFilters(line, filters, needle)), [filters, parsed, needle]);
  const facets = React.useMemo(() => countLogFacets(parsed, filters, needle), [filters, parsed, needle]);
  // A method stays offered while it is selected, so a filter that now matches nothing can
  // still be switched off.
  const offeredMethods = LOG_METHODS.filter((method) => (facets.methods[method] ?? 0) > 0 || filters.methods.includes(method));

  // The request filters open on demand: the toolbar keeps what every visit uses - search and
  // level - and a count on the button says when something out of sight is narrowing the list.
  const [isFiltersOpen, setIsFiltersOpen] = React.useState(false);
  const activeFilterCount = (filters.statusClass === 'all' ? 0 : 1) + (filters.methods.length > 0 ? 1 : 0) + (filters.paths.length > 0 ? 1 : 0);
  const isRouteActive = useIsRouteActive();
  const [isFullscreen, setIsFullscreen] = React.useState(false);
  React.useEffect(() => {
    if (!isRouteActive) {
      setIsFullscreen(false);
      setViewerTarget(null);
    }
  }, [isRouteActive]);
  const isFullscreenActive = isFullscreen && isRouteActive;
  const panelRef = React.useRef<HTMLElement>(null);
  // The panel renders into a host element that is moved between its place in the page and
  // the document body. A routed page sits inside a transformed container, which would
  // confine `position: fixed` to the content area; moving the host instead of rendering
  // twice keeps the tail, the scroll position's pin and every open row across the switch.
  const [panelHost] = React.useState(() => document.createElement('div'));
  const slotRef = React.useRef<HTMLDivElement>(null);
  React.useLayoutEffect(() => {
    (isFullscreenActive ? document.body : slotRef.current)?.appendChild(panelHost);
    return () => panelHost.remove();
  }, [isFullscreenActive, panelHost]);
  React.useEffect(() => {
    if (!isFullscreenActive) return undefined;
    const handleKeyDown = (event: KeyboardEvent) => {
      const hasOpenOverlay = document.querySelector(OPEN_OVERLAY_SELECTOR) !== null;
      if (shouldExitLogFullscreen(event.key, event.defaultPrevented, hasOpenOverlay)) setIsFullscreen(false);
    };
    document.addEventListener('keydown', handleKeyDown);
    // The viewer covers the page, so focus moves into it: Escape and Tab then act on what
    // the reader is looking at rather than on the navigation underneath.
    if (!panelRef.current?.contains(document.activeElement)) panelRef.current?.focus();
    return () => document.removeEventListener('keydown', handleKeyDown);
  }, [isFullscreenActive]);

  const truncate = useMutation({
    mutationFn: api.clearLogs,
    onSuccess: () => {
      toast.success(t('logs.clear_success'));
      tail.reload();
    },
    onError: (err: unknown) => {
      toast.error(t('logs.clear_failed', { err: describeError(err) }));
    },
  });

  // "Nothing to show" has three different reasons and they must not share a
  // message: blocked (no file), loading (no answer yet), empty (a live tail with
  // no lines). Showing "no log lines" while waiting, or while the switch is off,
  // is how a working page gets reported as broken.
  const statusError = status.error;
  let statusErrorTitle = t('logs.error_title');
  if (statusError instanceof ApiError) {
    if (statusError.status === 401 || statusError.status === 403) {
      statusErrorTitle = t('logs.auth_failed');
    } else if (statusError.status === 502 || statusError.status === 503) {
      statusErrorTitle = t('logs.offline_title');
    }
  }

  const isBlocked = status.isError || loggingDisabled || tail.phase === 'disabled' || tail.phase === 'unsupported' || tail.phase === 'offline' || tail.phase === 'error';
  const isLoading = !isBlocked && tail.phase === 'pending' && parsed.length === 0;

  let blockedAlert: React.ReactNode = null;
  if (status.isError) {
    blockedAlert = (
      <LoadFailure
        className="logs-alert"
        title={statusErrorTitle}
        error={statusError ?? undefined}
        onRetry={() => void status.refetch()}
      />
    );
  } else if (loggingDisabled || tail.phase === 'disabled') {
    blockedAlert = (
      <Notice
        className="logs-alert"
        tone="warning"
        title={t('logs.disabled_title')}
        action={(
          <Button
            size="sm"
            icon={<ReloadOutlined />}
            onClick={() => {
              void status.refetch();
              tail.reload();
            }}
          >
            {t('logs.retry')}
          </Button>
        )}
      />
    );
  } else if (tail.phase === 'unsupported') {
    blockedAlert = <Notice className="logs-alert" tone="warning" title={t('logs.unsupported_title')} />;
  } else if (tail.phase === 'offline') {
    blockedAlert = <Notice className="logs-alert" tone="error" title={t('logs.offline_title')} />;
  } else if (tail.phase === 'error') {
    blockedAlert = <LoadFailure className="logs-alert" title={t('logs.error_title')} detail={tail.message} onRetry={tail.reload} />;
  }

  const isTail = tab === 'tail';

  return (
    <div ref={slotRef} className={styles['panel-host']}>
      {createPortal((
        <section
          ref={panelRef}
          tabIndex={-1}
          className={`${styles.panel}${isFullscreenActive ? ` ${styles['panel-fullscreen']}` : ''}`}
        >
          <Toolbar variant="ruled" className="logs-toolbar">
            {isTail && (
              <>
                <SearchInput
                  className="logs-search"
                  label={t('logs.search_placeholder')}
                  value={search}
                  onChange={setSearch}
                />
                <div className="logs-levels">
                  {LOG_LEVELS.map((level) => (
                    <button
                      key={level}
                      type="button"
                      aria-pressed={filters.levels.includes(level)}
                      className={`log-level-chip is-${level}${filters.levels.includes(level) ? ' is-active' : ''}`}
                      onClick={() => patchFilters({
                        levels: filters.levels.includes(level)
                          ? filters.levels.filter((item) => item !== level)
                          : [...filters.levels, level],
                      })}
                    >
                      {level}
                    </button>
                  ))}
                </div>
                <Button
                  icon={<FilterOutlined />}
                  className={styles['filter-toggle']}
                  aria-expanded={isFiltersOpen}
                  aria-controls="log-request-filters"
                  variant={isFiltersOpen || activeFilterCount > 0 ? 'active' : 'secondary'}
                  onClick={() => setIsFiltersOpen((isOpen) => !isOpen)}
                >
                  {activeFilterCount > 0 ? <>{t('logs.filters_active')}<Count size="small">{activeFilterCount}</Count></> : t('events.more_filters')}
                </Button>
              </>
            )}
            <div className={styles['toolbar-summary']}>
              {isTail && (
                <MetaLine className="logs-counts">
                  <b>{t('logs.counts', { shown: rows.length, total: parsed.length })}</b>
                  {tail.dropped > 0 ? <span className="text-warn">{t('logs.dropped', { n: tail.dropped })}</span> : ''}
                </MetaLine>
              )}
              <div className={styles['toolbar-actions']}>
                {isTail && (
                  <Tooltip title={tail.paused ? t('logs.resume') : t('logs.pause')}>
                    <Button
                      icon={tail.paused ? <PlayCircleOutlined /> : <PauseCircleOutlined />}
                      disabled={isBlocked}
                      onClick={() => tail.setPaused(!tail.paused)}
                      aria-label={tail.paused ? t('logs.resume') : t('logs.pause')}
                    />
                  </Tooltip>
                )}
                {isTail && (
                  <LogWrapButton isWrapped={isWrapped} onClick={() => patchFilters({ wrapLines: !isWrapped })} />
                )}
                <Tooltip title={isFullscreenActive ? t('logs.fullscreen_exit') : t('logs.fullscreen')}>
                  <Button
                    icon={isFullscreenActive ? <FullscreenExitOutlined /> : <FullscreenOutlined />}
                    aria-pressed={isFullscreenActive}
                    aria-label={isFullscreenActive ? t('logs.fullscreen_exit') : t('logs.fullscreen')}
                    onClick={() => setIsFullscreen(!isFullscreen)}
                  />
                </Tooltip>
                <RefreshButton label={t('logs.reload')} onRefresh={tail.reload} disabled={!isTail} />
                {/* Truncating the file is irreversible, so it asks first - in the same popover every
                    other destructive action in the console uses. */}
                <ConfirmAction
                  title={t('logs.clear_hint')}
                  confirmLabel={t('logs.clear_confirm')}
                  isDanger
                  isConfirming={truncate.isPending}
                  onConfirm={() => truncate.mutate()}
                  tooltip={t('logs.clear')}
                >
                  <Button icon={<ClearOutlined />} aria-label={t('logs.clear')} />
                </ConfirmAction>
              </div>
            </div>
          </Toolbar>

          {isTail && isFiltersOpen && (
            <div id="log-request-filters" className={styles.filters}>
              <div className={styles['filter-field']}>
                <span className={styles['filter-label']}>{t('logs.status_filter')}</span>
                <Segmented
                  size="sm"
                  value={filters.statusClass}
                  options={LOG_STATUS_CLASSES.map((value) => ({
                    value,
                    label: value === 'all' ? t('logs.status_all') : STATUS_CLASS_LABELS[value],
                  }))}
                  onChange={(value) => patchFilters({ statusClass: value as LogStatusClass })}
                />
              </div>
              <div className={styles['filter-field']}>
                <span className={styles['filter-label']}>{t('logs.method_filter')}</span>
                {offeredMethods.length > 0 ? (
                  <div className="logs-levels" role="group" aria-label={t('logs.method_filter')}>
                    {offeredMethods.map((method) => {
                      const isActive = filters.methods.includes(method);
                      return (
                        <button
                          key={method}
                          type="button"
                          aria-pressed={isActive}
                          className={`log-level-chip${isActive ? ' is-active' : ''}`}
                          onClick={() => patchFilters({
                            methods: isActive
                              ? filters.methods.filter((item) => item !== method)
                              : LOG_METHODS.filter((item) => item === method || filters.methods.includes(item)),
                          })}
                        >
                          {method}
                          <Count className={styles['method-count']}>{facets.methods[method] ?? 0}</Count>
                        </button>
                      );
                    })}
                  </div>
                ) : <span className={styles['filter-empty']}>{t('logs.no_requests')}</span>}
              </div>
              <div className={`${styles['filter-field']} ${styles['filter-field-wide']}`}>
                <span className={styles['filter-label']}>{t('logs.path_filter')}</span>
                {facets.paths.length > 0 ? (
                  <SearchSelect
                    mode="multiple"
                    allowClear
                    maxTagCount="responsive"
                    maxCount={MAX_LOG_PATH_FILTERS}
                    className={styles['path-select']}
                    popupMatchSelectWidth={false}
                    placeholder={t('logs.path_filter')}
                    label={t('logs.path_filter')}
                    value={filters.paths}
                    onChange={(paths: string[]) => patchFilters({ paths })}
                    options={facets.paths.map((option) => ({ value: option.path, count: option.count }))}
                    optionRender={(option) => (
                      <span className={styles['path-option']}>
                        <span className={styles['path-option-name']}>{option.value}</span>
                        <Count className={styles['path-option-count']}>{option.data.count}</Count>
                      </span>
                    )}
                  />
                ) : <span className={styles['filter-empty']}>{t('logs.no_requests')}</span>}
              </div>
              <Checkbox
                className={styles['filter-check']}
                checked={filters.hideManagement}
                onCheckedChange={(checked) => patchFilters({ hideManagement: checked })}
              >
                {t('logs.hide_management')}
              </Checkbox>
              {activeFilterCount > 0 && (
                <Button
                  variant="link"
                  size="sm"
                  className={styles['filter-clear']}
                  onClick={() => patchFilters({ statusClass: 'all', methods: [], paths: [] })}
                >
                  {t('logs.filters_clear')}
                </Button>
              )}
            </div>
          )}

          <DeclarativeTabs
            size="sm"
            activeKey={tab}
            onChange={(key) => setTab(key as 'tail' | 'errors')}
            items={[
              {
                key: 'tail',
                label: t('logs.tab_tail'),
                children: (
                  <div className="logs-tail">
                    {blockedAlert}
                    {!isBlocked && (
                      <LogList
                        items={rows}
                        itemKey={(parts) => parts.key}
                        isLoading={isLoading}
                        isWrapped={isWrapped}
                        emptyText={parsed.length > 0 ? t('logs.filter_empty') : t('logs.tail_empty')}
                        renderItem={(parts) => <CpaLogLine parts={parts} onViewRequest={viewRequest} />}
                        formatDetail={(parts) => parts.raw}
                        copyLabel={t('logs.copy_line')}
                      />
                    )}
                  </div>
                ),
              },
              {
                key: 'errors',
                label: t('logs.tab_errors'),
                children: <div className="log-files"><ErrorLogFiles onView={(file) => setViewerTarget({ kind: 'file', file })} /></div>,
              },
            ]}
          />
        </section>
      ), panelHost)}
      {isRouteActive && (
        <LogFileViewer target={viewerTarget} onClose={() => setViewerTarget(null)} />
      )}
    </div>
  );
};
