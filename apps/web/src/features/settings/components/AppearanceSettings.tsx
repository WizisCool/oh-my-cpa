import { ResponsiveSegmented } from '../../../shared/components/common/ResponsiveSegmented';
import { SettingRow } from '../../../shared/components/common/SettingRow';
import { SettingsGroup } from '../../../shared/components/common/SettingsGroup';
import { Switch } from '../../../shared/components/common/Switch';
import { useReducedMotionPreference } from '../../../shared/hooks/useReducedMotionPreference';
import { useT } from '../../../shared/i18n';
import type { MessageKey } from '../../../shared/i18n/catalog';
import { useTheme } from '../../../shared/theme/ThemeContext';
import { THEME_MODE_PREFERENCES, resolveModePreference, type ThemeModePreference } from '../../../shared/theme/themePreference';
import { omcSettingRowId } from '../../../shared/types/omcSettings';
import { useTokenDisplayStyle } from '../../../shared/types/tokenDisplayContext';
import { REDUCED_MOTION_PREFERENCES, type ReducedMotionPreference } from '../../../shared/utils/motionPreference';
import { FontRows } from './FontRows';
import { PaletteRows } from './PaletteRows';
import { SidebarEntriesRow } from './SidebarEntriesRow';

const MODE_LABEL_KEYS: Record<ThemeModePreference, MessageKey> = {
  light: 'omc.theme_mode_light',
  dark: 'omc.theme_mode_dark',
  system: 'omc.theme_mode_system',
};

const REDUCED_MOTION_LABEL_KEYS: Record<ReducedMotionPreference, MessageKey> = {
  on: 'omc.reduced_motion_on',
  system: 'omc.theme_mode_system',
  off: 'omc.reduced_motion_off',
};

/** What the console looks like: its colours, its type, and what its frame shows. */
export function AppearanceSettings() {
  const t = useT();
  const { modePreference, setModePreference, systemMode } = useTheme();
  const { showModelIcons, setShowModelIcons } = useTokenDisplayStyle();
  const reducedMotion = useReducedMotionPreference();
  return (
    <>
      <SettingsGroup title={t('omc.group_theme')}>
        <SettingRow
          id={omcSettingRowId('theme-mode')}
          label={t('omc.theme_mode')}
          value={modePreference === 'system'
            ? t('omc.theme_mode_desc', { mode: t(MODE_LABEL_KEYS[resolveModePreference(modePreference, systemMode)]) })
            : undefined}
          controlWidth="fit"
          control={(
            <ResponsiveSegmented<ThemeModePreference>
              value={modePreference}
              options={THEME_MODE_PREFERENCES.map((value) => ({ value, label: t(MODE_LABEL_KEYS[value]) }))}
              phoneMaxInline={3}
              onChange={setModePreference}
              aria-label={t('omc.theme_mode')}
            />
          )}
        />
        <PaletteRows />
      </SettingsGroup>

      <SettingsGroup title={t('omc.group_fonts')}>
        <FontRows />
      </SettingsGroup>

      <SettingsGroup title={t('omc.group_interface')}>
        <SidebarEntriesRow />
        <SettingRow
          id={omcSettingRowId('request-model-icons')}
          label={t('omc.request_model_icons')}
          controlWidth="fit"
          control={(
            <Switch
              checked={showModelIcons}
              onChange={setShowModelIcons}
              aria-label={t('omc.request_model_icons')}
            />
          )}
        />
        <SettingRow
          id={omcSettingRowId('reduced-motion')}
          label={t('omc.reduced_motion')}
          hint={t('omc.reduced_motion_desc')}
          controlWidth="fit"
          control={(
            <ResponsiveSegmented<ReducedMotionPreference>
              value={reducedMotion.value}
              options={REDUCED_MOTION_PREFERENCES.map((value) => ({ value, label: t(REDUCED_MOTION_LABEL_KEYS[value]) }))}
              onChange={(next) => { void reducedMotion.set(next); }}
              aria-label={t('omc.reduced_motion')}
            />
          )}
        />
      </SettingsGroup>
    </>
  );
}
