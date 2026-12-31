import React from 'react';
import { recordPager } from '@/shared/components/common/DrawerPager';
import { Meter } from '@/shared/components/common/Meter';
import { Panel } from '@/shared/components/common/Panel';
import { ResponsiveSegmented } from '@/shared/components/common/ResponsiveSegmented';
import { SectionHeading } from '@/shared/components/common/SectionHeading';
import { LoadFailure } from '@/shared/components/feedback';
import { DownOutlined, RightOutlined } from '@/shared/components/icons';
import { CredentialMark } from '@/shared/components/LobeIcon';
import { Button } from '@/shared/components/ui/button';
import { usePluginMultiPortalKeys, usePluginOAuthLogos, usePluginOAuthTitles } from '@/shared/hooks/usePluginOAuthLogos';
import { useT } from '@/shared/i18n';
import { credentialBrandIdentity } from '@/shared/types/credentialIdentity';
import { useDisplayCurrency } from '@/shared/types/CurrencyDisplayContext';
import { providerDisplayName } from '@/shared/types/providerMetadata';
import type { QuotaLedgerFleetItem, QuotaLedgerFleetResponse } from '@/shared/types/quota';
import { LazyQuotaLedgerDrawer } from '../../quota/LazyQuotaLedgerDrawer';
import { quotaPlanLabel } from '../../quota/quotaFormat';
import { cycleValues, familyName, filterFleetItems, fleetPeriods, fleetWindow, ledgerPercent, partitionFleet } from '../../quota/quotaLedger';
import { knownStandardAllowanceFamily } from '../../quota/quotaWindowNaming';
import styles from './UnusedQuotaPanel.module.css';

interface UnusedQuotaPanelProps {
  data?: QuotaLedgerFleetResponse;
  error: unknown;
  onRetry: () => void;
  limit: number;
  providers: readonly string[];
  credentials: readonly string[];
  isRouteActive: boolean;
}

function recordKey(item: QuotaLedgerFleetItem) {
  return JSON.stringify(['quota', item.auth_index, item.window_id]);
}

function displayName(item: QuotaLedgerFleetItem) {
  return item.display_name || item.account_label || item.auth_index;
}

export function UnusedQuotaPanel({ data, error, onRetry, limit, providers, credentials, isRouteActive }: UnusedQuotaPanelProps) {
  const t = useT();
  const [period, setPeriod] = React.useState<string>();
  const items = filterFleetItems(data?.items ?? [], providers, credentials);
  const { options, preferred } = fleetPeriods(items, t);
  const active = options.find((option) => option.value === period) ?? preferred;
  if (!active && !error) return null;
  return (
    <Panel className={styles.panel} data-testid="insights-unused-quota">
      <SectionHeading title={t('quota.fleet_title')} hint={t('quota.fleet_hint')} description={t('quota.fleet_orientation')}
        extra={options.length > 1 ? (
          <ResponsiveSegmented size="sm" aria-label={t('quota.capacity_window_switch')} value={active.value}
            options={options.map(({ value, label }) => ({ value, label }))} onChange={setPeriod} />
        ) : active && <span className={styles.period}>{active.label}</span>} />
      {Boolean(error) && <LoadFailure title={t('quota.fleet_error')} tone="warning" error={error} onRetry={onRetry} />}
      {active && <WindowRanking key={active.value} items={active.items} all={items} limit={limit} isRouteActive={isRouteActive} />}
    </Panel>
  );
}

