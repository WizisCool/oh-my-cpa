import React from 'react';
import { cn } from '@/shared/lib/utils';
import { CredentialMark } from '../../shared/components/LobeIcon';
import { AppModal } from '../../shared/components/common/AppModal';
import { ReorderHandle, RowReorder, useReorderRow } from '../../shared/components/common/RowReorder';
import { SearchInput } from '../../shared/components/common/SearchInput';
import { ToolButton } from '../../shared/components/common/ToolButton';
import { AppstoreOutlined, PlusOutlined, ListOutlined } from '../../shared/components/icons';
import { DropdownCaret } from '@/shared/components/ui/dropdown-caret';
import { Button } from '@/shared/components/ui/button';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import { useT, type TFunc } from '../../shared/i18n';
import { joinPhrases } from '../../shared/utils/format';
import type { PluginOAuthLogos } from '../../shared/types/pluginOAuthProviders';
import { providerDisplayName } from '../../shared/types/providerMetadata';
import type { DropSide } from '../../shared/types/displayOrder';
import type { ProviderSummary } from './fleetPresentation';
import styles from './ProviderStrip.module.css';

/** Past this many providers the list gains a field to find one by name. */
const SEARCHABLE_FROM = 8;

/**
 * What a provider's dot stands for: credentials whose own health needs a hand, credentials whose
 * warmup needs a look, or both. Empty when there is nothing to flag.
 */
function attentionLabel(t: TFunc, attention: number, warmupAttention: number): string {
  return joinPhrases(t, [
    attention > 0 && t('omc.fleet_attention_n', { n: attention }),
    warmupAttention > 0 && t('warmup.attention_n', { n: warmupAttention }),
  ]);
}

/** The dot on a provider's mark, when any of its credentials or their warmup need a look. */
function AttentionMark({ attention, warmupAttention, hasTip = true }: { attention: number; warmupAttention: number; hasTip?: boolean }) {
  const t = useT();
  const label = attentionLabel(t, attention, warmupAttention);
  if (!label) return null;
  return <span className={styles.attention} role="img" aria-label={label} data-tip={hasTip ? label : undefined} data-testid="oauth-provider-attention" />;
}

export interface ProviderStripProps {
  summaries: readonly ProviderSummary[];
  /** Every credential, and how many of them need a hand, for the "All" entry. */
  total: number;
  attention: number;
  /** How many credentials' enabled warmup last failed or ended unknown, for the "All" entry. */
  warmupAttention?: number;
  active: string;
  onChange: (provider: string) => void;
  onConnect: () => void;
  pluginLogos?: PluginOAuthLogos;
  pluginTitles?: ReadonlyMap<string, string>;
  reorder: {
    isEnabled: boolean;
    onMove: (key: string, target: string, side: DropSide) => void;
    onStep: (key: string, direction: -1 | 1) => void;
  };
  /** Suppresses opening the provider-picker modal while a page-level overlay is active/loading. */
  isOverlayBlocked?: boolean;
  /** Disables switching provider scope while the initial view preferences are still loading. */
  isSelectionDisabled?: boolean;
}

/**
 * The providers as one row of tabs over the credentials: the workspace's scope, taking a line rather
 * than a column so the tables keep the page's whole width.
 *
 * Each tab carries the provider's count and, when any of its credentials or their warmup needs a
 * hand, a dot that says how many of each. A row that outgrows the width scrolls; the button at its
 * end opens every provider as a list, where one is found by name, providers are arranged, and
 * another account is connected. That arrangement is the order the tabs and the credential groups
 * follow.
 */
