import * as React from 'react';
import { Combobox as ComboboxPrimitive } from '@base-ui/react/combobox';
import { useVirtualizer } from '@tanstack/react-virtual';
import Check from 'kubai-icons-react/line/icons/check';
import LoaderCircle from 'kubai-icons-react/line/icons/loader-circle';
import Plus from 'kubai-icons-react/line/icons/plus';
import Search from 'kubai-icons-react/line/icons/search';
import X from 'kubai-icons-react/line/icons/x';
import { cn } from '@/shared/lib/utils';
import { LineSlot, lineSlotChildren } from '@/shared/components/ui/line-slot';
import { DropdownCaret } from '@/shared/components/ui/dropdown-caret';
import { OVERLAY_Z } from '@/shared/components/ui/overlay-z';

export type ComboboxValue = string | number;

export interface ComboboxOption {
  value?: ComboboxValue;
  label?: React.ReactNode;
  disabled?: boolean;
  title?: string;
  searchText?: string;
  search?: string;
  options?: ComboboxOption[];
  [key: string]: unknown;
}

export interface ComboboxSearchConfig<OptionType extends ComboboxOption = ComboboxOption> {
  searchValue?: string;
  onSearch?: (value: string) => void;
  filterOption?: boolean | ((input: string, option?: OptionType) => boolean);
  optionFilterProp?: string | string[];
  autoClearSearchValue?: boolean;
}

export interface ComboboxTagRenderProps {
  value: ComboboxValue;
  label: React.ReactNode;
  closable: boolean;
  onClose: () => void;
}

export interface ComboboxProps<
  ValueType = ComboboxValue | ComboboxValue[],
  OptionType extends ComboboxOption = ComboboxOption,
