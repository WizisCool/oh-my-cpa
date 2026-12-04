export interface ToastSchedulerClock {
  now: () => number;
  setTimeout: (fn: () => void, ms: number) => ReturnType<typeof setTimeout>;
  clearTimeout: (handle: ReturnType<typeof setTimeout>) => void;
}

interface TimerEntry {
  remainingMs: number;
  startedAt: number | null;
  handle: ReturnType<typeof setTimeout> | null;
  onExpire: () => void;
}

const DEFAULT_CLOCK: ToastSchedulerClock = {
  now: () => Date.now(),
  setTimeout: (fn, ms) => globalThis.setTimeout(fn, ms),
  clearTimeout: (handle) => globalThis.clearTimeout(handle),
};

function defaultReadDocumentHidden(): boolean {
  return typeof document !== 'undefined' && document.visibilityState === 'hidden';
}

/**
 * Deterministic auto-dismiss scheduler for OMC toasts.
 *
 * Base UI's built-in `ToastStore` detaches its `window.focus` listener when the toast list empties
 * while leaving `isWindowFocused = false`, and can leave `hovering = true` after touch taps or
 * closing a hovered toast under a stationary cursor. Owning countdown timers here keeps pause state
 * scoped to live toast IDs and live `document.visibilityState`, so timers can never stall silently.
 */
export class ToastScheduler {
  private readonly clock: ToastSchedulerClock;
  private readonly readDocumentHidden: () => boolean;
  private readonly timers = new Map<string, TimerEntry>();
  private readonly activeIds = new Set<string>();
  private readonly hoveredIds = new Set<string>();
  private readonly swipingIds = new Set<string>();
  private readonly dedupeBySignature = new Map<string, string>();
  private readonly signatureById = new Map<string, string>();
  private isFocusPaused = false;
  private isDocumentHidden = false;
  private isFocusWithinViewport: (() => boolean) | null = null;

  constructor(
    clock: ToastSchedulerClock = DEFAULT_CLOCK,
    readDocumentHidden: () => boolean = defaultReadDocumentHidden,
  ) {
    this.clock = clock;
    this.readDocumentHidden = readDocumentHidden;
    this.isDocumentHidden = readDocumentHidden();
  }

  setFocusChecker(checker: (() => boolean) | null): void {
    this.isFocusWithinViewport = checker;
  }

  syncFocus(): void {
    if (!this.isFocusPaused) return;
    if (this.activeIds.size === 0 || (this.isFocusWithinViewport && !this.isFocusWithinViewport())) {
      this.isFocusPaused = false;
      this.reconcileTimers();
    }
  }

  get isPaused(): boolean {
    return this.hoveredIds.size > 0 || this.swipingIds.size > 0 || this.isFocusPaused || this.isDocumentHidden;
  }

  findActiveDedupeId(signature: string): string | undefined {
    const id = this.dedupeBySignature.get(signature);
    if (!id) return undefined;
    if (!this.activeIds.has(id)) {
      this.dedupeBySignature.delete(signature);
      this.signatureById.delete(id);
      return undefined;
    }
    return id;
  }

  register(id: string, durationMs: number, onExpire: () => void, dedupeSignature?: string): void {
    // Re-read tab visibility live on every toast creation so returning from a hidden tab while the
    // toast list was empty can never leave a stale hidden flag behind.
    this.isDocumentHidden = this.readDocumentHidden();
    this.activeIds.add(id);

    const prevSignature = this.signatureById.get(id);
    if (prevSignature && prevSignature !== dedupeSignature) {
      if (this.dedupeBySignature.get(prevSignature) === id) {
        this.dedupeBySignature.delete(prevSignature);
      }
      this.signatureById.delete(id);
    }
    if (dedupeSignature) {
      this.dedupeBySignature.set(dedupeSignature, id);
      this.signatureById.set(id, dedupeSignature);
    }

    this.clearTimerHandle(id);

    if (durationMs <= 0) {
      this.timers.delete(id);
      return;
    }

    const entry: TimerEntry = {
      remainingMs: durationMs,
      startedAt: null,
      handle: null,
      onExpire,
    };
    this.timers.set(id, entry);

    if (!this.isPaused) {
      this.startTimer(id, entry);
    }
  }

  handleClosed(id: string): void {
    this.clearTimerHandle(id);
    this.timers.delete(id);
    this.activeIds.delete(id);
    this.hoveredIds.delete(id);
    this.swipingIds.delete(id);

    const signature = this.signatureById.get(id);
    if (signature) {
      if (this.dedupeBySignature.get(signature) === id) {
        this.dedupeBySignature.delete(signature);
      }
      this.signatureById.delete(id);
    }

    if (this.activeIds.size === 0) {
      this.hoveredIds.clear();
      this.swipingIds.clear();
      this.isFocusPaused = false;
      return;
    }

    if (this.isFocusPaused && this.isFocusWithinViewport) {
      if (!this.isFocusWithinViewport()) {
        this.isFocusPaused = false;
      } else {
        // Base UI runs focus restoration immediately after `onClose`; re-check once that settles
        // so closing a focused toast cannot leave remaining toasts paused if focus left the viewport.
        queueMicrotask(() => this.syncFocus());
      }
    }

    this.reconcileTimers();
  }

  setHovered(id: string, isHovered: boolean): void {
    if (isHovered) {
      if (!this.activeIds.has(id)) return;
      this.hoveredIds.add(id);
    } else {
      this.hoveredIds.delete(id);
    }
    this.reconcileTimers();
  }

  setSwiping(id: string, isSwiping: boolean): void {
    if (isSwiping) {
      if (!this.activeIds.has(id)) return;
      this.swipingIds.add(id);
    } else {
      this.swipingIds.delete(id);
    }
    this.reconcileTimers();
  }

  setFocused(isFocused: boolean): void {
    this.isFocusPaused = isFocused && this.activeIds.size > 0;
    this.reconcileTimers();
  }

  setDocumentHidden(isHidden: boolean): void {
    this.isDocumentHidden = isHidden;
    this.reconcileTimers();
  }

  clear(): void {
    for (const id of [...this.timers.keys()]) {
      this.clearTimerHandle(id);
    }
    this.timers.clear();
    this.activeIds.clear();
    this.hoveredIds.clear();
    this.swipingIds.clear();
    this.dedupeBySignature.clear();
    this.signatureById.clear();
    this.isFocusPaused = false;
  }

  private clearTimerHandle(id: string): void {
    const entry = this.timers.get(id);
    if (entry?.handle !== null && entry?.handle !== undefined) {
      this.clock.clearTimeout(entry.handle);
      entry.handle = null;
    }
  }

  private startTimer(id: string, entry: TimerEntry): void {
    if (entry.handle !== null) return;
    entry.startedAt = this.clock.now();
    entry.handle = this.clock.setTimeout(() => {
      entry.handle = null;
      entry.startedAt = null;
      this.handleClosed(id);
      entry.onExpire();
    }, entry.remainingMs);
  }

  private reconcileTimers(): void {
    if (this.isPaused) {
      for (const entry of this.timers.values()) {
        if (entry.handle !== null) {
          this.clock.clearTimeout(entry.handle);
          entry.handle = null;
          if (entry.startedAt !== null) {
            const elapsed = Math.max(0, this.clock.now() - entry.startedAt);
            entry.remainingMs = Math.max(0, entry.remainingMs - elapsed);
            entry.startedAt = null;
          }
        }
      }
      return;
    }

    for (const [id, entry] of this.timers) {
      if (entry.handle === null) {
        this.startTimer(id, entry);
      }
    }
  }
}

export const omcToastScheduler = new ToastScheduler();
