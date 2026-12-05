import * as React from 'react';
import { Button as ButtonPrimitive } from '@base-ui/react/button';
import { cva, type VariantProps } from 'class-variance-authority';
import { LoaderCircle } from 'lucide-react';
import { cn } from '@/shared/lib/utils';

const buttonVariants = cva(
  [
    'group/button inline-flex items-center justify-center whitespace-nowrap border-0 font-medium select-none',
    // A press answers in colour alone: a button that shrinks under the pointer shifts its label and
    // neighbours for a frame, and the console's controls do not give way under a hand.
    'rounded-md transition-[background-color,color,box-shadow,opacity] cursor-pointer',
    'focus-visible:outline-none focus-visible:shadow-focus',
    // A refused button fades; a working one (`loading`, which also refuses clicks) keeps its weight
    // and colour and shows its spinner, so work in progress never reads as a dead control.
    'disabled:not-aria-busy:not-focus-visible:shadow-none disabled:not-aria-busy:cursor-not-allowed disabled:not-aria-busy:opacity-50',
    'aria-disabled:not-aria-busy:not-focus-visible:shadow-none aria-disabled:not-aria-busy:cursor-not-allowed aria-disabled:not-aria-busy:opacity-50 aria-busy:cursor-progress',
    "[&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg[data-icon]:not([class*='size-'])]:size-3.5 [&_[data-slot=button-icon]_svg:not([class*='size-'])]:size-3.5",
  ].join(' '),
  {
    variants: {
      variant: {
        // Ink, not accent: the palette's foreground as a solid key.
        primary: 'bg-primary bg-(image:--primary-sheen) text-primary-foreground hover:enabled:bg-primary-hover active:enabled:bg-primary-active shadow-primary',
        // Switched on: the same control material as `secondary`, the state carried by the wash and ink
        // alone, so a toggled tool never gains an outline its neighbours do not have.
        active: 'bg-[color-mix(in_srgb,var(--accent)_14%,transparent)] text-brand hover:enabled:bg-[color-mix(in_srgb,var(--accent)_20%,transparent)] shadow-control',
        secondary: 'bg-secondary text-secondary-foreground hover:enabled:bg-secondary-hover active:enabled:bg-secondary-active shadow-control',
        // A field holding a value, drawn like the selects beside it.
        filled: 'bg-field text-foreground hover:enabled:bg-field-hover shadow-well',
        ghost: 'bg-transparent text-foreground hover:enabled:bg-secondary active:enabled:bg-secondary-hover shadow-none',
        dashed: 'border border-dashed border-border bg-transparent text-foreground hover:enabled:border-muted-foreground hover:enabled:bg-[color-mix(in_srgb,var(--fg)_4%,transparent)] shadow-none',
        destructive: 'bg-destructive text-destructive-foreground hover:enabled:opacity-90 shadow-none',
        // Quiet on the page like `secondary`, carrying the same `--shadow-control` material; reveals
        // its danger wash and WCAG-AA danger ink when approached or open for confirmation, so a
        // resting destructive trigger never draws an outline or outshouts the primary action beside it.
        'destructive-secondary':
          'bg-secondary text-secondary-foreground shadow-control hover:enabled:bg-danger-wash hover:enabled:text-danger-ink active:enabled:bg-danger-wash-active active:enabled:text-danger-ink focus-visible:text-danger-ink data-[popup-open]:bg-danger-wash data-[popup-open]:text-danger-ink',
        'destructive-ghost': 'bg-transparent text-danger hover:enabled:bg-[color-mix(in_srgb,var(--danger)_10%,transparent)] shadow-none',
        link: 'h-auto px-0 py-0 bg-transparent text-brand hover:enabled:underline shadow-none',
      },
      size: {
        default: 'h-8 px-3 text-body gap-1.5 has-data-[icon=inline-end]:pr-2.5 has-data-[icon=inline-start]:pl-2.5',
        sm: 'h-7 px-2.5 text-body gap-1.5 has-data-[icon=inline-end]:pr-2 has-data-[icon=inline-start]:pl-2',
        lg: 'h-9 px-4 text-body gap-2 has-data-[icon=inline-end]:pr-3 has-data-[icon=inline-start]:pl-3',
        // A glyph standing alone is drawn a step above the label size it would sit beside.
        icon: "size-8 p-0 gap-0 text-title [&_[data-slot=button-icon]_svg:not([class*='size-'])]:size-4",
        'icon-sm': "size-7 p-0 gap-0 text-title [&_[data-slot=button-icon]_svg:not([class*='size-'])]:size-4",
      },
    },
    compoundVariants: [
      {
        variant: 'link',
        className: 'has-data-[icon=inline-start]:pl-0 has-data-[icon=inline-end]:pr-0',
      },
    ],
    defaultVariants: {
      variant: 'secondary',
      size: 'default',
    },
  },
);

