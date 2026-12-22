import React from 'react';
import { useQuery } from '@tanstack/react-query';
import { Link } from 'react-router-dom';
import { cn } from '@/shared/lib/utils';
import { Button } from '@/shared/components/ui/button';
import { api, ApiError } from '../../shared/api/client';
import { QUERY_KEYS } from '../../shared/api/queryKeys';
import { AppDrawer } from '../../shared/components/common/AppDrawer';
import { CopyButton } from '../../shared/components/common/CopyButton';
import { recordPager } from '../../shared/components/common/DrawerPager';
import { EmptyState } from '../../shared/components/common/EmptyState';
import { PageHeader } from '../../shared/components/common/PageHeader';
import { CatalogSkeleton } from '../../shared/components/common/PageLoading';
import { SelectionBar } from '../../shared/components/common/SelectionBar';
import { LoadFailure, Notice, useToast } from '../../shared/components/feedback';
import { IconPickerModal } from '../../shared/components/IconPickerModal';
import { useDebouncedSearch } from '../../shared/hooks/useDebouncedSearch';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import { useModelIconOverrides } from '../../shared/hooks/useModelIconOverrides';
import { useProviderBranding } from '../../shared/hooks/useProviderBranding';
import { useViewSearchParams, type ViewChangeOptions } from '../../shared/hooks/useViewSearchParams';
import { useT } from '../../shared/i18n';
import { useIsRouteActive, useIsRoutePollingActive } from '../../shared/performance/routeContract';
import { resolveModelIconOverride } from '../../shared/types/modelIcons';
import { buildModelLedger, MODEL_REQUEST_FACET_QUERY, type ModelPricingTarget } from '../../shared/types/modelSquareLedger';
import { pickRows, type SelectionAnchor } from '../../shared/types/rowSelection';
import { isUsageFacetsResponse } from '../../shared/types/usageEvents';
import { copyText } from '../../shared/utils/clipboard';
import { useOpenPriceEditor } from '../pricing/components/PricingEditorContext';
import { PRICING_QUERY_KEYS } from '../pricing/components/pricingQueries';
import { CatalogRefresh } from './CatalogRefresh';
import { MakerRail, type RailLens } from './MakerRail';
import { ModelCompare } from './ModelCompare';
import { describeConnection, mergeConnectionKeys } from './modelConnections';
import { ModelDetails } from './ModelDetails';
import { ModelList, type ModelListHandle, type ModelListSection } from './ModelList';
import {
  buildModelListings,
  countMakers,
  filterModelListings,
  formatModelSort,
  groupByMaker,
  highlightPattern,
  isInScope,
  MODEL_CAPABILITIES,
  nextModelSort,
  OTHER_MAKERS,
  parseModelSort,
  searchPhrases,
  sortModelListings,
  type ModelScope,
  type ModelSortKey,
} from './modelListing';
import { knownManufacturer } from '../../shared/types/modelSquare';
import { MakerMark, modelIconOf } from './ModelMarks';
import { COMPARISON_LIMIT } from './modelSpecs';
import { ModelToolbar } from './ModelToolbar';
import styles from './ModelSquarePage.module.css';

const NO_SELECTION: ReadonlySet<string> = new Set();

function readScope(params: URLSearchParams): ModelScope {
  const maker = params.get('maker');
  if (maker) return { kind: 'maker', id: maker };
  const view = params.get('view');
  return view === 'used' || view === 'unpriced' ? { kind: view } : { kind: 'all' };
}

/**
 * Every name a client can call, as one list: found by typing, narrowed by the rail, compared down
 * its columns and read in full beside it.
 */
