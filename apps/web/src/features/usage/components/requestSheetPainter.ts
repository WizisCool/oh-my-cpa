import type { MarkArtwork } from '../../../shared/types/brandMark';
import { mixOklab, mixOklch, mixSrgb, oklchLightness } from '../../../shared/theme/colorMath';
import type { TwoStopMix } from '../../../shared/theme/twoStopMix';
import { brandDataUri, brandDrawing } from '../../../shared/assets/brand/markup';
import { STATUS_INK_SHARE, type ThemePalette } from '../../../shared/theme/palette';
import { exportPixelRatio } from './requestSelection';
import { RADIUS } from '../../../shared/theme/radius';
import type { TokenSegmentKey } from '../../../shared/types/requestDetailSummary';
import {
  SHEET_LINE_HEIGHT,
  type RequestSheet,
  type SheetCell,
  type SheetColumn,
  type SheetGlyph,
  type SheetMark,
  type SheetSegment,
  type SheetTone,
} from './requestSheetModel';

/**
 * Splits a token bar across `parts` matching CSS flex (`flex-basis: 0; min-width: 2px; gap: 1px`):
 * distribute available width proportionally, freeze only parts that fall below `minPart`, and
 * redistribute the remainder among the unfrozen parts.
 */
export function tokenBarSegmentWidths(
  parts: readonly { value: number }[],
  width: number,
  gap = 1,
  minPart = 2,
): number[] {
  const count = parts.length;
  if (count === 0) return [];
  const available = Math.max(0, width - gap * (count - 1));
  const widths = new Array<number>(count).fill(0);
  const frozen = new Array<boolean>(count).fill(false);
  let remaining = available;

  for (let pass = 0; pass < count; pass += 1) {
    let flexSum = 0;
    for (let i = 0; i < count; i += 1) {
      if (!frozen[i]) flexSum += parts[i].value;
    }
    if (flexSum <= 0) break;
    let newlyFrozen = false;
    for (let i = 0; i < count; i += 1) {
      if (frozen[i]) continue;
      const share = (remaining * parts[i].value) / flexSum;
      if (share < minPart) {
        widths[i] = minPart;
        frozen[i] = true;
        remaining = Math.max(0, remaining - minPart);
        newlyFrozen = true;
      }
    }
    if (!newlyFrozen) {
      for (let i = 0; i < count; i += 1) {
        if (!frozen[i]) widths[i] = (remaining * parts[i].value) / flexSum;
      }
      break;
    }
  }
  return widths;
}

/**
 * Draws a request sheet on a canvas.
 *
 * Drawn rather than captured from the page: a capture has to clone every
 * element of every row and compute its style, which for a hundred rows is
 * several thousand nodes on the main thread and long enough to hang the tab.
 * Drawing the same hundred rows is a few thousand text calls.
 */

const BRAND_BAND_HEIGHT = 52;
const BRAND_HEIGHT = 18;
const HEADER_HEIGHT = 40;
const PAD_INLINE = 12;
const SEGMENT_GAP = 6;
const GLYPH_GAP = 3;
const GLYPH_SIZE = 12;
/** The reasoning count's bulb is the list's `text-caption` glyph. */
const SMALL_GLYPH_SIZE = 10;
const GLYPH_BOX = 20;
/** The list's washes: a neutral mark is a wash of the ink, a hued one a tint of its hue. */
const INK_WASH = 0.06;
const HUE_TINT = 0.12;
/**
 * The stroke paths of the glyphs the list draws as icons, on Lucide's 24-unit
 * grid: `RadioOff` for a non-streaming response, `Cable` for a WebSocket one, `ArrowLeftRight` for a
 * substituted model, `ChevronRight` for a routed one, `Lightbulb` for reasoning tokens, `Zap` for the fast lane
 * and `Box` for a model with no maker's mark - the ones `shared/components/icons`
 * gives the row.
 */
