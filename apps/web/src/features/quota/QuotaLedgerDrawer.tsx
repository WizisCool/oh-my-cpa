import React from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '@/shared/api/client';
import { QUERY_KEYS } from '@/shared/api/queryKeys';
import { AppDrawer, type AppDrawerProps } from '@/shared/components/common/AppDrawer';
import { BrandTile } from '@/shared/components/common/BrandTile';
import { EmptyState } from '@/shared/components/common/EmptyState';
import { InfoHint } from '@/shared/components/common/InfoHint';
import { MetaLine } from '@/shared/components/common/MetaLine';
import { Meter } from '@/shared/components/common/Meter';
import { ResponsiveSegmented } from '@/shared/components/common/ResponsiveSegmented';
import { SectionHeading } from '@/shared/components/common/SectionHeading';
import { StatusLabel } from '@/shared/components/common/StatusLabel';
import { ToolButton } from '@/shared/components/common/ToolButton';
import { Tooltip } from '@/shared/components/common/Tooltip';
import { LoadFailure } from '@/shared/components/feedback';
import { BookOpenOutlined, ClockCircleOutlined, DownOutlined, LeftOutlined, RightOutlined } from '@/shared/components/icons';
import { Button } from '@/shared/components/ui/button';
import { Select } from '@/shared/components/ui/select';
import { useT } from '@/shared/i18n';
import { useDisplayCurrency } from '@/shared/types/CurrencyDisplayContext';
import type { QuotaCycleInterval, QuotaCycleLedgerEntry, QuotaCycleUnitValue, QuotaWindow } from '@/shared/types/quota';
import { formatTokens, formatTokensFull } from '@/shared/types/tokenDisplay';
import { useTokenDisplayStyle } from '@/shared/types/tokenDisplayContext';
import dayjs from '@/shared/utils/time';
import { useTimeZone } from '@/shared/utils/TimeZoneProvider';
import type { QuotaCapacityOwner } from './QuotaCapacityButton';
import { QuotaIntervalChart } from './QuotaIntervalChart';
import { formatShortDateTime } from './quotaFormat';
import { cycleEvidence, cycleValues, familyName, formatLedgerMoney, intervalEvidence, ledgerFamilies, ledgerPercent, recordedValue } from './quotaLedger';
import { quotaDetailWindowName } from './quotaWindowNaming';
import { quotaWindowGroupKey, siblingCapacityWindows } from './quotaWindowSelection';
import styles from './QuotaLedgerDrawer.module.css';

export interface QuotaLedgerDrawerProps extends Pick<AppDrawerProps, 'pager' | 'record' | 'afterOpenChange'> {
  open: boolean;
  onClose: () => void;
  owner: QuotaCapacityOwner;
  provider: string;
  plan?: string;
  windows: readonly QuotaWindow[];
  initialWindowId?: string;
}

export default function QuotaLedgerDrawer(props: QuotaLedgerDrawerProps) {
  const t = useT();
  const { open, onClose, afterOpenChange, owner, provider, plan, pager, record } = props;
  return (
    <AppDrawer width="wide" widthKey="quota_ledger" open={open} onClose={onClose} afterOpenChange={afterOpenChange}
      pager={pager} record={record} data-testid="quota-ledger-drawer"
      title={(
        <span className={styles.head}>
          {owner.mark && <BrandTile size={36} aria-hidden>{owner.mark}</BrandTile>}
          <span className={styles.identity}>
            <span className="truncate" data-tip={owner.credentialName} data-tip-overflow="">{owner.credentialName}</span>
            <MetaLine className={styles['head-meta']}>
              <span className={styles['ledger-label']}><BookOpenOutlined />{t('quota.ledger_title')}</span>
              {!plan?.toLowerCase().startsWith(provider.toLowerCase()) && provider}
              {plan}
            </MetaLine>
          </span>
        </span>
      )}>
      <LedgerBody key={JSON.stringify([owner.authIndex, props.initialWindowId])} {...props} />
    </AppDrawer>
  );
}

