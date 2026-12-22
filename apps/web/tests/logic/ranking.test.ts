import assert from 'node:assert/strict';
import { test } from 'vitest';
import {
  BOARD_METRIC_KIND,
  RANKING_PAGE_SIZE,
  RANKING_VIRTUAL_OVERSCAN_ROWS,
  RANKING_VIRTUAL_STRIDE_ROWS,
  computePreviewModelShares,
  computeRankingMetricRatio,
  computeRankingVirtualWindow,
  createRankingMetricRatioFn,
  describeRankingRollover,
  describeRankingWindow,
  filterRankingEntries,
  formatCompactServerId,
  formatRankingCost,
  formatRankingCount,
  formatRankingDuration,
  formatRankingExactCount,
  formatRankingExactMetric,
  formatRankingMetric,
  formatRankingPercent,
  formatRankingUTCDay,
  hasRankingSnapshotMismatch,
  indexRankingReadings,
  isRankingBoard,
  isRankingScrollInsideBand,
  mergeRankingLeaderboardPages,
  mergeRefreshedRankingPages,
  nextRankingPageOffset,
  rankingNeighborGap,
  rankingTopPercent,
  isRankingPeriod,
  nextRankingUTCDayStartMS,
  rankingDayTone,
  rankingParticipationTone,
  rankingUTCDayStaleTime,
  type RankingLeaderboardEntry,
  type RankingLeaderboardResponse,
} from '../../src/shared/types/ranking.ts';
import { resolveRankingClient } from '../../src/features/ranking/rankingClients.tsx';

test('formatRankingCount scales decimal int64 strings with BigInt precision above MAX_SAFE_INTEGER', () => {
  assert.equal(formatRankingCount('0', 'en-compact', 'en'), '0');
  assert.equal(formatRankingCount('999', 'en-compact', 'en'), '999');
  assert.equal(formatRankingCount('1500', 'en-compact', 'en'), '1.50 K');
  assert.equal(formatRankingCount('248000000', 'en-compact', 'en'), '248.00 M');
  assert.equal(formatRankingCount('1250000000000', 'en-compact', 'en'), '1.25 T');
  // 2^60 = 1152921504606846976 (above Number.MAX_SAFE_INTEGER)
  assert.equal(formatRankingExactCount('1152921504606846976'), '1,152,921,504,606,846,976');
  assert.equal(formatRankingCount('1152921504606846976', 'full', 'en'), '1,152,921,504,606,846,976');
  assert.equal(formatRankingCount('1152921504606846976', 'en-compact', 'en'), '1152921.50 T');
  assert.equal(formatRankingCount('248000000', 'zh', 'zh'), '2.48 亿');
  assert.equal(formatRankingCount('25000', 'zh', 'zh'), '2.50 万');
  assert.equal(formatRankingCount('25000', 'zh', 'en'), '25.00 K');
  assert.equal(formatRankingCount(null), '—');
});

test('describeRankingWindow names the covered UTC days from the service\'s half-open bounds', () => {
  // `end` is exclusive: a day is one date, a closed period ends the day before `end`.
  assert.deepEqual(describeRankingWindow('today', '2026-11-30', '2026-12-01', '2026'),
    { key: 'ranking.table.utc_day', params: { day: '11-30' } });
  assert.deepEqual(describeRankingWindow('week', '2026-11-23', '2026-11-30', '2026'),
    { key: 'ranking.table.utc_window', params: { start: '11-23', end: '11-29' } });
  // A period outside the reference year keeps its years; the running year is named as a year.
  assert.deepEqual(describeRankingWindow('month', '2026-12-01', '2027-01-01', '2027'),
    { key: 'ranking.table.utc_window', params: { start: '2026-12-01', end: '2026-12-31' } });
  assert.deepEqual(describeRankingWindow('year', '2026-01-01', '2027-01-01', '2026'),
    { key: 'ranking.table.utc_year', params: { year: '2026' } });
  // `all` starts at the 0001-01-01 sentinel and names no window.
  assert.equal(describeRankingWindow('all', '0001-01-01', null, '2026'), null);
  // A bound shaped like a date that no calendar has names no window instead of throwing.
  assert.equal(describeRankingWindow('week', '2026-11-23', '2026-13-40', '2026'), null);
});

