import React from 'react';
import { cn } from '@/shared/lib/utils';
import { MetaLine } from '../../shared/components/common/MetaLine';
import { useNavigate, useSearchParams } from 'react-router-dom';
import { Button } from '@/shared/components/ui/button';
import { Segmented } from '@/shared/components/ui/segmented';
import { CodeLinesPlaceholder } from '../../shared/components/common/ContentPlaceholder';
import { SuspenseFallback, WorkbenchSkeleton } from '../../shared/components/common/PageLoading';
import {
  ApiOutlined,
  AppstoreOutlined,
  ArrowLeftOutlined,
  ExperimentOutlined,
  FullscreenOutlined,
  CodeOutlined,
  FormatPainterOutlined,
  GlobalOutlined,
  KeyOutlined,
  NodeIndexOutlined,
  ProfileOutlined,
  ReloadOutlined,
  SearchOutlined,
  WrapTextOutlined,
} from '../../shared/components/icons';
import { useT } from '../../shared/i18n';
import { useTheme } from '../../shared/theme/ThemeContext';
import { ConfigDirtyBar } from './components/ConfigDirtyBar';
import { ConfigSaveDialog } from './components/ConfigSaveDialog';
import { useConfigDraft } from './components/useConfigDraft';
import { ConfigBackupsButton } from './components/ConfigBackupsButton';
import { ConfigOutline, type ConfigOutlineEntry } from './components/ConfigOutline';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import { isMotionReduced } from '../../shared/utils/motionPreference';
import { useVisibleViewport } from '../../shared/hooks/useVisibleViewport';
import { useFocusedRegion } from '../../shared/hooks/useFocusedRegion';
import { resolveSourceWrap, type SourceWrap } from './components/sourceWrap';
import { ActionMenu } from '../../shared/components/common/ActionMenu';
import { ConfigChangesButton } from './components/ConfigChangesButton';
import { ConfigGroupPanel } from './components/ConfigGroupPanel';
import { isDrawn, lightSettingRow } from '../../shared/utils/settingArrival';
import { focusFieldControl, focusGroup } from './components/fieldFocus';
import { configField, configGroupOf, fieldRowId, groupAnchorId, searchConfigFields } from './components/configFields';

const YamlSourceEditor = React.lazy(() => import('./components/YamlSourceEditor'));
import { parseDocument } from 'yaml';
import {
  CONFIG_SECTIONS,
  CONFIG_GROUPS,
  getGroupsForSection,
  type ConfigFieldDefinition,
  type ConfigGroupDefinition,
  type ConfigSectionId,
} from '../../shared/types/configSchema';
import { LoadFailure, Notice, useToast } from '../../shared/components/feedback';
import { LobeIcon } from '../../shared/components/LobeIcon';
import { SearchInput } from '../../shared/components/common/SearchInput';
import { SectionHeading } from '../../shared/components/common/SectionHeading';
import { StatusLabel } from '../../shared/components/common/StatusLabel';
import { CopyButton } from '../../shared/components/common/CopyButton';
import { ToolButton } from '../../shared/components/common/ToolButton';
import { useSectionEntrance, Workbench } from '../../shared/components/common/Workbench';
import './components/config.css';
import { AppModal } from '../../shared/components/common/AppModal';
import { DepartureGuard } from '../../shared/components/common/DepartureGuard';

/** A brand's mark in the rail takes the rail's own ink, like the glyphs beside it. */
const RAIL_MARK = { size: 16, variant: 'mono', style: { color: 'currentColor' } } as const;

const SECTION_ICONS: Readonly<Record<ConfigSectionId, React.ReactNode>> = {
  connectivity: <KeyOutlined />,
  network: <GlobalOutlined />,
  logging: <ProfileOutlined />,
  streaming: <NodeIndexOutlined />,
  codex: <LobeIcon iconId="Codex" {...RAIL_MARK} />,
  claude: <LobeIcon iconId="Claude" {...RAIL_MARK} />,
  antigravity: <LobeIcon iconId="Antigravity" {...RAIL_MARK} />,
  providers: <ApiOutlined />,
  advanced: <ExperimentOutlined />,
  payload: <CodeOutlined />,
};

