import * as React from 'react';
import { Accordion as AccordionPrimitive } from '@base-ui/react/accordion';
import { cn } from '@/lib/utils';
import { DropdownCaret } from '@/components/ui/dropdown-caret';

export interface AccordionProps extends Omit<AccordionPrimitive.Root.Props, 'className'> {
  className?: string;
}

function Accordion({ className, ...props }: AccordionProps) {
  return (
    <AccordionPrimitive.Root
      data-slot="accordion"
      className={cn('flex w-full flex-col', className)}
      {...props}
    />
  );
}

export interface AccordionItemProps extends Omit<AccordionPrimitive.Item.Props, 'className'> {
  className?: string;
}

function AccordionItem({ className, ...props }: AccordionItemProps) {
  return (
    <AccordionPrimitive.Item
      data-slot="accordion-item"
      className={cn('group/acc flex flex-col', className)}
      {...props}
    />
  );
}

export interface AccordionTriggerProps extends Omit<AccordionPrimitive.Trigger.Props, 'className'> {
  className?: string;
  extra?: React.ReactNode;
}

function AccordionTrigger({ className, extra, children, ...props }: AccordionTriggerProps) {
  return (
    <AccordionPrimitive.Header className="m-0 flex items-center justify-between gap-2">
      <AccordionPrimitive.Trigger
        data-slot="accordion-trigger"
        className={cn(
          'group/trigger flex min-w-0 flex-1 cursor-pointer items-center justify-between gap-2 border-0 bg-transparent px-4 py-3 text-left text-body font-medium text-foreground outline-none transition-colors select-none hover:text-foreground focus-visible:shadow-focus disabled:pointer-events-none disabled:opacity-50 [@media(pointer:coarse)]:min-h-10',
          className,
        )}
        {...props}
      >
        <span className="flex min-w-0 flex-1 items-center gap-2">
          <DropdownCaret
            rotateOnOpen={false}
            className="-rotate-90 transition-transform duration-150 group-data-[panel-open]/trigger:rotate-0"
          />
          <span className="min-w-0 flex-1 truncate">{children}</span>
        </span>
      </AccordionPrimitive.Trigger>
      {extra ? <div className="shrink-0 pr-3">{extra}</div> : null}
    </AccordionPrimitive.Header>
  );
}

export interface AccordionContentProps extends Omit<AccordionPrimitive.Panel.Props, 'className'> {
  className?: string;
  panelClassName?: string;
}

function AccordionContent({ className, panelClassName, children, ...props }: AccordionContentProps) {
  return (
    /* The panel folds by its height, so its padding lives on the box inside it: padding on the
       panel itself would survive the fold and stall the last frames at the padding's height. */
    <AccordionPrimitive.Panel
      data-slot="accordion-panel"
      className={cn('omc-fold-panel text-body text-foreground', panelClassName)}
      {...props}
    >
      <div className={cn('px-4 pt-1 pb-4', className)}>{children}</div>
    </AccordionPrimitive.Panel>
  );
}

export { Accordion, AccordionItem, AccordionTrigger, AccordionContent };
