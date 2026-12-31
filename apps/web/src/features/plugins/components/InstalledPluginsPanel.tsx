import React from 'react';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLinkItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/shared/components/ui/dropdown-menu';
import { Button } from '@/shared/components/ui/button';
import { Segmented } from '@/shared/components/ui/segmented';
import { Switch } from '../../../shared/components/common/Switch';
import { CardsPlaceholder } from '../../../shared/components/common/PageLoading';
import { LoadingRegion } from '../../../shared/components/common/Placeholder';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { DeleteOutlined, ExternalLinkOutlined, GithubOutlined, MoreOutlined, PackageSearchOutlined, ReloadOutlined, SettingOutlined, ShopOutlined, UpgradeOutlined } from '../../../shared/components/icons';
import { api, ApiError, apiErrorCode, describeError } from '../../../shared/api/client';
import { QUERY_KEYS } from '../../../shared/api/queryKeys';
import { useI18n, useT } from '../../../shared/i18n';
import { selectInstalledPluginMetadata } from '../../../shared/types/pluginStoreMetadata';
import type { PluginItem, StorePluginItem } from '../../../shared/types/plugin';
import { safeExternalURL } from '../../../shared/utils/externalUrl';
import { filterInstalledPlugins, installedPluginOrigin, isStoreInstallBlocked, matchesInstalledState, type InstalledStateFilter } from './pluginStoreLogic';
import type { MessageKey } from '../../../shared/i18n/catalog';
import { PluginInstallModal } from './PluginInstallModal';
import { PluginUpdateAllModal } from './PluginUpdateAllModal';
import { isPluginRunning, waitForPluginRuntime } from './pluginRuntime';
import { formatPluginVersion, PluginLogo, PluginOriginBadge, PluginStateLabel } from './PluginParts';
import styles from './Plugins.module.css';
import { useToast } from '../../../shared/components/feedback';
import { SearchInput } from '../../../shared/components/common/SearchInput';
import { EmptyState } from '../../../shared/components/common/EmptyState';
import { ConfirmAction } from '../../../shared/components/common/ConfirmAction';
import { Toolbar } from '../../../shared/components/common/Toolbar';
import { Tooltip } from '../../../shared/components/common/Tooltip';
import { Tag } from '../../../shared/components/common/Tag';
import { UPDATE_STATUS_QUERY_KEY } from '../../../shared/hooks/useUpdateNotice';
import { useSortableList } from '../../../shared/hooks/useSortableList';
import { useIsPhoneViewport } from '../../../shared/hooks/useIsPhoneViewport';
import { ReorderHandle, RowContextHandle, RowHandleContext, RowReorder, useReorderRow } from '../../../shared/components/common/RowReorder';
import { FilterTransition, useFilterItemMotion } from '../../../shared/motion/filter';
import { EntityCard, type EntityCardProps } from '../../../shared/components/common/EntityCard';
import { MetaLine } from '../../../shared/components/common/MetaLine';

const pluginKey = (plugin: PluginItem) => plugin.id;

// Module-level toggle coordination survives panel unmount/remount across tab
// switches so a stale snapshot from an earlier panel instance cannot overwrite
// a newer toggle confirmed on a remounted instance.
let pluginToggleSeq = 0;
let inFlightPluginToggles = 0;

const INSTALLED_STATE_LABELS: Record<InstalledStateFilter, MessageKey> = {
  all: 'plugin.filter_all',
  running: 'plugin.filter_running',
  stopped: 'plugin.filter_stopped',
};

interface InstalledPluginsPanelProps {
  plugins: PluginItem[];
  isLoading: boolean;
  isPluginSystemEnabled: boolean;
  /** Store listings by plugin id, when the store has been read; they supply descriptions and tags. */
  catalog: ReadonlyMap<string, StorePluginItem>;
  isDemo: boolean;
  onConfigure: (plugin: PluginItem) => void;
  onBrowseStore: () => void;
  onOpenSettings: () => void;
  onConfigureGitHubToken?: () => void;
  /** Requests fresh store data; the page owns the shared request and its feedback. */
  onCheckUpdates: () => Promise<void>;
  isCheckingUpdates: boolean;
}