function WindowRanking({ items, all, limit, isRouteActive }: {
  items: QuotaLedgerFleetItem[]; all: QuotaLedgerFleetItem[]; limit: number; isRouteActive: boolean;
}) {
  const t = useT();
  const { currency } = useDisplayCurrency();
  const pluginLogos = usePluginOAuthLogos();
  const pluginTitles = usePluginOAuthTitles();
  const multiPortalKeys = usePluginMultiPortalKeys();
  const [expanded, setExpanded] = React.useState(false);
  const [showOther, setShowOther] = React.useState(false);
  const [target, setTarget] = React.useState<QuotaLedgerFleetItem>();
  const [isClosing, setClosing] = React.useState(false);
  React.useEffect(() => {
    if (!isRouteActive) {
      setTarget(undefined);
      setClosing(false);
    }
  }, [isRouteActive]);
  const { comparable, other } = partitionFleet(items, t);
  const shown = expanded ? comparable : comparable.slice(0, limit);
  const visible = showOther ? shown.concat(other.map(({ item }) => item)) : shown;
  const brand = (item: QuotaLedgerFleetItem) => credentialBrandIdentity(item.provider, { oauth_provider: item.oauth_provider }, multiPortalKeys);
  const mark = (item: QuotaLedgerFleetItem, size: number) => <CredentialMark credential={brand(item)} pluginLogos={pluginLogos} size={size} />;
  const row = (item: QuotaLedgerFleetItem, reason?: string) => {
    const cycle = item.latest_completed;
    const values = cycle && cycleValues(cycle, currency);
    const name = displayName(item);
    const window = fleetWindow(item);
    const qualifier = window.scope === 'standard' ? knownStandardAllowanceFamily(window, t) : familyName(window, t);
    const key = recordKey(item);
    return (
      <button type="button" key={key} data-record={key} className={styles.row} onClick={() => setTarget(item)}>
        <span className={styles.credential}>
          {mark(item, 18)}
          <span className="truncate" data-tip={name} data-tip-overflow="">{name}</span>
          {qualifier && <span className={styles.qualifier} data-tip={qualifier} data-tip-overflow="">{qualifier}</span>}
        </span>
        {reason ? <span className={styles.reason}>{reason}<RightOutlined className={styles.arrow} /></span> : cycle && values && (
          <>
            <span className={styles.used}><span className="sr-only">{t('quota.ledger_used_value')} </span><bdi dir="ltr">{values.used}</bdi></span>
            <span className={styles.share}>
              <Meter value={cycle.unused_percent} />
              <span className="sr-only">{t('quota.fleet_share')}</span><bdi dir="ltr">{ledgerPercent(cycle.unused_percent)}</bdi>
            </span>
            <span className={styles.amount}>
              <span className="sr-only">{t('quota.ledger_unused_value')}</span><bdi dir="ltr">{values.unused}</bdi><RightOutlined className={styles.arrow} />
            </span>
          </>
        )}
      </button>
    );
  };
  return (
    <div className={styles.ranking}>
      {shown.length > 0 && (
        <>
          <div className={styles.columns} aria-hidden="true">
            <span>{t('insights.dim.credential')}</span><span>{t('quota.ledger_used_value')}</span>
            <span>{t('quota.fleet_share')}</span><span>{t('quota.ledger_unused_value')}</span>
          </div>
          <div className={styles.rows}>{shown.map((item) => row(item))}</div>
          {comparable.length > limit && <Button size="sm" variant="ghost" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
            {expanded ? t('insights.show_less') : t('insights.show_all', { n: comparable.length })}
          </Button>}
        </>
      )}
      {other.length > 0 && (
        <div>
          <Button variant="ghost" size="sm" aria-expanded={showOther} icon={<DownOutlined className={showOther ? styles.up : undefined} />}
            onClick={() => setShowOther(!showOther)}>{t('quota.fleet_other', { n: other.length })}</Button>
          {showOther && <div className={styles.rows}>{other.map(({ item, reason }) => row(item, reason))}</div>}
        </div>
      )}
      {target && (
        <LazyQuotaLedgerDrawer open={!isClosing && isRouteActive} onClose={() => setClosing(true)}
          afterOpenChange={(open) => { if (!open) { setTarget(undefined); setClosing(false); } }}
          onLoadError={() => { setTarget(undefined); setClosing(false); }}
          owner={{ authIndex: target.auth_index, credentialName: displayName(target), mark: mark(target, 20) }}
          provider={providerDisplayName(brand(target).provider, pluginTitles)} plan={quotaPlanLabel({ plan_label: target.plan_label ?? '' }, t)}
          windows={all.filter((item) => item.auth_index === target.auth_index).map(fleetWindow)}
          initialWindowId={target.window_id} initialCycleResetAtMs={target.latest_completed?.reset_at_ms}
          record={recordKey(target)} pager={recordPager(visible.map(recordKey), recordKey(target), (key) => setTarget(visible.find((item) => recordKey(item) === key)))} />
      )}
    </div>
  );
}
