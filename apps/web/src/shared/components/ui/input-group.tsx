import * as React from 'react';
import { cva, type VariantProps } from 'class-variance-authority';
import { cn } from '@/shared/lib/utils';
import { Button, type ButtonProps } from './button';
import type { TextareaProps } from './textarea';

export interface InputGroupProps extends Omit<React.ComponentProps<'div'>, 'title'> {
  'data-tip'?: string;
}

export function InputGroup({ className, ...props }: InputGroupProps) {
  return (
    <div
      data-slot="input-group"
      role="group"
      className={cn(
        'group/input-group relative flex h-8 w-full min-w-0 items-center rounded-md border-0 bg-field text-body text-foreground shadow-well',
        'transition-[background-color,box-shadow] outline-none',
        'has-[>textarea]:h-auto',
        'has-[>[data-align=block-start]]:h-auto has-[>[data-align=block-start]]:flex-col',
        'has-[>[data-align=block-end]]:h-auto has-[>[data-align=block-end]]:flex-col',
        'has-[>[data-align=inline-start]]:[&>[data-slot=input-group-control]]:ps-1.5',
        'has-[>[data-align=inline-end]]:[&>[data-slot=input-group-control]]:pe-1.5',
        'has-[>[data-align=block-start]]:[&>[data-slot=input-group-control]]:pt-1.5',
        'has-[>[data-align=block-end]]:[&>[data-slot=input-group-control]]:pb-1.5',
        'hover:not-focus-within:bg-field-hover hover:not-focus-within:shadow-field-hover',
        'has-[[data-slot=input-group-control]:focus-visible]:bg-field has-[[data-slot=input-group-control]:focus-visible]:shadow-field-focus',
        'has-[[data-slot][data-status=warning]]:shadow-field-warning has-[[data-slot][data-status=warning]]:hover:not-focus-within:shadow-field-warning has-[[data-slot][data-status=warning]:focus-visible]:shadow-field-warning-focus',
        'has-[[data-slot][aria-invalid=true]]:shadow-field-invalid has-[[data-slot][aria-invalid=true]]:hover:not-focus-within:shadow-field-invalid has-[[data-slot][aria-invalid=true]:focus-visible]:shadow-field-invalid-focus',
        'has-[[data-slot=input-group-control]:disabled]:cursor-not-allowed has-[[data-slot=input-group-control]:disabled]:opacity-50 has-[[data-slot=input-group-control]:disabled]:hover:bg-field has-[[data-slot=input-group-control]:disabled]:hover:shadow-well',
        'data-[disabled=true]:cursor-not-allowed data-[disabled=true]:opacity-50 data-[disabled=true]:hover:bg-field data-[disabled=true]:hover:shadow-well',
        className,
      )}
      {...props}
    />
  );
}

const inputGroupAddonVariants = cva(
  [
    'flex h-auto cursor-text items-center justify-center gap-1.5 py-1 text-body font-medium text-muted-foreground select-none',
    'group-has-[[data-slot=input-group-control]:disabled]/input-group:cursor-not-allowed group-has-[[data-slot=input-group-control]:disabled]/input-group:opacity-50',
    'group-data-[disabled=true]/input-group:cursor-not-allowed group-data-[disabled=true]/input-group:opacity-50',
    "[&>kbd]:rounded-xs [&>svg:not([class*='size-'])]:size-3.5",
  ].join(' '),
  {
    variants: {
      align: {
        'inline-start': 'order-first ps-2.5 has-[>button]:ms-[-0.25rem] has-[>kbd]:ms-[-0.15rem]',
        'inline-end': 'order-last pe-2.5 has-[>button]:me-[-0.25rem] has-[>kbd]:me-[-0.15rem]',
        'block-start': 'order-first w-full justify-start px-2.5 pt-2 [.border-b]:pb-2',
        'block-end': 'order-last w-full justify-start px-2.5 pb-2 [.border-t]:pt-2',
      },
    },
    defaultVariants: {
      align: 'inline-start',
    },
  },
);

export type InputGroupAddonAlign = NonNullable<VariantProps<typeof inputGroupAddonVariants>['align']>;

export interface InputGroupAddonProps
  extends Omit<React.ComponentProps<'div'>, 'title'>,
    VariantProps<typeof inputGroupAddonVariants> {}

export function InputGroupAddon({
  className,
  align = 'inline-start',
  onClick,
  ...props
}: InputGroupAddonProps) {
  return (
    <div
      role="group"
      data-slot="input-group-addon"
      data-align={align}
      className={cn(inputGroupAddonVariants({ align }), className)}
      onClick={(event) => {
        onClick?.(event);
        if (event.defaultPrevented) return;
        if (
          event.target instanceof Element &&
          event.target.closest(
            'button, a, input, select, textarea, [role="button"], [role="combobox"], [role="listbox"], [contenteditable="true"]',
          )
        ) {
          return;
        }
        event.currentTarget.parentElement
          ?.querySelector<HTMLElement>('[data-slot="input-group-control"], input, textarea')
          ?.focus();
      }}
      {...props}
    />
  );
}

