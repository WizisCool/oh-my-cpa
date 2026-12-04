import React from 'react';
import { Button } from '@/components/ui/button';
import { useT } from '../../i18n';
import { usePreference } from '../../hooks/usePreference';
import {
  AUTO_PAUSE_MAX_PERCENT,
  AUTO_PAUSE_MIN_PERCENT,
  DEFAULT_QUOTA_AUTO_PAUSE,
  QUOTA_AUTO_PAUSE_PREFERENCE,
  describeAutoPause,
  isActiveAutoPausePercent,
  isValidAutoPausePercent,
  parseQuotaAutoPause,
  withAutoPauseOverride,
  type QuotaAutoPauseSettings,
} from '../../types/quotaAutoPause';
import type { PluginOAuthLogos } from '../../types/pluginOAuthProviders';
import { maskedCredentialLabel, type OAuthWorkspaceRecord } from '../../pages/oauthManagement/oauthWorkspaceLogic';
import { maskAccount } from '../../utils/maskAccount';
import { AppDrawer } from '../common/AppDrawer';
import { MetaLine } from '../common/MetaLine';
import { NumberInput } from '../common/NumberInput';
import { ListPlaceholder } from '../common/Placeholder';
import { SectionHeading } from '../common/SectionHeading';
import { StatusLabel } from '../common/StatusLabel';
import { ToolButton } from '../common/ToolButton';
import { DeleteOutlined, PlayCircleOutlined, SaveOutlined } from '../icons';
import { CredentialMark } from '../LobeIcon';
import { LoadFailure, useToast } from '../feedback';
import styles from './QuotaAutoPauseDrawer.module.css';

interface QuotaAutoPauseDrawerProps {
  open: boolean;
  onClose: () => void;
  records: OAuthWorkspaceRecord[];
  nowMS: number;
  pluginLogos?: PluginOAuthLogos;
  onResumeCredential: (record: OAuthWorkspaceRecord) => Promise<boolean>;
}

function normalizeInputPercent(value: number | null): number | null {
  if (value === null || !Number.isFinite(value)) return null;
  return Math.round(value);
}

