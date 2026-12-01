import * as React from 'react';
import { cn } from '@/lib/utils';

export interface FieldProps extends Omit<React.ComponentProps<'div'>, 'title'> {
  label?: React.ReactNode;
  htmlFor?: string;
  required?: boolean;
  disabled?: boolean;
  extra?: React.ReactNode;
  error?: React.ReactNode;
}

export function Field({
  label,
  htmlFor,
  required,
  disabled,
  extra,
  error,
  className,
  children,
  ...props
}: FieldProps) {
  return (
    <div
      data-slot="field"
      data-invalid={error ? '' : undefined}
      data-disabled={disabled ? '' : undefined}
      className={cn('group/field mb-4 flex flex-col gap-1.5', className)}
      {...props}
    >
      {label !== undefined && label !== null ? (
        <label
          htmlFor={htmlFor}
          className="inline-flex items-center gap-1 text-caption font-medium text-foreground select-none group-data-[disabled]/field:cursor-not-allowed group-data-[disabled]/field:opacity-50"
        >
          {required ? (
            <span className="text-[var(--danger)]" aria-hidden="true">
              *
            </span>
          ) : null}
          {label}
        </label>
      ) : null}
      {children}
      {error ? (
        <div role="alert" className="text-caption text-[var(--danger)]">
          {error}
        </div>
      ) : extra ? (
        <div className="text-caption text-muted-foreground">{extra}</div>
      ) : null}
    </div>
  );
}
