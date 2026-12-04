import React from 'react';
import { StatusLabel } from '../../../../shared/components/common/StatusLabel';
import { useT } from '../../../../shared/i18n';
import type { UsageRoutingCooldown } from '../../../../shared/types/usageRouting';
import { getDateTimeFormatter } from '../../../../shared/utils/dateTimeFormat';
import { formatRemaining } from './routingIdentity';

const UNIT_KEYS = { s: 'routing.unit_s', min: 'routing.unit_min', h: 'routing.unit_h' } as const;

function causeOf(t: ReturnType<typeof useT>, cooldown: UsageRoutingCooldown): string {
  return cooldown.quota_exceeded
    ? t('routing.quota_exceeded')
    : cooldown.status_code === 429
      ? t('routing.rate_limited')
      : t('routing.resting');
}

/** A rest's cause and countdown as one sentence, for the label that ticks on the card. */
function cooldownText(t: ReturnType<typeof useT>, cooldown: UsageRoutingCooldown, nowMs: number): string {
  const remaining = formatRemaining(cooldown.until_at_ms - nowMs);
  return t('routing.back_in', { cause: causeOf(t, cooldown), value: remaining.value, unit: t(UNIT_KEYS[remaining.unit]) });
}

/**
 * A rest's cause and the clock time it ends, in the console's time zone, for a compact card's readout.
 * A readout is drawn when it opens and holds still while open, so it names the time the credential
 * comes back rather than a countdown that would go stale on screen. `skewMs` moves the server's
 * instant onto this browser's clock.
 */
export function cooldownUntilText(t: ReturnType<typeof useT>, cooldown: UsageRoutingCooldown, skewMs: number, timeZone: string): string {
  const time = getDateTimeFormatter('en-GB', { timeZone, hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
    .format(cooldown.until_at_ms - skewMs);
  return t('routing.back_at', { cause: causeOf(t, cooldown), time });
}

/**
 * Local visibility-aware ticker scoped strictly to mounted cooldown badges so the parent
 * `RoutingPanel` and `RoutingMap` never re-render every second just to advance a countdown label.
 */
function useCooldownNow(initialNowMs: number, skewMs: number, untilAtMs: number): number {
  const [nowMs, setNowMs] = React.useState(initialNowMs);

  React.useEffect(() => {
    setNowMs(Date.now() + skewMs);
  }, [initialNowMs, skewMs]);

  React.useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const schedule = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return;
      const current = Date.now() + skewMs;
      setNowMs(current);
      const remainingMs = untilAtMs - current;
      if (remainingMs <= 0) return;
      // Cooldowns shown in seconds (under 120s) step each second; longer cooldowns step every 15s.
      const stepMs = remainingMs <= 120_000 ? 1_000 : 15_000;
      timer = setTimeout(schedule, stepMs);
    };
    const onVisibility = () => {
      if (timer !== undefined) clearTimeout(timer);
      timer = undefined;
      if (document.visibilityState === 'visible') schedule();
    };
    schedule();
    if (typeof document !== 'undefined') document.addEventListener('visibilitychange', onVisibility);
    return () => {
      if (timer !== undefined) clearTimeout(timer);
      if (typeof document !== 'undefined') document.removeEventListener('visibilitychange', onVisibility);
    };
  }, [skewMs, untilAtMs]);

  return nowMs;
}

/**
 * A resting credential's state and how long it rests, from the time CPA reported.
 * The cause is named only as precisely as the record says: a quota CPA flagged, a
 * 429, or otherwise a cooldown of unstated cause.
 */
export const CooldownLabel = React.memo(function CooldownLabel({
  cooldown,
  nowMs,
  skewMs = 0,
  size,
}: {
  cooldown: UsageRoutingCooldown;
  nowMs: number;
  skewMs?: number;
  size?: 'default' | 'small';
}) {
  const t = useT();
  const liveNowMs = useCooldownNow(nowMs, skewMs, cooldown.until_at_ms);
  return (
    <StatusLabel tone="warn" size={size}>
      {cooldownText(t, cooldown, liveNowMs)}
    </StatusLabel>
  );
});
