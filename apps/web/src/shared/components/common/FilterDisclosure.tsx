import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { Collapsible, CollapsiblePanel, CollapsibleTrigger } from '@/shared/components/ui/collapsible';
import { useIsPhoneViewport } from '../../hooks/useIsPhoneViewport';
import { useT } from '../../i18n';
import { ClearOutlined, FilterOutlined } from '../icons';
import { Tag } from './Tag';
import { ToolButton } from './ToolButton';

export function ClearFiltersButton({ label, onClick, className, size }: {
  label: string;
  onClick: () => void;
  className?: string;
  size?: 'sm';
}) {
  const isPhone = useIsPhoneViewport();
  return isPhone
    ? <ToolButton variant="ghost" icon={<ClearOutlined />} label={label} onClick={onClick} className={className} />
    : <Button variant="link" size={size} onClick={onClick} className={className}>{label}</Button>;
}

type FilterLabel = string | { label: string; icon: React.ReactNode };

/**
 * Search remains direct; additional filters keep their current selection in the summary. Each active
 * filter is its own quiet chip, so two selections read as two things rather than one joined phrase.
 *
 * On a phone the trigger is a glyph beside the search, like the toolbar tools around it: a worded
 * button's width follows the locale, and every pixel it takes comes out of the search field.
 */
export function FilterDisclosure({ children, activeLabel, actions, clear }: {
  children: React.ReactNode;
  activeLabel: readonly (FilterLabel | false | undefined)[];
  actions?: React.ReactNode;
  clear?: React.ReactNode;
}) {
  const isPhone = useIsPhoneViewport();
  const t = useT();
  const [isOpen, setIsOpen] = React.useState(false);
  if (!isPhone) return <>{children}{actions}{clear}</>;
  const labels = isOpen ? [] : activeLabel.filter((label): label is FilterLabel => Boolean(label));
  const hasSummary = labels.length > 0 || Boolean(actions);
  return (
    <Collapsible className="contents" open={isOpen} onOpenChange={setIsOpen}>
      <CollapsibleTrigger render={
        <ToolButton variant={isOpen ? 'active' : 'secondary'} icon={<FilterOutlined />} label={t('mobile.filters')} />
      } />
      {/* A search or a status tile can narrow the list without producing a summary row. */}
      {!isOpen && !hasSummary && clear}
      <CollapsiblePanel className="phone-filter-content">
        {children}
        {isOpen && clear}
      </CollapsiblePanel>
      {hasSummary && (
        <div className="phone-filter-summary">
          <div className="flex min-w-0 flex-1 flex-wrap items-center gap-2">
            {labels.map((item, index) => {
              const { label, icon } = typeof item === 'string' ? { label: item, icon: undefined } : item;
              return (
                <Tag key={index} icon={icon} className="max-w-full">
                  <span className="glyph-label truncate" data-tip={label} data-tip-overflow="">{label}</span>
                </Tag>
              );
            })}
            {actions}
          </div>
          {!isOpen && clear}
        </div>
      )}
    </Collapsible>
  );
}
