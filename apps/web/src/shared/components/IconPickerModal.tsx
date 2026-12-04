import { CustomIconLibrary } from './CustomIconLibrary';
import { shouldCloseIconPicker } from '../types/customIcons';
import React, { useCallback, useEffect, useMemo, useState } from 'react';

import { Button } from '@/shared/components/ui/button';
import { Segmented } from '@/shared/components/ui/segmented';
import {
  LOBE_ICON_CATALOG,
  type LobeIconCatalogEntry,
} from '../types/lobeIconCatalog';
import { LobeIcon } from './LobeIcon';
import { useT } from '../i18n';
import { SearchInput } from './common/SearchInput';
import { EmptyState } from './common/EmptyState';
import { ToggleTag } from './common/Tag';
import styles from './IconPickerModal.module.css';
import { AppModal } from './common/AppModal';

/** A picker outcome: `false` keeps the dialog open, anything else closes it. */
type PickResult = boolean | void | Promise<boolean | void>;

interface IconPickerModalProps {
  open: boolean;
  title?: React.ReactNode;
  currentIcon?: string;
  onSelect: (iconId: string) => PickResult;
  onClose: () => void;
  onDeleted?: (id: string) => void;
  /** Offers to drop the chosen icon and return to the resolved default. */
  canReset?: boolean;
  onReset?: () => PickResult;
}

