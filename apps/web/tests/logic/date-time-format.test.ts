import assert from 'node:assert/strict';
import { test } from 'vitest';
import { getDateTimeFormatter, formatCalendarDay, formatMinuteSpan } from '../../src/shared/utils/dateTimeFormat.ts';
import dayjs, { configureTimeZone } from '../../src/shared/utils/time.ts';
import {
  createHeatmapCellClassifier,
  heatmapCellState,
  parseHeatmapView,
  type DashboardTokenHeatmapDay,
} from '../../src/shared/types/tokenHeatmap.ts';
import {
  buildIsoPrismFrame,
  buildIsoThemeColors,
  clampIsoPan,
  computeIsoCameraForViewport,
  computeIsoNewestCamera,
  computeIsoVisibleWindow,
  createIsoAffine,
  createIsoScreenTransform,
  easeInOutCubic,
  estimate2dViewportHint,
  invertEaseInOutCubic,
  ISO,
  ISO_EXIT_MS,
  ISO_LEGEND,
  ISO_RAMP_STEPS,
  ISO_STAGE_PAD,
  isoAffineBoxInside,
  isoBarHeight,
  isoCameraEdge,
  isoFlatEndpointFromCamera,
  isoFlatEndpointFromGeometry,
  isoGround,
  isoGroundTextMatrix,
  isoPaintOrder,
  isoPickBar,
  isoSettledTransform,
  isoStripPan,
  isoWaveDelay,
  isoWheelZoomFactor,
  projectIsoField,
  resolveIsoMorph,
  rgbaString,
  shadeIsoPrism,
  shadeIsoTile,
  smoothstep,
  zoomIsoAtPoint,
  type IsoBarGeometry,
} from '../../src/shared/types/tokenHeatmap3d.ts';
import { BUILT_IN_PALETTES, resolvedBuiltInPalette } from '../../src/shared/theme/palette.ts';
import { formatClock } from '../../src/features/agent/state.ts';

function createDay(day: string, requests = 1): DashboardTokenHeatmapDay {
  return { day, requests, tokens: 0, from_ms: 0, to_ms: 0, failures: 0, input: 0, output: 0, reasoning: 0, cache_read: 0, cache_creation: 0 };
}

test('formatter cache reuses equivalent options and separates locales, fields and zones', () => {
  const first = getDateTimeFormatter('en-US', { hour: '2-digit', timeZone: 'UTC' });
  assert.equal(getDateTimeFormatter('en-US', { timeZone: 'UTC', hour: '2-digit' }), first);
  assert.notEqual(getDateTimeFormatter('zh-CN', { hour: '2-digit', timeZone: 'UTC' }), first);
  assert.notEqual(getDateTimeFormatter('en-US', { minute: '2-digit', timeZone: 'UTC' }), first);
  assert.notEqual(getDateTimeFormatter('en-US', { hour: '2-digit', timeZone: 'Asia/Kathmandu' }), first);
  assert.throws(() => getDateTimeFormatter('en-US', { timeZone: 'Invalid/Zone' }), RangeError);
  assert.equal(getDateTimeFormatter('en-US', { hour: '2-digit', timeZone: 'UTC' }), first);

  // Mutating a reused non-frozen options object must never return a stale cached formatter.
  const mutableOptions: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit', timeZone: 'UTC', hour12: false };
  const utcOut = getDateTimeFormatter('en-US', mutableOptions).format(0);
  mutableOptions.timeZone = 'Asia/Kathmandu';
  const kathmanduOut = getDateTimeFormatter('en-US', mutableOptions).format(0);
  assert.notEqual(kathmanduOut, utcOut);

  // Frozen constant options still hit the fast identity cache path.
  const frozenOptions = Object.freeze({ year: 'numeric', month: 'short', day: 'numeric', timeZone: 'UTC' } as const);
  const frozenFmt = getDateTimeFormatter('en-US', frozenOptions);
  assert.equal(getDateTimeFormatter('en-US', frozenOptions), frozenFmt);
});

test('formatter retention is bounded across timezone choices', () => {
  const options = { year: 'numeric', timeZone: 'UTC' } as const;
  const first = getDateTimeFormatter('en-GB', options);
  const zones = (Intl as typeof Intl & { supportedValuesOf: (key: string) => string[] }).supportedValuesOf('timeZone');
  for (const zone of zones.slice(0, 40)) getDateTimeFormatter('en-GB', { ...options, timeZone: zone });
  assert.notEqual(getDateTimeFormatter('en-GB', options), first, 'the oldest entry is evicted');
});

