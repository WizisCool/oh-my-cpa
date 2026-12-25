import { messageKey, translateOr, type MessageKey } from '../../i18n/catalog';
import React from 'react';
import { useI18n } from '../../i18n';
import { languageLocale } from '../../i18n/language';
import { capabilityTitle } from '../../i18n/capabilities';
import { useToast } from '../feedback';
import { getTimeZone } from '../../utils/time';
import { getDateTimeFormatter } from '../../utils/dateTimeFormat';
import { useTokenDisplayStyle } from '../../types/tokenDisplayContext';
import { useTheme } from '../../theme/ThemeContext';
import { callStatusKey, failureKey, formatDuration, isKnownTurnStatus, playgroundErrorKey } from './conversationLabels';
import { formatTokens } from '../../types/tokenDisplay';
import type { ConversationSnapshot } from '../../../features/agent/conversation/conversationSnapshot';
import type { SnapshotLabels } from '../../../features/agent/conversation/conversationHtml';

/**
 * The word a run's status prints in an exported conversation.
 *
 * The two products name their states differently and the export carries both, so the mapping lives
 * here rather than in the exported document's own vocabulary.
 */
function turnStatusKey(kind: 'playground' | 'agent', status: string): MessageKey {
  if (kind === 'playground') return messageKey(`pg.status.${status}`) ?? 'agent.status.unknown';
  if (status === 'cancelled') return 'agent.status.stopped';
  if (status === 'running') return 'agent.call.running';
  return (isKnownTurnStatus(status) ? messageKey(`agent.status.${status}`) : undefined) ?? 'agent.status.unknown';
}

export function useConversationExport(kind: 'agent' | 'playground') {
  const { t, lang, direction } = useI18n();
  const { style: tokenStyle } = useTokenDisplayStyle();
  const toast = useToast();
  const { themeMode, theme: resolved } = useTheme();
  const [isExporting, setIsExporting] = React.useState(false);
  const isExportingRef = React.useRef(false);
  const exportSnapshot = async (snapshot: ConversationSnapshot, format: 'html' | 'image') => {
    if (isExportingRef.current) return;
    isExportingRef.current = true;
    setIsExporting(true);
    const exportedAt = new Date();
    const computedStyle = getComputedStyle(document.documentElement);
    const keys = ['bg', 'surface', 'hover', 'fg', 'fg-2', 'muted', 'meta', 'border', 'border-soft', 'accent', 'accent-hover', 'accent-active', 'accent-on', 'primary', 'primary-on', 'success', 'warn', 'danger', ...Array.from({ length: 6 }, (_, index) => `series-${index + 1}`)];
    const variables = Object.fromEntries(keys.map(key => [`--${key}`, computedStyle.getPropertyValue(`--${key}`).trim()]));
    const locale = languageLocale(lang);
    const numberFormat = new Intl.NumberFormat(lang === 'fa' ? 'en' : locale, { notation: 'compact', maximumFractionDigits: 2 });
    const tokenNumberFormat = new Intl.NumberFormat(locale, { numberingSystem: lang === 'fa' ? 'latn' : undefined });
    const labels: SnapshotLabels = {
      title: t(kind === 'agent' ? 'nav.agent' : 'nav.playground'),
      operator: t('agent.export.operator'), answer: t('agent.export.answer_heading'), model: t('agent.export.model'),
      exportedAt: t('agent.export.exported_at'), thought: t('conversation.thought_process'), parameters: t('pg.parameters'),
      arguments: t('agent.details.arguments'), result: t('agent.details.model_content'),
      copy: t('agent.export.copy'), copied: t('agent.export.copied'), copyFailed: t('agent.export.copy_failed'),
      search: t('agent.export.search'), expand: t('agent.export.expand'), collapse: t('agent.export.collapse'),
      panel: t('agent.panel'), close: t('common.close'), usage: t('agent.foot.tokens'),
      noMatches: t('agent.export.no_matches'), interfaceOmitted: t('agent.export.interface_omitted'),
      calls: count => t('agent.chain.used', { count: String(count) }),
      turns: count => t('agent.export.turns', { count }),
      number: value => numberFormat.format(value),
      tokens: count => `${t('pg.total_tokens')} ${tokenNumberFormat.format(count)}`, print: t('agent.export.print'), imageOmitted: t('agent.export.image_omitted'), privacy: t('agent.export.privacy'),
      omitted: count => t('agent.export.omitted', { count }),
      status: status => t(turnStatusKey(kind, status)),
      capability: name => capabilityTitle(name, t),
      callStatus: (name, status) => t(callStatusKey({ name, result: { status } })),
      chainFailed: count => t('agent.chain.failed', { count: String(count) }),
      rounds: (rounds, calls) => t('agent.foot.rounds', { rounds: String(rounds), calls: String(calls) }),
      present: present => translateOr(t, `agent.present.${present}`, present),
      tokenCount: count => formatTokens(count, tokenStyle),
      failure: code => t(kind === 'agent' ? failureKey(code) : playgroundErrorKey(code)),
      duration: formatDuration,
      date: milliseconds => getDateTimeFormatter(locale, { timeZone: getTimeZone(), dateStyle: 'medium', timeStyle: 'short' }).format(milliseconds),
    };
    try {
      const [{ downloadConversation }, { openUITheme }] = await Promise.all([
        import('../../../features/agent/conversation/conversationDownload'),
        import('../../../features/agent/conversation/openui/theme'),
      ]);
      // Interfaces are drawn in the theme the conversation shows them in.
      const openui = { theme: openUITheme(resolved.palette.series), mode: themeMode };
      await downloadConversation({ snapshot, labels, appearance: { variables, isDark: themeMode === 'dark' }, exportedAt, language: locale, direction }, format, `omc-${kind}`, openui);
    } catch { toast.error(t('agent.export.failed')); }
    finally { isExportingRef.current = false; setIsExporting(false); }
  };
  return { isExporting, exportSnapshot };
}
