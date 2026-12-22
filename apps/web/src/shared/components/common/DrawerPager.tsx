import { DownOutlined, UpOutlined } from '../icons';
import { useT } from '../../i18n';
import { Kbd } from './Kbd';
import { ToolButton } from './ToolButton';

/** Where a drawer's record stands in the list it was opened from. */
export interface RecordPager {
  /** One-based, as it is printed. */
  position: number;
  total: number;
  onStep: (direction: -1 | 1) => void;
}

/**
 * Moves a drawer to the record before or after the one it shows, so reading several records does not
 * mean closing and reopening the drawer for each. J and K do the same while the drawer has focus.
 */
export function DrawerPager({ position, total, onStep }: RecordPager) {
  const t = useT();
  return (
    <div className="drawer-pager" role="group" aria-label={t('common.record_position', { n: position, total })}>
      <span className="drawer-pager-position" aria-hidden="true">{position} / {total}</span>
      <ToolButton
        variant="ghost"
        icon={<UpOutlined />}
        label={t('common.record_previous')}
        tooltip={<span className="tip-shortcut">{t('common.record_previous')}<Kbd keys="k" /></span>}
        disabled={position <= 1}
        onClick={() => onStep(-1)}
        data-testid="drawer-previous"
      />
      <ToolButton
        variant="ghost"
        icon={<DownOutlined />}
        label={t('common.record_next')}
        tooltip={<span className="tip-shortcut">{t('common.record_next')}<Kbd keys="j" /></span>}
        disabled={position >= total}
        onClick={() => onStep(1)}
        data-testid="drawer-next"
      />
    </div>
  );
}

/** The pager for the record `key` names in `keys`, or nothing where there is no neighbour to go to. */
export function recordPager<K>(keys: readonly K[], key: K | null | undefined, onOpen: (key: K) => void): RecordPager | undefined {
  const index = key === null || key === undefined ? -1 : keys.indexOf(key);
  if (index < 0 || keys.length < 2) return undefined;
  return {
    position: index + 1,
    total: keys.length,
    onStep: (direction) => {
      const next = keys[index + direction];
      if (next !== undefined) onOpen(next);
    },
  };
}
