import { Select } from '@/shared/components/ui/select';
import { ClientMark } from '../../../shared/components/common/ClientMark';
import { useT } from '../../../shared/i18n';
import type { ConfigFieldDefinition } from '../../../shared/types/configSchema';
import { configField } from './configFields';
import {
  GOOGLE_ULTRA_PRESETS,
  GOOGLE_ULTRA_PRESET_BY_ID,
  getGoogleUltraPreset,
  matchGoogleUltraPreset,
  type GoogleUltraPresetId,
} from './googleUltraPresets';
import type { useConfigDraft } from './useConfigDraft';

const CLIENT_ID = configField('googleUltraClientId') as ConfigFieldDefinition;
const CLIENT_VERSION = configField('googleUltraClientVersion') as ConfigFieldDefinition;
const CLIENT_SECRET = configField('googleUltraClientSecret') as ConfigFieldDefinition;

/** Fills the Google AI Ultra client id, version and secret with one known client's set. */
export function GoogleUltraPresetSelect({ draft }: { draft: Pick<ReturnType<typeof useConfigDraft>, 'getFieldValue' | 'updateFieldsInDoc'> }) {
  const t = useT();
  const matchedPreset = matchGoogleUltraPreset({
    clientId: draft.getFieldValue(CLIENT_ID),
    clientVersion: draft.getFieldValue(CLIENT_VERSION),
    clientSecret: draft.getFieldValue(CLIENT_SECRET),
  });

  const handlePresetChange = (nextId: GoogleUltraPresetId | undefined) => {
    const preset = getGoogleUltraPreset(nextId);
    if (!preset) return;
    draft.updateFieldsInDoc([
      [CLIENT_ID, preset.clientId],
      [CLIENT_VERSION, preset.clientVersion],
      [CLIENT_SECRET, preset.clientSecret],
    ]);
  };

  return (
    <Select<GoogleUltraPresetId>
      id="cfg-google-ultra-preset"
      className="google-ultra-preset-select"
      value={matchedPreset?.id ?? null}
      placeholder={t('cfg.google_ultra_preset_placeholder')}
      prefix={
        matchedPreset ? (
          <span className="google-ultra-preset-prefix">{t('cfg.google_ultra_preset_label')}</span>
        ) : undefined
      }
      aria-label={t('cfg.google_ultra_preset_label')}
      popupMatchSelectWidth={false}
      options={GOOGLE_ULTRA_PRESETS.map((preset) => ({
        value: preset.id,
        label: preset.label,
      }))}
      labelRender={({ value, label }) => (
        <>
          <span className="google-ultra-preset-mark" aria-hidden="true">
            <ClientMark id={value} />
          </span>
          {label}
        </>
      )}
      optionRender={({ value, label }) => {
        const preset = GOOGLE_ULTRA_PRESET_BY_ID.get(value);
        return (
          <span className="google-ultra-preset-option">
            <span className="google-ultra-preset-identity">
              <span className="google-ultra-preset-mark" aria-hidden="true">
                <ClientMark id={value} />
              </span>
              <span className="google-ultra-preset-name">{label}</span>
            </span>
            {preset && <span className="google-ultra-preset-version">{preset.clientVersion}</span>}
          </span>
        );
      }}
      onChange={(nextId: GoogleUltraPresetId | undefined) => handlePresetChange(nextId)}
      data-testid="cfg-google-ultra-preset"
    />
  );
}
