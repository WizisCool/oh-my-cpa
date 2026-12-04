import React from 'react';
import {
  Segmented,
  type SegmentedOption,
  type SegmentedOptionObject,
  type SegmentedProps,
} from '@/shared/components/ui/segmented';
import { Select, type SelectOptionItem } from '@/shared/components/ui/select';
import { cn } from '@/shared/lib/utils';
import { useIsPhoneViewport } from '../../hooks/useIsPhoneViewport';

export interface ResponsiveSegmentedOption<T extends string | number = string>
  extends SegmentedOptionObject<T> {
  /** Single-line label used when the control collapses to `Select`. */
  selectLabel?: React.ReactNode;
}

export type ResponsiveSegmentedItem<T extends string | number = string> =
  | T
  | ResponsiveSegmentedOption<T>;

export interface ResponsiveSegmentedProps<T extends string | number = string>
  extends Omit<SegmentedProps<T>, 'options'> {
  options: readonly ResponsiveSegmentedItem<T>[];
  /** Maximum inline segments on desktop/tablet before collapsing to `Select`. Defaults to 4. */
  maxInline?: number;
  /** Maximum inline segments on phone viewports (`<= 640px`) before collapsing to `Select`. Defaults to 2. */
  phoneMaxInline?: number;
  /** Extra class applied only when collapsed to `Select`. */
  selectClassName?: string;
  /** Popup width matching when collapsed to `Select`; defaults to `block`. */
  popupMatchSelectWidth?: boolean | number;
}

function normalizeOption<T extends string | number>(
  item: ResponsiveSegmentedItem<T>,
): ResponsiveSegmentedOption<T> {
  return typeof item === 'object' && item !== null && 'value' in item
    ? item
    : { value: item, label: String(item) };
}

function selectOptionLabel<T extends string | number>(
  option: ResponsiveSegmentedOption<T>,
): React.ReactNode {
  if (option.selectLabel !== undefined) return option.selectLabel;
  const text = option.label ?? String(option.value);
  if (option.icon !== undefined && option.icon !== null) {
    return (
      <span className="inline-flex min-w-0 items-center gap-1.5">
        <span className="inline-flex shrink-0 items-center [&_svg]:size-3.5" aria-hidden="true">
          {option.icon}
        </span>
        <span className="truncate">{text}</span>
      </span>
    );
  }
  return text;
}

/**
 * Single-choice selector that renders inline `Segmented` when options fit comfortably, and
 * collapses automatically to `Select` once the option count outgrows its inline budget.
 *
 * Use for dynamic or growing option sets (backup destinations, service-tier lanes, quota windows,
 * multi-state filters) so adding items never overflows its card, toolbar, or drawer.
 */
export function ResponsiveSegmented<T extends string | number = string>({
  options,
  value,
  defaultValue,
  onChange,
  size = 'default',
  block = false,
  vertical = false,
  disabled = false,
  id,
  className,
  classNames,
  selectClassName,
  popupMatchSelectWidth,
  style,
  maxInline = 4,
  phoneMaxInline = 2,
  ...ariaProps
}: ResponsiveSegmentedProps<T>) {
  const isPhone = useIsPhoneViewport();
  const limit = isPhone ? phoneMaxInline : maxInline;
  const isCollapsed = options.length > limit;

  const normalized = React.useMemo(
    () => options.map(normalizeOption),
    [options],
  );

  // Own uncontrolled selection state in the wrapper so `Select` never receives a controlled
  // `value={undefined}` prop, and so a selection survives switching between `Segmented` and `Select`.
  const isControlled = value !== undefined;
  const [uncontrolledValue, setUncontrolledValue] = React.useState<T | undefined>(defaultValue);
  const effectiveValue = isControlled ? value : (uncontrolledValue ?? normalized[0]?.value);
  const handleChange = React.useCallback(
    (next: T) => {
      if (!isControlled) setUncontrolledValue(next);
      onChange?.(next);
    },
    [isControlled, onChange],
  );

  if (isCollapsed) {
    const selectOptions: SelectOptionItem<T>[] = normalized.map((option) => ({
      value: option.value,
      label: selectOptionLabel(option),
      disabled: option.disabled,
      title: option.title,
    }));
    return (
      <Select<T>
        id={id}
        size={size}
        value={effectiveValue}
        disabled={disabled}
        options={selectOptions}
        onChange={handleChange}
        popupMatchSelectWidth={popupMatchSelectWidth ?? block}
        className={cn(block && 'w-full', className, selectClassName)}
        style={style}
        {...ariaProps}
      />
    );
  }

  return (
    <Segmented<T>
      id={id}
      size={size}
      value={effectiveValue}
      onChange={handleChange}
      block={block}
      vertical={vertical}
      disabled={disabled}
      options={normalized as readonly SegmentedOption<T>[]}
      className={className}
      classNames={classNames}
      style={style}
      {...ariaProps}
    />
  );
}
