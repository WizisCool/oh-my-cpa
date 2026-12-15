import assert from 'node:assert/strict';
import { test } from 'vitest';
import {
  TOAST_ACTION_DURATION_SECONDS,
  TOAST_DEFAULT_DURATION_SECONDS,
  TOAST_DURATION_SECONDS,
  toastAnnouncementText,
  toastDedupeSignature,
  toastDurationSeconds,
  type ToastTone,
} from '../../src/shared/components/feedback/toastContent.ts';
import { ToastScheduler, type ToastSchedulerClock } from '../../src/shared/components/feedback/toastScheduler.ts';
import {
  createHoverCorridor,
  distanceToPopup,
  isPointInHoverCorridor,
  type CorridorRect,
} from '../../src/shared/components/common/tooltipCorridor.ts';

function createFakeClock() {
  let currentTime = 0;
  let nextId = 1;
  const tasks = new Map<number, { at: number; fn: () => void }>();

  const clock: ToastSchedulerClock = {
    now: () => currentTime,
    setTimeout: (fn, ms) => {
      const id = nextId++;
      tasks.set(id, { at: currentTime + Math.max(0, ms), fn });
      return id as unknown as ReturnType<typeof setTimeout>;
    },
    clearTimeout: (handle) => {
      tasks.delete(handle as unknown as number);
    },
  };

  function advanceBy(ms: number) {
    const target = currentTime + ms;
    while (true) {
      let nextEntry: [number, { at: number; fn: () => void }] | undefined;
      for (const entry of tasks) {
        if (entry[1].at <= target && (!nextEntry || entry[1].at < nextEntry[1].at)) {
          nextEntry = entry;
        }
      }
      if (!nextEntry) break;
      const [id, task] = nextEntry;
      tasks.delete(id);
      currentTime = task.at;
      task.fn();
    }
    currentTime = target;
  }

  return { clock, advanceBy, pendingCount: () => tasks.size };
}

test('toastDurationSeconds applies one uniform 4s rhythm across tones with 6s for actions and persistence for reports', () => {
  const tones: ToastTone[] = ['success', 'info', 'warning', 'error'];
  for (const tone of tones) {
    assert.equal(TOAST_DURATION_SECONDS[tone], TOAST_DEFAULT_DURATION_SECONDS);
    assert.equal(toastDurationSeconds(tone, undefined), 4);
    assert.equal(toastDurationSeconds(tone, { detail: 'Secondary context' }), 4);
    assert.equal(toastDurationSeconds(tone, { actions: 'Retry' }), TOAST_ACTION_DURATION_SECONDS);
    assert.equal(toastDurationSeconds(tone, { isPersistent: true }), false);
    assert.equal(toastDurationSeconds(tone, { items: [{ name: 'cred-1', reason: 'HTTP 401' }] }), false);
    assert.equal(toastDurationSeconds(tone, { durationSeconds: 9 }), 9);
    assert.equal(toastDurationSeconds(tone, { durationSeconds: 0 }), false);
  }
});

test('toastDedupeSignature coalesces identical unkeyed plain-text toasts without colliding rich or keyed ones', () => {
  const sigA = toastDedupeSignature('error', 'Request failed', 'HTTP 502', undefined);
  const sigB = toastDedupeSignature('error', 'Request failed', 'HTTP 502', undefined);
  const sigC = toastDedupeSignature('warning', 'Request failed', 'HTTP 502', undefined);
  assert.ok(sigA);
  assert.equal(sigA, sigB);
  assert.notEqual(sigA, sigC);

  assert.equal(toastDedupeSignature('info', 'Saved', undefined, { key: 'explicit' }), undefined);
  assert.equal(toastDedupeSignature('info', 'Saved', undefined, { testId: 'quota-report' }), undefined);
  assert.equal(toastDedupeSignature('warning', 'Partial', undefined, { items: [{ name: 'a' }] }), undefined);
  assert.equal(toastDedupeSignature('info', 'Updated', undefined, { actions: 'Open' }), undefined);
  assert.equal(toastDedupeSignature('error', 'Probe failed', undefined, { isPersistent: true }), undefined);
  assert.equal(toastDedupeSignature('info', 'Custom lifetime', undefined, { durationSeconds: 8 }), undefined);
});

