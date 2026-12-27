import React from 'react';
import { MetaLine } from '../../shared/components/common/MetaLine';
import { InfoHint } from '../../shared/components/common/InfoHint';
import { LiveElapsed } from '../../shared/components/workspace/LiveElapsed';
import { useI18n } from '../../shared/i18n';
import { formatUsd, nanosToUsd } from '../../shared/types/pricingDisplay';
import { formatTokens } from '../../shared/types/tokenDisplay';
import { useTokenDisplayStyle } from '../../shared/types/tokenDisplayContext';
import { calculateTokensPerSecond, outputTotalWithReasoning, tpsCalculationHintKey } from '../../shared/types/tpsCalculation';
import { playgroundTpsEvidence } from './state';
import type { Turn } from './state';
import { durationText } from './telemetry';
import type { TelemetryFact } from './telemetry';
import styles from './PlaygroundPage.module.css';

export type TelemetryKey = 'ttft' | 'generation' | 'total' | 'input' | 'output' | 'cost' | 'finish';

/** One measured fact about a settled turn, already formatted. */
export interface TurnFact extends TelemetryFact {
  key: TelemetryKey;
  /** The figure could not be measured; it reads in the quiet ink. */
  isUnavailable?: boolean;
  /** The figure is an exception worth the warning ink (a reply cut off at the token limit). */
  isWarning?: boolean;
  /** An explanation of the figure, on demand beside it. */
  hint?: string;
  /** The value is a machine identifier and reads in the mono face. */
  isCode?: boolean;
  /** The figure in parentheses after the value (reasoning inside the output). */
  aside?: string;
}

/**
 * Everything the console measured about a settled turn, in reading order. TPS follows the
 * console's own rules (`calculateTokensPerSecond`), cost is the server's quote and reads
 * `Unpriced` - never `$0` - when the price book had no price, and a fact the turn did not report
 * is left out rather than drawn as zero.
 */
export function useTurnFacts(turn: Turn): TurnFact[] {
  const { t } = useI18n();
  const { style: tokenStyle, tpsMode } = useTokenDisplayStyle();
  return React.useMemo(() => {
    const unavailable = t('pg.unavailable');
    const evidence = playgroundTpsEvidence(turn);
    const output = outputTotalWithReasoning({
      inputTokens: turn.usage?.prompt_tokens,
      outputTokens: turn.usage?.completion_tokens,
      reasoningTokens: evidence.reasoningTokens,
      totalTokens: turn.usage?.total_tokens,
    });
    const rate = calculateTokensPerSecond({
      isGeneration: true,
      outputTokens: output.outputTokens,
      reasoningTokens: evidence.reasoningTokens,
      isAccountingValid: output.isAccountingValid,
      durationMS: turn.durationMS,
      firstTokenMS: turn.firstContentMS,
      firstTokenKind: evidence.firstTokenKind,
    }, tpsMode);
    const ttft = durationText(turn.firstContentMS);
    const total = durationText(turn.durationMS);
    const facts: TurnFact[] = [
      { key: 'ttft', label: t('pg.telemetry.ttft'), value: ttft ?? unavailable, isUnavailable: !ttft },
    ];
    if (rate.tps !== null && rate.basis !== null) {
      facts.push({ key: 'generation', label: t('pg.telemetry.generation'), value: rate.formatted, hint: t(tpsCalculationHintKey(rate.basis)) });
    }
    facts.push({ key: 'total', label: t('pg.telemetry.total'), value: total ?? unavailable, isUnavailable: !total });
    if (turn.usage?.prompt_tokens !== undefined) {
      facts.push({ key: 'input', label: t('pg.telemetry.input'), value: formatTokens(turn.usage.prompt_tokens, tokenStyle) });
    }
    if (turn.usage?.completion_tokens !== undefined) {
      const reasoning = turn.usage.reasoning_tokens;
      facts.push({
        key: 'output',
        label: t('pg.telemetry.output'),
        value: formatTokens(turn.usage.completion_tokens, tokenStyle),
        ...(reasoning ? { aside: t('pg.telemetry.reasoning', { tokens: formatTokens(reasoning, tokenStyle) }) } : {}),
      });
    }
    if (turn.isPriced === false) {
      facts.push({ key: 'cost', label: t('pg.telemetry.estimated'), value: t('pg.telemetry.unpriced'), isUnavailable: true, hint: t('pg.telemetry.unpriced_hint') });
    } else if (turn.costNanos !== undefined) {
      facts.push({ key: 'cost', label: t('pg.telemetry.estimated'), value: formatUsd(nanosToUsd(turn.costNanos)), hint: t('pg.telemetry.cost_hint') });
    }
    if (turn.finishReason) {
      const isCutOff = turn.finishReason === 'length' || turn.finishReason === 'max_tokens' || turn.finishReason === 'max_output_tokens';
      facts.push({
        key: 'finish',
        label: t('pg.telemetry.finish'),
        value: turn.finishReason,
        isCode: true,
        ...(isCutOff ? { isWarning: true, hint: t('pg.telemetry.length_hint') } : {}),
      });
    }
    return facts;
  }, [t, tokenStyle, tpsMode, turn]);
}

