import React from 'react';
import { cn } from '@/shared/lib/utils';
import {
  Sheet,
  SheetBody,
  SheetContent,
  SheetFooter,
  SheetHeader,
} from '@/shared/components/ui/sheet';
import { useT } from '../../i18n';
import { useIsNarrowViewport } from '../../hooks/useIsNarrowViewport';
import { usePreference } from '../../hooks/usePreference';
import { DrawerPager, type RecordPager } from './DrawerPager';
import { PanelResizeHandle } from './PanelResizeHandle';
import { isTypingTarget, matchesShortcut, type Shortcut } from '../../keyboard/shortcuts';
import type { ElasticEdgeBounds } from './elasticEdge';

// One scale in 120px steps. The narrow width is the floor: below it a short form's prose wraps
// into a column and a field crowds its trailing tools, so a drag never squeezes a panel under it.
const DRAWER_WIDTHS = {
  narrow: 600,
  medium: 720,
  wide: 880,
} as const;

export type AppDrawerWidth = keyof typeof DRAWER_WIDTHS;

const DRAWER_WIDTHS_PREFERENCE = 'omc_drawer_widths';
const NO_SAVED_WIDTHS: Readonly<Record<string, number>> = Object.freeze({});
const MIN_DRAWER_WIDTH = DRAWER_WIDTHS.narrow;
const PAGE_LEFT_VISIBLE = 248;
const PANEL_INSET = 8;

/** J and K, as in the list behind; the brackets and Alt with the arrows page the same way. */
const PAGER_KEYS: readonly (readonly [Shortcut, -1 | 1])[] = [
  ['j', 1], ['k', -1], [']', 1], ['[', -1], ['alt+arrowdown', 1], ['alt+arrowup', -1],
];

function parseDrawerWidths(raw: unknown): Record<string, number> | undefined {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return undefined;
  const widths: Record<string, number> = {};
  for (const [key, value] of Object.entries(raw)) {
    // A width saved under an older, lower floor is kept: drawing clamps it up to today's floor.
    if (typeof value === 'number' && Number.isInteger(value) && value > 0 && value <= 8192) widths[key] = value;
  }
  return widths;
}

function drawerBounds(preset: number, viewport: number): ElasticEdgeBounds {
  const max = Math.min(viewport - 2 * PANEL_INSET, Math.max(preset, viewport - PAGE_LEFT_VISIBLE));
  return { min: Math.min(MIN_DRAWER_WIDTH, max), max };
}

function maxWidthCss(preset: number): string {
  return `min(100vw - ${2 * PANEL_INSET}px, max(${preset}px, 100vw - ${PAGE_LEFT_VISIBLE}px))`;
}

export interface AppDrawerProps {
  open?: boolean;
  onClose?: () => void;
  title?: React.ReactNode;
  extra?: React.ReactNode;
  /** The record's place in the list it was opened from; the drawer then pages through that list. */
  pager?: RecordPager;
  /**
   * Puts focus back when the drawer closes, for a drawer whose record may have changed since it
   * opened. Without it, focus returns to what opened the drawer.
   */
  onReturnFocus?: () => void;
  width?: AppDrawerWidth;
  widthKey: string;
  footer?: React.ReactNode;
  footerStart?: React.ReactNode;
  destroyOnHidden?: boolean;
  afterOpenChange?: (open: boolean) => void;
  id?: string;
  className?: string;
  children?: React.ReactNode;
  'data-testid'?: string;
}