export type ButtonVariant = NonNullable<VariantProps<typeof buttonVariants>['variant']>;
export type ButtonSize = NonNullable<VariantProps<typeof buttonVariants>['size']>;

export interface ButtonProps
  extends Omit<React.ButtonHTMLAttributes<HTMLButtonElement>, 'type' | 'title'>,
    VariantProps<typeof buttonVariants> {
  'data-tip'?: string;
  'data-tip-side'?: 'top' | 'bottom' | 'left' | 'right';
  'data-tip-overflow'?: string;
  type?: 'button' | 'submit' | 'reset';
  href?: string;
  target?: string;
  rel?: string;
  download?: string | boolean;
  icon?: React.ReactNode;
  iconPlacement?: 'start' | 'end';
  loading?: boolean;
  block?: boolean;
  danger?: boolean;
  nativeButton?: boolean;
  focusableWhenDisabled?: boolean;
  render?: ButtonPrimitive.Props['render'];
  ref?: React.Ref<HTMLButtonElement | HTMLAnchorElement>;
}

function resolveDangerVariant(variant: ButtonVariant, danger: boolean | undefined): ButtonVariant {
  if (!danger) return variant;
  if (variant === 'primary' || variant === 'destructive') return 'destructive';
  if (variant === 'ghost' || variant === 'link') return 'destructive-ghost';
  return 'destructive-secondary';
}

function mergeButtonRefs<T>(...refs: Array<React.Ref<T> | undefined>): React.Ref<T> | undefined {
  const activeRefs = refs.filter((item): item is React.Ref<T> => Boolean(item));
  if (activeRefs.length === 0) return undefined;
  if (activeRefs.length === 1) return activeRefs[0];
  return (node: T | null) => {
    for (const r of activeRefs) {
      if (typeof r === 'function') r(node);
      else (r as React.MutableRefObject<T | null>).current = node;
    }
  };
}

