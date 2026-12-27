import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { useT } from '../../../shared/i18n';
import { usePreference } from '../../../shared/hooks/usePreference';
import {
  DEFAULT_QUOTA_AUTO_PAUSE,
  QUOTA_AUTO_PAUSE_PREFERENCE,
  autoPauseRemainingThreshold,
  autoPauseUsedThreshold,
  describeAutoPause,
  describeAutoPauseRules,
  parseQuotaAutoPause,
  withAutoPauseOverride,
  type QuotaAutoPauseSettings,
} from '../../../shared/types/quotaAutoPause';
import type { PluginOAuthLogos } from '../../../shared/types/pluginOAuthProviders';
import { maskedCredentialLabel, type OAuthWorkspaceRecord } from '../oauthWorkspaceLogic';
import { maskAccount } from '../../../shared/utils/maskAccount';
import { AppDrawer } from '../../../shared/components/common/AppDrawer';
import { ListPlaceholder } from '../../../shared/components/common/Placeholder';
import { SectionHeading } from '../../../shared/components/common/SectionHeading';
import { ToolButton } from '../../../shared/components/common/ToolButton';
import { DeleteOutlined, PlayCircleOutlined, SaveOutlined } from '../../../shared/components/icons';
import { CredentialMark } from '../../../shared/components/LobeIcon';
import { LoadFailure, useToast } from '../../../shared/components/feedback';
import { AutoPauseRules, EMPTY_AUTO_PAUSE_RULES, type AutoPauseRuleValues } from './AutoPauseRules';
import styles from './QuotaAutoPauseDrawer.module.css';

interface QuotaAutoPauseDrawerProps {
  open: boolean;
  onClose: () => void;
  records: OAuthWorkspaceRecord[];
  nowMS: number;
  pluginLogos?: PluginOAuthLogos;
  onResumeCredential: (record: OAuthWorkspaceRecord) => Promise<boolean>;
}

function globalRules(settings: QuotaAutoPauseSettings): AutoPauseRuleValues {
  return {
    fiveHour: autoPauseRemainingThreshold(settings.five_hour_max_used_percent),
    weekly: autoPauseRemainingThreshold(settings.weekly_max_used_percent),
    monthly: autoPauseRemainingThreshold(settings.monthly_max_used_percent),
  };
}

function sameRules(left: AutoPauseRuleValues, right: AutoPauseRuleValues): boolean {
  return left.fiveHour === right.fiveHour && left.weekly === right.weekly && left.monthly === right.monthly;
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
  const [rules, setRules] = React.useState<AutoPauseRuleValues>(() => globalRules(pref.value));
  const [baseline, setBaseline] = React.useState<AutoPauseRuleValues>(() => globalRules(pref.value));
  const [remembered, setRemembered] = React.useState<AutoPauseRuleValues>(EMPTY_AUTO_PAUSE_RULES);
  const [isSaving, setIsSaving] = React.useState(false);
  const [clearingAuthIndex, setClearingAuthIndex] = React.useState<string | null>(null);
  const [resumingKey, setResumingKey] = React.useState<string | null>(null);

  const isMutating = isSaving || clearingAuthIndex !== null;
  const isDirty = !sameRules(rules, baseline);

  React.useEffect(() => {
    if (!open || isDirty) return;
    const next = globalRules(pref.value);
    if (sameRules(next, baseline)) return;
    setBaseline(next);
    setRules(next);
  }, [open, pref.value, isDirty, baseline]);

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
    setIsSaving(true);
    try {
      const result = await pref.set({
        five_hour_max_used_percent: autoPauseUsedThreshold(rules.fiveHour),
        weekly_max_used_percent: autoPauseUsedThreshold(rules.weekly),
        monthly_max_used_percent: autoPauseUsedThreshold(rules.monthly),
        ...(pref.value.overrides ? { overrides: pref.value.overrides } : {}),
      });
      if (result.ok) {
        setBaseline(rules);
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
          disabled={!pref.loaded || !isDirty || isMutating}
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
              <SectionHeading level="label" as="h4" title={t('auto_pause.global_title')} hint={t('auto_pause.scope_note')} />
              <div className={styles['card']}>
                <AutoPauseRules
                  idPrefix="auto-pause"
                  testIdPrefix="auto-pause"
                  value={rules}
                  disabled={isMutating}
                  onChange={setRules}
                  remembered={remembered}
                  onRememberedChange={setRemembered}
                />
              </div>
              <p className={styles['hint']}>{t('auto_pause.credential_hint', { tab: t('omc.tab_configuration') })}</p>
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
                      ? t('auto_pause.override_off')
                      : describeAutoPauseRules(
                        ov.five_hour_max_used_percent,
                        ov.weekly_max_used_percent,
                        ov.monthly_max_used_percent,
                        t,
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
