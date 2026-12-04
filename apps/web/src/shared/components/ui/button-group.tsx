import * as React from 'react';
import { cn } from '@/shared/lib/utils';

export function ButtonGroup({ className, ...props }: React.HTMLAttributes<HTMLDivElement>) {
  return (
    <div
      role="group"
      data-slot="button-group"
      className={cn(
        'inline-flex items-center',
        // Base UI triggers (DropdownMenu, Popover, Select) inject visually hidden focus-guard and
        // aria-owns <span> siblings inside the group while open, so :first-child / :last-child / +
        // would otherwise strip the trailing button's right radius and drop the divider line.
        '[&>[data-slot=button]~[data-slot=button]]:rounded-l-none',
        '[&>[data-slot=button]:has(~[data-slot=button])]:rounded-r-none',
        '[&>[data-slot=button]~[data-slot=button]]:border-l-[length:var(--hairline)] [&>[data-slot=button]~[data-slot=button]]:border-l-border',
        '[&>[data-slot=button][data-variant=primary]~[data-slot=button][data-variant=primary]]:border-l-[color-mix(in_srgb,var(--primary-on)_22%,transparent)]',
        '[&>[data-slot=button][data-split-caret]]:w-[26px] [&>[data-slot=button][data-split-caret]]:min-w-[26px] [&>[data-slot=button][data-split-caret]]:px-0',
        '[&>[data-slot=button][data-variant=primary][data-split-caret]_[data-slot=dropdown-caret]]:text-primary-foreground [&>[data-slot=button][data-variant=primary][data-split-caret]_[data-slot=dropdown-caret]]:opacity-85',
        className,
      )}
      {...props}
    />
  );
}