test('toastAnnouncementText joins visible text only and appends localized action hint when present', () => {
  assert.equal(toastAnnouncementText('Saved', undefined, false, 'Actions available'), 'Saved');
  assert.equal(toastAnnouncementText('Check failed', 'HTTP 502', false, 'Actions available'), 'Check failed. HTTP 502');
  assert.equal(toastAnnouncementText('Conflict detected', undefined, true, 'Actions available'), 'Conflict detected. Actions available');
});

test('ToastScheduler pauses remaining time on hover and immediately resumes remaining toasts when the hovered toast closes', () => {
  const { clock, advanceBy } = createFakeClock();
  const scheduler = new ToastScheduler(clock, () => false);
  const expired: string[] = [];

  scheduler.register('t1', 4000, () => expired.push('t1'));
  scheduler.register('t2', 4000, () => expired.push('t2'));

  advanceBy(1500);
  scheduler.setHovered('t1', true);
  assert.equal(scheduler.isPaused, true);

  advanceBy(10_000);
  assert.deepEqual(expired, [] as string[]);

  // Closing the hovered toast removes its hover lock immediately so t2 resumes its 2500ms remainder.
  scheduler.handleClosed('t1');
  assert.equal(scheduler.isPaused, false);

  advanceBy(2499);
  assert.deepEqual(expired, [] as string[]);
  advanceBy(1);
  assert.deepEqual(expired, ['t2']);
});

test('ToastScheduler never stalls after a toast closes while the tab is hidden and visibility later returns', () => {
  const { clock, advanceBy } = createFakeClock();
  let isHidden = false;
  const scheduler = new ToastScheduler(clock, () => isHidden);
  const expired: string[] = [];

  scheduler.register('first', 4000, () => expired.push('first'));
  isHidden = true;
  scheduler.setDocumentHidden(true);
  advanceBy(5000);
  assert.deepEqual(expired, [] as string[]);

  // Programmatic close while tab is hidden (e.g. OAuth popup or pending probe completing).
  scheduler.handleClosed('first');

  // Tab becomes visible again; even before an explicit visibilitychange callback, register reads live visibility.
  isHidden = false;
  scheduler.register('second', 4000, () => { expired.push('second'); });
  assert.equal(scheduler.isPaused, false);

  advanceBy(4000);
  assert.deepEqual(expired, ['second']);
});

test('ToastScheduler resets timer on dedupe/keyed update and clears timer when updated to persistent', () => {
  const { clock, advanceBy, pendingCount } = createFakeClock();
  const scheduler = new ToastScheduler(clock, () => false);
  const expired: string[] = [];

  scheduler.register('t1', 4000, () => { expired.push('t1'); }, 'error\0Failed\0');
  assert.equal(scheduler.findActiveDedupeId('error\0Failed\0'), 't1');

  advanceBy(3000);
  // Duplicate arrives at 3s: timer resets to full 4s.
  scheduler.register('t1', 4000, () => { expired.push('t1'); }, 'error\0Failed\0');
  advanceBy(2000);
  assert.deepEqual(expired, [] as string[]);

  // Keyed toast upgraded to persistent (duration 0) cancels its countdown.
  scheduler.register('t1', 0, () => { expired.push('t1'); });
  assert.equal(pendingCount(), 0);
  advanceBy(10_000);
  assert.deepEqual(expired, [] as string[]);
});

