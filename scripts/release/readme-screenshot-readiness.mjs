/**
 * Runs in Chromium: whether the page's own text stack can draw Han glyphs.
 *
 * `document.fonts.ready` only waits for web fonts. A host without a Han font still
 * paints replacement boxes, and those boxes would be baked into the picture. One Han
 * glyph is compared with an unassigned code point: without a covering font both are the
 * same `.notdef` box.
 */
export function hasHanGlyphs(sample = '请求记录与模型定价') {
  const canvas = document.createElement('canvas');
  canvas.width = 64;
  canvas.height = 64;
  const context = canvas.getContext('2d', { willReadFrequently: true });
  context.font = `32px ${getComputedStyle(document.body).fontFamily || 'sans-serif'}`;
  const raster = (glyph) => {
    context.clearRect(0, 0, canvas.width, canvas.height);
    context.fillText(glyph, 8, 44);
    return context.getImageData(0, 0, canvas.width, canvas.height).data.join();
  };
  const notdef = raster('\u{10FFFF}');
  return [...sample].every((glyph) => raster(glyph) !== notdef);
}

/** Runs in Chromium: capture settled content only after transient feedback has left. */
export function hasReadmeScreenshotContent(selector) {
  const isVisible = (element) => Boolean(element && element.getClientRects().length > 0);
  const isLoading = [...document.querySelectorAll('.placeholder, .request-loading, [aria-busy="true"]')]
    .some(isVisible);
  // Keep waiting through exit motion: a mounted toast can still contribute screenshot pixels.
  const hasToast = Boolean(document.querySelector('.omc-toast'));
  return isVisible(document.querySelector(selector)) && !isLoading && !hasToast;
}

