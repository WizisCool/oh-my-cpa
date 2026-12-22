import React from 'react';

/**
 * A key with its modifiers, such as `mod+k` or `/`. `mod` is Command on Apple hardware and Control
 * elsewhere, so one binding is the native one on both.
 */
export type Shortcut = string;

const APPLE_GLYPHS: Readonly<Record<string, string>> = { mod: '⌘', shift: '⇧', alt: '⌥' };
const OTHER_NAMES: Readonly<Record<string, string>> = { mod: 'Ctrl', shift: 'Shift', alt: 'Alt' };
const KEY_GLYPHS: Readonly<Record<string, string>> = { enter: '↵', escape: 'Esc', arrowup: '↑', arrowdown: '↓' };

export function isApplePlatform(): boolean {
  if (typeof navigator === 'undefined') return false;
  const platform = (navigator as Navigator & { userAgentData?: { platform?: string } }).userAgentData?.platform || navigator.platform || '';
  return /mac|iphone|ipad/i.test(platform);
}

/** The caps a shortcut is printed as, one per key. */
export function shortcutCaps(shortcut: Shortcut, isApple = isApplePlatform()): string[] {
  return shortcut.toLowerCase().split('+').map((key) => (
    (isApple ? APPLE_GLYPHS : OTHER_NAMES)[key] ?? KEY_GLYPHS[key] ?? key.toUpperCase()
  ));
}

export function matchesShortcut(event: KeyboardEvent | React.KeyboardEvent, shortcut: Shortcut, isApple = isApplePlatform()): boolean {
  const keys = shortcut.toLowerCase().split('+');
  const key = keys[keys.length - 1];
  // The other of the two is somebody else's: Control K deletes to the end of a line on a Mac.
  const [hasMod, hasOther] = isApple ? [event.metaKey, event.ctrlKey] : [event.ctrlKey, event.metaKey];
  // Shift is only asked for when the binding names it: `?` and `/` are shifted on some layouts.
  return event.key.toLowerCase() === key
    && hasMod === keys.includes('mod')
    && !hasOther
    && event.altKey === keys.includes('alt')
    && (!keys.includes('shift') || event.shiftKey);
}

/** Whether a key press belongs to what the reader is typing rather than to the console. */
export function isTypingTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  return target.isContentEditable
    || target.closest('input:not([type="checkbox"], [type="radio"], [type="button"]), textarea, select, [role="combobox"], [role="spinbutton"], [role="listbox"], [role="menu"], .monaco-editor') !== null;
}

const OVERLAY_SELECTOR = [
  'dialog-content', 'alert-dialog-content', 'sheet-content', 'popover-content', 'dropdown-menu-content',
].map((slot) => `[data-slot="${slot}"][data-open]`).join(', ');

/** Whether a dialog, drawer or menu is open, which then owns every key without a modifier. */
export function hasOpenOverlay(): boolean {
  return document.querySelector(OVERLAY_SELECTOR) !== null;
}

/**
 * Binds a key for as long as the component is mounted. A bare key acts only while nothing is being
 * typed and no overlay is open; one with a modifier acts anywhere. Composition keys never count.
 */
export function useShortcut(shortcut: Shortcut, onPress: (event: KeyboardEvent) => void, isEnabled = true): void {
  const latest = React.useRef(onPress);
  React.useLayoutEffect(() => { latest.current = onPress; });
  React.useEffect(() => {
    if (!isEnabled) return undefined;
    const isBare = !/mod|alt/.test(shortcut);
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || !matchesShortcut(event, shortcut)) return;
      if (isBare && (isTypingTarget(event.target) || hasOpenOverlay())) return;
      latest.current(event);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [shortcut, isEnabled]);
}