const GLYPH_PATHS: Record<SheetGlyph, readonly string[]> = {
  non_stream: [
    'M13.414 13.414a2 2 0 1 1-2.828-2.828',
    'M16.247 7.761a6 6 0 0 1 1.744 4.572',
    'M19.075 4.933a10 10 0 0 1 2.234 10.72',
    'm2 2 20 20',
    'M4.925 19.067a10 10 0 0 1 0-14.134',
    'M7.753 16.239a6 6 0 0 1 0-8.478',
  ],
  websocket: [
    'M17 19a1 1 0 0 1-1-1v-2a2 2 0 0 1 2-2h2a2 2 0 0 1 2 2v2a1 1 0 0 1-1 1z',
    'M17 21v-2',
    'M19 14V6.5a1 1 0 0 0-7 0v11a1 1 0 0 1-7 0V10',
    'M21 21v-2',
    'M3 5V3',
    'M4 10a2 2 0 0 1-2-2V6a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2a2 2 0 0 1-2 2z',
    'M7 5V3',
  ],
  substituted: ['M8 3 4 7l4 4', 'M4 7h16', 'm16 21 4-4-4-4', 'M20 17H4'],
  routed: ['m9 18 6-6-6-6'],
  reasoning: [
    'M15 14c.2-1 .7-1.7 1.5-2.5 1-.9 1.5-2.2 1.5-3.5A6 6 0 0 0 6 8c0 1 .2 2.2 1.5 3.5.7.7 1.3 1.5 1.5 2.5',
    'M9 18h6',
    'M10 22h4',
  ],
  model: [
    'M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z',
    'm3.3 7 8.7 5 8.7-5',
    'M12 22V12',
  ],
  fast: ['M4 14a1 1 0 0 1-.78-1.63l9.9-10.2a.5.5 0 0 1 .86.46l-1.92 6.02A1 1 0 0 0 13 10h7a1 1 0 0 1 .78 1.63l-9.9 10.2a.5.5 0 0 1-.86-.46l1.92-6.02A1 1 0 0 0 11 14z'],
};
const MARK_BOX = 28;
const MARK_SIZE = 20;
const MARK_GAP = 10;
/** A model's mark sits in its line at the size the list draws it. */
const INLINE_MARK_SIZE = 16;
const MASK_WIDTH = 96;
const MASK_HEIGHT = 10;

export interface SheetStyle {
  palette: ThemePalette;
  fontSans: string;
  fontMono: string;
}

/** Ordered artwork candidates; an empty list leaves the painter’s neutral placeholder. */
export type MarkResolver = (mark: SheetMark) => readonly MarkArtwork[];

const toneColor = (palette: ThemePalette, tone: SheetTone): string =>
  ({
    fg: palette.fg,
    fg2: palette.fg2,
    muted: palette.muted,
    meta: palette.meta,
    accent: palette.accent,
    success: palette.success,
    danger: palette.danger,
    warn: palette.warn,
  })[tone];

/**
 * The duration ramp's colour for one reading.
 *
 * The list asks CSS for this mix; a canvas has no `color-mix`, so this is the one place the
 * console computes a stop-to-stop blend itself. Both stops are the palette's own tokens and the
 * whole sweep has been held to the text floor (`palette.ts`), so a reading is legible at any
 * position on the ramp - which is what a picture of a hundred rows depends on.
 */
const durationColor = (palette: ThemePalette, mix: TwoStopMix): string =>
  mixOklch(palette.timingGreen, palette.timingOrange, 1 - Number.parseFloat(mix.fromShare) / 100);

/**
 * Loads an image without tainting the canvas it will be drawn on.
 *
 * The bytes are fetched and wrapped in a same-origin object URL, because one
 * cross-origin logo drawn directly would make the whole canvas unreadable and
 * the export would fail at the last step. A mark that cannot be fetched is left
 * out, and its row is drawn with the neutral box.
 */
async function loadImage(url: string): Promise<HTMLImageElement | null> {
  let objectUrl = '';
  try {
    let source = url;
    if (!url.startsWith('data:')) {
      const response = await fetch(url);
      if (!response.ok) return null;
      objectUrl = URL.createObjectURL(await response.blob());
      source = objectUrl;
    }
    const image = new Image();
    image.decoding = 'async';
    image.src = source;
    await image.decode();
    return image;
  } catch {
    return null;
  } finally {
    // The decoded bitmap outlives the URL it was read from.
    if (objectUrl) URL.revokeObjectURL(objectUrl);
  }
}

