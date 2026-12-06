import { Tabs as TabsPrimitive } from '@base-ui/react/tabs';
import { cn } from '@/shared/lib/utils';
import { lineSlotChildren } from '@/shared/components/ui/line-slot';
import { useSelectionThumb } from './selection-thumb';

function Tabs(props: TabsPrimitive.Root.Props) {
  return <TabsPrimitive.Root data-slot="tabs" {...props} />;
}

function TabsList({ className, ...props }: TabsPrimitive.List.Props) {
  const thumbRef = useSelectionThumb<HTMLDivElement>('[data-slot="tabs-trigger"][data-active]', 'data-active');
  return (
    <TabsPrimitive.List
      ref={thumbRef}
      data-slot="tabs-list"
      className={cn(
        'omc-thumb-host omc-thumb-underline relative flex w-full items-center gap-1 overflow-x-auto border-b-[length:var(--hairline)] border-b-border [scrollbar-width:none] [&::-webkit-scrollbar]:hidden',
        className,
      )}
      {...props}
    />
  );
}

function TabsTrigger({ className, children, ...props }: TabsPrimitive.Tab.Props) {
  return (
    <TabsPrimitive.Tab
      data-slot="tabs-trigger"
      className={cn(
        'relative inline-flex min-h-9 shrink-0 cursor-pointer items-center justify-center gap-1.5 rounded-t-md border-0 bg-transparent px-3 py-2 text-body font-medium whitespace-nowrap text-fg-2 outline-none transition-colors select-none [@media(pointer:coarse)]:min-h-10',
        'hover:not-data-[active]:bg-surface hover:text-foreground focus-visible:rounded-sm focus-visible:shadow-focus',
        'data-[active]:font-semibold data-[active]:text-foreground data-[active]:after:absolute data-[active]:after:inset-x-0 data-[active]:after:bottom-0 data-[active]:after:h-0.5 data-[active]:after:bg-foreground',
        'in-data-thumb:data-[active]:after:hidden',
        'data-[disabled]:pointer-events-none data-[disabled]:opacity-45',
        className,
      )}
      {...props}
    >
      {lineSlotChildren(children, 'glyph-label')}
    </TabsPrimitive.Tab>
  );
}

function TabsContent({ className, ...props }: TabsPrimitive.Panel.Props) {
  return (
    <TabsPrimitive.Panel
      data-slot="tabs-content"
      className={cn('outline-none', className)}
      {...props}
    />
  );
}

export { Tabs, TabsList, TabsTrigger, TabsContent };
