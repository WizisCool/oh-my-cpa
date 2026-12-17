import React from 'react';
import { LARGE_TIER_QUERY, textSize, type TextStep } from '../theme/typography';

/**
 * useTextSize is `textSize` for a component that hands the size to something outside the
 * cascade, such as the code editor, and re-renders when the window crosses into or out of the
 * large optical tier.
 */
export function useTextSize(step: TextStep): number {
  const [size, setSize] = React.useState(() => textSize(step));

  React.useEffect(() => {
    const query = window.matchMedia(LARGE_TIER_QUERY);
    const onChange = () => setSize(textSize(step));
    query.addEventListener('change', onChange);
    onChange();
    return () => query.removeEventListener('change', onChange);
  }, [step]);

  return size;
}