test('civil dates stay unchanged across browser zones and skipped midnights', () => {
  const originalZone = process.env.TZ;
  try {
    for (const zone of ['UTC', 'America/Los_Angeles', 'Pacific/Apia']) {
      process.env.TZ = zone;
      assert.equal(formatCalendarDay('2011-12-30', 'en-US', { year: 'numeric', month: 'short', day: 'numeric' }), 'Dec 30, 2011');
      assert.equal(formatCalendarDay('2026-03-08', 'en-US', { weekday: 'long' }), 'Sunday');
    }
  } finally {
    if (originalZone === undefined) delete process.env.TZ; else process.env.TZ = originalZone;
  }
});

test('Persian calendar labels and timestamps retain Gregorian dates and Latin digits', () => {
  const options = { year: 'numeric', month: 'long', day: 'numeric', timeZone: 'UTC' } as const;
  const formatter = getDateTimeFormatter('fa-IR', options);
  assert.equal(formatter.resolvedOptions().calendar, 'gregory');
  assert.equal(formatter.resolvedOptions().numberingSystem, 'latn');
  const parts = formatter.formatToParts(new Date('2026-12-20T12:00:00Z'));
  assert.equal(parts.find(part => part.type === 'year')?.value, '2026');
  assert.equal(parts.find(part => part.type === 'day')?.value, '20');
  assert.equal(formatCalendarDay('2026-12-20', 'fa-IR', options), formatter.format(new Date('2026-12-20T00:00:00Z')));
  assert.doesNotMatch(formatClock(Date.parse('2026-12-20T12:00:00Z'), 'fa'), /[۰-۹]/);
  // RangeCalendar uses `weekday: 'narrow'` for Persian so headers fit the 32px column track.
  assert.ok(formatCalendarDay('2026-12-23', 'fa-IR', { weekday: 'narrow' }).length <= 2);
});

test('grid observation converts just two instants and keeps DST and non-UTC states', () => {
  const datePrototype = Object.getPrototypeOf(dayjs(0));
  const originalTz = datePrototype.tz;
  for (const zone of ['UTC', 'Asia/Kathmandu', 'America/New_York', 'America/Santiago']) {
    configureTimeZone(zone);
    const from = Date.parse('2026-03-08T04:30:00Z');
    const to = Date.parse('2026-03-09T03:30:00Z');
    const days = ['2026-03-06', '2026-03-07', '2026-03-08', '2026-03-09', '2026-03-10'].map((key) => createDay(key));
    const expected = days.map((day) => heatmapCellState(day, from, to));
    let conversions = 0;
    datePrototype.tz = function (...parameters: unknown[]) { conversions += 1; return originalTz.apply(this, parameters); };
    try {
      const classifyCell = createHeatmapCellClassifier(from, to);
      for (let i = 0; i < 100; i += 1) assert.deepEqual(days.map(classifyCell), expected);
      assert.equal(conversions, 2, 'the observation markers are independent of grid size');
      assert.equal(classifyCell(undefined), 'empty');
    } finally { datePrototype.tz = originalTz; }
  }
  const classifyCell = createHeatmapCellClassifier(null, null);
  assert.equal(classifyCell(createDay('2026-03-08', 0)), 'empty');
  assert.equal(classifyCell(createDay('2026-03-08')), 'measured');
  configureTimeZone('UTC');
});

test('Agent clock follows the effective zone and locale at each instant', () => {
  for (const zone of ['UTC', 'Asia/Kathmandu', 'America/New_York']) {
    configureTimeZone(zone);
    for (const instant of [Date.parse('2026-01-01T00:15:00Z'), Date.parse('2026-07-01T00:15:00Z')]) {
      assert.equal(formatClock(instant, 'en'), new Date(instant).toLocaleTimeString('en-US', { hour: '2-digit', minute: '2-digit', timeZone: zone }));
    }
  }
  configureTimeZone('UTC');
});


test('minute spans retain the display clock across midnight, year boundaries and daylight saving changes', () => {
  const cases = [
    ['2026-10-28T10:00:00Z', '2026-10-28T11:00:00Z', 'UTC'],
    ['2026-10-28T23:00:00Z', '2026-10-29T00:00:00Z', 'UTC'],
    ['2026-12-31T23:30:00Z', '2027-01-01T00:30:00Z', 'UTC'],
    ['2026-10-28T10:00:00Z', '2026-10-29T10:00:00Z', 'Asia/Kathmandu'],
    ['2026-03-08T06:30:00Z', '2026-03-08T07:30:00Z', 'America/New_York'],
    ['2026-11-01T05:30:00Z', '2026-11-01T06:30:00Z', 'America/New_York'],
  ];
  assert.deepEqual(cases.map(([from, to, zone]) => formatMinuteSpan(Date.parse(from), Date.parse(to), zone)), [
    '10-28 10:00 – 11:00',
    '10-28 23:00 – 00:00',
    '12-31 23:30 – 01-01 00:30',
    '10-28 15:45 – 10-29 15:45',
    '03-08 01:30 – 03:30',
    '11-01 01:30 – 01:30',
  ]);
});