test('describeRankingRollover counts down to the next UTC cut of each rolling period', () => {
  // Tuesday 2026-12-01 14:06:30 UTC.
  const now = Date.UTC(2026, 11, 1, 14, 6, 30);
  assert.deepEqual(describeRankingRollover('today', now), {
    atMS: Date.UTC(2026, 11, 2),
    phraseKey: 'ranking.rollover.closes',
    countdown: { key: 'ranking.rollover.hours', params: { h: 9, m: 54 } },
  });
  assert.equal(describeRankingRollover('yesterday', now)?.phraseKey, 'ranking.rollover.next');
  // Weeks turn on Monday, months on the first, both at 00:00 UTC.
  assert.deepEqual(describeRankingRollover('week', now)?.countdown, { key: 'ranking.rollover.days', params: { d: 5, h: 9 } });
  assert.equal(describeRankingRollover('week', Date.UTC(2026, 10, 30))?.atMS, Date.UTC(2026, 11, 7));
  assert.equal(describeRankingRollover('month', now)?.atMS, Date.UTC(2027, 0, 1));
  // The last seconds still read as a minute.
  assert.deepEqual(describeRankingRollover('today', Date.UTC(2026, 11, 1, 23, 59, 50))?.countdown,
    { key: 'ranking.rollover.minutes', params: { m: 1 } });
  assert.equal(describeRankingRollover('year', now), null);
  assert.equal(describeRankingRollover('all', now), null);
});

test('formatRankingUTCDay and rankingUTCDayStaleTime bound freshness at 00:00 UTC', () => {
  assert.equal(formatRankingUTCDay(Date.UTC(2026, 11, 1, 23, 59, 55)), '2026-12-01');
  assert.equal(formatRankingUTCDay(Date.UTC(2026, 11, 2, 0, 0, 0)), '2026-12-02');
  assert.equal(formatRankingUTCDay(0), '');
  assert.equal(formatRankingUTCDay(Number.NaN), '');

  assert.equal(nextRankingUTCDayStartMS(Date.UTC(2026, 11, 1, 23, 59, 55)), Date.UTC(2026, 11, 2, 0, 0, 0));
  assert.equal(nextRankingUTCDayStartMS(Date.UTC(2026, 11, 2, 0, 0, 0)), Date.UTC(2026, 11, 3, 0, 0, 0));

  const staleTime = rankingUTCDayStaleTime(15_000);
  // Before first fetch or midday, keep the full freshness window.
  assert.equal(staleTime({ state: { dataUpdatedAt: 0 } }), 15_000);
  assert.equal(staleTime({ state: { dataUpdatedAt: Date.UTC(2026, 11, 1, 14, 0, 0) } }), 15_000);
  // Five seconds before UTC midnight, freshness ends right at 00:00:00.000 UTC.
  assert.equal(staleTime({ state: { dataUpdatedAt: Date.UTC(2026, 11, 1, 23, 59, 55) } }), 5_000);
  assert.equal(staleTime({ state: { dataUpdatedAt: Date.UTC(2026, 11, 2, 0, 0, 0) } }), 15_000);
});

test('formatRankingDuration mirrors upstream adaptive millisecond formatting', () => {
  assert.equal(formatRankingDuration(null), '—');
  assert.equal(formatRankingDuration('0'), '0 ms');
  assert.equal(formatRankingDuration('0.45'), '<1 ms');
  assert.equal(formatRankingDuration('0.004'), '<1 ms');
  assert.equal(formatRankingDuration('0.00'), '0 ms');
  assert.equal(formatRankingDuration('312.40'), '312 ms');
  assert.equal(formatRankingDuration('1540.00'), '1.54 s');
  assert.equal(formatRankingDuration('12450.00'), '12.5 s');
  assert.equal(formatRankingDuration('65000.00'), '1 m 05 s');
  assert.equal(formatRankingDuration('3720000'), '1 h 02 m');
  assert.equal(formatRankingDuration('90000000'), '1 d 1 h');
});

