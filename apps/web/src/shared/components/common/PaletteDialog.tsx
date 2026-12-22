import React from 'react';
import { Dialog, DialogContent, DialogTitle } from '@/shared/components/ui/dialog';
import styles from './PaletteDialog.module.css';

export interface PaletteDialogProps {
  open: boolean;
  onClose: () => void;
  /** Names the dialog for assistive technology; the field at its top says the same to the eye. */
  title: string;
  initialFocus: React.RefObject<HTMLElement | null>;
  /** Whether closing puts focus back where it was, asked as it closes. */
  shouldReturnFocus: () => boolean;
  children: React.ReactNode;
  'data-testid'?: string;
}

/** The frame of a palette: a field and its results, summoned over the page and gone with a choice. */
export function PaletteDialog({ open, onClose, title, initialFocus, shouldReturnFocus, children, 'data-testid': testId }: PaletteDialogProps) {
  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) onClose(); }}>
      <DialogContent
        className={styles.palette}
        viewportClassName={styles.viewport}
        backdropClassName={styles.backdrop}
        initialFocus={initialFocus}
        finalFocus={shouldReturnFocus}
        data-testid={testId}
      >
        <DialogTitle className="sr-only">{title}</DialogTitle>
        {children}
      </DialogContent>
    </Dialog>
  );
}
