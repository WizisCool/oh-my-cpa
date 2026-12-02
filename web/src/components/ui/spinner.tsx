import * as React from 'react';
import { LoaderCircle } from 'lucide-react';
import { cn } from '@/lib/utils';

export interface SpinnerProps extends React.ComponentProps<'svg'> {
  size?: 'small' | 'default' | 'large';
}

export function Spinner({
  size = 'default',
  className,
  ...props
}: SpinnerProps) {
  const iconSize = size === 'small' ? 'size-3.5' : size === 'large' ? 'size-6' : 'size-4';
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
