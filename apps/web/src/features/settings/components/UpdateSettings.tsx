import { SettingRow } from '../../../shared/components/common/SettingRow';
import { SettingsGroup } from '../../../shared/components/common/SettingsGroup';
import { Switch } from '../../../shared/components/common/Switch';
import { useOmcPluginSource } from '../../../shared/hooks/useOmcPluginSource';
import { usePreference } from '../../../shared/hooks/usePreference';
import { useT } from '../../../shared/i18n';
import { omcSettingRowId } from '../../../shared/types/omcSettings';
import {
  DEFAULT_UPDATE_CHECK,
  UPDATE_CHECK_INTERVALS,
  UPDATE_CHECK_PREFERENCE,
  parseUpdateCheck,
  type UpdateCheckSettings,
} from '../../../shared/types/updateCheck';
import { IntervalSelect } from './IntervalSelect';

const AUTO_UPDATES = [
  { id: 'auto-update-omc', field: 'auto_update_omc', labelKey: 'omc.auto_update_omc', hintKey: 'omc.auto_update_omc_desc' },
  { id: 'auto-update-cpa', field: 'auto_update_cpa', labelKey: 'omc.auto_update_cpa', hintKey: 'omc.auto_update_cpa_desc' },
] as const;

/** What the deployment runs and where its plugins come from: when to look for a newer one, and whether to take it. */
export function UpdateSettings() {
  const t = useT();
  const source = useOmcPluginSource();
  const updates = usePreference<UpdateCheckSettings>(UPDATE_CHECK_PREFERENCE, DEFAULT_UPDATE_CHECK, parseUpdateCheck);
  const save = (changes: Partial<UpdateCheckSettings>) => { void updates.set({ ...updates.value, ...changes }); };
  return (
    <>
      <SettingsGroup title={t('omc.group_versions')} testId="omc-version-settings">
        <SettingRow
          id={omcSettingRowId('release-check')}
          label={t('omc.release_check_interval')}
          controlWidth="short"
          control={(
            <IntervalSelect
              label={t('omc.release_check_interval')}
              unit="minute"
              value={updates.value.interval_minutes}
              presets={UPDATE_CHECK_INTERVALS}
              isDisabled={!updates.loaded}
              // Nothing installs a release that nothing looks for.
              onChange={(minutes) => save({
                interval_minutes: minutes,
                ...(minutes === 0 ? { auto_update_omc: false, auto_update_cpa: false } : {}),
              })}
            />
          )}
        />
        {AUTO_UPDATES.map(({ id, field, labelKey, hintKey }) => (
          <SettingRow
            key={id}
            id={omcSettingRowId(id)}
            label={t(labelKey)}
            hint={t(hintKey)}
            controlWidth="fit"
            control={(
              <Switch
                checked={updates.value[field]}
                disabled={!updates.loaded}
                onChange={(isOn) => save({
                  [field]: isOn,
                  ...(isOn && updates.value.interval_minutes === 0 ? { interval_minutes: DEFAULT_UPDATE_CHECK.interval_minutes } : {}),
                })}
                aria-label={t(labelKey)}
              />
            )}
          />
        ))}
      </SettingsGroup>
      <SettingsGroup title={t('omc.section_plugin_source')}>
        <SettingRow
          id={omcSettingRowId('plugin-source')}
          label={t('omc.plugin_source')}
          hint={t('omc.plugin_source_desc')}
          controlWidth="fit"
          control={(
            <Switch
              checked={source.isEnabled}
              disabled={!source.isLoaded}
              onChange={(isOn) => void source.setEnabled(isOn)}
              aria-label={t('omc.plugin_source')}
            />
          )}
        />
        <SettingRow
          id={omcSettingRowId('plugin-check')}
          label={t('omc.plugin_check_interval')}
          controlWidth="short"
          control={(
            <IntervalSelect
              label={t('omc.plugin_check_interval')}
              unit="minute"
              value={updates.value.plugin_interval_minutes}
              presets={UPDATE_CHECK_INTERVALS}
              isDisabled={!updates.loaded}
              onChange={(minutes) => save({ plugin_interval_minutes: minutes })}
            />
          )}
        />
      </SettingsGroup>
    </>
  );
}
