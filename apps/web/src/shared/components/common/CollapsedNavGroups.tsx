import React from 'react';
import { useDirection } from '../ui/direction';
import { cn } from '@/shared/lib/utils';
import { Popover, PopoverContent } from '@/shared/components/ui/popover';
import { useT } from '../../i18n';
import type { NavEntry, NavGroup } from '../../types/sidebarNav';
import { FlaggedMark } from './AttentionDot';
import { NAV_GROUP_ICONS } from './navigation';

/** Long enough that sweeping the pointer down the rail does not flash every group's pages. */
const FLYOUT_OPEN_DELAY_MS = 120;
/** Long enough to cross the gap between a group's icon and its flyout. */
const FLYOUT_CLOSE_DELAY_MS = 160;

interface CollapsedNavGroupsProps {
  groups: readonly NavGroup[];
  /** Folded groups keep one mark on the rail; open ones keep an icon per page. */
  folded: ReadonlySet<string>;
  /** The group holding the page the operator is on, drawn as the selected mark when folded. */
  currentGroupKey: string | null;
  flaggedGroups: ReadonlySet<string>;
  /** One page's icon on the rail, drawn by the shell. */
  renderIcon: (entry: NavEntry) => React.ReactNode;
  /** A group's page rows, drawn by the shell so the flyout and the open rail cannot disagree. */
  renderEntries: (entries: readonly NavEntry[]) => React.ReactNode;
}

interface Flyout {
  key: string;
  anchor: HTMLElement;
}

function focusRow(container: HTMLElement | null, from: Element | null, step: 1 | -1 | 'first' | 'last') {
  const rows = [...(container?.querySelectorAll<HTMLElement>('[data-route-path]') ?? [])];
  if (rows.length === 0) return;
  const index = from ? rows.indexOf(from as HTMLElement) : -1;
  const next = step === 'first' ? 0
    : step === 'last' ? rows.length - 1
      : (index + step + rows.length) % rows.length;
  rows[next]?.focus();
}

/**
 * The scrolling groups on the collapsed rail. It follows the folds the operator chose on the open
 * rail: an open group keeps an icon per page, and a folded one is a single mark whose pages show in
 * a flyout beside it - on resting there, a click, or a keyboard arrival - one click from any of them
 * without expanding the sidebar. The forward arrow enters the flyout, the back arrow or Escape returns.
 */
