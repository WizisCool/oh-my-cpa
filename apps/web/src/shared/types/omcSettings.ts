import type { MessageKey } from '../i18n/catalog';

/**
 * The console's own settings by section, in the order the page shows them.
 *
 * Every setting has an address, `/omc-settings#<id>`, which opens its section and lights its row. The
 * page takes its sections from here and the global search its entries, so a setting that is searchable
 * is one the page can lead to.
 */
export const OMC_SETTINGS_SECTIONS = [
  {
    id: 'appearance',
    labelKey: 'omc.section_appearance',
    settings: [
      { id: 'theme-mode', labelKey: 'omc.theme_mode' },
      { id: 'palette-light', labelKey: 'omc.palette_light' },
      { id: 'palette-dark', labelKey: 'omc.palette_dark' },
      { id: 'font-ui', labelKey: 'omc.font_ui' },
      { id: 'font-mono', labelKey: 'omc.font_mono' },
      { id: 'font-library', labelKey: 'omc.font_library' },
      { id: 'sidebar-entries', labelKey: 'omc.sidebar_entries' },
      { id: 'request-model-icons', labelKey: 'omc.request_model_icons' },
      { id: 'reduced-motion', labelKey: 'omc.reduced_motion' },
    ],
  },
  {
    id: 'language',
    labelKey: 'omc.section_language',
    settings: [
      { id: 'interface-language', labelKey: 'omc.language' },
      { id: 'direction', labelKey: 'omc.direction' },
      { id: 'timezone', labelKey: 'omc.timezone' },
      { id: 'display-currency', labelKey: 'omc.display_currency' },
      { id: 'exchange-rates', labelKey: 'omc.exchange_rate_refresh_interval' },
      { id: 'token-style', labelKey: 'omc.token_style' },
      { id: 'tps-calculation', labelKey: 'omc.tps_include_ttft' },
      { id: 'trend-color', labelKey: 'omc.trend_colour' },
    ],
  },
  {
    id: 'data',
    labelKey: 'omc.section_data',
    settings: [
      { id: 'quota-refresh', labelKey: 'omc.quota_auto_refresh_interval' },
      { id: 'quota-refresh-on-reset', labelKey: 'omc.quota_refresh_on_reset' },
      { id: 'pricing-sync', labelKey: 'omc.pricing_auto_sync_interval' },
      { id: 'data-retention', labelKey: 'omc.retention_records' },
    ],
  },
  {
    id: 'updates',
    labelKey: 'omc.section_updates',
    settings: [
      { id: 'release-check', labelKey: 'omc.release_check_interval' },
      { id: 'auto-update-omc', labelKey: 'omc.auto_update_omc' },
      { id: 'auto-update-cpa', labelKey: 'omc.auto_update_cpa' },
      { id: 'plugin-source', labelKey: 'omc.plugin_source' },
      { id: 'plugin-check', labelKey: 'omc.plugin_check_interval' },
    ],
  },
  {
    id: 'network',
    labelKey: 'omc.section_network',
    settings: [
      { id: 'network-proxy', labelKey: 'omc.section_proxy' },
      { id: 'github-token', labelKey: 'omc.section_github_token' },
    ],
  },
] as const satisfies readonly OmcSettingsSection[];

interface OmcSettingsSection {
  id: string;
  labelKey: MessageKey;
  settings: readonly { id: string; labelKey: MessageKey }[];
}

export type OmcSettingsSectionId = (typeof OMC_SETTINGS_SECTIONS)[number]['id'];
export type OmcSettingId = (typeof OMC_SETTINGS_SECTIONS)[number]['settings'][number]['id'];

export const omcSettingPath = (id: OmcSettingId | OmcSettingsSectionId): string => `/omc-settings#${id}`;

/** The element a setting's address leads to. */
export const omcSettingRowId = (id: OmcSettingId): string => `omc-setting-${id}`;

/** Where an address leads: a section, or a setting and the section it is in. An unknown one opens the first section. */
export function resolveOmcSettingsHash(hash: string): { sectionId: OmcSettingsSectionId; settingId?: OmcSettingId } {
  const address = hash.replace(/^#/, '');
  for (const section of OMC_SETTINGS_SECTIONS) {
    if (section.id === address) return { sectionId: section.id };
    const setting = section.settings.find((entry) => entry.id === address);
    if (setting) return { sectionId: section.id, settingId: setting.id };
  }
  return { sectionId: OMC_SETTINGS_SECTIONS[0].id };
}
