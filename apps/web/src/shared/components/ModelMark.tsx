import React from 'react';
import { useQuery } from '@tanstack/react-query';
import { api } from '../api/client';
import { QUERY_KEYS } from '../api/queryKeys';
import { resolveModelIconOverride, selectModelIcons } from '../types/modelIcons';
import { modelMarkIconId, type ModelReference } from '../types/modelSquare';
import { BoxOutlined } from './icons';
import { LobeIcon } from './LobeIcon';

export interface ModelMarkProps {
  /** The model identity or call point to resolve the brand/manufacturer mark for. */
  model?: string;
  /** Legacy alias for model. */
  callPoint?: string;
  /** Optional specifications from the cached OpenRouter catalog. */
  metadata?: ModelReference;
  /**
   * Fallback model name to try if the primary model produces no manufacturer/brand icon
   * (e.g. When the primary is a custom call point/alias, fallback to the requested model).
   */
  fallbackModel?: string;
  /** An icon chosen by the caller; wins over the operator's override and the maker mark. */
  iconId?: string;
  /**
   * Pre-read model icon override map from a parent surface (such as a virtualized list) so
   * dense rows do not each mount their own TanStack Query subscription.
   */
  modelIcons?: Record<string, string>;
  /** Size in pixels (width and height). Defaults to 16. */
  size?: number;
  /** Optional custom CSS class. */
  className?: string;
  /** Optional custom inline style. */
  style?: React.CSSProperties;
}

/**
 * ModelMark renders the maker's brand mark for a model identity or call point,
 * using the same resolution rules as Model Square.
 *
 * An icon the operator picked in Model Square wins over the maker mark. A name with no maker
 * falls back to the upstream it routes to, then to a neutral glyph.
 */
export const ModelMark: React.FC<ModelMarkProps> = React.memo((props) => {
  if (Boolean(props.iconId) || props.modelIcons !== undefined) {
    return <ModelMarkView {...props} />;
  }
  return <ModelMarkWithPreferences {...props} />;
});

function ModelMarkWithPreferences(props: ModelMarkProps) {
  // Reads the shared preference document the console already holds; it never refetches on its own.
  const { data: modelIcons } = useQuery({
    queryKey: QUERY_KEYS.preferences,
    queryFn: api.getCorePreferences,
    select: selectModelIcons,
    staleTime: Infinity,
    meta: { silent: true },
  });
  return <ModelMarkView {...props} modelIcons={modelIcons} />;
}

const ModelMarkView: React.FC<ModelMarkProps> = React.memo(({
  model,
  callPoint,
  metadata,
  fallbackModel,
  iconId: explicitIconId,
  modelIcons,
  size = 16,
  className,
  style,
}) => {
  const primary = model ?? callPoint ?? '';
  const iconId = React.useMemo(
    () => explicitIconId
      || (modelIcons && resolveModelIconOverride(modelIcons, primary, fallbackModel))
      || modelMarkIconId(primary, fallbackModel, metadata),
    [explicitIconId, modelIcons, primary, fallbackModel, metadata],
  );

  if (iconId) {
    return (
      <span
        className={className}
        style={{
          display: 'inline-flex',
          alignItems: 'center',
          justifyContent: 'center',
          flexShrink: 0,
          width: size,
          height: size,
          ...style,
        }}
        aria-hidden="true"
      >
        <LobeIcon iconId={iconId} size={size} />
      </span>
    );
  }

  return (
    <span
      className={className}
      style={{
        display: 'inline-flex',
        alignItems: 'center',
        justifyContent: 'center',
        flexShrink: 0,
        width: size,
        height: size,
        color: 'var(--muted)',
        opacity: 0.7,
        ...style,
      }}
      aria-hidden="true"
    >
      <BoxOutlined size={size} strokeWidth={1.5} />
    </span>
  );
});
