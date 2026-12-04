import { parseLogLine } from '../../src/shared/types/logs.ts';
import assert from 'node:assert/strict';
import dayjs, { configureTimeZone, formatGatewayTimestamp, getTimeZone, parseTimeZone, formatTimeZoneOffset, timeZoneOptions } from '../../src/shared/utils/time.ts';
import { dayKey } from '../../src/shared/types/audit.ts';
import { localDayOf } from '../../src/shared/types/tokenHeatmap.ts';
import { formatGmtOffsetLabel, formatShortDateTime } from '../../src/features/quota/quotaFormat.ts';
import { test } from 'vitest';

test('timezone', () => {
  const instant = Date.parse('2026-01-01T18:45:00Z');
  configureTimeZone('', 'Asia/Kathmandu');
  assert.equal(getTimeZone(), 'Asia/Kathmandu');
  assert.equal(dayjs(instant).format('YYYY-MM-DD HH:mm Z'), '2026-01-02 00:30 +05:45');
  assert.equal(dayKey(instant), '2026-01-02');
  assert.equal(localDayOf(instant), '2026-01-02');
  assert.equal(formatShortDateTime(instant), '01/02 00:30');
  assert.equal(formatGmtOffsetLabel(new Date(instant)), 'GMT+5:45');
  assert.equal(dayjs(instant).valueOf(), instant);
  assert.equal(dayjs.unix(instant / 1000).valueOf(), instant);
  configureTimeZone('America/New_York', 'Asia/Shanghai');
  assert.equal(dayjs(instant).format('HH:mm Z'), '13:45 -05:00');
  assert.equal(dayjs('2026-03-08').endOf('day').valueOf() - dayjs('2026-03-08').startOf('day').valueOf() + 1, 23 * 3600000);
  assert.equal(dayjs('2026-11-01').endOf('day').valueOf() - dayjs('2026-11-01').startOf('day').valueOf() + 1, 25 * 3600000);
  assert.equal(dayjs('15:30', 'HH:mm').format('HH:mm'), '15:30');
  assert.equal(parseTimeZone('Invalid/Timezone'), undefined);
  assert.throws(() => configureTimeZone('Invalid/Timezone'));
  assert.equal(getTimeZone(), 'America/New_York');
  configureTimeZone('', 'UTC');
  assert.equal(getTimeZone(), 'UTC');


  assert.equal(formatTimeZoneOffset('Asia/Kuala_Lumpur', instant), 'UTC+8');
  assert.equal(formatTimeZoneOffset('Asia/Kathmandu', instant), 'UTC+5:45');
  assert.equal(formatTimeZoneOffset('America/New_York', instant), 'UTC-5');
  assert.equal(formatTimeZoneOffset('America/New_York', Date.parse('2026-07-01T00:00:00Z')), 'UTC-4');
  const options = timeZoneOptions('Asia/Kuala_Lumpur', '', '服务器时区', instant);
  assert.equal(options[0].value, 'Asia/Kuala_Lumpur');
  assert.equal(options[0].label, 'Asia/Kuala_Lumpur (UTC+8) (服务器时区)');
  assert.equal(options.filter((option) => option.value === 'Asia/Kuala_Lumpur').length, 1);
  assert.ok(options.every((option) => option.label.includes('(UTC')));

  const unsupportedZone = 'Invalid/Timezone';
  assert.equal(formatTimeZoneOffset(unsupportedZone, instant), '', 'an unreadable offset is unknown, not UTC');
  const unsupportedOptions = timeZoneOptions('UTC', unsupportedZone, 'Console time zone', instant);
  assert.deepEqual(unsupportedOptions.find((option) => option.value === unsupportedZone), {
    value: unsupportedZone,
    label: unsupportedZone,
    offset: '',
    searchText: 'invalid/timezone',
  }, 'a stored zone remains selectable with its original value and no fabricated offset');
  assert.equal(unsupportedOptions.filter((option) => option.value === unsupportedZone).length, 1);
  assert.equal(unsupportedOptions.find((option) => option.value === 'UTC')?.offset, 'UTC+0');
  const unsupportedServerOptions = timeZoneOptions(unsupportedZone, unsupportedZone, 'Server time zone', instant);
  assert.equal(unsupportedServerOptions[0].label, `${unsupportedZone} (Server time zone)`);
  assert.equal(unsupportedServerOptions.filter((option) => option.value === unsupportedZone).length, 1);

  const originalFormatter = Intl.DateTimeFormat;
  let formatterCalls = 0;
  const unsupportedBrowserZone = 'Asia/Manila';
  Intl.DateTimeFormat = new Proxy(originalFormatter, {
    construct(target, argumentsList) {
      formatterCalls += 1;
      if (argumentsList[1]?.timeZone === unsupportedBrowserZone) {
        throw new RangeError('The browser does not support this stored zone');
      }
      return Reflect.construct(target, argumentsList);
    },
  });
  try {
    const nextMinute = instant + 60000;
    const first = timeZoneOptions('Asia/Kuala_Lumpur', '', 'Server time zone', nextMinute);
    assert.ok(formatterCalls > 100);
    assert.equal(first.find((option) => option.value === unsupportedBrowserZone)?.offset, '');
    formatterCalls = 0;
    const second = timeZoneOptions('Asia/Kuala_Lumpur', unsupportedBrowserZone, 'Server time zone', nextMinute);
    assert.equal(formatterCalls, 0, 'reopening or changing selection reuses cached offsets, including unreadable zones');
    assert.equal(second.find((option) => option.value === unsupportedBrowserZone)?.label, unsupportedBrowserZone);
    assert.equal(second.find((option) => option.value === 'America/New_York')?.offset, 'UTC-5');
    assert.equal(first[0].label, second[0].label);
  } finally { Intl.DateTimeFormat = originalFormatter; }

  const isoLog = '2026-01-01T18:45:00Z INFO request complete';
  assert.equal(parseLogLine(isoLog).timestamp, '2026-01-01T18:45:00Z');
  assert.equal(parseLogLine(isoLog).raw, isoLog);
  const offsetLog = '[2026-01-02 02:45:00+08:00] [req] [INFO] [app] complete';
  assert.equal(parseLogLine(offsetLog).timestamp, '2026-01-02 02:45:00+08:00');
});

