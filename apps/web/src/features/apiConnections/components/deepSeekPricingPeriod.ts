import { wallClockIn } from '../../../shared/types/pricingDisplay';
import { formatCivilYMD } from '../../../shared/types/pricingHolidays';
import type { DeepSeekHolidayYear } from '../../../shared/types/providers';

export type DeepSeekPricingPeriod = 'peak' | 'offPeak' | 'unknown';

export function deepSeekPricingPeriod(nowMS: number, calendars: readonly DeepSeekHolidayYear[] | undefined): DeepSeekPricingPeriod {
  // DeepSeek's billing clock is independent of the console and browser display zones.
  const wall = wallClockIn(nowMS, 'Asia/Shanghai');
  if (!wall) return 'unknown';

  // DeepSeek explicitly treats every weekend as off-peak, even if it is a makeup workday.
  if (wall.isoWeekday >= 6) return 'offPeak';

  const { minute, ymd } = wall;
  const isPeakWindow = (minute >= 9 * 60 && minute < 12 * 60) || (minute >= 14 * 60 && minute < 18 * 60);
  if (!isPeakWindow) return 'offPeak';

  const calendar = calendars?.find((entry) => entry.year === Math.floor(ymd / 10_000));
  if (!calendar) return 'unknown';
  return calendar.off_days.includes(formatCivilYMD(ymd)) ? 'offPeak' : 'peak';
}
