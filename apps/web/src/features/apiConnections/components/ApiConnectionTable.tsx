import React from 'react';
import { MetaLine } from '../../../shared/components/common/MetaLine';
import { cn } from '@/shared/lib/utils';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLinkItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/shared/components/ui/dropdown-menu';
import { useConfirmModal } from '../../../shared/components/feedback';
import { Button } from '@/shared/components/ui/button';
import { Switch } from '../../../shared/components/common/Switch';
import { PriorityBadge } from '../../../shared/components/common/PriorityBadge';
import { GlyphBadge } from '../../../shared/components/common/GlyphBadge';
import { BoxOutlined, DeleteOutlined, EditOutlined, ExternalLinkOutlined, KeyOutlined, MoreOutlined, PictureOutlined, ReloadOutlined, RenameOutlined, TagOutlined } from '../../../shared/components/icons';
import type { ColumnsType } from '@/shared/components/common/DataTable';

import { useT } from '../../../shared/i18n';
import { LobeIcon, ProviderMark } from '../../../shared/components/LobeIcon';
import { safeExternalURL } from '../../../shared/utils/externalUrl';
import { type PluginOAuthLogos } from '../../../shared/types/pluginOAuthProviders';
import type { DeepSeekHolidayYear, ProviderBalanceItem, ProviderItem } from '../../../shared/types/providers';
import { recognizeOfficialProvider } from '../../../shared/types/knownProviders';
import { matchProviderFamily } from '../../../shared/types/providerFamilies';
import { successRateTone } from '../../../shared/types/usageEventMetrics';
import { ResponsiveList } from '../../../shared/components/common/ResponsiveList';
import { StatusLabel } from '../../../shared/components/common/StatusLabel';
import { TrafficCell } from '../../../shared/components/common/TrafficCell';
import type { TrafficGrid } from '../../dashboard/components/dashboardProvidersLogic';
import styles from './ApiConnectionTable.module.css';
import type { useApiConnectionManagement } from './useApiConnectionManagement';
import {
  apiConnectionAccountIDs,
  apiConnectionCallPoints,
  apiConnectionHeaderCount,
  apiConnectionHealth,
  apiConnectionKeyAccountItems,
  apiConnectionKeyCount,
  type ApiConnectionTraffic,
} from './apiConnectionOverview';
import { balanceCopyKeys, summarizeApiConnectionBalanceBadge } from './apiConnectionBalances';
import { ApiConnectionTagPresence } from './ApiConnectionTagPresence';
import { ApiConnectionBalanceBadge, DeepSeekPriceMarker } from './ApiConnectionBalanceBadge';
import { Tag } from '../../../shared/components/common/Tag';
import { ConfirmAction } from '../../../shared/components/common/ConfirmAction';
import { Tooltip } from '../../../shared/components/common/Tooltip';
import { InlineNameEditor, inlineNameEditableClass, inlineNamePersistentClass, RenameButton } from '../../../shared/components/common/InlineName';
import { RowContextHandle, RowHandleContext, RowReorder, useReorderList, useReorderRow } from '../../../shared/components/common/RowReorder';
import { useIsPhoneViewport } from '../../../shared/hooks/useIsPhoneViewport';
import type { DropSide } from '../../../shared/types/displayOrder';
import { useFilterItemMotion } from '../../../shared/motion/filter';
import { INSTANT, m, useSpringTransition } from '../../../shared/motion';

type ApiConnectionManagement = ReturnType<typeof useApiConnectionManagement>;

interface ApiConnectionTableProps {
  apiConnections: ProviderItem[];
  isApiConnectionsLoading: boolean;
  /** True when the list's read failed with nothing cached, so the page's alert is the one statement. */
  isBlocked?: boolean;
  /** The empty copy: no connection configured, or none matching the filters. */
  emptyText: React.ReactNode;
  /** Each row's traffic over the page's window, by connection id; `undefined` while unknown. */
  traffic: Map<string, ApiConnectionTraffic> | undefined;
  /** The window's bucket grid for each row's activity strip; absent where no strip is drawn. */
  trafficGrid?: TrafficGrid;
  /** Cached official DeepSeek / OpenRouter balance and limit observations by connection id. */
  balancesByConnectionId?: Map<string, ProviderBalanceItem>;
  deepSeekHolidays?: readonly DeepSeekHolidayYear[];
  /** Connection ids currently refreshing balance/limit readings. */
  refreshingBalanceIds?: ReadonlySet<string>;
  /** The credential each row's balance tag reports, by connection id. */
  balanceKeyPins?: Readonly<Record<string, number>>;
  /** Fixes a row's balance tag to one of its credentials. */
  onPinBalanceKey?: (connectionId: string, keyIndex: number) => void;
  /** Lets a row's balance tag go back to choosing its own credential. */
  onUnpinBalanceKey?: (connectionId: string) => void;
  /** Refreshes a single connection's balance and limit readings. */
  onRefreshBalance?: (apiConnection: ProviderItem) => void;
  /** Refreshes after a successful switch write and reports whether it supplied a reading. */
  onToggleBalance?: (apiConnection: ProviderItem) => Promise<boolean>;
  providerIcons: Record<string, string>;
  /** Logos published by installed plugins, keyed by the OAuth provider they register. */
  pluginLogos?: PluginOAuthLogos;
  toggleApiConnectionStatus: ApiConnectionManagement['toggleApiConnectionStatus'];
  busyApiConnectionIds: ApiConnectionManagement['busyApiConnectionIds'];
  deleteApiConnectionMutation: ApiConnectionManagement['deleteApiConnectionMutation'];
  /** Opens the editor on the row the operator clicked. */
  handleOpenEdit: (apiConnection: ProviderItem) => void;
  /** Opens the brand-mark picker for a row, rather than for the form. */
  setIconPickerOpen: ApiConnectionManagement['setIconPickerOpen'];
  setTargetApiConnectionForIcon: ApiConnectionManagement['setTargetApiConnectionForIcon'];
  /** Names a row in place; resolves whether the name was saved. */
  onRename: ApiConnectionManagement['renameApiConnection'];
  /** Puts a dragged row beside another; absent until the stored order has been read. */
  onMove?: (key: string, target: string, side: DropSide) => unknown;
}

