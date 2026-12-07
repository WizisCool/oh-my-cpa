import * as React from 'react';
import { Toast as ToastPrimitive } from '@base-ui/react/toast';
import CircleAlert from 'kubai-icons-react/line/icons/circle-alert';
import CircleCheck from 'kubai-icons-react/line/icons/circle-check';
import Info from 'kubai-icons-react/line/icons/info';
import LoaderCircle from 'kubai-icons-react/line/icons/loader-circle';
import TriangleAlert from 'kubai-icons-react/line/icons/triangle-alert';
import X from 'kubai-icons-react/line/icons/x';
import { OVERLAY_Z } from '@/shared/components/ui/overlay-z';
import { DelegatedTooltipLayer } from '@/shared/components/ui/tooltip';
import { cn } from '@/shared/lib/utils';

export type OmcToastTone = 'success' | 'info' | 'warning' | 'error' | 'pending';

export interface OmcToastData {
  headline: React.ReactNode;
  body?: React.ReactNode;
  actions?: React.ReactNode;
  closable?: boolean;
  isPersistent?: boolean;
  testId?: string;
}

export interface BaseToasterProps {
  closeLabel?: string;
  regionLabel?: string;
  useAriaNotify?: boolean;
  viewportRef?: React.Ref<HTMLDivElement>;
  onToastHoverChange?: (id: string, isHovered: boolean) => void;
  onToastSwipeChange?: (id: string, isSwiping: boolean) => void;
  onViewportFocusChange?: (isFocused: boolean) => void;
  onToastListCommit?: () => void;
}

export const omcToastManager = ToastPrimitive.createToastManager<OmcToastData>();

const TONE_ICONS: Record<OmcToastTone, React.ReactNode> = {
  success: <CircleCheck trigger="none" className="size-4 text-success shrink-0" aria-hidden="true" />,
  info: <Info trigger="none" className="size-4 text-brand shrink-0" aria-hidden="true" />,
  warning: <TriangleAlert trigger="none" className="size-4 text-warn shrink-0" aria-hidden="true" />,
  error: <CircleAlert trigger="none" className="size-4 text-danger shrink-0" aria-hidden="true" />,
  pending: <LoaderCircle trigger="none" className="size-4 text-muted-foreground animate-spin shrink-0" aria-hidden="true" />,
};

const SWIPE_IGNORE_SELECTOR = 'button,a,input,textarea,[role="button"],[data-base-ui-swipe-ignore]';

function isSwipeIgnoredTarget(target: EventTarget | null): boolean {
  return target instanceof Element && target.closest(SWIPE_IGNORE_SELECTOR) !== null;
}

function matchesFocusVisible(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  try {
    return target.matches(':focus-visible');
  } catch {
    return false;
  }
}

