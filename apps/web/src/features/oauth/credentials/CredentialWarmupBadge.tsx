import React from 'react';
import { cn } from '@/shared/lib/utils';
import { Button } from '@/shared/components/ui/button';
import { Popover, PopoverContent, PopoverTitle, PopoverTrigger } from '@/shared/components/ui/popover';
import { FactList } from '../../../shared/components/common/FactList';
import { StatusLabel } from '../../../shared/components/common/StatusLabel';
import { Tooltip } from '../../../shared/components/common/Tooltip';
import type { TipCard, TipRow, TipTone } from '../../../shared/components/common/tipCard';
import {
  SettingOutlined,
  SyncOutlined,
  TimerResetOutlined,
} from '../../../shared/components/icons';
import { useI18n, useT, type TFunc } from '../../../shared/i18n';
import { languageLocale } from '../../../shared/i18n/language';
import { hasCustomTaskName } from '../../../shared/types/warmup';
import { useQuotaCapacityBlocked } from '../../quota/QuotaCapacityButton';
import type { CredentialWarmup, CredentialWarmupState, CredentialWarmupTask } from './warmupStatus';
import { OUTCOME_KEYS, OUTCOME_TONES, describeTrigger, formatInstant } from './warmupFormat';
import styles from './CredentialWarmupBadge.module.css';

const STATE_TAG_CLASSES: Record<CredentialWarmupState, string | undefined> = {
  running: 'is-accent',
  failed: 'is-danger',
  unknown: 'is-warn',
  enabled: 'is-success',
  paused: undefined,
};

export function warmupBadgeLabel(warmup: CredentialWarmup, t: TFunc): string {
  switch (warmup.state) {
    case 'running': return t('warmup.badge_running');
    case 'failed': return t('warmup.badge_failed');
    case 'unknown': return t('warmup.badge_unknown');
    case 'paused': return t('warmup.badge_paused');
    case 'enabled':
      return warmup.enabledCount > 1 ? t('warmup.badge_enabled_n', { n: warmup.enabledCount }) : t('warmup.badge_enabled');
  }
}

function outcomeTipTone(item: CredentialWarmupTask): TipTone | undefined {
  if (!item.task.enabled) return 'muted';
  switch (item.latest?.outcome) {
    case 'failed': return 'danger';
    case 'unknown': return 'warn';
    case 'ok': return 'success';
    default: return undefined;
  }
}

function buildWarmupTipCard(warmup: CredentialWarmup, label: string, locale: string, t: TFunc): TipCard {
  const rows: TipRow[] = warmup.tasks.map((item) => {
    const { task, latest, next, account } = item;
    const trigger = describeTrigger(task.trigger, account, warmup.timeZone, t);
    const taskTitle = hasCustomTaskName(task) ? task.name : trigger;
    const value = !task.enabled
      ? t('warmup.paused')
      : latest
        ? t('warmup.run_outcome_at', {
          outcome: t(OUTCOME_KEYS[latest.outcome] ?? 'warmup.outcome_unknown'),
          time: formatInstant(latest.at, warmup.timeZone, locale),
        })
        : next
          ? t('warmup.row_next', { time: formatInstant(next, warmup.timeZone, locale) })
          : task.trigger.kind === 'window'
            ? t('warmup.next_waiting')
            : t('warmup.never_run');
    return {
      label: taskTitle,
      value,
      tone: outcomeTipTone(item),
      // Status and timestamp readings stay on one line; long task labels shrink/truncate first when tight.
      isFigure: true,
    };
  });
  const notes = warmup.tasks
    .filter((item) => item.task.enabled && item.latest && item.latest.outcome !== 'ok' && item.latest.message)
    .map((item) => item.latest!.message);
  return {
    heading: label,
    rows,
    notes: notes.length > 0 ? notes : undefined,
  };
}

/**
 * A credential's warmup as a compact icon-only tag in its traits strip: hovering reads its status
 * and tasks in a TipCard, and clicking opens every task with its trigger, latest run, next run and
 * a shortcut into warmup settings at this credential.
 *
 * It says nothing about whether the credential itself can serve: a warmup that failed is the
 * warmup's problem, and the credential keeps the state its own health gives it.
 */
