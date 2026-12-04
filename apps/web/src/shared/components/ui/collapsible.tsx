import * as React from 'react';
import { Collapsible as CollapsiblePrimitive } from '@base-ui/react/collapsible';
import { cn } from '@/shared/lib/utils';

/**
 * One disclosure: a trigger and the panel it folds. The panel takes the console's fold motion
 * (`omc-fold-panel`), so every disclosure opens and closes alike.
 */
export const Collapsible = CollapsiblePrimitive.Root;
export const CollapsibleTrigger = CollapsiblePrimitive.Trigger;

export function CollapsiblePanel({ className, ...props }: React.ComponentProps<typeof CollapsiblePrimitive.Panel>) {
  return <CollapsiblePrimitive.Panel className={cn('omc-fold-panel', className)} {...props} />;
}