/**
 * The plugins CPA knows about: files in its plugin directory, entries in its configuration
 * and plugins registered with the running host.
 *
 * A row's state is stated in words, because "enabled" alone is not what an operator needs:
 * a plugin can be switched on and still not run, when the plugin system is off or the host
 * has not registered it, and that is the case the row must not hide.
 */
export function InstalledPluginsPanel({
  plugins,
  isLoading,
  isPluginSystemEnabled,
  catalog,
  isDemo,
  onConfigure,
  onBrowseStore,
  onOpenSettings,
  onConfigureGitHubToken,
  onCheckUpdates,
  isCheckingUpdates,
}: InstalledPluginsPanelProps) {
  const t = useT();
  const isPhone = useIsPhoneViewport();
  const sortable = useSortableList('omc_plugin_order', 'installed', plugins, pluginKey);
  const { lang } = useI18n();
  const toast = useToast();
  const queryClient = useQueryClient();
  const [query, setQuery] = React.useState('');
  const [stateFilter, setStateFilter] = React.useState<InstalledStateFilter>('all');
  const [pendingDeleteId, setPendingDeleteId] = React.useState<string | null>(null);
  const [refreshingModelIds, setRefreshingModelIds] = React.useState<ReadonlySet<string>>(() => new Set());
  const [updating, setUpdating] = React.useState<StorePluginItem | null>(null);
  const [bulkUpdates, setBulkUpdates] = React.useState<StorePluginItem[] | null>(null);
  const moreButtonRefs = React.useRef(new Map<string, HTMLElement>());
  const previousDeleteIdRef = React.useRef<string | null>(null);

  React.useLayoutEffect(() => {
    const previousDeleteId = previousDeleteIdRef.current;
    previousDeleteIdRef.current = pendingDeleteId;
    // Confirmation replaces the menu trigger, so its old DOM node cannot restore focus.
    if (previousDeleteId && !pendingDeleteId) moreButtonRefs.current.get(previousDeleteId)?.focus();
  }, [pendingDeleteId]);

  const visible = React.useMemo(
    () => filterInstalledPlugins(sortable.ordered, query, catalog, lang).filter((plugin) => matchesInstalledState(plugin, stateFilter)),
    [sortable.ordered, query, catalog, lang, stateFilter],
  );
  const availableUpdates = plugins.flatMap((plugin) => {
    const listing = catalog.get(plugin.id);
    return listing?.update_available ? [{ ...listing, logo: plugin.logo || plugin.metadata?.logo || listing.logo }] : [];
  });
  const stateCounts = React.useMemo(() => ({
    all: plugins.length,
    running: plugins.filter((plugin) => matchesInstalledState(plugin, 'running')).length,
    stopped: plugins.filter((plugin) => matchesInstalledState(plugin, 'stopped')).length,
  }), [plugins]);

  const invalidate = () => {
    void queryClient.invalidateQueries({ queryKey: ['management-plugins'] });
    void queryClient.invalidateQueries({ queryKey: ['management-plugin-store'] });
    void queryClient.invalidateQueries({ queryKey: UPDATE_STATUS_QUERY_KEY });
  };

  const enabledMutation = useMutation({
    // The switch stays busy until the gateway has loaded or unloaded the plugin, so the
    // row and the navigation's plugin pages change together with the acknowledgement.
    mutationFn: async ({ id, enabled }: { id: string; enabled: boolean }) => {
      const seq = ++pluginToggleSeq;
      const overlapped = inFlightPluginToggles > 0;
      inFlightPluginToggles += 1;
      try {
        await api.setPluginEnabled(id, enabled);
        // The write is done from here on. A list read that fails afterwards leaves the
        // running state unconfirmed; it must not be reported as the switch having failed.
        try {
          const outcome = await waitForPluginRuntime(id, enabled, api.getPlugins);
          return { seq, overlapped, outcome };
        } catch {
          return { seq, overlapped, outcome: null };
        }
      } finally {
        inFlightPluginToggles = Math.max(0, inFlightPluginToggles - 1);
      }
    },
    onSuccess: async ({ seq, overlapped, outcome }, variables) => {
      const isLatestAndIsolated = !overlapped && seq === pluginToggleSeq && inFlightPluginToggles === 0;
      if (outcome && isLatestAndIsolated) {
        // Cancel any older in-flight list fetch so its response cannot overwrite
        // the confirmed snapshot returned by waitForPluginRuntime.
        await queryClient.cancelQueries({ queryKey: ['management-plugins'] });
        if (seq === pluginToggleSeq && inFlightPluginToggles === 0) {
          queryClient.setQueryData(['management-plugins'], outcome.response);
        }
      }
      if (!outcome) toast.warning(t('plugin.runtime_unconfirmed'));
      else if (outcome.status === 'timeout') toast.warning(t('plugin.runtime_pending'));
      else if (outcome.status === 'system-disabled') toast.warning(t('plugin.runtime_system_disabled'));
      else toast.success(variables.enabled ? t('plugin.enabled_success') : t('plugin.disabled_success'));
      if (outcome?.status === 'ready' && isLatestAndIsolated && seq === pluginToggleSeq && inFlightPluginToggles === 0) {
        void queryClient.invalidateQueries({ queryKey: ['management-plugin-store'] });
        void queryClient.invalidateQueries({ queryKey: UPDATE_STATUS_QUERY_KEY });
      } else {
        invalidate();
      }
      void queryClient.invalidateQueries({ queryKey: ['management-plugin-config', variables.id] });
    },
    onError: (err: unknown) => toast.error(describeError(err)),
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => api.deletePlugin(id),
    onSuccess: (result) => {
      if (result.restart_required) toast.warning(t('plugin.delete_restart_required'));
      else toast.success(t('plugin.delete_success'));
      invalidate();
    },
    onError: (err: unknown) => {
      // A loaded plugin cannot be removed from a running gateway; that is an outcome to
      // explain, not a failure to report as one.
      if (apiErrorCode(err) === 'plugin_delete_requires_restart') {
        toast.warning(t('plugin.delete_restart_title'), { detail: t('plugin.delete_restart_required') });
        return;
      }
      toast.error(describeError(err));
    },
  });

  const refreshModelsMutation = useMutation({
    mutationFn: ({ id }: { id: string; name: string }) => api.refreshPluginModels(id),
    onMutate: ({ id }) => {
      setRefreshingModelIds((current) => {
        const next = new Set(current);
        next.add(id);
        return next;
      });
    },
    onSuccess: (result, variables) => {
      toast.success(t('plugin.refresh_models_success', { name: variables.name }), {
        detail: t('plugin.refresh_models_summary', {
          models: result.registered_models,
          auths: result.refreshed_auths,
        }),
      });
    },
    onError: (err: unknown) => {
      const code = apiErrorCode(err);
      if (code === 'capability_missing' || (err instanceof ApiError && err.status === 501)) {
        toast.warning(t('plugin.refresh_models_unsupported'));
        return;
      }
      if (code === 'plugin_fused') {
        toast.warning(t('plugin.refresh_models_fused'));
        return;
      }
      if (code === 'plugin_not_found') {
        toast.warning(t('plugin.refresh_models_not_found'));
        return;
      }
      if (code === 'plugin_model_refresh_unavailable') {
        toast.warning(t('plugin.refresh_models_unavailable'));
        return;
      }
      toast.error(t('plugin.refresh_models_failed'), { error: err });
    },
    onSettled: (_data, _err, variables) => {
      setRefreshingModelIds((current) => {
        if (!current.has(variables.id)) return current;
        const next = new Set(current);
        next.delete(variables.id);
        return next;
      });
      // Reconcile model queries regardless of outcome: an ambiguous failure (dropped response
      // or timeout) may follow a completed registration update on CPA.
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.plugins });
      void queryClient.invalidateQueries({ queryKey: ['management-oauth-provider-models'] });
      void queryClient.invalidateQueries({ queryKey: ['auth-file-models'] });
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.modelSquare });
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.quota });
      void queryClient.invalidateQueries({ queryKey: ['playground-models'] });
      void queryClient.invalidateQueries({ queryKey: QUERY_KEYS.routingModels });
    },
  });

  if (isLoading) {
    return (
      <LoadingRegion className={styles.empty}>
        <CardsPlaceholder count={3} />
      </LoadingRegion>
    );
  }

  if (plugins.length === 0) {
    return (
      <EmptyState className={styles.empty} title={t('plugin.installed_empty')}>
        <Button variant="primary" icon={<ShopOutlined />} onClick={onBrowseStore}>
          {t('plugin.browse_store')}
        </Button>
      </EmptyState>
    );
  }

  return (
    <div data-plugin-panel="installed">
      <Toolbar className={styles['installed-toolbar']} end={(
        <>
        {availableUpdates.length > 1 && (
          <Tooltip title={isDemo ? t('demo.blocked') : isPhone ? t('plugin.update_all') : undefined}>
            <Button
              className={styles['check-updates']}
              icon={<UpgradeOutlined />}
              disabled={isDemo}
              onClick={() => setBulkUpdates(availableUpdates)}
              aria-label={t('plugin.update_all')}
            >
              {!isPhone && t('plugin.update_all')}
            </Button>
          </Tooltip>
        )}
        <Tooltip title={isPhone ? t('plugin.check_updates') : undefined}>
          <Button
            className={styles['check-updates']}
            icon={<PackageSearchOutlined />}
            loading={isCheckingUpdates}
            onClick={() => void onCheckUpdates()}
            aria-label={t('plugin.check_updates')}
            data-testid="plugin-check-updates"
          >
            {!isPhone && t('plugin.check_updates')}
          </Button>
        </Tooltip>
        </>
      )}>
        <SearchInput
          className={styles.search}
          value={query}
          onChange={setQuery}
          label={t('plugin.search_installed')}
        />
        <Segmented
          className={styles['store-filters']}
          value={stateFilter}
          aria-label={t('plugin.state_filter_label')}
          onChange={(value) => setStateFilter(value as InstalledStateFilter)}
          options={(['all', 'running', 'stopped'] as const).map((value) => ({
            value,
            label: `${t(INSTALLED_STATE_LABELS[value])} ${stateCounts[value]}`,
          }))}
        />
      </Toolbar>

      {visible.length === 0 ? (
        <EmptyState className={styles.empty} title={t('plugin.search_empty')} />
      ) : (
        <RowReorder
          {...sortable.reorder}
          layout="grid"
          items={visible.map(pluginKey)}
          onStep={(key, direction) => {
            const index = visible.findIndex((plugin) => plugin.id === key);
            const neighbour = visible[index + direction];
            if (index >= 0 && neighbour) sortable.reorder.onMove(key, neighbour.id, direction < 0 ? 'before' : 'after');
          }}
        >
          <div className={`${styles['card-grid']} ${styles['installed-grid']}`}>
            <FilterTransition itemKeys={visible.map(pluginKey)}>
              {visible.map((plugin) => {
                const listing = catalog.get(plugin.id);
                // Only the registry that supplied the installed copy can say whose code it is.
                const origin = installedPluginOrigin(listing);
                const metadata = selectInstalledPluginMetadata(plugin, listing, lang);
                const name = metadata.name;
                const logo = plugin.logo || plugin.metadata?.logo || listing?.logo;
                const version = formatPluginVersion(plugin.metadata?.version || listing?.installed_version);
                const isUpdating = enabledMutation.isPending && enabledMutation.variables?.id === plugin.id;
                const isDeleting = deleteMutation.isPending && deleteMutation.variables === plugin.id;
                const canRefreshModels = isPluginRunning(plugin);
                const isRefreshingModels = refreshingModelIds.has(plugin.id);
                const isRowBusy = isDeleting || isRefreshingModels;
                const repositoryURL = safeExternalURL(plugin.repository_url || listing?.repository_url);
                const homepageURL = safeExternalURL(metadata.homepage);
                const hasHomepage = homepageURL !== undefined && homepageURL !== repositoryURL;
                const moreButton = (
                  <Button
                    size="sm"
                    variant="ghost" className="row-action-btn"
                    ref={(button) => {
                      if (button) moreButtonRefs.current.set(plugin.id, button);
                      else moreButtonRefs.current.delete(plugin.id);
                    }}
                    icon={<MoreOutlined />}
                    loading={isRowBusy}
                    disabled={isRowBusy}
                    data-tip={isRefreshingModels ? t('plugin.refresh_models_busy') : undefined}
                    aria-label={`${t('common.more')}: ${name}`}
                    aria-haspopup="menu"
                  />
                );
                const description = metadata.description?.trim() ?? '';
                const capabilities = [
                  origin && <PluginOriginBadge key="origin" origin={origin} />,
                  !plugin.registered && <Tag key="registered" size="small">{t('plugin.badge_not_registered')}</Tag>,
                  plugin.supports_oauth && <Tag key="oauth" size="small">{t('plugin.badge_auth_provider')}</Tag>,
                  plugin.supports_quota && <Tag key="quota" size="small">{t('plugin.badge_quota')}</Tag>,
                ].filter(Boolean);
                return (
                  <InstalledPluginCard
                    key={plugin.id}
                    id={plugin.id}
                    name={name}
                    isPhone={isPhone}
                    mark={<PluginLogo logo={logo} />}
                    heading={<span data-tip={name} data-tip-overflow="">{name}</span>}
                    subline={(
                      <MetaLine tone="quiet">
                        {version && <span className={styles['meta-strong']}>{version}</span>}
                        {metadata.author ?? ''}
                        {name !== plugin.id && <span className={styles['plugin-id']}>{plugin.id}</span>}
                      </MetaLine>
                    )}
                    aside={(
                      <div className="row-actions">
                        <Tooltip title={t('plugin.configure')}>
                          <Button
                            size="sm"
                            variant="ghost" className="row-action-btn"
                            icon={<SettingOutlined />}
                            disabled={isDeleting}
                            onClick={() => onConfigure(plugin)}
                            aria-label={t('plugin.configure_label', { name })}
                          />
                        </Tooltip>
                        {pendingDeleteId === plugin.id ? (
                          <ConfirmAction
                            open
                            title={t('plugin.delete_confirm_title', { name })}
                            description={t('plugin.delete_confirm_desc')}
                            onConfirm={() => {
                              setPendingDeleteId(null);
                              deleteMutation.mutate(plugin.id);
                            }}
                            onCancel={() => setPendingDeleteId(null)}
                            onOpenChange={(isOpen) => {
                              if (!isOpen) setPendingDeleteId(null);
                            }}
                            confirmLabel={t('plugin.delete')}
                            isDanger
                          >
                            {moreButton}
                          </ConfirmAction>
                        ) : (
                          <DropdownMenu>
                            <DropdownMenuTrigger render={moreButton} />
                            <DropdownMenuContent placement="bottomRight">
                              {(repositoryURL || hasHomepage) && (
                                <>
                                  <DropdownMenuGroup>
                                    {repositoryURL && (
                                      <DropdownMenuLinkItem
                                        icon={<GithubOutlined />}
                                        href={repositoryURL}
                                        target="_blank"
                                        rel="noreferrer noopener"
                                      >
                                        {t('plugin.open_repository')}
                                      </DropdownMenuLinkItem>
                                    )}
                                    {hasHomepage && (
                                      <DropdownMenuLinkItem
                                        icon={<ExternalLinkOutlined />}
                                        href={homepageURL}
                                        target="_blank"
                                        rel="noreferrer noopener"
                                      >
                                        {t('plugin.open_homepage')}
                                      </DropdownMenuLinkItem>
                                    )}
                                  </DropdownMenuGroup>
                                  <DropdownMenuSeparator />
                                </>
                              )}
                              <DropdownMenuGroup>
                                {canRefreshModels && (
                                  <DropdownMenuItem
                                    icon={<ReloadOutlined />}
                                    disabled={isDemo || isUpdating || isRefreshingModels}
                                    onClick={() => refreshModelsMutation.mutate({ id: plugin.id, name })}
                                  >
                                    {isDemo ? <Tooltip title={t('demo.blocked')}>{t('plugin.refresh_models')}</Tooltip> : t('plugin.refresh_models')}
                                  </DropdownMenuItem>
                                )}
                                <DropdownMenuItem
                                  icon={<DeleteOutlined />}
                                  danger
                                  disabled={isDemo || isUpdating || isRefreshingModels}
                                  onClick={() => setPendingDeleteId(plugin.id)}
                                >
                                  {isDemo ? <Tooltip title={t('demo.blocked')}>{t('plugin.delete')}</Tooltip> : t('plugin.delete')}
                                </DropdownMenuItem>
                              </DropdownMenuGroup>
                            </DropdownMenuContent>
                          </DropdownMenu>
                        )}
                      </div>
                    )}
                    footerStart={<PluginStateLabel plugin={plugin} isPluginSystemEnabled={isPluginSystemEnabled} />}
                    footerEnd={(
                      <>
                        {listing?.update_available && (
                          <Tooltip title={isDemo ? t('demo.blocked') : isStoreInstallBlocked(listing) === 'auth' ? t('plugin.auth_required_hint') : undefined}>
                            <Button
                              variant="ghost"
                              size="sm"
                              className={styles['update-button']}
                              icon={<UpgradeOutlined />}
                              disabled={isDemo || isRowBusy || isStoreInstallBlocked(listing) !== undefined}
                              onClick={() => setUpdating(listing)}
                              aria-label={t('plugin.update_label_to', { name, version: formatPluginVersion(listing.version) })}
                              data-testid="plugin-row-update"
                            >
                              {t('plugin.update_to', { version: formatPluginVersion(listing.version) })}
                            </Button>
                          </Tooltip>
                        )}
                        {isPhone && <RowContextHandle name={name} variant="inline" />}
                        <Switch
                          size="small"
                          checked={plugin.enabled}
                          loading={isUpdating}
                          disabled={isDemo || isRowBusy}
                          data-tip={isDemo ? t('demo.blocked') : undefined}
                          onChange={(checked) => enabledMutation.mutate({ id: plugin.id, enabled: checked })}
                          aria-label={t('plugin.toggle_label', { name })}
                        />
                      </>
                    )}
                  >
                    {description
                      ? <p className={styles['card-description']} data-tip={description} data-tip-overflow="">{description}</p>
                      : <p className={`${styles['card-description']} ${styles['card-description-muted']}`}>{t('plugin.no_description')}</p>}
                    <MetaLine tone="quiet" className={styles['card-facts']}>
                      {plugin.config_fields.length > 0 ? t('plugin.config_field_count', { n: plugin.config_fields.length }) : ''}
                      {!plugin.configured ? t('plugin.not_configured') : ''}
                    </MetaLine>
                    {capabilities.length > 0 && <div className={styles.tags}>{capabilities}</div>}
                  </InstalledPluginCard>
                );
              })}
            </FilterTransition>
          </div>
        </RowReorder>
      )}

      {bulkUpdates && <PluginUpdateAllModal entries={bulkUpdates} isPluginSystemEnabled={isPluginSystemEnabled} onClose={() => setBulkUpdates(null)} />}
      <PluginInstallModal
        entry={updating}
        isPluginSystemEnabled={isPluginSystemEnabled}
        onClose={() => setUpdating(null)}
        onOpenSettings={onOpenSettings}
        onConfigureGitHubToken={onConfigureGitHubToken}
      />
    </div>
  );
}

type InstalledPluginCardProps = Omit<EntityCardProps, 'name' | 'edge'> & {
  id: string;
  name: string;
  isPhone: boolean;
  /** What the card's head shows for the name: the name, completed by a tooltip when it is cut. */
  heading: React.ReactNode;
};

function InstalledPluginCard({ id, name, isPhone, heading, ...card }: InstalledPluginCardProps) {
  const { row, handle, isHeld } = useReorderRow(id);
  const filterMotion = useFilterItemMotion({ isHeld });
  return (
    <RowHandleContext.Provider value={handle}>
      <EntityCard
        {...filterMotion}
        {...card}
        {...row}
        name={heading}
        edge={!isPhone && <ReorderHandle {...handle} name={name} />}
        data-plugin-id={id}
      />
    </RowHandleContext.Provider>
  );
}