export function CollapsedNavGroups({ groups, folded, currentGroupKey, flaggedGroups, renderIcon, renderEntries }: CollapsedNavGroupsProps) {
  const t = useT();
  const direction = useDirection();
  const enterKey = direction === 'rtl' ? 'ArrowLeft' : 'ArrowRight';
  const leaveKey = direction === 'rtl' ? 'ArrowRight' : 'ArrowLeft';
  const popupRef = React.useRef<HTMLDivElement | null>(null);
  const openTimer = React.useRef<number | null>(null);
  const closeTimer = React.useRef<number | null>(null);
  const [flyout, setFlyout] = React.useState<Flyout | null>(null);
  // Set while focus is handed back to a mark after leaving its flyout, so that return does not
  // count as a keyboard arrival and open the flyout it just closed.
  const isReturningFocus = React.useRef(false);

  const clearTimers = React.useCallback(() => {
    if (openTimer.current !== null) window.clearTimeout(openTimer.current);
    if (closeTimer.current !== null) window.clearTimeout(closeTimer.current);
    openTimer.current = null;
    closeTimer.current = null;
  }, []);
  const closeFlyout = React.useCallback(() => {
    clearTimers();
    setFlyout(null);
  }, [clearTimers]);
  React.useEffect(() => clearTimers, [clearTimers]);

  const cancelClose = () => {
    if (closeTimer.current !== null) window.clearTimeout(closeTimer.current);
    closeTimer.current = null;
  };
  const scheduleClose = () => {
    if (openTimer.current !== null) window.clearTimeout(openTimer.current);
    openTimer.current = null;
    if (closeTimer.current !== null) return;
    closeTimer.current = window.setTimeout(() => {
      closeTimer.current = null;
      // The pointer left, but the keyboard may have moved into the flyout meanwhile: keep it.
      if (popupRef.current?.contains(document.activeElement)) return;
      closeFlyout();
    }, FLYOUT_CLOSE_DELAY_MS);
  };
  const openFor = (key: string, anchor: HTMLElement, delay: number) => {
    clearTimers();
    if (delay === 0) {
      setFlyout({ key, anchor });
      return;
    }
    openTimer.current = window.setTimeout(() => {
      openTimer.current = null;
      setFlyout({ key, anchor });
    }, delay);
  };

  const isInside = (node: EventTarget | null) =>
    node instanceof Node && (popupRef.current?.contains(node) || flyout?.anchor.contains(node));

  const flyoutGroup = flyout ? groups.find((group) => group.key === flyout.key) : undefined;

  return (
    <>
      {groups.map((group, index) => {
        const gap = index > 0 && <div key={`gap-${group.key}`} className="app-menu-rail-gap" aria-hidden="true" />;
        if (!folded.has(group.key)) return [gap, ...group.items.map(renderIcon)];
        const label = t(group.labelKey);
        const isFlagged = flaggedGroups.has(group.key);
        const icon = NAV_GROUP_ICONS[group.key];
        const isOpen = flyout?.key === group.key;
        return [gap, (
          <button
            key={group.key}
            type="button"
            className={cn('app-menu-item app-menu-group-icon', group.key === currentGroupKey && 'app-menu-item-selected')}
            data-nav-group={group.key}
            data-highlight-key={`group:${group.key}`}
            aria-label={isFlagged ? `${label} (${t('nav.update_available')})` : label}
            aria-haspopup="dialog"
            aria-expanded={isOpen}
            onClick={(event) => {
              if (isOpen) closeFlyout();
              else openFor(group.key, event.currentTarget, 0);
            }}
            onPointerEnter={(event) => {
              if (event.pointerType === 'mouse') openFor(group.key, event.currentTarget, flyout ? 0 : FLYOUT_OPEN_DELAY_MS);
            }}
            onPointerLeave={(event) => {
              if (event.pointerType === 'mouse') scheduleClose();
            }}
            onFocus={(event) => {
              // A click focuses the button too; only a keyboard arrival opens the flyout here.
              if (isReturningFocus.current) return;
              if (event.currentTarget.matches(':focus-visible')) openFor(group.key, event.currentTarget, 0);
            }}
            onBlur={(event) => {
              if (flyout && !isInside(event.relatedTarget)) closeFlyout();
            }}
            onKeyDown={(event) => {
              if (event.key === enterKey && isOpen) {
                event.preventDefault();
                focusRow(popupRef.current, null, 'first');
              } else if (event.key === 'Escape' && isOpen) {
                closeFlyout();
              }
            }}
          >
            <span className="app-menu-item-icon" aria-hidden="true">
              {isFlagged ? <FlaggedMark testId="nav-update-dot">{icon}</FlaggedMark> : icon}
            </span>
          </button>
        )];
      })}
      {flyout && flyoutGroup && (
        <Popover
          open
          onOpenChange={(next) => {
            if (!next) closeFlyout();
          }}
        >
          <PopoverContent
            ref={popupRef}
            anchor={flyout.anchor}
            side={direction === 'rtl' ? 'left' : 'right'}
            align="start"
            sideOffset={6}
            initialFocus={false}
            finalFocus={false}
            className="app-menu-flyout"
            aria-label={t(flyoutGroup.labelKey)}
            onPointerEnter={cancelClose}
            onPointerLeave={scheduleClose}
            onClick={(event) => {
              if ((event.target as Element).closest('[data-route-path]')) closeFlyout();
            }}
            onBlur={(event) => {
              if (!isInside(event.relatedTarget)) closeFlyout();
            }}
            onKeyDown={(event) => {
              const steps: Record<string, 1 | -1 | 'first' | 'last'> = { ArrowDown: 1, ArrowUp: -1, Home: 'first', End: 'last' };
              if (event.key in steps) {
                event.preventDefault();
                focusRow(popupRef.current, event.target as Element, steps[event.key]!);
              } else if (event.key === leaveKey || event.key === 'Escape') {
                event.preventDefault();
                const anchor = flyout.anchor;
                closeFlyout();
                isReturningFocus.current = true;
                anchor.focus();
                isReturningFocus.current = false;
              }
            }}
          >
            <div className="app-menu-flyout-title" aria-hidden="true">{t(flyoutGroup.labelKey)}</div>
            <div className="app-menu">{renderEntries(flyoutGroup.items)}</div>
          </PopoverContent>
        </Popover>
      )}
    </>
  );
}
