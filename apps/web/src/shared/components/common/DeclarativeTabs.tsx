import * as React from 'react';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/shared/components/ui/tabs';
import { cn } from '@/shared/lib/utils';

export interface TabItem {
  key: string;
  label: React.ReactNode;
  children?: React.ReactNode;
  disabled?: boolean;
  forceRender?: boolean;
}

export interface DeclarativeTabsProps {
  activeKey?: string;
  defaultActiveKey?: string;
  onChange?: (activeKey: string) => void;
  items: TabItem[];
  size?: 'sm' | 'default' | 'lg';
  tabBarExtraContent?: React.ReactNode;
  destroyOnHidden?: boolean;
  className?: string;
  listClassName?: string;
}

export function DeclarativeTabs({
  activeKey,
  defaultActiveKey,
  onChange,
  items,
  size = 'default',
  tabBarExtraContent,
  destroyOnHidden = false,
  className,
  listClassName,
}: DeclarativeTabsProps) {
  const hasPanels = items.some((item) => item.children !== undefined);
  const initialKey = defaultActiveKey ?? items[0]?.key;
  const [uncontrolledKey, setUncontrolledKey] = React.useState<string | undefined>(initialKey);
  const currentKey = activeKey !== undefined ? activeKey : uncontrolledKey;
  const visitedKeysRef = React.useRef<Set<string>>(new Set());
  if (destroyOnHidden) {
    visitedKeysRef.current.clear();
  } else if (currentKey !== undefined) {
    visitedKeysRef.current.add(currentKey);
  }

  return (
    <Tabs
      value={activeKey}
      defaultValue={initialKey}
      onValueChange={(val) => {
        const next = String(val);
        if (activeKey === undefined) setUncontrolledKey(next);
        onChange?.(next);
      }}
      className={cn('flex flex-col', className)}
    >
      <div className="flex items-center justify-between gap-2 border-b-[length:var(--hairline)] border-b-border">
        <TabsList className={cn('flex-1 border-b-0', listClassName)}>
          {items.map((item) => (
            <TabsTrigger
              key={item.key}
              value={item.key}
              disabled={item.disabled}
              className={cn(size === 'sm' && 'min-h-8 px-3 py-1.5 text-body')}
            >
              {item.label}
            </TabsTrigger>
          ))}
        </TabsList>
        {tabBarExtraContent ? <div className="shrink-0">{tabBarExtraContent}</div> : null}
      </div>
      {hasPanels
        ? items.map((item) => (
            <TabsContent
              key={item.key}
              value={item.key}
              keepMounted={!destroyOnHidden && (Boolean(item.forceRender) || visitedKeysRef.current.has(item.key))}
              className="pt-3"
            >
              {item.children}
            </TabsContent>
          ))
        : null}
    </Tabs>
  );
}
