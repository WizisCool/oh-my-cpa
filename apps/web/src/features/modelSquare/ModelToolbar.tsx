import React from 'react';
import { cn } from '@/shared/lib/utils';
import { Button } from '@/shared/components/ui/button';
import { Popover, PopoverContent, PopoverTrigger } from '@/shared/components/ui/popover';
import { SearchInput } from '../../shared/components/common/SearchInput';
import { ToggleTag } from '../../shared/components/common/Tag';
import { ToolButton } from '../../shared/components/common/ToolButton';
import { ArrowDownOutlined, ArrowUpOutlined, CheckSquareOutlined, CloseOutlined, FilterOutlined } from '../../shared/components/icons';
import { ProviderBrandIcon } from '../../shared/components/LobeIcon';
import { useT } from '../../shared/i18n';
import type { ModelConnection } from './modelConnections';
import { MODEL_CAPABILITIES, MODEL_SORT_KEYS, type ModelCapability, type ModelSort, type ModelSortKey } from './modelListing';
import { SORT_LABELS } from './ModelList';
import styles from './ModelToolbar.module.css';

export interface ModelToolbarProps {
  search: string;
  onSearch: (text: string) => void;
  capabilities: readonly ModelCapability[];
  onCapabilities: (next: readonly ModelCapability[]) => void;
  /** Every connection that serves a listed name, and the one the list is held to. */
  connections: readonly ModelConnection[];
  connection?: ModelConnection;
  onConnection: (id: string) => void;
  onClear: () => void;
  isSelecting: boolean;
  onSelecting: (isSelecting: boolean) => void;
  /** The columns' own order control, for a layout that has no column names to press. */
  sorting?: { sort?: ModelSort; onSort: (key: ModelSortKey) => void };
  /** The page's own tools, where a phone has no head to hold them. */
  tools?: React.ReactNode;
  /** How many names the list shows, announced as it changes. */
  status: string;
}

/**
 * The search, and what narrows the list beside it. The filters open from one glyph because most
 * visits never need them; one in force stands beside the search as a chip that takes itself away.
 */
export const ModelToolbar: React.FC<ModelToolbarProps> = ({
  search, onSearch, capabilities, onCapabilities, connections, connection, onConnection, onClear, isSelecting, onSelecting, sorting, tools, status,
}) => {
  const t = useT();
  const toggle = (capability: ModelCapability) => onCapabilities(capabilities.includes(capability) ? capabilities.filter(item => item !== capability) : [...capabilities, capability]);
  const isFiltered = capabilities.length > 0 || connection !== undefined;
  // Two connections may go by one name; where each leads then tells them apart.
  const nameOf = (item: ModelConnection) => (item.origin && connections.some(other => other !== item && other.name === item.name) ? `${item.name} (${item.origin})` : item.name);
  return (
    <div className={styles.toolbar} role="search">
      <SearchInput className={styles.search} label={t('models.search')} value={search} onChange={onSearch} spellCheck={false} autoComplete="off" />
      <Popover>
        <PopoverTrigger render={<ToolButton variant={isFiltered ? 'active' : 'secondary'} icon={<FilterOutlined />} label={t('models.filters')} data-testid="model-filters" />} />
        <PopoverContent placement="bottomLeft" className={styles.panel} aria-label={t('models.filters')}>
          {sorting && (
            <FilterGroup label={t('models.sort_by')}>
              {MODEL_SORT_KEYS.map(key => {
                const label = t(SORT_LABELS[key]);
                if (sorting.sort?.key !== key) return <ToggleTag key={key} checked={false} onChange={() => sorting.onSort(key)}>{label}</ToggleTag>;
                const { isDescending } = sorting.sort;
                return (
                  <ToggleTag key={key} checked onChange={() => sorting.onSort(key)} aria-label={t(isDescending ? 'insights.sort_status_desc' : 'insights.sort_status_asc', { column: label })}>
                    {label}{isDescending ? <ArrowDownOutlined aria-hidden="true" /> : <ArrowUpOutlined aria-hidden="true" />}
                  </ToggleTag>
                );
              })}
            </FilterGroup>
          )}
          <FilterGroup label={t('models.section_capabilities')}>
            {MODEL_CAPABILITIES.map(capability => (
              <ToggleTag key={capability} checked={capabilities.includes(capability)} onChange={() => toggle(capability)} data-capability={capability}>{t(`models.can.${capability}`)}</ToggleTag>
            ))}
          </FilterGroup>
          {connections.length > 1 && (
            <FilterGroup label={t('models.col_connections')}>
              {connections.map(item => (
                <ToggleTag key={item.id} checked={connection?.id === item.id} onChange={isOn => onConnection(isOn ? item.id : '')} data-connection={item.id}>
                  <ProviderBrandIcon mark={item.mark} size={14} />{nameOf(item)}
                </ToggleTag>
              ))}
            </FilterGroup>
          )}
        </PopoverContent>
      </Popover>
      {isFiltered && (
        <div className={cn(styles.active, 'scroll-fade-x')}>
          {capabilities.map(capability => <ActiveFilter key={capability} label={t(`models.can.${capability}`)} onRemove={() => toggle(capability)} />)}
          {connection && <ActiveFilter label={nameOf(connection)} mark={<ProviderBrandIcon mark={connection.mark} size={14} />} onRemove={() => onConnection('')} />}
          <Button variant="link" size="sm" className={styles.clear} onClick={onClear}>{t('models.clear_filters')}</Button>
        </div>
      )}
      <span className="sr-only" role="status">{status}</span>
      <ToolButton
        className={styles.select}
        variant={isSelecting ? 'active' : 'ghost'}
        aria-pressed={isSelecting}
        icon={<CheckSquareOutlined />}
        label={t('models.select_tool')}
        onClick={() => onSelecting(!isSelecting)}
        data-testid="model-select-tool"
      />
      {tools}
    </div>
  );
};

const FilterGroup: React.FC<{ label: string; children: React.ReactNode }> = ({ label, children }) => (
  <div className={styles.group} role="group" aria-label={label}>
    <span className={styles['group-label']}>{label}</span>
    <div className={styles.options}>{children}</div>
  </div>
);

const ActiveFilter: React.FC<{ label: string; mark?: React.ReactNode; onRemove: () => void }> = ({ label, mark, onRemove }) => {
  const t = useT();
  return <ToggleTag checked onChange={onRemove} aria-label={t('common.action_on', { action: t('models.remove_filter'), target: label })}>{mark}{label}<CloseOutlined aria-hidden="true" /></ToggleTag>;
};
