import React from 'react';
import { Checkbox } from '@/shared/components/ui/checkbox';
import { useT } from '../../../shared/i18n';
import { filterModelOptions } from '../../../shared/utils/modelOptions';
import styles from './ModelPickerModal.module.css';
import { SearchInput } from '../../../shared/components/common/SearchInput';
import { FilterItem, FilterTransition } from '../../../shared/motion/filter';
import { AppModal } from '../../../shared/components/common/AppModal';

interface ModelPickerModalProps {
  isOpen: boolean;
  /** The catalog the connection's endpoint returned, already sorted and deduplicated. */
  models: string[];
  /** Names the connection already has rows for; shown ticked and fixed. */
  configured: ReadonlySet<string>;
  onApply: (picked: string[]) => void;
  onClose: () => void;
}

/**
 * Chooses several fetched models at once.
 *
 * A relay's catalog runs to dozens or hundreds of ids, and the per-row
 * autocomplete made each one a separate add-then-type round. Configured models
 * stay in the list, ticked and fixed, so the operator sees the whole catalog
 * against what the connection already serves instead of a list with holes in it.
 */
export function ModelPickerModal({ isOpen, models, configured, onApply, onClose }: ModelPickerModalProps) {
  const t = useT();
  const [query, setQuery] = React.useState('');
  const [picked, setPicked] = React.useState<ReadonlySet<string>>(new Set());

  // Each opening starts from the connection's current rows, not from a previous
  // pick the operator dismissed.
  React.useEffect(() => {
    if (isOpen) {
      setQuery('');
      setPicked(new Set());
    }
  }, [isOpen]);

  const visible = filterModelOptions(models, query);
  const visiblePickable = visible.filter((name) => !configured.has(name));
  const pickedVisibleCount = visiblePickable.filter((name) => picked.has(name)).length;
  const isAllVisiblePicked = visiblePickable.length > 0 && pickedVisibleCount === visiblePickable.length;

  const togglePicked = (name: string, isChecked: boolean) => {
    setPicked((prev) => {
      const next = new Set(prev);
      if (isChecked) next.add(name);
      else next.delete(name);
      return next;
    });
  };

  // Select-all acts on what the search shows, so "search, then select all" picks
  // one family of models without touching picks made under an earlier search.
  const toggleAllVisible = (isChecked: boolean) => {
    setPicked((prev) => {
      const next = new Set(prev);
      for (const name of visiblePickable) {
        if (isChecked) next.add(name);
        else next.delete(name);
      }
      return next;
    });
  };

  return (
    <AppModal
      title={t('pro.pick_models')}
      open={isOpen}
      onCancel={onClose}
      onOk={() => onApply(models.filter((name) => picked.has(name)))}
      okText={t('pro.apply_models', { n: picked.size })}
      okButtonProps={{ disabled: picked.size === 0 }}
      cancelText={t('common.cancel')}
      destroyOnHidden
    >
      <SearchInput
        value={query}
        onChange={setQuery}
        label={t('pro.search_models')}
        autoFocus
      />
      <div className={styles['toolbar']}>
        <Checkbox
          checked={isAllVisiblePicked}
          indeterminate={pickedVisibleCount > 0 && !isAllVisiblePicked}
          disabled={visiblePickable.length === 0}
          onCheckedChange={(checked) => toggleAllVisible(checked)}
        >
          {t('pro.select_all')}
        </Checkbox>
        <span>{t('pro.models_picked', { n: picked.size, total: models.length })}</span>
      </div>
      <div className={styles['list']} role="group" aria-label={t('pro.pick_models')}>
        {visible.length === 0 ? (
          <div className={styles['empty']}>{t('pro.no_matching_models')}</div>
        ) : (
          <FilterTransition itemKeys={visible}>
            {visible.map((name) => {
              const isConfigured = configured.has(name);
              return (
                <FilterItem
                  as="div"
                  key={name}
                  className={`${styles['row']} ${isConfigured ? styles['row-configured'] : ''}`}
                >
                  <Checkbox
                    checked={isConfigured || picked.has(name)}
                    disabled={isConfigured}
                    onCheckedChange={(checked) => togglePicked(name, checked)}
                  >
                    <span className={styles['name']}>{name}</span>
                  </Checkbox>
                  {isConfigured && <span className={styles['configured-tag']}>{t('pro.model_added')}</span>}
                </FilterItem>
              );
            })}
          </FilterTransition>
        )}
      </div>
    </AppModal>
  );
}
