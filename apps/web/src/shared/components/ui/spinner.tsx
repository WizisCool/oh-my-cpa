import * as React from 'react';
import { LoaderCircle } from 'lucide-react';
import { cn } from '@/shared/lib/utils';

export interface SpinnerProps extends React.ComponentProps<'svg'> {
  size?: 'sm' | 'default' | 'lg';
}

export function Spinner({
  size = 'default',
  className,
  ...props
}: SpinnerProps) {
  const iconSize = size === 'sm' ? 'size-3.5' : size === 'lg' ? 'size-6' : 'size-4';
  return (
    <LoaderCircle
      role="status"
      aria-live="polite"
      data-slot="spinner"
      className={cn('shrink-0 animate-spin text-muted-foreground', iconSize, className)}
      {...props}
    />
  );
}