export function AppDrawer({
  open = false,
  onClose,
  width = 'medium',
  widthKey,
  extra,
  pager,
  onReturnFocus,
  footer,
  footerStart,
  destroyOnHidden = false,
  afterOpenChange,
  className,
  children,
  title,
  id,
  'data-testid': testId,
}: AppDrawerProps) {
  const t = useT();
  const [hasOpened, setHasOpened] = React.useState(open);
  if (open && !hasOpened) setHasOpened(true);
  const generatedId = React.useId();
  const sectionId = id ?? generatedId;
  const preset = DRAWER_WIDTHS[width];
  const isNarrow = useIsNarrowViewport();
  const savedWidths = usePreference(DRAWER_WIDTHS_PREFERENCE, NO_SAVED_WIDTHS, parseDrawerWidths);
  const savedWidth = savedWidths.value[widthKey];
  const isResizable = !isNarrow && savedWidths.loaded;
  const restingSize = !isNarrow && savedWidth !== undefined
    ? `clamp(${MIN_DRAWER_WIDTH}px, ${savedWidth}px, ${maxWidthCss(preset)})`
    : `min(${preset}px, 100vw)`;
  const size = isResizable ? `var(--app-drawer-live, ${restingSize})` : restingSize;
  const latestWidths = React.useRef(savedWidths);
  latestWidths.current = savedWidths;

  const commitWidth = React.useCallback((next: number) => {
    const current = latestWidths.current;
    void current.set({ ...current.value, [widthKey]: next });
  }, [widthKey]);

  const resetWidth = React.useCallback(() => {
    const current = latestWidths.current;
    if (!(widthKey in current.value)) return;
    const { [widthKey]: _forgotten, ...others } = current.value;
    void current.set(others);
  }, [widthKey]);

  const bounds = React.useCallback(() => drawerBounds(preset, window.innerWidth), [preset]);
  const defaultWidth = React.useCallback(() => Math.min(preset, window.innerWidth), [preset]);
  const describeWidth = React.useCallback((px: number) => t('common.drawer_width', { px }), [t]);

  const lastOpen = React.useRef({ children, title, extra, pager, footer, footerStart });
  if (open) lastOpen.current = { children, title, extra, pager, footer, footerStart };
  const shown = lastOpen.current;
  const hasFooter = isRendered(shown.footer) || isRendered(shown.footerStart);

  return (
    <Sheet
      open={open}
      onOpenChange={(next) => {
        if (!next) onClose?.();
      }}
      afterOpenChange={afterOpenChange}
    >
      <SheetContent
        id={sectionId}
        side="right"
        floatingDesktop
        surface="ground"
        hasOpened={hasOpened}
        destroyOnHidden={destroyOnHidden}
        data-testid={testId}
        style={{ width: size }}
        className={cn('app-drawer', className)}
        finalFocus={onReturnFocus ? () => {
          // The page behind is inert until the panel has let go of it.
          requestAnimationFrame(onReturnFocus);
          return false;
        } : undefined}
        onKeyDown={(event) => {
          // A dialog or a menu opened from here is portalled out of the panel but still bubbles to it.
          if (!pager || event.defaultPrevented || event.nativeEvent.isComposing) return;
          if (!event.currentTarget.contains(event.target as Node) || isTypingTarget(event.target)) return;
          const direction = PAGER_KEYS.find(([shortcut]) => matchesShortcut(event, shortcut))?.[1];
          if (!direction) return;
          event.preventDefault();
          // At either end there is nowhere to go, as the buttons say.
          const next = pager.position + direction;
          if (next >= 1 && next <= pager.total) pager.onStep(direction);
        }}
      >
        <SheetHeader
          title={shown.title}
          extra={shown.pager || isRendered(shown.extra) ? (
            <>
              {shown.extra}
              {shown.pager && <DrawerPager {...shown.pager} />}
            </>
          ) : undefined}
          closeLabel={t('common.close')}
        />
        <SheetBody className="app-drawer-body">
          {shown.children}
        </SheetBody>
        {hasFooter && (
          <SheetFooter>
            <div className="app-drawer-footer">
              {isRendered(shown.footerStart) && <div className="app-drawer-footer-start">{shown.footerStart}</div>}
              {isRendered(shown.footer) && <div className="app-drawer-footer-actions">{shown.footer}</div>}
            </div>
          </SheetFooter>
        )}
        {isResizable && (
          <PanelResizeHandle
            edge="left"
            liveProperty="--app-drawer-live"
            controls={sectionId}
            label={t('common.drawer_resize')}
            describe={describeWidth}
            bounds={bounds}
            defaultWidth={defaultWidth}
            onCommit={commitWidth}
            onReset={resetWidth}
          />
        )}
      </SheetContent>
    </Sheet>
  );
}

function isRendered(node: React.ReactNode): boolean {
  return node !== undefined && node !== null && node !== false && node !== '';
}
