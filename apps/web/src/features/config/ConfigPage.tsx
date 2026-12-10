import React from 'react';
import { MetaLine } from '../../shared/components/common/MetaLine';
import { useNavigate, useSearchParams } from 'react-router-dom';
import { Button } from '@/shared/components/ui/button';
import { Segmented } from '@/shared/components/ui/segmented';
import { CodeLinesPlaceholder } from '../../shared/components/common/ContentPlaceholder';
import { SuspenseFallback, WorkbenchSkeleton } from '../../shared/components/common/PageLoading';
import {
  AppstoreOutlined,
  ArrowLeftOutlined,
  FullscreenOutlined,
  CodeOutlined,
  FormatPainterOutlined,
  ReloadOutlined,
  SaveOutlined,
  SearchOutlined,
} from '../../shared/components/icons';
import { useT } from '../../shared/i18n';
import { useTheme } from '../../shared/theme/ThemeContext';
import { ConfigDirtyBar } from './components/ConfigDirtyBar';
import { useConfigDraft } from './components/useConfigDraft';
import { ConfigBackupsButton } from './components/ConfigBackupsButton';
import { ConfigOutline, type ConfigOutlineEntry } from './components/ConfigOutline';
import { areValuesSemanticallyEqual, getFieldSemanticValue } from './components/configDirty';
import { useIsPhoneViewport } from '../../shared/hooks/useIsPhoneViewport';
import { useVisibleViewport } from '../../shared/hooks/useVisibleViewport';
import { useFocusedRegion } from '../../shared/hooks/useFocusedRegion';
import { resolveSourceWrap, type SourceWrap } from './components/sourceWrap';
import { ActionMenu } from '../../shared/components/common/ActionMenu';
import {
  groupAnchorId,
  renderGroupPanel,
  sectionIcon,
  type ConfigSectionContext,
} from './components/configSectionRenderers';