export function Button({
  className,
  variant = 'secondary',
  size = 'default',
  type = 'button',
  href,
  target,
  rel,
  download,
  icon,
  iconPlacement = 'start',
  loading = false,
  block = false,
  danger = false,
  disabled = false,
  nativeButton,
  focusableWhenDisabled,
  render,
  children,
  ref,
  ...props
}: ButtonProps) {
  const effectiveVariant = resolveDangerVariant(variant ?? 'secondary', danger);
  const anchorRenderElement =
    React.isValidElement<React.AnchorHTMLAttributes<HTMLAnchorElement> & { ref?: React.Ref<HTMLAnchorElement> }>(render) &&
    render.type === 'a' &&
    typeof render.props.href === 'string'
      ? render
      : null;
  const effectiveChildren = children ?? anchorRenderElement?.props.children;
  const hasChildren =
    effectiveChildren !== undefined &&
    effectiveChildren !== null &&
    effectiveChildren !== false &&
    effectiveChildren !== '';
  const isIconOnly = !hasChildren && (Boolean(icon) || loading) && size !== 'icon' && size !== 'icon-sm';
  const effectiveSize: ButtonSize = isIconOnly
    ? (size === 'sm' ? 'icon-sm' : 'icon')
    : (size ?? 'default');
  const isDisabled = disabled || loading;
  const isAnchor = (Boolean(href) && !render) || anchorRenderElement !== null;
  const hasTextChildren = hasChildren && effectiveSize !== 'icon' && effectiveSize !== 'icon-sm';

  const leadingGlyph = loading ? (
    <LoaderCircle className="size-3.5 animate-spin" aria-hidden="true" />
  ) : (
    icon ?? null
  );

  const glyphNode =
    leadingGlyph !== null && leadingGlyph !== undefined ? (
      <span
        data-slot="button-icon"
        data-icon={hasTextChildren ? (iconPlacement === 'end' ? 'inline-end' : 'inline-start') : undefined}
        className="inline-flex items-center justify-center shrink-0"
      >
        {leadingGlyph}
      </span>
    ) : null;

  // A plain label is a word beside the button's glyph, so it centres by its cap band; a node the
  // caller laid out itself keeps its own box and its own centring.
  const labelNode =
    hasTextChildren && (typeof effectiveChildren === 'string' || typeof effectiveChildren === 'number') ? (
      <span className="glyph-label">{effectiveChildren}</span>
    ) : (
      effectiveChildren
    );

  const content = (
    <>
      {iconPlacement === 'start' && glyphNode}
      {labelNode}
      {iconPlacement === 'end' && glyphNode}
    </>
  );

  const { 'aria-busy': ariaBusyProp, ...restProps } = props;

  const sharedProps = {
    'data-slot': 'button',
    'data-variant': effectiveVariant,
    'data-size': effectiveSize,
    'data-icon-only': effectiveSize === 'icon' || effectiveSize === 'icon-sm' ? '' : undefined,
    'data-danger': danger || effectiveVariant.startsWith('destructive') ? '' : undefined,
    'aria-busy': loading ? true : ariaBusyProp,
    className: cn(
      buttonVariants({ variant: effectiveVariant, size: effectiveSize }),
      block && 'w-full',
      isAnchor && 'no-underline',
      className,
    ),
  };

  if (isAnchor) {
    const { onClick, tabIndex, role, ...anchorProps } = restProps;
    const renderedProps = anchorRenderElement?.props;
    const resolvedRole = role ?? renderedProps?.role ?? (isDisabled ? 'link' : undefined);
    const resolvedTabIndex = isDisabled
      ? focusableWhenDisabled
        ? (tabIndex ?? renderedProps?.tabIndex ?? 0)
        : -1
      : (tabIndex ?? renderedProps?.tabIndex);
    const mergedOnClick: React.MouseEventHandler<HTMLAnchorElement> = (event) => {
      if (isDisabled) {
        event.preventDefault();
        return;
      }
      onClick?.(event as unknown as React.MouseEvent<HTMLButtonElement>);
      renderedProps?.onClick?.(event);
    };

    if (anchorRenderElement) {
      return React.cloneElement(
        anchorRenderElement,
        {
          ...(anchorProps as React.AnchorHTMLAttributes<HTMLAnchorElement>),
          ...sharedProps,
          ref: mergeButtonRefs(ref as React.Ref<HTMLAnchorElement>, renderedProps?.ref),
          className: cn(sharedProps.className, renderedProps?.className),
          href: isDisabled ? undefined : renderedProps?.href,
          target: target ?? renderedProps?.target,
          rel: rel ?? renderedProps?.rel,
          download: download ?? renderedProps?.download,
          role: resolvedRole,
          'aria-disabled': isDisabled || undefined,
          tabIndex: resolvedTabIndex,
          onClick: mergedOnClick,
        },
        content,
      );
    }

    return (
      <a
        ref={ref as React.Ref<HTMLAnchorElement>}
        {...(anchorProps as React.AnchorHTMLAttributes<HTMLAnchorElement>)}
        {...sharedProps}
        href={isDisabled ? undefined : href}
        target={target}
        rel={rel}
        download={download}
        role={resolvedRole}
        aria-disabled={isDisabled || undefined}
        tabIndex={resolvedTabIndex}
        onClick={mergedOnClick}
      >
        {content}
      </a>
    );
  }

  const resolvedNativeButton =
    nativeButton ??
    (React.isValidElement(render) && typeof render.type === 'string'
      ? render.type === 'button'
      : true);

  return (
    <ButtonPrimitive
      {...(restProps as Omit<
        ButtonPrimitive.Props,
        'className' | 'render' | 'nativeButton' | 'focusableWhenDisabled' | 'type' | 'disabled' | 'children' | 'ref'
      >)}
      {...sharedProps}
      ref={ref as React.Ref<HTMLElement>}
      render={render}
      nativeButton={resolvedNativeButton}
      focusableWhenDisabled={focusableWhenDisabled}
      type={resolvedNativeButton ? type : undefined}
      disabled={isDisabled}
    >
      {content}
    </ButtonPrimitive>
  );
}

export { buttonVariants };