export const IconPickerModal: React.FC<IconPickerModalProps> = ({
  open,
  title,
  currentIcon,
  onSelect,
  onClose,
  onDeleted,
  canReset = false,
  onReset,
}) => {
  const t = useT();
  const [isLibraryBusy, setIsLibraryBusy] = useState(false);
  const [isSelecting, setIsSelecting] = useState(false);
  const [tab, setTab] = useState<'builtin' | 'custom'>('builtin');
  useEffect(() => {
    if (open) setTab(currentIcon?.startsWith('custom:') ? 'custom' : 'builtin');
  }, [open]);
  const settle = async (pick: () => PickResult) => {
    setIsSelecting(true);
    try {
      if (shouldCloseIconPicker(await pick())) onClose();
    } finally {
      setIsSelecting(false);
    }
  };
  const selectIcon = (reference: string) => settle(() => onSelect(reference));
  const [search, setSearch] = useState('');
  const [selectedGroup, setSelectedGroup] = useState<
    'all' | 'provider' | 'model' | 'application'
  >('all');
  const [visibleIconIds, setVisibleIconIds] = useState<Set<string>>(new Set());
  // The grid node is state rather than a ref, because the dialog portal mounts its body
  // asynchronously and on the very first open the effect below runs while the node
  // does not exist yet. A ref would read `null` that one time and never re-run -
  // the dependency list does not change when the node finally appears - so nothing
  // was ever observed and the first open rendered every tile as an empty box.
  const [iconGridNode, setIconGridNode] = useState<HTMLDivElement | null>(null);
  const attachIconGrid = useCallback(
    (node: HTMLDivElement | null) => setIconGridNode(node),
    [],
  );

  const filteredIcons = useMemo(() => {
    const q = search.trim().toLowerCase();
    return LOBE_ICON_CATALOG.filter((item: LobeIconCatalogEntry) => {
      if (selectedGroup !== 'all' && item.group !== selectedGroup) {
        return false;
      }
      if (!q) return true;
      return (
        item.id.toLowerCase().includes(q) ||
        item.title.toLowerCase().includes(q) ||
        item.fullTitle.toLowerCase().includes(q) ||
        (item.desc && item.desc.toLowerCase().includes(q))
      );
    });
  }, [search, selectedGroup]);

  useEffect(() => {
    if (!open) {
      setVisibleIconIds(new Set());
      return;
    }
    if (!iconGridNode) return;
    const observer = new IntersectionObserver(
      (items) => {
        setVisibleIconIds((previous) => {
          const next = new Set(previous);
          for (const item of items) {
            if (!item.isIntersecting) continue;
            const iconId = (item.target as HTMLElement).dataset.iconId;
            if (iconId) next.add(iconId);
          }
          return next;
        });
      },
      { root: iconGridNode, rootMargin: '240px 0px' },
    );
    for (const node of iconGridNode.querySelectorAll('[data-icon-id]'))
      observer.observe(node);
    return () => observer.disconnect();
  }, [filteredIcons, open, iconGridNode]);

  const groupCounts = useMemo(() => {
    let provider = 0;
    let model = 0;
    let application = 0;
    for (const item of LOBE_ICON_CATALOG) {
      if (item.group === 'provider') provider++;
      else if (item.group === 'model') model++;
      else if (item.group === 'application') application++;
    }
    return { all: LOBE_ICON_CATALOG.length, provider, model, application };
  }, []);

  return (
    <AppModal
      title={title ?? t('pro.icon_picker_title')}
      open={open}
      onCancel={() => {
        if (!isSelecting && !isLibraryBusy) onClose();
      }}
      footer={null}
      footerStart={canReset && onReset ? (
        <Button
          variant="ghost"
          disabled={isSelecting || isLibraryBusy}
          data-testid="icon-picker-reset"
          onClick={() => void settle(onReset)}
        >
          {t('pro.reset_icon')}
        </Button>
      ) : undefined}
      size="large"
      destroyOnHidden
    >
      <Segmented
        className={styles['source-tabs']}
        value={tab}
        disabled={isSelecting || isLibraryBusy}
        options={[
          { value: 'builtin', label: t('icons.builtin') },
          { value: 'custom', label: t('icons.custom') },
        ]}
        onChange={(value) => setTab(value as 'builtin' | 'custom')}
      />
      {tab === 'custom' ? (
        <CustomIconLibrary
          currentIcon={currentIcon}
          onSelect={selectIcon}
          onDeleted={onDeleted}
          onBusyChange={setIsLibraryBusy}
          isSelecting={isSelecting}
        />
      ) : (
        <>
          <div className={styles['filters']}>
            <SearchInput
              label={t('pro.search_icon_ph')}
              value={search}
              onChange={setSearch}
              className={styles['search']}
              autoFocus
            />

            <div className={styles['groups']}>
              <ToggleTag
                checked={selectedGroup === 'all'}
                onChange={() => setSelectedGroup('all')}
              >
                {t('common.all')} ({groupCounts.all})
              </ToggleTag>
              <ToggleTag
                checked={selectedGroup === 'provider'}
                onChange={() => setSelectedGroup('provider')}
              >
                {t('pro.group_providers')} ({groupCounts.provider})
              </ToggleTag>
              <ToggleTag
                checked={selectedGroup === 'model'}
                onChange={() => setSelectedGroup('model')}
              >
                {t('pro.group_models')} ({groupCounts.model})
              </ToggleTag>
              <ToggleTag
                checked={selectedGroup === 'application'}
                onChange={() => setSelectedGroup('application')}
              >
                {t('pro.group_apps')} ({groupCounts.application})
              </ToggleTag>
            </div>
          </div>

          <div
            ref={attachIconGrid}
            className={styles['grid']}
          >
            {filteredIcons.length === 0 ? (
              <div className={styles['grid-empty']}>
                <EmptyState title={t('pro.no_icons_found')} />
              </div>
            ) : (
              filteredIcons.map((item) => {
                const isSelected = item.id === currentIcon;
                return (
                  <div
                    key={item.id}
                    data-icon-id={item.id}
                    role="button"
                    tabIndex={isSelecting ? -1 : 0}
                    aria-pressed={isSelected}
                    aria-disabled={isSelecting}
                    onClick={() => {
                      if (!isSelecting) void selectIcon(item.id);
                    }}
                    onKeyDown={(event) => {
                      if (
                        !isSelecting &&
                        (event.key === 'Enter' || event.key === ' ')
                      ) {
                        event.preventDefault();
                        void selectIcon(item.id);
                      }
                    }}
                    className={styles['tile']}
                    data-tip={`${item.fullTitle} (${item.id})`}
                  >
                    {visibleIconIds.has(item.id) ? (
                      <LobeIcon iconId={item.id} size={28} loading="lazy" />
                    ) : (
                      <div aria-hidden="true" className={styles['tile-placeholder']} />
                    )}
                    <div className={styles['tile-name']}>
                      {item.title || item.id}
                    </div>
                  </div>
                );
              })
            )}
          </div>
        </>
      )}
    </AppModal>
  );
};