test('ToastScheduler pauses while swiping or keyboard-focused and resumes on release', () => {
  const { clock, advanceBy } = createFakeClock();
  const scheduler = new ToastScheduler(clock, () => false);
  const expired: string[] = [];

  scheduler.register('t1', 4000, () => expired.push('t1'));
  advanceBy(1000);

  scheduler.setSwiping('t1', true);
  advanceBy(5000);
  assert.deepEqual(expired, [] as string[]);

  scheduler.setSwiping('t1', false);
  scheduler.setFocused(true);
  advanceBy(5000);
  assert.deepEqual(expired, [] as string[]);

  scheduler.setFocused(false);
  advanceBy(3000);
  assert.deepEqual(expired, ['t1']);
});

test('ToastScheduler recomputes focus pause when a focused toast closes while another remains active', async () => {
  const { clock, advanceBy } = createFakeClock();
  let focusInsideViewport = true;
  const scheduler = new ToastScheduler(clock, () => false);
  scheduler.setFocusChecker(() => focusInsideViewport);
  const expired: string[] = [];

  scheduler.register('t1', 4000, () => { expired.push('t1'); });
  scheduler.register('t2', 4000, () => { expired.push('t2'); });

  advanceBy(1000);
  scheduler.setFocused(true);
  advanceBy(5000);
  assert.deepEqual(expired, [] as string[]);

  // Simulate browser dropping focus out of the viewport when t1 closes without firing viewport blur.
  scheduler.handleClosed('t1');
  focusInsideViewport = false;
  await Promise.resolve();
  assert.equal(scheduler.isPaused, false);

  advanceBy(3000);
  assert.deepEqual(expired, ['t2']);
});

function makeRect(left: number, top: number, width: number, height: number): CorridorRect {
  return { left, top, width, height, right: left + width, bottom: top + height };
}

test('hover corridor covers straight gap and diagonal approach to a wider dialog tooltip across all four sides', () => {
  // Narrow balance badge beneath a wide DeepSeek balance dialog positioned on top (sideOffset = 6).
  const trigger = makeRect(120, 255, 66, 20);
  const popup = makeRect(40, 42, 288, 207); // bottom = 249
  const corridor = createHoverCorridor('approach', { x: 192, y: 253 }, { x: 160, y: 260 }, trigger, popup, 'top');
  assert.ok(corridor);

  // Straight up through the 6px gap and diagonally toward the far bottom-right refresh button.
  assert.equal(isPointInHoverCorridor({ x: 155, y: 252 }, corridor, trigger, popup), true);
  assert.equal(isPointInHoverCorridor({ x: 215, y: 252 }, corridor, trigger, popup), true);
  assert.equal(isPointInHoverCorridor({ x: 95, y: 254 }, corridor, trigger, popup), true);
  assert.equal(distanceToPopup({ x: 215, y: 252 }, popup, 'top'), 3);

  // Moving downward off the trigger or past the popup width leaves the corridor immediately.
  assert.equal(isPointInHoverCorridor({ x: 160, y: 280 }, corridor, trigger, popup), false);
  assert.equal(isPointInHoverCorridor({ x: 350, y: 252 }, corridor, trigger, popup), false);
  assert.equal(createHoverCorridor('approach', { x: 160, y: 276 }, { x: 160, y: 265 }, trigger, popup, 'top'), null);

  // Exiting laterally out the right edge near the bottom corner while moving upward toward a top-right popup starts a corridor.
  const lateralTrigger = makeRect(100, 250, 40, 20);
  const lateralPopup = makeRect(130, 120, 160, 124); // bottom = 244
  const lateralCorridor = createHoverCorridor('approach', { x: 140.2, y: 269.5 }, { x: 139.8, y: 269.7 }, lateralTrigger, lateralPopup, 'top');
  assert.ok(lateralCorridor);
  assert.equal(isPointInHoverCorridor({ x: 155, y: 264 }, lateralCorridor, lateralTrigger, lateralPopup), true);

  // Flipped bottom placement protects diagonal transit downward toward the popup.
  const bottomPopup = makeRect(40, 281, 288, 200);
  const bottomCorridor = createHoverCorridor('approach', { x: 195, y: 278 }, { x: 160, y: 265 }, trigger, bottomPopup, 'bottom');
  assert.ok(bottomCorridor);
  assert.equal(isPointInHoverCorridor({ x: 230, y: 279 }, bottomCorridor, trigger, bottomPopup), true);
  assert.equal(isPointInHoverCorridor({ x: 160, y: 250 }, bottomCorridor, trigger, bottomPopup), false);

  // Left and right placements handle horizontal transit symmetrically.
  const rightPopup = makeRect(192, 200, 220, 140);
  const rightCorridor = createHoverCorridor('approach', { x: 189, y: 265 }, { x: 180, y: 265 }, trigger, rightPopup, 'right');
  assert.ok(rightCorridor);
  assert.equal(isPointInHoverCorridor({ x: 190, y: 240 }, rightCorridor, trigger, rightPopup), true);
  assert.equal(isPointInHoverCorridor({ x: 110, y: 265 }, rightCorridor, trigger, rightPopup), false);

  const leftPopup = makeRect(10, 200, 104, 140); // right = 114
  const leftCorridor = createHoverCorridor('approach', { x: 117, y: 265 }, { x: 125, y: 265 }, trigger, leftPopup, 'left');
  assert.ok(leftCorridor);
  assert.equal(isPointInHoverCorridor({ x: 116, y: 230 }, leftCorridor, trigger, leftPopup), true);
  assert.equal(isPointInHoverCorridor({ x: 190, y: 265 }, leftCorridor, trigger, leftPopup), false);
});

