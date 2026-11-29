import type { RankingCompleteOutcome } from '../../types/ranking';

/**
 * The GitHub authorization round trip for a ranking seat.
 *
 * The console opens GitHub in a window of its own, named so a second start reuses it. GitHub
 * answers the ranking service, which sends that window back to the console's return page; the
 * return page finishes the registration, tells the tab that started it over a broadcast channel,
 * and closes the window, so the reader is left where they began with the outcome in front of them.
 */

const WINDOW_NAME = 'omc-ranking-github';
const CHANNEL_NAME = 'omc-ranking-github';
const WINDOW_WIDTH = 560;
const WINDOW_HEIGHT = 720;

type RankingAuthorizationMessage =
  | { type: 'ranking-github-outcome'; id: string; outcome: RankingCompleteOutcome }
  | { type: 'ranking-github-received'; id: string };

/** How long the return page waits for the starting tab to take the outcome before it stays open. */
const RECEIPT_TIMEOUT_MS = 800;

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

/** Sends an open authorization window to GitHub, cut from this tab first so GitHub's pages cannot reach it. */
export function navigateAuthorizationWindow(target: Window, authorizeURL: string): void {
  try {
    target.opener = null;
    target.location.replace(authorizeURL);
  } catch {
    target.close();
  }
}

function openChannel(): BroadcastChannel | null {
  return typeof BroadcastChannel === 'undefined' ? null : new BroadcastChannel(CHANNEL_NAME);
}

/**
 * Tells the console tabs of this origin how the authorization ended. Resolves true once a tab that
 * was waiting on it has taken it, which is when the return window may close: with no such tab, the
 * outcome is only on the return page, so it stays.
 */
export function announceAuthorizationOutcome(outcome: RankingCompleteOutcome): Promise<boolean> {
  const channel = openChannel();
  if (!channel) return Promise.resolve(false);
  const id = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`;
  return new Promise((resolve) => {
    const finish = (isReceived: boolean) => {
      window.clearTimeout(timer);
      channel.close();
      resolve(isReceived);
    };
    const timer = window.setTimeout(() => finish(false), RECEIPT_TIMEOUT_MS);
    channel.onmessage = (event: MessageEvent<RankingAuthorizationMessage>) => {
      if (event.data?.type === 'ranking-github-received' && event.data.id === id) finish(true);
    };
    const message: RankingAuthorizationMessage = { type: 'ranking-github-outcome', id, outcome };
    channel.postMessage(message);
  });
}

/** Takes the return page's outcome while a tab waits on an authorization; returns the unsubscribe. */
export function subscribeAuthorizationOutcome(listener: (outcome: RankingCompleteOutcome) => void): () => void {
  const channel = openChannel();
  if (!channel) return () => undefined;
  channel.onmessage = (event: MessageEvent<RankingAuthorizationMessage>) => {
    const message = event.data;
    if (message?.type !== 'ranking-github-outcome') return;
    const receipt: RankingAuthorizationMessage = { type: 'ranking-github-received', id: message.id };
    channel.postMessage(receipt);
    listener(message.outcome);
  };
  return () => channel.close();
}
