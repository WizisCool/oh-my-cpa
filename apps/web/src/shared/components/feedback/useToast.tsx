import React from 'react';
import { BaseToaster, omcToastManager } from '@/shared/components/ui/toast';
import { describeError } from '../../api/client';
import { useT } from '../../i18n';
import {
  groupToastItems,
  readableReason,
  summariseToastItems,
  toastAnnouncementText,
  toastDedupeSignature,
  toastDurationSeconds,
  type ToastOptions,
  type ToastTone,
} from './toastContent';
import { omcToastScheduler } from './toastScheduler';

export type { ToastItem, ToastItemGroup, ToastOptions, ToastTone } from './toastContent';

export interface Toast {
  success: (title: React.ReactNode, options?: ToastOptions) => void;
  info: (title: React.ReactNode, options?: ToastOptions) => void;
  warning: (title: React.ReactNode, options?: ToastOptions) => void;
  error: (title: React.ReactNode, options?: ToastOptions) => void;
  pending: (title: React.ReactNode, options?: Pick<ToastOptions, 'key'>) => () => void;
  dismiss: (key: string) => void;
}

interface DocumentWithAriaNotify extends Document {
  ariaNotify?: (announcement: string, options?: { priority?: 'normal' | 'high' }) => void;
}

let actionsAvailableAnnouncement = 'Actions available';

function supportsAriaNotify(): boolean {
  return typeof document !== 'undefined' && typeof (document as DocumentWithAriaNotify).ariaNotify === 'function';
}

function announceToast(
  tone: ToastTone,
  title: React.ReactNode,
  detail: React.ReactNode,
  hasActions: boolean,
): void {
  if (!supportsAriaNotify()) return;
  const text = toastAnnouncementText(title, detail, hasActions, actionsAvailableAnnouncement);
  if (!text) return;
  (document as DocumentWithAriaNotify).ariaNotify?.(text, {
    priority: tone === 'error' || tone === 'warning' ? 'high' : 'normal',
  });
}

export function clearAllToasts(): void {
  omcToastScheduler.clear();
  omcToastManager.close();
}

function resolveDetailText(options: ToastOptions | undefined): React.ReactNode {
  if (!options) return undefined;
  return (
    options.detail ??
    (options.error === undefined ? undefined : readableReason(describeError(options.error)) || undefined)
  );
}

export function toastDetail(options: ToastOptions | undefined): React.ReactNode {
  if (!options) return undefined;
  const detail = resolveDetailText(options);
  const items = options.items ?? [];
  if (items.length === 0) return detail;
  return (
    <>
      {detail && <div className="omc-toast-detail">{detail}</div>}
      <div className="omc-toast-report">
        {groupToastItems(items).map((entry, groupIndex) => (
          <section key={entry.group ?? `group-${groupIndex}`} className="omc-toast-group">
            {entry.group && (
              <div className="omc-toast-group-head">
                <span>{entry.group}</span>
                <span className="omc-toast-group-count">{entry.items.length}</span>
              </div>
            )}
            <ul className="omc-toast-items">
              {entry.isSummarised
                ? summariseToastItems(entry.items).map((summary) => (
                    <li key={summary.reason ?? ''}>
                      <div className="omc-toast-item-reason-head">
                        {summary.reason && readableReason(summary.reason)}
                        <span className="omc-toast-group-count">{summary.names.length}</span>
                      </div>
                      <div className="omc-toast-item-names" data-tip={summary.names.join('\n')}>
                        {summary.names.join(', ')}
                      </div>
                    </li>
                  ))
                : entry.items.map((item, index) => (
                    <li key={`${item.name}-${index}`}>
                      <div className="omc-toast-item-name">{item.name}</div>
                      {item.reason && <div className="omc-toast-item-reason">{readableReason(item.reason)}</div>}
                    </li>
                  ))}
            </ul>
          </section>
        ))}
      </div>
    </>
  );
}