/** Where a link, a search result or a listed change leads: a group's caption, or one setting. */
interface ConfigDestination {
  sectionId: ConfigSectionId;
  elementId: string;
  /** Where to land when that is folded away, as the settings under a switch that is off are. */
  fallbackId?: string;
  /** The setting to put the caret in, for a jump to one. */
  fieldId?: string;
}

export const ConfigPage: React.FC = () => {
  const t = useT();
  const toast = useToast();
  const { theme } = useTheme();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const draft = useConfigDraft();
  const isPhone = useIsPhoneViewport();
  const [isSourceFocused, setIsSourceFocused] = React.useState(false);
  const [wordWrapOverride, setWordWrapOverride] = React.useState<SourceWrap | null>(null);
  const configRef = React.useRef<HTMLDivElement>(null);
  const sourceRef = React.useRef<HTMLDivElement>(null);
  const sourceFocusTriggerRef = React.useRef<HTMLButtonElement>(null);
  const visibleViewport = useVisibleViewport(isPhone || isSourceFocused);
  useFocusedRegion(isSourceFocused, sourceRef);

  const {
    editorRef,
    viewMode,
    activeSection,
    setActiveSection,
    searchQuery,
    setSearchQuery,
    configQuery,
    rawYaml,
    setRawYaml,
    conflictState,
    setConflictState,
    docRef,
    isDirty,
    changes,
    changedFieldIds,
    revertField,
    storedLayout,
    reloadAfterConflict,
    reloadBaseline,
    isReadingSource,
    saveMutation,
    showErrorFeedback,
    handleDiscardChanges,
    blockingPayloadIssuesCount,
    firstFieldErrorMessage,
    hasYamlErrors,
    saveReview,
    cancelSaveReview,
    requestSaveConfirmation,
    handleViewModeChange,
  } = draft;

  // The conflict dialog closes onto an editor that rests for the read and cannot take focus back yet.
  const shouldFocusEditorRef = React.useRef(false);
  React.useEffect(() => {
    if (isReadingSource || !shouldFocusEditorRef.current) return;
    shouldFocusEditorRef.current = false;
    editorRef.current?.focus();
  }, [editorRef, isReadingSource]);

  const measureSourceHeight = React.useCallback(() => {
    const source = sourceRef.current;
    if (!source || !isPhone || isSourceFocused) return;
    const dirtyHeight = Number.parseFloat(configRef.current?.style.getPropertyValue('--config-dirty-height') ?? '0') || 0;
    const availableHeight = visibleViewport.height - Math.max(0, source.getBoundingClientRect().top - visibleViewport.top) - dirtyHeight - 24;
    source.style.setProperty('--source-available-height', `${Math.max(240, availableHeight)}px`);
  }, [isPhone, isSourceFocused, visibleViewport]);
  const measureToolbarAndSource = React.useCallback(() => {
    const page = configRef.current;
    const toolbar = page?.querySelector('.config-toolbar');
    if (page && toolbar && !isPhone) {
      page.style.setProperty('--config-toolbar-height', `${Math.round(toolbar.getBoundingClientRect().height)}px`);
    }
    measureSourceHeight();
  }, [isPhone, measureSourceHeight]);

  React.useLayoutEffect(() => {
    measureToolbarAndSource();
    const toolbar = configRef.current?.querySelector('.config-toolbar');
    if (!toolbar) return;
    const observer = new ResizeObserver(measureToolbarAndSource);
    observer.observe(toolbar);
    return () => observer.disconnect();
  }, [measureToolbarAndSource, viewMode, isPhone]);

  const scrollConfigToTop = React.useCallback(() => {
    const scroller = configRef.current?.closest('.app-content');
    if (scroller && scroller.scrollTop > 0) {
      scroller.scrollTo({ top: 0, behavior: 'auto' });
    }
  }, []);

  const [destination, setDestination] = React.useState<ConfigDestination | null>(null);
  const latestView = React.useRef({ viewMode, handleViewModeChange });
  latestView.current = { viewMode, handleViewModeChange };
  const goTo = React.useCallback(async (next: ConfigDestination) => {
    // The source view has no settings to land on, so the way there leads through the visual one,
    // which asks before it lets go of edited text.
    const view = latestView.current;
    if (view.viewMode === 'source' && !(await view.handleViewModeChange('visual'))) return;
    setSearchQuery('');
    setActiveSection(next.sectionId);
    setDestination({ ...next });
  }, [setActiveSection, setSearchQuery]);
  const goToGroup = React.useCallback((group: ConfigGroupDefinition) => {
    void goTo({ sectionId: group.sectionId, elementId: groupAnchorId(group.id) });
  }, [goTo]);
  const goToField = React.useCallback((field: ConfigFieldDefinition) => {
    const group = configGroupOf(field.id);
    // The payload rules are drawn as rule cards and the keys live on their own page: the group is
    // as close as a link can land.
    if (group && group.variant !== 'rows' && group.variant !== 'switched') goToGroup(group);
    else void goTo({ sectionId: field.sectionId, elementId: fieldRowId(field.id), fallbackId: group && groupAnchorId(group.id), fieldId: field.id });
  }, [goTo, goToGroup]);

  const requestedSection = searchParams.get('section');
  const requestedGroup = searchParams.get('group');
  const requestedField = searchParams.get('field');
  React.useEffect(() => {
    if (!requestedSection && !requestedGroup && !requestedField) return;
    const field = requestedField ? configField(requestedField) : undefined;
    const group = CONFIG_GROUPS.find((entry) => entry.id === requestedGroup);
    const section = CONFIG_SECTIONS.find((entry) => entry.id === requestedSection);
    if (field) goToField(field);
    else if (group) goToGroup(group);
    else if (section) {
      setActiveSection(section.id);
      setSearchQuery('');
    }
    const next = new URLSearchParams(searchParams);
    for (const key of ['section', 'group', 'field']) next.delete(key);
    setSearchParams(next, { replace: true });
  }, [requestedSection, requestedGroup, requestedField, searchParams, setActiveSection, setSearchParams, setSearchQuery, goToField, goToGroup]);

  React.useEffect(() => {
    if (!isDirty) return undefined;
    const warn = (event: BeforeUnloadEvent) => { event.preventDefault(); };
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [isDirty]);

  const wasSearchEmpty = React.useRef(true);
  React.useEffect(() => {
    const isEmpty = searchQuery.trim() === '';
    if (wasSearchEmpty.current !== isEmpty) {
      wasSearchEmpty.current = isEmpty;
      scrollConfigToTop();
    }
  }, [searchQuery, scrollConfigToTop]);

  const prevViewMode = React.useRef(viewMode);
  React.useEffect(() => {
    if (prevViewMode.current !== viewMode) {
      prevViewMode.current = viewMode;
      scrollConfigToTop();
    }
  }, [viewMode, scrollConfigToTop]);

  // Declared after the two effects that return the page to its top: a jump that also closes a search
  // or changes the view has to have the last word on where the page stands.
  React.useEffect(() => {
    if (!destination) return;
    if (configQuery.isPending && !rawYaml) return;
    setDestination(null);
    if (viewMode !== 'visual' || activeSection !== destination.sectionId || searchQuery.trim() !== '') return;
    const row = document.getElementById(destination.elementId);
    const target = row && isDrawn(row) ? row : null;
    const element = target ?? (destination.fallbackId ? document.getElementById(destination.fallbackId) : null);
    if (!element) return;
    element.scrollIntoView({
      behavior: isMotionReduced() ? 'auto' : 'smooth',
      block: target && destination.fieldId ? 'center' : 'start',
    });
    if (target && destination.fieldId) {
      focusFieldControl(destination.fieldId);
      lightSettingRow(element);
    } else {
      focusGroup(element);
    }
  }, [destination, activeSection, configQuery.isPending, rawYaml, searchQuery, viewMode]);

  const updateDirtyHeight = React.useCallback((height: number) => {
    configRef.current?.style.setProperty('--config-dirty-height', `${height}px`);
    measureSourceHeight();
  }, [measureSourceHeight]);
  const wordWrap = resolveSourceWrap(isPhone, wordWrapOverride);
  const isWrapped = wordWrap === 'on';
  React.useEffect(() => {
    if (viewMode !== 'source') {
      setIsSourceFocused(false);
      setWordWrapOverride(null);
    }
  }, [viewMode]);
  const wasSourceFocused = React.useRef(false);
  React.useLayoutEffect(() => {
    if (isSourceFocused) editorRef.current?.focus();
    else if (wasSourceFocused.current) sourceFocusTriggerRef.current?.focus({ preventScroll: true });
    wasSourceFocused.current = isSourceFocused;
  }, [isSourceFocused, editorRef]);

  const currentSectionDef = React.useMemo(() => {
    return CONFIG_SECTIONS.find((s) => s.id === activeSection) ?? CONFIG_SECTIONS[0];
  }, [activeSection]);

  const searchMatchedGroups = React.useMemo(() => searchConfigFields(searchQuery, t), [searchQuery, t]);

  const totalSearchMatches = React.useMemo(() => {
    return searchMatchedGroups.reduce((acc, g) => acc + g.matchedFieldIds.length, 0);
  }, [searchMatchedGroups]);

  const changedSectionIds = React.useMemo(() => new Set(changes.map((change) => change.sectionId)), [changes]);

  const sectionGroups = React.useMemo(() => getGroupsForSection(activeSection), [activeSection]);
  const entrance = useSectionEntrance(CONFIG_SECTIONS.indexOf(currentSectionDef));
  const outlineEntries = React.useMemo<ConfigOutlineEntry[]>(() => {
    const toEntry = (grp: ConfigGroupDefinition, fieldIds: string[]) => ({
      id: grp.id,
      label: t(grp.labelKey),
      count: fieldIds.length,
      isDirty: grp.fieldIds.some((fid) => changedFieldIds.has(fid)),
    });
    if (searchQuery) return searchMatchedGroups.map((sg) => toEntry(sg.group, sg.matchedFieldIds));
    return sectionGroups
      .map((grp) => toEntry(grp, grp.fieldIds.filter((fid) => configField(fid) !== undefined)))
      .filter((entry) => entry.count > 0);
  }, [searchQuery, searchMatchedGroups, sectionGroups, changedFieldIds, t]);

  const mainRef = React.useRef<HTMLElement>(null);
  /** On to the setting that was put back, or to the settings on screen where it is not among them. */
  const focusAfterLastUndo = React.useCallback((field: ConfigFieldDefinition) => {
    if (!focusFieldControl(field.id) && mainRef.current) focusGroup(mainRef.current);
  }, []);

  const manageApiKeys = React.useCallback(() => navigate('/api-keys'), [navigate]);

  const sourceTools = (
    <>
      <Button
        size="sm"
        icon={<FormatPainterOutlined />}
        disabled={!rawYaml}
        onClick={() => {
          if (!editorRef.current) return;
          editorRef.current.formatDocument()
            .then(() => toast.success(t('cfg.source_format_success')))
            .catch((error: unknown) => {
              const reason = error instanceof Error ? error.message : '';
              toast.error(reason ? `${t('cfg.source_format_error')}: ${reason}` : t('cfg.source_format_error'));
            });
        }}
      >
        {t('cfg.source_format')}
      </Button>
      <CopyButton showLabel text={rawYaml} label={t('cfg.source_copy')} disabled={!rawYaml} />
    </>
  );
  const sourceMeta = viewMode === 'source' && (
    <MetaLine className="text-caption">
      <span className="tabular-nums">{`${(new Blob([rawYaml]).size / 1024).toFixed(1)} KB`}</span>
      {t('cfg.lines_count', { n: rawYaml.split('\n').length })}
    </MetaLine>
  );
  const sourceMenu = (
    <ActionMenu label={t('cfg.source_tools')}>
      {sourceTools}
      <span className="menu-label">{sourceMeta}</span>
    </ActionMenu>
  );
  return (
    <div ref={configRef} className={`terminal-page config-page${isDirty ? ' has-dirty-bar' : ''}`}>
      {/* Desktop tools align with the shell; phones reserve the top for status and mode. */}
      {isPhone ? (
        <div className="config-toolbar config-toolbar-phone">
          <div className="config-toolbar-left">
            <h1 className="sr-only">{t('nav.config')}</h1>
            <span className="config-phone-status" role="status">
              {configQuery.isError ? t('cfg.status_error') : configQuery.isPending && !rawYaml ? t('cfg.status_loading') : isDirty ? t('cfg.source_dirty') : t('cfg.source_clean')}
            </span>
            <div className="config-phone-tools">
              <Segmented
                size="sm"
                value={viewMode}
                disabled={saveMutation.isPending}
                onChange={(value) => void handleViewModeChange(value as 'visual' | 'source')}
                options={[
                  { value: 'visual', label: t('cfg.mode_visual'), icon: <AppstoreOutlined /> },
                  { value: 'source', label: t('cfg.mode_source'), icon: <CodeOutlined /> },
                ]}
              />
              <ActionMenu label={t('cfg.tools')}>
                <ConfigBackupsButton isDirty={isDirty} isDisabled={isReadingSource} onRestored={reloadBaseline} />
                <ToolButton icon={<ReloadOutlined />} label={t('cfg.reload')} disabled={isDirty || configQuery.isFetching || isReadingSource} onClick={() => void configQuery.refetch()} />
                <span className="menu-label">
                  {isDirty ? t('cfg.source_dirty') : t('cfg.source_clean')}
                </span>
              </ActionMenu>
            </div>
          </div>
          {viewMode === 'visual' && (
            <SearchInput
              className="config-search-input"
              label={t('cfg.search_placeholder')}
              value={searchQuery}
              onChange={setSearchQuery}
            />
          )}
        </div>
      ) : (
        <div className="config-toolbar">
          <div className="config-toolbar-inner">
            <div className="config-toolbar-left">
              <h1 className="terminal-title">{t('nav.config')}</h1>
              <div className="config-toolbar-meta">
                {configQuery.isPending && !rawYaml ? (
                  <StatusLabel tone="neutral">{t('cfg.status_loading')}</StatusLabel>
                ) : configQuery.isError && !rawYaml ? (
                  <StatusLabel tone="danger">{t('cfg.status_error')}</StatusLabel>
                ) : configQuery.isError && rawYaml ? (
                  <StatusLabel tone="warn">{t('cfg.status_stale')}</StatusLabel>
                ) : isDirty ? (
                  <StatusLabel tone="warn">{t('cfg.source_dirty')}</StatusLabel>
                ) : (
                  <StatusLabel tone="success">{t('cfg.source_clean')}</StatusLabel>
                )}
              </div>
            </div>

            <div className="config-toolbar-actions">
              {viewMode === 'visual' && (
                <SearchInput
                  className="config-search-input"
                  label={t('cfg.search_placeholder')}
                  value={searchQuery}
                  onChange={setSearchQuery}
                />
              )}

              <Segmented
                value={viewMode}
                disabled={saveMutation.isPending}
                onChange={(val) => void handleViewModeChange(val as 'visual' | 'source')}
                options={[
                  { value: 'visual', label: t('cfg.mode_visual'), icon: <AppstoreOutlined /> },
                  { value: 'source', label: t('cfg.mode_source'), icon: <CodeOutlined /> },
                ]}
              />

              <span className="config-toolbar-divider" aria-hidden="true" />

              <ConfigBackupsButton isDirty={isDirty} isDisabled={isReadingSource} onRestored={reloadBaseline} />

              <ToolButton
                icon={<ReloadOutlined />}
                label={t('cfg.reload')}
                onClick={() => void configQuery.refetch()}
                loading={configQuery.isFetching || isReadingSource}
                disabled={isDirty}
              />
            </div>
          </div>
        </div>
      )}

      {storedLayout === 'legacy' && (
        <Notice tone="info" title={t('cfg.stored_layout_legacy')} className="config-notice" />
      )}

      {/* A failed re-read over a document already on screen is a warning above it; a failed
          first read takes the document's place, so the failure is stated once. */}
      {configQuery.isError && rawYaml && (
        <LoadFailure
          tone="warning"
          className="config-notice"
          title={t('cfg.load_failed')}
          detail={t('cfg.load_failed_desc')}
          onRetry={() => void configQuery.refetch()}
        />
      )}

      {configQuery.isPending && !rawYaml ? (
        <WorkbenchSkeleton hasHeader={false} />
      ) : configQuery.isError && !rawYaml ? (
        <LoadFailure
          title={t('cfg.load_failed')}
          detail={t('cfg.load_failed_desc')}
          onRetry={() => void configQuery.refetch()}
        />
      ) : viewMode === 'visual' ? (
        /* Visual mode: the section rail beside the settings column, which on a
           wide viewport carries the section's card nav as its own second track. */
        <Workbench
          className="config-workbench"
          label={t('cfg.nav_aria')}
          isInert={isReadingSource}
          sections={CONFIG_SECTIONS.map((section) => ({
            id: section.id,
            label: t(section.labelKey),
            icon: SECTION_ICONS[section.id],
            mark: changedSectionIds.has(section.id)
              ? <span className="config-change-dot" role="img" aria-label={t('cfg.source_dirty')} />
              : undefined,
          }))}
          currentId={searchQuery ? undefined : activeSection}
          onSelect={(id) => {
            if (searchQuery || activeSection !== id) scrollConfigToTop();
            setSearchQuery('');
            setActiveSection(id);
          }}
        >
          {/* The settings column, centred between the rails once the frame outgrows its measure */}
          <main ref={mainRef} className="workbench-main config-main">
            <SectionHeading
              level="section"
              as="h2"
              className={cn('workbench-heading', !searchQuery && 'is-rail-named')}
              title={searchQuery
                ? t('cfg.search_results', { n: totalSearchMatches, q: searchQuery })
                : t(currentSectionDef.labelKey)}
            />

            {searchQuery ? (
              /* Search Results: Grouped by semantic Setting Group Panels */
              <div key="search">
                {searchMatchedGroups.map(({ group, matchedFieldIds }) => (
                  <ConfigGroupPanel
                    key={group.id}
                    group={group}
                    draft={draft}
                    visibleFieldIds={matchedFieldIds}
                    query={searchQuery}
                    onOpenGroup={goToGroup}
                    onManageApiKeys={manageApiKeys}
                  />
                ))}
              </div>
            ) : (
              /* Standard Section Group Panels. */
              <div key={activeSection} className="workbench-section" data-enter={entrance}>
                {sectionGroups.map((group) => (
                  <ConfigGroupPanel key={group.id} group={group} isOnlyGroup={sectionGroups.length === 1} draft={draft} onManageApiKeys={manageApiKeys} />
                ))}
              </div>
            )}

            {/* Beside the cards: the section's cards, the navigation's second level, in the
                column's own grid and level with the section rail and the heading. One card needs
                no way to it. */}
            {outlineEntries.length > 1 && <ConfigOutline entries={outlineEntries} />}
          </main>
        </Workbench>
      ) : (
        /* ── Source Mode: YAML Editor ───────────────────────────────────── */
        <div
          ref={sourceRef}
          inert={isReadingSource}
          className={`config-source-container${isSourceFocused ? ' is-focused' : ''}`}
          role={isSourceFocused ? 'dialog' : undefined}
          aria-modal={isSourceFocused ? true : undefined}
          aria-label={isSourceFocused ? t('cfg.source_focus') : undefined}
          style={isSourceFocused ? { top: visibleViewport.top, height: visibleViewport.height } : undefined}
        >
          <div className="config-source-toolbar">
            {!isPhone && (
              <div className="inline-flex items-center gap-3">
                {isSourceFocused && (
                  <StatusLabel tone={isDirty ? 'warn' : 'success'}>
                    {isDirty ? t('cfg.source_dirty') : t('cfg.source_clean')}
                  </StatusLabel>
                )}
                {rawYaml && sourceMeta}
              </div>
            )}
            <div className="config-source-actions">
              {isSourceFocused && <Button size="sm" icon={<ArrowLeftOutlined className="rtl-mirror" />} onClick={() => setIsSourceFocused(false)}>{t('cfg.source_return')}</Button>}
              <Button
                size="sm"
                icon={<SearchOutlined />}
                disabled={!rawYaml}
                onClick={() => editorRef.current?.find()}
              >
                {t('cfg.source_find')}
              </Button>
              <Button
                size="sm"
                icon={<WrapTextOutlined />}
                variant={isWrapped ? 'active' : 'secondary'}
                aria-pressed={isWrapped}
                onClick={() => setWordWrapOverride(isWrapped ? 'off' : 'on')}
              >
                {t('cfg.source_wrap')}
              </Button>
              {!isSourceFocused && <Button ref={sourceFocusTriggerRef} size="sm" icon={<FullscreenOutlined />} onClick={() => setIsSourceFocused(true)}>
                {t('cfg.source_focus')}
              </Button>}
              {!isPhone && (isSourceFocused ? sourceMenu : sourceTools)}
            </div>
            {isPhone && sourceMenu}
          </div>

          <div className="config-editor-wrap">
            <React.Suspense
              fallback={
                <SuspenseFallback>
                  <CodeLinesPlaceholder rows={14} className="config-monaco-loading" />
                </SuspenseFallback>
              }
            >
              <YamlSourceEditor
                value={rawYaml}
                onChange={(val) => {
                  setRawYaml(val);
                  try {
                    docRef.current = parseDocument(val);
                  } catch {
                    // user is still editing invalid YAML
                  }
                }}
                wordWrap={wordWrap}
                onSave={requestSaveConfirmation}
                theme={theme}
                editorRef={editorRef}
                loadingText={t('cfg.source_editor_loading')}
              />
            </React.Suspense>
          </div>

          <div className="config-source-hint">
            <span className="text-caption text-muted-foreground">
              <kbd>Ctrl+S</kbd> / <kbd>Cmd+S</kbd> {t('cfg.save_shortcut', { key: '' })}
            </span>
          </div>
        </div>
      )}

      <ConfigDirtyBar
        container={isSourceFocused ? sourceRef.current : undefined}
        onHeightChange={updateDirtyHeight}
        viewportBottom={isPhone && !isSourceFocused ? visibleViewport.bottom : 0}
        isDirty={isDirty}
        label={changes.length > 0 ? <ConfigChangesButton changes={changes} onOpen={goToField} onRevert={revertField} onEmptied={focusAfterLastUndo} isSaving={saveMutation.isPending || isReadingSource} /> : undefined}
        isSaving={saveMutation.isPending}
        disabled={isReadingSource}
        disabledReason={t('cfg.status_loading')}
        isDiscardDisabled={isReadingSource}
        yamlError={hasYamlErrors}
        payloadIssuesCount={blockingPayloadIssuesCount}
        validationError={firstFieldErrorMessage}
        showErrorFeedback={showErrorFeedback}
        onSave={requestSaveConfirmation}
        onDiscard={handleDiscardChanges}
      />

      <ConfigSaveDialog review={saveReview} onCancel={cancelSaveReview} />
      {/* This page is not one the shell keeps (`HOT_ACTIVITY_ROUTES`): leaving unmounts it, and the
          draft and this guard with it, so there is nothing to clean up on the way out. */}
      {isDirty && (
        <DepartureGuard
          when={isDirty}
          // A save already on its way is not discarded by leaving, so it is not offered as one.
          title={t(saveMutation.isPending ? 'cfg.leave_saving_title' : 'cfg.leave_title')}
          description={t(saveMutation.isPending ? 'cfg.leave_saving_desc' : 'cfg.leave_desc')}
          confirmLabel={t(saveMutation.isPending ? 'cfg.leave_saving_confirm' : 'cfg.dirty_bar_discard')}
        />
      )}

      {/* ── Conflict Modal ────────────────────────────────────────────── */}
      <AppModal
        open={Boolean(conflictState)}
        title={t('cfg.conflict_title')}
        footer={[
          <CopyButton key="copy" showLabel size="default" text={rawYaml} label={t('cfg.conflict_copy')} />,
          <Button
            key="reload"
            variant="primary"
            icon={<ReloadOutlined />}
            onClick={() => {
              shouldFocusEditorRef.current = viewMode === 'source';
              void reloadAfterConflict();
            }}
          >
            {t('cfg.conflict_reload')}
          </Button>,
        ]}
        onCancel={() => setConflictState(null)}
      >
        <Notice tone="error" title={t('cfg.conflict_desc')} className="config-notice" />
      </AppModal>

    </div>
  );
};
