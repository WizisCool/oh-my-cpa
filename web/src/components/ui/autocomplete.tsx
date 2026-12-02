import * as React from 'react';
import { Autocomplete as AutocompletePrimitive } from '@base-ui/react/autocomplete';
import { X } from 'lucide-react';
import { cn } from '@/lib/utils';
import { LineSlot } from '@/components/ui/line-slot';
import { DropdownCaret } from '@/components/ui/dropdown-caret';
import { OVERLAY_Z } from '@/components/ui/overlay-z';

export interface AutoCompleteOption {
  value: string;
  label?: React.ReactNode;
  disabled?: boolean;
  [key: string]: unknown;
}

export interface AutoCompleteProps {
  id?: string;
  value?: string;
  defaultValue?: string;
  options?: AutoCompleteOption[];
  placeholder?: string;
  disabled?: boolean;
  size?: 'sm' | 'default' | 'lg' | 'small' | 'middle' | 'large';
  status?: 'error' | 'warning';
  prefix?: React.ReactNode;
  suffix?: React.ReactNode;
  allowClear?: boolean;
  clearLabel?: string;
  showCaret?: boolean;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  filterOption?: boolean | ((input: string, option?: AutoCompleteOption) => boolean);
  onChange?: (value: string) => void;
  onSelect?: (value: string, option: AutoCompleteOption) => void;
  className?: string;
  inputClassName?: string;
  style?: React.CSSProperties;
  'aria-label'?: string;
  'aria-labelledby'?: string;
  'aria-describedby'?: string;
  'data-testid'?: string;
  'data-alias-field'?: string;
}

function mergeClassName<S>(
  base: string,
  className?: string | ((state: S) => string | undefined),
): string | ((state: S) => string | undefined) {
  if (typeof className === 'function') {
    return (state: S) => cn(base, className(state));
  }
  return cn(base, className);
}

// Composable shadcn-style primitives backed directly by @base-ui/react/autocomplete.
const AutocompleteRoot = AutocompletePrimitive.Root;
const AutocompleteValue = AutocompletePrimitive.Value;

function AutocompleteInputGroup({
  className,
  ...props
}: React.ComponentProps<typeof AutocompletePrimitive.InputGroup>) {
  return (
    <AutocompletePrimitive.InputGroup
      data-slot="autocomplete"
      className={mergeClassName(
        'group/autocomplete relative inline-flex h-8 w-full min-w-0 items-center rounded-md border-0 bg-field text-body text-foreground shadow-well transition-[background-color,box-shadow] hover:not-focus-within:bg-field-hover hover:not-focus-within:shadow-field-hover focus-within:shadow-field-focus',
        className,
      )}
      {...props}
    />
  );
}

function AutocompleteInput({
  className,
  ...props
}: React.ComponentProps<typeof AutocompletePrimitive.Input>) {
  return (
    <AutocompletePrimitive.Input
      data-slot="autocomplete-input"
      className={mergeClassName(
        'h-full min-w-0 flex-1 border-0 bg-transparent px-2.5 text-body text-foreground outline-none placeholder:text-muted-foreground disabled:cursor-not-allowed',
        className,
      )}
      {...props}
    />
  );
}

function AutocompleteTrigger({
  className,
  ...props
}: React.ComponentProps<typeof AutocompletePrimitive.Trigger>) {
  return (
    <AutocompletePrimitive.Trigger
      data-slot="autocomplete-trigger"
      className={mergeClassName(
        'inline-flex h-full cursor-pointer items-center border-0 bg-transparent pr-2.5 pl-1 text-muted-foreground disabled:cursor-not-allowed',
        className,
      )}
      {...props}
    />
  );
}

export interface AutocompleteContentProps extends React.ComponentProps<typeof AutocompletePrimitive.Popup> {
  side?: AutocompletePrimitive.Positioner.Props['side'];
  sideOffset?: AutocompletePrimitive.Positioner.Props['sideOffset'];
  align?: AutocompletePrimitive.Positioner.Props['align'];
  alignOffset?: AutocompletePrimitive.Positioner.Props['alignOffset'];
  anchor?: AutocompletePrimitive.Positioner.Props['anchor'];
  collisionPadding?: AutocompletePrimitive.Positioner.Props['collisionPadding'];
  keepMounted?: boolean;
  positionerClassName?: string;
  positionerStyle?: React.CSSProperties;
}