test('metric formatters, board/period guards, and status tones cover all cases', () => {
  assert.equal(isRankingBoard('cost'), true);
  assert.equal(isRankingBoard('ttft'), true);
  // The retired composite board is no longer a board the console asks for.
  assert.equal(isRankingBoard('overall'), false);
  assert.equal(isRankingBoard('invalid'), false);
  assert.equal(isRankingPeriod('today'), true);
  assert.equal(isRankingPeriod('all'), true);
  assert.equal(isRankingPeriod('decade'), false);

  assert.equal(BOARD_METRIC_KIND.cost, 'currency');
  assert.equal(BOARD_METRIC_KIND.usage, 'count');
  assert.equal(BOARD_METRIC_KIND.cache, 'percent');
  assert.equal(BOARD_METRIC_KIND.success, 'points');
  assert.equal(BOARD_METRIC_KIND.ttft, 'duration');

  assert.equal(formatRankingPercent('99.45'), '99.45%');
  assert.equal(formatRankingPercent(null), '—');
  assert.equal(formatRankingMetric('94.62', 'points', { pointsUnit: 'pts' }), '94.62 pts');
  assert.equal(formatRankingExactMetric('312.40', 'duration'), '312.40 ms');

  assert.equal(rankingParticipationTone('active', true), 'success');
  assert.equal(rankingParticipationTone('active', false), 'neutral');
  assert.equal(rankingParticipationTone('pending_oauth', false), 'accent');
  assert.equal(rankingParticipationTone('server_id_mismatch', false), 'warn');
  assert.equal(rankingParticipationTone('disabled', false), 'danger');
  assert.equal(rankingParticipationTone('auth_invalid', false), 'danger');

  assert.equal(rankingDayTone('synced'), 'success');
  assert.equal(rankingDayTone('conflict'), 'warn');
  assert.equal(rankingDayTone('regression_hold'), 'warn');
  assert.equal(rankingDayTone('error'), 'danger');
  assert.equal(rankingDayTone('expired'), 'neutral');
});

test('formatRankingCost reads published USD in the display currency, compact from a million', () => {
  assert.equal(formatRankingCost('1234.5'), '$1,234.50');
  assert.equal(formatRankingCost('999999.99'), '$999,999.99');
  assert.equal(formatRankingCost('1234567.89'), '$1.23 M');
  assert.equal(formatRankingCost('2500000000.00'), '$2.50 B');
  // A narrow place compacts from a thousand.
  assert.equal(formatRankingCost('123456.78', undefined, 1e3), '$123.46 K');
  assert.equal(formatRankingCost('999.99', undefined, 1e3), '$999.99');
  assert.equal(formatRankingCost('100.00', { code: 'CNY', rate: 7.2 }), '¥720.00');
  // A missing rate has no reading rather than passing USD off at 1:1.
  assert.equal(formatRankingCost('100.00', { code: 'CNY', rate: null }), '—');
  assert.equal(formatRankingCost(null), '—');
  // The exact form keeps every cent of a figure past float64's integer range.
  assert.equal(formatRankingExactMetric('90071992547409.93', 'currency'), '$90,071,992,547,409.93');
  assert.equal(formatRankingMetric('12.30', 'currency'), '$12.30');
});

test('indexRankingReadings keys only boards in the drawn UTC window by seat', () => {
  const board = (name: RankingLeaderboardResponse['board'], period: RankingLeaderboardResponse['period'], metric: string): RankingLeaderboardResponse => ({
    board: name, period, start: '2026-12-03', end: '2026-12-04', generated_at: '2026-12-03T00:00:00Z', total_entries: 1,
    entries: [{ rank: 1, client_id: 'cli_a', display_name: 'Alice', avatar_id: '1', metric }],
  });
  const detached = { ...board('usage', 'today', '900'), my_entry: { rank: 140, client_id: 'cli_me', display_name: 'Me', avatar_id: '2', metric: '7' } };
  const readings = indexRankingReadings([
    { ...board('cost', 'today', '12.00'), generated_at: '2026-12-03T00:05:00Z' },
    detached,
    board('cache', 'week', '50.00'),
    { ...board('success', 'today', '99.00'), start: '2026-12-02' },
    { ...board('ttft', 'today', '300'), end: null },
  ], detached);
  assert.equal(readings.cost?.get('cli_a')?.metric, '12.00');
  // The reader's own standing outside the published entries keeps its place.
  assert.equal(readings.usage?.get('cli_me')?.rank, 140);
  assert.equal(readings.cost?.get('cli_b'), undefined);
  assert.equal(readings.cache, undefined);
  assert.equal(readings.success, undefined);
  assert.equal(readings.ttft, undefined);
});