export const ModelSquarePage: React.FC = () => {
  const t = useT();
  const toast = useToast();
  const branding = useProviderBranding();
  const isPhone = useIsPhoneViewport();
  const isRouteActive = useIsRouteActive();
  const isPollingActive = useIsRoutePollingActive();
  const listRef = React.useRef<ModelListHandle>(null);
  const [params, setParams] = useViewSearchParams();

  const directory = useQuery({
    queryKey: QUERY_KEYS.modelSquare,
    queryFn: ({ signal }) => api.getModelSquare(signal),
    staleTime: 30_000,
    subscribed: isPollingActive,
    // Pick up the first background sweep promptly, then follow periodic cache refreshes.
    refetchInterval: query => (isPollingActive ? (query.state.data?.partial.includes('routes') ? 5_000 : 60_000) : false),
  });
  // Both neighbours are optional: a price book or request count that cannot be read leaves its
  // cells unstated and the directory itself untouched. The price book shares the pricing page's
  // cache, so a price saved in the editor reaches these rows without a read of their own.
  const pricing = useQuery({ queryKey: PRICING_QUERY_KEYS.book, queryFn: () => api.getPricing(), staleTime: 30_000, retry: false, subscribed: isPollingActive });
  const requests = useQuery({
    queryKey: ['model-square-requests'],
    queryFn: async ({ signal }) => {
      const response = await api.getUsageFacets(MODEL_REQUEST_FACET_QUERY, signal);
      if (!isUsageFacetsResponse(response)) throw new Error('usage facets response is incomplete');
      return response;
    },
    staleTime: 30_000,
    retry: false,
    subscribed: isPollingActive,
  });

  // A connection is listed once however many keys it has. Its prices are joined key by key, since
  // what a channel is known to serve is what each of its keys lists.
  const { served, standIn } = React.useMemo(() => (directory.data ? mergeConnectionKeys(directory.data, pricing.data?.providers) : { served: undefined, standIn: undefined }), [directory.data, pricing.data?.providers]);
  const listings = React.useMemo(() => (served ? buildModelListings(served) : []), [served]);
  const byIdentity = React.useMemo(() => new Map(listings.map(listing => [listing.identity, listing])), [listings]);
  const makers = React.useMemo(() => countMakers(listings), [listings]);
  const ledger = React.useMemo(
    () => buildModelLedger(listings.map(listing => listing.identity), pricing.data, requests.data, directory.data?.routes),
    [listings, pricing.data, requests.data, directory.data?.routes],
  );
  const connections = React.useMemo(
    () => new Map((served?.providers ?? []).map(provider => [provider.id, describeConnection(provider, branding)])),
    [served, branding],
  );
  const connectionList = React.useMemo(() => [...connections.values()], [connections]);

  // The view lives in the address; the search is drawn from the box itself and settles there.
  const scope = readScope(params);
  const scopeKey = scope.kind === 'maker' ? scope.id : scope.kind;
  const sortKey = params.get('sort') ?? '';
  const sort = React.useMemo(() => parseModelSort(sortKey), [sortKey]);
  const capabilityKey = params.get('can') ?? '';
  const capabilities = React.useMemo(() => {
    const wanted = capabilityKey.split(',');
    return MODEL_CAPABILITIES.filter(capability => wanted.includes(capability));
  }, [capabilityKey]);
  const via = params.get('via') ?? '';
  const connection = connections.get(standIn?.get(via) ?? via);
  const change = (edit: (next: URLSearchParams) => void, options?: ViewChangeOptions) => {
    setParams(current => {
      const next = new URLSearchParams(current);
      edit(next);
      return next;
    }, options);
  };
  const changeParam = (name: string, value: string) => {
    listRef.current?.rewind();
    change(next => { if (value) next.set(name, value); else next.delete(name); });
  };
  const [searchReset, setSearchReset] = React.useState(0);
  // Typing a search is one step of Back; choosing a maker is another.
  const [search, setSearch] = useDebouncedSearch(params.get('q') ?? '', text => change(next => { if (text) next.set('q', text); else next.delete('q'); }, { coalesce: 'q' }), searchReset);
  // The box answers every keystroke at once; the list follows as soon as the browser has a moment.
  const query = React.useDeferredValue(search);
  const highlight = React.useMemo(() => highlightPattern(query), [query]);

  const connectionId = connection?.id ?? '';
  const narrowed = React.useMemo(
    () => filterModelListings(listings, { phrases: searchPhrases(query), capabilities, connection: connectionId }),
    [listings, query, capabilities, connectionId],
  );
  // Each entry counts what the search leaves, so a count is what choosing that entry will list.
  const tally = React.useMemo(() => {
    const bySection = new Map<string, number>();
    let used = 0;
    let unpriced = 0;
    for (const listing of narrowed) {
      bySection.set(listing.section, (bySection.get(listing.section) ?? 0) + 1);
      if (isInScope(listing, { kind: 'used' }, ledger.entryFor)) used += 1;
      if (isInScope(listing, { kind: 'unpriced' }, ledger.entryFor)) unpriced += 1;
    }
    return { bySection, used, unpriced };
  }, [ledger, narrowed]);
  const countOf = React.useCallback((id: string) => tally.bySection.get(id) ?? 0, [tally]);
  const isGrouped = scope.kind !== 'maker' && scope.kind !== 'used' && !sort;
  const isByRequests = sort ? sort.key === 'requests' : scope.kind === 'used';
  const groups = React.useMemo(() => {
    const current: ModelScope = scopeKey === 'all' || scopeKey === 'used' || scopeKey === 'unpriced' ? { kind: scopeKey } : { kind: 'maker', id: scopeKey };
    const inScope = current.kind === 'all' ? narrowed : narrowed.filter(listing => isInScope(listing, current, ledger.entryFor));
    if (isGrouped) return groupByMaker(inScope, makers);
    // What is in use reads busiest first until a column says otherwise.
    const order = sort ?? (current.kind === 'used' ? { key: 'requests', isDescending: true } as const : undefined);
    return inScope.length > 0 ? [{ id: scopeKey, listings: order ? sortModelListings(inScope, order, ledger.entryFor) : inScope }] : [];
  }, [isGrouped, ledger, makers, narrowed, scopeKey, sort]);
  const shown = React.useMemo(() => groups.flatMap(group => group.listings), [groups]);
  const shownKeys = React.useMemo(() => shown.map(listing => listing.identity), [shown]);

  const lenses = React.useMemo<readonly RailLens[]>(() => [
    { kind: 'all', label: t('models.all'), count: narrowed.length },
    { kind: 'used', label: t('models.in_use'), count: requests.data && tally.used },
    { kind: 'unpriced', label: t('models.unpriced'), count: pricing.data && tally.unpriced },
  ], [narrowed.length, pricing.data, requests.data, t, tally]);
  const activeMaker = scope.kind !== 'maker' ? undefined : makers.some(item => item.id === scope.id) ? scope.id : OTHER_MAKERS;
  const changeScope = (next: ModelScope) => {
    listRef.current?.rewind();
    change(view => {
      view.delete('maker');
      view.delete('view');
      if (next.kind === 'maker') view.set('maker', next.id);
      else if (next.kind !== 'all') view.set('view', next.kind);
    });
  };
  const changeSort = (key?: ModelSortKey) => {
    const next = key && nextModelSort(sort, key);
    changeParam('sort', next ? formatModelSort(next) : '');
  };
  // The list and the rail are drawn from the settled view, so a keystroke must not hand them new
  // handlers: these stay the same functions and act on the render in force.
  const latest = React.useRef({ changeScope, changeSort });
  React.useLayoutEffect(() => { latest.current = { changeScope, changeSort }; });
  const onScope = React.useCallback((next: ModelScope) => latest.current.changeScope(next), []);
  const onSort = React.useCallback((key?: ModelSortKey) => latest.current.changeSort(key), []);
  const clearNarrowing = () => {
    setSearchReset(count => count + 1);
    listRef.current?.rewind();
    change(next => { for (const name of ['q', 'can', 'via', 'maker', 'view']) next.delete(name); });
  };

  const lensLabel = lenses.find(lens => lens.kind === scope.kind)?.label;
  const sections = React.useMemo<readonly ModelListSection[]>(() => groups.map(group => ({
    id: group.id,
    listings: group.listings,
    heading: lensLabel === undefined || isGrouped
      ? <><MakerMark section={group.id} size={20} /><span className="glyph-label">{group.id === OTHER_MAKERS ? t('models.other_makers') : knownManufacturer(group.id)?.name ?? group.id}</span></>
      : <span className="glyph-label">{lensLabel}</span>,
  })), [groups, isGrouped, lensLabel, t]);

  // Reading one name in full.
  const [openIdentity, setOpenIdentity] = React.useState<string>();
  const opened = openIdentity === undefined ? undefined : byIdentity.get(openIdentity);
  const closeDetails = React.useCallback(() => setOpenIdentity(undefined), []);
  const step = (identity: string) => {
    setOpenIdentity(identity);
    // The row the drawer shows is the row the reader comes back to.
    listRef.current?.reveal(identity);
    const body = detailsRef.current?.closest('[data-slot="sheet-body"]');
    if (body) body.scrollTop = 0;
  };
  const detailsRef = React.useRef<HTMLDivElement>(null);
  const siblings = React.useMemo(() => {
    const reference = opened?.entry.profiles.length === 1 ? opened.entry.profiles[0].metadata?.id : undefined;
    if (!opened || !reference) return [];
    return listings.filter(listing => listing !== opened && listing.entry.profiles.length === 1 && listing.entry.profiles[0].metadata?.id === reference);
  }, [listings, opened]);

  // `?model=` opens one name and is spent as it does; a name no longer advertised becomes a search.
  const requested = params.get('model');
  React.useEffect(() => {
    if (!requested || !isRouteActive || !directory.data) return;
    if (byIdentity.has(requested)) {
      setOpenIdentity(requested);
      listRef.current?.reveal(requested);
    }
    change(next => {
      next.delete('model');
      if (!byIdentity.has(requested)) next.set('q', requested);
    }, { replace: true });
  }, [requested, isRouteActive, directory.data, byIdentity]);

  // Choosing several.
  const [selected, setSelected] = React.useState(NO_SELECTION);
  const [isChoosing, setIsChoosing] = React.useState(false);
  const anchor = React.useRef<SelectionAnchor<string> | null>(null);
  const isSelecting = isChoosing || selected.size > 0;
  const shownKeysRef = React.useRef(shownKeys);
  React.useLayoutEffect(() => { shownKeysRef.current = shownKeys; });
  // Two picks can land before one render, so each starts from the last one made.
  const selectedRef = React.useRef(selected);
  const choose = React.useCallback((next: ReadonlySet<string>) => {
    selectedRef.current = next;
    setSelected(next);
  }, []);
  const pick = React.useCallback((identity: string, isRange: boolean) => {
    const next = pickRows(selectedRef.current, shownKeysRef.current, identity, anchor.current, isRange);
    anchor.current = next.anchor;
    choose(next.selected);
  }, [choose]);
  const endSelection = () => {
    choose(NO_SELECTION);
    setIsChoosing(false);
    anchor.current = null;
  };
  const chosen = React.useMemo(() => [...selected].flatMap(identity => byIdentity.get(identity) ?? []), [byIdentity, selected]);
  // What is copied is the advertised call name - what a client is configured with - never the
  // catalog's display name or the upstream a connection maps it to.
  const copyName = React.useCallback(async (identity: string) => {
    const hasCopied = await copyText(identity);
    if (!hasCopied) toast.error(t('common.copy_failed'));
    return hasCopied;
  }, [t, toast]);
  const [isComparing, setIsComparing] = React.useState(false);
  const canCompare = chosen.length >= 2 && chosen.length <= COMPARISON_LIMIT;
  const copyChosen = async () => {
    if (await copyText(chosen.map(listing => listing.identity).join('\n'))) toast.success(t('models.copied_names', { count: chosen.length }));
    else toast.error(t('common.copy_failed'));
  };

  // Pricing hands off to the shared editor; a name priced per connection chooses in the details first.
  const openEditor = useOpenPriceEditor();
  const ledgerRef = React.useRef(ledger);
  React.useLayoutEffect(() => { ledgerRef.current = ledger; }, [ledger]);
  const setPrice = React.useMemo(() => {
    if (!openEditor) return undefined;
    return (identity: string) => {
      const targets = ledgerRef.current.entryFor(identity).pricingTargets;
      if (targets.length === 1) openEditor(targets[0].model, targets[0]);
      else if (targets.length > 1) setOpenIdentity(identity);
    };
  }, [openEditor]);
  // The editor takes over from the details rather than opening a second drawer over them.
  const priceFromDetails = openEditor ? (target: ModelPricingTarget) => {
    closeDetails();
    openEditor(target.model, target);
  } : undefined;

  const { modelIcons, writeModelIcon, resetModelIcon } = useModelIconOverrides();
  const [iconTarget, setIconTarget] = React.useState<string>();
  const [hasOpenedIconPicker, setHasOpenedIconPicker] = React.useState(false);
  const iconListing = iconTarget === undefined ? undefined : byIdentity.get(iconTarget);
  const pickIcon = (identity: string) => {
    setHasOpenedIconPicker(true);
    setIconTarget(identity);
  };
  // A failed write keeps the picker open; usePreference has already reported why.
  const saveIcon = async (icon?: string) => {
    if (iconTarget === undefined) return false;
    const { ok } = await (icon === undefined ? resetModelIcon(iconTarget) : writeModelIcon(iconTarget, icon));
    if (ok) toast.success(t(icon === undefined ? 'models.icon_reset' : 'models.icon_saved'));
    return ok;
  };

  React.useEffect(() => {
    if (isRouteActive) return;
    setOpenIdentity(undefined);
    setIconTarget(undefined);
    setIsComparing(false);
  }, [isRouteActive]);

  const errorCode = directory.error instanceof ApiError ? (directory.error.data as { code?: string })?.code : undefined;
  const needsKey = errorCode === 'client_key_required' || errorCode === 'client_key_missing';
  const refresh = <CatalogRefresh onReread={() => Promise.all([directory.refetch(), pricing.refetch(), requests.refetch()])} />;
  const hasList = listings.length > 0;

  return (
    <div className={cn(styles.page, 'terminal-page', 'model-square-page')}>
      <PageHeader title={t('nav.model_square')} actions={refresh} mobileActions={hasList ? null : refresh} />
      {directory.isError && (
        <LoadFailure
          title={t(needsKey ? 'models.key_required' : 'models.load_failed')}
          error={directory.error}
          onRetry={() => void directory.refetch()}
        />
      )}
      {needsKey && <Link to="/api-keys">{t('models.manage_keys')}</Link>}
      {directory.isPending ? <CatalogSkeleton hasHeader={false} /> : directory.data && (
        <>
          {directory.data.partial.length > 0 && <Notice tone="warning" title={t('models.provenance_partial')} />}
          {!hasList ? (
            <EmptyState className={styles.empty} title={t('models.empty')}><Link to="/api-connections">{t('models.manage_connections')}</Link></EmptyState>
          ) : (
            <div className={styles.workspace}>
              <div className={styles.columns}>
                <MakerRail lenses={lenses} makers={makers} countOf={countOf} lens={scope.kind === 'maker' ? undefined : scope.kind} activeMaker={activeMaker} onScope={onScope} />
                <div className={styles.main}>
                  <div className={styles.dock}>
                    <ModelToolbar
                      search={search}
                      onSearch={text => { listRef.current?.rewind(); setSearch(text); }}
                      capabilities={capabilities}
                      onCapabilities={next => changeParam('can', next.join(','))}
                      connections={connectionList}
                      connection={connection}
                      onConnection={id => changeParam('via', id)}
                      onClear={() => { listRef.current?.rewind(); change(next => { next.delete('can'); next.delete('via'); }); }}
                      isSelecting={isSelecting}
                      onSelecting={isOn => (isOn ? setIsChoosing(true) : endSelection())}
                      tools={isPhone && refresh}
                      sorting={isPhone ? { sort, onSort: changeSort } : undefined}
                      status={t('models.showing', { shown: shown.length, total: listings.length })}
                    />
                  </div>
                  {shown.length === 0 ? (
                    <EmptyState className={styles.empty} title={t('models.no_results')}><Button onClick={clearNarrowing}>{t('models.clear_filters')}</Button></EmptyState>
                  ) : (
                    <ModelList
                      ref={listRef}
                      label={t('nav.model_square')}
                      sections={sections}
                      ledger={ledger}
                      connections={connections}
                      modelIcons={modelIcons}
                      highlight={highlight}
                      sort={sort}
                      onSort={onSort}
                      isByRequests={isByRequests}
                      openIdentity={openIdentity}
                      selected={selected}
                      isSelecting={isSelecting}
                      onOpen={setOpenIdentity}
                      onCopy={copyName}
                      onPick={pick}
                      onSetPrice={setPrice}
                      isPhone={isPhone}
                    />
                  )}
                  {isSelecting && (
                    <div className={styles.selection}>
                      <SelectionBar
                        label={t('models.selection')}
                        summary={t('models.selected_count', { count: chosen.length })}
                        note={chosen.length > COMPARISON_LIMIT && t('models.compare_limit', { count: COMPARISON_LIMIT })}
                        onClear={endSelection}
                        clearLabel={t('models.end_selection')}
                      >
                        <Button size="sm" variant="ghost" disabled={chosen.length === 0} onClick={() => void copyChosen()}>{t('models.copy_names')}</Button>
                        <Button size="sm" variant="primary" disabled={!canCompare} onClick={() => setIsComparing(true)} data-testid="model-compare-open">{t('models.compare')}</Button>
                      </SelectionBar>
                    </div>
                  )}
                </div>
              </div>
            </div>
          )}
        </>
      )}
      <AppDrawer
        widthKey="model_details"
        title={<span className={styles['drawer-title']}>{opened?.identity ?? ''}</span>}
        extra={opened && <CopyButton text={opened.identity} label={t('models.copy_model')} size="default" />}
        open={isRouteActive && opened !== undefined}
        onClose={closeDetails}
        pager={recordPager(shownKeys, openIdentity, step)}
        record={openIdentity}
        destroyOnHidden
      >
        {opened && (
          <div ref={detailsRef}>
            <ModelDetails
              key={opened.identity}
              listing={opened}
              ledger={ledger.entryFor(opened.identity)}
              iconId={modelIconOf(opened, modelIcons)}
              connections={connections}
              pricing={pricing.data}
              siblings={siblings}
              onOpen={step}
              onPickIcon={() => pickIcon(opened.identity)}
              onSetPrice={priceFromDetails}
            />
          </div>
        )}
      </AppDrawer>
      <ModelCompare open={isRouteActive && isComparing && canCompare} listings={chosen} ledger={ledger} modelIcons={modelIcons} onClose={() => setIsComparing(false)} />
      {hasOpenedIconPicker && (
        <IconPickerModal
          open={isRouteActive && iconTarget !== undefined}
          title={t('models.icon_picker_title')}
          currentIcon={iconListing && modelIconOf(iconListing, modelIcons)}
          // Only the name's own choice can be reset; an icon inherited from its upstream is that model's to change.
          canReset={iconTarget !== undefined && resolveModelIconOverride(modelIcons, iconTarget) !== undefined}
          onSelect={saveIcon}
          onReset={() => saveIcon()}
          onClose={() => setIconTarget(undefined)}
        />
      )}
    </div>
  );
};
