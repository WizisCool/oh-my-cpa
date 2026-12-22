import React from 'react';
import { DeferredMount } from '../../shared/components/common/DeferredMount';
import { HeaderAction } from '../../shared/components/common/HeaderAction';
import { Kbd } from '../../shared/components/common/Kbd';
import { SearchOutlined } from '../../shared/components/icons';
import { useIsNarrowViewport } from '../../shared/hooks/useIsNarrowViewport';
import { useT } from '../../shared/i18n';
import { hasOpenOverlay, useShortcut } from '../../shared/keyboard/shortcuts';
import { useRecordKeys } from '../../shared/keyboard/useRecordKeys';
import { suppressChunkReload } from '../../shared/utils/chunkRecovery';
import { createRouteLoader } from '../../shared/utils/routeLoader';
import type { CommandPaletteProps } from './CommandPalette';
import styles from './CommandPalette.module.css';

const loadPalette = createRouteLoader(() => import('./CommandPalette').then((module) => ({ default: module.CommandPalette })));
const CommandPalette = React.lazy(loadPalette);

/** Puts the caret in the page's own search, where the page on screen has one. */
function focusPageSearch(): boolean {
  const search = [...document.querySelectorAll<HTMLInputElement>('main .search-input input, main input.search-input')]
    .find((input) => input.checkVisibility?.() ?? true);
  if (!search) return false;
  search.focus();
  search.select();
  return true;
}

/**
 * The command palette's place in the top bar, and the shell's keys: Command or Control K for the
 * palette, `/` for the search of the page on screen, J and K for its records. The palette itself is
 * fetched when it is first wanted.
 */
export function CommandLauncher(props: Omit<CommandPaletteProps, 'isOpen' | 'onClose'>) {
  const t = useT();
  const isNarrow = useIsNarrowViewport();
  const [isOpen, setIsOpen] = React.useState(false);
  // Asked for, and still so once its chunk has arrived.
  const isWanted = React.useRef(false);
  const close = React.useCallback(() => {
    isWanted.current = false;
    setIsOpen(false);
  }, []);
  // Reaching for the button is not yet asking for the palette, so a chunk that fails to arrive must
  // not reload the page; opening it then shows the failure where the palette would be.
  const warm = () => suppressChunkReload(loadPalette).then(() => undefined, () => undefined);
  // Not over a drawer or a dialog, one opened while the palette was still on its way included: a
  // command would take the reader off the page from under a draft whose own way out asks first.
  const open = () => {
    isWanted.current = true;
    void warm().then(() => {
      if (isWanted.current && !hasOpenOverlay()) setIsOpen(true);
      else close();
    });
  };
  useShortcut('mod+k', (event) => {
    event.preventDefault();
    if (isWanted.current) close();
    else if (!hasOpenOverlay()) open();
  });
  useShortcut('/', (event) => {
    if (focusPageSearch()) event.preventDefault();
  });
  useRecordKeys();

  return (
    <>
      {isNarrow ? (
        <HeaderAction label={t('command.title')} icon={<SearchOutlined />} onPointerDown={() => void warm()} onClick={open} data-testid="command-open" />
      ) : (
        <button type="button" className={styles.trigger} aria-label={t('command.title')} aria-keyshortcuts="Meta+K Control+K" onPointerEnter={() => void warm()} onFocus={() => void warm()} onClick={open} data-testid="command-open">
          <SearchOutlined aria-hidden="true" />
          <span className={`${styles['trigger-label']} glyph-label is-clipped`}>{t('command.trigger')}</span>
          <Kbd keys="mod+k" />
        </button>
      )}
      <DeferredMount isActive={isOpen}>
        <CommandPalette {...props} isOpen={isOpen} onClose={close} />
      </DeferredMount>
    </>
  );
}