test('rankingNeighborGap measures the race to the place above, or the lead over the runner-up', () => {
  const entry = (client_id: string, rank: number, metric: string): RankingLeaderboardEntry => ({ rank, client_id, display_name: client_id, avatar_id: '1', metric });
  const cost = [entry('a', 1, '502.64'), entry('b', 2, '330.47'), entry('c', 3, '330.47'), entry('d', 4, '12.00')];
  assert.deepEqual(rankingNeighborGap(cost, 'a', 'cost'), { kind: 'ahead', neighbor: cost[1], gap: '172.17' });
  assert.deepEqual(rankingNeighborGap(cost, 'd', 'cost'), { kind: 'behind', neighbor: cost[2], gap: '318.47' });
  assert.deepEqual(rankingNeighborGap(cost, 'c', 'cost'), { kind: 'tied', neighbor: cost[1] });
  // Token counts stay whole, exact past float64's integer range.
  const usage = [entry('a', 1, '9007199254740993'), entry('b', 2, '1')];
  assert.deepEqual(rankingNeighborGap(usage, 'b', 'usage'), { kind: 'behind', neighbor: usage[0], gap: '9007199254740992' });
  assert.equal(rankingNeighborGap(cost, 'missing', 'cost'), null);
  assert.equal(rankingNeighborGap([cost[0]!], 'a', 'cost'), null);

  assert.equal(rankingTopPercent(1, 10), 10);
  assert.equal(rankingTopPercent(14, 29), 49);
  // An exact share stays exact rather than rounding up off a float just above it.
  assert.equal(rankingTopPercent(7, 100), 7);
  assert.equal(rankingTopPercent(14, 100), 14);
  assert.equal(rankingTopPercent(12, 10), null);
  assert.equal(rankingTopPercent(1, 500), 1);
  assert.equal(rankingTopPercent(0, 10), null);
});

test('filterRankingEntries matches display name, client id, or #rank', () => {
  const entries: RankingLeaderboardEntry[] = [
    { rank: 1, client_id: 'cli_a', display_name: 'Alice', avatar_id: '01', metric: '95.00' },
    { rank: 2, client_id: 'cli_b', display_name: 'BobGateway', avatar_id: '02', metric: '90.00' },
  ];
  assert.equal(filterRankingEntries(entries, '').length, 2);
  assert.deepEqual(filterRankingEntries(entries, 'bob').map((e) => e.client_id), ['cli_b']);
  assert.deepEqual(filterRankingEntries(entries, '#1').map((e) => e.client_id), ['cli_a']);
  assert.deepEqual(filterRankingEntries(entries, 'cli_b').map((e) => e.client_id), ['cli_b']);
});

test('computeRankingMetricRatio and computePreviewModelShares stay truthful across boards and BigInt volumes', () => {
  assert.equal(computeRankingMetricRatio('617.25', 'cost', '1234.50'), 0.5);
  assert.equal(computeRankingMetricRatio('0.00', 'cost', '1234.50'), 0);
  assert.equal(computeRankingMetricRatio('80.00', 'cache', '90.00'), 0.8);
  assert.equal(computeRankingMetricRatio('95.50', 'success', '99.00'), 0.955);
  assert.equal(computeRankingMetricRatio('1152921504606846976', 'usage', '2305843009213693952'), 0.5);
  assert.equal(computeRankingMetricRatio('200.00', 'ttft', '200.00'), 1);
  assert.equal(computeRankingMetricRatio('400.00', 'ttft', '200.00'), 0.5);
  assert.equal(computeRankingMetricRatio('0', 'ttft', '0'), 1);

  const shares = computePreviewModelShares([
    {
      model: 'm-a', total_tokens: '750', input_tokens: '500', output_tokens: '250',
      cache_read_tokens: '0', cache_write_tokens: '0', reasoning_tokens: '0',
      request_count: '10', success_count: '10', ttft_avg_ms: 200, ttft_samples: '10',
      latency_avg_ms: 900, latency_samples: '10',
    },
    {
      model: 'm-b', total_tokens: '250', input_tokens: '200', output_tokens: '50',
      cache_read_tokens: '0', cache_write_tokens: '0', reasoning_tokens: '0',
      request_count: '5', success_count: '5', ttft_avg_ms: 300, ttft_samples: '5',
      latency_avg_ms: 1100, latency_samples: '5',
    },
  ]);
  assert.equal(shares[0]?.barRatio, 1);
  assert.equal(shares[0]?.sharePercent, '75.0%');
  assert.equal(shares[1]?.sharePercent, '25.0%');
  assert.equal(formatCompactServerId('6fdde7d5-d126-4717-8a56-74a7d03bbf5d'), '6fdde7d5\u2026d03bbf5d');
});

