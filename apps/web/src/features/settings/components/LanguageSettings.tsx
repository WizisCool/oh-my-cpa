import { ArrowDownOutlined, ArrowUpOutlined } from '../../../shared/components/icons';
import { LanguageSelect } from '../../../shared/components/common/LanguageSelect';
import { ResponsiveSegmented } from '../../../shared/components/common/ResponsiveSegmented';
import { SettingRow } from '../../../shared/components/common/SettingRow';
import { SettingsGroup } from '../../../shared/components/common/SettingsGroup';
import { Switch } from '../../../shared/components/common/Switch';
import { TimeZoneSelect } from '../../../shared/components/common/TimeZoneSelect';
import { isChineseLanguage, useI18n } from '../../../shared/i18n';
import type { MessageKey } from '../../../shared/i18n/catalog';
import { useTheme } from '../../../shared/theme/ThemeContext';
import { RISE_HUES, type RiseHue } from '../../../shared/theme/themePreference';
import { omcSettingRowId } from '../../../shared/types/omcSettings';
import { TOKEN_NUMBER_STYLES, type TokenNumberStyle } from '../../../shared/types/tokenDisplay';
import { useTokenDisplayStyle } from '../../../shared/types/tokenDisplayContext';
import { useTimeZoneSetting } from '../../../shared/utils/TimeZoneProvider';
import { CurrencyRows } from './CurrencyRows';
import { DirectionSetting } from './DirectionSetting';

const TOKEN_STYLE_LABEL_KEYS: Record<TokenNumberStyle, MessageKey> = {
  'en-compact': 'omc.token_style_en',
  zh: 'omc.token_style_zh',
  full: 'omc.token_style_full',
};

const RISE_HUE_LABEL_KEYS: Record<RiseHue, MessageKey> = {
  danger: 'omc.trend_rise_red',
  success: 'omc.trend_rise_green',
};

/** The change-colour convention drawn in the palette's own trend tokens, as the charts draw it. */
function TrendConventionGlyphs({ riseHue }: { riseHue: RiseHue }) {
  const fallHue = riseHue === 'danger' ? 'success' : 'danger';
  return (
    <span className="trend-convention-glyphs">
      <ArrowUpOutlined className={`trend-convention-glyph-${riseHue}`} />
      <ArrowDownOutlined className={`trend-convention-glyph-${fallHue}`} />
    </span>
  );
}

/** How the console speaks and writes: its language, then the conventions its times, prices and figures follow. */
export function LanguageSettings() {
  const { t, lang } = useI18n();
  const timezone = useTimeZoneSetting();
  const { preferences, setRiseHue } = useTheme();
  const { style, setStyle, tpsMode, setTpsMode } = useTokenDisplayStyle();
  return (
    <>
      <SettingsGroup title={t('omc.group_language_time')}>
        <SettingRow
          id={omcSettingRowId('interface-language')}
          label={t('omc.language')}
          controlWidth="medium"
          control={<LanguageSelect aria-label={t('omc.language')} />}
        />
        <DirectionSetting />
        <SettingRow
          id={omcSettingRowId('timezone')}
          label={t('omc.timezone')}
          hint={t('omc.timezone_desc')}
          value={!timezone.value || timezone.value === timezone.server ? t('omc.timezone_server') : undefined}
          controlWidth="medium"
          control={(
            <TimeZoneSelect
              value={timezone.value}
              serverTimezone={timezone.server}
              onChange={(zone) => { void timezone.set(zone === timezone.server ? '' : zone); }}
            />
          )}
        />
      </SettingsGroup>

      <SettingsGroup title={t('omc.group_numbers')}>
        <CurrencyRows />
        <SettingRow
          id={omcSettingRowId('token-style')}
          label={t('omc.token_style')}
          hint={t('omc.token_style_desc')}
          controlWidth="fit"
          control={(
            <ResponsiveSegmented<TokenNumberStyle>
              value={style}
              // The Chinese scale is words - 万, 亿 - so only a Chinese console can take it. The option stays
              // in place, disabled, for an operator who knows the setting and would look for it.
              options={TOKEN_NUMBER_STYLES.map((value) => ({
                value,
                label: t(TOKEN_STYLE_LABEL_KEYS[value]),
                disabled: value === 'zh' && !isChineseLanguage(lang),
              }))}
              onChange={setStyle}
              aria-label={t('omc.token_style')}
            />
          )}
        />
        <SettingRow
          id={omcSettingRowId('tps-calculation')}
          label={t('omc.tps_include_ttft')}
          description={tpsMode === 'exclude_ttft'
            ? <span className="setting-note is-warn" role="status">{t('omc.tps_exclude_warning')}</span>
            : undefined}
          controlWidth="fit"
          control={(
            <Switch
              checked={tpsMode === 'include_ttft'}
              onChange={(isIncluded) => setTpsMode(isIncluded ? 'include_ttft' : 'exclude_ttft')}
              aria-label={t('omc.tps_include_ttft')}
            />
          )}
        />
        <SettingRow
          id={omcSettingRowId('trend-color')}
          label={t('omc.trend_colour')}
          hint={t('omc.trend_colour_desc')}
          controlWidth="fit"
          control={(
            <ResponsiveSegmented<RiseHue>
              value={preferences.riseHue}
              options={RISE_HUES.map((value) => ({
                value,
                icon: <TrendConventionGlyphs riseHue={value} />,
                label: t(RISE_HUE_LABEL_KEYS[value]),
              }))}
              phoneMaxInline={1}
              onChange={setRiseHue}
              aria-label={t('omc.trend_colour')}
            />
          )}
        />
      </SettingsGroup>
    </>
  );
}