test('3D heatmap view preference, rounded-square prisms, newest-anchored camera, and palette shading hold across built-in themes', () => {
  assert.equal(parseHeatmapView('grid'), 'grid');
  assert.equal(parseHeatmapView('3d'), '3d');
  assert.equal(parseHeatmapView('isometric'), undefined);
  assert.equal(parseHeatmapView(null), undefined);

  // Height follows OMC's square-root curve: unrecorded/empty sit flat (0), measured traffic always
  // lifts off the plate even with zero completion tokens, and peaks reach ISO.tallest.
  assert.equal(isoBarHeight(0, 1_000_000, 'unrecorded'), 0);
  assert.equal(isoBarHeight(0, 1_000_000, 'empty'), 0);
  assert.equal(isoBarHeight(0, 1_000_000, 'measured'), ISO.minHeight);
  const quiet = isoBarHeight(10_000, 1_000_000, 'measured');
  const mid = isoBarHeight(250_000, 1_000_000, 'measured');
  const peak = isoBarHeight(1_000_000, 1_000_000, 'measured');
  assert.ok(quiet > ISO.minHeight && quiet < mid && mid < peak);
  assert.equal(peak, ISO.tallest);
  // Quarter-volume lands halfway up the square-root ramp (0.5).
  assert.ok(Math.abs(mid - (ISO.minHeight + (ISO.tallest - ISO.minHeight) * 0.5)) < 1e-9);

  // Rounded-square prism footprint works continuously from flat 2D (0°, tilt=1) to 3D (32°, tilt=0.5).
  const flatPrism = buildIsoPrismFrame(ISO.flatAzimuth, ISO.flatTilt, 20);
  assert.ok(Math.abs(flatPrism.leftX + ISO.half * 20) < 1e-6);
  assert.ok(Math.abs(flatPrism.rightX - ISO.half * 20) < 1e-6);
  assert.ok(flatPrism.det > 0);

  const isoPrism = buildIsoPrismFrame(ISO.azimuth, ISO.tilt, 18);
  assert.ok(isoPrism.leftX < isoPrism.p2.x && isoPrism.p2.x < isoPrism.rightX);
  assert.ok(isoPrism.uLeftBevel > 0 && isoPrism.uLeftBevel < isoPrism.uFrontMid && isoPrism.uFrontMid < isoPrism.uRightBevel && isoPrism.uRightBevel < 1);
  assert.ok(isoPrism.det > 0);

  // Projection + painter's order keeps back bars before front bars and reuses the order array.
  const makeBar = (day: string, column: number, row: number, height: number): IsoBarGeometry => ({
    day,
    column,
    row,
    state: height > 0 ? 'measured' : 'empty',
    tokens: height > 0 ? 100 : 0,
    requests: height > 0 ? 1 : 0,
    rampStep: height > 0 ? ISO_RAMP_STEPS : -1,
    height,
    delay: 0,
    lift: 0,
    u: 0,
    v: 0,
    sx: 0,
    sy: 0,
    st: 0,
    targetTopY: 0,
  });
  const bars = [
    makeBar('2026-01-05', 0, 0, 1.0), // back-most
    makeBar('2026-01-12', 1, 0, 3.0),
    makeBar('2026-01-11', 0, 6, 2.0),
    makeBar('2026-01-18', 1, 6, 4.4), // front-most
  ];
  const extent = projectIsoField(bars, 2, ISO.azimuth);
  assert.ok(extent.w > 0 && extent.h > 0);
  const g0 = isoGround(0, 0, 2, ISO.azimuth);
  assert.ok(Math.abs(bars[0]!.u - g0.u) < 1e-9 && Math.abs(bars[0]!.v - g0.v) < 1e-9);

  const reusableOrder = new Array<number>(bars.length);
  const order = isoPaintOrder(bars, reusableOrder);
  assert.equal(order, reusableOrder, 'reuses the caller-provided order buffer');
  assert.equal(order[0], 0, 'oldest Monday sits farthest back');
  assert.equal(order[order.length - 1], 3, 'newest Sunday sits closest to viewer');

  // Front-to-back picking tests exact prism top face, front-left/right walls, and touch padding.
  bars[0]!.sx = 100; bars[0]!.sy = 120; bars[0]!.st = 70;
  bars[3]!.sx = 100; bars[3]!.sy = 124; bars[3]!.st = 90;
  assert.equal(isoPickBar(bars, order, isoPrism, 100, 100), 3, 'front prism wins inside overlap');
  assert.equal(isoPickBar(bars, order, isoPrism, 100, 75), 0, 'exposed upper shaft of back prism remains pickable');
  assert.equal(isoPickBar(bars, order, isoPrism, 10, 10), -1, 'empty canvas outside footprint returns -1');
  assert.equal(isoPickBar(bars, order, isoPrism, 114, 100, 12), 3, 'touch padding reaches nearby prism');

  // Every built-in light and dark palette resolves a full 21-step OKLCH prism ramp and distinct tiles.
  for (const definition of BUILT_IN_PALETTES) {
    const { palette } = resolvedBuiltInPalette(definition.id);
    const isoColors = buildIsoThemeColors(palette, definition.mode);
    assert.equal(isoColors.rampBases.length, ISO_RAMP_STEPS + 1);
    const quietShade = shadeIsoPrism(isoColors.rampBases[1]!, isoColors, 0, 0);
    const busyShade = shadeIsoPrism(isoColors.rampBases[ISO_RAMP_STEPS]!, isoColors, 0, 0);
    const dimmedShade = shadeIsoPrism(isoColors.rampBases[ISO_RAMP_STEPS]!, isoColors, 1, 0);
    assert.notEqual(quietShade.mid, busyShade.mid, `${definition.id} ramp spans distinct shades`);
    assert.notEqual(busyShade.mid, dimmedShade.mid, `${definition.id} hover dimming softens non-active prisms`);
    const unrecordedTile = shadeIsoTile(isoColors.unrecordedBase, isoColors, 0, 0);
    const emptyTile = shadeIsoTile(isoColors.emptyBase, isoColors, 0, 0);
    assert.notEqual(unrecordedTile.top, emptyTile.top, `${definition.id} keeps unrecorded and empty tiles distinct`);
  }

  // Camera framing adapts to the 2D visible week span and Reset always anchors to the newest range.
  const yearBars: IsoBarGeometry[] = [];
  for (let col = 0; col < 53; col += 1) {
    for (let row = 0; row < 7; row += 1) {
      yearBars.push(makeBar(`2026-${String(col).padStart(2, '0')}-${row}`, col, row, (col % 5) * 0.9));
    }
  }
  const fullFit = projectIsoField(yearBars, 53, ISO.azimuth, ISO.tilt);

  // Wide panel where all 53 weeks fit stays at zoom 1.0 centred.
  const wideCam = computeIsoCameraForViewport(
    yearBars,
    53,
    1160,
    220,
    fullFit,
    { startColumn: 0, endColumn: 52, totalColumns: 53, isPinnedToNewest: true },
  );
  assert.equal(wideCam.zoom, ISO.minZoom);
  assert.equal(wideCam.panU, 0);
  assert.equal(wideCam.panV, 0);

  // Canonical Reset camera on a half-width panel always anchors to the newest weeks (panU > 0).
  const newestResetCam = computeIsoNewestCamera(yearBars, 53, 580, 180, fullFit, false);
  assert.ok(newestResetCam.zoom > 1.2 && newestResetCam.zoom <= ISO.maxZoom, `expected newest auto zoom > 1.2, got ${newestResetCam.zoom}`);
  assert.ok(newestResetCam.panU > 0, 'newest reset camera pans toward the newest right edge, never center');

  // Half-width panel scrolled to older weeks auto-zooms and pans left onto those weeks.
  const oldestCam = computeIsoCameraForViewport(
    yearBars,
    53,
    580,
    180,
    fullFit,
    { startColumn: 0, endColumn: 23, totalColumns: 53, isPinnedToNewest: false },
  );
  assert.ok(oldestCam.zoom > 1.2);
  assert.ok(oldestCam.panU < 0, 'oldest slice pans toward the left/oldest edge');

  // Live visible week window extraction reports the exact on-screen column range for race-free 3D -> 2D sync.
  const availW = 580 - ISO_STAGE_PAD.x * 2;
  const availH = 180 - ISO_STAGE_PAD.top - ISO_STAGE_PAD.bottom;
  const baseScale = Math.min(availW / fullFit.w, availH / fullFit.h);
  const oldScale = baseScale * oldestCam.zoom;
  const fitCx = (fullFit.minX + fullFit.maxX) / 2;
  const fitCy = (fullFit.minY + fullFit.maxY) / 2;
  const ox = 290 - (fitCx + oldestCam.panU) * oldScale;
  const oy = ISO_STAGE_PAD.top + availH / 2 - (fitCy + oldestCam.panV) * oldScale;
  for (const bar of yearBars) {
    bar.sx = ox + bar.u * oldScale;
    bar.sy = oy + bar.v * ISO.tilt * oldScale;
    bar.st = bar.sy - Math.max(bar.height, ISO.disc) * ISO.lift * oldScale;
  }
  const visibleOld = computeIsoVisibleWindow(yearBars, 53, 580, 180, oldestCam.zoom, isoCameraEdge(oldestCam, fullFit, 580, 180, 53));
  assert.ok(visibleOld.startColumn === 0 && visibleOld.endColumn < 52 && !visibleOld.isPinnedToNewest);

  // Booting directly in 3D on a narrow phone estimates the newest 2D span and zooms comfortably.
  const phoneHint = estimate2dViewportHint(340, 53, true);
  assert.ok(phoneHint.endColumn === 52 && phoneHint.startColumn > 25);
  const phoneNewest = computeIsoNewestCamera(yearBars, 53, 340, 150, fullFit, true);
  assert.ok(phoneNewest.zoom > 1.5 && phoneNewest.panU > 0, 'phone newest camera enlarges newest weeks');

  // Cursor-anchored wheel zoom keeps the point under the cursor fixed and clamps pan cleanly to 0 at zoom 1.
  const px = 420;
  const py = 110;
  const zoomedIn = zoomIsoAtPoint({ zoom: 1, panU: 0, panV: 0 }, 2.4, px, py, 580, 180, fullFit, baseScale);
  assert.equal(zoomedIn.zoom, 2.4);
  assert.ok(zoomedIn.panU > 0, 'zooming toward the right edge shifts pan right');
  const zoomedOut = zoomIsoAtPoint(zoomedIn, 1, px, py, 580, 180, fullFit, baseScale);
  assert.equal(zoomedOut.zoom, 1);
  assert.equal(zoomedOut.panU, 0);
  assert.equal(zoomedOut.panV, 0);
  const clampedAtRest = clampIsoPan(50, -50, fullFit, availW, availH, baseScale, 53, ISO.azimuth, ISO.tilt);
  assert.equal(clampedAtRest.panU, 0);
  assert.equal(clampedAtRest.panV, 0);

  // Diagonal strip clamping keeps zoomed panning on the rotated calendar strip instead of drifting
  // into the empty bottom-left or top-right corners of the axis-aligned bounding box.
  const zoomedScale = baseScale * 2.2;
  const draggedFarLeft = clampIsoPan(-18, 8, fullFit, availW, availH, zoomedScale, 53, ISO.azimuth, ISO.tilt);
  assert.ok(draggedFarLeft.panU < 0 && draggedFarLeft.panV < 1.0, 'panning into the bottom-left void pulls back onto the diagonal timeline');

  // A camera panned hard against the newest week (a partial final week holding only Mon/Tue) is
  // held at that end, so the grid comes back pinned to today.
  const partialFinalBars = yearBars.filter((b) => !(b.column === 52 && b.row > 1));
  const heldNewest = { zoom: 2.6, ...clampIsoPan(40, 40, fullFit, availW, availH, baseScale * 2.6, 53, ISO.azimuth, ISO.tilt) };
  assert.equal(isoCameraEdge(heldNewest, fullFit, 580, 180, 53), 'newest');
  const newestScale = baseScale * heldNewest.zoom;
  const nox = 290 - (fitCx + heldNewest.panU) * newestScale;
  const noy = ISO_STAGE_PAD.top + availH / 2 - (fitCy + heldNewest.panV) * newestScale;
  for (const bar of partialFinalBars) {
    bar.sx = nox + bar.u * newestScale;
    bar.sy = noy + bar.v * ISO.tilt * newestScale;
    bar.st = bar.sy - Math.max(bar.height, ISO.disc) * ISO.lift * newestScale;
  }
  const visibleNewest = computeIsoVisibleWindow(partialFinalBars, 53, 580, 180, heldNewest.zoom, 'newest');
  assert.equal(visibleNewest.isPinnedToNewest, true);
  assert.equal(visibleNewest.endColumn, 52);
});