/**
 * The connection table: one row per credential line, with the enable switch, the
 * brand mark and the actions that open the editor.
 *
 * The columns keep the CPAMC table's order, so an operator moving between the two
 * consoles finds the same facts in the same sequence; the window's traffic, which
 * CPAMC does not show, sits before the state columns it helps explain. It is one component because
 * the switch's rendered state, the row's status label and the icon override the
 * row displays are three readings of the same row that must not disagree.
 */
/*
 * Each column's width where the table first fits beside the sidebar (a 1440px window): what its
 * content needs, plus the cell's 24px of padding. A wider table adds the same width to every
 * column, so the space between any two columns grows together and the row keeps one rhythm instead
 * of a hole wherever the surplus happened to land.
 */
const COLUMN_BASE_WIDTHS = {
  name: 248,
  protocol: 184,
  base_url: 156,
  models_headers: 128,
  traffic: 132,
  status: 132,
  switch: 58,
  actions: 88,
} as const;
type ApiConnectionColumnKey = keyof typeof COLUMN_BASE_WIDTHS;
const COLUMN_BASE_TOTAL = Object.values(COLUMN_BASE_WIDTHS).reduce((sum, width) => sum + width, 0);
const COLUMN_COUNT = Object.keys(COLUMN_BASE_WIDTHS).length;
// The table's own border, which its columns do not get.
const TABLE_FRAME = 2;

