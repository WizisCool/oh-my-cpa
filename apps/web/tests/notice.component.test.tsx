import { act, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { clearAllToasts, LoadFailure, Notice, Toaster, useToast } from '../src/shared/components/feedback/index';
import { I18nProvider } from '../src/shared/i18n/index';

describe('Notice', () => {
  beforeEach(() => { window.localStorage.setItem('omc-lang', 'en'); });

  it('names its tone as a status code above the headline and its detail', () => {
    render(<I18nProvider><Notice tone="warning" title="Plugins are off" description="Installed plugins do not run." /></I18nProvider>);
    const notice = screen.getByRole('alert');

    expect(notice.classList.contains('is-warning')).toBe(true);
    expect(notice.textContent).toBe('WARNINGPlugins are offInstalled plugins do not run.');
  });

  it('promotes a lone description to the headline', () => {
    render(<I18nProvider><Notice tone="info" description="Unsaved rules stay in this tab." /></I18nProvider>);

    expect(screen.getByRole('alert').querySelector('.omc-notice-title')?.textContent).toBe('Unsaved rules stay in this tab.');
    expect(screen.getByRole('alert').querySelector('.omc-notice-detail')).toBeNull();
  });

  it('offers a close control only when the condition may be put away', () => {
    const onClose = vi.fn();
    const { rerender } = render(<I18nProvider><Notice tone="error" title="Refused" /></I18nProvider>);
    expect(screen.queryByRole('button', { name: 'Close' })).toBeNull();

    rerender(<I18nProvider><Notice tone="error" title="Refused" onClose={onClose} /></I18nProvider>);
    fireEvent.click(screen.getByRole('button', { name: 'Close' }));

    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('carries a failed read with its reason and its retry', () => {
    const onRetry = vi.fn();
    render(<I18nProvider><LoadFailure title="Quota could not be read" error={new Error('upstream timed out')} onRetry={onRetry} /></I18nProvider>);
    const failure = screen.getByRole('alert');

    expect(failure.classList.contains('is-error')).toBe(true);
    expect(failure.textContent).toContain('upstream timed out');
    fireEvent.click(screen.getByRole('button', { name: /Retry/ }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });
});

describe('Toaster', () => {
  beforeEach(() => {
    window.localStorage.setItem('omc-lang', 'en');
    vi.useFakeTimers();
    clearAllToasts();
  });

  afterEach(() => {
    clearAllToasts();
    vi.useRealTimers();
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' });
  });

  function mountToaster() {
    let api!: ReturnType<typeof useToast>;
    function Harness() {
      api = useToast();
      return <Toaster />;
    }
    const view = render(<I18nProvider><Harness /></I18nProvider>);
    return { view, toast: api };
  }

  it('keeps its localized notifications region mounted when empty and uses compact vs rich layouts', () => {
    const { toast } = mountToaster();
    const region = screen.getByRole('region', { name: 'Notifications' });
    expect(region).toBeTruthy();

    act(() => {
      toast.success('Saved');
      toast.error('Sync failed', { detail: 'HTTP 502: upstream unavailable' });
    });

    const compact = screen.getByText('Saved').closest('[data-slot="toast"]');
    const rich = screen.getByText('Sync failed').closest('[data-slot="toast"]');
    expect(compact?.classList.contains('omc-toast-compact')).toBe(true);
    expect(rich?.classList.contains('omc-toast-rich')).toBe(true);
    expect(rich?.querySelector('.omc-toast-body')?.hasAttribute('data-base-ui-swipe-ignore')).toBe(true);
    expect(compact?.querySelector('button[aria-label="Close"]')).not.toBeNull();
  });

  it('auto-dismisses all four tones uniformly at 4s, extends action toasts to 6s, and keeps reports persistent', () => {
    const { toast } = mountToaster();

    act(() => {
      toast.success('Saved');
      toast.error('Failed');
    });

    act(() => { vi.advanceTimersByTime(3999); });
    expect(screen.queryByText('Saved')).not.toBeNull();
    expect(screen.queryByText('Failed')).not.toBeNull();

    act(() => { vi.advanceTimersByTime(1); });
    expect(screen.queryByText('Saved')).toBeNull();
    expect(screen.queryByText('Failed')).toBeNull();

    act(() => {
      toast.warning('Config changed', { actions: <button type="button">Reload</button> });
      toast.warning('Partial refresh', { items: [{ name: 'cred-a', reason: 'HTTP 401' }] });
    });

    act(() => { vi.advanceTimersByTime(4000); });
    expect(screen.queryByText('Config changed')).not.toBeNull();

    act(() => { vi.advanceTimersByTime(2000); });
    expect(screen.queryByText('Config changed')).toBeNull();
    expect(screen.queryByText('Partial refresh')).not.toBeNull();
  });

  it('never stalls after window blur or closing while hidden, and touch taps do not freeze auto-dismiss', () => {
    const { toast } = mountToaster();

    act(() => { toast.info('First notice'); });

    // Simulate switching away from the tab and window losing focus while a toast closes.
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' });
    act(() => {
      window.dispatchEvent(new Event('blur'));
      document.dispatchEvent(new Event('visibilitychange'));
      clearAllToasts();
    });

    // Return to visible tab without firing window.focus on a mounted toast.
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' });
    act(() => {
      document.dispatchEvent(new Event('visibilitychange'));
      toast.success('After return');
    });

    const toastEl = screen.getByText('After return').closest('[data-slot="toast"]') as HTMLElement;
    // Touch pointer enter must not permanently pause the countdown.
    act(() => {
      fireEvent.pointerEnter(toastEl, { pointerType: 'touch' });
    });

    act(() => { vi.advanceTimersByTime(4000); });
    expect(screen.queryByText('After return')).toBeNull();
  });

  it('pauses on mouse hover, resumes remaining toasts when the hovered toast closes, and coalesces rapid duplicates', () => {
    const { toast } = mountToaster();

    act(() => {
      toast.info('Alpha');
      toast.info('Beta');
    });

    const alphaEl = screen.getByText('Alpha').closest('[data-slot="toast"]') as HTMLElement;
    act(() => {
      vi.advanceTimersByTime(1000);
      fireEvent.pointerEnter(alphaEl, { pointerType: 'mouse' });
      vi.advanceTimersByTime(8000);
    });
    expect(screen.queryByText('Alpha')).not.toBeNull();
    expect(screen.queryByText('Beta')).not.toBeNull();

    // Closing the hovered toast immediately unpauses Beta (3s remaining).
    const closeAlpha = alphaEl.querySelector('button[aria-label="Close"]') as HTMLButtonElement;
    act(() => { fireEvent.click(closeAlpha); });
    expect(screen.queryByText('Alpha')).toBeNull();

    act(() => { vi.advanceTimersByTime(3000); });
    expect(screen.queryByText('Beta')).toBeNull();

    // Rapid unkeyed duplicates coalesce into a single toast and reset its 4s countdown.
    act(() => {
      toast.error('Network timeout');
      vi.advanceTimersByTime(2500);
      toast.error('Network timeout');
    });
    expect(screen.getAllByText('Network timeout')).toHaveLength(1);
    act(() => { vi.advanceTimersByTime(2000); });
    expect(screen.queryByText('Network timeout')).not.toBeNull();
    act(() => { vi.advanceTimersByTime(2000); });
    expect(screen.queryByText('Network timeout')).toBeNull();

    // Persistent diagnostics stay independent from plain toasts with the same text.
    act(() => {
      toast.error('Probe failed', { isPersistent: true });
      toast.error('Probe failed');
    });
    expect(screen.getAllByText('Probe failed')).toHaveLength(2);
    act(() => { vi.advanceTimersByTime(4000); });
    expect(screen.getAllByText('Probe failed')).toHaveLength(1);
  });

  it('keeps pause when keyboard focus hands off to the next toast, and resumes if DOM removal drops focus without blur', () => {
    const { toast } = mountToaster();

    // Case A: keyboard close hands focus to the remaining toast, which stays paused until blur.
    act(() => {
      toast.info('Focused toast A', { key: 'focused-a' });
      toast.info('Remaining toast A');
    });
    const focusedA = screen.getByText('Focused toast A').closest('[data-slot="toast"]') as HTMLElement;
    const closeBtnA = focusedA.querySelector('button[aria-label="Close"]') as HTMLButtonElement;
    const origMatchesA = closeBtnA.matches.bind(closeBtnA);
    closeBtnA.matches = (selector: string) => (selector === ':focus-visible' ? true : origMatchesA(selector));
    act(() => {
      closeBtnA.focus();
      fireEvent.focus(closeBtnA);
      vi.advanceTimersByTime(5000);
    });
    act(() => { toast.dismiss('focused-a'); });
    expect(screen.queryByText('Focused toast A')).toBeNull();
    const remainingA = screen.getByText('Remaining toast A').closest('[data-slot="toast"]') as HTMLElement;
    expect(document.activeElement).toBe(remainingA);
    act(() => { vi.advanceTimersByTime(5000); });
    expect(screen.queryByText('Remaining toast A')).not.toBeNull();
    act(() => { fireEvent.blur(remainingA, { relatedTarget: document.body }); });
    act(() => { vi.advanceTimersByTime(4000); });
    expect(screen.queryByText('Remaining toast A')).toBeNull();

    // Case B: focused element stays focused through onClose/onRemove (no focus handoff and no viewport blur),
    // then unmounts on React commit so activeElement drops to document.body; post-commit syncFocus resumes B.
    act(() => {
      toast.info('Focused toast B', { key: 'focused-b' });
      toast.info('Remaining toast B');
    });
    const focusedB = screen.getByText('Focused toast B').closest('[data-slot="toast"]') as HTMLElement;
    const remainingB = screen.getByText('Remaining toast B').closest('[data-slot="toast"]') as HTMLElement;
    const closeBtnB = focusedB.querySelector('button[aria-label="Close"]') as HTMLButtonElement;
    const origMatchesB = closeBtnB.matches.bind(closeBtnB);
    closeBtnB.matches = (selector: string) => (selector === ':focus-visible' ? true : origMatchesB(selector));
    const focusHandoffSpy = vi.spyOn(remainingB, 'focus').mockImplementation(() => {});
    act(() => {
      closeBtnB.focus();
      fireEvent.focus(closeBtnB);
      vi.advanceTimersByTime(5000);
    });
    act(() => { toast.dismiss('focused-b'); });
    focusHandoffSpy.mockRestore();
    expect(screen.queryByText('Focused toast B')).toBeNull();
    expect(document.activeElement).toBe(document.body);

    act(() => { vi.advanceTimersByTime(4000); });
    expect(screen.queryByText('Remaining toast B')).toBeNull();
  });

  it('caps visible stacked toasts at 3 and announces via ariaNotify when supported', () => {
    const ariaNotify = vi.fn();
    Object.defineProperty(document, 'ariaNotify', { configurable: true, value: ariaNotify });
    try {
      const { toast } = mountToaster();
      const region = screen.getByRole('region', { name: 'Notifications' });
      expect(region.getAttribute('aria-live')).toBe('off');

      act(() => {
        toast.info('One');
        toast.info('Two');
        toast.info('Three');
        toast.warning('Four', { actions: <button type="button">Inspect</button> });
      });

      expect(ariaNotify).toHaveBeenLastCalledWith('Four. Actions available', { priority: 'high' });
      const oneEl = screen.getByText('One').closest('[data-slot="toast"]');
      expect(oneEl?.hasAttribute('data-limited')).toBe(true);
    } finally {
      delete (document as unknown as Record<string, unknown>).ariaNotify;
    }
  });
});
