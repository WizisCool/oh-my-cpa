import React from 'react';
import { Button } from '@/shared/components/ui/button';
import { cn } from '@/shared/lib/utils';
import { useI18n } from '../../i18n';
import { gatewayCallPointOf } from '../../types/gatewayModels';
import type { GatewayModelItem } from '../../types/gatewayModels';
import type { ClientAPIKeyItem } from '../../types/providers';
import { DropdownCaret } from '@/shared/components/ui/dropdown-caret';
import { ArrowLeftOutlined, BoxOutlined, KeyOutlined, LoadingOutlined, ReloadOutlined } from '../icons';
import { ModelMark } from './ModelMark';
import { ComposerPicker, ComposerPickerList } from './ComposerPicker';
import type { PickerOption, PickerOptionGroup } from './ComposerPicker';
import { readRecentModels, rememberRecentModel } from './recentModels';
import { MetaLine } from '../common/MetaLine';
import { formatTokens } from '../../types/tokenDisplay';
import { useTokenDisplayStyle } from '../../types/tokenDisplayContext';
import { formatRatePer1M } from '../../types/pricingDisplay';
import styles from './Workspace.module.css';
import { SearchInput } from '../common/SearchInput';
import { Tooltip } from '../common/Tooltip';

export interface TargetChipProps {
  keys: ClientAPIKeyItem[];
  models: GatewayModelItem[];
  fingerprint: string;
  model: string;
  isKeysLoading: boolean;
  isModelsLoading: boolean;
  isDisabled: boolean;
  /** The remembered target has not been read yet. */
  isPending?: boolean;
  onFingerprintChange: (fingerprint: string) => void;
  onModelChange: (model: string) => void;
  onRefresh: () => void;
  emptyHint?: React.ReactNode;
  /**
   * What the reference catalogue and the price book know about a call point, drawn as a quiet
   * second line under its name. Absent facts are left out rather than guessed.
   */
  catalogue?: (callPoint: string) => ModelCatalogueFacts | undefined;
  /** Called when the list opens, so a page can fetch the catalogue only once it is wanted. */
  onOpen?: () => void;
  /** Leads the list with the call points chosen most recently in this browser. */
  shouldShowRecent?: boolean;
}

/** Reference facts about a model, each optional. Prices are USD per million tokens. */
export interface ModelCatalogueFacts {
  contextTokens?: number;
  inputPer1M?: number;
  outputPer1M?: number;
}

const SEARCH_THRESHOLD = 8;