function openToneToast(tone: ToastTone, title: React.ReactNode, options?: ToastOptions) {
  const seconds = toastDurationSeconds(tone, options);
  const durationMs = seconds === false || seconds <= 0 ? 0 : seconds * 1000;
  const rawDetail = resolveDetailText(options);
  const body = toastDetail(options);
  const signature = toastDedupeSignature(tone, title, rawDetail, options);
  const dedupedId = signature ? omcToastScheduler.findActiveDedupeId(signature) : undefined;
  const requestedId = options?.key ?? dedupedId;

  let resolvedId = requestedId ?? '';
  resolvedId = omcToastManager.add({
    id: requestedId,
    type: tone,
    timeout: 0,
    priority: 'low',
    onClose: () => {
      if (resolvedId) omcToastScheduler.handleClosed(resolvedId);
    },
    onRemove: () => {
      omcToastScheduler.syncFocus();
    },
    data: {
      headline: title,
      body,
      actions: options?.actions,
      closable: true,
      isPersistent: durationMs === 0,
      testId: options?.testId,
    },
  });

  omcToastScheduler.register(
    resolvedId,
    durationMs,
    () => {
      omcToastManager.close(resolvedId);
    },
    signature,
  );

  announceToast(tone, title, rawDetail, Boolean(options?.actions));
}

const SHARED_TOAST: Toast = {
  success: (title, options) => openToneToast('success', title, options),
  info: (title, options) => openToneToast('info', title, options),
  warning: (title, options) => openToneToast('warning', title, options),
  error: (title, options) => openToneToast('error', title, options),
  pending: (title, options) => {
    let resolvedId = options?.key ?? '';
    resolvedId = omcToastManager.add({
      id: options?.key,
      type: 'pending',
      timeout: 0,
      priority: 'low',
      onClose: () => {
        if (resolvedId) omcToastScheduler.handleClosed(resolvedId);
      },
      onRemove: () => {
        omcToastScheduler.syncFocus();
      },
      data: {
        headline: title,
        closable: false,
        isPersistent: true,
      },
    });
    omcToastScheduler.register(resolvedId, 0, () => {
      omcToastManager.close(resolvedId);
    });
    return () => {
      omcToastScheduler.handleClosed(resolvedId);
      omcToastManager.close(resolvedId);
    };
  },
  dismiss: (key) => {
    omcToastScheduler.handleClosed(key);
    omcToastManager.close(key);
  },
};

export function useToast(): Toast {
  return SHARED_TOAST;
}

export function Toaster() {
  const t = useT();
  const actionsLabel = t('toast.actions_available');
  const hasAriaNotify = supportsAriaNotify();
  const viewportRef = React.useRef<HTMLDivElement | null>(null);

  React.useEffect(() => {
    actionsAvailableAnnouncement = actionsLabel;
  }, [actionsLabel]);

  React.useEffect(() => {
    if (typeof document === 'undefined') return undefined;
    omcToastScheduler.setFocusChecker(() => {
      const viewport = viewportRef.current;
      const active = document.activeElement;
      return Boolean(viewport && active && viewport.contains(active));
    });
    const syncVisibility = () => {
      omcToastScheduler.setDocumentHidden(document.visibilityState === 'hidden');
    };
    syncVisibility();
    document.addEventListener('visibilitychange', syncVisibility);
    return () => {
      omcToastScheduler.setFocusChecker(null);
      document.removeEventListener('visibilitychange', syncVisibility);
    };
  }, []);

  const handleHoverChange = React.useCallback((id: string, isHovered: boolean) => {
    omcToastScheduler.setHovered(id, isHovered);
  }, []);

  const handleSwipeChange = React.useCallback((id: string, isSwiping: boolean) => {
    omcToastScheduler.setSwiping(id, isSwiping);
  }, []);

  const handleViewportFocusChange = React.useCallback((isFocused: boolean) => {
    omcToastScheduler.setFocused(isFocused);
  }, []);

  const handleToastListCommit = React.useCallback(() => {
    omcToastScheduler.syncFocus();
  }, []);

  return (
    <BaseToaster
      closeLabel={t('common.close')}
      regionLabel={t('toast.region_label')}
      useAriaNotify={hasAriaNotify}
      viewportRef={viewportRef}
      onToastHoverChange={handleHoverChange}
      onToastSwipeChange={handleSwipeChange}
      onViewportFocusChange={handleViewportFocusChange}
      onToastListCommit={handleToastListCommit}
    />
  );
}
