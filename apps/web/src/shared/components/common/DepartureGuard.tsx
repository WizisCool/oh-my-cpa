import React from 'react';
import { useBlocker } from 'react-router-dom';
import { useT } from '../../i18n';
import { useConfirmModal } from '../feedback';

export interface DepartureGuardProps {
  /** Whether leaving now would lose something. */
  when: boolean;
  title: string;
  description: string;
  confirmLabel: string;
  /** Lets go of what the reader agreed to lose, before the page changes. */
  onLeave?: () => void;
  /** Told while the question is open, for a page that must keep the guard mounted until it is answered. */
  onBlockedChange?: (isBlocked: boolean) => void;
}

/**
 * Asks before another page takes the place of unsaved work. It draws nothing and only covers moves
 * inside the console; closing the tab is the browser's to ask about. Mount it only while there is
 * something to lose and its route is the one on screen, so a cached page never holds the router.
 */
export function DepartureGuard({ when, title, description, confirmLabel, onLeave, onBlockedChange }: DepartureGuardProps) {
  const t = useT();
  const modal = useConfirmModal();
  const hasAgreed = React.useRef(false);
  const blocker = useBlocker(({ currentLocation, nextLocation }) => (
    when && !hasAgreed.current && currentLocation.pathname !== nextLocation.pathname
  ));
  const isBlocked = blocker.state === 'blocked';
  React.useEffect(() => {
    onBlockedChange?.(isBlocked);
    return () => onBlockedChange?.(false);
  }, [isBlocked, onBlockedChange]);
  React.useEffect(() => {
    if (blocker.state !== 'blocked') return undefined;
    const confirmation = modal.confirm({
      title,
      content: description,
      okText: confirmLabel,
      cancelText: t('common.cancel'),
      onOk: () => {
        onLeave?.();
        hasAgreed.current = true;
        blocker.proceed();
      },
      onCancel: () => blocker.reset(),
    });
    return () => confirmation.destroy();
  }, [blocker, confirmLabel, description, modal, onLeave, t, title]);
  return null;
}