function AutocompleteContent({
  className,
  children,
  side = 'bottom',
  sideOffset = 6,
  align = 'start',
  alignOffset = 0,
  anchor,
  collisionPadding = 12,
  keepMounted,
  positionerClassName,
  positionerStyle,
  style,
  ...props
}: AutocompleteContentProps) {
  return (
    <AutocompletePrimitive.Portal keepMounted={keepMounted}>
      <AutocompletePrimitive.Positioner
        anchor={anchor}
        side={side}
        sideOffset={sideOffset}
        align={align}
        alignOffset={alignOffset}
        collisionPadding={collisionPadding}
        style={{ zIndex: OVERLAY_Z.select, ...positionerStyle }}
        className={cn('outline-none', positionerClassName)}
      >
        <AutocompletePrimitive.Popup
          data-slot="combobox-content"
          style={{ width: 'var(--anchor-width)', maxWidth: 'calc(100vw - 24px)', ...style }}
          className={cn(
            'omc-float-surface max-h-[min(260px,var(--available-height,260px))] overflow-y-auto overscroll-contain rounded-lg border-0 bg-popover p-1 text-popover-foreground shadow-float outline-none',
            className,
          )}
          {...props}
        >
          {children}
        </AutocompletePrimitive.Popup>
      </AutocompletePrimitive.Positioner>
    </AutocompletePrimitive.Portal>
  );
}

function AutocompleteList({
  className,
  ...props
}: React.ComponentProps<typeof AutocompletePrimitive.List>) {
  return (
    <AutocompletePrimitive.List
      data-slot="autocomplete-list"
      className={cn('flex flex-col gap-0.5 outline-none', className)}
      {...props}
    />
  );
}

function AutocompleteItem({
  className,
  children,
  ...props
}: React.ComponentProps<typeof AutocompletePrimitive.Item>) {
  return (
    <AutocompletePrimitive.Item
      data-slot="combobox-item"
      className={cn(
        'flex min-h-8 w-full cursor-pointer items-center truncate rounded-md border-0 bg-transparent px-2.5 py-1.5 text-left text-body text-foreground outline-none transition-colors select-none [@media(pointer:coarse)]:min-h-10',
        'data-[highlighted]:bg-hover-inset data-[selected]:bg-selected data-[selected]:font-medium',
        'data-[disabled]:pointer-events-none data-[disabled]:opacity-45',
        className,
      )}
      {...props}
    >
      <LineSlot>{children}</LineSlot>
    </AutocompletePrimitive.Item>
  );
}

function AutocompleteGroup({
  className,
  ...props
}: React.ComponentProps<typeof AutocompletePrimitive.Group>) {
  return (
    <AutocompletePrimitive.Group
      data-slot="autocomplete-group"
      className={cn('flex flex-col gap-0.5', className)}
      {...props}
    />
  );
}

function AutocompleteLabel({
  className,
  ...props
}: React.ComponentProps<typeof AutocompletePrimitive.GroupLabel>) {
  return (
    <AutocompletePrimitive.GroupLabel
      data-slot="combobox-group-label"
      className={cn('px-2.5 pt-2 pb-1 text-caption font-medium text-muted-foreground select-none', className)}
      {...props}
    />
  );
}

const AutocompleteGroupLabel = AutocompleteLabel;

function AutocompleteEmpty({
  className,
  ...props
}: React.ComponentProps<typeof AutocompletePrimitive.Empty>) {
  return (
    <AutocompletePrimitive.Empty
      data-slot="autocomplete-empty"
      className={cn('empty:p-0 px-3 py-5 text-center text-caption text-muted-foreground', className)}
      {...props}
    />
  );
}

function AutocompleteClear({
  className,
  ...props
}: React.ComponentProps<typeof AutocompletePrimitive.Clear>) {
  return (
    <AutocompletePrimitive.Clear
      data-slot="autocomplete-clear"
      className={cn(
        'inline-flex size-4 cursor-pointer items-center justify-center rounded-xs border-0 bg-transparent p-0 text-muted-foreground transition-colors hover:bg-hover-inset hover:text-foreground',
        className,
      )}
      {...props}
    />
  );
}

function AutocompleteSeparator({
  className,
  ...props
}: React.ComponentProps<typeof AutocompletePrimitive.Separator>) {
  return (
    <AutocompletePrimitive.Separator
      data-slot="autocomplete-separator"
      className={cn('my-1 h-[var(--hairline)] bg-border-soft', className)}
      {...props}
    />
  );
}

function normalizeAutoCompleteSize(size?: AutoCompleteProps['size']): 'sm' | 'default' | 'lg' {
  if (size === 'sm' || size === 'small') return 'sm';
  if (size === 'lg' || size === 'large') return 'lg';
  return 'default';
}

