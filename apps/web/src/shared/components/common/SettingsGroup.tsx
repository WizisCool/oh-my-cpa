import React from 'react';
import { SectionHeading } from './SectionHeading';

export interface SettingsGroupProps {
  id?: string;
  title: React.ReactNode;
  /** One line of orientation for the group as a whole, never a list of what its rows already say. */
  description?: React.ReactNode;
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
export function SettingsGroup({ id, title, description, extra, children, testId }: SettingsGroupProps) {
  return (
    <section id={id} className="settings-section" data-testid={testId}>
      <SectionHeading className="settings-section-head" title={title} description={description} extra={extra} />
      <div className="settings-group">{children}</div>
    </section>
  );
}