function LedgerBody({ owner, windows, initialWindowId }: QuotaLedgerDrawerProps) {
  const t = useT();
  useTimeZone();
  const groups = ledgerFamilies(windows);
  const [windowId, setWindowId] = React.useState(initialWindowId);
  const active = windows.find((window) => window.id === windowId) ?? groups.values().next().value?.[0];
  if (!active) return <EmptyState title={t('quota.ledger_empty')} />;
  const siblings = siblingCapacityWindows(active, windows);
  const groupKey = quotaWindowGroupKey(active);
  const name = (window: QuotaWindow) => {
    // A separate family picker already names the model or code-review allowance.
    const hasFamilyLabel = groups.size > 1 && (window.scope === 'model' || window.scope === 'code_review');
    return quotaDetailWindowName(hasFamilyLabel ? { ...window, scope: 'standard' } : window, t, siblings);
  };
  return (
    <div className={styles.ledger}>
      <div className={styles.toolbar}>
        {groups.size > 1 && (
          <Select size="sm" className={styles.family} aria-label={t('quota.ledger_family')} value={groupKey}
            options={[...groups].map(([value, family]) => ({ value, label: familyName(family[0], t) }))}
            onChange={(key) => {
              const family = groups.get(key)!;
              setWindowId((family.find((w) => w.period_hours && w.period_hours === active.period_hours) ?? family[0]).id);
            }} />
        )}
        {groups.size === 1 && active.scope === 'group' && <span>{familyName(active, t)}</span>}
        {siblings.length === 1 ? <span>{name(active)}</span> : (
          <ResponsiveSegmented size="sm" className="max-w-full" aria-label={t('quota.capacity_window_switch')} value={active.id}
            options={siblings.map((window) => ({ value: window.id, label: name(window) }))} onChange={setWindowId} />
        )}
      </div>
      <WindowHistory key={active.id} authIndex={owner.authIndex} windowId={active.id} />
    </div>
  );
}

function WindowHistory({ authIndex, windowId }: { authIndex: string; windowId: string }) {
  const t = useT();
  const { currency } = useDisplayCurrency();
  const [reset, setReset] = React.useState<number>();
  const inspector = React.useRef<HTMLDivElement>(null);
  const history = useQuery({
    queryKey: [...QUERY_KEYS.quotaCapacity, authIndex, windowId],
    queryFn: () => api.getQuotaCapacityHistory(authIndex, windowId),
    staleTime: 30_000,
    meta: { silent: true },
  });
  const cycles = [...(history.data?.cycles ?? [])].sort((a, b) => b.reset_at_ms - a.reset_at_ms);
  // Follow the latest cycle until the reader explicitly picks a past one.
  const index = reset == null ? 0 : Math.max(0, cycles.findIndex((cycle) => cycle.reset_at_ms === reset));
  const selectCycle = (at: number) => setReset(at === 0 ? undefined : cycles[at].reset_at_ms);
  const selected = cycles[index];
  const activeStatus = <StatusLabel tone="accent" size="small">{t('quota.ledger_active')}</StatusLabel>;
  return (
    <>
      {history.isError && <LoadFailure title={t('quota.capacity_reason_history_unavailable')} error={history.error}
        tone="warning" onRetry={() => void history.refetch()} />}
      {history.isLoading && <span role="status">{t('common.loading')}</span>}
      {history.data && !selected && <EmptyState size="compact" title={t('quota.ledger_empty')} />}
      {selected && (
        <div ref={inspector} className={styles.inspector} tabIndex={-1} data-cycle-reset={selected.reset_at_ms}>
          <div className={styles['cycle-head']}>
            <div className={styles.period} aria-live="polite">
              <h3><bdi dir="ltr">{timeSpan(selected.from_ms, selected.reset_at_ms)}</bdi></h3>
              {selected.is_current ? activeStatus : (
                <StatusLabel tone="neutral" size="small">{t('quota.subscription_completed')}</StatusLabel>
              )}
            </div>
            {cycles.length > 1 && (
              <div className={styles.navigation}>
                {cycles[0].is_current && index > 0 && (
                  <ToolButton variant="ghost" size="sm" label={t('quota.ledger_back_to_current')} icon={<ClockCircleOutlined />}
                    onClick={() => selectCycle(0)} />
                )}
                <ToolButton variant="ghost" size="sm" label={t('quota.ledger_older')} icon={<LeftOutlined />}
                  disabled={index === cycles.length - 1} onClick={() => selectCycle(index + 1)} />
                <ToolButton variant="ghost" size="sm" label={t('quota.ledger_newer')} icon={<RightOutlined />}
                  disabled={index === 0} onClick={() => selectCycle(index - 1)} />
              </div>
            )}
          </div>
          <CycleInspector cycle={selected} />
        </div>
      )}
      {cycles.length > 1 && (
        <section className={styles.history}>
          <SectionHeading title={t('quota.ledger_history')} count={cycles.length} />
          <div className={styles.columns} aria-hidden="true">
            <span>{t('quota.ledger_end')}</span><span>{t('quota.ledger_used')}</span>
            <span>{t('quota.ledger_per')}</span><span>{t('quota.ledger_used_value')}</span><span>{t('quota.ledger_unused_value')}</span>
          </div>
          {cycles.map((cycle, at) => {
            const values = cycleValues(cycle, currency);
            return (
              <button key={cycle.reset_at_ms} type="button" className={styles.row} aria-pressed={cycle === selected}
                onClick={() => {
                  selectCycle(at);
                  inspector.current?.focus({ preventScroll: true });
                  inspector.current?.scrollIntoView?.({ block: 'start' });
                }}>
                <span className={styles.date}>
                  <span className="sr-only">{t('quota.ledger_end')}</span>
                  <bdi dir="ltr">{dayjs(cycle.reset_at_ms).format('YYYY/MM/DD HH:mm')}</bdi>
                  {cycle.is_current && activeStatus}
                </span>
                <span className={styles.share}>
                  <Meter value={cycle.used_percent} color={cycle === selected ? 'var(--accent)' : undefined} />
                  <span className="sr-only">{t('quota.ledger_used')}</span><bdi dir="ltr">{ledgerPercent(cycle.used_percent)}</bdi>
                </span>
                <span><span className="sr-only">{t('quota.ledger_per')}</span><bdi dir="ltr">{values.per}</bdi></span>
                <span><span className="sr-only">{t('quota.ledger_used_value')}</span><bdi dir="ltr">{values.used}</bdi></span>
                <span><span className="sr-only">{t('quota.ledger_unused_value')}</span>{cycle.is_current ? t('quota.ledger_pending') : <bdi dir="ltr">{values.unused}</bdi>}</span>
              </button>
            );
          })}
        </section>
      )}
    </>
  );
}

