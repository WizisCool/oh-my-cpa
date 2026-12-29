import React from 'react';
import { cn } from '@/shared/lib/utils';
import { Button } from '@/shared/components/ui/button';
import { ColorPicker } from '@/shared/components/ui/color-picker';
import { Select } from '@/shared/components/ui/select';
import { Fold } from '../../../shared/components/common/Fold';
import { SettingRow } from '../../../shared/components/common/SettingRow';
import { CheckOutlined, PlusOutlined, WarningOutlined } from '../../../shared/components/icons';
import { useI18n, useT } from '../../../shared/i18n';
import type { MessageKey } from '../../../shared/i18n/catalog';
import { contrastRatio } from '../../../shared/theme/colorMath';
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
  type ThemePalette,
} from '../../../shared/theme/palette';
import { useTheme } from '../../../shared/theme/ThemeContext';
import { resolveThemeText } from '../../../shared/theme/themeContract';
import { resolveModePreference } from '../../../shared/theme/themePreference';
import { omcSettingRowId } from '../../../shared/types/omcSettings';
import styles from './PaletteRows.module.css';

const PALETTE_LABEL_KEYS: Record<ThemeMode, MessageKey> = {
  light: 'omc.palette_light',
  dark: 'omc.palette_dark',
};

const MODE_LABEL_KEYS: Record<ThemeMode, MessageKey> = {
  light: 'omc.theme_mode_light',
  dark: 'omc.theme_mode_dark',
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
 * One row per mode, both always present: which palette light mode wears is a setting about light mode,
 * not one that exists only in it. Choosing one records it and leaves the console in the mode it is in;
 * the row above is the one that moves it.
 */
export function PaletteRows() {
  const { editingCustomMode, closeCustomEditor } = useTheme();
  // Leaving Appearance unmounts the inline editor; invoke the latest close handler through a ref
  // so token edits never rerun cleanup while switching sections or leaving the page always ends
  // the temporary mode preview.
  const closeRef = React.useRef(closeCustomEditor);
  closeRef.current = closeCustomEditor;
  React.useEffect(() => () => closeRef.current(), []);
  return (['light', 'dark'] as const).map((mode) => (
    <React.Fragment key={mode}>
      <PaletteRow mode={mode} />
      <Fold isOpen={editingCustomMode === mode}>
        <CustomPaletteEditor mode={mode} />
      </Fold>
    </React.Fragment>
  ));
}

function PaletteRow({ mode }: { mode: ThemeMode }) {
  const t = useT();
  const { lang } = useI18n();
  const { preferences, setPaletteRef, openCustomEditor, closeCustomEditor, editingCustomMode, customFor } = useTheme();
  React.useSyncExternalStore(subscribeThemeRegistry, getThemeRegistryRevision, getThemeRegistryRevision);
  const selected = preferences.palettes[mode];
  const custom = customFor(mode);
  const isEditing = editingCustomMode === mode;
  const label = t(PALETTE_LABEL_KEYS[mode]);

  return (
    <SettingRow
      id={omcSettingRowId(mode === 'light' ? 'palette-light' : 'palette-dark')}
      label={label}
      controlWidth="long"
      control={(
        <div className={styles['tiles']} role="group" aria-label={label}>
          {listRegisteredThemes(mode).map((definition) => {
            const resolved = resolvedRegisteredTheme(definition.id);
            if (!resolved) return null;
            const description = definition.descriptionKey
              ? t(definition.descriptionKey)
              : resolveThemeText(definition.description, lang);
            return (
              <button
                key={definition.id}
                type="button"
                className={styles['tile']}
                aria-pressed={selected === definition.id}
                data-tip={description || undefined}
                onClick={() => setPaletteRef(mode, definition.id)}
              >
                <PaletteThumbnail palette={resolved.palette} />
                <span className={styles['name']}>
                  {definition.nameKey ? t(definition.nameKey) : resolveThemeText(definition.label, lang, definition.id)}
                </span>
              </button>
            );
          })}
          <button
            type="button"
            className={styles['tile']}
            aria-pressed={selected === 'custom'}
            aria-expanded={isEditing}
            data-tip={t('omc.palette_custom_desc')}
            onClick={() => { if (isEditing) closeCustomEditor(); else openCustomEditor(mode); }}
          >
            {custom
              ? <PaletteThumbnail palette={derivePalette(mode, custom.core)} />
              : <span className={cn(styles['thumbnail'], styles['is-empty'])} aria-hidden="true"><PlusOutlined /></span>}
            <span className={styles['name']}>{t('omc.palette_custom')}</span>
          </button>
        </div>
      )}
    />
  );
}

/**
 * A palette drawn as what it colours: the console in miniature, navigation beside a panel of text with
 * its primary action. Its colours come from the palette itself, never the page's variables, since most
 * of the palettes on show are not the one in force.
 */
function PaletteThumbnail({ palette }: { palette: ThemePalette }) {
  return (
    <span
      className={styles['thumbnail']}
      aria-hidden="true"
      style={{
        '--thumb-canvas': palette.canvas,
        '--thumb-panel': palette.bg,
        '--thumb-edge': palette.border,
        '--thumb-ink': palette.fg,
        '--thumb-quiet': palette.meta,
        '--thumb-accent': palette.accent,
        '--thumb-primary': palette.primary,
      } as React.CSSProperties}
    >
      <span className={styles['thumb-nav']}><i /><i /><i /></span>
      <span className={styles['thumb-panel']}><i /><i /><i /><i /></span>
    </span>
  );
}

/**
 * The nine authored tokens, edited in the page rather than over it: a palette is judged by the console
 * repainting around it. Dragging a colour repaints on that frame and stores nothing; the picker's own
 * end of the gesture is the one write. The other mode's palette is shown in its own mode while it is
 * being edited, which the editor says.
 */
function CustomPaletteEditor({ mode }: { mode: ThemeMode }) {
  const t = useT();
  const {
    customFor,
    updateCustomCore,
    updateCustomBase,
    resetCustomPalette,
    commitCustomPalette,
    closeCustomEditor,
    modePreference,
    systemMode,
  } = useTheme();
  const custom = customFor(mode);
  if (!custom) return null;
  const isPreview = mode !== resolveModePreference(modePreference, systemMode);

  return (
    <div className={styles['editor']} role="group" aria-label={t('omc.palette_editor_label', { mode: t(PALETTE_LABEL_KEYS[mode]) })}>
      <div className={styles['editor-head']}>
        <span className={styles['base-label']}>{t('omc.palette_base')}</span>
        <Select
          value={custom.base}
          onChange={(next) => updateCustomBase(mode, next)}
          // Only this mode's: a palette's nine tokens are chosen for the way its own mode's text ladder points.
          options={builtInPalettesForMode(mode).map((definition) => ({ value: definition.id, label: t(definition.nameKey) }))}
          aria-label={t('omc.palette_base')}
        />
        {isPreview && (
          <span className={styles['preview-note']} role="status">
            {t('omc.palette_previewing', { mode: t(MODE_LABEL_KEYS[mode]) })}
          </span>
        )}
        <span className={styles['editor-actions']}>
          <Button variant="ghost" onClick={() => resetCustomPalette(mode)}>{t('omc.palette_reset')}</Button>
          <Button onClick={closeCustomEditor}>{t('omc.palette_done')}</Button>
        </span>
      </div>
      <div className={styles['tokens']}>
        {CORE_TOKEN_KEYS.map((key) => (
          <PaletteTokenRow
            key={key}
            tokenKey={key}
            value={custom.core[key]}
            page={custom.core.bg}
            onChange={(value) => updateCustomCore(mode, { ...custom.core, [key]: value })}
            onCommit={() => commitCustomPalette(mode)}
          />
        ))}
      </div>
    </div>
  );
}

/**
 * One authored token: its name, what it measures against the page, and its colour. The ratio is judged
 * by the token's role, not by one threshold - body text answers to 4.5:1, a hint and a footnote to less,
 * and a layer to nothing - so a correct palette marks no row.
 */
function PaletteTokenRow({ tokenKey, value, page, onChange, onCommit }: {
  tokenKey: keyof ThemeCore;
  value: string;
  page: string;
  onChange: (value: string) => void;
  onCommit: () => void;
}) {
  const t = useT();
  const role = CORE_TOKEN_CONTRAST_ROLES[tokenKey];
  const floor = CONTRAST_FLOORS[role];
  const ratio = contrastRatio(value, page);
  const status = floor === undefined ? 'layer' : ratio >= floor ? 'ok' : 'low';
  return (
    <div className={styles['token']}>
      <span className={styles['token-name']}>{t(TOKEN_LABEL_KEYS[tokenKey])}</span>
      <span
        className={cn(styles['ratio'], styles[`is-${status}`])}
        data-tip={floor === undefined
          ? t('omc.contrast_layer')
          : t('omc.contrast_floor', { floor: String(floor), role: t(ROLE_LABEL_KEYS[role]) })}
      >
        {status === 'ok' && (
          <>
            <CheckOutlined aria-hidden="true" />
            <span className="sr-only">{t('omc.contrast_pass')} </span>
          </>
        )}
        {status === 'low' && (
          <>
            <WarningOutlined aria-hidden="true" />
            <span className="sr-only">{t('omc.contrast_low')} </span>
          </>
        )}
        {ratio.toFixed(1)}:1
      </span>
      <ColorPicker
        value={value}
        aria-label={t(TOKEN_LABEL_KEYS[tokenKey])}
        showText
        onChange={onChange}
        onChangeComplete={onCommit}
      />
    </div>
  );
}