test('hover corridor excludes horizontal toolbar scrubbing, trough-only exits, and unmeasured rects', () => {
  // Adjacent toolbar buttons [Edit] -> [Delete] moving horizontally stay outside [Edit]'s cone,
  // even a few pixels past the trigger edge before clearing the padded quad.
  const editTrigger = makeRect(100, 200, 28, 28);
  const editPopup = makeRect(70, 168, 88, 26); // bottom = 194
  assert.equal(
    createHoverCorridor('approach', { x: 129, y: 214 }, { x: 126, y: 214 }, editTrigger, editPopup, 'top'),
    null,
  );
  assert.equal(
    createHoverCorridor('approach', { x: 136, y: 214 }, { x: 126, y: 214 }, editTrigger, editPopup, 'top'),
    null,
  );

  // Narrow popup above a wider trigger still covers the silhouette cone from the far end of the trigger.
  const wideTrigger = makeRect(100, 200, 200, 24);
  const narrowPopup = makeRect(170, 168, 60, 26); // bottom = 194
  const narrowCorridor = createHoverCorridor('approach', { x: 150, y: 190 }, { x: 120, y: 205 }, wideTrigger, narrowPopup, 'top');
  assert.ok(narrowCorridor);
  assert.equal(isPointInHoverCorridor({ x: 160, y: 185 }, narrowCorridor, wideTrigger, narrowPopup), true);

  // Leaving a popup only protects the direct trough back to the trigger, not a wide diagonal wing.
  const trigger = makeRect(120, 255, 66, 20);
  const popup = makeRect(40, 42, 288, 207);
  const trough = createHoverCorridor('trough', { x: 150, y: 252 }, null, trigger, popup, 'top');
  assert.ok(trough);
  assert.equal(isPointInHoverCorridor({ x: 150, y: 253 }, trough, trigger, popup), true);
  assert.equal(isPointInHoverCorridor({ x: 240, y: 253 }, trough, trigger, popup), false);

  // Degenerate unmeasured rects (e.g., jsdom without layout mocks) never fabricate a corridor.
  const zero = makeRect(0, 0, 0, 0);
  assert.equal(createHoverCorridor('approach', { x: 0, y: 0 }, { x: 0, y: 0 }, zero, zero, 'top'), null);
});