const inputGroupButtonVariants = cva('inline-flex items-center', {
  variants: {
    size: {
      xs: "h-6 gap-1 rounded-sm px-2 text-caption [&>svg:not([class*='size-'])]:size-3.5",
      sm: "h-7 gap-1.5 rounded-sm px-2.5 text-body [&>svg:not([class*='size-'])]:size-3.5",
      'icon-xs': "size-6 gap-0 rounded-sm p-0 text-body [&>svg:not([class*='size-'])]:size-3.5",
      'icon-sm': "size-7 gap-0 rounded-sm p-0 text-body [&>svg:not([class*='size-'])]:size-4",
    },
  },
  defaultVariants: {
    size: 'xs',
  },
});

export type InputGroupButtonSize = NonNullable<VariantProps<typeof inputGroupButtonVariants>['size']>;

export interface InputGroupButtonProps
  extends Omit<ButtonProps, 'size'>,
    VariantProps<typeof inputGroupButtonVariants> {}

export function InputGroupButton({
  className,
  type = 'button',
  variant = 'ghost',
  size = 'xs',
  ...props
}: InputGroupButtonProps) {
  const buttonSize = size === 'icon-xs' || size === 'icon-sm' ? 'icon-sm' : 'sm';
  return (
    <Button
      type={type}
      variant={variant}
      size={buttonSize}
      data-size={size}
      className={cn(inputGroupButtonVariants({ size }), className)}
      {...props}
    />
  );
}

export interface InputGroupTextProps extends Omit<React.ComponentProps<'span'>, 'title'> {}

export function InputGroupText({ className, ...props }: InputGroupTextProps) {
  return (
    <span
      data-slot="input-group-text"
      className={cn(
        "inline-flex items-center gap-1.5 text-body text-muted-foreground [&_svg]:pointer-events-none [&_svg:not([class*='size-'])]:size-3.5",
        className,
      )}
      {...props}
    />
  );
}

export interface InputGroupInputProps
  extends Omit<React.InputHTMLAttributes<HTMLInputElement>, 'size' | 'prefix' | 'title'> {
  'data-tip'?: string;
  status?: 'error' | 'warning';
  monospace?: boolean;
  onPressEnter?: (event: React.KeyboardEvent<HTMLInputElement>) => void;
  ref?: React.Ref<HTMLInputElement>;
}

export function InputGroupInput({
  className,
  type = 'text',
  status,
  monospace = false,
  onKeyDown,
  onPressEnter,
  'aria-invalid': ariaInvalid,
  ref,
  ...props
}: InputGroupInputProps) {
  const isInvalid = ariaInvalid === true || ariaInvalid === 'true' || status === 'error';
  const dataStatus = isInvalid ? (status === 'error' ? 'error' : undefined) : status;

  const handleKeyDown = (event: React.KeyboardEvent<HTMLInputElement>) => {
    onKeyDown?.(event);
    if (!event.defaultPrevented && event.key === 'Enter' && !event.nativeEvent.isComposing) {
      onPressEnter?.(event);
    }
  };

  return (
    <input
      ref={ref}
      type={type}
      dir={monospace || ['password', 'url', 'email'].includes(type) ? 'ltr' : undefined}
      data-slot="input-group-control"
      data-status={dataStatus}
      aria-invalid={isInvalid || ariaInvalid}
      onKeyDown={handleKeyDown}
      className={cn(
        'flex-1 min-w-0 h-full w-full rounded-none border-0 bg-transparent px-2.5 py-0 text-body text-foreground shadow-none outline-none',
        'placeholder:text-muted-foreground',
        'focus-visible:outline-none focus-visible:shadow-none',
        'disabled:cursor-not-allowed disabled:bg-transparent',
        monospace && 'font-mono',
        className,
      )}
      {...props}
    />
  );
}

export interface InputGroupTextareaProps extends Omit<TextareaProps, 'showCount'> {}

export function InputGroupTextarea({
  className,
  style,
  status,
  autoSize,
  monospace = false,
  rows,
  'aria-invalid': ariaInvalid,
  ref,
  ...props
}: InputGroupTextareaProps) {
  const isInvalid = ariaInvalid === true || ariaInvalid === 'true' || status === 'error';
  const dataStatus = isInvalid ? (status === 'error' ? 'error' : undefined) : status;

  const minRows = typeof autoSize === 'object' ? autoSize.minRows : (rows ?? 2);
  const maxRows = typeof autoSize === 'object' ? autoSize.maxRows : undefined;
  const autoSizeStyle: React.CSSProperties | undefined = autoSize
    ? {
        fieldSizing: 'content' as React.CSSProperties['fieldSizing'],
        minHeight: minRows ? `calc(${minRows} * 1.5em + 12px)` : undefined,
        maxHeight: maxRows ? `calc(${maxRows} * 1.5em + 12px)` : undefined,
      }
    : undefined;

  return (
    <textarea
      ref={ref}
      dir={monospace ? 'ltr' : undefined}
      data-slot="input-group-control"
      data-status={dataStatus}
      rows={autoSize ? minRows : rows}
      aria-invalid={isInvalid || ariaInvalid}
      style={autoSizeStyle ? { ...autoSizeStyle, ...style } : style}
      className={cn(
        'flex-1 min-w-0 w-full resize-none rounded-none border-0 bg-transparent px-2.5 py-1.5 text-body leading-normal text-foreground shadow-none outline-none',
        'placeholder:text-muted-foreground',
        'focus-visible:outline-none focus-visible:shadow-none',
        'disabled:cursor-not-allowed disabled:bg-transparent',
        monospace && 'font-mono',
        className,
      )}
      {...props}
    />
  );
}
