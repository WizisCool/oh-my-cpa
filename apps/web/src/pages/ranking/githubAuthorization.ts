/**
 * The GitHub authorization popup for a ranking seat.
 *
 * The console opens the authorization flow in a named popup window on the reader's click, then
 * polls register/complete until the ranking service records GitHub's decision and closes the
 * popup automatically. Keeping the script-opened opener link intact is what allows browsers to
 * honor popup.close() after cross-origin navigation to GitHub and the ranking service's static
 * completion page; the backend pins authorize_url to the configured ranking service origin.
 */

const WINDOW_NAME = 'omc-ranking-github';
const WINDOW_WIDTH = 560;
const WINDOW_HEIGHT = 720;

/**
 * Opens the authorization window while the click that asked for it is still on the stack, so no
 * popup blocker counts it as unrequested; the address follows once the service has issued it.
 * Returns null when the browser refused the window anyway.
 */
export function openAuthorizationWindow(): Window | null {
  const left = Math.max(0, Math.round(window.screenX + (window.outerWidth - WINDOW_WIDTH) / 2));
  const top = Math.max(0, Math.round(window.screenY + (window.outerHeight - WINDOW_HEIGHT) / 2));
  const features = `popup,width=${WINDOW_WIDTH},height=${WINDOW_HEIGHT},left=${left},top=${top}`;
  try {
    return window.open('', WINDOW_NAME, features);
  } catch {
    return null;
  }
}

/** Sends an open authorization window to the ranking service's GitHub authorization URL. */
export function navigateAuthorizationWindow(target: Window, authorizeURL: string): void {
  try {
    target.location.replace(authorizeURL);
  } catch {
    closeAuthorizationWindow(target);
  }
}

/** Closes a script-opened authorization window once the registration attempt settles or aborts. */
export function closeAuthorizationWindow(target: Window | null | undefined): void {
  if (!target) return;
  try {
    if (!target.closed) target.close();
  } catch {
    // Closing a cross-origin popup is best-effort; Ranking's static page also guides closing it.
  }
}
