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