function yearOfBars(): IsoBarGeometry[] {
  const bars: IsoBarGeometry[] = [];
  for (let column = 0; column < 53; column += 1) {
    for (let row = 0; row < 7; row += 1) {
      const height = (column % 5) * 0.9;
      bars.push({
        day: `${column}:${row}`,
        column,
        row,
        state: height > 0 ? 'measured' : 'empty',
        tokens: height > 0 ? 100 : 0,
        requests: height > 0 ? 1 : 0,
        rampStep: height > 0 ? ISO_RAMP_STEPS : -1,
        height,
        delay: 0,
        lift: 0,
        u: 0,
        v: 0,
        sx: 0,
        sy: 0,
        st: 0,
        targetTopY: 0,
      });
    }
  }
  return bars;
}

test('3D heatmap tip-over starts and ends on the measured 2D squares and keeps the viewed weeks in place', () => {
  const bars = yearOfBars();
  const width = 580;
  const height = 180;
  const restExtent = projectIsoField(bars, 53, ISO.azimuth, ISO.tilt, 1);

  // A half-width grid scrolled to the newest weeks: 18px squares on a 22px week pitch, the
  // Monday row 16px below the stage top, older weeks under the 28px weekday gutter.
  const geometry = { originX: 28 + 580 - 28 - 53 * 22 + 4, originY: 16, colPitch: 22, rowPitch: 21, cell: 18, radius: 2, clipLeft: 28, monthTop: 0 };
  const flat = isoFlatEndpointFromGeometry(geometry, 53, width);
  assert.ok(flat);

  const newest = computeIsoNewestCamera(bars, 53, width, height, restExtent);
  const settled = createIsoScreenTransform();
  isoSettledTransform(newest, restExtent, width, height, 53, ISO.azimuth, settled);
  const view = createIsoScreenTransform();

  // Frame 0 is the grid: every square's centre, side and corner are the DOM's, under the gutter cover.
  resolveIsoMorph(flat, settled, 53, 0, view);
  projectIsoField(bars, 53, view.azimuth, view.tilt, 0);
  for (const bar of [bars[0]!, bars[200]!, bars[bars.length - 1]!]) {
    const sx = view.ox + bar.u * view.scale;
    const sy = view.oy + bar.v * view.tilt * view.scale;
    assert.ok(Math.abs(sx - (geometry.originX + bar.column * geometry.colPitch + geometry.cell / 2)) < 1e-6);
    assert.ok(Math.abs(sy - (geometry.originY + bar.row * geometry.rowPitch + geometry.cell / 2)) < 1e-6);
  }
  const flatPrism = buildIsoPrismFrame(view.azimuth, view.tilt, view.scale, view.halfRatio, view.cornerFrac, view.halfRatioY);
  assert.ok(Math.abs(flatPrism.rightX - flatPrism.leftX - geometry.cell) < 1e-6, 'flat square width is the grid cell');
  assert.ok(Math.abs(flatPrism.p2.y - flatPrism.p0.y - geometry.cell) < 1e-6, 'flat square height is the grid cell even when rowPitch differs from colPitch');
  assert.ok(Math.abs(flatPrism.b0.x - flatPrism.p0.x - geometry.radius) < 1e-6, 'flat corner trim is the grid radius');
  assert.equal(view.clipLeft, geometry.clipLeft);

  // The last frame is the settled 3D camera, with the gutter cover gone.
  resolveIsoMorph(flat, settled, 53, 1, view);
  assert.ok(Math.abs(view.ox - settled.ox) < 1e-9 && Math.abs(view.oy - settled.oy) < 1e-9);
  assert.ok(Math.abs(view.scale - settled.scale) < 1e-9 && view.azimuth === settled.azimuth && view.tilt === settled.tilt);
  assert.equal(view.clipLeft, 0);

  // Between them the anchor week travels on a straight line and the scale moves geometrically.
  const xA = flat.anchorColumn + 0.5 - 53 / 2;
  const anchorAt = (e: number) => {
    resolveIsoMorph(flat, settled, 53, e, view);
    const rad = (view.azimuth * Math.PI) / 180;
    return { x: view.ox + view.scale * xA * Math.cos(rad), y: view.oy + view.scale * xA * Math.sin(rad) * view.tilt, scale: view.scale };
  };
  const a0 = anchorAt(0);
  const aMid = anchorAt(0.5);
  const a1 = anchorAt(1);
  assert.ok(Math.abs(aMid.x - (a0.x + a1.x) / 2) < 1e-6 && Math.abs(aMid.y - (a0.y + a1.y) / 2) < 1e-6);
  assert.ok(Math.abs(aMid.scale - Math.sqrt(a0.scale * a1.scale)) < 1e-6);
  assert.ok(flat.anchorColumn > 30, 'the newest-pinned grid anchors the motion on the newest weeks');

  // The month axis rides the plane: on the flat frame a label's matrix is a plain translation to
  // where the grid prints it; tipped, its letters run along the weeks and lie along the weekdays.
  const label = createIsoAffine();
  resolveIsoMorph(flat, settled, 53, 0, view);
  const labelX = geometry.originX + 40 * geometry.colPitch;
  const baselineY = 11;
  const gx = (labelX - flat.ox) / flat.scale;
  const gy = (baselineY - flat.oy) / (flat.scale * flat.tilt);
  isoGroundTextMatrix(view, gx, gy, view.scale / flat.scale, 1 / flat.tilt, label);
  assert.ok(Math.abs(label.a - 1) < 1e-9 && Math.abs(label.b) < 1e-9 && Math.abs(label.c) < 1e-9 && Math.abs(label.d - 1) < 1e-9);
  assert.ok(Math.abs(label.e - labelX) < 1e-6 && Math.abs(label.f - baselineY) < 1e-6);
  resolveIsoMorph(flat, settled, 53, 1, view);
  isoGroundTextMatrix(view, 10, 3.6, 1.1, 1.3, label);
  const rad = (ISO.azimuth * Math.PI) / 180;
  assert.ok(Math.abs(label.b / label.a - Math.tan(rad) * ISO.tilt) < 1e-9, 'letters run along the weeks');
  assert.ok(Math.abs(label.c / label.d + Math.tan(rad) / ISO.tilt) < 1e-9, 'letter height lies along the weekdays');
  assert.equal(isoAffineBoxInside(label, 20, 12, 10_000, 10_000, 0), label.e > 0 && label.f > 0);
  assert.equal(isoAffineBoxInside({ a: 1, b: 0, c: 0, d: 1, e: 570, f: 10 }, 20, 12, 580, 180), false, 'a label the stage would cut is left out');
  // The axis hands over to the ground labels between the two halves of the tip.
  assert.equal(smoothstep(0.12, 0.42, 0), 0);
  assert.equal(smoothstep(0.62, 0.95, 1), 1);
  assert.ok(1 - smoothstep(0.12, 0.42, 0.5) === 0 && smoothstep(0.62, 0.95, 0.5) === 0, 'never two axes at once');

  // The legend's steps rise from "less" to "more" on the 2D legend's own ramp stops.
  assert.deepEqual([...ISO_LEGEND.rampSteps], [0, 5, 10, 15, 20]);
  assert.ok(ISO_LEGEND.heights.every((h, i) => i === 0 || h > ISO_LEGEND.heights[i - 1]!));
  const legendPrism = buildIsoPrismFrame(ISO.azimuth, ISO.tilt, 1, ISO_LEGEND.half);
  assert.ok(legendPrism.rightX - legendPrism.leftX < 15, 'rotated legend steps do not touch at the 15px swatch pitch');

  // A grid that has not laid out falls back to a camera framing the same weeks flat.
  const flatExtent = projectIsoField(bars, 53, ISO.flatAzimuth, ISO.flatTilt, 0);
  const fallback = isoFlatEndpointFromCamera({ zoom: 1, panU: 0, panV: 0 }, flatExtent, width, height, 53);
  assert.ok(Math.abs(fallback.anchorColumn - 26) < 0.6 && fallback.tilt === 1);

  // The flat prism top is the 2D square's colour; the highlight arrives as the plane tips.
  for (const definition of BUILT_IN_PALETTES) {
    const { palette } = resolvedBuiltInPalette(definition.id);
    const colors = buildIsoThemeColors(palette, definition.mode);
    assert.equal(shadeIsoPrism(colors.rampBases[0]!, colors, 0, 0, 0).top, rgbaString(colors.rampBases[0]!));
    assert.notEqual(shadeIsoPrism(colors.rampBases[0]!, colors, 0, 0, 1).top, rgbaString(colors.rampBases[0]!));
    assert.equal(rgbaString(colors.rampBases[0]!), rgbaString(colors.unrecordedBase), `${definition.id} quietest step is the 2D quiet stop`);
  }

  // The rise radiates from the weeks in view, and a reversed tip resumes from the same angle.
  assert.equal(isoWaveDelay(40, 0, 40, 12), 0);
  assert.equal(isoWaveDelay(0, 0, 40, 12), ISO.waveMs);
  assert.ok(isoWaveDelay(46, 0, 40, 12) < isoWaveDelay(52, 0, 40, 12));
  for (const p of [0, 0.2, 0.5, 0.8, 1]) assert.ok(Math.abs(invertEaseInOutCubic(easeInOutCubic(p)) - p) < 1e-9);
  // The grid's label fade-in (300ms delay + 140ms) ends with the 3D exit, inside the panel's 900ms backstop.
  assert.equal(ISO_EXIT_MS, 440);
});