export function ProviderStrip(props: ProviderStripProps) {
  const t = useT();
  const {
    summaries,
    total,
    attention,
    warmupAttention = 0,
    active,
    onChange,
    pluginLogos,
    pluginTitles,
    isOverlayBlocked = false,
    isSelectionDisabled = false,
  } = props;
  const [isOpen, setIsOpen] = React.useState(false);
  React.useEffect(() => {
    if (isOverlayBlocked && isOpen) setIsOpen(false);
  }, [isOverlayBlocked, isOpen]);
  const isPhone = useIsPhoneViewport();
  const scroller = React.useRef<HTMLDivElement>(null);
  // The tab in scope is kept in view, whichever way the scope changed.
  React.useEffect(() => {
    const tab = scroller.current?.querySelector<HTMLElement>('[aria-current="true"]');
    tab?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' });
  }, [active]);
  const tab = (provider: string, mark: React.ReactNode, name: string, count: number, needs: number, warmupNeeds: number, testId: string) => (
    <button
      key={provider}
      type="button"
      className={cn(styles.tab, active === provider && styles['tab-active'])}
      aria-current={active === provider ? 'true' : undefined}
      disabled={isSelectionDisabled}
      onClick={() => onChange(provider)}
      data-testid={testId}
    >
      {/* A provider that needs a look carries a dot on its mark; the count is in its name, so the
          tab reads one figure, its total. */}
      <span className={styles['tab-mark']}>
        {mark}
        <AttentionMark attention={needs} warmupAttention={warmupNeeds} />
      </span>
      <span className={cn(styles['tab-name'], 'glyph-label is-clipped')}>{name}</span>
      <span className={cn(styles['tab-count'], 'glyph-label')}>{count}</span>
    </button>
  );
  const activeSummary = summaries.find((summary) => summary.provider === active);
  // A provider whose last credential went stays in scope, named and at zero, rather than reading as all.
  const isAll = active === 'all';
  const scopeAttention = isAll ? attention : (activeSummary?.attention ?? 0);
  const scopeWarmupAttention = isAll ? warmupAttention : (activeSummary?.warmupAttention ?? 0);
  const list = (
    <AppModal open={isOpen && !isOverlayBlocked} title={t('omc.fleet_providers')} size="small" footer={null} destroyOnHidden onCancel={() => setIsOpen(false)}>
      <ProviderList
        {...props}
        onChange={(provider) => {
          onChange(provider);
          setIsOpen(false);
        }}
        onConnect={() => {
          setIsOpen(false);
          props.onConnect();
        }}
      />
    </AppModal>
  );
  // A phone has no room for a row of tabs, and a row that slides sideways under the thumb fights the
  // page's own scroll. The scope is one control there instead: what is in scope, and a tap to change it.
  if (isPhone) {
    return (
      <nav className={styles.strip} aria-label={t('omc.fleet_providers')}>
        <Button
          className={styles.scope}
          disabled={isSelectionDisabled}
          onClick={() => { if (!isOverlayBlocked) setIsOpen(true); }}
          aria-haspopup="dialog"
          data-testid="oauth-provider-switcher"
          icon={(
            <span className={styles['tab-mark']}>
              {isAll
                ? <AppstoreOutlined aria-hidden />
                : <CredentialMark credential={{ provider: active }} pluginLogos={pluginLogos} size={16} />}
              <AttentionMark attention={scopeAttention} warmupAttention={scopeWarmupAttention} hasTip={false} />
            </span>
          )}
        >
          <span className={cn(styles['scope-name'], 'glyph-label is-clipped')}>
            {isAll ? t('omc.fleet_all_accounts') : providerDisplayName(active, pluginTitles)}
          </span>
          <span className={cn(styles['tab-count'], 'glyph-label')}>{isAll ? total : (activeSummary?.total ?? 0)}</span>
          <span className={styles['scope-caret']}><DropdownCaret /></span>
        </Button>
        {list}
      </nav>
    );
  }
  return (
    <nav className={styles.strip} aria-label={t('omc.fleet_providers')}>
      <div ref={scroller} className={cn(styles.tabs, 'scroll-fade-x')}>
        {tab('all', <AppstoreOutlined aria-hidden />, t('omc.fleet_all_accounts'), total, attention, warmupAttention, 'oauth-provider-all')}
        {summaries.map((summary) => tab(
          summary.provider,
          <CredentialMark credential={{ provider: summary.provider }} pluginLogos={pluginLogos} size={16} />,
          providerDisplayName(summary.provider, pluginTitles),
          summary.total,
          summary.attention,
          summary.warmupAttention,
          `oauth-provider-${summary.provider}`,
        ))}
      </div>
      <ToolButton
        icon={<ListOutlined />}
        label={t('omc.fleet_providers')}
        onClick={() => setIsOpen(true)}
        aria-haspopup="dialog"
        data-testid="oauth-provider-switcher"
      />
      {list}
    </nav>
  );
}

