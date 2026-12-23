import { translateOr } from '../../shared/i18n/catalog';
import React from 'react';
import { Segmented } from '@/shared/components/ui/segmented';
import { cn } from '@/shared/lib/utils';
import { CopyButton } from '../../shared/components/common/CopyButton';
import { ListLoading } from '../../shared/components/common/PageLoading';
import workspace from '../../shared/components/workspace/Workspace.module.css';
import { useI18n } from '../../shared/i18n';
import { capabilityDescription, capabilityTitle } from '../../shared/i18n/capabilities';
import { groupCapabilities } from './state';
import type { Capability } from './state';
import styles from './AgentPage.module.css';
import { LoadFailure } from '../../shared/components/feedback';
import { SearchInput } from '../../shared/components/common/SearchInput';
import { FilterItem, FilterTransition } from '../../shared/motion/filter';

/** The pip each permission group carries: reading is not a verdict, changing is a caution, destroying is the alarm. */
const PERMISSION_TONE: Record<string, string> = { read: 'default', write: 'warning', destructive: 'error' };

const PERMISSIONS = ['read', 'write', 'destructive'] as const;
const ADAPTERS = ['agent', 'mcp'] as const;

export interface CapabilityDirectoryProps {
  capabilities: readonly Capability[];
  isPending: boolean;
  isError: boolean;
  onRetry: () => void;
}

/**
 * What the agent can do, before it does it.
 *
 * The registry is the agent's entire authority, and this is the same list the model is offered -
 * not a curated subset - so an operator can read the destructive entries before approving
 * anything, and can tell a missing capability from a badly worded request. The groups are in a
 * fixed order rather than alphabetical, so the destructive set is always in the same place.
 *
 * Each row reads in the operator's language, but the identifier stays beside the title and an
 * expanded row also shows the registry's own description, because that is the text the model
 * decides from and the localized sentence is only the console's paraphrase of it.
 *
 * It is an open list, one hairline row per capability: a card per entry would turn a registry of
 * dozens into a column of boxes whose borders are louder than the names in them.
 */
export const CapabilityDirectory = React.memo(function CapabilityDirectory({ capabilities, isPending, isError, onRetry }: CapabilityDirectoryProps) {
  const { t } = useI18n();
  const [query, setQuery] = React.useState('');
  const [permission, setPermission] = React.useState('');
  const [adapter, setAdapter] = React.useState('');
  const [expanded, setExpanded] = React.useState('');
  const groups = React.useMemo(
    () => groupCapabilities(capabilities, { query, permission, adapter }, capability => [
      capability.name,
      capabilityTitle(capability.name, t),
      capabilityDescription(capability.name, capability.description, t),
      capability.description,
    ].join(' ')),
    [capabilities, query, permission, adapter, t],
  );
  // The two callers are offered as a filter only when they are not given the same list.
  const hasAdapters = capabilities.some(item => item.adapters && !ADAPTERS.every(name => item.adapters?.includes(name)));

  return (
    <div className={workspace['panel']} data-testid="agent-directory">
      <div className={styles['directory-head']}>
        <p className={workspace['field-hint']}>{t('agent.directory.hint')}</p>
        <SearchInput
          label={t('agent.directory.search')}
          value={query}
          onChange={setQuery}
        />
        <div className={styles['directory-filters']}>
          <Segmented
            size="sm"
            aria-label={t('agent.call.permission')}
            value={permission}
            onChange={setPermission}
            options={[{ value: '', label: t('common.all') }, ...PERMISSIONS.map(value => ({ value, label: t(`agent.permission.${value}`) }))]}
          />
          {hasAdapters && (
            <Segmented
              size="sm"
              aria-label={t('agent.directory.adapter')}
              value={adapter}
              onChange={setAdapter}
              options={[{ value: '', label: t('common.all') }, ...ADAPTERS.map(value => ({ value, label: t(`agent.directory.adapter.${value}`) }))]}
            />
          )}
        </div>
      </div>
      {isError && <div className={styles['directory-note']}><LoadFailure title={t('agent.error.gateway')} onRetry={onRetry} /></div>}
      {isPending && <ListLoading rows={5} className={styles['directory-note']} />}
      {!isPending && !isError && groups.length === 0 && <p className={styles['directory-note']}>{t('agent.directory.empty')}</p>}
      {groups.map(group => (
        <section key={group.permission} className={styles['group']} aria-label={translateOr(t, `agent.permission.${group.permission}`, group.permission)}>
          <h3 className={styles['group-head']}>
            <span className={workspace['pip']} data-tone={PERMISSION_TONE[group.permission]} aria-hidden="true" />
            <span>{translateOr(t, `agent.permission.${group.permission}`, group.permission)}</span>
            <span className={styles['count']}>{group.items.length}</span>
          </h3>
          <ul className={styles['capabilities']}>
            <FilterTransition itemKeys={group.items.map((capability) => capability.name)}>
              {group.items.map(capability => {
                const isExpanded = expanded === capability.name;
                const title = capabilityTitle(capability.name, t);
                const description = capabilityDescription(capability.name, capability.description, t);
                return (
                  <FilterItem as="li" key={capability.name} className={styles['capability']}>
                    <button
                      type="button"
                      className={styles['capability-body']}
                      aria-expanded={isExpanded}
                      onClick={() => setExpanded(isExpanded ? '' : capability.name)}
                    >
                      <span className={styles['capability-title']}>
                        <span className={styles['capability-label']}>{title}</span>
                        {title !== capability.name && <code className={styles['capability-name']}>{capability.name}</code>}
                      </span>
                      <span className={cn(styles['capability-description'], isExpanded && styles['is-expanded'])}>
                        {description}
                      </span>
                      {isExpanded && description !== capability.description && (
                        <span className={styles['capability-model']}>
                          <span className={styles['capability-model-label']}>{t('agent.directory.model_description')}</span>
                          <span lang="en">{capability.description}</span>
                        </span>
                      )}
                    </button>
                    <CopyButton text={capability.name} label={`${t('agent.directory.copy_name')}: ${capability.name}`} />
                  </FilterItem>
                );
              })}
            </FilterTransition>
          </ul>
        </section>
      ))}
    </div>
  );
});