/** The element's content width, kept current as the layout changes. */
function useElementWidth<T extends HTMLElement>() {
  const ref = React.useRef<T>(null);
  const [width, setWidth] = React.useState(0);
  React.useLayoutEffect(() => {
    const element = ref.current;
    if (!element || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(([entry]) => setWidth(entry.contentRect.width));
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  return [ref, width] as const;
}

export function ApiConnectionTable({
  apiConnections,
  isApiConnectionsLoading,
  isBlocked,
  emptyText,
  traffic,
  trafficGrid,
  balancesByConnectionId,
  deepSeekHolidays,
  refreshingBalanceIds,
  balanceKeyPins,
  onPinBalanceKey,
  onUnpinBalanceKey,
  onRefreshBalance,
  onToggleBalance,
  providerIcons,
  pluginLogos,
  toggleApiConnectionStatus,
  busyApiConnectionIds,
  deleteApiConnectionMutation,
  handleOpenEdit,
  setIconPickerOpen,
  setTargetApiConnectionForIcon,
  onRename,
  onMove,
}: ApiConnectionTableProps) {
  const t = useT();
  const isPhone = useIsPhoneViewport();
  const modal = useConfirmModal();
  const [listRef, listWidth] = useElementWidth<HTMLDivElement>();
  const columnSurplus = Math.max(0, Math.floor((listWidth - TABLE_FRAME - COLUMN_BASE_TOTAL) / COLUMN_COUNT));
  const columnWidth = (key: ApiConnectionColumnKey) => COLUMN_BASE_WIDTHS[key] + columnSurplus;
  const reorder = useReorderList(apiConnections, apiConnectionKey, (key, target, side) => onMove?.(key, target, side));
  // One row's name is edited at a time, like a credential's on the OAuth page. The editor's name
  // field is a full save that also rewrites CPA's entry; the glyph is the only overlay-only rename,
  // so it stays painted on touch screens and phones.
  const [renamingID, setRenamingID] = React.useState<string | null>(null);
  const [switchMotion, setSwitchMotion] = React.useState<Map<string, ConnectionSwitchMotion>>(() => new Map());
  // The optimistic status and its balance reading can arrive in separate renders. Consume an
  // enable's intent with the first drawable badge so the name and badge move in the same commit.
  let nextSwitchMotion: typeof switchMotion | undefined;
  for (const record of apiConnections) {
    const motion = switchMotion.get(record.id);
    if (!motion?.pending || motion.pending.isEnabled !== !record.disabled) continue;
    if (motion.pending.isWaitingForBalance && !balancesByConnectionId?.get(record.id)?.keys.length) continue;
    nextSwitchMotion ??= new Map(switchMotion);
    nextSwitchMotion.set(record.id, { revision: motion.revision + 1 });
  }
  if (nextSwitchMotion) setSwitchMotion(nextSwitchMotion);
  const tagMotionRevision = (id: string) => switchMotion.get(id)?.revision ?? 0;
  const handleToggle = React.useCallback((record: ProviderItem, checked: boolean) => {
    // Switching a connection on is what creates a reading; switching it off leaves the cached
    // balance in place instead of spending an upstream call on a row that no longer serves.
    const refreshBalance = checked && canRefreshConnectionBalance(record) ? onToggleBalance : undefined;
    const pending = { isEnabled: checked, isWaitingForBalance: Boolean(refreshBalance) };
    setSwitchMotion((current) => new Map(current).set(record.id, {
      revision: current.get(record.id)?.revision ?? 0,
      pending,
    }));
    void toggleApiConnectionStatus(record.id, checked).then(async (isApplied) => {
      if (isApplied) {
        const hasReading = await refreshBalance?.(record);
        if (!pending.isWaitingForBalance || hasReading) return;
      }
      // A failed write or empty refresh ends the intent; a later poll must not play its animation.
      setSwitchMotion((current) => {
        const motion = current.get(record.id);
        if (motion?.pending !== pending) return current;
        return new Map(current).set(record.id, { revision: motion.revision });
      });
    });
  }, [onToggleBalance, toggleApiConnectionStatus]);

  // ── Shared helpers ────────────────────────────────────────────────────────
  /**
   * resolveEnabled is the row's single answer to "is this connection on?".
   *
   * The status label and the switch both render it, so a burst can never leave
   * one saying on and the other off: the intent wins while the queue is working,
   * and the gateway's own value is the answer at rest.
   */
  const resolveEnabled = (record: ProviderItem): boolean => !record.disabled;

  /**
   * The row's health in the words the status tiles count, so a row and the tile it falls under
   * agree. A switched-off row is the operator's choice, said quietly; the switch beside it already
   * shows it. Only a row that cannot serve well takes its tone's ink.
   */
  const healthLabel = (record: ProviderItem, size?: 'small') => {
    const health = apiConnectionHealth(record, resolveEnabled(record), traffic?.get(record.id));
    switch (health.kind) {
      case 'disabled': return <StatusLabel size={size} tone="neutral">{t('pro.status_disabled')}</StatusLabel>;
      case 'no-key': return <StatusLabel size={size} tone="danger">{t('pro.health_no_key')}</StatusLabel>;
      case 'degraded': return <StatusLabel size={size} tone={health.tone}>{t('pro.stat_attention')}</StatusLabel>;
      case 'healthy': return <StatusLabel size={size} tone="success">{t('pro.status_active')}</StatusLabel>;
    }
  };

  const openIconPicker = (record: ProviderItem) => {
    setTargetApiConnectionForIcon(record);
    setIconPickerOpen(true);
  };

  // Column order mirrors the CPAMC provider table so operators moving between
  // the two consoles find the same facts in the same sequence; traffic is OMC's own.
  const apiConnectionColumns: ColumnsType<ProviderItem> = [
    // 1. icon + display name
    {
      title: t('pro.col_connection'),
      key: 'name',
      // The cell holds the row's edge grip, which is laid over its leading padding.
      className: styles['name-cell'],
      // The width includes the 28px the rename glyph reserves and the priority badge after the name.
      width: columnWidth('name'),
      render: (_, record) => {
        const website = safeExternalURL(record.website);
        // The routing facts under the name: the model prefix and the gateway's own
        // name when the operator renamed the row (request records and CPA's logs carry that name,
        // so it is what a reader cross-checks the row against). The prefix lives here rather than
        // in a column of its own because most rows have none, and a column of "none" was the
        // widest empty space on the page.
        const upstreamName = record.upstream_name && record.upstream_name !== record.name ? record.upstream_name : '';
        const accountIDs = apiConnectionAccountIDs(record);
        const isEnabled = resolveEnabled(record);
        const officialProvider = recognizeOfficialProvider(record.base_url);
        const balanceItem = isEnabled && officialProvider?.supportsBalance
          ? balancesByConnectionId?.get(record.id)
          : undefined;
        const pinnedKeyIndex = balanceKeyPins?.[record.id];
        const balanceSummary = summarizeApiConnectionBalanceBadge(balanceItem, t, pinnedKeyIndex);
        const isRefreshingBalance = Boolean(refreshingBalanceIds?.has(record.id));
        const hasFacts = Boolean(record.priority) || Boolean(record.prefix) || accountIDs.length > 0 || Boolean(upstreamName) || Boolean(balanceItem && balanceSummary);
        return (
          <div className={styles['api-connection-identity']}>
            {!isPhone && <RowContextHandle name={record.name} />}
            <div
              className={styles['api-connection-mark']}
              data-tip={t('pro.change_icon')}
              role="button"
              tabIndex={0}
              aria-label={`${t('pro.change_icon')}: ${record.name}`}
              onClick={() => openIconPicker(record)}
              onKeyDown={(event) => {
                if (event.key === 'Enter' || event.key === ' ') {
                  event.preventDefault();
                  openIconPicker(record);
                }
              }}
            >
              <ProviderMark provider={record} sources={{ providerIcons, pluginLogos }} size={22} />
            </div>
            <ApiConnectionIdentityText
              className={cn(styles['api-connection-text'], inlineNameEditableClass, inlineNamePersistentClass)}
              hasFacts={hasFacts}
              revision={tagMotionRevision(record.id)}
            >
              <div className={styles['api-connection-name']}>
                {renamingID === record.id ? (
                  <InlineNameEditor
                    initial={record.name}
                    label={`${t('pro.field_name')}: ${record.name}`}
                    placeholder={record.upstream_name || t(matchProviderFamily(record.family, record.protocol)?.namePlaceholderKey ?? 'pro.field_name_ph')}
                    onCommit={async (next) => {
                      const isSaved = await onRename(record, next);
                      if (isSaved) setRenamingID(null);
                      return isSaved;
                    }}
                    onCancel={() => setRenamingID(null)}
                    data-testid="api-connection-name-input"
                  />
                ) : (
                  <span className={cn(styles['api-connection-name-label'], 'glyph-label is-clipped')} data-tip={record.name} data-tip-overflow="">
                    {website ? (
                      // The name is the link when a website is known: the operator's own label is what
                      // they look for on the row, so making it the target avoids a column for one URL.
                      // rel/target keep the destination from reaching back through window.opener.
                      <a href={website} target="_blank" rel="noopener noreferrer">
                        {record.name}
                      </a>
                    ) : record.name}
                  </span>
                )}
                <DeepSeekPriceMarker
                  calendars={deepSeekHolidays}
                  isVisible={officialProvider?.id === 'deepseek'}
                  revision={tagMotionRevision(record.id)}
                />
                {renamingID !== record.id && (
                  <RenameButton label={record.name} onClick={() => setRenamingID(record.id)} data-testid="api-connection-rename" />
                )}
              </div>
              <div className={styles['api-connection-meta']} data-testid="api-connection-facts">
                <ApiConnectionTagPresence isVisible={Boolean(record.priority)} revision={tagMotionRevision(record.id)}>
                  <PriorityBadge priority={record.priority} />
                </ApiConnectionTagPresence>
                <ApiConnectionTagPresence
                  isVisible={Boolean(balanceItem && balanceSummary)}
                  revision={tagMotionRevision(record.id)}
                >
                  {(isEntering) => balanceItem && balanceSummary && (
                    <ApiConnectionBalanceBadge
                      item={balanceItem}
                      summary={balanceSummary}
                      calendars={deepSeekHolidays}
                      isRefreshing={isRefreshingBalance && !isEntering}
                      pinnedKeyIndex={pinnedKeyIndex}
                      onPinKey={onPinBalanceKey ? (keyIndex) => onPinBalanceKey(record.id, keyIndex) : undefined}
                      onUnpinKey={onUnpinBalanceKey ? () => onUnpinBalanceKey(record.id) : undefined}
                      onRefresh={onRefreshBalance ? () => onRefreshBalance(record) : undefined}
                    />
                  )}
                </ApiConnectionTagPresence>
                <ApiConnectionTagPresence
                  isVisible={Boolean(record.prefix)}
                  revision={tagMotionRevision(record.id)}
                  className={styles['prefix-presence']}
                >
                  <Tooltip title={t('pro.field_prefix')}>
                    <span className={styles['prefix-chip']} aria-label={`${t('pro.field_prefix')}: ${record.prefix}`}>
                      <span className={cn(styles['prefix-chip-text'], 'glyph-label is-clipped')}>{record.prefix}</span>
                    </span>
                  </Tooltip>
                </ApiConnectionTagPresence>
                <ApiConnectionTagPresence
                  isVisible={accountIDs.length > 0}
                  revision={tagMotionRevision(record.id)}
                  className={styles['account-presence']}
                >
                  <Tooltip
                    title={accountIDs.length === 1 ? t('pro.account_id_tip', { ids: accountIDs[0] }) : undefined}
                    card={accountIDs.length > 1 ? {
                      heading: t('pro.field_account_id'),
                      rows: accountIDs.map((id) => ({ value: id, isMono: true })),
                    } : undefined}
                  >
                    <Tag
                      size="small"
                      className={styles['account-chip']}
                      data-testid="api-connection-account-id"
                      aria-label={t('pro.account_id_tip', { ids: accountIDs.join(', ') })}
                    >
                      <span className={cn(styles['account-chip-text'], 'glyph-label is-clipped')}>{accountIDs[0]}</span>
                      {accountIDs.length > 1 && (
                        <span className={styles['account-chip-more']}>+{accountIDs.length - 1}</span>
                      )}
                    </Tag>
                  </Tooltip>
                </ApiConnectionTagPresence>
                {upstreamName && <span className={styles['api-connection-meta-text']}>{upstreamName}</span>}
              </div>
            </ApiConnectionIdentityText>
          </div>
        );
      },
    },

    // 2. protocol driver
    {
      title: t('pro.col_protocol'),
      key: 'protocol',
      // The widest short family tag, "Chat Completions".
      width: columnWidth('protocol'),
      render: (_, record) => {
        const meta = matchProviderFamily(record.family, record.protocol);
        // The transport is the one behaviour switch that changes how requests travel, so the row
        // states it beside the protocol rather than only inside the editor.
        const websocketTag = record.behavior?.websockets ? (
          <Tooltip title={t('policy.websockets_desc')}>
            {/* The mark is text only, so it is not focusable on its own; the row's edit button
                opens the editor where the switch and its explanation live. */}
            <Tag size="small" aria-label={t('policy.websockets_desc')}>{t('pro.websockets_tag')}</Tag>
          </Tooltip>
        ) : null;
        const httpToWebsocketTag = record.behavior?.http_to_websockets ? (
          <Tooltip title={t('policy.http_to_websockets_desc')}>
            <Tag size="small" aria-label={t('policy.http_to_websockets_desc')}>{t('pro.http_to_websockets_tag')}</Tag>
          </Tooltip>
        ) : null;
        if (!meta) {
          return (
            <div className={styles['protocol']}>
              <Tag className={styles['protocol-tag']}>
                {record.protocol || record.family || t('pro.none_text')}
              </Tag>
              {websocketTag}
              {httpToWebsocketTag}
            </div>
          );
        }
        // The family's brand colour is data (types/providerFamilies.ts), so it arrives as a custom
        // property and the stylesheet mixes the tint and the border from it.
        return (
          <div className={styles['protocol']}>
            <Tag
              className={`${styles['protocol-tag']} ${styles['protocol-tag-branded']}`}
              style={{ '--family-color': meta.color } as React.CSSProperties}
              icon={<LobeIcon iconId={meta.iconId} size={13} variant="mono" style={{ color: 'var(--family-color)' }} />}
            >
              {t(meta.shortLabelKey ?? meta.labelKey)}
            </Tag>
            {websocketTag}
            {httpToWebsocketTag}
          </div>
        );
      },
    },

    // 3. endpoint (truncated when too long)
    {
      title: t('pro.col_endpoint'),
      key: 'base_url',
      // The URL fills the column and ellipsizes past it; its tooltip has it whole.
      width: columnWidth('base_url'),
      render: (_, record) => {
        if (!record.base_url) return <span className={styles['muted']}>{t('pro.none_text')}</span>;
        return (
          <div className={styles['endpoint']} data-tip={record.base_url} data-tip-overflow="">{record.base_url}</div>
        );
      },
    },

    // 4. models / request headers
    {
      title: t('pro.col_models_headers'),
      key: 'models_headers',
      // The models and the keys always, the headers only where any are set. The base fits all three
      // on one line; counts too long for it wrap rather than run into the traffic column.
      width: columnWidth('models_headers'),
      render: (_, record) => {
        // The badge counts what the row publishes, so a model behind an alias is listed as the alias
        // a client requests; the request model follows it, because that is what the alias maps onto.
        const callPoints = apiConnectionCallPoints(record);
        const keyCount = apiConnectionKeyCount(record);
        const keyAccountItems = keyCount > 0
          ? apiConnectionKeyAccountItems(
              record,
              (n) => t('pro.key_label', { n }),
              (key, id) => t('pro.key_account_item', { key, id }),
            )
          : undefined;
        const headerCount = apiConnectionHeaderCount(record);
        const callPointNames = callPoints.map(({ name, upstream }) => (upstream ? `${name} ← ${upstream}` : name));
        return (
          <div className={styles['count-badges']}>
            <GlyphBadge glyph={<BoxOutlined />} label={t('pro.model_count_pill', { n: callPoints.length })} items={callPointNames}>
              <span>{callPoints.length}</span>
            </GlyphBadge>
            {/* A switched-on row without a key cannot serve, so its key count is the badge that
                says why the row counts toward "needs attention". */}
            <GlyphBadge
              glyph={<KeyOutlined />}
              label={t('pro.key_count_pill', { n: keyCount })}
              items={keyAccountItems}
              hint={keyCount === 0 ? t('pro.key_missing_hint') : undefined}
              tone={keyCount === 0 ? 'warn' : undefined}
            >
              <span>{keyCount}</span>
            </GlyphBadge>
            {headerCount > 0 && (
              <GlyphBadge glyph={<TagOutlined />} label={t('pro.header_count_pill', { n: headerCount })} items={Object.keys(record.headers ?? {})}>
                <span>{headerCount}</span>
              </GlyphBadge>
            )}
          </div>
        );
      },
    },

    // 5. traffic over the page's window
    {
      title: t('pro.col_traffic'),
      key: 'traffic',
      width: columnWidth('traffic'),
      render: (_, record) => {
        const row = traffic?.get(record.id);
        const activity = row && trafficGrid ? { name: record.name, buckets: row.buckets, grid: trafficGrid } : undefined;
        return <TrafficCell traffic={row} activity={activity} />;
      },
    },

    // 6. status
    {
      title: t('pro.col_status'),
      key: 'status',
      width: columnWidth('status'),
      // Read through the same resolution the switch uses. During a burst the row shows the
      // operator's newest intent in both places, so the label and the control can never
      // contradict each other on the same line while the gateway catches up.
      render: (_, record) => healthLabel(record),
    },

    // 7. enable switch
    {
      title: t('pro.col_switch'),
      key: 'switch',
      width: columnWidth('switch'),
      render: (_, record) => {
        // The switch shows the operator's newest intent while a toggle is in
        // flight, so a second click is visible immediately instead of the row
        // flicking back to the state the server has not updated yet. Do not pass
        // `loading` to `Switch` here: it forces the switch disabled and swallows
        // the rapid reversal the queue exists to preserve. Keep the pending
        // state available to assistive tech without blocking input.
        return (
          <Switch
            size="small"
            checked={resolveEnabled(record)}
            aria-busy={busyApiConnectionIds.has(record.id)}
            aria-label={`${t('pro.col_switch')}: ${record.name}`}
            onChange={(checked) => handleToggle(record, checked)}
          />
        );
      },
    },

    // 8. row actions
    {
      title: t('common.actions'),
      key: 'actions',
      width: columnWidth('actions'),
      align: 'right',
      render: (_, record) => (
        <div className="row-actions">
          <Tooltip title={t('common.edit')}>
            <Button
              size="sm"
              variant="ghost" className="row-action-btn"
              icon={<EditOutlined />}
              onClick={() => handleOpenEdit(record)}
              aria-label={`${t('common.edit')}: ${record.name}`}
            />
          </Tooltip>
          <ConfirmAction
            title={t('pro.delete_connection_confirm')}
            onConfirm={() => deleteApiConnectionMutation.mutate(record)}
            isDanger
            tooltip={t('common.delete')}
          >
            <Button
              size="sm"
              danger
              variant="ghost" className="row-action-btn"
              icon={<DeleteOutlined />}
              loading={deleteApiConnectionMutation.isPending && deleteApiConnectionMutation.variables?.id === record.id}
              aria-label={`${t('common.delete')}: ${record.name}`}
            />
          </ConfirmAction>
          {isPhone && <RowContextHandle name={record.name} variant="inline" />}
        </div>
      ),
    },
  ];

  /*
   * A connection on a phone, read the way an operator checks one there: is it on, is it healthy,
   * what does it speak and to where. The switch is the card's one control in reach; the card itself
   * opens the editor, and the rarer actions wait behind the menu, so a row is never a strip of
   * glyphs to aim between.
   */
  const renderPhoneCard = (record: ProviderItem, cell: (columnKey: string) => React.ReactNode) => {
    const row = traffic?.get(record.id);
    const family = matchProviderFamily(record.family, record.protocol);
    const host = endpointHost(record.base_url);
    const accountIDs = apiConnectionAccountIDs(record);
    const website = safeExternalURL(record.website);
    const tone = successRateTone(row?.successRate);
    const isLowRate = row !== undefined && row.total > 0 && (tone === 'warn' || tone === 'danger');
    const isEnabled = resolveEnabled(record);
    const health = healthLabel(record, 'small');
    const officialProvider = recognizeOfficialProvider(record.base_url);
    const balanceItem = isEnabled && officialProvider?.supportsBalance
      ? balancesByConnectionId?.get(record.id)
      : undefined;
    const pinnedKeyIndex = balanceKeyPins?.[record.id];
    const balanceSummary = summarizeApiConnectionBalanceBadge(balanceItem, t, pinnedKeyIndex);
    const isRefreshingBalance = Boolean(refreshingBalanceIds?.has(record.id));
    const isRenaming = renamingID === record.id;
    const priceDescriptionId = `deepseek-price-${encodeURIComponent(record.id)}`;
    const transportDescriptionId = `transport-state-${encodeURIComponent(record.id)}`;
    const transportDescriptions = [
      record.behavior?.websockets ? t('policy.websockets_desc') : '',
      record.behavior?.http_to_websockets ? t('policy.http_to_websockets_desc') : '',
    ].filter(Boolean);
    const describedByIds = [
      officialProvider?.id === 'deepseek' ? priceDescriptionId : '',
      transportDescriptions.length > 0 ? transportDescriptionId : '',
    ].filter(Boolean).join(' ') || undefined;
    const confirmDelete = () => modal.confirm({
      title: t('pro.delete_connection_confirm'),
      content: record.name,
      okText: t('common.delete'),
      cancelText: t('common.cancel'),
      okButtonProps: { danger: true },
      onOk: () => deleteApiConnectionMutation.mutate(record),
    });
    const facts = (
      <>
        <span className={styles['phone-card-name-line']}>
          <span className={styles['phone-card-name']}>{record.name}</span>
          <DeepSeekPriceMarker
            calendars={deepSeekHolidays}
            isVisible={officialProvider?.id === 'deepseek'}
            revision={tagMotionRevision(record.id)}
            isInsideAction
            descriptionId={priceDescriptionId}
          />
          <ApiConnectionTagPresence isVisible={Boolean(record.prefix)} revision={tagMotionRevision(record.id)}>
            <span className={styles['prefix-chip']}><span className={cn(styles['prefix-chip-text'], 'glyph-label is-clipped')}>{record.prefix}</span></span>
          </ApiConnectionTagPresence>
          <ApiConnectionTagPresence isVisible={accountIDs.length > 0} revision={tagMotionRevision(record.id)} className={styles['account-presence']}>
            <Tag size="small" className={styles['account-chip']}>
              <span className={cn(styles['account-chip-text'], 'glyph-label is-clipped')}>{accountIDs[0]}</span>
              {accountIDs.length > 1 && <span className={styles['account-chip-more']}>+{accountIDs.length - 1}</span>}
            </Tag>
          </ApiConnectionTagPresence>
        </span>
        <span className={styles['phone-card-route']}>
          <span className={styles['phone-card-family']}>
            {family && <LobeIcon iconId={family.iconId} size={12} variant="mono" />}
            <span className="glyph-label">{family ? t(family.shortLabelKey ?? family.labelKey) : record.protocol || record.family || t('pro.none_text')}</span>
          </span>
          {host && <span className={styles['phone-card-host']}>{host}</span>}
          {record.behavior?.websockets && <span>{t('pro.websockets_tag')}</span>}
          {record.behavior?.http_to_websockets && <span>{t('pro.http_to_websockets_tag')}</span>}
          {transportDescriptions.length > 0 && (
            <span id={transportDescriptionId} className="sr-only">{transportDescriptions.join(' ')}</span>
          )}
        </span>
        <span className={styles['phone-card-health']}>
          {health}
          <ApiConnectionTagPresence isVisible={Boolean(record.priority)} revision={tagMotionRevision(record.id)}>
            <PriorityBadge priority={record.priority} isStatic />
          </ApiConnectionTagPresence>
          <ApiConnectionTagPresence
            isVisible={Boolean(balanceItem && balanceSummary)}
            revision={tagMotionRevision(record.id)}
          >
            {(isEntering) => balanceItem && balanceSummary && (
              <ApiConnectionBalanceBadge
                isStatic
                item={balanceItem}
                summary={balanceSummary}
                calendars={deepSeekHolidays}
                isRefreshing={isRefreshingBalance && !isEntering}
              />
            )}
          </ApiConnectionTagPresence>
        </span>
        <span className={styles['phone-card-traffic']}>
          {row && (
            <MetaLine>
              {t('pro.window_24h')}
              {row.total === 0 ? t('pro.traffic_none') : t('pro.traffic_requests', { n: row.total.toLocaleString('en') })}
              {row.total > 0 && <span className={cn(isLowRate && styles[`tone-${tone}`])}>{`${(row.successRate ?? 0).toFixed(1)}%`}</span>}
            </MetaLine>
          )}
        </span>
      </>
    );
    return (
      <article className={styles['phone-card']} data-testid="phone-row" aria-label={record.name}>
        <span className={styles['phone-card-mark']} aria-hidden="true">
          <ProviderMark provider={record} sources={{ providerIcons, pluginLogos }} size={22} />
        </span>
        {isRenaming ? (
          <div className={styles['phone-card-main']}>
            <InlineNameEditor
              initial={record.name}
              label={`${t('pro.field_name')}: ${record.name}`}
              placeholder={record.upstream_name || t(family?.namePlaceholderKey ?? 'pro.field_name_ph')}
              onCommit={async (next) => {
                const isSaved = await onRename(record, next);
                if (isSaved) setRenamingID(null);
                return isSaved;
              }}
              onCancel={() => setRenamingID(null)}
              data-testid="api-connection-name-input"
            />
          </div>
        ) : (
          <button
            type="button"
            className={styles['phone-card-main']}
            onClick={() => handleOpenEdit(record)}
            aria-label={`${t('common.edit')}: ${record.name}`}
            aria-describedby={describedByIds}
          >
            {facts}
          </button>
        )}
        <div className={styles['phone-card-switch']}>{cell('switch')}</div>
        <div className={styles['phone-card-tools']}>
          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <Button variant="ghost" size="sm" className="row-action-btn" icon={<MoreOutlined />} aria-label={`${t('keys.actions_more')}: ${record.name}`} />
              }
            />
            <DropdownMenuContent placement="bottomRight">
              <DropdownMenuGroup>
                <DropdownMenuItem icon={<EditOutlined />} onClick={() => handleOpenEdit(record)}>
                  {t('common.edit')}
                </DropdownMenuItem>
                <DropdownMenuItem icon={<RenameOutlined />} onClick={() => setRenamingID(record.id)}>
                  {t('af.rename')}
                </DropdownMenuItem>
                <DropdownMenuItem icon={<PictureOutlined />} onClick={() => openIconPicker(record)}>
                  {t('pro.change_icon')}
                </DropdownMenuItem>
                {onRefreshBalance && isEnabled && officialProvider?.supportsBalance && (
                  <DropdownMenuItem
                    icon={<ReloadOutlined spin={isRefreshingBalance} />}
                    disabled={isRefreshingBalance}
                    onClick={() => onRefreshBalance(record)}
                  >
                    {t(balanceCopyKeys(officialProvider.id).refreshOne)}
                  </DropdownMenuItem>
                )}
                {website && (
                  <DropdownMenuLinkItem
                    icon={<ExternalLinkOutlined />}
                    href={website}
                    target="_blank"
                    rel="noopener noreferrer"
                  >
                    {t('pro.field_website')}
                  </DropdownMenuLinkItem>
                )}
              </DropdownMenuGroup>
              <DropdownMenuSeparator />
              <DropdownMenuGroup>
                <DropdownMenuItem icon={<DeleteOutlined />} danger onClick={confirmDelete}>
                  {t('common.delete')}
                </DropdownMenuItem>
              </DropdownMenuGroup>
            </DropdownMenuContent>
          </DropdownMenu>
          <RowContextHandle name={record.name} variant="inline" />
        </div>
      </article>
    );
  };

  return (
    <div ref={listRef} className={styles['api-connection-list']}>
      {/* The order is the operator's display order and nothing else: which connection serves a
          request is the routing arrangement's business. */}
      <RowReorder
        items={reorder.ordered.map(apiConnectionKey)}
        isEnabled={Boolean(onMove)}
        onMove={reorder.move}
        onStep={reorder.step}
      >
        <ResponsiveList
          columns={apiConnectionColumns}
          dataSource={reorder.ordered}
          rowKey="id"
          isLoading={isApiConnectionsLoading}
          isBlocked={isBlocked}
          emptyText={emptyText}
          isFilterAnimated
          phone={{ render: renderPhoneCard }}
          tableProps={{ components: REORDERABLE_BODY, tableLayout: 'fixed' }}
          phoneRowWrapper={ReorderablePhoneRow}
        />
      </RowReorder>
    </div>
  );
}

interface ConnectionSwitchMotion {
  revision: number;
  pending?: { isEnabled: boolean; isWaitingForBalance: boolean };
}

const apiConnectionKey = (apiConnection: ProviderItem) => apiConnection.id;

/** A stored provider can be read when its endpoint supports it and any separate account key exists. */
function canRefreshConnectionBalance(apiConnection: ProviderItem): boolean {
  const officialProvider = recognizeOfficialProvider(apiConnection.base_url);
  if (!officialProvider?.supportsBalance) return false;
  return !officialProvider.balanceKey || Boolean(apiConnection.balance_key_configured);
}

const FACTS_CENTERED = { y: 11 } as const;
const FACTS_SETTLED = { y: 0 } as const;

/**
 * The identity's two lines keep one height. A row without facts centres its name in that space;
 * a switch that brings facts moves the pair up with the tags, while a refresh that changes the
 * same facts lands at once.
 */
function ApiConnectionIdentityText({ className, hasFacts, revision, children }: {
  className: string;
  hasFacts: boolean;
  revision: number;
  children: React.ReactNode;
}) {
  const settle = useSpringTransition('settle');
  const drawnRevision = React.useRef(revision);
  const isSwitchChange = drawnRevision.current !== revision;

  React.useLayoutEffect(() => {
    drawnRevision.current = revision;
  }, [revision]);

  return (
    <m.div
      className={className}
      initial={false}
      animate={hasFacts ? FACTS_SETTLED : FACTS_CENTERED}
      transition={isSwitchChange ? settle : INSTANT}
    >
      {children}
    </m.div>
  );
}

/** The endpoint's host, the part a reader tells two connections apart by; the path is the editor's. */
function endpointHost(baseURL: string | undefined): string {
  if (!baseURL) return '';
  try {
    return new URL(baseURL).host;
  } catch {
    return baseURL;
  }
}

type BodyRowProps = Omit<React.HTMLAttributes<HTMLTableRowElement>,
  // Motion owns these handlers; the row's own drag is dnd-kit's, not the DOM's.
  'onDrag' | 'onDragStart' | 'onDragEnd' | 'onAnimationStart' | 'onAnimationEnd' | 'onAnimationIteration'> & { 'data-row-key'?: React.Key };

/** A data row the operator can hold and move; the table's placeholder rows carry no key and stay put. */
function BodyRow(props: BodyRowProps) {
  const key = props['data-row-key'];
  return key === undefined ? <tr {...props} /> : <ReorderableBodyRow {...props} rowKey={String(key)} />;
}

function ReorderableBodyRow({ rowKey, ...props }: BodyRowProps & { rowKey: string }) {
  const { row, handle, isHeld } = useReorderRow(rowKey);
  const filterMotion = useFilterItemMotion({ isHeld });
  return (
    <RowHandleContext.Provider value={handle}>
      <m.tr {...filterMotion} {...props} {...row} />
    </RowHandleContext.Provider>
  );
}

const REORDERABLE_BODY = { body: { row: BodyRow } };

function ReorderablePhoneRow({ rowKey, children }: { rowKey: string; children: React.ReactNode }) {
  const { row, handle, isHeld } = useReorderRow(rowKey);
  const filterMotion = useFilterItemMotion({ isHeld });
  return (
    <RowHandleContext.Provider value={handle}>
      <m.div {...filterMotion} {...row}>{children}</m.div>
    </RowHandleContext.Provider>
  );
}
