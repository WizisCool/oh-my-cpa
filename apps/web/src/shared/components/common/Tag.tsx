import React from 'react';
import { cn } from '@/shared/lib/utils';
import { lineSlotChildren } from '@/shared/components/ui/line-slot';
import { effortBadgeName, effortColor, effortStep } from '../../theme/effortScale';

/** `neutral` labels a kind; the others pass a verdict and take that verdict's ink. */
export type TagTone = 'neutral' | 'success' | 'warn' | 'danger' | 'accent';

export interface TagProps extends React.HTMLAttributes<HTMLSpanElement> {
  tone?: TagTone;
  /** A glyph ahead of the text; it takes the tag's own ink. */
  icon?: React.ReactNode;
  /** `small` is for a tag that annotates a name inside a dense row. */
  size?: 'default' | 'small';
}

/**
 * A short label on a tinted chip: a kind ("OAuth", "Plugin"), a count, or a capability attribute.
 * Statuses and outcomes belong to `StatusLabel`, a leading pip and a word on the same line height.
 *
 * It carries no outer margin; spacing between a tag and its neighbour belongs to their container.
 */
// Tooltip's trigger owns the DOM ref and pointer handlers; forwarding both keeps it on the tag.
export const Tag = React.memo(React.forwardRef<HTMLSpanElement, TagProps>(function Tag(
  { tone = 'neutral', icon, size = 'default', className, children, ...attributes }, ref,
) {
  const hasIcon = icon !== undefined && icon !== null;
  const hasLabel = children !== undefined && children !== null && children !== false && children !== '';
  // Every chip wraps bare text/numbers into a trimmed `.glyph-label` so text-only chips, icon-prop
  // chips and inline-icon chips (`<Tag><LobeIcon /><span>…</span></Tag>`) all centre on their cap
  // band regardless of platform font metrics.
  const label = hasLabel ? lineSlotChildren(children, 'glyph-label') : children;
  return (
    <span
      {...attributes}
      ref={ref}
      className={cn(
        'tag',
        `is-${tone}`,
        size === 'small' && 'is-small',
        hasIcon && !hasLabel && 'is-icon-only',
        className,
      )}
    >
      {hasIcon && <span className="tag-icon" aria-hidden="true">{icon}</span>}
      {label}
    </span>
  );
}));

export interface EffortTagProps extends Omit<TagProps, 'tone' | 'children'> {
  /** A recorded or catalogued effort level, in any case. */
  effort: string | null | undefined;
}

/**
 * A reasoning effort as its parameter spelling (`xHigh`, `Max`), coloured by its step on the effort
 * scale. `none` and a level the scale does not rank keep the neutral ink; an empty effort draws nothing.
 */
export const EffortTag = React.memo(function EffortTag({ effort, size = 'small', className, style, ...attributes }: EffortTagProps) {
  const label = effortBadgeName(effort);
  if (!label) return null;
  const hue = effortColor(effortStep(effort));
  return (
    <Tag {...attributes} size={size} className={cn('effort-tag', className)} style={hue ? ({ ...style, '--effort-hue': hue } as React.CSSProperties) : style}>
      {label}
    </Tag>
  );
});

export interface ToggleTagProps extends Omit<React.ButtonHTMLAttributes<HTMLButtonElement>, 'onChange'> {
  checked: boolean;
  onChange: (checked: boolean) => void;
}

/** A tag that is pressed to narrow a list: a facet such as "Providers (12)". */
export function ToggleTag({ checked, onChange, className, children, ...attributes }: ToggleTagProps) {
  return (
    <button
      {...attributes}
      type="button"
      aria-pressed={checked}
      className={cn('tag is-toggle', className)}
      onClick={() => onChange(!checked)}
    >
      {lineSlotChildren(children, 'glyph-label')}
    </button>
  );
}
