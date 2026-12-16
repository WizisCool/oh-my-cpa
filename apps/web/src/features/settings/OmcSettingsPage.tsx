import { CurrencySettings } from './components/CurrencySettings';
import type { MessageKey } from '../../shared/i18n/catalog';
import { TimeZoneSelect } from '../../shared/components/common/TimeZoneSelect';
import { useTimeZoneSetting } from '../../shared/utils/TimeZoneProvider';
import React from 'react';
import { useLocation } from 'react-router-dom';
import { ColorPicker } from '@/shared/components/ui/color-picker';
import { Select } from '@/shared/components/ui/select';
import { Button } from '@/shared/components/ui/button';
import { Segmented } from '@/shared/components/ui/segmented';
import { Switch } from '../../shared/components/common/Switch';
import { ArrowDownOutlined, ArrowUpOutlined, CheckOutlined, PlusOutlined, WarningOutlined } from '../../shared/components/icons';
import { isChineseLanguage, useT, useI18n } from '../../shared/i18n';
import { LanguageSelect } from '../../shared/components/common/LanguageSelect';
import { useIsNarrowViewport } from '../../shared/hooks/useIsNarrowViewport';
import { useTheme } from '../../shared/theme/ThemeContext';
import {
  CONTRAST_FLOORS,
  CORE_TOKEN_CONTRAST_ROLES,
  CORE_TOKEN_KEYS,
  builtInPalettesForMode,
  derivePalette,
  getThemeRegistryRevision,
  listRegisteredThemes,
  resolvedRegisteredTheme,
  subscribeThemeRegistry,
  type ContrastRole,
  type ThemeCore,
  type ThemeMode,
} from '../../shared/theme/palette';
import { contrastRatio } from '../../shared/theme/colorMath';
import { resolveThemeText } from '../../shared/theme/themeContract';
import { THEME_MODE_PREFERENCES, RISE_HUES, resolveModePreference, type RiseHue, type ThemeModePreference } from '../../shared/theme/themePreference';
import { ThemeSwatch } from '../../shared/components/common/ThemeSwatch';
import { useTokenDisplayStyle } from '../../shared/types/tokenDisplayContext';
import type { TpsCalculationMode } from '../../shared/types/tpsCalculation';
import type { TokenNumberStyle } from '../../shared/types/tokenDisplay';
import { TOKEN_NUMBER_STYLES } from '../../shared/types/tokenDisplay';
import { PageHeader } from '../../shared/components/common/PageHeader';
import { useReducedMotionPreference } from '../../shared/hooks/useReducedMotionPreference';
import { REDUCED_MOTION_PREFERENCES, type ReducedMotionPreference } from '../../shared/utils/motionPreference';
import { SettingsGroup } from './components/SettingsGroup';
import { SettingRow } from '../../shared/components/common/SettingRow';
import { FontSettings } from './components/FontSettings';
import { AutoRefreshSettings } from './components/AutoRefreshSettings';
import { GitHubTokenSettings } from './components/GitHubTokenSettings';
import { DataRetentionSettings } from './components/DataRetentionSettings';
import { OutboundProxySettings } from './components/OutboundProxySettings';
import { SidebarNavSettings } from './components/SidebarNavSettings';
import { useOmcPluginSource } from '../../shared/hooks/useOmcPluginSource';
import { Notice } from '../../shared/components/feedback';


const MODE_LABEL_KEYS: Record<ThemeModePreference, MessageKey> = {
  light: 'omc.theme_mode_light',
  dark: 'omc.theme_mode_dark',
  system: 'omc.theme_mode_system',
};

const TOKEN_LABEL_KEYS: Record<keyof ThemeCore, MessageKey> = {
  bg: 'omc.token_bg',
  surface: 'omc.token_surface',
  elevated: 'omc.token_elevated',
  fg: 'omc.token_fg',
  fg2: 'omc.token_fg2',
  muted: 'omc.token_muted',
  meta: 'omc.token_meta',
  border: 'omc.token_border',
  accent: 'omc.token_accent',
};