test('3D heatmap zoom input: notches step, pinches track, sideways wheels glide along the strip', () => {
  assert.equal(isoWheelZoomFactor({ deltaMode: 0, deltaY: 0 }), 1);
  assert.equal(isoWheelZoomFactor({ deltaMode: 0, deltaY: -100 }), ISO.zoomStep);
  assert.equal(isoWheelZoomFactor({ deltaMode: 0, deltaY: 120 }), 1 / ISO.zoomStep);
  assert.equal(isoWheelZoomFactor({ deltaMode: 1, deltaY: 3 }), 1 / ISO.zoomStep);
  const pinchOut = isoWheelZoomFactor({ deltaMode: 0, deltaY: -4.5 });
  const pinchIn = isoWheelZoomFactor({ deltaMode: 0, deltaY: 4.5 });
  assert.ok(pinchOut > 1 && pinchOut < 1.1 && pinchIn < 1 && Math.abs(pinchOut * pinchIn - 1) < 1e-9);

  const step = isoStripPan(60, 20, ISO.azimuth);
  assert.equal(step.du, 3);
  assert.ok(Math.abs(step.dv / step.du - Math.tan((ISO.azimuth * Math.PI) / 180) * ISO.tilt) < 1e-9, 'pans along the diagonal timeline');

  // A camera the reader has not moved hands its opening window back unchanged (the component's
  // `cameraHint`); once moved, the window is read off the camera: a camera held at either end of the
  // year comes back to that end, and any other comes back on the week at its centre.
  const bars = yearOfBars();
  const fit = projectIsoField(bars, 53, ISO.azimuth, ISO.tilt, 1);
  for (const [width, height, visibleWeeks] of [[580, 180, 25], [580, 220, 25], [340, 150, 18]] as const) {
    const availW = width - ISO_STAGE_PAD.x * 2;
    const availH = height - ISO_STAGE_PAD.top - ISO_STAGE_PAD.bottom;
    const baseScale = Math.min(availW / fit.w, availH / fit.h);
    const middleStart = Math.round((53 - visibleWeeks) / 2);
    for (const hint of [
      { startColumn: 0, endColumn: visibleWeeks - 1, totalColumns: 53, isPinnedToNewest: false },
      { startColumn: middleStart, endColumn: middleStart + visibleWeeks - 1, totalColumns: 53, isPinnedToNewest: false },
      { startColumn: 53 - visibleWeeks, endColumn: 52, totalColumns: 53, isPinnedToNewest: true },
    ]) {
      const camera = computeIsoCameraForViewport(bars, 53, width, height, fit, hint);
      const scale = baseScale * camera.zoom;
      const ox = width / 2 - ((fit.minX + fit.maxX) / 2 + camera.panU) * scale;
      const oy = ISO_STAGE_PAD.top + availH / 2 - ((fit.minY + fit.maxY) / 2 + camera.panV) * scale;
      for (const bar of bars) {
        bar.sx = ox + bar.u * scale;
        bar.sy = oy + bar.v * ISO.tilt * scale;
        bar.st = bar.sy - Math.max(bar.height, ISO.disc) * ISO.lift * scale;
      }
      const edge = isoCameraEdge(camera, fit, width, height, 53);
      const back = computeIsoVisibleWindow(bars, 53, width, height, camera.zoom, edge);
      const label = `${width}x${height} weeks ${hint.startColumn}-${hint.endColumn} came back as ${back.startColumn}-${back.endColumn}`;
      if (hint.startColumn === 0) {
        assert.equal(edge, 'oldest', label);
        assert.equal(back.startColumn, 0, label);
      } else if (hint.isPinnedToNewest) {
        // A grid pinned to today opens on the newest camera; the component reports any camera it
        // has not moved away from as pinned, and one held at the end as the newest edge.
        const newestCam = computeIsoNewestCamera(bars, 53, width, height, fit);
        assert.ok(edge === 'newest' || (camera.zoom === newestCam.zoom && camera.panU === newestCam.panU), label);
        assert.ok(back.endColumn === 52 || edge === null, label);
      } else {
        assert.equal(edge, null, label);
        const center = (hint.startColumn + hint.endColumn) / 2;
        assert.ok(Math.abs((back.startColumn + back.endColumn) / 2 - center) <= 2, label);
        assert.equal(back.isPinnedToNewest, false, label);
      }
    }
  }
});
