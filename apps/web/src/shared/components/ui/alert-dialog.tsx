import * as React from 'react';
import { AlertDialog as AlertDialogPrimitive } from '@base-ui/react/alert-dialog';
import { cn } from '@/shared/lib/utils';
import { OVERLAY_Z } from './overlay-z';

const AlertDialog = AlertDialogPrimitive.Root;
const AlertDialogTrigger = AlertDialogPrimitive.Trigger;
const AlertDialogPortal = AlertDialogPrimitive.Portal;
const AlertDialogBackdrop = AlertDialogPrimitive.Backdrop;
const AlertDialogViewport = AlertDialogPrimitive.Viewport;
const AlertDialogPopup = AlertDialogPrimitive.Popup;
const AlertDialogTitle = AlertDialogPrimitive.Title;
const AlertDialogDescription = AlertDialogPrimitive.Description;
const AlertDialogClose = AlertDialogPrimitive.Close;

export interface AlertDialogContentProps extends Omit<AlertDialogPrimitive.Popup.Props, 'className'> {
  zIndex?: number;
  keepMounted?: boolean;
  backdropClassName?: string;
  viewportClassName?: string;
  viewportStyle?: React.CSSProperties;
  className?: string;
  ref?: React.Ref<HTMLDivElement>;
}

export function AlertDialogContent({
  zIndex = OVERLAY_Z.confirm,
  keepMounted,
  backdropClassName,
  viewportClassName,
  viewportStyle,
  className,
  children,
  ref,
  ...props
}: AlertDialogContentProps) {
  return (
    <AlertDialogPortal keepMounted={keepMounted}>
      <AlertDialogBackdrop
        data-slot="alert-dialog-backdrop"
        style={{ zIndex }}
        className={cn('omc-overlay-backdrop fixed inset-0 bg-overlay', backdropClassName)}
      />
      <AlertDialogViewport
        data-slot="alert-dialog-viewport"
        style={{ zIndex: zIndex + 1, ...viewportStyle }}
        className={cn(
          'fixed inset-0 flex items-center justify-center p-4 max-sm:items-end max-sm:p-0',
          viewportClassName,
        )}
      >
        <AlertDialogPopup
          ref={ref}
          data-slot="alert-dialog-content"
          className={cn(
            'omc-dialog-surface group/alert-dialog-content relative flex w-[min(440px,calc(100vw-32px))] max-sm:w-full flex-col gap-4 rounded-xl max-sm:rounded-b-none bg-elevated p-6 max-sm:px-5 max-sm:pt-5 max-sm:pb-[max(20px,env(safe-area-inset-bottom))] max-sm:[&_[data-slot=button]]:min-h-10 text-foreground shadow-overlay outline-none',
            className,
          )}
          {...props}
        >
          {children}
        </AlertDialogPopup>
      </AlertDialogViewport>
    </AlertDialogPortal>
  );
}

export function AlertDialogHeader({ className, ...props }: React.ComponentProps<'div'>) {
  return (
    <div
      data-slot="alert-dialog-header"
      className={cn('flex flex-col gap-1.5', className)}
      {...props}
    />
  );
}

export function AlertDialogFooter({ className, ...props }: React.ComponentProps<'div'>) {
  return (
    <div
      data-slot="alert-dialog-footer"
      className={cn('flex flex-wrap items-center justify-end gap-2 pt-1', className)}
      {...props}
    />
  );
}

export function AlertDialogMedia({ className, ...props }: React.ComponentProps<'div'>) {
  return (
    <div
      data-slot="alert-dialog-media"
      className={cn(
        "inline-flex size-10 shrink-0 items-center justify-center rounded-md bg-secondary text-foreground *:[svg:not([class*='size-'])]:size-5",
        className,
      )}
      {...props}
    />
  );
}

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
  AlertDialogPrimitive,
};
