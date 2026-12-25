import { Segmented } from '../../../shared/components/ui/segmented';
import { SettingRow } from '../../../shared/components/common/SettingRow';
import { useIsNarrowViewport } from '../../../shared/hooks/useIsNarrowViewport';
import { useI18n } from '../../../shared/i18n';

export function DirectionSetting() {
  const { direction, setDirection, t } = useI18n();
  const isNarrow = useIsNarrowViewport();
  return (
    <SettingRow
      label={t('omc.direction')}
      hint={t('omc.direction_desc')}
      control={(
        <Segmented
          value={direction}
          options={[
            { value: 'rtl', label: t('omc.direction_rtl') },
            { value: 'ltr', label: t('omc.direction_ltr') },
          ]}
          onChange={setDirection}
          aria-label={t('omc.direction')}
          vertical={isNarrow}
          block={isNarrow}
        />
      )}
    />
  );
}
