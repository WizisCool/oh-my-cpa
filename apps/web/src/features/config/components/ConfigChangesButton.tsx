import React from 'react';
import { flushSync } from 'react-dom';
import { Button } from '@/shared/components/ui/button';
import { DropdownCaret } from '@/shared/components/ui/dropdown-caret';
import { Popover, PopoverContent, PopoverTrigger } from '@/shared/components/ui/popover';
import { ToolButton } from '../../../shared/components/common/ToolButton';
import { ArrowRightOutlined, UndoOutlined } from '../../../shared/components/icons';
import { useT } from '../../../shared/i18n';
import type { ConfigFieldDefinition } from '../../../shared/types/configSchema';
import styles from './ConfigChangesButton.module.css';
import { configGroupOf, describeConfigValue, type ConfigFieldChange } from './configFields';

export interface ConfigChangesButtonProps {
  changes: readonly ConfigFieldChange[];
  onOpen: (field: ConfigFieldDefinition) => void;
  onRevert: (field: ConfigFieldDefinition) => void;
  /** The last edit was undone here, and the bar goes with it: focus needs somewhere to land. */
  onEmptied?: (field: ConfigFieldDefinition) => void;
  /** A save is on its way, so no edit it carries can be undone. */
  isSaving?: boolean;
}

/**
 * How many settings are waiting to be saved, and which. The count opens the list: each edit says
 * what it replaces, leads to its setting and can be undone alone, so a draft spread over several
 * sections is reviewed without walking through them.
 */
export function ConfigChangesButton({ changes, onOpen, onRevert, onEmptied, isSaving = false }: ConfigChangesButtonProps) {
  const t = useT();
  const [isOpen, setIsOpen] = React.useState(false);
  const listRef = React.useRef<HTMLUListElement>(null);
  /** The entry leaves with its edit, so focus goes on to the undo that takes its place. */
  const revertAt = (field: ConfigFieldDefinition, button: HTMLElement) => {
    const undos = () => [...(listRef.current?.querySelectorAll<HTMLElement>('[data-undo]') ?? [])];
    const index = undos().indexOf(button);
    flushSync(() => onRevert(field));
    const left = undos();
    // The payload rules are listed without an undo, so a list with none left may still hold entries.
    const next = left[Math.min(index, left.length - 1)] ?? listRef.current?.querySelector<HTMLElement>('button');
    if (next) next.focus();
    else onEmptied?.(field);
  };
  return (
    <Popover open={isOpen} onOpenChange={setIsOpen}>
      <PopoverTrigger
        render={(
          <Button variant="ghost" className={styles.trigger} data-testid="cfg-changes">
            {t('cfg.changes_count', { n: changes.length })}
            <DropdownCaret />
          </Button>
        )}
      />
      <PopoverContent placement="topLeft" sideOffset={12} className={styles.panel} aria-label={t('cfg.dirty_bar_unsaved')}>
        <ul ref={listRef} className={styles.list}>
          {changes.map(({ field, before, after, isSettled }) => {
            const label = t(field.labelKey);
            // The payload rules are one document edited as a whole; a single part of it is not undone here.
            const canRevert = configGroupOf(field.id)?.variant !== 'payload-builder';
            return (
              <li key={field.id} className={styles.row}>
                <button
                  type="button"
                  className={styles.open}
                  onClick={() => {
                    setIsOpen(false);
                    onOpen(field);
                  }}
                >
                  <span className={styles.name}>{label}</span>
                  {canRevert && (
                    <span className={styles.values}>
                      <span className={styles.before}>{describeConfigValue(field, before, t)}</span>
                      <ArrowRightOutlined aria-hidden="true" className={`rtl-mirror ${styles.arrow}`} />
                      <span className={styles.after}>{isSettled ? describeConfigValue(field, after, t) : t('cfg.value_incomplete')}</span>
                    </span>
                  )}
                </button>
                {canRevert && (
                  <ToolButton
                    size="sm"
                    variant="ghost"
                    icon={<UndoOutlined />}
                    label={t('common.action_on', { action: t('cfg.revert'), target: label })}
                    tooltip={t('cfg.revert')}
                    disabled={isSaving}
                    data-undo=""
                    onClick={(event) => revertAt(field, event.currentTarget)}
                  />
                )}
              </li>
            );
          })}
        </ul>
      </PopoverContent>
    </Popover>
  );
}
