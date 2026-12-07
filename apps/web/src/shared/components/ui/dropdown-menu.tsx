import * as React from 'react';
import { Menu as MenuPrimitive } from '@base-ui/react/menu';
import Check from 'kubai-icons-react/line/icons/check';
import { cn } from '@/shared/lib/utils';
import { OVERLAY_Z } from '@/shared/components/ui/overlay-z';
import { resolveFloatingPlacement, type FloatingPlacement } from './popover';

export interface DropdownMenuProps extends Omit<MenuPrimitive.Root.Props, 'onOpenChange'> {
  onOpenChange?: (open: boolean) => void;
}

export function DropdownMenu({ onOpenChange, ...props }: DropdownMenuProps) {
  return (
    <MenuPrimitive.Root
      {...props}
      onOpenChange={(next) => onOpenChange?.(next)}
    />
  );
}

const DropdownMenuTrigger = MenuPrimitive.Trigger;
const DropdownMenuRadioGroup = MenuPrimitive.RadioGroup;

export interface DropdownMenuContentProps extends Omit<MenuPrimitive.Popup.Props, 'className'> {
  side?: MenuPrimitive.Positioner.Props['side'];
  align?: MenuPrimitive.Positioner.Props['align'];
  placement?: FloatingPlacement;
  sideOffset?: number;
  alignOffset?: number;
  className?: string;
}

export function DropdownMenuContent({
  side,
  align,
  placement,
  sideOffset = 6,
  alignOffset = 0,
  className,
  children,
  ...props
}: DropdownMenuContentProps) {
  const resolved = placement ? resolveFloatingPlacement(placement) : undefined;
  return (
    <MenuPrimitive.Portal>
      <MenuPrimitive.Positioner
        side={side ?? resolved?.side ?? 'bottom'}
        align={align ?? resolved?.align ?? 'end'}
        sideOffset={sideOffset}
        alignOffset={alignOffset}
        collisionPadding={12}
        style={{ zIndex: OVERLAY_Z.dropdownMenu }}
        className="outline-none"
      >
        <MenuPrimitive.Popup
          data-slot="dropdown-menu-content"
          className={cn(
            'omc-float-surface min-w-[160px] max-w-[calc(100vw-24px)] max-h-[min(420px,calc(100dvh-24px))] overflow-y-auto rounded-lg bg-popover p-1 text-popover-foreground shadow-float outline-none select-none',
            className,
          )}
          {...props}
        >
          {children}
        </MenuPrimitive.Popup>
      </MenuPrimitive.Positioner>
    </MenuPrimitive.Portal>
  );
}

export type DropdownMenuGroupProps = MenuPrimitive.Group.Props;

export function DropdownMenuGroup(props: DropdownMenuGroupProps) {
  return <MenuPrimitive.Group data-slot="dropdown-menu-group" {...props} />;
}

function dropdownMenuItemClassName(danger: boolean, className?: string) {
  return cn(
    'flex min-h-8 [@media(pointer:coarse)]:min-h-10 w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-body text-foreground no-underline outline-none cursor-pointer',
    'transition-colors',
    'data-highlighted:bg-hover',
    danger && 'text-danger data-highlighted:bg-[color-mix(in_srgb,var(--danger)_12%,transparent)] data-highlighted:text-danger',
    'data-disabled:cursor-not-allowed data-disabled:opacity-50',
    '[&_svg]:size-4 [&_svg]:shrink-0',
    className,
  );
}

export interface DropdownMenuItemProps extends Omit<MenuPrimitive.Item.Props, 'className'> {
  icon?: React.ReactNode;
  danger?: boolean;
  className?: string;
}

export function DropdownMenuItem({
  icon,
  danger = false,
  className,
  children,
  ...props
}: DropdownMenuItemProps) {
  return (
    <MenuPrimitive.Item
      data-slot="dropdown-menu-item"
      data-danger={danger ? '' : undefined}
      className={dropdownMenuItemClassName(danger, className)}
      {...props}
    >
      {icon !== undefined && icon !== null && (
        <span className={cn('inline-flex items-center shrink-0', !danger && 'text-muted-foreground')} aria-hidden="true">
          {icon}
        </span>
      )}
      <span className="flex-1 min-w-0 glyph-label">{children}</span>
    </MenuPrimitive.Item>
  );
}

export interface DropdownMenuLinkItemProps extends Omit<MenuPrimitive.LinkItem.Props, 'className'> {
  icon?: React.ReactNode;
  danger?: boolean;
  className?: string;
}

export function DropdownMenuLinkItem({
  icon,
  danger = false,
  closeOnClick = true,
  className,
  children,
  ...props
}: DropdownMenuLinkItemProps) {
  return (
    <MenuPrimitive.LinkItem
      closeOnClick={closeOnClick}
      data-slot="dropdown-menu-link-item"
      data-danger={danger ? '' : undefined}
      className={dropdownMenuItemClassName(danger, className)}
      {...props}
    >
      {icon !== undefined && icon !== null && (
        <span className={cn('inline-flex items-center shrink-0', !danger && 'text-muted-foreground')} aria-hidden="true">
          {icon}
        </span>
      )}
      <span className="flex-1 min-w-0 glyph-label">{children}</span>
    </MenuPrimitive.LinkItem>
  );
}

export interface DropdownMenuRadioItemProps extends Omit<MenuPrimitive.RadioItem.Props, 'className'> {
  icon?: React.ReactNode;
  className?: string;
}

export function DropdownMenuRadioItem({
  icon,
  closeOnClick = true,
  className,
  children,
  ...props
}: DropdownMenuRadioItemProps) {
  return (
    <MenuPrimitive.RadioItem
      closeOnClick={closeOnClick}
      data-slot="dropdown-menu-radio-item"
      className={cn(
        'flex min-h-8 [@media(pointer:coarse)]:min-h-10 w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-body text-foreground outline-none cursor-pointer',
        'transition-colors',
        'data-highlighted:bg-hover',
        'data-checked:bg-selected data-checked:font-medium',
        'data-disabled:cursor-not-allowed data-disabled:opacity-50',
        className,
      )}
      {...props}
    >
      {icon !== undefined && icon !== null && (
        <span className="inline-flex items-center shrink-0" aria-hidden="true">
          {icon}
        </span>
      )}
      <span className="flex-1 min-w-0 glyph-label">{children}</span>
      <MenuPrimitive.RadioItemIndicator className="inline-flex items-center shrink-0 text-brand">
        <Check trigger="none" className="size-3.5" aria-hidden="true" />
      </MenuPrimitive.RadioItemIndicator>
    </MenuPrimitive.RadioItem>
  );
}

export function DropdownMenuSeparator({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <MenuPrimitive.Separator
      data-slot="dropdown-menu-separator"
      className={cn('my-1 h-[var(--hairline)] bg-border-soft', className)}
      {...props}
    />
  );
}

export interface DropdownMenuLabelProps extends Omit<MenuPrimitive.GroupLabel.Props, 'className'> {
  className?: string;
}

export function DropdownMenuLabel({ className, ...props }: DropdownMenuLabelProps) {
  return (
    <MenuPrimitive.GroupLabel
      data-slot="dropdown-menu-label"
      className={cn('px-2.5 py-1 text-caption font-medium text-muted-foreground', className)}
      {...props}
    />
  );
}

export { DropdownMenuTrigger, DropdownMenuRadioGroup, MenuPrimitive };
