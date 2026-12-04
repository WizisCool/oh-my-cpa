import type React from 'react';

export type ToastTone = 'success' | 'info' | 'warning' | 'error';

/** One target of a batch action that did not succeed, and why. */
export interface ToastItem {
  name: string;
  reason?: string;
  /** The heading the target is listed under - failed, skipped. Items are grouped in the order
   * their groups first appear, so a caller lists what needs attention first. */
  group?: string;
  /** Summarises the group by reason instead of listing every target: what was never eligible is
   * context, and twenty-five of it must not push the two failures out of reach. */
  isGroupSummarised?: boolean;
}

export interface ToastOptions {
  /** A second line under the title: the reason, the hint, the next step. */
  detail?: React.ReactNode;
  /** A failure to describe as the detail when no `detail` is given. */
  error?: unknown;
  /** Per-target outcomes. A toast that carries them stays until it is closed: the reasons are the
   * point of it, and one that dismissed itself would take them away mid-read. */
  items?: ToastItem[];
  /** Buttons the outcome offers - view the result, retry the refused message. */
  actions?: React.ReactNode;
  /** A stable key replaces the previous toast with the same key rather than stacking a second. */
  key?: string;
  /** Keeps the toast until it is closed; implied by `items`. */
  isPersistent?: boolean;
  /** Overrides the tone's default lifetime, in seconds. */
  durationSeconds?: number;
  /** A stable hook for acceptance tests that must find this toast among others. */
  testId?: string;
}

/**
 * Unified auto-dismiss lifetime, in seconds. All four tones share one predictable 4-second rhythm
 * (aligned with modern operator consoles such as Vercel/Sonner and Material 3) so feedback never
 * vanishes before the eye reaches the top bar or lingers unevenly across tones. Hovering, focusing,
 * or hiding the tab pauses the remaining time.
 */
export const TOAST_DEFAULT_DURATION_SECONDS = 4;

export const TOAST_DURATION_SECONDS: Record<ToastTone, number> = {
  success: TOAST_DEFAULT_DURATION_SECONDS,
  info: TOAST_DEFAULT_DURATION_SECONDS,
  warning: TOAST_DEFAULT_DURATION_SECONDS,
  error: TOAST_DEFAULT_DURATION_SECONDS,
};

/**
 * A failure reason as a person reads it. Upstream refusals arrive as `... HTTP 502: {"error":"request
 * failed"}`; the JSON envelope is transport, and a reader wants the status and the sentence inside it.
 */
export function readableReason(reason: string): string {
  const match = /^(.*?HTTP \d{3})[:\s]*(\{[\s\S]*\})\s*$/.exec(reason.trim());
  if (!match) return reason;
  try {
    const body = JSON.parse(match[2]) as Record<string, unknown>;
    const nested = body.error && typeof body.error === 'object' ? (body.error as Record<string, unknown>).message : undefined;
    const sentence = [body.message, nested, body.error].find((value) => typeof value === 'string' && value.trim());
    return typeof sentence === 'string' ? `${match[1]}: ${sentence}` : match[1];
  } catch {
    return reason;
  }
}

/** Items grouped under their headings, in the order each heading first appears. */
export interface ToastItemGroup {
  group?: string;
  isSummarised: boolean;
  items: ToastItem[];
}

/** A summarised group's targets, one entry per distinct reason, in first-seen order. */
export function summariseToastItems(items: ToastItem[]): Array<{ reason?: string; names: string[] }> {
  const byReason: Array<{ reason?: string; names: string[] }> = [];
  for (const item of items) {
    const existing = byReason.find((entry) => entry.reason === item.reason);
    if (existing) existing.names.push(item.name);
    else byReason.push({ reason: item.reason, names: [item.name] });
  }
  return byReason;
}

export function groupToastItems(items: ToastItem[]): ToastItemGroup[] {
  const groups: ToastItemGroup[] = [];
  for (const item of items) {
    const existing = groups.find((entry) => entry.group === item.group);
    if (existing) existing.items.push(item);
    else groups.push({ group: item.group, isSummarised: Boolean(item.isGroupSummarised), items: [item] });
  }
  return groups;
}

/** A toast that offers an action is given long enough to reach it, whatever its tone. */
export const TOAST_ACTION_DURATION_SECONDS = 6;

export function toastDurationSeconds(tone: ToastTone, options: ToastOptions | undefined): number | false {
  if (options?.isPersistent || (options?.items?.length ?? 0) > 0) return false;
  if (options?.durationSeconds !== undefined) {
    return options.durationSeconds <= 0 ? false : options.durationSeconds;
  }
  return options?.actions ? Math.max(TOAST_DURATION_SECONDS[tone], TOAST_ACTION_DURATION_SECONDS) : TOAST_DURATION_SECONDS[tone];
}

/**
 * Coalesces rapid duplicate unkeyed plain-text toasts (for example double-clicking a failing action)
 * into the active toast rather than stacking identical banners. Rich toasts with items, actions,
 * custom nodes, explicit keys or test IDs stay independent.
 */
export function toastDedupeSignature(
  tone: ToastTone,
  title: React.ReactNode,
  detail: React.ReactNode,
  options: ToastOptions | undefined,
): string | undefined {
  if (
    options?.key ||
    options?.testId ||
    options?.actions ||
    options?.isPersistent ||
    options?.durationSeconds !== undefined ||
    (options?.items?.length ?? 0) > 0
  ) {
    return undefined;
  }
  if (typeof title !== 'string') return undefined;
  if (detail !== undefined && detail !== null && detail !== false && typeof detail !== 'string') {
    return undefined;
  }
  return `${tone}\u0000${title}\u0000${typeof detail === 'string' ? detail : ''}`;
}

/**
 * Plain visible text announced to assistive technology via `ariaNotify()`, excluding control names.
 * When the toast carries interactive actions beyond its close button, appends the localized cue.
 */
export function toastAnnouncementText(
  title: React.ReactNode,
  detail: React.ReactNode,
  hasActions: boolean,
  actionsAvailableLabel?: string,
): string {
  const parts: string[] = [];
  if (typeof title === 'string' || typeof title === 'number') {
    const trimmed = String(title).trim();
    if (trimmed) parts.push(trimmed);
  }
  if (typeof detail === 'string' || typeof detail === 'number') {
    const trimmed = String(detail).trim();
    if (trimmed) parts.push(trimmed);
  }
  if (hasActions && actionsAvailableLabel) {
    const trimmed = actionsAvailableLabel.trim();
    if (trimmed) parts.push(trimmed);
  }
  return parts.join('. ');
}
