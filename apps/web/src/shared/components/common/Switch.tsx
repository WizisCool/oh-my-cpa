import React from 'react';
import { cn } from '@/shared/lib/utils';
import { SwitchPrimitive } from '@/shared/components/ui/switch';
import styles from './Switch.module.css';

export type SwitchSize = 'default' | 'small';

type BaseUIPreventableMouseEvent = React.MouseEvent<HTMLElement> & {
  preventBaseUIHandler?: () => void;
};

export interface SwitchProps
  extends Omit<
    React.ButtonHTMLAttributes<HTMLButtonElement>,
    'onChange' | 'type' | 'role' | 'children' | 'value' | 'title'
  > {
  'data-tip'?: string;
  checked?: boolean;
  defaultChecked?: boolean;
  onChange?: (checked: boolean, event: Event) => void;
  /** `small` is the row density: a list, a table cell or a toolbar. */
  size?: SwitchSize;
  /** A write for this switch is in flight: the state is held and the thumb reads as pending. */
  loading?: boolean;
  ref?: React.Ref<HTMLButtonElement>;
}

/**
 * The console's one on/off control.
 *
 * A round knob in a pill-shaped slot built on Base UI's Switch primitive with a native `<button>`.
 * It states its value by the side the knob is on as well as by the track's fill, so the reading
 * never rests on colour. Keeping the rendered root as a native button with `role="switch"` keeps a
 * wrapping `<label>`, `htmlFor`, Space/Enter and `HTMLButtonElement` refs working without extra wiring.
 */
export function Switch({
  checked,
  defaultChecked,
  onChange,
  size = 'default',
  loading = false,
  disabled = false,
  id,
  name,
  form,
  className,
  style,
  onClick,
  'aria-busy': ariaBusy,
  'aria-label': ariaLabel,
  'aria-labelledby': ariaLabelledBy,
  ref,
  ...attributes
}: SwitchProps) {
  const isDisabled = disabled || loading;

  const handleClick = (event: BaseUIPreventableMouseEvent) => {
    onClick?.(event as React.MouseEvent<HTMLButtonElement>);
    if (event.defaultPrevented) {
      event.preventBaseUIHandler?.();
    }
  };

  return (
    <SwitchPrimitive.Root
      nativeButton
      data-slot="switch"
      id={id}
      name={name}
      form={form}
      checked={checked}
      defaultChecked={defaultChecked}
      disabled={isDisabled}
      aria-busy={ariaBusy ?? (loading || undefined)}
      aria-label={ariaLabel}
      aria-labelledby={ariaLabelledBy}
      style={style}
      className={(state) =>
        cn(
          styles['switch'],
          size === 'small' && styles['is-small'],
          state.checked && styles['is-checked'],
          loading && styles['is-loading'],
          className,
        )
      }
      onClick={handleClick}
      onCheckedChange={(nextChecked, eventDetails) => onChange?.(nextChecked, eventDetails.event)}
      render={<button {...attributes} ref={ref} type="button" />}
    >
      <SwitchPrimitive.Thumb data-slot="switch-thumb" className={styles['thumb']} aria-hidden="true" />
    </SwitchPrimitive.Root>
  );
}
