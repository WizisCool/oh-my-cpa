import { Input } from '@/shared/components/ui/input';
import { Checkbox } from '@/shared/components/ui/checkbox';
import { Segmented } from '@/shared/components/ui/segmented';
import { NumberInput } from '../../../shared/components/common/NumberInput';
import { InfoHint } from '../../../shared/components/common/InfoHint';
import { useId } from 'react';
import { useT } from '../../../shared/i18n';
import type { ProviderConnectionPoolSettings, ProviderOverride } from '../../../shared/types/providers';
import type { ConnectionPoolDraft } from './connectionPool';
import styles from './ApiConnectionEditorDrawer.module.css';

interface Props {
  draft: ConnectionPoolDraft;
  onChange: (draft: ConnectionPoolDraft) => void;
  isGroup?: boolean;
  groupName?: string;
  groupSize?: number;
  defaults?: ProviderConnectionPoolSettings | null;
}

export function ConnectionPoolEditor({ draft, onChange, isGroup = false, groupName, groupSize = 1, defaults = null }: Props) {
  const t = useT();
  const id = useId();
  const titleId = `${id}-title`;
  const inheritedPool = isGroup ? null : defaults;
  const options: { value: ProviderOverride; label: string }[] = [
    { value: 'inherit', label: t(isGroup ? 'pool.default_fields' : 'pool.inherit_fields') },
    { value: 'enabled', label: t('policy.override_enabled') },
    { value: 'disabled', label: t('policy.override_disabled') },
  ];
  const title = t(isGroup ? 'pool.group_title' : 'pool.key_title');
  return <div role="group" aria-labelledby={titleId} className={styles['pool']}>
    <div className={styles['item-field-heading']}>
      <span id={titleId} className={`${styles['item-field-label-inline']} glyph-label`}>{title}</span>
      <InfoHint content={t('pool.limits_hint')} target={title} />
    </div>
    {isGroup && <div className={styles['policy-desc']}>{groupName ? t('pool.group_scope', { name: groupName, count: groupSize }) : t('pool.new_scope', { count: groupSize })}</div>}
    <Checkbox checked={draft.isConfigured} onCheckedChange={(checked) => onChange({ ...draft, isConfigured: checked })}>
      {t(isGroup ? 'pool.configure_group' : 'pool.configure_key')}
    </Checkbox>
    {draft.isConfigured && <>
      <div className={styles['policy-field']}>
        <div id={`${id}-enabled`} className={styles['item-field-label']}>{t('pool.enabled')}</div>
        <Segmented aria-labelledby={`${id}-enabled`} value={draft.enabled} options={options} onChange={enabled => onChange({ ...draft, enabled })} />
      </div>
      <div className={styles['policy-field']}>
        <label className={styles['item-field-label']} htmlFor={`${id}-timeout`}>{t('pool.timeout')}</label>
        <Input id={`${id}-timeout`} value={draft.idleConnTimeout} maxLength={128} placeholder={inheritedPool?.idle_conn_timeout || '300s'} onChange={event => onChange({ ...draft, idleConnTimeout: event.target.value })} />
      </div>
      <div className={styles['policy-field']}>
        <label className={styles['item-field-label']} htmlFor={`${id}-max`}>{t('pool.max_idle')}</label>
        <NumberInput id={`${id}-max`} className={styles['full-width']} value={draft.maxIdleConnsPerHost} precision={0} placeholder={String(inheritedPool?.max_idle_conns_per_host ?? 2)} onChange={maxIdleConnsPerHost => onChange({ ...draft, maxIdleConnsPerHost })} />
      </div>
    </>}
  </div>;
}