function preventBaseUI(e: React.KeyboardEvent): void {
  (e as React.KeyboardEvent & { preventBaseUIHandler?: () => void }).preventBaseUIHandler?.();
}

export function AutoComplete(rawProps: AutoCompleteProps) {
  const isControlled = 'value' in rawProps;
  const {
    id,
    value,
    defaultValue = '',
    options = [],
    placeholder,
    disabled,
    size,
    status,
    prefix,
    suffix,
    allowClear = false,
    clearLabel = 'Clear',
    showCaret = false,
    open: controlledOpen,
    onOpenChange,
    filterOption = true,
    onChange,
    onSelect,
    className,
    inputClassName,
    style,
    'aria-label': ariaLabel,
    'aria-labelledby': ariaLabelledBy,
    'aria-describedby': ariaDescribedBy,
    'data-testid': testId,
    'data-alias-field': aliasField,
  } = rawProps;

  const [uncontrolledValue, setUncontrolledValue] = React.useState(defaultValue);
  const currentValue = isControlled ? (value ?? '') : uncontrolledValue;
  const isComposingRef = React.useRef(false);
  const [composingDraft, setComposingDraft] = React.useState<string | null>(null);
  const inputDisplayValue = composingDraft ?? currentValue;

  const [uncontrolledOpen, setUncontrolledOpen] = React.useState(false);
  const isOpen = controlledOpen !== undefined ? controlledOpen : uncontrolledOpen;
  const anchorRef = React.useRef<HTMLDivElement>(null);
  const inputRef = React.useRef<HTMLInputElement>(null);

  const setOpen = React.useCallback(
    (next: boolean) => {
      if (disabled) return;
      if (controlledOpen === undefined) setUncontrolledOpen(next);
      onOpenChange?.(next);
    },
    [controlledOpen, disabled, onOpenChange],
  );

  const filtered = React.useMemo(() => {
    const trimmed = currentValue.trim();
    if (!trimmed || filterOption === false) return options;
    if (typeof filterOption === 'function') {
      return options.filter((opt) => filterOption(currentValue, opt));
    }
    const lower = trimmed.toLowerCase();
    return options.filter((opt) => {
      const labelStr = typeof opt.label === 'string' ? opt.label : opt.value;
      return labelStr.toLowerCase().includes(lower) || opt.value.toLowerCase().includes(lower);
    });
  }, [currentValue, filterOption, options]);

  const filteredValues = React.useMemo(() => filtered.map((opt) => opt.value), [filtered]);
  const optionByValue = React.useMemo(() => {
    const map = new Map<string, AutoCompleteOption>();
    for (const opt of options) map.set(opt.value, opt);
    return map;
  }, [options]);

  const showPopup = isOpen && !disabled && filtered.length > 0;
  const resolvedSize = normalizeAutoCompleteSize(size);
  const hasTrailingAddon = Boolean(allowClear && currentValue !== '' && !disabled) || suffix !== undefined;

  // Capture Escape while the popup is open and focus is inside this AutoComplete so an enclosing
  // AppModal/Sheet/ConfirmDialogHost sees defaultPrevented=true and stays open without hijacking
  // Escape pressed on unrelated controls.
  React.useEffect(() => {
    if (!showPopup) return undefined;
    const onKeyDownCapture = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.isComposing || event.keyCode === 229) return;
      if (event.target !== inputRef.current && !anchorRef.current?.contains(event.target as Node)) {
        return;
      }
      event.preventDefault();
    };
    document.addEventListener('keydown', onKeyDownCapture, true);
    return () => document.removeEventListener('keydown', onKeyDownCapture, true);
  }, [showPopup]);

  return (
    <AutocompleteRoot
      mode="list"
      filter={null}
      items={filteredValues}
      value={inputDisplayValue}
      open={showPopup}
      openOnInputClick={options.length > 0}
      autoHighlight="always"
      disabled={disabled}
      onOpenChange={(next, details) => {
        if (
          !next &&
          details.reason === 'outside-press' &&
          anchorRef.current?.contains(details.event.target as Node)
        ) {
          details.cancel();
          return;
        }
        setOpen(next);
      }}
      onValueChange={(next, details) => {
        if (details.reason === 'escape-key') {
          details.cancel();
          return;
        }
        if (details.reason === 'input-change' && isComposingRef.current) {
          setComposingDraft(next);
          return;
        }
        if (composingDraft !== null) setComposingDraft(null);
        if (!isControlled) setUncontrolledValue(next);
        onChange?.(next);
        if (details.reason === 'item-press') {
          const opt = optionByValue.get(next);
          if (opt && !opt.disabled) onSelect?.(opt.value, opt);
        } else if (details.reason === 'input-change' && !disabled) {
          setOpen(true);
        }
      }}
    >
      <AutocompleteInputGroup
        ref={anchorRef}
        data-size={resolvedSize}
        data-status={status}
        style={style}
        className={cn(
          resolvedSize === 'sm' && 'h-7',
          resolvedSize === 'default' && 'h-8',
          resolvedSize === 'lg' && 'h-10',
          disabled && 'cursor-not-allowed opacity-50',
          status === 'error' && 'shadow-field-invalid focus-within:shadow-field-invalid-focus',
          status === 'warning' &&
            'shadow-field-warning hover:not-focus-within:shadow-field-warning focus-within:shadow-field-warning-focus',
          className,
        )}
      >
        {prefix ? (
          <span className="inline-flex shrink-0 items-center pl-2.5 text-muted-foreground" aria-hidden="true">
            {prefix}
          </span>
        ) : null}
        <AutocompleteInput
          ref={inputRef}
          id={id}
          aria-label={ariaLabel}
          aria-labelledby={ariaLabelledBy}
          aria-describedby={ariaDescribedBy}
          data-testid={testId}
          data-alias-field={aliasField}
          disabled={disabled}
          placeholder={placeholder}
          onCompositionStart={() => {
            isComposingRef.current = true;
          }}
          onCompositionEnd={(e) => {
            isComposingRef.current = false;
            const committed = e.currentTarget.value;
            setComposingDraft(null);
            if (committed !== currentValue) {
              if (!isControlled) setUncontrolledValue(committed);
              onChange?.(committed);
            }
            if (!disabled && options.length > 0) setOpen(true);
          }}
          onFocus={() => {
            if (!disabled && options.length > 0) setOpen(true);
          }}
          onClick={() => {
            if (!disabled && !isOpen && options.length > 0) setOpen(true);
          }}
          onKeyDown={(e) => {
            if (e.nativeEvent.isComposing || e.keyCode === 229) {
              preventBaseUI(e);
              return;
            }
            if (e.key === 'Escape' && !showPopup) {
              preventBaseUI(e);
              return;
            }
            if (e.key === 'ArrowDown' && !showPopup && filtered.length > 0) {
              e.preventDefault();
              setOpen(true);
            }
          }}
          className={cn(
            prefix && 'pl-1.5',
            (showCaret || hasTrailingAddon) && 'pr-1',
            inputClassName,
          )}
        />
        {hasTrailingAddon ? (
          <span className={cn('inline-flex shrink-0 items-center gap-1', !showCaret && 'pr-2')}>
            {allowClear && currentValue !== '' && !disabled ? (
              <AutocompleteClear aria-label={clearLabel}>
                <X className="size-3" />
              </AutocompleteClear>
            ) : null}
            {suffix !== undefined ? (
              <span className="inline-flex shrink-0 items-center text-muted-foreground">{suffix}</span>
            ) : null}
          </span>
        ) : null}
        {showCaret ? (
          <AutocompleteTrigger tabIndex={-1} disabled={disabled} aria-hidden="true">
            <DropdownCaret className="group-data-[popup-open]/autocomplete:rotate-180 group-data-[popup-open]/autocomplete:text-foreground" />
          </AutocompleteTrigger>
        ) : null}
      </AutocompleteInputGroup>

      <AutocompleteContent anchor={anchorRef} initialFocus={false} finalFocus={false}>
        <AutocompleteList>
          {filtered.map((opt, idx) => (
            <AutocompleteItem
              key={opt.value}
              index={idx}
              value={opt.value}
              disabled={opt.disabled}
              aria-selected={opt.value === currentValue}
              data-selected={opt.value === currentValue ? '' : undefined}
            >
              {opt.label ?? opt.value}
            </AutocompleteItem>
          ))}
        </AutocompleteList>
      </AutocompleteContent>
    </AutocompleteRoot>
  );
}

export {
  AutocompleteRoot,
  AutocompleteInputGroup,
  AutocompleteInput,
  AutocompleteTrigger,
  AutocompleteContent,
  AutocompleteList,
  AutocompleteItem,
  AutocompleteGroup,
  AutocompleteLabel,
  AutocompleteGroupLabel,
  AutocompleteEmpty,
  AutocompleteClear,
  AutocompleteSeparator,
  AutocompleteValue,
  AutocompletePrimitive,
};