/** A fact's value as it reads in a line or a list: the figure, then its parenthetical. */
export function FactValue({ fact }: { fact: TurnFact }) {
  return (
    <span
      className={styles['fact-value']}
      data-unavailable={fact.isUnavailable || undefined}
      data-warning={fact.isWarning || undefined}
      data-code={fact.isCode || undefined}
    >
      {fact.value}
      {fact.aside && <span className={styles['fact-aside']}>{fact.aside}</span>}
    </span>
  );
}

/** The fact as one line of copied text. */
export function factLine(fact: TurnFact): TelemetryFact {
  return { label: fact.label, value: fact.aside ? `${fact.value} ${fact.aside}` : fact.value };
}

/**
 * The line under an answer: each fact a quiet label and its figure, readable without hovering.
 * While the answer streams it says what can honestly be said - how long the model has kept the
 * request waiting, then how soon it answered, and the elapsed time - and nothing the stream has
 * not reported yet.
 */
export const TurnTelemetry = React.memo(function TurnTelemetry({ turn }: { turn: Turn }) {
  const { t } = useI18n();
  const facts = useTurnFacts(turn);
  if (turn.status === 'running') {
    const firstContent = turn.firstContentMS ?? turn.events.find(event => event.type === 'delta' && event.at_ms !== undefined)?.at_ms;
    const hasStarted = !!turn.reply || turn.thought !== undefined;
    return (
      <MetaLine className={styles['telemetry']} testId="playground-telemetry">
        {firstContent !== undefined ? (
          <span className={styles['fact']}>
            <span className={styles['fact-label']}>{t('pg.telemetry.ttft')}</span>
            <span className={styles['fact-value']}>{durationText(firstContent)}</span>
          </span>
        ) : !hasStarted ? (
          <span className={styles['fact']}>
            <span className={styles['fact-label']}>{t('pg.telemetry.waiting')}</span>
            <span className={styles['fact-value']}><LiveElapsed startedAtMS={turn.startedAt} isRunning /></span>
          </span>
        ) : ''}
        <span className={styles['fact']}>
          <span className={styles['fact-label']}>{t('pg.telemetry.total')}</span>
          <span className={styles['fact-value']}><LiveElapsed startedAtMS={turn.startedAt} isRunning /></span>
        </span>
      </MetaLine>
    );
  }
  return (
    <MetaLine className={styles['telemetry']} testId="playground-telemetry">
      {facts.map(fact => (
        <span key={fact.key} className={styles['fact']}>
          <span className={styles['fact-label']}>{fact.label}</span>
          <FactValue fact={fact} />
          {fact.isWarning && fact.hint && <InfoHint content={fact.hint} target={fact.label} className={styles['fact-hint']} />}
        </span>
      ))}
    </MetaLine>
  );
});
