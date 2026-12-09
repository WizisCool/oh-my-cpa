import React from 'react';
import { Popover, PopoverContent, PopoverTrigger } from '@/shared/components/ui/popover';
import { Button } from '@/shared/components/ui/button';
import { MoreOutlined } from '../icons';
import { useT } from '../../i18n';
import { LabelledActionsContext } from './ToolButton';

const MENU_VIEWPORT_GAP = 12;
const MENU_CHROME = 2 * 4;

export interface ActionMenuProps {
  children: React.ReactNode;
  label?: string;
}

interface MenuAnchor {
  placement: 'bottomLeft' | 'bottomRight';
  maxWidth: number;
}

function anchorFor(trigger: HTMLElement | null): MenuAnchor | undefined {
  if (!trigger) return undefined;
  const rect = trigger.getBoundingClientRect();
  const roomBefore = rect.right - MENU_VIEWPORT_GAP;
  const roomAfter = document.documentElement.clientWidth - rect.left - MENU_VIEWPORT_GAP;
  return {
    placement: roomAfter > roomBefore ? 'bottomLeft' : 'bottomRight',
    maxWidth: Math.max(roomBefore, roomAfter) - MENU_CHROME,
  };
}

/**
 * Keeps actual action controls mounted once the menu has opened, including dialogs owned by a menu
 * action. Until then nothing is mounted: a list draws one of these per row, and a closed menu's
 * positioner and actions cost every re-render of the row - every pointer move of a drag among them.
 */
export function ActionMenu({ children, label }: ActionMenuProps) {
  const t = useT();
  const [isOpen, setIsOpen] = React.useState(false);
  const [hasOpened, setHasOpened] = React.useState(false);
  if (isOpen && !hasOpened) setHasOpened(true);
  const [anchor, setAnchor] = React.useState<MenuAnchor>();
  const contentRef = React.useRef<HTMLDivElement>(null);
  const triggerRef = React.useRef<HTMLButtonElement>(null);

  return (
    <Popover
      open={isOpen}
      onOpenChange={(next) => setIsOpen(next)}
    >
      <PopoverTrigger
        render={
          <Button
            ref={triggerRef}
            variant="ghost"
            icon={<MoreOutlined />}
            aria-label={label ?? t('common.more')}
            onClick={() => {
              if (!isOpen) setAnchor(anchorFor(triggerRef.current));
            }}
          />
        }
      />
      {hasOpened && <PopoverContent
        keepMounted
        placement={anchor?.placement ?? 'bottomRight'}
        initialFocus={() => contentRef.current?.querySelector<HTMLElement>('button:not(:disabled), a[href]') ?? null}
        finalFocus={triggerRef}
        positionerClassName="action-menu-popup"
        className="p-1"
      >
        <div
          ref={contentRef}
          className="action-menu-content"
          // The room beside the trigger tightens the stylesheet's cap rather than replacing it.
          style={anchor ? ({ '--action-menu-room': `${anchor.maxWidth}px` } as React.CSSProperties) : undefined}
          role="group"
          aria-label={label ?? t('common.more')}
          onClick={(event) => {
            const target = event.target;
            // Ignore clicks that bubbled through React portals (e.g. a SearchSelect bottom sheet or nested dialog).
            if (!(target instanceof Element) || !event.currentTarget.contains(target)) return;
            const action = target.closest('button, a[href]');
            // A select or combobox opens or clears its own value from inside the menu; closing the menu would take it away.
            if (action && !action.hasAttribute('disabled') && !action.matches('[data-slot="select-trigger"], [data-slot="combobox-trigger"], [data-slot="combobox-clear"]')) {
              setIsOpen(false);
            }
          }}
        >
          <LabelledActionsContext.Provider value>{children}</LabelledActionsContext.Provider>
        </div>
      </PopoverContent>}
    </Popover>
  );
}
