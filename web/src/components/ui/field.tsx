import * as React from 'react';
import { Field as FieldPrimitive } from '@base-ui/react/field';
import { Fieldset as FieldsetPrimitive } from '@base-ui/react/fieldset';
import { cva, type VariantProps } from 'class-variance-authority';
import { cn } from '@/lib/utils';

const InFieldContext = React.createContext(false);

const fieldRootVariants = cva('group/field flex w-full', {
  variants: {
    orientation: {
      vertical: 'flex-col gap-1.5',
      horizontal: 'flex-row items-center gap-2 has-[>[data-slot=field-content]]:items-start',
      responsive:
        'flex-col gap-1.5 @md/field-group:flex-row @md/field-group:items-center @md/field-group:gap-2 @md/field-group:has-[>[data-slot=field-content]]:items-start',
    },
  },
  defaultVariants: {
    orientation: 'vertical',
  },
});

function isTruthyDataFlag(value: unknown): boolean {
  return value !== undefined && value !== false && value !== 'false';
}

export interface FieldRootProps
  extends Omit<FieldPrimitive.Root.Props, 'className' | 'title'>,
    VariantProps<typeof fieldRootVariants> {
  className?: string;
  'data-invalid'?: boolean | '' | string;
  'data-disabled'?: boolean | '' | string;
}

function FieldRoot({
  orientation = 'vertical',
  invalid,
  disabled,
  'data-invalid': dataInvalid,
  'data-disabled': dataDisabled,
  className,
  children,
  ...props
}: FieldRootProps) {
  const isInvalid = invalid ?? (isTruthyDataFlag(dataInvalid) || undefined);
  const isDisabled = disabled ?? isTruthyDataFlag(dataDisabled);

  return (
    <FieldPrimitive.Root
      data-slot="field"
      data-orientation={orientation}
      invalid={isInvalid}
      disabled={Boolean(isDisabled)}
      className={cn(fieldRootVariants({ orientation }), className)}
      {...props}
    >
      <InFieldContext.Provider value={true}>{children}</InFieldContext.Provider>
    </FieldPrimitive.Root>
  );
}

export interface FieldProps extends FieldRootProps {
  label?: React.ReactNode;
  htmlFor?: string;
  required?: boolean;
  extra?: React.ReactNode;
  hint?: React.ReactNode;
  error?: React.ReactNode;
}

function Field({
  label,
  htmlFor,
  required,
  extra,
  hint,
  error,
  invalid,
  className,
  children,
  ...props
}: FieldProps) {
  const hasError = error !== undefined && error !== null && error !== false && error !== '';
  const description =
    extra !== undefined && extra !== null && extra !== false && extra !== '' ? extra : hint;
  const hasDescription =
    description !== undefined && description !== null && description !== false && description !== '';
  const resolvedInvalid = invalid ?? (hasError || undefined);

  return (
    <FieldRoot invalid={resolvedInvalid} className={cn('mb-4', className)} {...props}>
      {label !== undefined && label !== null ? (
        <FieldLabel {...(htmlFor !== undefined ? { htmlFor } : undefined)} required={required}>
          {label}
        </FieldLabel>
      ) : null}
      {children}
      {hasError ? (
        <FieldError match>{error}</FieldError>
      ) : hasDescription ? (
        <FieldDescription render={<div />}>{description}</FieldDescription>
      ) : null}
    </FieldRoot>
  );
}

export interface FieldLabelProps extends Omit<FieldPrimitive.Label.Props, 'className'> {
  required?: boolean;
  className?: string;
}

function FieldLabel({ required, className, children, ...props }: FieldLabelProps) {
  const inField = React.useContext(InFieldContext);
  const classes = cn(
    'inline-flex items-center gap-1 text-caption font-medium text-foreground select-none',
    'data-disabled:cursor-not-allowed data-disabled:opacity-50',
    'group-data-[disabled]/field:cursor-not-allowed group-data-[disabled]/field:opacity-50',
    className,
  );
  const content = (
    <>
      {required ? (
        <span className="text-danger-ink" aria-hidden="true">
          *
        </span>
      ) : null}
      {children}
    </>
  );

  if (!inField) {
    const { nativeLabel: _nativeLabel, render: _render, style, ...labelProps } = props;
    return (
      <label
        data-slot="field-label"
        className={classes}
        style={typeof style === 'function' ? undefined : style}
        {...labelProps}
      >
        {content}
      </label>
    );
  }

  return (
    <FieldPrimitive.Label data-slot="field-label" className={classes} {...props}>
      {content}
    </FieldPrimitive.Label>
  );
}

export interface FieldDescriptionProps extends Omit<FieldPrimitive.Description.Props, 'className'> {
  className?: string;
}

function FieldDescription({ className, ...props }: FieldDescriptionProps) {
  const inField = React.useContext(InFieldContext);
  const classes = cn('m-0 text-caption leading-normal text-muted-foreground', className);

  if (!inField) {
    const { render: _render, style, ...pProps } = props;
    return (
      <p
        data-slot="field-description"
        className={classes}
        style={typeof style === 'function' ? undefined : style}
        {...pProps}
      />
    );
  }

  return <FieldPrimitive.Description data-slot="field-description" className={classes} {...props} />;
}

export interface FieldErrorItem {
  message?: string;
}

export interface FieldErrorProps extends Omit<FieldPrimitive.Error.Props, 'className'> {
  className?: string;
  errors?: ReadonlyArray<FieldErrorItem | undefined>;
}

