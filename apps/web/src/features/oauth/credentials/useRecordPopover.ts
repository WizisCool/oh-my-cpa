import React from 'react';
import { useQuotaCapacityBlocked } from '../../quota/QuotaCapacityButton';

/** The open state of a popover on a credential's record: a page overlay taking the screen closes it. */
export function useRecordPopover(): { isOpen: boolean; onOpenChange: (isOpen: boolean) => void } {
  const isBlocked = useQuotaCapacityBlocked();
  const [isOpen, setIsOpen] = React.useState(false);
  React.useEffect(() => {
    if (isBlocked) setIsOpen(false);
  }, [isBlocked]);
  return { isOpen: isOpen && !isBlocked, onOpenChange: (next) => setIsOpen(next && !isBlocked) };
}
