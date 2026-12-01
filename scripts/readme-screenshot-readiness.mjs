/** Runs in Chromium: capture settled content only after transient feedback has left. */
export function hasReadmeScreenshotContent(selector) {
  const isVisible = (element) => Boolean(element && element.getClientRects().length > 0);
  const isLoading = [...document.querySelectorAll('.placeholder, .request-loading, [aria-busy="true"]')]
    .some(isVisible);
  // Keep waiting through exit motion: a mounted toast can still contribute screenshot pixels.
  const hasToast = Boolean(document.querySelector('.omc-toast'));
  return isVisible(document.querySelector(selector)) && !isLoading && !hasToast;
}

