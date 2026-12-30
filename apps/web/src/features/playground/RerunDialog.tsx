import React from 'react';
import { AppModal } from '../../shared/components/common/AppModal';
import { SearchInput } from '../../shared/components/common/SearchInput';
import { ComposerPickerList } from '../../shared/components/workspace/ComposerPicker';
import type { PickerOptionGroup } from '../../shared/components/workspace/ComposerPicker';
import { ModelMark } from '../../shared/components/workspace/ModelMark';
import { useI18n } from '../../shared/i18n';
import { groupCallPointsByMaker } from '../../shared/types/modelSquare';
import { effectiveModel } from './state';
import type { Turn } from './state';
import styles from './PlaygroundPage.module.css';

export interface RerunDialogProps {
  /** The turn to ask again; the dialog is closed without one. */
  turn: Turn | undefined;
  /** The call points the current key serves. */
  models: readonly string[];
  onChoose: (turn: Turn, model: string) => void;
  onClose: () => void;
}

/** Every model the current key serves, to ask a turn's question again with one of them. */
export function RerunDialog({ turn, models, onChoose, onClose }: RerunDialogProps) {
  const { t } = useI18n();
  const [query, setQuery] = React.useState('');
  const needle = query.trim().toLowerCase();
  const asked = turn ? effectiveModel(turn.request) : '';
  const candidates = React.useMemo(() => models.filter(callPoint => callPoint !== asked), [models, asked]);
  const makerGroups = React.useMemo(() => groupCallPointsByMaker(candidates, query), [candidates, query]);
  const groups: PickerOptionGroup[] = makerGroups.map(group => ({
    key: `maker:${group.id}`,
    label: group.maker?.name ?? (makerGroups.length > 1 ? t('models.other_makers') : undefined),
    options: group.models.map(callPoint => ({ value: callPoint, label: callPoint, icon: <ModelMark callPoint={callPoint} /> })),
  }));
  return (
    <AppModal
      open={!!turn}
      size="small"
      title={t('pg.rerun.title')}
      footer={null}
      onCancel={() => { setQuery(''); onClose(); }}
      destroyOnHidden
      data-testid="playground-rerun-dialog"
    >
      <div className={styles['rerun-dialog']}>
        <SearchInput label={t('conversation.target.search')} value={query} onChange={setQuery} />
        {groups.length > 0 ? (
          <ComposerPickerList
            key={needle}
            label={t('conversation.model')}
            groups={groups}
            value=""
            shouldShowSelectionMark={false}
            onSelect={model => {
              if (!turn) return;
              setQuery('');
              onChoose(turn, model);
            }}
          />
        ) : (
          <p className={styles['rerun-empty']}>{t('conversation.target.no_match')}</p>
        )}
      </div>
    </AppModal>
  );
}
