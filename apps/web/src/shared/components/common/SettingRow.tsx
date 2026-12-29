import React from 'react';
import { cn } from '@/shared/lib/utils';
import { InfoHint } from './InfoHint';

/** The room a control takes at the row's trailing edge, by what its value is. */
export type SettingControlWidth = 'fit' | 'short' | 'medium' | 'long';

export interface SettingRowProps {
  label: React.ReactNode;
  /** The control the name belongs to; the name is then its `<label>`. */
  controlId?: string;
  /** On-demand explanation placed on an InfoHint icon button beside the label. */
  hint?: React.ReactNode;
  /** Optional explicit accessible name for the InfoHint button when `label` is not a plain string. */
  hintLabel?: string;
  /** What follows the name on its line: the mark of an unsaved edit and its undo. */
  adornment?: React.ReactNode;
  /** Live state or secondary value rendered directly under the label. */
  description?: React.ReactNode;
  /** What the setting stands at where its control does not show it, set beside the control on the row's line. */
  value?: React.ReactNode;
  control: React.ReactNode;
  /** Sizes the control by its value, so controls of one kind line up down the page. */
  controlWidth?: SettingControlWidth;
  /** The control is wider than a control column: it takes the row's full width under the label. */
  isStacked?: boolean;
  /** Lands on the row, for a link that scrolls to this setting. */
  id?: string;
}

/**
 * SettingRow is one labelled setting: name on the left, control on the right. The console's own
 * settings and CPA's configuration draw every setting with it, so a setting is read and found the
 * same way wherever it is kept.
 *
 * Most settings name themselves and carry neither `hint` nor `description`. Put a specific
 * setting's optional explanation in `hint` (an `InfoHint` button beside the label) rather than
 * inline prose. A live reading goes in `value` on the row's own line, and `description` is for what
 * needs a line of its own under the name: a warning, a sentence of state. See docs/dev/design.md, Interface copy.
 */
export const SettingRow: React.FC<SettingRowProps> = ({
  label,
  controlId,
  hint,
  hintLabel,
  adornment,
  description,
  value,
  control,
  controlWidth,
  isStacked = false,
  id,
}) => {
  const isPlainLabel = typeof label === 'string' || typeof label === 'number';
  return (
    <div id={id} className={cn('setting-row', isStacked && 'is-stacked')}>
      <div className="setting-info">
        <div className="setting-title">
          {controlId
            ? <label htmlFor={controlId} className="glyph-label">{label}</label>
            : isPlainLabel ? <span className="glyph-label">{label}</span> : label}
          {hint && <InfoHint content={hint} label={hintLabel} target={typeof label === 'string' ? label : undefined} />}
          {adornment}
        </div>
        {description && <div className="setting-desc">{description}</div>}
      </div>
      {value && <div className="setting-value">{value}</div>}
      <div className={cn('setting-control', controlWidth && `is-${controlWidth}`)}>{control}</div>
    </div>
  );
};
