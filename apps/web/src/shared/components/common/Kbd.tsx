import { cn } from '@/shared/lib/utils';
import { shortcutCaps, type Shortcut } from '../../keyboard/shortcuts';
import styles from './Kbd.module.css';

/** A shortcut as it is pressed, one cap per key, in the platform's own names for the modifiers. */
export function Kbd({ keys, className }: { keys: Shortcut; className?: string }) {
  return (
    <span dir="ltr" className={cn(styles.keys, className)}>
      {shortcutCaps(keys).map((cap) => <kbd key={cap} className={styles.cap}>{cap}</kbd>)}
    </span>
  );
}