test('resolveRankingClient resolves known client slugs including ECPA aliases and ignores unknown or inherited keys', () => {
  assert.equal(resolveRankingClient('oh-my-cpa')?.name, 'Oh-My-CPA');
  assert.equal(resolveRankingClient('keeper')?.name, 'Keeper');
  const ecpa = resolveRankingClient('easy-cliproxyapi');
  assert.equal(ecpa?.name, 'EasyCLIProxyAPI');
  assert.equal(resolveRankingClient('ecpa'), ecpa);
  assert.equal(resolveRankingClient('homelab-panel'), undefined);
  assert.equal(resolveRankingClient('toString'), undefined);
});

test('rankingNeighborGap supports fallback neighbor on top-50 sliced boards and ratio factory matches computeRankingMetricRatio', () => {
  assert.equal(RANKING_PAGE_SIZE, 50);
  const entry = (client_id: string, rank: number, metric: string): RankingLeaderboardEntry => ({
    rank, client_id, display_name: client_id, avatar_id: '1', metric,
  });
  const top50 = Array.from({ length: 50 }, (_, i) => entry(`c_${i + 1}`, i + 1, String((100 - i) * 1000)));
  const mine = entry('c_75', 75, '25000');
  const above = entry('c_74', 74, '26000');
  assert.deepEqual(rankingNeighborGap(top50, 'c_75', 'usage', mine, above), {
    kind: 'behind',
    neighbor: above,
    gap: '1000',
  });
  assert.equal(rankingNeighborGap(top50, 'c_75', 'usage', mine, null), null);

  const usageRatio = createRankingMetricRatioFn('usage', '2305843009213693952');
  assert.equal(usageRatio('1152921504606846976'), computeRankingMetricRatio('1152921504606846976', 'usage', '2305843009213693952'));
  const costRatio = createRankingMetricRatioFn('cost', '1234.50');
  assert.equal(costRatio('617.25'), 0.5);
  const ttftRatio = createRankingMetricRatioFn('ttft', '200.00');
  assert.equal(ttftRatio('400.00'), 0.5);
});