test('gateway log timestamps without offsets preserve their source wall clock', () => {
  const raw = '[2026-11-02 14:12:18] [req-440] [warn ] [gin_logger.go:111] 401 | 0s | 192.0.2.1 | GET "/v1/responses"';
  const parts = parseLogLine(raw);
  assert.ok(parts.timestamp);

  try {
    for (const [selected, server] of [
      ['Asia/Shanghai', 'UTC'],
      ['America/New_York', 'Asia/Shanghai'],
      ['', 'Asia/Kathmandu'],
    ]) {
      configureTimeZone(selected, server);
      assert.equal(formatGatewayTimestamp(parts.timestamp), '2026-11-02 14:12:18');
      assert.equal(formatGatewayTimestamp('2026-11-02T14:12:18.123'), '2026-11-02T14:12:18.123');
      assert.equal(parts.raw, raw);
    }
  } finally {
    configureTimeZone('', 'UTC');
  }
});

test('gateway timestamps with explicit offsets convert to the display timezone', () => {
  try {
    configureTimeZone('Asia/Shanghai', 'UTC');
    assert.equal(formatGatewayTimestamp('2026-11-02T14:12:18Z'), '2026-11-02 22:12:18');
    assert.equal(formatGatewayTimestamp('2026-11-02T14:12:18+08:00'), '2026-11-02 14:12:18');
    assert.equal(formatGatewayTimestamp('2026-11-02 14:12:18+0800'), '2026-11-02 14:12:18');
    assert.equal(formatGatewayTimestamp('2026-11-02T14:12:18-05:00'), '2026-11-03 03:12:18');

    configureTimeZone('America/New_York', 'Asia/Shanghai');
    assert.equal(formatGatewayTimestamp('2026-01-01T18:45:00Z'), '2026-01-01 13:45:00');
    assert.equal(formatGatewayTimestamp('2026-01-02 02:45:00+08:00'), '2026-01-01 13:45:00');

    configureTimeZone('', 'Asia/Kathmandu');
    assert.equal(formatGatewayTimestamp('2026-11-02T14:12:18Z'), '2026-11-02 19:57:18');
    for (const invalid of ['not a timestamp', 'not a timestampZ', '2026-11-02T14:12:18+99:00']) {
      assert.equal(formatGatewayTimestamp(invalid), invalid);
    }

    // Midnight & spring-forward DST gaps resolve monotonically forward into the selected civil day,
    // never slipping backward into the preceding hour or previous day.
    configureTimeZone('America/Santiago', 'UTC');
    assert.equal(dayjs('2026-09-06 00:00').format('YYYY-MM-DD HH:mm Z'), '2026-09-06 01:00 -03:00');
    assert.equal(dayjs('2026-09-06').startOf('day').format('YYYY-MM-DD HH:mm Z'), '2026-09-06 01:00 -03:00');
    assert.equal(
      dayjs('2026-09-06').endOf('day').valueOf() - dayjs('2026-09-06').startOf('day').valueOf() + 1,
      23 * 3_600_000,
    );

    configureTimeZone('America/New_York', 'UTC');
    assert.equal(dayjs('2026-03-08 02:30').format('YYYY-MM-DD HH:mm Z'), '2026-03-08 03:00 -04:00');
    assert.ok(dayjs('2026-03-08 01:59').valueOf() < dayjs('2026-03-08 02:30').valueOf());
    assert.ok(dayjs('2026-03-08 02:30').valueOf() <= dayjs('2026-03-08 03:00').valueOf());
  } finally {
    configureTimeZone('', 'UTC');
  }
});
