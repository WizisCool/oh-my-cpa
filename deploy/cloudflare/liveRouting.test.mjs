import { strict as assert } from 'node:assert';
import { describe, it } from 'node:test';

import { WINDOW_MS, attemptsBetween, routingAt, signalInstantsBetween } from './liveRouting.mjs';
import { DATASET } from './routes.mjs';

const NOW = Date.parse('2026-10-17T12:00:00Z');
const finished = (record) => record.timestamp_ms + record.latency_ms;

describe('the simulated live traffic', () => {
  it('is the same traffic for every reader of the same instant', () => {
    assert.deepEqual(routingAt(NOW, undefined, DATASET), routingAt(NOW, undefined, DATASET));
  });

  it('answers a minute that ends now and holds nothing still in flight', () => {
    const read = routingAt(NOW, undefined, DATASET);
    assert.equal(read.as_of_ms, NOW);
    assert.equal(read.window_ms, WINDOW_MS);
    assert.ok(read.records.length > 20, `a quiet minute: ${read.records.length} attempts`);
    for (const record of read.records) {
      assert.ok(finished(record) <= NOW && finished(record) >= NOW - WINDOW_MS, `${record.id} is outside the minute`);
    }
  });

  it('numbers attempts in the order they finish, so the console\'s cursor sees each once', () => {
    const records = attemptsBetween(NOW - 10 * WINDOW_MS, NOW, DATASET);
    const ids = records.map((record) => record.id);
    assert.equal(new Set(ids).size, ids.length, 'two attempts share an id');
    const byFinish = [...records].sort((left, right) => finished(left) - finished(right) || left.id - right.id);
    for (let index = 1; index < byFinish.length; index++) {
      assert.ok(byFinish[index].id > byFinish[index - 1].id, `${byFinish[index].id} finished later but sorts earlier`);
    }
  });

  it('returns after a cursor exactly what landed since the read that set it', () => {
    const first = routingAt(NOW, undefined, DATASET);
    const later = routingAt(NOW + 5_000, first.records[0].id, DATASET);
    const whole = routingAt(NOW + 5_000, undefined, DATASET);
    const expected = whole.records.filter((record) => finished(record) > NOW).map((record) => record.id);
    assert.deepEqual(later.records.map((record) => record.id), expected);
    assert.ok(expected.length > 0, 'five seconds passed without a request');
  });

  it('rotates short routes beside a standing one, so the map stays small and every request succeeds', () => {
    const hour = attemptsBetween(NOW - 3_600_000, NOW, DATASET);
    assert.ok(hour.every((record) => !record.failed), 'a demonstration request failed');
    assert.deepEqual(
      [...new Set(hour.map((record) => record.model))].sort(),
      ['claude-opus-5.5', 'deepseek-v4.1-flash-1017', 'gemini-4-hydrogen', 'gpt-6-astra'],
    );
    assert.deepEqual(
      [...new Set(hour.map((record) => record.client_agent))].sort(),
      ['claude-code', 'codex-cli', 'opencode', 'python-httpx'],
    );
    const credentialsOf = (records, model) => new Set(records.filter((record) => record.model === model).map((record) => record.auth_index));
    const modelsOn = (records, authIndex) => new Set(records.filter((record) => record.auth_index === authIndex).map((record) => record.model));
    let isSpread = false;
    let isShared = false;
    let isJoined = false;
    let isLeft = false;
    let previous;
    // The map can only grow when a request lands, so every landing is a moment to check.
    const landings = [...new Set(hour.map(finished))].sort((left, right) => left - right);
    for (const at of landings) {
      // The whole minute the Worker answers with, reaching back before the hour began.
      const { records } = routingAt(at, undefined, DATASET);
      const count = (key) => new Set(records.map((record) => record[key])).size;
      assert.ok(count('client_agent') <= 3 && count('model') <= 3 && count('auth_index') <= 4, `a crowded minute at ${at}`);
    }
    for (let at = NOW - 3_600_000; at <= NOW; at += 5_000) {
      const { records, cooldowns } = routingAt(at, undefined, DATASET);
      assert.deepEqual(cooldowns, []);
      isSpread ||= [...new Set(records.map((record) => record.model))].some((model) => model !== 'gpt-6-astra' && credentialsOf(records, model).size > 1);
      isShared ||= [...new Set(records.map((record) => record.auth_index))].some((authIndex) => modelsOn(records, authIndex).size > 1);
      const clients = new Set(records.map((record) => record.client_agent));
      if (previous) {
        isJoined ||= [...clients].some((client) => !previous.has(client));
        isLeft ||= [...previous].some((client) => !clients.has(client));
      }
      previous = clients;
    }
    assert.ok(isSpread, 'no model spread over two credentials');
    assert.ok(isShared, 'no credential served two models');
    assert.ok(isJoined && isLeft, 'no client joined and left');
  });

  it('keeps concurrency small', () => {
    const records = attemptsBetween(NOW - 600_000, NOW, DATASET);
    let peak = 0;
    for (let at = NOW - 590_000; at < NOW; at += 100) {
      peak = Math.max(peak, records.filter((record) => record.timestamp_ms <= at && finished(record) > at).length);
    }
    assert.ok(peak >= 2 && peak <= 10, `peak concurrency ${peak}`);
  });

  it('signals every recorded attempt, merging a burst into one read', () => {
    const gapMs = 250;
    const signals = signalInstantsBetween(NOW, NOW + 600_000, DATASET, gapMs);
    const recorded = attemptsBetween(NOW, NOW + 600_000, DATASET).map(finished).filter((at) => at > NOW);
    for (let index = 1; index < signals.length; index++) {
      assert.ok(signals[index] - signals[index - 1] >= gapMs, `signals ${index - 1} and ${index} are closer than the gap`);
    }
    for (const at of recorded) {
      // The first signal at or after an attempt is the read that finds it, and it never
      // waits past the gap for one.
      const covering = signals.find((signal) => signal >= at);
      assert.ok(covering !== undefined && covering - at <= gapMs, `the attempt at ${at} is never read`);
    }
    assert.ok(signals.length < new Set(recorded).size, 'no burst was merged');
  });
});