test('nextRankingPageOffset and mergeRankingLeaderboardPages handle paged infinite scroll, shifted ranks, and static exports', () => {
  const mkEntry = (rank: number, id = `c_${rank}`): RankingLeaderboardEntry => ({
    rank, client_id: id, display_name: id, avatar_id: '1', metric: String((200 - rank) * 100),
  });
  const mkPage = (entries: RankingLeaderboardEntry[], total: number): RankingLeaderboardResponse => ({
    board: 'usage',
    period: 'today',
    start: '2026-04-20',
    end: '2026-04-21',
    generated_at: '2026-04-20T12:00:00Z',
    total_entries: total,
    entries,
  });

  const page0 = mkPage(Array.from({ length: 50 }, (_, i) => mkEntry(i + 1)), 120);
  assert.equal(nextRankingPageOffset(page0, [page0], 0, 50), 50);

  // Page 1 overlaps client c_50 due to rank shift between fetches; merge deduplicates cleanly.
  const page1 = mkPage([mkEntry(50, 'c_50'), ...Array.from({ length: 49 }, (_, i) => mkEntry(i + 51))], 120);
  assert.equal(nextRankingPageOffset(page1, [page0, page1], 50, 50), 100);
  const merged = mergeRankingLeaderboardPages([page0, page1]);
  assert.equal(merged?.entries.length, 99);
  assert.equal(merged?.total_entries, 120);

  // Short final page stops infinite scroll.
  const page2 = mkPage(Array.from({ length: 20 }, (_, i) => mkEntry(i + 101)), 120);
  assert.equal(nextRankingPageOffset(page2, [page0, page1, page2], 100, 50), undefined);

  // Static/demo response returning all rows at once stops on page 0.
  const demoFull = mkPage(Array.from({ length: 50 }, (_, i) => mkEntry(i + 1)), 50);
  assert.equal(nextRankingPageOffset(demoFull, [demoFull], 0, 50), undefined);

  // Guard against mock/static server that repeats page 0 despite offset.
  assert.equal(nextRankingPageOffset(page0, [page0, page0], 50, 50), undefined);

  // Pages from a newer upstream snapshot must not be stitched onto page 0.
  const newerSnapshotPage1: RankingLeaderboardResponse = {
    ...page1,
    generated_at: '2026-04-20T12:05:00Z',
  };
  assert.equal(hasRankingSnapshotMismatch([page0, page1]), false);
  assert.equal(hasRankingSnapshotMismatch([page0, newerSnapshotPage1]), true);
  assert.equal(nextRankingPageOffset(newerSnapshotPage1, [page0, newerSnapshotPage1], 50, 50), undefined);
  assert.equal(mergeRankingLeaderboardPages([page0, newerSnapshotPage1]), page0);

  // Content-derived snapshot_version catches standings changes even when generated_at is reused.
  const versionedPage0: RankingLeaderboardResponse = { ...page0, snapshot_version: 'snap-v1' };
  const versionedPage1Same: RankingLeaderboardResponse = { ...page1, snapshot_version: 'snap-v1' };
  const versionedPage1Changed: RankingLeaderboardResponse = { ...page1, snapshot_version: 'snap-v2' };
  assert.equal(hasRankingSnapshotMismatch([versionedPage0, versionedPage1Same]), false);
  assert.equal(hasRankingSnapshotMismatch([versionedPage0, versionedPage1Changed]), true);
  assert.equal(mergeRankingLeaderboardPages([versionedPage0, versionedPage1Changed]), versionedPage0);

  // Refresh retains loaded tail pages and offsets when the snapshot is unchanged, propagates
  // updated/cleared reader metadata onto retained tails, and resets when the snapshot changes.
  const boundPage0: RankingLeaderboardResponse = {
    ...versionedPage0,
    my_client_id: 'c_75',
    my_entry: mkEntry(75),
    my_neighbor: mkEntry(74),
  };
  const boundPage1: RankingLeaderboardResponse = {
    ...versionedPage1Same,
    my_client_id: 'c_75',
    my_entry: mkEntry(75),
    my_neighbor: mkEntry(74),
  };
  const refreshedSame = mergeRefreshedRankingPages(
    { pages: [boundPage0, boundPage1], pageParams: [0, 50] },
    { ...versionedPage0, my_client_id: 'c_1', my_entry: mkEntry(1), my_neighbor: mkEntry(2) },
    false,
  );
  assert.deepEqual(refreshedSame.pageParams, [0, 50]);
  assert.equal(refreshedSame.pages.length, 2);
  assert.equal(refreshedSame.pages[0]?.my_client_id, 'c_1');
  assert.equal(refreshedSame.pages[1]?.entries, boundPage1.entries);
  const mergedRefreshedSame = mergeRankingLeaderboardPages(refreshedSame.pages);
  assert.equal(mergedRefreshedSame?.my_client_id, 'c_1');
  assert.equal(mergedRefreshedSame?.my_entry?.rank, 1);
  assert.equal(mergedRefreshedSame?.entries.length, 99);

  // Clearing reader binding in another tab must clear stale reader metadata on retained tail pages.
  const refreshedUnbound = mergeRefreshedRankingPages(
    { pages: [boundPage0, boundPage1], pageParams: [0, 50] },
    { ...versionedPage0, my_client_id: undefined, my_entry: undefined, my_neighbor: undefined },
    false,
  );
  assert.deepEqual(refreshedUnbound.pageParams, [0, 50]);
  assert.equal(refreshedUnbound.pages.length, 2);
  const mergedRefreshedUnbound = mergeRankingLeaderboardPages(refreshedUnbound.pages);
  assert.equal(mergedRefreshedUnbound?.my_client_id, undefined);
  assert.equal(mergedRefreshedUnbound?.my_entry, undefined);
  assert.equal(mergedRefreshedUnbound?.my_neighbor, undefined);
  assert.equal(mergedRefreshedUnbound?.entries.length, 99);

  const refreshedChanged = mergeRefreshedRankingPages(
    { pages: [versionedPage0, versionedPage1Same], pageParams: [0, 50] },
    { ...versionedPage0, snapshot_version: 'snap-v2' },
    false,
  );
  assert.deepEqual(refreshedChanged.pageParams, [0]);
  assert.equal(refreshedChanged.pages.length, 1);
  assert.equal(refreshedChanged.pages[0]?.snapshot_version, 'snap-v2');
});

