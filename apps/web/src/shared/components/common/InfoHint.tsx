import React from 'react';
import { cn } from '@/shared/lib/utils';
import { InfoCircleOutlined } from '../icons';
import { useT } from '../../i18n';
import { Tooltip, type TooltipPlacement } from './Tooltip';
import styles from './InfoHint.module.css';

export interface InfoHintProps {
  /** Concise explanation shown on hover, keyboard focus, or touch tap. */
  content: React.ReactNode;
  icon?: React.ReactNode;
  /** Explicit accessible name for the trigger button. */
  label?: string;
  /** Subject name used to construct a localized accessible name when `label` is omitted. */
  target?: string;
  placement?: TooltipPlacement;
  className?: string;
}

/**
 * InfoHint places an on-demand explanation on a quiet icon button beside a specific setting label
 * instead of printing explanatory prose underneath it. Built on `Tooltip isTapReadable` so mouse,
 * keyboard focus, and touch tap all reach the same copy; see docs/dev/design.md, Interface copy.
 */
export const InfoHint: React.FC<InfoHintProps> = ({
  content,
  icon = <InfoCircleOutlined aria-hidden="true" />,
  label,
  target,
  placement = 'top',
  className,
}) => {
  const t = useT();
  if (content === undefined || content === null || content === false || content === '') {
    return null;
  }

  const ariaLabel = label ?? (target
    ? t('common.action_on', { action: t('common.info_hint'), target })
    : t('common.info_hint'));

  return (
    <Tooltip title={content} placement={placement} isTapReadable>
      <button
        type="button"
        className={cn(styles.trigger, className)}
        aria-label={ariaLabel}
      >
        {icon}
      </button>
    </Tooltip>
  );
};
