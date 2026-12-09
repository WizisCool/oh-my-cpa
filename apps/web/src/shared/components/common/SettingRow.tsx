import React from 'react';
import { InfoHint } from './InfoHint';

/**
 * SettingRow is one labelled setting: name on the left, control on the right.
 *
 * Most settings name themselves and carry neither `hint` nor `description`. Put a specific
 * setting's optional explanation in `hint` (an `InfoHint` button beside the label) rather than
 * inline prose; reserve `description` for live state or values the reader scans directly (a
 * conversion rate, masked token, or item count). See docs/dev/design.md, Interface copy.
 */
export const SettingRow: React.FC<{
  label: React.ReactNode;
  /** On-demand explanation placed on an InfoHint icon button beside the label. */
  hint?: React.ReactNode;
  /** Optional explicit accessible name for the InfoHint button when `label` is not a plain string. */
  hintLabel?: string;
  /** Live state or secondary value rendered directly under the label. */
  description?: React.ReactNode;
  control: React.ReactNode;
  /** The control is a gallery wider than a control column (the palette cards): it takes the row's full width under the label. */
  isStacked?: boolean;
}> = ({
  label,
  hint,
  hintLabel,
  description,
  control,
  isStacked = false,
}) => (
  <div className={`settings-toggle-row${isStacked ? ' is-stacked' : ''}`}>
    <div className="settings-toggle-info">
      <div className="settings-toggle-title">
        {typeof label === 'string' || typeof label === 'number'
          ? <span className="glyph-label">{label}</span>
          : label}
        {hint && <InfoHint content={hint} label={hintLabel} target={typeof label === 'string' ? label : undefined} />}
      </div>
      {description && <div className="settings-toggle-desc">{description}</div>}
    </div>
    <div className="settings-toggle-control">{control}</div>
  </div>
);