export const QuotaAutoPauseDrawer: React.FC<QuotaAutoPauseDrawerProps> = ({
  open,
  onClose,
  records,
  nowMS,
  pluginLogos,
  onResumeCredential,
}) => {
  const t = useT();
  const toast = useToast();
  const pref = usePreference<QuotaAutoPauseSettings>(
    QUOTA_AUTO_PAUSE_PREFERENCE,
    DEFAULT_QUOTA_AUTO_PAUSE,
    parseQuotaAutoPause,
  );
  const [fiveHour, setFiveHour] = React.useState<number | null>(pref.value.five_hour_max_used_percent);
  const [weekly, setWeekly] = React.useState<number | null>(pref.value.weekly_max_used_percent);
  const [baselineFiveHour, setBaselineFiveHour] = React.useState<number | null>(pref.value.five_hour_max_used_percent);
  const [baselineWeekly, setBaselineWeekly] = React.useState<number | null>(pref.value.weekly_max_used_percent);
  const [isSaving, setIsSaving] = React.useState(false);
  const [clearingAuthIndex, setClearingAuthIndex] = React.useState<string | null>(null);
  const [resumingKey, setResumingKey] = React.useState<string | null>(null);

  const isMutating = isSaving || clearingAuthIndex !== null;
  const isDirty = fiveHour !== baselineFiveHour || weekly !== baselineWeekly;
  const isDraftValid = isValidAutoPausePercent(fiveHour) && isValidAutoPausePercent(weekly);

  React.useEffect(() => {
    if (!open || isDirty) return;
    const nextFive = pref.value.five_hour_max_used_percent;
    const nextWeekly = pref.value.weekly_max_used_percent;
    if (nextFive === baselineFiveHour && nextWeekly === baselineWeekly) return;
    setBaselineFiveHour(nextFive);
    setBaselineWeekly(nextWeekly);
    setFiveHour(nextFive);
    setWeekly(nextWeekly);
  }, [open, pref.value, isDirty, baselineFiveHour, baselineWeekly]);

  const recordsByAuthIndex = React.useMemo(() => {
    const map = new Map<string, OAuthWorkspaceRecord>();
    for (const record of records) {
      if (record.authIndex) map.set(record.authIndex, record);
    }
    return map;
  }, [records]);

  const pausedRecords = React.useMemo(
    () => records.filter((record) => record.file.disabled && record.quota?.auto_pause?.is_active),
    [records],
  );

  const overrideEntries = React.useMemo(
    () => Object.entries(pref.value.overrides ?? {}).filter(([, ov]) => ov.mode === 'custom' || ov.mode === 'off'),
    [pref.value.overrides],
  );

  const handleSave = async () => {
    if (!pref.loaded || isMutating) return;
    if (!isDraftValid) {
      toast.warning(t('auto_pause.invalid'));
      return;
    }
    setIsSaving(true);
    try {
      const result = await pref.set({
        five_hour_max_used_percent: fiveHour,
        weekly_max_used_percent: weekly,
        ...(pref.value.overrides ? { overrides: pref.value.overrides } : {}),
      });
      if (result.ok) {
        setBaselineFiveHour(fiveHour);
        setBaselineWeekly(weekly);
        toast.success(t('auto_pause.saved'));
      }
    } finally {
      setIsSaving(false);
    }
  };

  const handleResume = async (record: OAuthWorkspaceRecord) => {
    if (resumingKey) return;
    setResumingKey(record.key);
    try {
      const ok = await onResumeCredential(record);
      if (ok) toast.success(t('auto_pause.resumed'));
    } finally {
      setResumingKey(null);
    }
  };

  const handleClearOverride = async (authIndex: string) => {
    if (!pref.loaded || isMutating) return;
    setClearingAuthIndex(authIndex);
    try {
      const next = withAutoPauseOverride(pref.value, authIndex, { mode: 'inherit' });
      const result = await pref.set(next);
      if (result.ok) {
        toast.success(t('auto_pause.saved'));
      }
    } finally {
      setClearingAuthIndex(null);
    }
  };

  return (
    <AppDrawer
      widthKey="quota_auto_pause"
      width="narrow"
      open={open}
      onClose={onClose}
      title={t('auto_pause.title')}
      destroyOnHidden
      data-testid="quota-auto-pause-drawer"
      footer={(
        <Button
          variant="primary"
          icon={<SaveOutlined />}
          loading={isSaving}
          disabled={!pref.loaded || !isDirty || !isDraftValid || isMutating}
          onClick={() => void handleSave()}
          data-testid="quota-auto-pause-save"
        >
          {t('auto_pause.save')}
        </Button>
      )}
    >
      <div className={styles['body']}>
        <p className={styles['intro']}>{t('auto_pause.description')}</p>

        {!pref.loaded ? (
          pref.ready ? (
            <LoadFailure
              title={t('common.load_failed_title')}
              error={pref.error}
              onRetry={pref.retry}
              data-testid="quota-auto-pause-load-failure"
            />
          ) : (
            <ListPlaceholder rows={2} isFramed />
          )
        ) : (
          <>
            <section className={styles['block']}>
              <SectionHeading level="label" as="h4" title={t('auto_pause.global_title')} />
              <div className={styles['card']}>
                <div className={styles['row']}>
                  <label className={styles['row-label']} htmlFor="auto-pause-five-hour">
                    {t('auto_pause.five_hour_label')}
                  </label>
                  <NumberInput
                    id="auto-pause-five-hour"
                    className={styles['input']}
                    min={AUTO_PAUSE_MIN_PERCENT}
                    max={AUTO_PAUSE_MAX_PERCENT}
                    precision={0}
                    suffix="%"
                    placeholder={t('auto_pause.off_placeholder')}
                    value={fiveHour}
                    disabled={isMutating}
                    onChange={(val) => setFiveHour(normalizeInputPercent(val))}
                    data-testid="auto-pause-five-hour-input"
                  />
                </div>
                <div className={styles['row']}>
                  <label className={styles['row-label']} htmlFor="auto-pause-weekly">
                    {t('auto_pause.weekly_label')}
                  </label>
                  <NumberInput
                    id="auto-pause-weekly"
                    className={styles['input']}
                    min={AUTO_PAUSE_MIN_PERCENT}
                    max={AUTO_PAUSE_MAX_PERCENT}
                    precision={0}
                    suffix="%"
                    placeholder={t('auto_pause.off_placeholder')}
                    value={weekly}
                    disabled={isMutating}
                    onChange={(val) => setWeekly(normalizeInputPercent(val))}
                    data-testid="auto-pause-weekly-input"
                  />
                </div>
              </div>
            </section>

            {pausedRecords.length > 0 && (
              <section className={styles['block']} data-testid="quota-auto-pause-active-list">
                <SectionHeading level="label" as="h4" title={t('auto_pause.paused_list_title')} count={pausedRecords.length} />
                <div className={styles['card']}>
                  {pausedRecords.map((record) => {
                    const pause = record.quota?.auto_pause;
                    return (
                      <div key={record.key} className={styles['row']}>
                        <div className={styles['item-main']}>
                          <CredentialMark credential={{ provider: record.displayProvider, hint: record.fileName }} pluginLogos={pluginLogos} size={18} />
                          <div className={styles['item-info']}>
                            <span className={styles['item-title']}>{maskedCredentialLabel(record)}</span>
                            {pause && (
                              <span className={styles['item-meta']}>{describeAutoPause(pause, nowMS, t)}</span>
                            )}
                          </div>
                        </div>
                        <Button
                          size="sm"
                          icon={<PlayCircleOutlined />}
                          loading={resumingKey === record.key}
                          disabled={Boolean(resumingKey)}
                          onClick={() => void handleResume(record)}
                          data-testid={`auto-pause-resume-${record.authIndex}`}
                        >
                          {t('auto_pause.resume_now')}
                        </Button>
                      </div>
                    );
                  })}
                </div>
              </section>
            )}

            {overrideEntries.length > 0 && (
              <section className={styles['block']} data-testid="quota-auto-pause-overrides-list">
                <SectionHeading level="label" as="h4" title={t('auto_pause.overrides_title')} count={overrideEntries.length} />
                <div className={styles['card']}>
                  {overrideEntries.map(([authIndex, ov]) => {
                    const record = recordsByAuthIndex.get(authIndex);
                    const label = record ? maskedCredentialLabel(record) : maskAccount(authIndex);
                    const summary = ov.mode === 'off'
                      ? <StatusLabel tone="neutral">{t('auto_pause.mode_off')}</StatusLabel>
                      : (
                        <MetaLine className="terminal-mono">
                          {t('auto_pause.override_summary_custom', {
                            fiveHour: isActiveAutoPausePercent(ov.five_hour_max_used_percent) ? `${ov.five_hour_max_used_percent}%` : t('auto_pause.off_placeholder'),
                            weekly: isActiveAutoPausePercent(ov.weekly_max_used_percent) ? `${ov.weekly_max_used_percent}%` : t('auto_pause.off_placeholder'),
                          })}
                        </MetaLine>
                      );
                    return (
                      <div key={authIndex} className={styles['row']}>
                        <div className={styles['item-main']}>
                          {record && (
                            <CredentialMark credential={{ provider: record.displayProvider, hint: record.fileName }} pluginLogos={pluginLogos} size={18} />
                          )}
                          <div className={styles['item-info']}>
                            <span className={styles['item-title']}>{label}</span>
                            <span className={styles['item-meta']}>{summary}</span>
                          </div>
                        </div>
                        <ToolButton
                          size="sm"
                          variant="ghost"
                          icon={<DeleteOutlined />}
                          label={t('auto_pause.clear_override')}
                          disabled={isMutating}
                          onClick={() => void handleClearOverride(authIndex)}
                        />
                      </div>
                    );
                  })}
                </div>
              </section>
            )}
          </>
        )}
      </div>
    </AppDrawer>
  );
};