function Reading({ label, value, units, hint }: {
  label: string; value: React.ReactNode; units?: QuotaCycleUnitValue; hint?: string;
}) {
  const t = useT();
  return (
    <div className={styles.reading}>
      <dt>
        {label}
        {hint && <InfoHint content={hint} target={label} />}
      </dt>
      <dd>{units ? (
        <Tooltip isTapReadable card={{ heading: label, rows: [
          { label: t('quota.capacity_requests'), value: units.requests.toLocaleString(undefined, { maximumFractionDigits: 2 }) },
          { label: t('quota.capacity_tokens_label'), value: formatTokensFull(units.tokens) },
        ] }}><bdi dir="ltr" tabIndex={0}>{value}</bdi></Tooltip>
      ) : value}</dd>
    </div>
  );
}

function timeSpan(start: number | undefined, end: number) {
  if (!start || start === end) return formatShortDateTime(end);
  const last = dayjs(start).isSame(dayjs(end), 'day') ? dayjs(end).format('HH:mm') : formatShortDateTime(end);
  return `${formatShortDateTime(start)} – ${last}`;
}

function CycleInspector({ cycle }: { cycle: QuotaCycleLedgerEntry }) {
  const t = useT();
  const { currency } = useDisplayCurrency();
  const { style } = useTokenDisplayStyle();
  const values = cycleValues(cycle, currency);
  const evidence = cycleEvidence(cycle, t);
  const hasUsage = !cycle.uncertainty_reasons?.includes('usage_unavailable');
  const tokens = hasUsage ? formatTokens(cycle.usage.tokens, style) : '—';
  const exactTokens = hasUsage ? formatTokensFull(cycle.usage.tokens) : undefined;
  const intervals = cycle.intervals ?? [];
  return (
    <div className={styles.content}>
      <div className={styles.balance}>
        <span>{t('quota.ledger_used')} <bdi dir="ltr">{ledgerPercent(cycle.used_percent)}</bdi></span>
        <span>{t(cycle.is_current ? 'quota.ledger_remaining' : 'quota.ledger_unused')} <bdi dir="ltr">{ledgerPercent(cycle.unused_percent)}</bdi></span>
      </div>
      <Meter size="thick" value={cycle.used_percent} color="var(--accent)" />
      <dl className={styles.metrics}>
        <Reading label={t('quota.capacity_requests')} value={hasUsage ? formatTokensFull(cycle.usage.requests) : '—'} />
        <Reading label={t('quota.capacity_tokens_label')} value={exactTokens && tokens !== exactTokens ? (
          <bdi dir="ltr" tabIndex={0} data-tip={exactTokens}>{tokens}</bdi>
        ) : tokens} />
        <Reading label={t('quota.ledger_used_value')} value={values.used} />
        <Reading label={t('quota.ledger_per')} value={values.per} units={cycle.per_percent} hint={t('quota.ledger_hint')} />
        <Reading label={t('quota.ledger_full')} value={values.full} units={cycle.full_value} />
        <Reading label={t('quota.ledger_unused_value')} value={cycle.is_current ? t('quota.ledger_pending') : values.unused}
          units={cycle.is_current ? undefined : cycle.wasted} hint={cycle.is_current ? t('quota.ledger_settles') : undefined} />
      </dl>
      {evidence.length > 0 && <MetaLine className={styles.evidence}>{evidence}</MetaLine>}
      <div className={styles.observations}>
        <QuotaIntervalChart intervals={intervals} />
        <div className={styles['observation-foot']}>
          {intervals.length > 0 && <IntervalDetails key={cycle.reset_at_ms} intervals={intervals} />}
          <MetaLine>
            {t('quota.ledger_samples', { n: cycle.sample_count })}
            {cycle.last_observed_at_ms > 0 && (
              <span>{t('quota.ledger_observed')} <bdi dir="ltr">{timeSpan(cycle.first_observed_at_ms, cycle.last_observed_at_ms)}</bdi></span>
            )}
          </MetaLine>
        </div>
      </div>
    </div>
  );
}