> {
  id?: string;
  mode?: 'single' | 'multiple' | 'tags';
  value?: ValueType;
  defaultValue?: ValueType;
  options?: OptionType[];
  placeholder?: React.ReactNode;
  prefix?: React.ReactNode;
  disabled?: boolean;
  loading?: boolean;
  allowClear?: boolean;
  maxTagCount?: number | 'responsive';
  maxTagPlaceholder?: React.ReactNode | ((omittedValues: ComboboxValue[]) => React.ReactNode);
  maxCount?: number;
  size?: 'sm' | 'default' | 'lg';
  variant?: 'filled' | 'borderless';
  status?: 'error' | 'warning';
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  showSearch?: boolean | ComboboxSearchConfig<OptionType>;
  filterOption?: boolean | ((input: string, option?: OptionType) => boolean);
  onSearch?: (value: string) => void;
  tokenSeparators?: string[] | ((input: string) => string[]);
  virtual?: boolean;
  listHeight?: number;
  listItemHeight?: number;
  popupMatchSelectWidth?: boolean | number;
  suffixIcon?: React.ReactNode | null;
  notFoundContent?: React.ReactNode;
  searchPlaceholder?: string;
  emptyText?: React.ReactNode;
  clearLabel?: string;
  formatAddLabel?: (value: string) => React.ReactNode;
  labelRender?: (item: { value: ComboboxValue; label: React.ReactNode }) => React.ReactNode;
  optionRender?: (
    option: { key: string; label: React.ReactNode; value: ComboboxValue; data: OptionType },
    info: { index: number },
  ) => React.ReactNode;
  tagRender?: (props: ComboboxTagRenderProps) => React.ReactNode;
  dropdownRender?: (menu: React.ReactNode) => React.ReactNode;
  onChange?: (value: ValueType, option?: OptionType | OptionType[]) => void;
  onSelect?: (value: never, option: OptionType) => void;
  onDeselect?: (value: never, option: OptionType) => void;
  className?: string;
  classNames?: { popup?: { root?: string } };
  popupClassName?: string;
  style?: React.CSSProperties;
  'aria-label'?: string;
  'aria-labelledby'?: string;
  'aria-describedby'?: string;
  'data-testid'?: string;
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

// Composable shadcn-style primitives backed directly by @base-ui/react/combobox.
const ComboboxRoot = ComboboxPrimitive.Root;

function ComboboxTrigger({
  className,
  ...props
}: React.ComponentProps<typeof ComboboxPrimitive.Trigger>) {
  return (
    <ComboboxPrimitive.Trigger
      data-slot="combobox-trigger"
      className={mergeClassName(
        cn(
          'group/combobox inline-flex min-w-0 cursor-pointer items-center justify-between gap-2 rounded-md border-0 bg-field text-body text-foreground shadow-well outline-none transition-[background-color,box-shadow,color] select-none',
          'hover:not-data-[popup-open]:bg-field-hover hover:not-data-[popup-open]:shadow-field-hover focus-visible:not-data-[popup-open]:shadow-focus data-[popup-open]:shadow-field-focus',
          'disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-50',
        ),
        className,
      )}
      {...props}
    />
  );
}

function ComboboxInputGroup({
  className,
  ...props
}: React.ComponentProps<typeof ComboboxPrimitive.InputGroup>) {
  return (
    <ComboboxPrimitive.InputGroup
      data-slot="combobox"
      className={mergeClassName(
        'inline-flex min-h-8 w-full min-w-0 items-center gap-1 rounded-md border-0 bg-field px-2 text-body text-foreground shadow-well transition-[background-color,box-shadow] hover:not-focus-within:bg-field-hover hover:not-focus-within:shadow-field-hover focus-within:shadow-field-focus',
        className,
      )}
      {...props}
    />
  );
}

function ComboboxInput({
  className,
  ...props
}: React.ComponentProps<typeof ComboboxPrimitive.Input>) {
  return (
    <ComboboxPrimitive.Input
      data-slot="combobox-input"
      className={mergeClassName(
        'h-6 min-w-0 flex-1 border-0 bg-transparent p-0 text-body text-foreground outline-none placeholder:text-muted-foreground disabled:cursor-not-allowed',
        className,
      )}
      {...props}
    />
  );
}

export interface ComboboxContentProps extends React.ComponentProps<typeof ComboboxPrimitive.Popup> {
  side?: ComboboxPrimitive.Positioner.Props['side'];
  sideOffset?: ComboboxPrimitive.Positioner.Props['sideOffset'];
  align?: ComboboxPrimitive.Positioner.Props['align'];
  alignOffset?: ComboboxPrimitive.Positioner.Props['alignOffset'];
  anchor?: ComboboxPrimitive.Positioner.Props['anchor'];
  collisionPadding?: ComboboxPrimitive.Positioner.Props['collisionPadding'];
  keepMounted?: boolean;
  positionerClassName?: string;
  positionerStyle?: React.CSSProperties;
}

function ComboboxContent({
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
}: ComboboxContentProps) {
  return (
    <ComboboxPrimitive.Portal keepMounted={keepMounted}>
      <ComboboxPrimitive.Positioner
        anchor={anchor}
        side={side}
        sideOffset={sideOffset}
        align={align}
        alignOffset={alignOffset}
        collisionPadding={collisionPadding}
        style={{ zIndex: OVERLAY_Z.select, ...positionerStyle }}
        className={cn('outline-none', positionerClassName)}
      >
        <ComboboxPrimitive.Popup
          data-slot="combobox-content"
          style={style}
          className={mergeClassName(
            'omc-float-surface flex flex-col overflow-hidden rounded-lg border-0 bg-popover text-popover-foreground shadow-float outline-none',
            className,
          )}
          {...props}
        >
          {children}
        </ComboboxPrimitive.Popup>
      </ComboboxPrimitive.Positioner>
    </ComboboxPrimitive.Portal>
  );
}

function ComboboxList({
  className,
  ...props
}: React.ComponentProps<typeof ComboboxPrimitive.List>) {
  return (
    <ComboboxPrimitive.List
      data-slot="combobox-list"
      className={mergeClassName('overflow-y-auto overscroll-contain p-1 data-[empty]:p-0 outline-none', className)}
      {...props}
    />
  );
}

export interface ComboboxItemProps extends React.ComponentProps<typeof ComboboxPrimitive.Item> {
  hideIndicator?: boolean;
}

function ComboboxItem({
  className,
  children,
  hideIndicator = false,
  ...props
}: ComboboxItemProps) {
  return (
    <ComboboxPrimitive.Item
      data-slot="combobox-item"
      className={mergeClassName(
        cn(
          'flex min-h-8 w-full cursor-pointer items-center justify-between gap-2 rounded-md border-0 bg-transparent px-2.5 py-1.5 text-left text-body text-foreground outline-none transition-colors select-none [@media(pointer:coarse)]:min-h-10',
          'data-[highlighted]:bg-hover-inset data-[selected]:bg-selected data-[selected]:font-medium',
          'data-[disabled]:pointer-events-none data-[disabled]:opacity-45',
        ),
        className,
      )}
      {...props}
    >
      {hideIndicator ? (
        children
      ) : (
        <>
          <LineSlot className="flex-1">{children}</LineSlot>
          <ComboboxPrimitive.ItemIndicator
            data-slot="combobox-item-indicator"
            className="inline-flex shrink-0 items-center text-brand"
          >
            <Check trigger="none" className="size-3.5 shrink-0" />
          </ComboboxPrimitive.ItemIndicator>
        </>
      )}
    </ComboboxPrimitive.Item>
  );
}

function ComboboxGroup({
  className,
  ...props
}: React.ComponentProps<typeof ComboboxPrimitive.Group>) {
  return (
    <ComboboxPrimitive.Group
      data-slot="combobox-group"
      className={mergeClassName('flex flex-col gap-0.5', className)}
      {...props}
    />
  );
}

function ComboboxLabel({
  className,
  ...props
}: React.ComponentProps<typeof ComboboxPrimitive.GroupLabel>) {
  return (
    <ComboboxPrimitive.GroupLabel
      data-slot="combobox-group-label"
      className={mergeClassName('px-2.5 pt-2 pb-1 text-caption font-medium text-muted-foreground select-none', className)}
      {...props}
    />
  );
}

const ComboboxGroupLabel = ComboboxLabel;

function ComboboxEmpty({
  className,
  children,
  ...props
}: React.ComponentProps<typeof ComboboxPrimitive.Empty>) {
  return (
    <ComboboxPrimitive.Empty
      data-slot="combobox-empty"
      className={mergeClassName('empty:p-0 px-3 py-5 text-center text-caption text-muted-foreground', className)}
      {...props}
    >
      {children}
    </ComboboxPrimitive.Empty>
  );
}

function ComboboxChips({
  className,
  ...props
}: React.ComponentProps<typeof ComboboxPrimitive.Chips>) {
  return (
    <ComboboxPrimitive.Chips
      data-slot="combobox-chips"
      className={mergeClassName(
        'flex min-h-8 min-w-0 w-full flex-wrap items-center gap-1 rounded-md border-0 bg-field px-2 py-1 text-body text-foreground shadow-well transition-[background-color,box-shadow] hover:not-focus-within:bg-field-hover hover:not-focus-within:shadow-field-hover focus-within:shadow-field-focus',
        className,
      )}
      {...props}
    />
  );
}

function ComboboxChip({
  className,
  ...props
}: React.ComponentProps<typeof ComboboxPrimitive.Chip>) {
  return (
    <ComboboxPrimitive.Chip
      data-slot="combobox-chip"
      className={mergeClassName(
        'inline-flex h-5 max-w-full items-center gap-1 rounded-sm bg-selected px-[7px] text-caption font-medium leading-none text-foreground',
        className,
      )}
      {...props}
    />
  );
}

function ComboboxChipRemove({
  className,
  ...props
}: React.ComponentProps<typeof ComboboxPrimitive.ChipRemove>) {
  return (
    <ComboboxPrimitive.ChipRemove
      data-slot="combobox-chip-remove"
      className={mergeClassName(
        'inline-flex size-3.5 cursor-pointer items-center justify-center rounded-xs border-0 bg-transparent p-0 text-muted-foreground hover:text-foreground',
        className,
      )}
      {...props}
    />
  );
}

function ComboboxClear({
  className,
  ...props
}: React.ComponentProps<typeof ComboboxPrimitive.Clear>) {
  return (
    <ComboboxPrimitive.Clear
      data-slot="combobox-clear"
      className={mergeClassName(
        'inline-flex size-4 cursor-pointer items-center justify-center rounded-xs border-0 bg-transparent p-0 text-muted-foreground transition-colors hover:bg-hover-inset hover:text-foreground',
        className,
      )}
      {...props}
    />
  );
}

function ComboboxSeparator({
  className,
  ...props
}: React.ComponentProps<typeof ComboboxPrimitive.Separator>) {
  return (
    <ComboboxPrimitive.Separator
      data-slot="combobox-separator"
      className={mergeClassName('my-1 h-[var(--hairline)] bg-border-soft', className)}
      {...props}
    />
  );
}

const ADD_TAG_SENTINEL = Object.freeze({ __omcAddTag: true as const });
const VALUELESS_ITEM_BRAND = Symbol('omcValuelessComboboxOption');
type ValuelessOptionItem = { readonly [VALUELESS_ITEM_BRAND]: number };
type ComboboxSelectableItem = ComboboxValue | typeof ADD_TAG_SENTINEL | ValuelessOptionItem;

function makeValuelessItem(index: number): ValuelessOptionItem {
  return Object.freeze({ [VALUELESS_ITEM_BRAND]: index });
}

function isAddTagSentinel(item: ComboboxSelectableItem | null): item is typeof ADD_TAG_SENTINEL {
  return item === ADD_TAG_SENTINEL;
}

function isValuelessItem(item: ComboboxSelectableItem | null): item is ValuelessOptionItem {
  return typeof item === 'object' && item !== null && VALUELESS_ITEM_BRAND in item;
}

type FlatRow<OptionType extends ComboboxOption> =
  | { kind: 'group'; key: string; label: React.ReactNode }
  | { kind: 'add'; key: string; text: string; selectableIndex: number }
  | { kind: 'option'; key: string; option: OptionType; optionIndex: number; selectableIndex: number };

interface FilteredGroup<OptionType extends ComboboxOption> {
  key: string;
  label?: React.ReactNode;
  entries: Array<{
    key: string;
    option: OptionType;
    optionIndex: number;
    selectableIndex: number;
  }>;
}

function splitTokens(input: string, separators?: string[] | ((raw: string) => string[])): string[] {
  if (!separators) return [input];
  if (typeof separators === 'function') return separators(input);
  if (separators.length === 0) return [input];
  return separators.reduce<string[]>((acc, sep) => acc.flatMap((part) => part.split(sep)), [input]);
}

function hasTokenSeparator(raw: string, separators?: string[] | ((input: string) => string[])): boolean {
  if (!separators) return false;
  if (typeof separators === 'function') return separators(raw).length > 1;
  return separators.some((sep) => sep !== '' && raw.includes(sep));
}

function isImeComposing(e: React.KeyboardEvent): boolean {
  return Boolean(e.nativeEvent.isComposing) || e.keyCode === 229;
}

function preventBaseUI(e: React.KeyboardEvent): void {
  (e as React.KeyboardEvent & { preventBaseUIHandler?: () => void }).preventBaseUIHandler?.();
}

export function Combobox<
  ValueType = ComboboxValue | ComboboxValue[],
  OptionType extends ComboboxOption = ComboboxOption,
>(rawProps: ComboboxProps<ValueType, OptionType>) {
  const isControlledValue = 'value' in rawProps;
  const {
    id,
    mode,
    value,
    defaultValue,
    options = [],
    placeholder,
    prefix,
    disabled,
    loading,
    allowClear,
    maxTagCount,
    maxTagPlaceholder,
    maxCount,
    size = 'default',
    variant = 'filled',
    status,
    open: controlledOpen,
    onOpenChange,
    showSearch,
    filterOption,
    onSearch,
    tokenSeparators,
    virtual,
    listHeight = 300,
    listItemHeight = 32,
    popupMatchSelectWidth = true,
    suffixIcon,
    notFoundContent,
    searchPlaceholder = 'Search…',
    emptyText = 'No matches',
    clearLabel = 'Clear',
    formatAddLabel,
    labelRender,
    optionRender,
    tagRender,
    dropdownRender,
    onChange,
    onSelect,
    onDeselect,
    className,
    classNames,
    popupClassName,
    style,
    'aria-label': ariaLabel,
    'aria-labelledby': ariaLabelledBy,
    'aria-describedby': ariaDescribedBy,
    'data-testid': testId,
  } = rawProps;

  const isMultiple = mode === 'multiple' || mode === 'tags';
  const isPopupDisabled = controlledOpen === false;
  const searchCfg: ComboboxSearchConfig<OptionType> =
    typeof showSearch === 'object' ? showSearch : {};
  const effectiveFilterOption = searchCfg.filterOption ?? filterOption;
  const effectiveOnSearch = searchCfg.onSearch ?? onSearch;
  const isSearchable = showSearch ?? true;

  const [uncontrolledValue, setUncontrolledValue] = React.useState<ValueType | undefined>(defaultValue);
  const currentValue = isControlledValue ? value : uncontrolledValue;

  const [uncontrolledOpen, setUncontrolledOpen] = React.useState(false);
  const isOpen = controlledOpen !== undefined ? controlledOpen : uncontrolledOpen;
  const isPopupActuallyOpen = !isPopupDisabled && isOpen;

  const [ownQuery, setOwnQuery] = React.useState('');
  const query = searchCfg.searchValue ?? ownQuery;
  const isComposingRef = React.useRef(false);
  const [composingDraft, setComposingDraft] = React.useState<string | null>(null);
  const inputDisplayQuery = composingDraft ?? query;
  const setQuery = React.useCallback(
    (next: string) => {
      setComposingDraft(null);
      setOwnQuery(next);
      effectiveOnSearch?.(next);
    },
    [effectiveOnSearch],
  );

  const triggerRef = React.useRef<HTMLButtonElement>(null);
  const inlineInputRef = React.useRef<HTMLInputElement>(null);
  const searchInputRef = React.useRef<HTMLInputElement>(null);
  const highlightScrollSeqRef = React.useRef(0);
  const [scrollEl, setScrollEl] = React.useState<HTMLDivElement | null>(null);

  // Capture Escape while the popup is open so an enclosing AppModal/Sheet/ConfirmDialogHost
  // sees defaultPrevented=true on its earlier document listener and stays open.
  React.useEffect(() => {
    if (!isPopupActuallyOpen) return undefined;
    const onKeyDownCapture = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.isComposing || event.keyCode === 229) return;
      event.preventDefault();
    };
    document.addEventListener('keydown', onKeyDownCapture, true);
    return () => document.removeEventListener('keydown', onKeyDownCapture, true);
  }, [isPopupActuallyOpen]);

  const emitValueChange = React.useCallback(
    (next: ValueType, option?: OptionType | OptionType[]) => {
      if (!isControlledValue) setUncontrolledValue(next);
      onChange?.(next, option);
    },
    [isControlledValue, onChange],
  );

  const hasEmptyOption = React.useMemo(
    () =>
      options.some((opt) =>
        Array.isArray(opt.options) ? opt.options.some((sub) => sub.value === '') : opt.value === '',
      ),
    [options],
  );

  const selected = React.useMemo<ComboboxValue[]>(() => {
    if (currentValue === undefined || currentValue === null) return [];
    if (Array.isArray(currentValue)) return currentValue as ComboboxValue[];
    if ((currentValue as unknown) === '' && !hasEmptyOption) return [];
    return [currentValue as unknown as ComboboxValue];
  }, [currentValue, hasEmptyOption]);

  const setOpen = React.useCallback(
    (next: boolean) => {
      if (disabled) return;
      if (controlledOpen === undefined) setUncontrolledOpen(next);
      onOpenChange?.(next);
      if (!next && searchCfg.searchValue === undefined) {
        setOwnQuery('');
      }
    },
    [controlledOpen, disabled, onOpenChange, searchCfg.searchValue],
  );

  const optionGroups = React.useMemo(() => {
    const baseGroups: { label?: React.ReactNode; options: OptionType[] }[] = options.some((opt) =>
      Array.isArray(opt.options),
    )
      ? options.map((opt) =>
          Array.isArray(opt.options)
            ? { label: opt.label, options: opt.options as OptionType[] }
            : { options: [opt] },
        )
      : [{ options }];

    if (mode !== 'tags') return baseGroups;
    const known = new Set<ComboboxValue>();
    for (const g of baseGroups) {
      for (const opt of g.options) {
        if (opt.value !== undefined) known.add(opt.value);
      }
    }
    const extra = selected
      .filter((entry) => !known.has(entry))
      .map((entry) => ({ value: entry, label: String(entry) }) as OptionType);
    if (extra.length === 0) return baseGroups;
    const [first, ...rest] = baseGroups;
    return first ? [{ ...first, options: [...extra, ...first.options] }, ...rest] : [{ options: extra }];
  }, [mode, options, selected]);

  const allListedOptions = React.useMemo(
    () => optionGroups.flatMap((g) => g.options),
    [optionGroups],
  );

  const byValue = React.useMemo(() => {
    const map = new Map<ComboboxValue, OptionType>();
    for (const opt of allListedOptions) {
      if (opt.value !== undefined) map.set(opt.value, opt);
    }
    return map;
  }, [allListedOptions]);

  const matchesQuery = React.useCallback(
    (option: OptionType) => {
      const trimmed = query.trim();
      if (!trimmed || effectiveFilterOption === false) return true;
      if (typeof effectiveFilterOption === 'function') return effectiveFilterOption(query, option);
      const lower = trimmed.toLowerCase();
      const propsToCheck = searchCfg.optionFilterProp
        ? [searchCfg.optionFilterProp].flat()
        : ['label', 'value', 'title', 'searchText', 'search'];
      return propsToCheck.some((prop) => {
        const raw = option[prop];
        if (typeof raw === 'string' || typeof raw === 'number') {
          return String(raw).toLowerCase().includes(lower);
        }
        return false;
      });
    },
    [effectiveFilterOption, query, searchCfg.optionFilterProp],
  );

  const typed = query.trim();
  const isFull = maxCount !== undefined && selected.length >= maxCount;
  const canAddTag =
    mode === 'tags' &&
    typed !== '' &&
    !isFull &&
    !allListedOptions.some((opt) => String(opt.value) === typed);

  const { flatRows, filteredGroups, selectableItems, selectableToFlatIndex } = React.useMemo(() => {
    const rows: FlatRow<OptionType>[] = [];
    const groups: FilteredGroup<OptionType>[] = [];
    const items: ComboboxSelectableItem[] = [];
    const toFlat: number[] = [];

    if (canAddTag) {
      const selectableIndex = items.length;
      toFlat.push(rows.length);
      items.push(ADD_TAG_SENTINEL);
      rows.push({ kind: 'add', key: `__add__:${typed}`, text: typed, selectableIndex });
    }

    const valueKey = (val: ComboboxValue) => `${typeof val}:${String(val)}`;
    let optionIdx = 0;
    optionGroups.forEach((group, groupIdx) => {
      const filtered = group.options.filter(matchesQuery);
      if (filtered.length === 0) return;
      if (group.label !== undefined && group.label !== null) {
        rows.push({ kind: 'group', key: `__grp__:${groupIdx}`, label: group.label });
      }
      const entries: FilteredGroup<OptionType>['entries'] = [];
      for (const opt of filtered) {
        const selectableIndex = items.length;
        const optValue: ComboboxSelectableItem =
          opt.value !== undefined ? opt.value : makeValuelessItem(optionIdx);
        toFlat.push(rows.length);
        items.push(optValue);
        const key = opt.value !== undefined ? `opt:${valueKey(opt.value)}` : `opt-idx:${optionIdx}`;
        rows.push({
          kind: 'option',
          key,
          option: opt,
          optionIndex: optionIdx,
          selectableIndex,
        });
        entries.push({ key, option: opt, optionIndex: optionIdx, selectableIndex });
        optionIdx += 1;
      }
      groups.push({ key: `__grp__:${groupIdx}`, label: group.label, entries });
    });

    return { flatRows: rows, filteredGroups: groups, selectableItems: items, selectableToFlatIndex: toFlat };
  }, [canAddTag, matchesQuery, optionGroups, typed]);

  const commitTagsFromText = React.useCallback(
    (rawText: string) => {
      const parts = splitTokens(rawText, tokenSeparators);
      const added = [
        ...new Set(
          parts.map((p) => p.trim()).filter((p) => p !== '' && !selected.includes(p)),
        ),
      ];
      const room = maxCount === undefined ? Infinity : Math.max(0, maxCount - selected.length);
      if (added.length === 0 || room <= 0) {
        setQuery('');
        return;
      }
      const next = [...selected, ...added.slice(0, room)];
      emitValueChange(
        next as unknown as ValueType,
        next.map((entry) => byValue.get(entry) ?? ({ value: entry, label: String(entry) } as OptionType)),
      );
      setQuery('');
    },
    [byValue, emitValueChange, maxCount, selected, setQuery, tokenSeparators],
  );

  const removeSelectedValue = React.useCallback(
    (val: ComboboxValue) => {
      if (disabled) return;
      const next = selected.filter((entry) => entry !== val);
      const removedOpt = byValue.get(val) ?? ({ value: val, label: String(val) } as OptionType);
      emitValueChange(
        next as unknown as ValueType,
        next.map((entry) => byValue.get(entry) ?? ({ value: entry, label: String(entry) } as OptionType)),
      );
      onDeselect?.(val as never, removedOpt);
    },
    [byValue, disabled, emitValueChange, onDeselect, selected],
  );

  const clearAll = React.useCallback(() => {
    if (disabled) return;
    if (isMultiple) {
      emitValueChange([] as unknown as ValueType, []);
    } else {
      emitValueChange(undefined as unknown as ValueType, undefined);
    }
  }, [disabled, emitValueChange, isMultiple]);

  const unfilteredRowCount = React.useMemo(
    () =>
      optionGroups.reduce(
        (sum, group) => sum + (group.label !== undefined && group.label !== null ? 1 : 0) + group.options.length,
        0,
      ),
    [optionGroups],
  );
  const useVirtual = virtual ?? unfilteredRowCount > 80;
  const rowVirtualizer = useVirtualizer({
    enabled: useVirtual && scrollEl !== null,
    count: useVirtual ? flatRows.length : 0,
    getScrollElement: () => scrollEl,
    estimateSize: (index) => (flatRows[index]?.kind === 'group' ? 30 : listItemHeight),
    overscan: 8,
  });

  const handleSearchKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (isImeComposing(e)) {
      preventBaseUI(e);
      return;
    }
    if (e.key === 'Backspace' && query === '' && isMultiple && selected.length > 0) {
      removeSelectedValue(selected[selected.length - 1]);
      return;
    }
    if (e.key === 'Enter' && mode === 'tags' && typed !== '' && !isFull && selectableItems.length === 0) {
      preventBaseUI(e);
      e.preventDefault();
      commitTagsFromText(typed);
    }
  };

  const handleListKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    if (isImeComposing(e)) {
      preventBaseUI(e);
    }
  };

  const maxVisibleTags =
    maxTagCount === 'responsive' ? 2 : typeof maxTagCount === 'number' ? maxTagCount : Infinity;
  const visibleTags = isMultiple ? selected.slice(0, maxVisibleTags) : [];
  const omittedTags = isMultiple ? selected.slice(visibleTags.length) : [];
  const overflowCount = omittedTags.length;

  const renderSingleDisplay = () => {
    if (selected.length === 0) {
      return placeholder ? <span className="truncate text-muted-foreground glyph-label is-clipped">{placeholder}</span> : null;
    }
    const current = selected[0];
    const opt = byValue.get(current);
    const fallbackLabel = opt?.label ?? String(current);
    return (
      <LineSlot className="flex-1 text-left">
        {labelRender ? labelRender({ value: current, label: fallbackLabel }) : fallbackLabel}
      </LineSlot>
    );
  };

  const renderChipLabel = (val: ComboboxValue) => {
    const opt = byValue.get(val);
    const fallbackLabel = opt?.label ?? String(val);
    return labelRender ? labelRender({ value: val, label: fallbackLabel }) : fallbackLabel;
  };

  const tagKey = (val: ComboboxValue) => `${typeof val}:${String(val)}`;

  const handleOpenChange = React.useCallback(
    (next: boolean, details: ComboboxPrimitive.Root.OpenChangeEventDetails) => {
      if (isPopupDisabled) {
        if (next) onOpenChange?.(true);
        details.cancel();
        return;
      }
      setOpen(next);
    },
    [isPopupDisabled, onOpenChange, setOpen],
  );

  const handleInputValueChange = React.useCallback(
    (next: string, details: ComboboxPrimitive.Root.ChangeEventDetails) => {
      if (details.reason === 'escape-key') {
        details.cancel();
        return;
      }
      if (details.reason === 'input-clear') {
        if (details.isItemPress && (isMultiple || searchCfg.autoClearSearchValue === false)) {
          details.cancel();
          return;
        }
        if (!details.isItemPress && searchCfg.searchValue !== undefined) {
          details.cancel();
          return;
        }
      }
      if (details.reason === 'input-change') {
        if (!isSearchable) {
          details.cancel();
          return;
        }
        if (isComposingRef.current) {
          setComposingDraft(next);
          return;
        }
        if (mode === 'tags' && hasTokenSeparator(next, tokenSeparators)) {
          details.cancel();
          commitTagsFromText(next);
          return;
        }
      }
      setQuery(next);
    },
    [commitTagsFromText, isMultiple, isSearchable, mode, searchCfg.autoClearSearchValue, searchCfg.searchValue, setQuery, tokenSeparators],
  );

  const handleItemHighlighted = React.useCallback(
    (_highlightedValue: ComboboxSelectableItem | undefined, details: ComboboxPrimitive.Root.HighlightEventDetails) => {
      if (!useVirtual || details.reason === 'pointer') return;
      const seq = ++highlightScrollSeqRef.current;
      if (details.index < 0) return;
      const flatIndex = selectableToFlatIndex[details.index];
      if (flatIndex === undefined) return;
      const scroll = () => {
        const scrollElement = rowVirtualizer.scrollElement;
        const computed =
          scrollElement && typeof getComputedStyle === 'function' ? getComputedStyle(scrollElement) : null;
        const verticalPadding = computed
          ? (parseFloat(computed.paddingTop) || 0) + (parseFloat(computed.paddingBottom) || 0)
          : 0;
        const viewportHeight = Math.max(0, (scrollElement?.clientHeight || listHeight) - verticalPadding);
        const leadingHeaderSize = rowVirtualizer.measurementsCache[0]?.size ?? 30;
        const firstOptionSize = rowVirtualizer.measurementsCache[1]?.size ?? listItemHeight;
        // Include the leading group header only when the viewport can show both rows together.
        const targetFlatIndex =
          flatIndex === 1 &&
          flatRows[0]?.kind === 'group' &&
          viewportHeight >= leadingHeaderSize + firstOptionSize
            ? 0
            : flatIndex;
        rowVirtualizer.scrollToIndex(targetFlatIndex, { align: 'auto' });
      };
      if (rowVirtualizer.scrollElement) {
        scroll();
      } else {
        queueMicrotask(() => {
          if (highlightScrollSeqRef.current === seq && rowVirtualizer.scrollElement) scroll();
        });
      }
    },
    [flatRows, listHeight, listItemHeight, rowVirtualizer, selectableToFlatIndex, useVirtual],
  );

  // `autoHighlight="always"` keeps the first/matching option ready for Enter while open, and
  // `keepHighlight` stops `pointerleave` (moving onto the scrollbar or unmounting a scrolled
  // virtualized row) from clearing the highlight back to index 0 and snapping scroll to the top.
  const rootHighlightProps = {
    autoHighlight: 'always',
    keepHighlight: true,
  } as unknown as { autoHighlight: boolean };

  const itemToStringLabel = React.useCallback(
    (item: ComboboxSelectableItem) => {
      if (isAddTagSentinel(item)) return typed;
      if (isValuelessItem(item)) return '';
      const opt = byValue.get(item);
      if (opt && typeof opt.label === 'string') return opt.label;
      return String(item ?? '');
    },
    [byValue, typed],
  );

  const itemToStringValue = React.useCallback(
    (item: ComboboxSelectableItem) =>
      isAddTagSentinel(item) || isValuelessItem(item) ? '' : String(item ?? ''),
    [],
  );

  if (isPopupDisabled && mode === 'tags' && showSearch !== false) {
    return (
      <ComboboxRoot
        multiple
        open={false}
        disabled={disabled}
        value={selected}
        inputValue={inputDisplayQuery}
        onInputValueChange={(next, details) => {
          if (details.reason === 'escape-key') {
            details.cancel();
            return;
          }
          if (details.reason === 'input-change' && isComposingRef.current) {
            setComposingDraft(next);
            return;
          }
          if (details.reason === 'input-change' && hasTokenSeparator(next, tokenSeparators)) {
            details.cancel();
            commitTagsFromText(next);
            return;
          }
          setQuery(next);
        }}
        onValueChange={(next, details) => {
          if (details.reason === 'escape-key') {
            details.cancel();
            return;
          }
          const nextList = Array.isArray(next) ? (next as ComboboxValue[]) : [];
          const removed = selected.filter((entry) => !nextList.includes(entry));
          emitValueChange(
            nextList as unknown as ValueType,
            nextList.map((entry) => byValue.get(entry) ?? ({ value: entry, label: String(entry) } as OptionType)),
          );
          for (const val of removed) {
            const opt = byValue.get(val) ?? ({ value: val, label: String(val) } as OptionType);
            onDeselect?.(val as never, opt);
          }
        }}
      >
        <ComboboxChips
          data-slot="combobox-inline-tags"
          data-status={status}
          data-testid={testId}
          style={style}
          onClick={() => inlineInputRef.current?.focus()}
          className={cn(
            disabled && 'cursor-not-allowed opacity-50',
            status === 'error' && 'shadow-field-invalid focus-within:shadow-field-invalid-focus',
            status === 'warning' &&
              'shadow-field-warning hover:not-focus-within:shadow-field-warning focus-within:shadow-field-warning-focus',
            className,
          )}
        >
          {selected.map((val) =>
            tagRender ? (
              <React.Fragment key={tagKey(val)}>
                {tagRender({
                  value: val,
                  label: renderChipLabel(val),
                  closable: !disabled,
                  onClose: () => removeSelectedValue(val),
                })}
              </React.Fragment>
            ) : (
              <ComboboxChip key={tagKey(val)}>
                <LineSlot className="leading-tight">{renderChipLabel(val)}</LineSlot>
                {!disabled ? (
                  <ComboboxChipRemove aria-label={`Remove ${String(val)}`}>
                    <X trigger="none" className="size-2.5" />
                  </ComboboxChipRemove>
                ) : null}
              </ComboboxChip>
            ),
          )}
          <ComboboxInput
            ref={inlineInputRef}
            id={id}
            disabled={disabled}
            aria-label={ariaLabel}
            aria-labelledby={ariaLabelledBy}
            aria-describedby={ariaDescribedBy}
            placeholder={selected.length === 0 && typeof placeholder === 'string' ? placeholder : undefined}
            onCompositionStart={() => {
              isComposingRef.current = true;
            }}
            onCompositionEnd={(e) => {
              isComposingRef.current = false;
              const committed = e.currentTarget.value;
              setComposingDraft(null);
              if (hasTokenSeparator(committed, tokenSeparators)) {
                commitTagsFromText(committed);
              } else if (committed !== query) {
                setQuery(committed);
              }
            }}
            onKeyDown={(e) => {
              if (isImeComposing(e)) {
                preventBaseUI(e);
                return;
              }
              if (e.key === 'Escape') {
                preventBaseUI(e);
                if (query !== '') {
                  e.stopPropagation();
                  setQuery('');
                }
                return;
              }
              if (e.key === 'Enter' && query.trim() !== '') {
                preventBaseUI(e);
                e.preventDefault();
                commitTagsFromText(query);
              }
            }}
            onBlur={() => {
              if (query.trim() !== '') commitTagsFromText(query);
            }}
            className="h-auto min-w-[80px] py-0.5"
          />
        </ComboboxChips>
      </ComboboxRoot>
    );
  }

  const widthStyle: React.CSSProperties =
    typeof popupMatchSelectWidth === 'number'
      ? { width: `min(${popupMatchSelectWidth}px, calc(100vw - 24px))` }
      : popupMatchSelectWidth
        ? { width: 'var(--anchor-width)', maxWidth: 'calc(100vw - 24px)' }
        : { minWidth: 'max(var(--anchor-width), 220px)', maxWidth: 'min(480px, calc(100vw - 24px))' };

  const renderAddItem = (
    key: string,
    text: string,
    selectableIndex: number,
    rowStyle?: React.CSSProperties,
    measureRef?: (node: Element | null) => void,
    dataIndex?: number,
  ) => (
    <ComboboxItem
      key={key}
      ref={measureRef}
      hideIndicator
      data-index={dataIndex}
      index={selectableIndex}
      value={ADD_TAG_SENTINEL}
      style={rowStyle}
    >
      <span className="min-w-0 flex-1 truncate">
        {formatAddLabel ? formatAddLabel(text) : `+ "${text}"`}
      </span>
      <Plus trigger="none" className="size-3.5 shrink-0 text-brand" />
    </ComboboxItem>
  );

  const renderOptionItem = (
    key: string,
    option: OptionType,
    optionIndex: number,
    selectableIndex: number,
    rowStyle?: React.CSSProperties,
    measureRef?: (node: Element | null) => void,
    dataIndex?: number,
  ) => {
    const isSelected = option.value !== undefined && selected.includes(option.value);
    const isOptionDisabled =
      option.value === undefined || Boolean(option.disabled) || (isMultiple && isFull && !isSelected);
    const content = optionRender
      ? optionRender(
          {
            key: String(option.value ?? optionIndex),
            label: option.label,
            value: option.value as ComboboxValue,
            data: option,
          },
          { index: optionIndex },
        )
      : (option.label ?? String(option.value ?? ''));

    return (
      <ComboboxItem
        key={key}
        ref={measureRef}
        data-index={dataIndex}
        index={selectableIndex}
        value={option.value !== undefined ? option.value : selectableItems[selectableIndex]}
        disabled={isOptionDisabled}
        style={rowStyle}
      >
        {content}
      </ComboboxItem>
    );
  };

  const renderVirtualRow = (
    row: FlatRow<OptionType>,
    rowStyle: React.CSSProperties,
    measureRef: (node: Element | null) => void,
    dataIndex: number,
  ) => {
    if (row.kind === 'group') {
      return (
        <div
          key={row.key}
          ref={measureRef}
          data-slot="combobox-group-label"
          data-index={dataIndex}
          style={rowStyle}
          role="presentation"
          className="px-2.5 pt-2 pb-1 text-caption font-medium text-muted-foreground select-none"
        >
          {row.label}
        </div>
      );
    }
    if (row.kind === 'add') {
      return renderAddItem(row.key, row.text, row.selectableIndex, rowStyle, measureRef, dataIndex);
    }
    return renderOptionItem(
      row.key,
      row.option,
      row.optionIndex,
      row.selectableIndex,
      rowStyle,
      measureRef,
      dataIndex,
    );
  };

  const menuBody = (
    <>
      <ComboboxList
        ref={setScrollEl}
        aria-label={ariaLabel}
        onKeyDown={!isSearchable ? handleListKeyDown : undefined}
        style={{ maxHeight: `min(${listHeight}px, var(--available-height, ${listHeight}px))` }}
      >
        {useVirtual ? (
          <div
            style={{
              height: `${rowVirtualizer.getTotalSize()}px`,
              width: '100%',
              position: 'relative',
            }}
          >
            {rowVirtualizer.getVirtualItems().map((vItem) =>
              renderVirtualRow(
                flatRows[vItem.index],
                {
                  position: 'absolute',
                  top: 0,
                  left: 0,
                  width: '100%',
                  transform: `translateY(${vItem.start}px)`,
                },
                rowVirtualizer.measureElement,
                vItem.index,
              ),
            )}
          </div>
        ) : (
          <div className="flex flex-col gap-0.5">
            {canAddTag ? renderAddItem(`__add__:${typed}`, typed, 0) : null}
            {filteredGroups.map((group) =>
              group.label !== undefined && group.label !== null ? (
                <ComboboxGroup key={group.key}>
                  <ComboboxLabel>{group.label}</ComboboxLabel>
                  {group.entries.map((entry) =>
                    renderOptionItem(entry.key, entry.option, entry.optionIndex, entry.selectableIndex),
                  )}
                </ComboboxGroup>
              ) : (
                <React.Fragment key={group.key}>
                  {group.entries.map((entry) =>
                    renderOptionItem(entry.key, entry.option, entry.optionIndex, entry.selectableIndex),
                  )}
                </React.Fragment>
              ),
            )}
          </div>
        )}
      </ComboboxList>
      <ComboboxEmpty>{notFoundContent ?? emptyText}</ComboboxEmpty>
    </>
  );

  const showClear = allowClear && selected.length > 0 && !disabled;

  const comboboxBody = (
    <>
      <div
        data-slot="combobox-control"
        className={cn('relative inline-flex w-full min-w-0 items-center', className)}
        style={style}
      >
        <ComboboxTrigger
          ref={triggerRef}
          nativeButton={false}
          render={<div />}
          id={id}
          disabled={disabled}
          aria-label={ariaLabel}
          aria-labelledby={ariaLabelledBy}
          aria-describedby={ariaDescribedBy}
          data-size={size}
          data-variant={variant}
          data-status={status}
          data-testid={testId}
          className={cn(
            'w-full flex-1',
            variant === 'borderless' &&
              'bg-transparent shadow-none hover:not-data-[popup-open]:bg-hover-inset hover:not-data-[popup-open]:shadow-none focus-visible:data-[popup-open]:shadow-field-focus',
            disabled && 'pointer-events-none cursor-not-allowed opacity-50',
            status === 'error' &&
              'shadow-field-invalid focus-visible:shadow-field-invalid-focus data-[popup-open]:shadow-field-invalid-focus',
            status === 'warning' &&
              'shadow-field-warning hover:not-data-[popup-open]:shadow-field-warning focus-visible:shadow-field-warning-focus focus-visible:not-data-[popup-open]:shadow-field-warning-focus data-[popup-open]:shadow-field-warning-focus',
            !isMultiple && size === 'sm' && 'h-7 pl-2.5 pr-2 text-body',
            !isMultiple && size === 'default' && 'h-8 pl-3 pr-2.5 text-body',
            !isMultiple && size === 'lg' && 'h-10 pl-3.5 pr-3 text-body',
            isMultiple && 'min-h-8 py-1 pl-2 pr-2.5',
          )}
        >
        {isMultiple ? (
          <span className="flex min-w-0 flex-1 flex-wrap items-center gap-1">
            {selected.length === 0 ? (
              placeholder ? (
                <span className="truncate pl-1 text-muted-foreground glyph-label is-clipped">{placeholder}</span>
              ) : null
            ) : (
              <>
                {visibleTags.map((val) =>
                  tagRender ? (
                    <React.Fragment key={tagKey(val)}>
                      {tagRender({
                        value: val,
                        label: renderChipLabel(val),
                        closable: !disabled,
                        onClose: () => removeSelectedValue(val),
                      })}
                    </React.Fragment>
                  ) : (
                    <span
                      key={tagKey(val)}
                      className="inline-flex h-5 max-w-[180px] items-center gap-1 rounded-sm bg-selected px-[7px] text-caption font-medium leading-none text-foreground"
                    >
                      <LineSlot className="leading-tight">{renderChipLabel(val)}</LineSlot>
                      {!disabled ? (
                        <span
                          role="button"
                          tabIndex={-1}
                          aria-label={`Remove ${String(val)}`}
                          onPointerDown={(e) => {
                            e.preventDefault();
                            e.stopPropagation();
                          }}
                          onMouseDown={(e) => {
                            e.preventDefault();
                            e.stopPropagation();
                          }}
                          onClick={(e) => {
                            e.preventDefault();
                            e.stopPropagation();
                            removeSelectedValue(val);
                          }}
                          className="relative z-[1] inline-flex size-3.5 shrink-0 items-center justify-center rounded-xs text-muted-foreground hover:text-foreground"
                        >
                          <X trigger="none" className="size-2.5" />
                        </span>
                      ) : null}
                    </span>
                  ),
                )}
                {overflowCount > 0 ? (
                  <span className="inline-flex h-5 items-center rounded-sm bg-selected px-[7px] text-caption leading-none text-muted-foreground tabular-nums">
                    {lineSlotChildren(
                      typeof maxTagPlaceholder === 'function'
                        ? maxTagPlaceholder(omittedTags)
                        : (maxTagPlaceholder ?? `+${overflowCount}`),
                      'glyph-label',
                    )}
                  </span>
                ) : null}
              </>
            )}
          </span>
        ) : (
          <>
            {prefix ? (
              <span className="inline-flex shrink-0 items-center text-muted-foreground" aria-hidden="true">
                {prefix}
              </span>
            ) : null}
            {renderSingleDisplay()}
          </>
        )}
        <span className="inline-flex shrink-0 items-center gap-1">
          {loading ? <LoaderCircle trigger="none" className="size-3.5 animate-spin text-muted-foreground" /> : null}
          {showClear ? <span aria-hidden="true" className="inline-block size-4 shrink-0" /> : null}
          {suffixIcon !== null ? (
            suffixIcon ?? (
              <DropdownCaret className="group-data-[popup-open]/combobox:rotate-180 group-data-[popup-open]/combobox:text-foreground" />
            )
          ) : null}
        </span>
      </ComboboxTrigger>
      {showClear ? (
        <button
          type="button"
          data-slot="combobox-clear"
          aria-label={clearLabel}
          disabled={disabled}
          onPointerDown={(e) => e.stopPropagation()}
          onMouseDown={(e) => e.stopPropagation()}
          onClick={(e) => {
            e.stopPropagation();
            clearAll();
            triggerRef.current?.focus();
          }}
          className={cn(
            'absolute top-1/2 z-[1] inline-flex size-4 -translate-y-1/2 cursor-pointer items-center justify-center rounded-xs border-0 bg-transparent p-0 text-muted-foreground transition-colors hover:bg-hover-inset hover:text-foreground focus-visible:outline-none focus-visible:shadow-focus',
            suffixIcon !== null
              ? !isMultiple && size === 'sm'
                ? 'right-6'
                : !isMultiple && size === 'lg'
                  ? 'right-7'
                  : 'right-[26px]'
              : !isMultiple && size === 'sm'
                ? 'right-2'
                : !isMultiple && size === 'lg'
                  ? 'right-3'
                  : 'right-2.5',
          )}
        >
          <X trigger="none" className="size-3" aria-hidden="true" />
        </button>
      ) : null}
      </div>

      {!isPopupDisabled ? (
        <ComboboxContent
          style={widthStyle}
          className={cn(classNames?.popup?.root, popupClassName)}
        >
          {isSearchable ? (
            <div
              data-slot="combobox"
              className="flex items-center gap-2 border-b-[length:var(--hairline)] border-b-border-soft px-3 py-2"
            >
              <Search trigger="none" className="size-3.5 shrink-0 text-muted-foreground" />
              <ComboboxInput
                ref={searchInputRef}
                placeholder={searchPlaceholder}
                aria-label={ariaLabel ? `${ariaLabel} search` : searchPlaceholder}
                aria-labelledby={undefined}
                onCompositionStart={() => {
                  isComposingRef.current = true;
                }}
                onCompositionEnd={(e) => {
                  isComposingRef.current = false;
                  const committed = e.currentTarget.value;
                  setComposingDraft(null);
                  if (mode === 'tags' && hasTokenSeparator(committed, tokenSeparators)) {
                    commitTagsFromText(committed);
                  } else if (committed !== query) {
                    setQuery(committed);
                  }
                }}
                onKeyDown={handleSearchKeyDown}
              />
              {query ? (
                <button
                  type="button"
                  tabIndex={-1}
                  aria-label="Clear search"
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={() => {
                    setQuery('');
                    searchInputRef.current?.focus();
                  }}
                  className="inline-flex size-4 cursor-pointer items-center justify-center rounded-xs border-0 bg-transparent p-0 text-muted-foreground hover:text-foreground"
                >
                  <X trigger="none" className="size-3" />
                </button>
              ) : null}
            </div>
          ) : (
            <ComboboxInput
              ref={searchInputRef}
              aria-label={ariaLabel ? `${ariaLabel} search` : searchPlaceholder}
              aria-labelledby={undefined}
              onKeyDown={handleSearchKeyDown}
              className="sr-only"
            />
          )}

          {dropdownRender ? dropdownRender(menuBody) : menuBody}
        </ComboboxContent>
      ) : null}
    </>
  );

  if (isMultiple) {
    return (
      <ComboboxRoot<ComboboxSelectableItem, true>
        multiple
        open={isPopupDisabled ? false : isOpen}
        onOpenChange={handleOpenChange}
        disabled={disabled}
        items={selectableItems}
        filter={null}
        {...rootHighlightProps}
        virtualized={useVirtual}
        inputValue={inputDisplayQuery}
        onInputValueChange={handleInputValueChange}
        onItemHighlighted={handleItemHighlighted}
        itemToStringLabel={itemToStringLabel}
        itemToStringValue={itemToStringValue}
        value={selected}
        onValueChange={(next, details) => {
          if (details.reason === 'escape-key') {
            details.cancel();
            return;
          }
          if (next.includes(ADD_TAG_SENTINEL)) {
            details.cancel();
            commitTagsFromText(typed);
            return;
          }
          const nextValues = next.filter((entry): entry is ComboboxValue => !isValuelessItem(entry));
          const added = nextValues.filter((entry) => !selected.includes(entry));
          const removed = selected.filter((entry) => !nextValues.includes(entry));
          if (added.length > 0 && maxCount !== undefined && nextValues.length > maxCount) {
            details.cancel();
            return;
          }
          emitValueChange(
            nextValues as unknown as ValueType,
            nextValues.map((entry) => byValue.get(entry) ?? ({ value: entry, label: String(entry) } as OptionType)),
          );
          if (added.length > 0 && searchCfg.autoClearSearchValue !== false && query !== '') {
            setQuery('');
          }
          for (const val of added) {
            const opt = byValue.get(val) ?? ({ value: val, label: String(val) } as OptionType);
            onSelect?.(val as never, opt);
          }
          for (const val of removed) {
            const opt = byValue.get(val) ?? ({ value: val, label: String(val) } as OptionType);
            onDeselect?.(val as never, opt);
          }
        }}
      >
        {comboboxBody}
      </ComboboxRoot>
    );
  }

  return (
    <ComboboxRoot<ComboboxSelectableItem, false>
      multiple={false}
      open={isPopupDisabled ? false : isOpen}
      onOpenChange={handleOpenChange}
      disabled={disabled}
      items={selectableItems}
      filter={null}
      {...rootHighlightProps}
      virtualized={useVirtual}
      inputValue={inputDisplayQuery}
      onInputValueChange={handleInputValueChange}
      onItemHighlighted={handleItemHighlighted}
      itemToStringLabel={itemToStringLabel}
      itemToStringValue={itemToStringValue}
      value={selected.length > 0 ? selected[0] : null}
      onValueChange={(next, details) => {
        if (details.reason === 'escape-key' || isAddTagSentinel(next) || isValuelessItem(next)) {
          details.cancel();
          return;
        }
        if (next === null) {
          emitValueChange(undefined as unknown as ValueType, undefined);
          return;
        }
        const opt = byValue.get(next);
        if (!opt || opt.disabled) {
          details.cancel();
          return;
        }
        emitValueChange(next as unknown as ValueType, opt);
        onSelect?.(next as never, opt);
      }}
    >
      {comboboxBody}
    </ComboboxRoot>
  );
}

export {
  ComboboxRoot,
  ComboboxTrigger,
  ComboboxInputGroup,
  ComboboxInput,
  ComboboxContent,
  ComboboxList,
  ComboboxItem,
  ComboboxGroup,
  ComboboxLabel,
  ComboboxGroupLabel,
  ComboboxEmpty,
  ComboboxChips,
  ComboboxChip,
  ComboboxChipRemove,
  ComboboxClear,
  ComboboxSeparator,
  ComboboxPrimitive,
};