function ToastList({
  closeLabel = 'Close',
  regionLabel = 'Notifications',
  useAriaNotify = false,
  viewportRef,
  onToastHoverChange,
  onToastSwipeChange,
  onViewportFocusChange,
  onToastListCommit,
}: BaseToasterProps) {
  const { toasts } = ToastPrimitive.useToastManager<OmcToastData>();

  // Re-sync focus pause after React commits toast DOM removals: browsers do not always dispatch
  // `focusout` when a focused node unmounts, and Base UI invokes `onRemove` before removing the DOM.
  React.useEffect(() => {
    onToastListCommit?.();
  }, [toasts, onToastListCommit]);

  // Keep the viewport mounted even when empty so the ARIA landmark exists on page load and
  // Base UI never leaks focus/hover state across Portal unmount/remount cycles.
  return (
    <ToastPrimitive.Portal>
      <ToastPrimitive.Viewport
        ref={viewportRef}
        aria-label={regionLabel}
        aria-live={useAriaNotify ? 'off' : 'polite'}
        onFocus={(event) => {
          if (matchesFocusVisible(event.target)) onViewportFocusChange?.(true);
        }}
        onBlur={(event) => {
          if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
            onViewportFocusChange?.(false);
          }
        }}
        style={{ zIndex: OVERLAY_Z.toast }}
        className="fixed top-[max(12px,env(safe-area-inset-top))] left-1/2 flex w-[min(420px,calc(100vw-24px))] -translate-x-1/2 flex-col items-center gap-2 outline-none pointer-events-none"
      >
        {toasts.map((toast) => {
          const tone = (toast.type as OmcToastTone | undefined) ?? 'info';
          const data = toast.data;
          const closable = data?.closable ?? true;
          const hasBody = data?.body !== undefined && data.body !== null && data.body !== false;
          const hasActions = data?.actions !== undefined && data.actions !== null && data.actions !== false;
          const isRich = hasBody || hasActions;
          const fallbackRole = tone === 'error' || tone === 'warning' ? 'alert' : 'status';
          const updateCount = (toast as { updateKey?: number }).updateKey ?? 0;
          const updatePulse = updateCount > 0 ? (updateCount % 2 === 1 ? 'a' : 'b') : undefined;

          return (
            <ToastPrimitive.Root
              key={toast.id}
              toast={toast}
              swipeDirection="up"
              role={useAriaNotify ? undefined : fallbackRole}
              data-slot="toast"
              data-testid={data?.testId}
              data-persistent={data?.isPersistent ? 'true' : undefined}
              data-update-pulse={updatePulse}
              onPointerEnter={(event) => {
                if (event.pointerType !== 'touch') onToastHoverChange?.(toast.id, true);
              }}
              onPointerLeave={(event) => {
                if (event.pointerType !== 'touch') onToastHoverChange?.(toast.id, false);
              }}
              onPointerDown={(event) => {
                if (event.button === 0 && !isSwipeIgnoredTarget(event.target)) {
                  onToastSwipeChange?.(toast.id, true);
                }
              }}
              onPointerUp={() => onToastSwipeChange?.(toast.id, false)}
              onPointerCancel={() => onToastSwipeChange?.(toast.id, false)}
              onLostPointerCapture={() => onToastSwipeChange?.(toast.id, false)}
              className={cn(
                'pointer-events-auto omc-toast flex max-w-full rounded-xl bg-elevated text-foreground shadow-float outline-none focus-visible:shadow-focus',
                isRich ? 'w-full items-start gap-2.5 px-3.5 py-3 omc-toast-rich' : 'w-fit items-center gap-2.5 py-2 pr-2.5 pl-3.5 omc-toast-compact',
                `omc-toast-${tone}`,
                'data-limited:hidden',
              )}
            >
              <span className={cn('inline-flex shrink-0', isRich && 'mt-[2px]')}>{TONE_ICONS[tone]}</span>
              <ToastPrimitive.Content className={cn('flex min-w-0 flex-1 flex-col', isRich ? 'gap-1' : 'gap-0')}>
                {data?.headline !== undefined && data.headline !== null && (
                  <ToastPrimitive.Title
                    render={<div />}
                    className="m-0 text-body font-medium leading-normal text-foreground break-words"
                  >
                    {data.headline}
                  </ToastPrimitive.Title>
                )}
                {hasBody && (
                  <ToastPrimitive.Description
                    render={<div />}
                    data-base-ui-swipe-ignore=""
                    className="omc-toast-body m-0 max-h-[min(320px,45dvh)] overflow-y-auto text-body leading-normal text-fg-2 break-words select-text"
                  >
                    {data?.body}
                  </ToastPrimitive.Description>
                )}
                {hasActions && (
                  <div className="mt-1.5 flex flex-wrap items-center gap-2">{data?.actions}</div>
                )}
              </ToastPrimitive.Content>
              {closable && (
                <ToastPrimitive.Close
                  aria-label={closeLabel}
                  className={cn(
                    'omc-toast-close inline-flex size-6 shrink-0 items-center justify-center rounded-md border-0 bg-transparent p-0 text-muted-foreground transition-colors hover:bg-secondary hover:text-foreground focus-visible:shadow-focus focus-visible:outline-none cursor-pointer',
                    isRich && '-mt-0.5 -mr-0.5',
                  )}
                >
                  <X trigger="none" className="size-3.5" aria-hidden="true" />
                </ToastPrimitive.Close>
              )}
            </ToastPrimitive.Root>
          );
        })}
      </ToastPrimitive.Viewport>
    </ToastPrimitive.Portal>
  );
}

export function BaseToaster(props: BaseToasterProps) {
  // Base UI's internal timer is disabled (`timeout={0}`); OMC's scheduler owns auto-dismissal so
  // timers never stall when returning from hidden tabs or closing hovered/tapped toasts.
  return (
    <>
      <DelegatedTooltipLayer />
      <ToastPrimitive.Provider toastManager={omcToastManager} timeout={0} limit={3}>
        <ToastList {...props} />
      </ToastPrimitive.Provider>
    </>
  );
}

export { BaseToaster as Toaster };