const ROLE_LABEL_KEYS: Record<ContrastRole, MessageKey> = {
  text: 'omc.contrast_role_text',
  hint: 'omc.contrast_role_hint',
  quiet: 'omc.contrast_role_quiet',
  layer: 'omc.contrast_role_layer',
};

/**
 * OmcSettingsPage aggregates Oh My CPA's own console settings, separate from
 * CPA's gateway configuration.
 *
 * The page owns the preferences that used to live only in scattered shortcuts: the theme mode and
 * the two palettes behind it, the language the header's menu switches, and the token unit style
 * beside the dashboard's own readouts. Each control writes the same underlying setting its shortcut
 * writes, so the two cannot disagree, and an operator configuring a fresh deployment has one place
 * to look instead of discovering each control where it happens to surface.
 *
 * **The sidebar group comes last** because it is the setting here an operator touches once: it lists
 * the rail's own destinations, so taking an entry out of the rail is done by reading the entries the
 * rail has rather than by recalling what the console contains.
 *
 * **The appearance group is a mode and two palettes, not a list of palettes.** The header's control
 * answers "light or dark" and nothing else; which palette each of those two modes uses is a
 * considered choice an operator makes once, and it is made here where each candidate can be
 * previewed against the whole page. The two groups are always both present, whichever mode is in
 * force, because "the light palette" is a setting about light mode rather than a setting only
 * available *in* light mode - and choosing one here does not move the console, since a click that
 * changed two settings would be a click whose second effect the operator did not ask for.
 *
 * The editor is inline rather than in a drawer or a dialog for one reason: a palette *is* the page
 * around it. Nine swatches in a floating panel can be judged against each other and against nothing
 * else, while an inline editor over the console shows the side rail, the tables and the charts
 * repainting as the accent moves. Editing the mode the console is not in temporarily previews that
 * mode for the same reason, and says so while it does.
 *
 * It carries a single title and no subtitle, and each group is an open list of labelled rows rather
 * than a card, keeping the controls easy to scan without repeated headings or wrappers.
 * A sentence explaining *why* a switch exists is documentation, not interface.
 *
 * The chart grouping deliberately does **not** appear here. It changes what the two model panels
 * plot, so it belongs on those panels, where the operator reading them is - a second control on a
 * settings page would be a second place to look for one decision.
 *
 * The outbound network setting synchronizes its selected route to CPA through the guarded
 * configuration write path; the rest of CPA's configuration stays on the config page.
 */
const REDUCED_MOTION_LABEL_KEYS: Record<ReducedMotionPreference, MessageKey> = {
  on: 'omc.reduced_motion_on',
  system: 'omc.theme_mode_system',
  off: 'omc.reduced_motion_off',
};

const RISE_HUE_LABEL_KEYS: Record<RiseHue, MessageKey> = {
  danger: 'omc.trend_rise_red',
  success: 'omc.trend_rise_green',
};

/** Live arrow-pair swatch for the change-colour convention picker, reading the active palette's mixed trend tokens. */
const TrendConventionGlyphs: React.FC<{ riseHue: RiseHue }> = ({ riseHue }) => {
  const upClass = riseHue === 'danger' ? 'trend-convention-glyph-danger' : 'trend-convention-glyph-success';
  const downClass = riseHue === 'danger' ? 'trend-convention-glyph-success' : 'trend-convention-glyph-danger';
  return (
    <span className="trend-convention-glyphs">
      <ArrowUpOutlined className={upClass} />
      <ArrowDownOutlined className={downClass} />
    </span>
  );
};

