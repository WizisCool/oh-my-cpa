import React from 'react';
import { DirectionProvider } from '../components/ui/direction';
import { useI18n } from './index';

/** React direction context follows the same effective language as the document, including portals. */
export function ConsoleDirectionProvider({ children }: { children: React.ReactNode }) {
  const { direction } = useI18n();
  return <DirectionProvider direction={direction}>{children}</DirectionProvider>;
}
