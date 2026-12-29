import * as React from 'react';
import {
  Accordion,
  AccordionContent,
  AccordionItem,
  AccordionTrigger,
} from '@/shared/components/ui/accordion';
import { cn } from '@/shared/lib/utils';

export interface CollapseItem {
  key: string;
  label: React.ReactNode;
  children: React.ReactNode;
  extra?: React.ReactNode;
  disabled?: boolean;
}

export type CollapseVariant = 'grouped' | 'ghost';

export interface CollapseProps {
  items: CollapseItem[];
  activeKey?: string | string[];
  defaultActiveKey?: string | string[];
  onChange?: (keys: string[]) => void;
  ghost?: boolean;
  variant?: CollapseVariant;
  size?: 'sm' | 'default' | 'lg';
  className?: string;
}

function toKeyArray(keys?: string | string[]): string[] | undefined {
  if (keys === undefined) return undefined;
  return Array.isArray(keys) ? keys : [keys];
}

export function Collapse({
  items,
  activeKey,
  defaultActiveKey,
  onChange,
  ghost = false,
  variant,
  size = 'default',
  className,
}: CollapseProps) {
  const resolvedVariant: CollapseVariant = variant ?? (ghost ? 'ghost' : 'grouped');
  const isGhost = resolvedVariant === 'ghost';

  return (
    <Accordion
      multiple
      value={toKeyArray(activeKey)}
      defaultValue={toKeyArray(defaultActiveKey)}
      onValueChange={(next) => onChange?.(next.map(String))}
      data-variant={resolvedVariant}
      className={cn(
        isGhost
          ? 'gap-1'
          : 'divide-y divide-border-soft rounded-lg bg-surface shadow-edge',
        className,
      )}
    >
      {items.map((item) => (
        <AccordionItem
          key={item.key}
          value={item.key}
          disabled={item.disabled}
        >
          <AccordionTrigger
            extra={item.extra}
            className={cn(
              isGhost
                ? 'rounded-md px-1 py-2 hover:bg-hover-inset'
                : cn(
                    'group-first/acc:rounded-t-lg group-last/acc:rounded-b-lg group-last/acc:data-[panel-open]:rounded-b-none',
                    size === 'sm' ? 'px-3 py-2.5 text-caption' : 'px-4 py-3',
                  ),
            )}
          >
            {item.label}
          </AccordionTrigger>
          <AccordionContent
            panelClassName={cn(!isGhost && 'group-last/acc:rounded-b-lg')}
            className={
              isGhost
                ? 'px-1 pt-1 pb-2'
                : size === 'sm'
                  ? 'px-3 pt-1 pb-3'
                  : 'px-4 pt-1 pb-4'
            }
          >
            {item.children}
          </AccordionContent>
        </AccordionItem>
      ))}
    </Accordion>
  );
}
