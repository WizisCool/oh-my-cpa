import * as React from 'react';
import LoaderCircle from 'kubai-icons-react/line/icons/loader-circle';
import { cn } from '@/shared/lib/utils';

export interface SpinnerProps extends React.ComponentProps<'svg'> {
  size?: 'sm' | 'default' | 'lg';
}

export function Spinner({
  size = 'default',
  className,
  strokeWidth,
  ...props
}: SpinnerProps) {
  const iconSize = size === 'sm' ? 'size-3.5' : size === 'lg' ? 'size-6' : 'size-4';
  const numericStrokeWidth = typeof strokeWidth === 'number'
    ? strokeWidth
    : strokeWidth !== undefined
      ? Number(strokeWidth)
      : undefined;
  return (
    <LoaderCircle
      trigger="none"
      role="status"
      aria-live="polite"
      data-slot="spinner"
      strokeWidth={Number.isFinite(numericStrokeWidth) ? numericStrokeWidth : undefined}
      className={cn('shrink-0 animate-spin text-muted-foreground', iconSize, className)}
      {...props}
    />
  );
}