export const OmcSettingsPage: React.FC = () => {
  const t = useT();
  const location = useLocation();
  const timezone = useTimeZoneSetting();
  const { lang } = useI18n();
  const {
    style,
    setStyle,
    tpsMode,
    setTpsMode,
    showModelIcons,
    setShowModelIcons,
  } = useTokenDisplayStyle();
  const { modePreference, setModePreference, systemMode, previewMode, themeMode, preferences, setRiseHue } = useTheme();
  // A multi-option picker cannot fit a phone's card as a row: its track is the sum of its labels,
  // and the items do not wrap, so later options paint past the card's edge. Below the console's
  // narrow breakpoint it becomes a vertical list instead, which is the shape that fits.
  const isNarrow = useIsNarrowViewport();
  const reducedMotion = useReducedMotionPreference();

  // Deep links such as `/omc-settings#github-token` scroll straight to the target settings group.
  React.useEffect(() => {
    const id = location.hash.replace(/^#/, '');
    if (!id) return;
    const target = document.getElementById(id);
    if (!target) return;
    const behavior = document.documentElement.dataset.reducedMotion === 'true' ? 'auto' : 'smooth';
    target.scrollIntoView({ behavior, block: 'start' });
  }, [location.hash]);

  // The Chinese scale is words - 万, 亿 - so it is offered only to a Chinese
  // console. The option stays visible and disabled rather than hidden: an
  // operator who knows the setting exists should find it and see why it is
  // unavailable, instead of concluding the console dropped it.
  const tokenStyleOptions = TOKEN_NUMBER_STYLES.map((value: TokenNumberStyle) => ({
    value,
    label: value === 'zh' ? t('omc.token_style_zh') : value === 'full' ? t('omc.token_style_full') : t('omc.token_style_en'),
    disabled: value === 'zh' && !isChineseLanguage(lang),
  }));

  // The preview note appears only when the console is showing a mode other than the one in force.
  // Previewing the mode already in force is not worth announcing: nothing moved.
  const isPreviewingOtherMode = previewMode !== undefined && previewMode !== resolveModePreference(modePreference, systemMode);

  return (
    <div className="terminal-page omc-settings-page">
      <PageHeader title={t('omc.title')} />

      {/* Behaviour and data lead, look and navigation follow: one column on a narrower frame,
          the two side by side once the frame is wide (`.omc-settings-columns` in index.css). */}
      <div className="omc-settings-columns">
        <div className="omc-settings-column">
          <SettingsGroup title={t('omc.section_display')}>
            <SettingRow
              label={t('omc.timezone')}
              hint={t('omc.timezone_desc')}
              control={<TimeZoneSelect value={timezone.value} serverTimezone={timezone.server} onChange={(zone) => { void timezone.set(zone === timezone.server ? '' : zone); }} />}
            />
            <CurrencySettings />
            <SettingRow
              label={t('omc.token_style')}
              hint={t('omc.token_style_desc')}
              control={
                <Segmented
                  value={style}
                  options={tokenStyleOptions}
                  onChange={(next) => setStyle(next as TokenNumberStyle)}
                  aria-label={t('omc.token_style')}
                  vertical={isNarrow}
                  block={isNarrow}
                />
              }
            />
            <SettingRow
              label={t('omc.tps_calculation_mode')}
              control={
                <Segmented
                  value={tpsMode}
                  options={[
                    { value: 'include_ttft', label: t('omc.tps_include_ttft') },
                    { value: 'exclude_ttft', label: t('omc.tps_exclude_ttft') },
                  ]}
                  onChange={(next) => setTpsMode(next as TpsCalculationMode)}
                  aria-label={t('omc.tps_calculation_mode')}
                  vertical={isNarrow}
                  block={isNarrow}
                />
              }
            />
            {tpsMode === 'exclude_ttft' && (
              <div className="settings-inline-notice">
                <Notice tone="warning" description={t('omc.tps_exclude_warning')} />
              </div>
            )}
            <SettingRow
              label={t('omc.request_model_icons')}
              control={
                <Switch
                  checked={showModelIcons}
                  onChange={(checked) => setShowModelIcons(checked)}
                  aria-label={t('omc.request_model_icons')}
                />
              }
            />
          </SettingsGroup>

          <AutoRefreshSettings />

          <GitHubTokenSettings />

          <OutboundProxySettings />

          <DataRetentionSettings />

          <PluginSourceGroup />
        </div>
        <div className="omc-settings-column">
          <SettingsGroup title={t('omc.section_appearance')}>
            <SettingRow
              label={t('omc.theme_mode')}
              description={modePreference === 'system'
                ? t('omc.theme_mode_desc', { mode: t(MODE_LABEL_KEYS[themeMode]) })
                : undefined}
              control={
                <Segmented
                  value={modePreference}
                  options={THEME_MODE_PREFERENCES.map((value) => ({ value, label: t(MODE_LABEL_KEYS[value]) }))}
                  onChange={(next) => setModePreference(next as ThemeModePreference)}
                  aria-label={t('omc.theme_mode')}
                  vertical={isNarrow}
                  block={isNarrow}
                />
              }
            />
            {isPreviewingOtherMode && (
              <p className="palette-preview-note" role="status">
                {t('omc.palette_previewing', { mode: t(MODE_LABEL_KEYS[previewMode as ThemeMode]) })}
              </p>
            )}
            <PaletteSetting mode="light" />
            <PaletteSetting mode="dark" />
            <SettingRow
              label={t('omc.trend_colour')}
              hint={t('omc.trend_colour_desc')}
              control={
                <Segmented
                  value={preferences.riseHue}
                  options={RISE_HUES.map((value) => ({
                    value,
                    icon: <TrendConventionGlyphs riseHue={value} />,
                    label: t(RISE_HUE_LABEL_KEYS[value]),
                  }))}
                  onChange={(next) => setRiseHue(next as RiseHue)}
                  aria-label={t('omc.trend_colour')}
                  vertical={isNarrow}
                  block={isNarrow}
                />
              }
            />
            <FontSettings />
            <SettingRow
              label={t('omc.language')}
              control={<LanguageSelect aria-label={t('omc.language')} />}
            />
            <SettingRow
              label={t('omc.reduced_motion')}
              hint={t('omc.reduced_motion_desc')}
              control={
                <Segmented
                  value={reducedMotion.value}
                  options={REDUCED_MOTION_PREFERENCES.map((value) => ({ value, label: t(REDUCED_MOTION_LABEL_KEYS[value]) }))}
                  onChange={(next) => { void reducedMotion.set(next as ReducedMotionPreference); }}
                  aria-label={t('omc.reduced_motion')}
                  vertical={isNarrow}
                  block={isNarrow}
                />
              }
            />
          </SettingsGroup>

          <SidebarNavSettings />
        </div>
      </div>
    </div>
  );
};

/** PluginSourceGroup is the switch for the OMC-Community plugin registry. */
const PluginSourceGroup: React.FC = () => {
  const t = useT();
  const source = useOmcPluginSource();
  return (
    <SettingsGroup title={t('omc.section_plugin_source')}>
      <SettingRow
        label={t('omc.plugin_source')}
        hint={t('omc.plugin_source_desc')}
        control={(
          <Switch
            checked={source.isEnabled}
            disabled={!source.isLoaded}
            onChange={(enabled) => void source.setEnabled(enabled)}
            aria-label={t('omc.plugin_source')}
          />
        )}
      />
    </SettingsGroup>
  );
};

/**
 * PaletteSetting is one mode's palette row, plus its editor directly beneath it.
 *
 * The editor is a sibling of the row rather than part of its control column, because the row hands
 * its control a column sized for a segmented picker and nine token rows with colour pickers need the
 * width of the card. Keeping the chooser inside the row is also what keeps the existing
 * "every settings control fits the column it is given" guarantee measurable.
 */
const PaletteSetting: React.FC<{ mode: ThemeMode }> = ({ mode }) => {
  const t = useT();
  const { editingCustomMode } = useTheme();
  return (
    <>
      <SettingRow
        label={t(mode === 'light' ? 'omc.palette_light' : 'omc.palette_dark')}
        control={<PaletteChooser mode={mode} />}
        isStacked
      />
      {editingCustomMode === mode && <CustomPaletteEditor mode={mode} />}
    </>
  );
};

/**
 * PaletteChooser lists the palettes one mode offers, and records the choice.
 *
 * A card that belongs to the mode the console is not in still records: the click says "light mode
 * uses Sandstone", not "show me Sandstone now". The mode control is the row above, and it is the one
 * that moves the console.
 */
const PaletteChooser: React.FC<{ mode: ThemeMode }> = ({ mode }) => {
  const t = useT();
  const { lang } = useI18n();
  const { preferences, setPaletteRef, openCustomEditor, customFor } = useTheme();
  React.useSyncExternalStore(subscribeThemeRegistry, getThemeRegistryRevision, getThemeRegistryRevision);
  const selected = preferences.palettes[mode];
  const custom = customFor(mode);
  const groupLabel = t(mode === 'light' ? 'omc.palette_light' : 'omc.palette_dark');

  return (
    <div className="theme-preset-grid" role="group" aria-label={groupLabel}>
      {listRegisteredThemes(mode).map((definition) => {
        const resolved = resolvedRegisteredTheme(definition.id);
        if (!resolved) return null;
        const isActive = selected === definition.id;
        const displayName = definition.nameKey ? t(definition.nameKey) : resolveThemeText(definition.label, lang, definition.id);
        const displayDesc = definition.descriptionKey ? t(definition.descriptionKey) : resolveThemeText(definition.description, lang);
        return (
          <button
            key={definition.id}
            type="button"
            className={`theme-preset-card${isActive ? ' is-active' : ''}`}
            aria-pressed={isActive}
            onClick={() => setPaletteRef(mode, definition.id)}
          >
            <ThemeSwatch palette={resolved.palette} className="theme-preset-preview" />
            <span className="theme-preset-name">{displayName}</span>
            {displayDesc && <span className="theme-preset-desc">{displayDesc}</span>}
          </button>
        );
      })}
      <button
        type="button"
        className={`theme-preset-card is-custom${selected === 'custom' ? ' is-active' : ''}${custom ? '' : ' is-empty'}`}
        aria-pressed={selected === 'custom'}
        onClick={() => openCustomEditor(mode)}
      >
        {custom ? (
          <ThemeSwatch palette={derivePalette(mode, custom.core)} className="theme-preset-preview" />
        ) : (
          <span className="theme-preset-preview theme-preset-blank" aria-hidden="true"><PlusOutlined /></span>
        )}
        <span className="theme-preset-name">{t('omc.palette_custom')}</span>
        <span className="theme-preset-desc">{t('omc.palette_custom_desc')}</span>
      </button>
    </div>
  );
};

/**
 * CustomPaletteEditor is the nine authored tokens, live.
 *
 * Dragging a colour repaints the console on that frame and writes nothing; the change reaches the
 * deployment when the picker reports the drag finished. That is the split that makes an in-place
 * editor worth having without turning one gesture into forty requests, and it means an abandoned
 * drag never leaves a half-chosen palette stored anywhere.
 */
const CustomPaletteEditor: React.FC<{ mode: ThemeMode }> = ({ mode }) => {
  const t = useT();
  const {
    customFor,
    updateCustomCore,
    updateCustomBase,
    resetCustomPalette,
    commitCustomPalette,
    closeCustomEditor,
  } = useTheme();
  const custom = customFor(mode);
  if (!custom) return null;

  const setToken = (key: keyof ThemeCore, value: string) => {
    updateCustomCore(mode, { ...custom.core, [key]: value });
  };

  return (
    <div className="palette-editor" role="group" aria-label={t('omc.palette_editor_label', { mode: t(mode === 'light' ? 'omc.palette_light' : 'omc.palette_dark') })}>
      <div className="palette-editor-head">
        <label className="palette-editor-field">
          <span className="palette-editor-field-label">{t('omc.palette_base')}</span>
          <Select
            value={custom.base}
            onChange={(next) => updateCustomBase(mode, next)}
            // Only the palettes of this mode. A palette belongs to a mode - its nine tokens are chosen for
            // that mode's surfaces and its text ladder points one way - so offering the other mode's
            // palettes here would let an operator start a light palette from a dark one and then have to
            // author every token back out of it, which is not what "start from" is for.
            options={builtInPalettesForMode(mode).map((definition) => ({
              value: definition.id,
              label: t(definition.nameKey),
            }))}
            aria-label={t('omc.palette_base')}
          />
        </label>
        <div className="palette-editor-actions">
          <Button onClick={() => resetCustomPalette(mode)}>
            {t('omc.palette_reset')}
          </Button>
          <Button variant="primary" onClick={closeCustomEditor}>{t('omc.palette_done')}</Button>
        </div>
      </div>
      <div className="palette-token-list">
        {CORE_TOKEN_KEYS.map((key) => (
          <PaletteTokenRow
            key={key}
            tokenKey={key}
            value={custom.core[key]}
            page={custom.core.bg}
            onChange={(value) => setToken(key, value)}
            onCommit={() => commitCustomPalette(mode)}
          />
        ))}
      </div>
    </div>
  );
};

/**
 * PaletteTokenRow is one authored token: its name, its colour, and what it measures against the page.
 *
 * The number is judged against the token's *role*, not one threshold. `fg` is body text and answers
 * to 4.5:1; `muted` is the hint step and `meta` the footnote step below it; the surface and border
 * steps are layers and have no text floor at all. One threshold would leave two of every correct
 * palette's rows permanently marked, and an indicator that is always lit is an indicator nobody
 * reads. The role and its floor travel in the tooltip, so the marker never has to be memorised.
 */
const PaletteTokenRow: React.FC<{
  tokenKey: keyof ThemeCore;
  value: string;
  page: string;
  onChange: (value: string) => void;
  onCommit: () => void;
}> = ({ tokenKey, value, page, onChange, onCommit }) => {
  const t = useT();
  const role = CORE_TOKEN_CONTRAST_ROLES[tokenKey];
  const floor = CONTRAST_FLOORS[role];
  const ratio = contrastRatio(value, page);
  const status = floor === undefined ? 'layer' : ratio >= floor ? 'ok' : 'low';
  return (
    <div className="palette-token-row">
      <span className="palette-token-name">{t(TOKEN_LABEL_KEYS[tokenKey])}</span>
      <ColorPicker
        value={value}
        aria-label={t(TOKEN_LABEL_KEYS[tokenKey])}
        showText
        onChange={(hex) => onChange(hex)}
        onChangeComplete={() => onCommit()}
      />
      <span
        className={`palette-token-ratio is-${status}`}
        data-tip={
          floor === undefined
            ? t('omc.contrast_layer')
            : t('omc.contrast_floor', { floor: String(floor), role: t(ROLE_LABEL_KEYS[role]) })
        }
      >
        {status === 'ok' && (
          <>
            <CheckOutlined className="palette-token-ratio-icon" aria-hidden="true" />
            <span className="sr-only">{t('omc.contrast_pass')} </span>
          </>
        )}
        {status === 'low' && (
          <>
            <WarningOutlined className="palette-token-ratio-icon" aria-hidden="true" />
            <span className="sr-only">{t('omc.contrast_low')} </span>
          </>
        )}
        <span>{ratio.toFixed(1)}:1</span>
      </span>
    </div>
  );
};