function IntervalDetails({ intervals }: { intervals: readonly QuotaCycleInterval[] }) {
  const t = useT();
  const { currency } = useDisplayCurrency();
  const { style } = useTokenDisplayStyle();
  const [isExpanded, setExpanded] = React.useState(false);
  const headers = [t('quota.ledger_range'), t('quota.ledger_observed'), t('quota.capacity_requests'),
    t('quota.capacity_tokens_label'), t('quota.ledger_api_value'), t('quota.ledger_per')];
  return (
    <>
      <Button variant="ghost" size="sm" aria-expanded={isExpanded} onClick={() => setExpanded(!isExpanded)}
        icon={<DownOutlined className={isExpanded ? styles.up : undefined} />}>
        {t('quota.ledger_intervals', { n: intervals.length })}
      </Button>
      {isExpanded && (
        <div className={styles['table-scroll']} tabIndex={0} role="region" aria-label={t('quota.ledger_breakdown')}>
          <table className={styles.intervals} aria-label={t('quota.ledger_breakdown')}>
            <thead><tr>{headers.map((header) => <th scope="col" key={header}>{header}</th>)}</tr></thead>
            <tbody>{intervals.map((interval, index) => {
              const notes = intervalEvidence(interval, t);
              // A jump may carry recorded requests but no tokens. Keep those facts without assigning a rate.
              const hasUsage = !interval.is_mid_cycle_reset && (interval.requests > 0 || interval.tokens > 0);
              const fields = [
                timeSpan(interval.from_ms, interval.to_ms),
                hasUsage ? formatTokensFull(interval.requests) : '—',
                hasUsage ? formatTokens(interval.tokens, style) : '—',
                hasUsage && interval.requests > 0 ? recordedValue(interval, currency) : '—',
                hasUsage && !interval.is_unattributed ? formatLedgerMoney(interval.per_percent?.cost_nanos, currency, true) : '—',
              ];
              return (
                <tr key={index}>
                  <th scope="row">
                    <bdi dir="ltr">{ledgerPercent(interval.from_percent)} – {ledgerPercent(interval.to_percent)}</bdi>
                    {notes.length > 0 && <MetaLine>{notes}</MetaLine>}
                  </th>
                  {fields.map((value, i) => <td key={headers[i + 1]} data-label={headers[i + 1]}><bdi dir="ltr">{value}</bdi></td>)}
                </tr>
              );
            })}</tbody>
          </table>
        </div>
      )}
    </>
  );
}
