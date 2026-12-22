import React from 'react';
import { cn } from '@/shared/lib/utils';
import { BoxOutlined, LayersOutlined } from '../../shared/components/icons';
import { LobeIcon } from '../../shared/components/LobeIcon';
import type { ModelManufacturer, ModelSquareEntry } from '../../shared/types/modelSquare';
import { resolveModelIconOverride } from '../../shared/types/modelIcons';
import { knownManufacturer } from '../../shared/types/modelSquare';
import { OTHER_MAKERS, type ModelListing } from './modelListing';
import styles from './ModelMarks.module.css';

/** The one upstream an alias routes to, whose chosen icon the alias inherits as `ModelMark` does elsewhere. */
const singleUpstream = (entry: ModelSquareEntry) => (entry.profiles.length === 1 ? entry.profiles[0].identity : undefined);

export const makerIconOf = (maker: ModelManufacturer) => maker.modelIconId || maker.iconId;

/** The icon the operator chose for a name or for the one model behind it, else its maker's. */
export function modelIconOf({ identity, entry }: ModelListing, modelIcons: Record<string, string>): string | undefined {
  return resolveModelIconOverride(modelIcons, identity, singleUpstream(entry)) ?? makerIconOf(entry.manufacturer);
}

/**
 * A name nobody's artwork stands for - several makers behind one alias, or a maker the console does
 * not know - is drawn from the console's own glyphs at chrome weight, so it never reads as a brand.
 */
export const ModelGlyph: React.FC<{ iconId?: string; isMixed?: boolean; size: number }> = ({ iconId, isMixed = false, size }) => {
  if (iconId) return <LobeIcon iconId={iconId} size={size} />;
  const Glyph = isMixed ? LayersOutlined : BoxOutlined;
  return <span className={cn(styles.glyph)} style={{ width: size, height: size }} aria-hidden="true"><Glyph size={size} strokeWidth={1.5} /></span>;
};

/** A section's or a rail entry's mark: the maker's own brand, or the stack that stands for everyone else. */
export const MakerMark: React.FC<{ section: string; size: number }> = ({ section, size }) => (
  <ModelGlyph iconId={knownManufacturer(section)?.iconId} isMixed={section === OTHER_MAKERS} size={size} />
);
