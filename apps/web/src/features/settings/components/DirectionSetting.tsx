import { Segmented } from '../../../shared/components/ui/segmented';
import { SettingRow } from '../../../shared/components/common/SettingRow';
import { useI18n } from '../../../shared/i18n';
import { omcSettingRowId } from '../../../shared/types/omcSettings';

export function DirectionSetting() {
  const { direction, setDirection, t } = useI18n();
  return (
    <SettingRow
      id={omcSettingRowId('direction')}
      label={t('omc.direction')}
      hint={t('omc.direction_desc')}
      controlWidth="fit"
      control={(
        <Segmented
          value={direction}
          options={[
            { value: 'rtl', label: t('omc.direction_rtl') },
            { value: 'ltr', label: t('omc.direction_ltr') },
          ]}
          onChange={setDirection}
          aria-label={t('omc.direction')}
        />
      )}
    />
  );
}
