import React from 'react';
import { DirectionProvider } from '../components/ui/direction';
import { languageDirection, useI18n } from './index';

/** React direction context follows the same effective language as the document, including portals. */
export function ConsoleDirectionProvider({ children }: { children: React.ReactNode }) {
  const { lang } = useI18n();
  return <DirectionProvider direction={languageDirection(lang)}>{children}</DirectionProvider>;
}