test('computeRankingVirtualWindow quantizes row ranges into invariant stride bands with full overscan coverage', () => {
  const empty = computeRankingVirtualWindow({
    count: 0,
    rowHeight: 44,
    scrollTop: 0,
    scrollMargin: 400,
    viewportHeight: 800,
  });
  assert.equal(empty.startIndex, 0);
  assert.equal(empty.endIndex, -1);
  assert.equal(empty.totalHeight, 0);
  assert.equal(isRankingScrollInsideBand(empty.band, { count: 0, rowHeight: 44, scrollTop: 500, scrollMargin: 400, viewportHeight: 800 }), true);

  const count = 200;
  const rowHeight = 44;
  const scrollMargin = 480;
  const viewportHeight = 880;
  const overscan = RANKING_VIRTUAL_OVERSCAN_ROWS;
  const stride = RANKING_VIRTUAL_STRIDE_ROWS;

  const first = computeRankingVirtualWindow({ count, rowHeight, scrollTop: 0, scrollMargin, viewportHeight });
  assert.equal(first.startIndex, 0);
  assert.equal(first.totalHeight, count * rowHeight);
  assert.equal(first.band.minScrollTop, Number.NEGATIVE_INFINITY);
  assert.equal(first.band.maxScrollTop, scrollMargin + (stride + overscan) * rowHeight);

  // Every scrollTop strictly inside the active stride band keeps the exact same (startIndex, endIndex)
  // and keeps at least `overscan` rows rendered above and below the visible viewport.
  for (let scrollTop = 0; scrollTop <= count * rowHeight + scrollMargin; scrollTop += 37) {
    const win = computeRankingVirtualWindow({ count, rowHeight, scrollTop, scrollMargin, viewportHeight });
    const visibleFirst = Math.max(0, Math.floor((scrollTop - scrollMargin) / rowHeight));
    const visibleLast = Math.min(count - 1, Math.ceil((scrollTop - scrollMargin + viewportHeight) / rowHeight) - 1);
    if (visibleLast >= 0 && visibleFirst < count) {
      assert.ok(win.startIndex <= Math.max(0, visibleFirst - overscan), `top overscan at scrollTop=${scrollTop}`);
      assert.ok(win.endIndex >= Math.min(count - 1, visibleLast + overscan), `bottom overscan at scrollTop=${scrollTop}`);
    }
    const probeOffsets = [
      Number.isFinite(win.band.minScrollTop) ? win.band.minScrollTop + 1 : 0,
      Number.isFinite(win.band.maxScrollTop) ? win.band.maxScrollTop - 1 : scrollTop + 1000,
    ];
    for (const probe of probeOffsets) {
      assert.equal(
        isRankingScrollInsideBand(win.band, { count, rowHeight, scrollTop: probe, scrollMargin, viewportHeight }),
        true,
      );
      const recomputed = computeRankingVirtualWindow({ count, rowHeight, scrollTop: probe, scrollMargin, viewportHeight });
      assert.equal(recomputed.startIndex, win.startIndex);
      assert.equal(recomputed.endIndex, win.endIndex);
    }
  }

  // Changing count, rowHeight, scrollMargin, or viewportHeight invalidates the cached stride band.
  assert.equal(isRankingScrollInsideBand(first.band, { count: count + 50, rowHeight, scrollTop: 100, scrollMargin, viewportHeight }), false);
  assert.equal(isRankingScrollInsideBand(first.band, { count, rowHeight: 48, scrollTop: 100, scrollMargin, viewportHeight }), false);
  assert.equal(isRankingScrollInsideBand(first.band, { count, rowHeight, scrollTop: 100, scrollMargin: scrollMargin + 20, viewportHeight }), false);
  assert.equal(isRankingScrollInsideBand(first.band, { count, rowHeight, scrollTop: 100, scrollMargin, viewportHeight: 720 }), false);
});
