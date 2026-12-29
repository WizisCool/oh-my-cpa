import React from 'react';
import { SectionHeading } from './SectionHeading';

export interface SettingsGroupProps {
  id?: string;
  /** Names the group. Absent where it is the only one under a heading that already does. */
  title?: React.ReactNode;
  /** What the caption and the rows cannot say, on demand beside the caption. */
  hint?: React.ReactNode;
  /** A control that belongs to the whole group, at the caption's trailing edge. */
  extra?: React.ReactNode;
  children: React.ReactNode;
  testId?: string;
}

/**
 * A group of settings: a caption on the page's ground and its rows in a single enclosure below it.
 * The caption names the group and the enclosure holds only settings, so nothing inside the card
 * competes with the rows. The rows share one box so a single edge shadow draws the card; drawn per
 * row, each row's drop would bleed across the seam into its neighbour.
 */
export function SettingsGroup({ id, title, hint, extra, children, testId }: SettingsGroupProps) {
  return (
    <section id={id} className="settings-section" data-testid={testId}>
      {title && <SectionHeading className="settings-section-head" title={title} hint={hint} extra={extra} />}
      <div className="settings-group">{children}</div>
    </section>
  );
}
