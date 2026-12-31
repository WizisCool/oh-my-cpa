import React from 'react';
import { lineSlotChildren } from '@/shared/components/ui/line-slot';
import type { QuotaWindow } from '../../shared/types/quota';
import QuotaCapacityDialog from './QuotaCapacityDialog';
import styles from './QuotaPresentation.module.css';

export type OpenQuotaLedger = (authIndex: string, windowId?: string) => void;

interface QuotaCapacityScopeValue {
  onOpenLedger?: OpenQuotaLedger;
  isBlocked: boolean;
}

const QuotaCapacityScopeContext = React.createContext<QuotaCapacityScopeValue | null>(null);

/** Suppresses or dismisses row-level capacity dialogs while a page overlay is active. */
export function QuotaCapacityScope({ isBlocked, onOpenLedger, children }: React.PropsWithChildren<QuotaCapacityScopeValue>) {
  const value = React.useMemo(() => ({ isBlocked, onOpenLedger }), [isBlocked, onOpenLedger]);
  return <QuotaCapacityScopeContext.Provider value={value}>{children}</QuotaCapacityScopeContext.Provider>;
}

export function useOpenQuotaLedger() {
  return React.useContext(QuotaCapacityScopeContext)?.onOpenLedger;
}

/** Reports whether an ancestor page overlay currently suppresses capacity dialogs. */
export function useQuotaCapacityBlocked(): boolean {
  return Boolean(React.useContext(QuotaCapacityScopeContext)?.isBlocked);
}

/** The credential a window belongs to, as the details name it. */
export interface QuotaCapacityOwner {
  authIndex: string;
  credentialName: string;
  /** The credential's brand mark, drawn beside the details' title. */
  mark?: React.ReactNode;
  /** Verified active subscription billing-period identity covering now; absent when unavailable. */
  subscriptionPeriodKey?: string | null;
}

export interface QuotaCapacityButtonProps {
  owner: QuotaCapacityOwner;
  window: QuotaWindow;
  /** All windows of the credential or family, so the modal can switch between sibling periods (e.g. 5h ↔ weekly). */
  windows?: readonly QuotaWindow[];
  /** Replaces the inline text style, for a trigger that is a whole surface. */
  className?: string;
  /** False keeps an already-open dialog mounted without rendering a visible trigger. */
  hasTrigger?: boolean;
  children: React.ReactNode;
}

/** Opens recorded consumption and model-conditioned forecast details. */
export function QuotaCapacityButton({ owner, window, windows, className, hasTrigger = true, children }: QuotaCapacityButtonProps) {
  const isBlocked = useQuotaCapacityBlocked();
  const onOpenLedger = useOpenQuotaLedger();
  const [isOpen, setIsOpen] = React.useState(false);
  const [hasOpened, setHasOpened] = React.useState(false);

  React.useEffect(() => {
    if (isBlocked && isOpen) setIsOpen(false);
  }, [isBlocked, isOpen]);

  return (
    <>
      {hasTrigger && (
        <button
          type="button"
          className={className ?? styles['capacity-trigger']}
          aria-haspopup="dialog"
          // A row or reading around the estimate may answer clicks of its own.
          onClick={(event) => {
            event.stopPropagation();
            if (isBlocked) return;
            setHasOpened(true);
            setIsOpen(true);
          }}
        >
          {lineSlotChildren(children, 'glyph-label')}
        </button>
      )}
      {hasOpened && (
        <QuotaCapacityDialog
          open={isOpen && !isBlocked}
          onClose={() => setIsOpen(false)}
          onOpenLedger={onOpenLedger}
          owner={owner}
          window={window}
          windows={windows}
        />
      )}
    </>
  );
}
