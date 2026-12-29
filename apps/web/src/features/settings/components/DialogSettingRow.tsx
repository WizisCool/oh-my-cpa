import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { SettingRow } from '../../../shared/components/common/SettingRow';
import { useT } from '../../../shared/i18n';
import { omcSettingRowId, type OmcSettingId } from '../../../shared/types/omcSettings';

export interface DialogSettingRowProps {
  id: OmcSettingId;
  label: string;
  hint?: string;
  /** What the setting stands at. */
  value?: React.ReactNode;
  isDisabled?: boolean;
  onEdit: () => void;
}

/**
 * A setting that is more than one value - a list, or a form that is saved as a whole. The page keeps
 * its line and says where it stands, and a dialog edits it, so everything on the page itself applies
 * the moment it is chosen and an unfinished draft never outlives the form it is in.
 */
export function DialogSettingRow({ id, label, hint, value, isDisabled, onEdit }: DialogSettingRowProps) {
  const t = useT();
  return (
    <SettingRow
      id={omcSettingRowId(id)}
      label={label}
      hint={hint}
      value={value}
      controlWidth="fit"
      control={(
        <Button
          disabled={isDisabled}
          aria-label={t('common.action_on', { action: t('common.edit'), target: label })}
          onClick={onEdit}
        >
          {t('common.edit')}
        </Button>
      )}
    />
  );
}
