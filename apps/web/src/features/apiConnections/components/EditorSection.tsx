import React from 'react';
import { DownOutlined } from '../../../shared/components/icons';
import styles from './ApiConnectionEditorDrawer.module.css';
import { Count } from '../../../shared/components/common/Count';
import { Fold } from '../../../shared/components/common/Fold';

export interface EditorSectionProps {
  title: React.ReactNode;
  /** How many entries the section holds; omitted, the head shows the title alone. */
  count?: number;
  /**
   * A one-line reading of the group, shown at the head's trailing end while it is closed; once
   * open, the body says it, so the head does not say it twice.
   */
  summary?: React.ReactNode;
  isOpen: boolean;
  onToggle: () => void;
  children: React.ReactNode;
}

/**
 * One collapsible group of the connection editor (keys, headers, models).
 *
 * The head is a real button carrying `aria-expanded`, so the three groups open from the keyboard
 * and a screen reader hears whether each is open - the clickable `div` it replaces offered neither.
 */
export function EditorSection({ title, count, summary, isOpen, onToggle, children }: EditorSectionProps) {
  return (
    <section className={styles['section']}>
      <button type="button" className={styles['section-head']} aria-expanded={isOpen} onClick={onToggle}>
        <span className={styles['section-title']}>
          <span>{title}</span>
          {count !== undefined && <Count className={styles['section-count']}>{count}</Count>}
        </span>
        <span className={styles['section-end']}>
          {!isOpen && summary}
          <span className={styles['section-chevron']} aria-hidden="true">
            <DownOutlined className={styles['chevron']} />
          </span>
        </span>
      </button>
      <Fold isOpen={isOpen} className={styles['section-body']}>{children}</Fold>
    </section>
  );
}