export function CredentialWarmupBadge({ warmup, name, onManage }: {
  warmup: CredentialWarmup;
  /** The credential's file name, for the trigger's accessible name. */
  name: string;
  onManage?: () => void;
}) {
  const t = useT();
  const locale = languageLocale(useI18n().lang);
  const isBlocked = useQuotaCapacityBlocked();
  const [isOpen, setIsOpen] = React.useState(false);
  React.useEffect(() => {
    if (isBlocked && isOpen) setIsOpen(false);
  }, [isBlocked, isOpen]);
  const label = warmupBadgeLabel(warmup, t);
  const tipCard = React.useMemo(
    () => buildWarmupTipCard(warmup, label, locale, t),
    [label, locale, t, warmup],
  );
  const toneClass = STATE_TAG_CLASSES[warmup.state];
  return (
    <Popover open={isOpen && !isBlocked} onOpenChange={(next) => setIsOpen(next && !isBlocked)}>
      <PopoverTrigger
        render={(
          <Tooltip card={tipCard} open={isOpen ? false : undefined}>
            <button
              type="button"
              className={cn('tag is-small is-icon-only', toneClass, styles.badge, styles[`is-${warmup.state}`])}
              data-warmup-state={warmup.state}
              data-testid="oauth-credential-warmup"
              aria-label={t('warmup.badge_aria', { name, state: label })}
              // The row or card around it opens the credential; this opens its warmup.
              onClick={(event) => event.stopPropagation()}
            >
              <span className="tag-icon" aria-hidden="true">
                {warmup.state === 'running' ? <SyncOutlined spin aria-hidden /> : <TimerResetOutlined aria-hidden />}
              </span>
              {warmup.hasIssue && warmup.state !== 'running' && <span className={styles.dot} aria-hidden="true" />}
            </button>
          </Tooltip>
        )}
      />
      <PopoverContent
        placement="bottomLeft"
        className={styles.popover}
        data-testid="oauth-credential-warmup-detail"
        onClick={(event) => event.stopPropagation()}
      >
        <div className={styles.head}>
          <PopoverTitle className={styles.title}>{t('warmup.tasks')}</PopoverTitle>
          <span className={styles.count}>{warmup.tasks.length}</span>
        </div>
        <ul className={styles.tasks}>
          {warmup.tasks.map((item) => <TaskEntry key={item.task.id} item={item} timeZone={warmup.timeZone} />)}
        </ul>
        {onManage && (
          <div className={styles.foot}>
            <Button
              size="sm"
              icon={<SettingOutlined />}
              onClick={() => {
                setIsOpen(false);
                onManage();
              }}
              data-testid="oauth-credential-warmup-manage"
            >
              {t('warmup.manage')}
            </Button>
          </div>
        )}
      </PopoverContent>
    </Popover>
  );
}

function TaskEntry({ item, timeZone }: { item: CredentialWarmupTask; timeZone: string }) {
  const t = useT();
  const locale = languageLocale(useI18n().lang);
  const { task, latest, next, account } = item;
  const trigger = describeTrigger(task.trigger, account, timeZone, t);
  const isNamed = hasCustomTaskName(task);
  const nextText = next
    ? formatInstant(next, timeZone, locale)
    : task.trigger.kind === 'window' ? t('warmup.next_waiting') : null;
  const hasProblem = task.enabled && (latest?.outcome === 'failed' || latest?.outcome === 'unknown');
  return (
    <li className={styles.task} data-testid={`credential-warmup-task-${task.id}`} data-enabled={task.enabled}>
      <div className={styles['task-head']}>
        <span className={cn(styles['task-title'], 'glyph-label is-clipped')} data-tip={isNamed ? task.name : trigger} data-tip-overflow="">
          {isNamed ? task.name : trigger}
        </span>
        <StatusLabel size="small" tone={task.enabled ? 'success' : 'neutral'}>
          {t(task.enabled ? 'af.enabled' : 'warmup.paused')}
        </StatusLabel>
      </div>
      {isNamed && <span className={styles['task-trigger']}>{trigger}</span>}
      <FactList
        emphasis="quiet"
        className={styles.facts}
        facts={[
          {
            key: 'last',
            label: t('warmup.last_run'),
            value: latest ? (
              <span className={styles.outcome}>
                <StatusLabel size="small" tone={OUTCOME_TONES[latest.outcome] ?? 'warn'}>
                  {t(OUTCOME_KEYS[latest.outcome] ?? 'warmup.outcome_unknown')}
                </StatusLabel>
                <time dateTime={latest.at}>{formatInstant(latest.at, timeZone, locale)}</time>
              </span>
            ) : t('warmup.never_run'),
          },
          ...(task.enabled && nextText ? [{ key: 'next', label: t('warmup.next_run'), value: nextText }] : []),
        ]}
      />
      {latest?.message && latest.outcome !== 'ok' && (
        <span className={cn(styles.message, 'terminal-mono', hasProblem && styles['message-problem'])}>{latest.message}</span>
      )}
    </li>
  );
}