const YamlSourceEditor = React.lazy(() => import('./components/YamlSourceEditor'));
import { parseDocument } from 'yaml';
import {
  ALL_CONFIG_FIELDS,
  CONFIG_SECTIONS,
  CONFIG_GROUPS,
  getGroupsForSection,
  type ConfigGroupDefinition,
  type ConfigSectionId,
} from '../../shared/types/configSchema';
import { LoadFailure, Notice, useToast } from '../../shared/components/feedback';
import { SearchInput } from '../../shared/components/common/SearchInput';
import { SectionHeading } from '../../shared/components/common/SectionHeading';
import { StatusLabel } from '../../shared/components/common/StatusLabel';
import { ConfirmAction } from '../../shared/components/common/ConfirmAction';
import { CopyButton } from '../../shared/components/common/CopyButton';
import { ToolButton } from '../../shared/components/common/ToolButton';
import './components/config.css';
import { AppModal } from '../../shared/components/common/AppModal';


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
    serverDocRef,
    isDirty,
    getFieldValue,
    storedLayout,
    reloadAfterConflict,
    reloadBaseline,
    saveMutation,
    showErrorFeedback,
    handleDiscardChanges,
    blockingPayloadIssuesCount,
    stringMapIssues,
    patternRulesIssues,
    serverIdIssues,
    numberDrafts,
    firstFieldErrorMessage,
    hasYamlErrors,
    hasConfigErrors,
    hasPendingPayloadEdits,
    saveConfirmDescription,
    saveConfig,
    requestSaveConfirmation,
    handleViewModeChange,
  } = draft;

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

  const requestedSection = searchParams.get('section');
  const requestedGroup = searchParams.get('group');
  const [pendingScrollGroup, setPendingScrollGroup] = React.useState<{
    id: string;
    sectionId: ConfigSectionId;
    seq: number;
  } | null>(null);

  React.useEffect(() => {
    if (!requestedSection && !requestedGroup) return;
    const validGroup = CONFIG_GROUPS.find((grp) => grp.id === requestedGroup);
    const validSection = CONFIG_SECTIONS.find((sec) => sec.id === requestedSection)?.id
      ?? validGroup?.sectionId;
    if (validSection) {
      setActiveSection(validSection);
      setSearchQuery('');
    }
    if (validGroup) {
      setPendingScrollGroup((prev) => ({
        id: validGroup.id,
        sectionId: validGroup.sectionId,
        seq: (prev?.seq ?? 0) + 1,
      }));
    }
    const next = new URLSearchParams(searchParams);
    next.delete('section');
    next.delete('group');
    setSearchParams(next, { replace: true });
  }, [requestedSection, requestedGroup, searchParams, setActiveSection, setSearchParams, setSearchQuery]);

  React.useEffect(() => {
    if (!pendingScrollGroup) return;
    if (configQuery.isPending && !rawYaml) return;
    if (viewMode !== 'visual' || activeSection !== pendingScrollGroup.sectionId || searchQuery.trim() !== '') {
      setPendingScrollGroup(null);
      return;
    }
    const element = document.getElementById(groupAnchorId(pendingScrollGroup.id));
    setPendingScrollGroup(null);
    if (!element) return;
    const isReduced = document.documentElement.dataset.reducedMotion === 'true';
    element.scrollIntoView({ behavior: isReduced ? 'auto' : 'smooth', block: 'start' });
  }, [pendingScrollGroup, activeSection, configQuery.isPending, rawYaml, searchQuery, viewMode]);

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

  const updateDirtyHeight = React.useCallback((height: number) => {
    configRef.current?.style.setProperty('--config-dirty-height', `${height}px`);
    measureSourceHeight();
  }, [measureSourceHeight]);
  const wordWrap = resolveSourceWrap(isPhone, wordWrapOverride);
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

  // ── API Keys ────────────────────────────────────────────
  // The key list is edited on its own page (/api-keys), which is the only editor
  // of that field. What the configuration panel owns is the pointer to
  // it: a group that names the field, states how many keys are configured, and
  // leads there. Hiding the group instead - what this page did before - left the
  // panel silent about a field it owns. The `apiKeys` schema field itself stays:
  // the source view still renders the whole document, and semantic comparison of
  // that document still has to account for `api-keys`.
  const apiKeysField = React.useMemo(
    () => ALL_CONFIG_FIELDS.find((field) => field.id === 'apiKeys'),
    [],
  );

  const configuredKeyCount = React.useMemo(() => {
    if (!apiKeysField) return 0;
    if (!docRef.current) {
      try {
        docRef.current = parseDocument(rawYaml || '');
      } catch {
        return 0;
      }
    }
    const value = getFieldValue(apiKeysField);
    if (Array.isArray(value)) return value.length;
    return typeof value === 'string' && value ? 1 : 0;
  }, [apiKeysField, rawYaml, getFieldValue]);


  const currentSectionDef = React.useMemo(() => {
    return CONFIG_SECTIONS.find((s) => s.id === activeSection) ?? CONFIG_SECTIONS[0];
  }, [activeSection]);

  // Matching fields grouped by semantic group for search view
  const searchMatchedGroups = React.useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    if (!q) return [];
    const results: { group: ConfigGroupDefinition; matchedFieldIds: string[] }[] = [];
    for (const grp of CONFIG_GROUPS) {
      const matched = grp.fieldIds.filter((fid) => {
        const f = ALL_CONFIG_FIELDS.find((item) => item.id === fid);
        if (!f) return false;
        const label = t(f.labelKey).toLowerCase();
        const desc = f.descKey ? t(f.descKey).toLowerCase() : '';
        const yamlKey = f.yamlPath.join('.').toLowerCase();
        const keywords = (f.keywords ?? []).join(' ').toLowerCase();
        return label.includes(q) || desc.includes(q) || yamlKey.includes(q) || keywords.includes(q);
      });
      if (matched.length > 0) {
        results.push({ group: grp, matchedFieldIds: matched });
      }
    }
    return results;
  }, [searchQuery, t]);

  const totalSearchMatches = React.useMemo(() => {
    return searchMatchedGroups.reduce((acc, g) => acc + g.matchedFieldIds.length, 0);
  }, [searchMatchedGroups]);

  // Which settings differ from the server, so both rails can point at the edits a save would send.
  const changedFieldIds = React.useMemo(() => {
    const changed = new Set<string>();
    if (!isDirty) return changed;
    for (const field of ALL_CONFIG_FIELDS) {
      const current = getFieldSemanticValue(docRef.current, field);
      const baseline = getFieldSemanticValue(serverDocRef.current, field);
      if (!areValuesSemanticallyEqual(current, baseline)) changed.add(field.id);
    }
    for (const fieldId of Object.keys(stringMapIssues)) {
      changed.add(fieldId);
    }
    for (const fieldId of Object.keys(patternRulesIssues)) {
      changed.add(fieldId);
    }
    for (const fieldId of Object.keys(serverIdIssues)) {
      changed.add(fieldId);
    }
    for (const fieldId of Object.keys(numberDrafts)) {
      changed.add(fieldId);
    }
    if (hasPendingPayloadEdits) {
      changed.add('payloadReplaceRules');
    }
    return changed;
    // rawYaml is the draft's revision: the refs are rewritten before it changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isDirty, rawYaml, docRef, serverDocRef, stringMapIssues, patternRulesIssues, serverIdIssues, numberDrafts, hasPendingPayloadEdits]);
  const changedSectionIds = React.useMemo(
    () => new Set(ALL_CONFIG_FIELDS.filter((field) => changedFieldIds.has(field.id)).map((field) => field.sectionId)),
    [changedFieldIds],
  );

  const sectionGroups = React.useMemo(() => getGroupsForSection(activeSection), [activeSection]);
  const outlineEntries = React.useMemo<ConfigOutlineEntry[]>(() => {
    const toEntry = (grp: ConfigGroupDefinition, fieldIds: string[]) => ({
      id: grp.id,
      label: t(grp.labelKey),
      count: fieldIds.length,
      isDirty: grp.fieldIds.some((fid) => changedFieldIds.has(fid)),
    });
    if (searchQuery) return searchMatchedGroups.map((sg) => toEntry(sg.group, sg.matchedFieldIds));
    return sectionGroups
      .map((grp) => toEntry(grp, grp.fieldIds.filter((fid) => ALL_CONFIG_FIELDS.some((f) => f.id === fid))))
      .filter((entry) => entry.count > 0);
  }, [searchQuery, searchMatchedGroups, sectionGroups, changedFieldIds, t]);

  // Render individual input/select/switch control
  const sectionContext: ConfigSectionContext = {
    ...draft,
    doc: docRef.current,
    configuredKeyCount,
    navigate,
    searchQuery,
    searchMatchedGroups,
    t,
  };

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
            <Segmented
              size="sm"
              value={viewMode}
              onChange={(value) => void handleViewModeChange(value as 'visual' | 'source')}
              options={[
                { value: 'visual', label: t('cfg.mode_visual'), icon: <AppstoreOutlined /> },
                { value: 'source', label: t('cfg.mode_source'), icon: <CodeOutlined /> },
              ]}
            />
            <ActionMenu label={t('cfg.tools')}>
              <ConfigBackupsButton isDirty={isDirty} onRestored={reloadBaseline} />
              <ToolButton icon={<ReloadOutlined />} label={t('cfg.reload')} disabled={isDirty || configQuery.isFetching} onClick={() => void configQuery.refetch()} />
              <span className="menu-label">
                <MetaLine>
                  <b>{isDirty ? t('cfg.source_dirty') : t('cfg.source_clean')}</b>
                  {t('cfg.items_count', { n: ALL_CONFIG_FIELDS.length })}
                </MetaLine>
              </span>
            </ActionMenu>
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
          <div className="config-toolbar-inner config-shell-band">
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
                <span className="config-field-count">{t('cfg.items_count', { n: ALL_CONFIG_FIELDS.length })}</span>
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
                onChange={(val) => void handleViewModeChange(val as 'visual' | 'source')}
                options={[
                  { value: 'visual', label: t('cfg.mode_visual'), icon: <AppstoreOutlined /> },
                  { value: 'source', label: t('cfg.mode_source'), icon: <CodeOutlined /> },
                ]}
              />

              <span className="config-toolbar-divider" aria-hidden="true" />

              <ConfigBackupsButton isDirty={isDirty} onRestored={reloadBaseline} />

              <ToolButton
                icon={<ReloadOutlined />}
                label={t('cfg.reload')}
                onClick={() => void configQuery.refetch()}
                loading={configQuery.isFetching}
                disabled={isDirty}
              />

              {/* Save. Blocking validation errors are reported by saveConfig itself,
                  so that branch does not confirm first: there is nothing to confirm
                  when the save cannot proceed. A valid document goes through the
                  popconfirm and then straight to saveConfig - the bottom bar owns
                  that confirmation, so it must not ask a second time through the
                  global modal the keyboard path uses. */}
              {hasConfigErrors ? (
                <Button
                  variant="primary"
                  icon={<SaveOutlined />}
                  loading={saveMutation.isPending}
                  disabled={!isDirty}
                  onClick={saveConfig}
                >
                  {t('cfg.source_save')}
                </Button>
              ) : (
                <ConfirmAction
                  title={t('cfg.source_save_confirm')}
                  description={saveConfirmDescription}
                  onConfirm={saveConfig}
                  disabled={!isDirty || saveMutation.isPending}
                >
                  <Button
                    variant="primary"
                    icon={<SaveOutlined />}
                    loading={saveMutation.isPending}
                    disabled={!isDirty}
                  >
                    {t('cfg.source_save')}
                  </Button>
                </ConfirmAction>
              )}
            </div>
          </div>
        </div>
      )}

      {storedLayout === 'legacy' && (
        <Notice tone="info" title={t('cfg.stored_layout_legacy')} className="config-notice config-shell-band" />
      )}

      {/* A failed re-read over a document already on screen is a warning above it; a failed
          first read takes the document's place, so the failure is stated once. */}
      {configQuery.isError && rawYaml && (
        <LoadFailure
          tone="warning"
          className="config-notice config-shell-band"
          title={t('cfg.load_failed')}
          detail={t('cfg.load_failed_desc')}
          onRetry={() => void configQuery.refetch()}
        />
      )}

      {configQuery.isPending && !rawYaml ? (
        <div className="config-shell-band">
          <WorkbenchSkeleton hasHeader={false} />
        </div>
      ) : configQuery.isError && !rawYaml ? (
        <LoadFailure
          className="config-shell-band"
          title={t('cfg.load_failed')}
          detail={t('cfg.load_failed_desc')}
          onRetry={() => void configQuery.refetch()}
        />
      ) : viewMode === 'visual' ? (
        /* Visual mode: sticky section nav beside the settings column, which on a
           wide viewport carries the section's card nav as its own second track. */
        <div className="config-workbench config-shell-band">
          {/* Left: sticky section navigation in the 216px track */}
          <aside className="config-section-nav scroll-fade-x" aria-label={t('cfg.nav_aria')}>
            {CONFIG_SECTIONS.map((sec) => {
              const isActive = !searchQuery && activeSection === sec.id;
              return (
                <button
                  key={sec.id}
                  type="button"
                  className={`config-nav-btn${isActive ? ' is-active' : ''}`}
                  aria-current={isActive ? 'page' : undefined}
                  onClick={() => {
                    if (searchQuery || activeSection !== sec.id) {
                      scrollConfigToTop();
                    }
                    setSearchQuery('');
                    setActiveSection(sec.id);
                  }}
                >
                  <span className="config-nav-btn-left">
                    {sectionIcon(sectionContext, sec.id)}
                    <span className="glyph-label">{t(sec.labelKey)}</span>
                  </span>
                  {changedSectionIds.has(sec.id) && (
                    <span className="config-change-dot" role="img" aria-label={t('cfg.source_dirty')} />
                  )}
                </button>
              );
            })}
          </aside>

          {/* Right: Focused Settings Group Canvas (a 920px reading column) */}
          <main className="config-main">
            <SectionHeading
              level="section"
              as="h2"
              className={`config-section-header${isPhone && !searchQuery ? ' config-section-header-phone' : ''}`}
              title={searchQuery
                ? t('cfg.search_results', { n: totalSearchMatches, q: searchQuery })
                : t(currentSectionDef.labelKey)}
              description={searchQuery ? t('cfg.search_placeholder') : t(currentSectionDef.descKey)}
            />

            {searchQuery ? (
              /* Search Results: Grouped by semantic Setting Group Panels */
              <div className="settings-stack" key="search">
                {searchMatchedGroups.map((sg) => renderGroupPanel(sectionContext, sg.group, sg.matchedFieldIds, 'search'))}
              </div>
            ) : (
              /* Standard Section Group Panels. */
              <div className="settings-stack" key={activeSection}>
                {sectionGroups.map((grp) => renderGroupPanel(sectionContext, grp))}
              </div>
            )}

            {/* Beside the cards: the section's cards, the navigation's second level, in the
                column's own grid and level with the section rail and the heading. */}
            <ConfigOutline entries={outlineEntries} />
          </main>
        </div>
      ) : (
        /* ── Source Mode: YAML Editor ───────────────────────────────────── */
        <div
          ref={sourceRef}
          className={`config-source-container config-shell-band${isSourceFocused ? ' is-focused' : ''}`}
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
                {rawYaml && (
                  <MetaLine className="text-caption">
                    <span className="tabular-nums">{`${(new Blob([rawYaml]).size / 1024).toFixed(1)} KB`}</span>
                    {t('cfg.lines_count', { n: rawYaml.split('\n').length })}
                  </MetaLine>
                )}
              </div>
            )}
            <div className="config-source-actions">
              {isSourceFocused && <Button size="sm" icon={<ArrowLeftOutlined />} onClick={() => setIsSourceFocused(false)}>{t('cfg.source_return')}</Button>}
              <Button
                size="sm"
                icon={<SearchOutlined />}
                disabled={!rawYaml}
                onClick={() => editorRef.current?.find()}
              >
                {t('cfg.source_find')}
              </Button>
              <Button size="sm" aria-pressed={wordWrap === 'on'} onClick={() => setWordWrapOverride(wordWrap === 'on' ? 'off' : 'on')}>
                {t('cfg.source_wrap')}
              </Button>
              {!isSourceFocused && <Button ref={sourceFocusTriggerRef} size="sm" icon={<FullscreenOutlined />} onClick={() => setIsSourceFocused(true)}>
                {t('cfg.source_focus')}
              </Button>}
              {isPhone || isSourceFocused ? (
                <ActionMenu label={t('cfg.source_tools')}>
                  {sourceTools}
                  <span className="menu-label">
                    <MetaLine>
                      <span className="tabular-nums">{`${(new Blob([rawYaml]).size / 1024).toFixed(1)} KB`}</span>
                      {t('cfg.lines_count', { n: rawYaml.split('\n').length })}
                    </MetaLine>
                  </span>
                </ActionMenu>
              ) : sourceTools}
            </div>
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

      {/* Floating Bottom Dirty Action Bar.
          It owns its own confirmation, so it is handed the save itself rather
          than the confirming entry point: chaining the two produced a popconfirm
          followed by a second global modal asking the same question. */}
      <ConfigDirtyBar
        container={isSourceFocused ? sourceRef.current : undefined}
        onHeightChange={updateDirtyHeight}
        viewportBottom={isPhone && !isSourceFocused ? visibleViewport.bottom : 0}
        isDirty={isDirty}
        isSaving={saveMutation.isPending}
        yamlError={hasYamlErrors}
        payloadIssuesCount={blockingPayloadIssuesCount}
        validationError={firstFieldErrorMessage}
        showErrorFeedback={showErrorFeedback}
        confirmDescription={saveConfirmDescription}
        onSave={saveConfig}
        onDiscard={handleDiscardChanges}
      />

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
            onClick={() => void reloadAfterConflict()}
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
