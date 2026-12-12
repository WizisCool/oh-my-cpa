import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { NumberInput } from '../../shared/components/common/NumberInput';
import { Panel } from '../../shared/components/common/Panel';
import { SectionHeading } from '../../shared/components/common/SectionHeading';
import { SettingRow } from '../../shared/components/common/SettingRow';
import { Switch } from '../../shared/components/common/Switch';
import { SaveOutlined } from '../../shared/components/icons';
import { LoadFailure, useToast } from '../../shared/components/feedback';
import { usePreference } from '../../shared/hooks/usePreference';
import { useT } from '../../shared/i18n';
import {
  DEFAULT_QUOTA_PRIORITY_BOOST,
  PRIORITY_BOOST_MAX_DELTA,
  PRIORITY_BOOST_MAX_WINDOW_HOURS,
  PRIORITY_BOOST_MIN_DELTA,
  PRIORITY_BOOST_MIN_WINDOW_HOURS,
  QUOTA_PRIORITY_BOOST_PREFERENCE,
  parseQuotaPriorityBoost,
  priorityBoostSettingsEqual,
  type QuotaPriorityBoostSettings,
} from '../../shared/types/quotaPriorityBoost';
import type { RoutingMember } from '../../shared/types/routing';
import styles from './RoutingPage.module.css';

export interface PriorityBoostPanelProps {
  members: readonly RoutingMember[];
  displayName: (key: string) => string;
  onDirtyChange: (isDirty: boolean) => void;
}

export const PriorityBoostPanel: React.FC<PriorityBoostPanelProps> = ({ members, displayName, onDirtyChange }) => {
  const t = useT();
  const toast = useToast();
  const pref = usePreference<QuotaPriorityBoostSettings>(
    QUOTA_PRIORITY_BOOST_PREFERENCE,
    DEFAULT_QUOTA_PRIORITY_BOOST,
    parseQuotaPriorityBoost,
  );
  const [draft, setDraft] = React.useState<QuotaPriorityBoostSettings>(pref.value);
  const [baseline, setBaseline] = React.useState<QuotaPriorityBoostSettings>(pref.value);
  const [isSaving, setIsSaving] = React.useState(false);

  const isDirty = !priorityBoostSettingsEqual(draft, baseline);

  React.useEffect(() => {
    onDirtyChange(isDirty);
  }, [isDirty, onDirtyChange]);

  React.useEffect(() => {
    if (isDirty) return;
    if (priorityBoostSettingsEqual(pref.value, baseline)) return;
    setBaseline(pref.value);
    setDraft(pref.value);
  }, [pref.value, isDirty, baseline]);

  const boostedMembers = React.useMemo(
    () => members.filter((member) => Boolean(member.priority_boost)),
    [members],
  );

  const handleSave = async () => {
    if (!pref.loaded || !isDirty || isSaving) return;
    setIsSaving(true);
    try {
      const result = await pref.set(draft);
      if (result.ok) {
        setBaseline(draft);
        toast.success(t('orch.boost_saved'));
      }
    } finally {
      setIsSaving(false);
    }
  };

  return (
    <Panel className={styles['policy']} data-testid="routing-priority-boost-panel">
      <SectionHeading
        level="group"
        as="h2"
        title={t('orch.boost_title')}
        hint={t('orch.boost_hint')}
      />
      {!pref.loaded && pref.ready && (
        <LoadFailure
          title={t('common.load_failed_title')}
          error={pref.error}
          onRetry={pref.retry}
          data-testid="routing-priority-boost-load-failure"
        />
      )}
      <SettingRow
        label={t('orch.boost_enabled')}
        control={(
          <Switch
            checked={draft.enabled}
            disabled={!pref.loaded || isSaving}
            aria-label={t('orch.boost_enabled')}
            onChange={(checked) => setDraft({ ...draft, enabled: checked })}
            data-testid="routing-priority-boost-enabled"
          />
        )}
      />
      {draft.enabled && (
        <>
          <SettingRow
            label={t('orch.boost_window_hours')}
            control={(
              <NumberInput
                size="sm"
                min={PRIORITY_BOOST_MIN_WINDOW_HOURS}
                max={PRIORITY_BOOST_MAX_WINDOW_HOURS}
                precision={0}
                suffix="h"
                aria-label={t('orch.boost_window_hours')}
                value={draft.window_hours}
                disabled={!pref.loaded || isSaving}
                onChange={(value) => {
                  if (value !== null) setDraft({ ...draft, window_hours: value });
                }}
                data-testid="routing-priority-boost-hours"
              />
            )}
          />
          <SettingRow
            label={t('orch.boost_priority_delta')}
            control={(
              <NumberInput
                size="sm"
                min={PRIORITY_BOOST_MIN_DELTA}
                max={PRIORITY_BOOST_MAX_DELTA}
                precision={0}
                prefix="+"
                aria-label={t('orch.boost_priority_delta')}
                value={draft.priority_delta}
                disabled={!pref.loaded || isSaving}
                onChange={(value) => {
                  if (value !== null) setDraft({ ...draft, priority_delta: value });
                }}
                data-testid="routing-priority-boost-delta"
              />
            )}
          />
        </>
      )}
      <div className={styles['boost-actions']}>
        <Button
          size="sm"
          icon={<SaveOutlined />}
          loading={isSaving}
          disabled={!pref.loaded || !isDirty || isSaving}
          onClick={() => void handleSave()}
          data-testid="routing-priority-boost-save"
        >
          {t('orch.boost_save')}
        </Button>
      </div>
      {boostedMembers.length > 0 && (
        <div className={styles['boost-active']} data-testid="routing-priority-boost-active">
          <SectionHeading level="label" as="h3" title={t('orch.boost_active')} count={boostedMembers.length} />
          <ul className={styles['boost-list']}>
            {boostedMembers.map((member) => {
              const boost = member.priority_boost!;
              return (
                <li key={member.key} className={styles['boost-item']}>
                  <span className={styles['boost-name']}>
                    {displayName(member.key)}
                  </span>
                  <span className={styles['boost-delta']}>
                    {t('orch.boost_priority_change', {
                      from: boost.original_priority,
                      to: boost.boosted_priority,
                    })}
                  </span>
                </li>
              );
            })}
          </ul>
        </div>
      )}
    </Panel>
  );
};
