import * as React from 'react';
import { Dialog as DialogPrimitive } from '@base-ui/react/dialog';
import X from 'kubai-icons-react/line/icons/x';
import { cn } from '@/shared/lib/utils';
import { OVERLAY_Z } from './overlay-z';

const Dialog = DialogPrimitive.Root;
const DialogTrigger = DialogPrimitive.Trigger;
const DialogPortal = DialogPrimitive.Portal;
const DialogBackdrop = DialogPrimitive.Backdrop;
const DialogViewport = DialogPrimitive.Viewport;
const DialogPopup = DialogPrimitive.Popup;
const DialogTitle = DialogPrimitive.Title;
const DialogDescription = DialogPrimitive.Description;
const DialogClose = DialogPrimitive.Close;

export interface DialogContentProps extends Omit<DialogPrimitive.Popup.Props, 'className'> {
  zIndex?: number;
  showCloseButton?: boolean;
  closeLabel?: string;
  keepMounted?: boolean;
  backdropClassName?: string;
  viewportClassName?: string;
  viewportStyle?: React.CSSProperties;
  onViewportClick?: React.MouseEventHandler<HTMLDivElement>;
  className?: string;
  ref?: React.Ref<HTMLDivElement>;
}

export function DialogContent({
  zIndex = OVERLAY_Z.modal,
  showCloseButton = false,
  closeLabel = 'Close',
  keepMounted,
  backdropClassName,
  viewportClassName,
  viewportStyle,
  onViewportClick,
  className,
  children,
  ref,
  ...props
}: DialogContentProps) {
  return (
    <DialogPortal keepMounted={keepMounted}>
      <DialogBackdrop
        data-slot="dialog-backdrop"
        style={{ zIndex }}
        className={cn('omc-overlay-backdrop fixed inset-0 bg-overlay', backdropClassName)}
      />
      <DialogViewport
        data-slot="dialog-viewport"
        style={{ zIndex: zIndex + 1, ...viewportStyle }}
        className={cn(
          'fixed inset-0 flex items-center justify-center overflow-y-auto p-4',
          viewportClassName,
        )}
        onClick={
          onViewportClick
            ? (event) => {
                if (event.target === event.currentTarget) {
                  onViewportClick(event);
                }
              }
            : undefined
        }
      >
        <DialogPopup
          ref={ref}
          data-slot="dialog-content"
          className={cn(
            'omc-dialog-surface relative flex w-[min(560px,calc(100vw-32px))] max-w-full flex-col rounded-xl bg-elevated text-foreground shadow-overlay outline-none',
            className,
          )}
          {...props}
        >
          {children}
          {showCloseButton && (
            <DialogClose
              data-slot="dialog-close"
              aria-label={closeLabel}
              className="absolute top-4 right-4 inline-flex size-8 items-center justify-center rounded-md border-0 bg-transparent p-0 text-fg-2 hover:bg-secondary hover:text-foreground focus-visible:outline-none focus-visible:shadow-focus cursor-pointer transition-colors [@media(pointer:coarse)]:before:absolute [@media(pointer:coarse)]:before:-inset-1 [@media(pointer:coarse)]:before:content-['']"
            >
              <X trigger="none" className="size-4" aria-hidden="true" />
            </DialogClose>
          )}
        </DialogPopup>
      </DialogViewport>
    </DialogPortal>
  );
}

export function DialogHeader({ className, ...props }: React.ComponentProps<'div'>) {
  return (
    <div
      data-slot="dialog-header"
      className={cn('flex shrink-0 flex-col gap-1 px-6 pt-5 pb-4 max-sm:px-4 max-sm:pt-4 max-sm:pb-3', className)}
      {...props}
    />
  );
}

export function DialogBody({ className, ...props }: React.ComponentProps<'div'>) {
  return (
    <div
      data-slot="dialog-body"
      className={cn('min-h-0 flex-1 overflow-y-auto px-6 pt-1 pb-6 text-body text-foreground max-sm:px-4 max-sm:pb-5', className)}
      {...props}
    />
  );
}

export function DialogFooter({ className, ...props }: React.ComponentProps<'div'>) {
  return (
    <div
      data-slot="dialog-footer"
      className={cn(
        'flex shrink-0 flex-wrap items-center justify-end gap-2 border-t border-border px-6 py-3.5 max-sm:px-4 max-sm:py-3',
        className,
      )}
      {...props}
    />
  );
}

const OPEN_OVERLAY_SELECTOR =
  '[data-slot="dialog-content"][data-open], [data-slot="alert-dialog-content"][data-open], [data-slot="sheet-content"][data-open], [data-slot="popover-content"][data-open], [data-slot="dropdown-menu-content"][data-open]';

export function effectiveOverlayZIndex(element: Element | null): number {
  for (let current: Element | null = element; current; current = current.parentElement) {
    const parsed = Number.parseInt(window.getComputedStyle(current).zIndex, 10);
    if (Number.isFinite(parsed)) return parsed;
  }
  return 0;
}

/**
 * Whether another modal, alert-dialog, sheet, popover, or menu is currently open above `ownZIndex`
 * (or at the same z-index later in DOM order).
 * Sibling portals sit outside Base UI's nested-dialog tree, so outer overlays check this before
 * dismissing on Escape/outside-press.
 */
export function hasHigherOpenOverlay(ownZIndex: number, ownElement?: Element | null): boolean {
  const overlays = document.querySelectorAll(OPEN_OVERLAY_SELECTOR);
  for (const overlay of overlays) {
    if (overlay === ownElement) continue;
    const z = effectiveOverlayZIndex(overlay);
    if (z > ownZIndex) return true;
    if (
      z === ownZIndex &&
      ownElement &&
      (ownElement.compareDocumentPosition(overlay) & Node.DOCUMENT_POSITION_FOLLOWING) !== 0
    ) {
      return true;
    }
  }
  return false;
}

export { OVERLAY_Z, type OverlayLayer } from './overlay-z';

export {
  AlertDialog,
  AlertDialogTrigger,
  AlertDialogPortal,
  AlertDialogBackdrop,
  AlertDialogViewport,
  AlertDialogPopup,
  AlertDialogTitle,
  AlertDialogDescription,
  AlertDialogClose,
  AlertDialogContent,
  AlertDialogHeader,
  AlertDialogFooter,
  AlertDialogMedia,
  AlertDialogPrimitive,
  type AlertDialogContentProps,
} from './alert-dialog';

export {
  Dialog,
  DialogTrigger,
  DialogPortal,
  DialogBackdrop,
  DialogViewport,
  DialogPopup,
  DialogTitle,
  DialogDescription,
  DialogClose,
  DialogPrimitive,
};