/** Every provider as a list: find one by name, arrange them, or connect another account. */
function ProviderList({
  summaries, total, attention, warmupAttention = 0, active, onChange, onConnect, pluginLogos, pluginTitles, reorder, isSelectionDisabled = false,
}: ProviderStripProps) {
  const t = useT();
  const [query, setQuery] = React.useState('');
  const needle = query.trim().toLowerCase();
  const named = summaries.map((summary) => ({ ...summary, name: providerDisplayName(summary.provider, pluginTitles) }));
  const shown = needle
    ? named.filter((entry) => entry.name.toLowerCase().includes(needle) || entry.provider.includes(needle))
    : named;
  const keys = React.useMemo(() => shown.map((entry) => entry.provider), [shown]);
  // A search hides providers, and a drag among the ones left would move them past hidden ones.
  const canReorder = reorder.isEnabled && !needle && summaries.length > 1;
  return (
    <div className={styles.list}>
      {summaries.length >= SEARCHABLE_FROM && (
        <SearchInput className={styles.search} value={query} onChange={setQuery} label={t('omc.fleet_find_provider')} size="sm" />
      )}
      {!needle && (
        <RailItem
          isActive={active === 'all'}
          mark={<span className={styles['all-mark']}><AppstoreOutlined aria-hidden /></span>}
          name={t('omc.fleet_all_accounts')}
          total={total}
          attention={attention}
          warmupAttention={warmupAttention}
          disabled={isSelectionDisabled}
          onClick={() => onChange('all')}
        />
      )}
      <div className={styles.divider} role="presentation" />
      <RowReorder items={keys} isEnabled={canReorder} onMove={reorder.onMove} onStep={reorder.onStep}>
        {shown.map((entry) => (
          <SortableRailItem
            key={entry.provider}
            provider={entry.provider}
            isActive={active === entry.provider}
            mark={<CredentialMark credential={{ provider: entry.provider }} pluginLogos={pluginLogos} size={18} />}
            name={entry.name}
            total={entry.total}
            attention={entry.attention}
            warmupAttention={entry.warmupAttention}
            disabled={isSelectionDisabled}
            onClick={() => onChange(entry.provider)}
          />
        ))}
      </RowReorder>
      {needle && shown.length === 0 && <p className={styles.none}>{t('omc.fleet_no_provider')}</p>}
      <button type="button" className={styles.connect} onClick={onConnect}>
        <PlusOutlined aria-hidden />
        <span className="glyph-label">{t('omc.fleet_connect_provider')}</span>
      </button>
    </div>
  );
}

interface RailItemProps {
  isActive: boolean;
  mark: React.ReactNode;
  name: string;
  total: number;
  attention: number;
  warmupAttention: number;
  disabled?: boolean;
  onClick: () => void;
}

function RailItem({ isActive, mark, name, total, attention, warmupAttention, disabled = false, onClick, handle, rowProps }: RailItemProps & {
  handle?: React.ReactNode;
  rowProps?: ReturnType<typeof useReorderRow>['row'];
}) {
  return (
    <div {...rowProps} className={cn(styles.item, isActive && styles['item-active'])}>
      {handle}
      <button
        type="button"
        className={styles['item-button']}
        aria-current={isActive ? 'true' : undefined}
        disabled={disabled}
        onClick={onClick}
      >
        <span className={styles['item-mark']}>
          {mark}
          <AttentionMark attention={attention} warmupAttention={warmupAttention} />
        </span>
        <span className={cn(styles['item-name'], 'glyph-label is-clipped')} data-tip={name} data-tip-overflow="">{name}</span>
        <span className={cn(styles['item-count'], 'glyph-label')}>{total}</span>
      </button>
    </div>
  );
}

function SortableRailItem({ provider, ...props }: RailItemProps & { provider: string }) {
  const reorder = useReorderRow(provider);
  return (
    <RailItem
      {...props}
      rowProps={reorder.row}
      handle={<ReorderHandle {...reorder.handle} name={props.name} variant="inline" className={styles.handle} />}
    />
  );
}
