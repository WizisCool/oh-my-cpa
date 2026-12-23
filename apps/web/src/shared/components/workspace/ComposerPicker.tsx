import React from 'react';
import { Popover, PopoverContent, PopoverTrigger } from '@/shared/components/ui/popover';
import { Button } from '@/shared/components/ui/button';
import { cn } from '@/shared/lib/utils';
import { DropdownCaret } from '@/shared/components/ui/dropdown-caret';
import { CheckOutlined } from '../icons';
import { nextPickerIndex, pickerRoom, PICKER_GAP } from './pickerNavigation';
import type { PickerRoom } from './pickerNavigation';
import styles from './Workspace.module.css';

interface ComposerPickerProps {
  label: string;
  valueLabel: string;
  icon?: React.ReactNode;
  testId: string;
  contentTestId: string;
  isDisabled?: boolean;
  isUnset?: boolean;
  /** The stored choice has not been read yet: the trigger holds its place without naming a value. */
  isPending?: boolean;
  className?: string;
  surfaceClassName?: string;
  onOpenChange?: (isOpen: boolean) => void;
  children: (close: () => void) => React.ReactNode;
}

/** Both message settings share one floating surface and one focus/confirmation policy. */
export function ComposerPicker({
  label, valueLabel, icon, testId, contentTestId, isDisabled = false, isUnset = false, isPending = false, className, surfaceClassName, onOpenChange, children,
}: ComposerPickerProps) {
  const [isOpen, setIsOpen] = React.useState(false);
  const triggerRef = React.useRef<HTMLButtonElement>(null);
  const contentRef = React.useRef<HTMLDivElement>(null);
  const [room, setRoom] = React.useState<PickerRoom>({ placement: 'topRight', height: 0 });
  const changeOpen = (next: boolean) => {
    const trigger = triggerRef.current;
    if (next && trigger) {
      const bounds = trigger.getBoundingClientRect();
      setRoom(pickerRoom(bounds.top, bounds.bottom, window.visualViewport?.height ?? window.innerHeight));
    }
    setIsOpen(next);
    onOpenChange?.(next);
  };
  const close = () => {
    changeOpen(false);
    triggerRef.current?.focus({ preventScroll: true });
  };

  React.useEffect(() => {
    if (isDisabled && isOpen) {
      setIsOpen(false);
      onOpenChange?.(false);
    }
  }, [isDisabled, isOpen, onOpenChange]);

  const focusInitial = React.useCallback(() => {
    const first = contentRef.current?.querySelector<HTMLElement>('[data-picker-search] input, [data-picker-list] [tabindex="0"]');
    if (first?.matches('[role="option"]')) first.scrollIntoView({ block: 'nearest' });
    return first ?? null;
  }, []);

  return (
    <Popover
      open={isOpen && !isDisabled && !isPending}
      onOpenChange={(next) => {
        if (!isDisabled || !next) changeOpen(next);
      }}
    >
      <PopoverTrigger
        render={
          <Button
            ref={triggerRef}
            variant="ghost"
            size="sm"
            className={[styles['picker-trigger'], className].filter(Boolean).join(' ')}
            data-testid={testId}
            data-state={isPending ? 'pending' : isUnset ? 'unset' : undefined}
            aria-label={isPending ? label : `${label}: ${valueLabel}`}
            aria-busy={isPending || undefined}
            aria-haspopup="dialog"
            aria-expanded={isOpen && !isDisabled}
            disabled={isDisabled || isPending}
            onKeyDown={(event) => {
              if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
                event.preventDefault();
                changeOpen(true);
              }
            }}
          >
            {icon && <span className={styles['picker-trigger-icon']} aria-hidden="true">{icon}</span>}
            {isPending
              ? <span className={styles['picker-trigger-pending']} />
              : <span className={cn(styles['picker-trigger-value'], 'glyph-label is-clipped')} data-tip={valueLabel} data-tip-overflow="">{valueLabel}</span>}
            <DropdownCaret className={styles['picker-caret']} />
          </Button>
        }
      />
      <PopoverContent
        placement={room.placement}
        sideOffset={PICKER_GAP}
        initialFocus={focusInitial}
        finalFocus={triggerRef}
        className={cn('bg-card p-0', styles['picker-popover'])}
      >
        <div
          ref={contentRef}
          className={[styles['picker-surface'], surfaceClassName].filter(Boolean).join(' ')}
          role="dialog"
          aria-label={label}
          data-testid={contentTestId}
          style={room.height ? { maxHeight: room.height } : undefined}
          onKeyDown={(event) => {
            if (event.key === 'Escape') {
              event.preventDefault();
              event.stopPropagation();
              close();
            }
            if (event.target instanceof HTMLInputElement) {
              const options = contentRef.current?.querySelectorAll<HTMLButtonElement>('[role="option"]');
              if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
                event.preventDefault();
                const option = event.key === 'ArrowUp' ? options?.[options.length - 1] : options?.[0];
                option?.focus({ preventScroll: true });
                option?.scrollIntoView({ block: 'nearest' });
              } else if (event.key === 'Enter') {
                event.preventDefault();
                options?.[0]?.click();
              }
            }
          }}
        >
          {children(close)}
        </div>
      </PopoverContent>
    </Popover>
  );
}