function FieldError({
  className,
  children,
  errors,
  match,
  role = 'alert',
  ...props
}: FieldErrorProps) {
  const inField = React.useContext(InFieldContext);
  const explicitContent = React.useMemo<React.ReactNode | undefined>(() => {
    if (children !== undefined) {
      return children === null || children === false || children === '' ? null : children;
    }
    if (errors === undefined) {
      return undefined;
    }
    const uniqueMessages = [
      ...new Set(
        errors
          .map((item) => item?.message?.trim())
          .filter((message): message is string => Boolean(message)),
      ),
    ];
    if (uniqueMessages.length === 0) return null;
    if (uniqueMessages.length === 1) return uniqueMessages[0];
    return (
      <ul className="m-0 ml-4 flex list-disc flex-col gap-1 p-0">
        {uniqueMessages.map((message) => (
          <li key={message}>{message}</li>
        ))}
      </ul>
    );
  }, [children, errors]);

  if (explicitContent === null && match === undefined) {
    return null;
  }

  const classes = cn('text-caption leading-normal text-danger-ink', className);

  if (!inField) {
    if (explicitContent === undefined || explicitContent === null) return null;
    const { render: _render, style, ...divProps } = props;
    return (
      <div
        role={role}
        data-slot="field-error"
        className={classes}
        style={typeof style === 'function' ? undefined : style}
        {...divProps}
      >
        {explicitContent}
      </div>
    );
  }

  // Only forward `children` when explicitly supplied so Base UI's computed `validityData.error`
  // is not overwritten by an explicit `children: undefined` key during `mergeProps`.
  return (
    <FieldPrimitive.Error
      role={role}
      data-slot="field-error"
      match={match ?? (explicitContent !== undefined ? true : undefined)}
      className={classes}
      {...props}
      {...(explicitContent !== undefined ? { children: explicitContent } : undefined)}
    />
  );
}

export interface FieldControlProps extends Omit<FieldPrimitive.Control.Props, 'className'> {
  className?: string;
}

function FieldControl({ className, ...props }: FieldControlProps) {
  return (
    <FieldPrimitive.Control
      data-slot="field-control"
      className={cn(
        'h-8 w-full min-w-0 rounded-md border-0 bg-field px-2.5 text-body text-foreground shadow-well',
        'transition-[background-color,box-shadow]',
        'placeholder:text-muted-foreground',
        'hover:not-focus-visible:not-disabled:bg-field-hover hover:not-focus-visible:not-disabled:shadow-field-hover',
        'focus-visible:outline-none focus-visible:shadow-field-focus',
        'data-invalid:shadow-field-invalid data-invalid:focus-visible:shadow-field-invalid-focus',
        'aria-invalid:shadow-field-invalid aria-invalid:focus-visible:shadow-field-invalid-focus',
        'disabled:cursor-not-allowed disabled:opacity-50',
        className,
      )}
      {...props}
    />
  );
}

export interface FieldGroupProps extends React.ComponentProps<'div'> {}

function FieldGroup({ className, ...props }: FieldGroupProps) {
  return (
    <div
      data-slot="field-group"
      className={cn(
        'group/field-group @container/field-group flex w-full flex-col gap-4 [&>[data-slot=field]]:mb-0',
        className,
      )}
      {...props}
    />
  );
}

export interface FieldContentProps extends React.ComponentProps<'div'> {}

function FieldContent({ className, ...props }: FieldContentProps) {
  return (
    <div
      data-slot="field-content"
      className={cn('group/field-content flex flex-1 flex-col gap-1 leading-normal', className)}
      {...props}
    />
  );
}

export interface FieldTitleProps extends React.ComponentProps<'div'> {}

function FieldTitle({ className, ...props }: FieldTitleProps) {
  return (
    <div
      data-slot="field-label"
      className={cn(
        'inline-flex w-fit items-center gap-1 text-caption font-medium text-foreground select-none',
        'group-data-[disabled]/field:cursor-not-allowed group-data-[disabled]/field:opacity-50',
        className,
      )}
      {...props}
    />
  );
}

export interface FieldSetProps extends Omit<FieldsetPrimitive.Root.Props, 'className'> {
  className?: string;
}

function FieldSet({ className, ...props }: FieldSetProps) {
  return (
    <FieldsetPrimitive.Root
      data-slot="field-set"
      className={cn('m-0 flex min-w-0 flex-col gap-4 border-0 p-0', className)}
      {...props}
    />
  );
}

export interface FieldLegendProps extends Omit<FieldsetPrimitive.Legend.Props, 'className'> {
  variant?: 'legend' | 'label';
  className?: string;
}

function FieldLegend({
  variant = 'legend',
  render = <legend />,
  className,
  ...props
}: FieldLegendProps) {
  return (
    <FieldsetPrimitive.Legend
      data-slot="field-legend"
      data-variant={variant}
      render={render}
      className={cn(
        'p-0 font-medium text-foreground data-disabled:opacity-50',
        variant === 'label' ? 'text-caption' : 'text-body',
        className,
      )}
      {...props}
    />
  );
}

export {
  Field,
  FieldRoot,
  FieldLabel,
  FieldDescription,
  FieldError,
  FieldControl,
  FieldGroup,
  FieldContent,
  FieldTitle,
  FieldSet,
  FieldLegend,
  FieldPrimitive,
  FieldsetPrimitive,
};