/** Models lead; changing the key uses a second view of the same surface, never a nested popup. */
export function TargetChip({
  keys, models, fingerprint, model, isKeysLoading, isModelsLoading, isDisabled, isPending = false, onFingerprintChange, onModelChange, onRefresh, emptyHint,
  catalogue, onOpen, shouldShowRecent = true,
}: TargetChipProps) {
  const { t } = useI18n();
  const { style: tokenStyle } = useTokenDisplayStyle();
  const [isChoosingKey, setIsChoosingKey] = React.useState(false);
  const [query, setQuery] = React.useState('');
  const [recent, setRecent] = React.useState<string[]>([]);
  const contentRef = React.useRef<HTMLDivElement>(null);
  const callPoints = React.useMemo(() => [...new Set(models.map(gatewayCallPointOf))], [models]);
  const keyOptions = React.useMemo(() => keys.filter(key => Boolean(key.usage_fingerprint)).map(key => ({
    value: key.usage_fingerprint as string,
    label: key.alias || key.key,
    detail: key.alias ? key.key : undefined,
    icon: <KeyOutlined />,
  })), [keys]);
  const selectedKey = keyOptions.find(key => key.value === fingerprint);
  const needle = query.trim().toLowerCase();
  const visible = needle ? callPoints.filter(callPoint => callPoint.toLowerCase().includes(needle)) : callPoints;
  const isLoading = isChoosingKey ? isKeysLoading : isModelsLoading;
  // A re-read keeps the list it is re-reading: swapping it for a loading line collapsed the
  // surface and grew it back a moment later. Only a list with nothing to show yet says so.
  const isAwaitingFirstRead = isLoading && (isChoosingKey ? keyOptions.length === 0 : callPoints.length === 0);

  const modelOption = (callPoint: string): PickerOption => {
    const facts = catalogue?.(callPoint);
    const hasPrice = facts?.inputPer1M !== undefined && facts.outputPer1M !== undefined;
    const secondary = facts && (facts.contextTokens !== undefined || hasPrice) ? (
      <MetaLine tone="quiet">
        {facts.contextTokens !== undefined && t('conversation.target.context', { tokens: formatTokens(facts.contextTokens, tokenStyle) })}
        {hasPrice && t('conversation.target.price', { input: formatRatePer1M(facts.inputPer1M), output: formatRatePer1M(facts.outputPer1M) })}
      </MetaLine>
    ) : undefined;
    return { value: callPoint, label: callPoint, icon: <ModelMark callPoint={callPoint} />, secondary };
  };
  // A recent call point is offered only while the chosen key still serves it, and only when the
  // list is long enough that a shortcut saves a search.
  const recentHere = shouldShowRecent && !needle && callPoints.length > 3
    ? recent.filter(callPoint => callPoints.includes(callPoint))
    : [];
  const modelGroups: PickerOptionGroup[] | undefined = recentHere.length > 0
    ? [
      { key: 'recent', label: t('conversation.target.recent'), options: recentHere.map(modelOption) },
      { key: 'all', label: t('conversation.target.all'), options: visible.map(modelOption) },
    ]
    : undefined;
  const chooseModel = (next: string) => {
    if (shouldShowRecent) setRecent(rememberRecentModel(next));
    onModelChange(next);
  };

  React.useEffect(() => {
    const first = contentRef.current?.querySelector<HTMLElement>('[data-picker-search] input, [data-picker-list] [tabindex="0"]');
    first?.focus({ preventScroll: true });
  }, [isChoosingKey, isAwaitingFirstRead]);

  return (
    <ComposerPicker
      label={t('conversation.model')}
      valueLabel={model || t('conversation.target.choose')}
      icon={model ? <ModelMark callPoint={model} /> : <BoxOutlined />}
      testId="target-chip"
      contentTestId="target-popover"
      className={styles['target-chip']}
      isUnset={!model}
      isPending={isPending}
      isDisabled={isDisabled}
      onOpenChange={isOpen => {
        setQuery('');
        setIsChoosingKey(false);
        if (!isOpen) return;
        if (shouldShowRecent) setRecent(readRecentModels());
        onOpen?.();
      }}
    >
      {close => (
        <div ref={contentRef} className={styles['picker-body']}>
          <div className={styles['picker-head']}>
            {isChoosingKey && <Button variant="ghost" size="sm" aria-label={t('conversation.target.back')} icon={<ArrowLeftOutlined className="rtl-mirror" />} onClick={() => { setIsChoosingKey(false); setQuery(''); }} />}
            <span className="glyph-label">{t(isChoosingKey ? 'conversation.client_key' : 'conversation.model')}</span>
            {!isChoosingKey && <span className={cn(styles['picker-count'], 'glyph-label')}>{isModelsLoading ? <LoadingOutlined /> : callPoints.length}</span>}
            {!isChoosingKey && <Tooltip title={t('common.refresh')}><Button variant="ghost" size="sm" className={styles['picker-refresh']} aria-label={t('common.refresh')} icon={<ReloadOutlined />} loading={isLoading} onClick={onRefresh} /></Tooltip>}
          </div>
          {!isChoosingKey && callPoints.length > SEARCH_THRESHOLD && (
            <div className={styles['picker-search']} data-picker-search>
              <SearchInput
                variant="borderless"
                label={t('conversation.target.search')}
                value={query}
                onChange={setQuery}
              />
            </div>
          )}
          {isAwaitingFirstRead ? <div className={styles['picker-empty']} role="status">{t('common.loading')}</div> : isChoosingKey ? (
            keyOptions.length > 0 ? <ComposerPickerList key="keys" label={t('conversation.client_key')} options={keyOptions} value={fingerprint} onSelect={next => {
              if (next !== fingerprint) onFingerprintChange(next);
              setQuery('');
              setIsChoosingKey(false);
            }} /> : <div className={styles['picker-empty']}>{emptyHint ?? t('conversation.target.pick_key')}</div>
          ) : visible.length > 0 ? (
            <ComposerPickerList
              key={`models:${fingerprint}:${needle}:${recentHere.length}`}
              label={t('conversation.model')}
              options={modelGroups ? undefined : visible.map(modelOption)}
              groups={modelGroups}
              value={model}
              optionTestId="target-model"
              onSelect={next => { chooseModel(next); close(); }}
            />
          ) : <div className={styles['picker-empty']}>{needle ? t('conversation.target.no_match') : emptyHint ?? t(fingerprint ? 'pg.no_models' : 'conversation.target.pick_key')}</div>}
          {!isChoosingKey && (
            <button type="button" className={styles['picker-key']} onClick={() => setIsChoosingKey(true)}>
              <KeyOutlined aria-hidden="true" />
              <span className={styles['picker-key-copy']}><span className={`${styles['picker-key-label']} glyph-label`}>{t('conversation.client_key')}</span><span className={`${styles['picker-key-name']} glyph-label is-clipped`}>{selectedKey?.label || t('conversation.target.pick_key')}</span></span>
              <DropdownCaret className={styles['picker-caret']} rotateOnOpen={false} />
            </button>
          )}
        </div>
      )}
    </ComposerPicker>
  );
}
