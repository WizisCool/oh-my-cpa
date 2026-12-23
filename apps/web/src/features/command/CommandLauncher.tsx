import React from 'react';
import { createPortal } from 'react-dom';
import { DeferredMount } from '../../shared/components/common/DeferredMount';
import { HeaderAction } from '../../shared/components/common/HeaderAction';
import { Kbd } from '../../shared/components/common/Kbd';
import { Tooltip } from '../../shared/components/common/Tooltip';
import { CloseOutlined, SearchOutlined } from '../../shared/components/icons';
import { useT } from '../../shared/i18n';
import { hasOpenOverlay, useShortcut } from '../../shared/keyboard/shortcuts';
import { useRecordKeys } from '../../shared/keyboard/useRecordKeys';
import { cn } from '../../shared/lib/utils';
import { suppressChunkReload } from '../../shared/utils/chunkRecovery';
import { createRouteLoader } from '../../shared/utils/routeLoader';
import type { CommandSources, SidebarSearchHandle } from './CommandPalette';
import styles from './CommandPalette.module.css';

const loadCommandModule = createRouteLoader(() => import('./CommandPalette'));
const CommandPalette = React.lazy(() => loadCommandModule().then((module) => ({ default: module.CommandPalette })));
const SidebarSearchResults = React.lazy(() => loadCommandModule().then((module) => ({ default: module.SidebarSearchResults })));

/** Puts the caret in the page's own search, where the page on screen has one. */
function focusPageSearch(): boolean {
  const search = [...document.querySelectorAll<HTMLInputElement>('main .search-input input, main input.search-input')]
    .find((input) => input.checkVisibility?.() ?? true);
  if (!search) return false;
  search.focus();
  search.select();
  return true;
}

interface CommandLauncherProps extends CommandSources {
  /** The place at the head of the sidebar the search field is drawn in; without one the launcher is an icon where it stands. */
  railSlot?: HTMLElement | null;
  /** The sidebar scroll viewport slot where inline search results render in place of the nav list while typing. */
  railResultsSlot?: HTMLElement | null;
  /** The rail holding the field is folded down to its icons. */
  isRailCollapsed?: boolean;
  /** Notifies the shell whether inline sidebar search results are currently replacing the grouped nav. */
  onSidebarSearchActiveChange?: (isActive: boolean) => void;
}

/**
 * Coordinates both search surfaces of the console and its global keyboard shortcuts:
 * - On the expanded desktop sidebar, a live inline field searches every page, model, credential,
 *   connection, setting and action right inside the sidebar column — zero modal and zero overhang
 *   past the sidebar seam. While empty, its trailing `⌘K` / `Ctrl K` cap opens the centred palette
 *   without a query; while searching, the results footer button carries the query into the palette.
 * - `⌘K` / `Ctrl K` anywhere opens the centred `CommandPalette` (`PaletteDialog`), carrying over
 *   any query typed in the sidebar. The collapsed-rail icon and narrow top-bar icon open the
 *   palette without a query.
 *
 * Only the sidebar field and its inline results portal into `.app-sider`: the launcher stays
 * mounted in the top bar so an open palette survives window resizes across breakpoints.
 */