export interface PickerOption {
  value: string;
  label: string;
  accessibleLabel?: string;
  icon?: React.ReactNode;
  detail?: string;
  /** A second, quieter line under the name: what the choice is, such as a model's window and price. */
  secondary?: React.ReactNode;
}

/** A named run of options inside one list, such as the models chosen recently. */
export interface PickerOptionGroup {
  key: string;
  /** Absent for a list's only group, which needs no heading. */
  label?: string;
  options: PickerOption[];
}

interface ComposerPickerListProps {
  label: string;
  /** One run of options; `groups` takes over when both are given. */
  options?: PickerOption[];
  groups?: PickerOptionGroup[];
  value: string;
  onSelect: (value: string) => void;
  optionTestId?: string;
  shouldShowSelectionMark?: boolean;
}

const NO_OPTIONS: PickerOption[] = [];

/**
 * Named choices keep a roving tab stop, while arrows do not alter the outgoing request.
 *
 * Groups share one listbox, so the arrows run through every group; an option can be listed in two
 * groups (a recent model is also in the full list), so the roving stop is a position, not a value.
 */
export function ComposerPickerList({ label, options = NO_OPTIONS, groups, value, onSelect, optionTestId, shouldShowSelectionMark = true }: ComposerPickerListProps) {
  const runs = React.useMemo<PickerOptionGroup[]>(() => groups ?? [{ key: 'all', options }], [groups, options]);
  const flat = React.useMemo(() => runs.flatMap(run => run.options), [runs]);
  const [activeIndex, setActiveIndex] = React.useState(() => Math.max(0, flat.findIndex(option => option.value === value)));
  const listRef = React.useRef<HTMLDivElement>(null);
  const groupID = React.useId();
  const current = Math.min(activeIndex, Math.max(0, flat.length - 1));
  let position = -1;
  return (
    <div ref={listRef} className={styles['picker-list']} data-picker-list role="listbox" aria-label={label} onKeyDown={event => {
      const next = nextPickerIndex(event.key, current, flat.length);
      if (next === null) return;
      event.preventDefault();
      setActiveIndex(next);
      const option = listRef.current?.querySelectorAll<HTMLButtonElement>('[role="option"]')[next];
      option?.focus({ preventScroll: true });
      option?.scrollIntoView({ block: 'nearest' });
    }}>
      {runs.map(run => {
        const rows = run.options.map(option => {
          position += 1;
          const index = position;
          return (
            <button
              key={`${run.key}:${option.value}`}
              type="button"
              role="option"
              aria-label={option.accessibleLabel ?? option.label}
              aria-selected={option.value === value}
              tabIndex={index === current ? 0 : -1}
              className={styles['picker-option']}
              data-testid={optionTestId}
              data-value={option.value}
              onFocus={() => setActiveIndex(index)}
              onClick={() => onSelect(option.value)}
            >
              {option.icon && <span className={styles['picker-option-icon']} aria-hidden="true">{option.icon}</span>}
              {option.secondary ? (
                <span className={styles['picker-option-copy']}>
                  <span className={cn(styles['picker-option-name'], 'glyph-label is-clipped')} data-tip={option.label} data-tip-overflow="">{option.label}</span>
                  <span className={styles['picker-option-secondary']}>{option.secondary}</span>
                </span>
              ) : (
                <span className={cn(styles['picker-option-name'], 'glyph-label is-clipped')} data-tip={option.label} data-tip-overflow="">{option.label}</span>
              )}
              {option.detail && <span className={cn(styles['picker-option-detail'], 'glyph-label is-clipped')}>{option.detail}</span>}
              {shouldShowSelectionMark && <span className={styles['picker-option-check']} aria-hidden="true">{option.value === value && <CheckOutlined />}</span>}
            </button>
          );
        });
        if (!run.label) return <React.Fragment key={run.key}>{rows}</React.Fragment>;
        const headingID = `${groupID}-${run.key}`;
        return (
          <div key={run.key} role="group" aria-labelledby={headingID} className={styles['picker-group']}>
            <span id={headingID} className={styles['picker-group-label']}>{run.label}</span>
            {rows}
          </div>
        );
      })}
    </div>
  );
}