/** A monochrome mark is a silhouette; it is filled with the theme's foreground, as the list draws it. */
function tintMark(image: HTMLImageElement, color: string, size: number, ratio: number): HTMLCanvasElement {
  const tinted = document.createElement('canvas');
  tinted.width = tinted.height = Math.ceil(size * ratio);
  const context = tinted.getContext('2d')!;
  context.drawImage(image, 0, 0, tinted.width, tinted.height);
  context.globalCompositeOperation = 'source-in';
  context.fillStyle = color;
  context.fillRect(0, 0, tinted.width, tinted.height);
  return tinted;
}

/** Images already decoded, so toggling a redaction redraws without fetching anything again. */
export type SheetImageCache = Map<string, Promise<HTMLImageElement | null>>;

export function sheetHeight(sheet: RequestSheet): number {
  return BRAND_BAND_HEIGHT + HEADER_HEIGHT + sheet.rows.reduce((sum, row) => sum + row.height, 0);
}

/**
 * paintRequestSheet draws the sheet and resolves once every mark is on it.
 *
 * `isCurrent` is asked after each wait: a redaction toggled while the marks of
 * an older sheet were loading must not have that older sheet painted over it.
 */
export async function paintRequestSheet(
  canvas: HTMLCanvasElement,
  sheet: RequestSheet,
  style: SheetStyle,
  resolveMark: MarkResolver,
  images: SheetImageCache,
  isCurrent: () => boolean,
): Promise<void> {
  const { palette } = style;
  const load = (url: string) => {
    let pending = images.get(url);
    if (!pending) {
      pending = loadImage(url);
      images.set(url, pending);
      // A failed fetch is forgotten, so the next export asks again instead of
      // drawing the neutral box for the rest of the page's life.
      void pending.then((image) => {
        if (!image && images.get(url) === pending) images.delete(url);
      });
    }
    return pending;
  };

  const brandUrl = brandDataUri('wordmark', { ink: palette.fg, accent: palette.accent });
  const marks = new Map<string, { url: string; isMono: boolean }>();
  for (const row of sheet.rows) {
    for (const cell of Object.values(row.cells)) {
      const cellMarks = [cell.mark, ...cell.lines.flat().map((segment) => (segment.kind === 'mark' ? segment.mark : undefined))];
      for (const mark of cellMarks) {
        for (const artwork of mark ? resolveMark(mark) : []) marks.set(artwork.url, artwork);
      }
    }
  }
  const pendingMarks = new Map([...marks.keys()].map((url) => [url, load(url)]));
  const [brand] = await Promise.all([load(brandUrl), ...pendingMarks.values(), document.fonts.ready]);
  const loaded = new Map<string, HTMLImageElement | null>();
  for (const [url, pending] of pendingMarks) loaded.set(url, await pending);
  if (!isCurrent()) return;

  const height = sheetHeight(sheet);
  const ratio = exportPixelRatio(sheet.width, height);
  canvas.width = Math.round(sheet.width * ratio);
  canvas.height = Math.round(height * ratio);
  const context = canvas.getContext('2d')!;
  context.setTransform(ratio, 0, 0, ratio, 0, 0);
  context.textBaseline = 'middle';

  const font = (size: number, weight: number, isMono = false) =>
    `${weight} ${size}px ${isMono ? style.fontMono : style.fontSans}`;
  const tinted = new Map<string, HTMLCanvasElement>();
  /** The mark's artwork at a size, a silhouette filled with the ink; null when it could not be loaded. */
  const markSource = (mark: SheetMark, size: number): CanvasImageSource | null => {
    const artwork = resolveMark(mark).find((candidate) => loaded.get(candidate.url));
    const image = artwork ? loaded.get(artwork.url) : null;
    if (!artwork || !image) return null;
    if (!artwork.isMono) return image;
    const key = `${artwork.url}@${size}`;
    let source = tinted.get(key);
    if (!source) {
      source = tintMark(image, palette.fg, size, ratio);
      tinted.set(key, source);
    }
    return source;
  };
  const wash = (color: string, alpha: number, x: number, y: number, width: number, boxHeight: number, radius: number) => {
    context.fillStyle = color;
    context.globalAlpha = alpha;
    fillRound(x, y, width, boxHeight, radius);
    context.globalAlpha = 1;
  };
  const glyphSize = (glyph: SheetGlyph) => (glyph === 'reasoning' ? SMALL_GLYPH_SIZE : GLYPH_SIZE);
  const isNeutral = (tone: SheetTone) => tone === 'fg' || tone === 'fg2' || tone === 'muted' || tone === 'meta';

  const fillRound = (x: number, y: number, width: number, boxHeight: number, radius: number) => {
    context.beginPath();
    context.roundRect(x, y, width, boxHeight, radius);
    context.fill();
  };

  /** The longest prefix that fits, closed with an ellipsis, as `text-overflow` would leave it. */
  const fit = (value: string, maxWidth: number): string => {
    if (context.measureText(value).width <= maxWidth) return value;
    let low = 0;
    let high = value.length;
    while (low < high) {
      const middle = Math.ceil((low + high) / 2);
      if (context.measureText(`${value.slice(0, middle)}…`).width <= maxWidth) low = middle;
      else high = middle - 1;
    }
    return low > 0 ? `${value.slice(0, low)}…` : '';
  };

  // An effort tag is the list's `text-caption` badge; OAuth and preflight are its smaller `text-caption` ones.
  const tagSize = (segment: Extract<SheetSegment, { kind: 'tag' }>) => (segment.effortStep !== undefined ? 11 : 10);
  const segmentFont = (segment: SheetSegment): string =>
    segment.kind === 'text' || segment.kind === 'duration'
      ? font(segment.size, segment.weight, segment.kind === 'text' && segment.isMono)
      : segment.kind === 'tag'
        ? font(tagSize(segment), 500)
        : segment.kind === 'dot' && segment.cacheRate !== undefined
          ? font(13, 500)
          : font(12, 500);

  const segmentWidth = (segment: SheetSegment, available: number): number => {
    if (segment.kind === 'token_bar') return available;
    if (segment.kind === 'mask') return Math.min(MASK_WIDTH, available);
    if (segment.kind === 'glyph') return segment.isBoxed ? GLYPH_BOX : glyphSize(segment.glyph);
    if (segment.kind === 'mark') return INLINE_MARK_SIZE;
    context.font = segmentFont(segment);
    const textWidth = context.measureText(segment.text).width;
    if (segment.kind === 'tag') return textWidth + 14;
    if (segment.kind === 'dot') return textWidth + 12 + (segment.isWashed ? 16 : 0);
    return textWidth;
  };

  const dotColor = (segment: Extract<SheetSegment, { kind: 'dot' }>): string => {
    if (segment.cacheRate === undefined) return toneColor(palette, segment.tone);
    // The same OKLCH mix the list's badge asks CSS for. An engine that cannot
    // parse it keeps the green end it was given first.
    context.fillStyle = palette.cacheRateGreen;
    const share = Math.min(100, Math.max(0, 100 - segment.cacheRate));
    context.fillStyle = `color-mix(in oklch, ${palette.cacheRateYellow} ${share}%, ${palette.cacheRateGreen})`;
    return String(context.fillStyle);
  };

  const statusInk = (hue: string): string => {
    const share = oklchLightness(palette.bg) < 0.5 ? STATUS_INK_SHARE.dark : STATUS_INK_SHARE.light;
    return mixSrgb(hue, palette.fg, (100 - share) / 100);
  };

  // The list's token colours (`--token-seg-*` in RequestList.css): input and output in two series
  // hues, the part inside each a step toward the light end of the mode in OKLab.
  const tokenPale = oklchLightness(palette.bg) < 0.5 ? palette.fg : palette.bg;
  const tokenColors: Record<TokenSegmentKey, string> = {
    cache_read: mixOklab(palette.series[0], tokenPale, 0.5),
    input: palette.series[0],
    reasoning: mixOklab(palette.series[2], tokenPale, 0.5),
    output: palette.series[2],
  };

  const drawSegment = (segment: SheetSegment, x: number, centreY: number, width: number) => {
    if (segment.kind === 'token_bar') {
      // The list's 3px bar at half strength: a 1px gap between parts, and a part however small keeps 2px.
      const partWidths = tokenBarSegmentWidths(segment.parts, width);
      context.save();
      context.globalAlpha = 0.5;
      context.beginPath();
      context.roundRect(x, centreY - 1.5, width, 3, RADIUS.xs);
      context.clip();
      let left = x;
      segment.parts.forEach((part, index) => {
        const partWidth = partWidths[index] ?? 0;
        context.fillStyle = tokenColors[part.key];
        context.fillRect(left, centreY - 1.5, partWidth, 3);
        left += partWidth + 1;
      });
      context.restore();
      return;
    }
    if (segment.kind === 'mask') {
      wash(palette.fg, 0.2, x, centreY - MASK_HEIGHT / 2, width, MASK_HEIGHT, 2);
      return;
    }
    if (segment.kind === 'mark') {
      const source = markSource(segment.mark, INLINE_MARK_SIZE);
      if (source) context.drawImage(source, x, centreY - INLINE_MARK_SIZE / 2, INLINE_MARK_SIZE, INLINE_MARK_SIZE);
      return;
    }
    if (segment.kind === 'glyph') {
      const color = toneColor(palette, segment.tone);
      if (segment.isBoxed) {
        wash(
          isNeutral(segment.tone) ? palette.fg : color,
          isNeutral(segment.tone) ? INK_WASH : HUE_TINT,
          x, centreY - GLYPH_BOX / 2, GLYPH_BOX, GLYPH_BOX, RADIUS.sm,
        );
      }
      const size = glyphSize(segment.glyph);
      const scale = size / 24;
      context.save();
      // The list draws its stand-in for a missing mark faded, so it reads as an absence.
      if (segment.glyph === 'model') context.globalAlpha = 0.7;
      context.translate(x + (width - size) / 2, centreY - size / 2);
      context.scale(scale, scale);
      context.strokeStyle = color;
      context.lineWidth = segment.glyph === 'model' ? 1.5 : 2;
      context.lineCap = 'round';
      context.lineJoin = 'round';
      context.fillStyle = color;
      for (const path of GLYPH_PATHS[segment.glyph]) {
        const outline = new Path2D(path);
        if (segment.isFilled) context.fill(outline);
        context.stroke(outline);
      }
      context.restore();
      return;
    }
    context.font = segmentFont(segment);
    context.textAlign = 'left';
    if (segment.kind === 'text') {
      context.fillStyle = toneColor(palette, segment.tone);
      context.fillText(fit(segment.text, width), x, centreY);
      return;
    }
    if (segment.kind === 'duration') {
      context.fillStyle = durationColor(palette, segment.mix);
      context.fillText(fit(segment.text, width), x, centreY);
      return;
    }
    if (segment.kind === 'dot') {
      const hue = dotColor(segment);
      const inset = segment.isWashed ? 8 : 0;
      if (segment.isWashed) wash(hue, HUE_TINT, x, centreY - 11, width, 22, RADIUS.sm);
      context.fillStyle = hue;
      context.beginPath();
      context.arc(x + inset + 3, centreY, 3, 0, Math.PI * 2);
      context.fill();
      context.fillStyle = segment.textTone
        ? toneColor(palette, segment.textTone)
        : segment.isWashed
          ? statusInk(hue)
          : hue;
      context.fillText(segment.text, x + inset + 12, centreY + 0.5);
      return;
    }
    // An effort step below 1 is `none`, which the list also leaves at the tag's own neutral tone.
    const hue = (segment.effortStep && palette.effort[segment.effortStep - 1]) || null;
    const ink = hue ?? toneColor(palette, segment.tone);
    const boxHeight = 20;
    wash(hue ?? palette.fg, hue ? HUE_TINT : INK_WASH, x, centreY - boxHeight / 2, width, boxHeight, RADIUS.sm);
    context.fillStyle = ink;
    context.fillText(segment.text, x + 7, centreY + 0.5);
  };

  const drawCell = (cell: SheetCell, column: SheetColumn, top: number, rowHeight: number) => {
    let left = column.x;
    let available = column.width;
    if (cell.mark) {
      const boxTop = top + (rowHeight - MARK_BOX) / 2;
      wash(palette.fg, 0.05, left, boxTop, MARK_BOX, MARK_BOX, RADIUS.md);
      const source = markSource(cell.mark, MARK_SIZE);
      if (source) {
        const inset = (MARK_BOX - MARK_SIZE) / 2;
        context.drawImage(source, left + inset, boxTop + inset, MARK_SIZE, MARK_SIZE);
      }
      left += MARK_BOX + MARK_GAP;
      available -= MARK_BOX + MARK_GAP;
    }

    const blockHeight = cell.lines.length * SHEET_LINE_HEIGHT;
    let centreY = top + (rowHeight - blockHeight) / 2 + SHEET_LINE_HEIGHT / 2;
    for (const line of cell.lines) {
      const widths = line.map((segment) => segmentWidth(segment, available));
      // An inline glyph belongs to the figure after it, as the list sets its icon and number together.
      const gapAfter = line.map((segment) => (segment.kind === 'glyph' && !segment.isBoxed ? GLYPH_GAP : SEGMENT_GAP));
      const gaps = gapAfter.slice(0, -1).reduce((sum, gap) => sum + gap, 0);
      const overflow = widths.reduce((sum, width) => sum + width, 0) + gaps - available;
      if (overflow > 0) {
        // The first text gives way, as the list's ellipsised name does; tags and readings keep their size.
        const flexible = line.findIndex((segment) => segment.kind === 'text');
        if (flexible >= 0) widths[flexible] = Math.max(0, widths[flexible] - overflow);
      }
      const total = widths.reduce((sum, width) => sum + width, 0) + gaps;
      let x =
        column.align === 'right'
          ? left + available - total
          : column.align === 'center'
            ? left + (available - total) / 2
            : left;
      line.forEach((segment, index) => {
        drawSegment(segment, x, centreY, widths[index]);
        x += widths[index] + gapAfter[index];
      });
      centreY += SHEET_LINE_HEIGHT;
    }
  };

  context.fillStyle = palette.bg;
  context.fillRect(0, 0, sheet.width, height);

  // The band that says where the picture came from.
  if (brand) {
    const drawing = brandDrawing('wordmark');
    const brandWidth = (BRAND_HEIGHT * drawing.width) / drawing.height;
    context.drawImage(brand, PAD_INLINE, (BRAND_BAND_HEIGHT - BRAND_HEIGHT) / 2, brandWidth, BRAND_HEIGHT);
  }
  context.font = font(12, 400);
  context.fillStyle = palette.muted;
  context.textAlign = 'right';
  context.fillText(sheet.caption, sheet.width - PAD_INLINE, BRAND_BAND_HEIGHT / 2);

  // The head is the list's own: no band, a soft rule under the labels.
  context.fillStyle = palette.borderSoft;
  context.fillRect(0, BRAND_BAND_HEIGHT - 1, sheet.width, 1);
  context.fillRect(0, BRAND_BAND_HEIGHT + HEADER_HEIGHT - 1, sheet.width, 1);
  context.font = font(12, 500);
  for (const column of sheet.columns) {
    context.fillStyle = palette.muted;
    context.textAlign = column.align;
    const anchor =
      column.align === 'right' ? column.x + column.width : column.align === 'center' ? column.x + column.width / 2 : column.x;
    context.fillText(fit(column.label, column.width), anchor, BRAND_BAND_HEIGHT + HEADER_HEIGHT / 2);
  }

  let top = BRAND_BAND_HEIGHT + HEADER_HEIGHT;
  sheet.rows.forEach((row, index) => {
    for (const column of sheet.columns) drawCell(row.cells[column.id], column, top, row.height);
    top += row.height;
    if (index < sheet.rows.length - 1) {
      context.fillStyle = palette.borderSoft;
      context.fillRect(0, top - 1, sheet.width, 1);
    }
  });

  context.strokeStyle = palette.border;
  context.lineWidth = 1;
  context.strokeRect(0.5, 0.5, sheet.width - 1, height - 1);
}

export function canvasToPng(canvas: HTMLCanvasElement): Promise<Blob> {
  return new Promise((resolve, reject) => {
    canvas.toBlob((blob) => (blob ? resolve(blob) : reject(new Error('the sheet produced no image'))), 'image/png');
  });
}