export function CommandLauncher({
  railSlot = null,
  railResultsSlot = null,
  isRailCollapsed = false,
  onSidebarSearchActiveChange,
  ...props
}: CommandLauncherProps) {
  const t = useT();
  const [isOpen, setIsOpen] = React.useState(false);
  const [initialQuery, setInitialQuery] = React.useState('');
  const [railQuery, setRailQuery] = React.useState('');
  const [railComposing, setRailComposing] = React.useState<string>();
  const [railActiveOptionId, setRailActiveOptionId] = React.useState<string>();
  const railListId = React.useId();

  const sidebarInputRef = React.useRef<HTMLInputElement | null>(null);
  const railControlRef = React.useRef<SidebarSearchHandle | null>(null);
  const railQueryRef = React.useRef(railQuery);
  React.useLayoutEffect(() => {
    railQueryRef.current = railQuery;
  }, [railQuery]);
  // Asked for, and still so once its chunk has arrived.
  const isWanted = React.useRef(false);

  const canSearchInRail = railSlot !== null && railResultsSlot !== null && !isRailCollapsed;
  const isRailSearching = canSearchInRail && railQuery.trim().length > 0;

  React.useLayoutEffect(() => {
    onSidebarSearchActiveChange?.(isRailSearching);
  }, [isRailSearching, onSidebarSearchActiveChange]);

  const clearRailSearch = React.useCallback(() => {
    setRailQuery('');
    setRailComposing(undefined);
    setRailActiveOptionId(undefined);
  }, []);

  React.useEffect(() => {
    if (!canSearchInRail) clearRailSearch();
  }, [canSearchInRail, clearRailSearch]);

  const close = React.useCallback(() => {
    isWanted.current = false;
    setIsOpen(false);
    setInitialQuery('');
  }, []);

  // Reaching for the field or button is not yet asking for the palette, so a chunk that fails to
  // arrive must not reload the page; opening it then shows the failure where the results would be.
  const warm = React.useCallback(() => suppressChunkReload(loadCommandModule).then(() => undefined, () => undefined), []);

  // Not over a drawer or a dialog, one opened while the palette was still on its way included: a
  // command would take the reader off the page from under a draft whose own way out asks first.
  const open = React.useCallback((seedQuery = '') => {
    if (hasOpenOverlay()) return;
    isWanted.current = true;
    setInitialQuery(seedQuery);
    void warm().then(() => {
      if (isWanted.current && !hasOpenOverlay()) setIsOpen(true);
      else close();
    });
  }, [close, warm]);

  const promoteRailToPalette = React.useCallback((shouldFocusSidebarInput = false) => {
    const seed = railQueryRef.current.trim();
    // Move focus off any control inside the inline results slot before clearing unmounts it, so
    // the palette opened asynchronously can return focus to the persistent sidebar search input.
    if (shouldFocusSidebarInput || (railResultsSlot !== null && railResultsSlot.contains(document.activeElement))) {
      sidebarInputRef.current?.focus();
    }
    clearRailSearch();
    open(seed);
  }, [clearRailSearch, open, railResultsSlot]);

  const openPaletteFromRailResults = React.useCallback(() => {
    promoteRailToPalette(true);
  }, [promoteRailToPalette]);

  const finishRailCommand = React.useCallback((isInPlace: boolean) => {
    clearRailSearch();
    if (!isInPlace) sidebarInputRef.current?.blur();
  }, [clearRailSearch]);

  useShortcut('mod+k', (event) => {
    event.preventDefault();
    if (isWanted.current) close();
    else if (!hasOpenOverlay()) promoteRailToPalette();
  });
  useShortcut('/', (event) => {
    if (focusPageSearch()) event.preventDefault();
  });
  useRecordKeys();

  const railDisplayValue = railComposing ?? railQuery;

  return (
    <>
      {railSlot === null ? (
        <HeaderAction label={t('command.title')} icon={<SearchOutlined />} onPointerDown={() => void warm()} onClick={() => open()} data-testid="command-open" />
      ) : createPortal(
        isRailCollapsed ? (
          <Tooltip
            placement="right"
            title={<span className="tip-shortcut">{t('command.title')}<Kbd keys="mod+k" /></span>}
          >
            <button
              type="button"
              className={cn(styles.trigger, styles['trigger-collapsed'])}
              aria-label={t('command.title')}
              aria-keyshortcuts="Meta+K Control+K"
              onPointerEnter={() => void warm()}
              onFocus={() => void warm()}
              onClick={() => open()}
              data-testid="command-open"
            >
              <SearchOutlined className={styles['trigger-icon']} aria-hidden="true" />
            </button>
          </Tooltip>
        ) : (
          <div
            className={styles['rail-field']}
            onPointerEnter={() => void warm()}
            onPointerDown={(event) => {
              if (event.target !== sidebarInputRef.current && !(event.target instanceof Element && event.target.closest('button'))) {
                event.preventDefault();
                sidebarInputRef.current?.focus();
              }
            }}
          >
            <SearchOutlined className={styles['trigger-icon']} aria-hidden="true" />
            <input
              ref={sidebarInputRef}
              type="text"
              className={styles['rail-input']}
              role="combobox"
              aria-expanded={isRailSearching}
              aria-controls={isRailSearching ? railListId : undefined}
              aria-activedescendant={isRailSearching ? railActiveOptionId : undefined}
              aria-label={t('command.sidebar_search')}
              autoComplete="off"
              autoCorrect="off"
              spellCheck={false}
              placeholder={t('common.search')}
              value={railDisplayValue}
              data-testid="sidebar-search"
              onFocus={() => void warm()}
              onChange={(event) => {
                void warm();
                if ((event.nativeEvent as InputEvent).isComposing) setRailComposing(event.target.value);
                else {
                  setRailComposing(undefined);
                  setRailQuery(event.target.value);
                }
              }}
              onCompositionEnd={(event) => {
                setRailComposing(undefined);
                setRailQuery(event.currentTarget.value);
              }}
              onKeyDown={(event) => {
                if (event.nativeEvent.isComposing) return;
                if (event.key === 'ArrowDown' && isRailSearching) {
                  event.preventDefault();
                  railControlRef.current?.move(1);
                } else if (event.key === 'ArrowUp' && isRailSearching) {
                  event.preventDefault();
                  railControlRef.current?.move(-1);
                } else if (event.key === 'Enter') {
                  event.preventDefault();
                  if (isRailSearching) railControlRef.current?.runActive();
                  else open();
                } else if (event.key === 'Escape') {
                  if (railDisplayValue.length > 0) {
                    event.preventDefault();
                    clearRailSearch();
                  }
                  sidebarInputRef.current?.blur();
                }
              }}
            />
            {railDisplayValue.length > 0 ? (
              <button
                type="button"
                tabIndex={-1}
                className={styles['clear-btn']}
                aria-label={t('icons.clear_search')}
                onPointerDown={(event) => event.preventDefault()}
                onClick={() => {
                  clearRailSearch();
                  sidebarInputRef.current?.focus();
                }}
              >
                <CloseOutlined aria-hidden="true" />
              </button>
            ) : (
              <Tooltip placement="right" title={t('command.title')}>
                <button
                  type="button"
                  className={styles['palette-btn']}
                  aria-label={t('command.title')}
                  aria-keyshortcuts="Meta+K Control+K"
                  onPointerEnter={() => void warm()}
                  onFocus={() => void warm()}
                  onClick={() => open()}
                  data-testid="command-open"
                >
                  <Kbd keys="mod+k" />
                </button>
              </Tooltip>
            )}
          </div>
        ),
        railSlot,
      )}
      {railResultsSlot && createPortal(
        <DeferredMount isActive={isRailSearching}>
          <SidebarSearchResults
            {...props}
            isActive={isRailSearching}
            query={railQuery}
            listId={railListId}
            controlRef={railControlRef}
            onActiveOptionChange={setRailActiveOptionId}
            onFinish={finishRailCommand}
            onOpenPalette={openPaletteFromRailResults}
          />
        </DeferredMount>,
        railResultsSlot,
      )}
      <DeferredMount isActive={isOpen}>
        <CommandPalette {...props} isOpen={isOpen} initialQuery={initialQuery} onClose={close} />
      </DeferredMount>
    </>
  );
}
