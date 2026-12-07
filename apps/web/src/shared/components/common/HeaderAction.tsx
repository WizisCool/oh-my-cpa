import React from 'react';
import { Button, type ButtonProps } from '@/shared/components/ui/button';
import { lineSlotChildren } from '@/shared/components/ui/line-slot';
import styles from './HeaderAction.module.css';
import { Tooltip } from './Tooltip';

interface HeaderActionProps extends Omit<ButtonProps, 'variant' | 'size' | 'title'> {
  label: string;
  tooltip?: string | false;
  tone?: 'default' | 'muted';
  isLabelFolded?: boolean;
}

export const HeaderAction = React.forwardRef<HTMLButtonElement | HTMLAnchorElement, HeaderActionProps>(
  ({ label: accessibleLabel, tooltip, tone = 'default', isLabelFolded = false, className, children, ...buttonProps }, ref) => {
    const hasLabel = children !== undefined && children !== null && children !== false;
    const classNames = [
      styles['action'],
      hasLabel && !isLabelFolded ? styles['labelled'] : '',
      hasLabel && isLabelFolded ? styles['folding'] : '',
      tone === 'muted' ? styles['muted'] : '',
      className,
    ].filter(Boolean).join(' ');
    // A word beside the action's glyph centres by its cap band; text inside a fragment (a mark and
    // a count spread through `<>`) is wrapped too, while a node the caller laid out keeps its box.
    // A folded label clips at its zero-width track, so it takes the descender room as well.
    const labelContent = lineSlotChildren(children, isLabelFolded ? 'glyph-label is-clipped' : 'glyph-label');
    const label = hasLabel ? <span className={styles['label']}>{labelContent}</span> : null;
    const button = (
      <Button ref={ref} variant="ghost" data-kubai-trigger="" className={classNames} aria-label={accessibleLabel} {...buttonProps}>
        {label && isLabelFolded ? <span className={styles['fold']}>{label}</span> : label}
      </Button>
    );
    return tooltip === false ? button : <Tooltip title={tooltip ?? accessibleLabel}>{button}</Tooltip>;
  },
);
HeaderAction.displayName = 'HeaderAction';
