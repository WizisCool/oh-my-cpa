import React from 'react';
import { Link } from 'react-router-dom';
import { cn } from '@/shared/lib/utils';
import { Button } from '@/shared/components/ui/button';
import { CopyButton } from '../../shared/components/common/CopyButton';
import { Fold } from '../../shared/components/common/Fold';
import { IconTileButton } from '../../shared/components/common/IconTileButton';
import { InfoHint } from '../../shared/components/common/InfoHint';
import { MetaLine } from '../../shared/components/common/MetaLine';
import { SectionHeading } from '../../shared/components/common/SectionHeading';
import { StatusLabel } from '../../shared/components/common/StatusLabel';
import { EffortTag, Tag } from '../../shared/components/common/Tag';
import { DropdownCaret } from '@/shared/components/ui/dropdown-caret';
import { tipCard } from '../../shared/components/common/tipCard';
import { Notice } from '../../shared/components/feedback';
import { ExternalLinkOutlined, RightOutlined } from '../../shared/components/icons';
import { ProviderBrandIcon } from '../../shared/components/LobeIcon';
import { useT } from '../../shared/i18n';
import type { PricingResponse } from '../../shared/types/pricing';
import { formatRatePer1M } from '../../shared/types/pricingDisplay';
import { buildModelReferenceLinks, isSafeReferenceURL, type ModelReference } from '../../shared/types/modelSquare';
import { modelRequestsLink, routePricingTarget, type ModelLedgerEntry, type ModelPricingTarget } from '../../shared/types/modelSquareLedger';
import type { ModelConnections } from './modelConnections';
import { formatContextWindow, formatCount, formatPriceSpan, readModelPrice, type ModelListing } from './modelListing';
import { ModelGlyph } from './ModelMarks';
import { modelDisplayName, readSpecs } from './modelSpecs';
import { Modalities, NotGiven, Reasoning, Support } from './SpecValues';
import styles from './ModelDetails.module.css';

export interface ModelDetailsProps {
  listing: ModelListing;
  ledger: ModelLedgerEntry;
  iconId?: string;
  connections: ModelConnections;
  pricing?: PricingResponse;
  /** The other names the same model is called by. */
  siblings: readonly ModelListing[];
  onOpen: (identity: string) => void;
  onPickIcon: () => void;
  onSetPrice?: (target: ModelPricingTarget) => void;
}

/**
 * One call name in full, in the order the questions come: what is it, how much does it hold and
 * cost, what can it do, who answers it, and what else is it called.
 */
export const ModelDetails: React.FC<ModelDetailsProps> = ({ listing, ledger, iconId, connections, pricing, siblings, onOpen, onPickIcon, onSetPrice }) => {
  const t = useT();
  const { identity, entry } = listing;
  const described = entry.profiles.filter((profile): profile is { identity: string; metadata: ModelReference } => profile.metadata !== undefined);
  const isMixed = entry.profiles.length > 1;
  const sole = isMixed ? undefined : described[0]?.metadata;
  const maker = entry.manufacturer.name || t(isMixed ? 'models.multiple_makers' : 'models.unknown_maker');
  return (
    <div className={styles.details}>
      <header className={styles.identity}>
        <IconTileButton size="lg" label={t('models.change_icon_for', { model: identity })} data-testid="model-profile-icon" onClick={onPickIcon}>
          <ModelGlyph iconId={iconId} isMixed={isMixed} size={28} />
        </IconTileButton>
        <div>
          <strong>{sole ? modelDisplayName(sole) : isMixed ? t('models.routes_to', { count: entry.profiles.length }) : maker}</strong>
          <MetaLine>
            {(sole || isMixed) && maker}
            {sole && <code>{sole.id}</code>}
          </MetaLine>
        </div>
      </header>
      {sole?.description && <p className={styles.description}>{sole.description}</p>}
      {described.length === 0 && <Notice tone="info" title={t('models.metadata_unknown')} />}
      <Figures listing={listing} ledger={ledger} metadata={sole} />
      {described.map(({ identity: name, metadata }) => (
        <Capabilities key={name} metadata={metadata} heading={isMixed ? modelDisplayName(metadata) : t('models.section_capabilities')} isPartOfMany={isMixed} />
      ))}
      <Connections identity={identity} listing={listing} ledger={ledger} connections={connections} pricing={pricing} onSetPrice={onSetPrice} />
      {siblings.length > 0 && (
        <section>
          <SectionHeading title={t('models.section_siblings')} count={siblings.length} />
          <ul className={styles.siblings}>
            {siblings.map(({ identity: name, contextWindow }) => (
              <li key={name}>
                <button type="button" onClick={() => onOpen(name)}><code>{name}</code></button>
                {contextWindow !== listing.contextWindow && contextWindow !== undefined && <span>{formatContextWindow(contextWindow)}</span>}
                <CopyButton text={name} label={t('models.copy_named', { model: name })} />
              </li>
            ))}
          </ul>
        </section>
      )}
      <Elsewhere identity={sole ? identity : entry.profiles[0].identity} metadata={sole ?? described[0]?.metadata} />
      {described.length > 0 && <p className={styles.note}>{t('models.reference_note')}</p>}
    </div>
  );
};

const Figures: React.FC<{ listing: ModelListing; ledger: ModelLedgerEntry; metadata?: ModelReference }> = ({ listing, ledger, metadata }) => {
  const t = useT();
  const outputLimit = readSpecs(metadata).outputLimit;
  const { price, recentRequests } = ledger;
  const reading = readModelPrice(ledger);
  const tokens = (value?: number) => (value === undefined ? <NotGiven /> : <span data-tip={value >= 10_000 ? formatCount(value) : undefined}>{formatContextWindow(value)}</span>);
  const missing = reading.status === 'unknown' ? <NotGiven /> : <span className={styles.missing}>{t(reading.status === 'partial' ? 'models.partly_unpriced' : 'models.unpriced')}</span>;
  const figures: [string, string, React.ReactNode][] = [
    ['context', t('models.col_context'), tokens(listing.contextWindow)],
    ...(metadata ? [['output', t('models.output_limit'), tokens(outputLimit)] satisfies [string, string, React.ReactNode]] : []),
    ['input-price', t('models.input_price'), reading.status === 'priced' ? formatPriceSpan(reading.input) : missing],
    ['output-price', t('models.output_price'), reading.status === 'priced' ? formatPriceSpan(reading.output) : missing],
    ...(price.status === 'priced' ? [['cache-price', t('models.cache_price'), formatRatePer1M(price.price.cache_read_price_per_1m)] satisfies [string, string, React.ReactNode]] : []),
    ['requests', t('models.requests_24h'), recentRequests === undefined ? <NotGiven /> : <Link to={modelRequestsLink(listing.identity)} aria-label={t('common.action_on', { action: t('models.view_requests'), target: listing.identity })}>{formatCount(recentRequests)}<RightOutlined className="rtl-mirror" /></Link>],
  ];
  return (
    <dl className={styles.figures}>
      {figures.map(([key, label, value]) => (
        <div key={key} data-figure={key}>
          {/* The first price says what every price here is for. */}
          <dt><span className="glyph-label">{label}</span>{key === 'input-price' && <InfoHint content={t('models.per_million')} target={label} />}</dt>
          <dd>{value}</dd>
        </div>
      ))}
    </dl>
  );
};

const Capabilities: React.FC<{ metadata: ModelReference; heading: string; isPartOfMany: boolean }> = ({ metadata, heading, isPartOfMany }) => {
  const t = useT();
  const [isUnfolded, setIsUnfolded] = React.useState(false);
  const foldId = React.useId();
  const specs = readSpecs(metadata);
  const { supported_parameters: parameters, hugging_face_id: repository } = metadata;
  const weights = repository ? `https://huggingface.co/${repository.split('/').map(encodeURIComponent).join('/')}` : '';
  // A fact marked wide may run past half the panel.
  const facts: { key: string; label: string; value: React.ReactNode; isWide?: boolean }[] = [
    ...(isPartOfMany ? [
      { key: 'context', label: t('models.context_window'), value: specs.contextWindow === undefined ? <NotGiven /> : formatCount(specs.contextWindow) },
      { key: 'limit', label: t('models.output_limit'), value: specs.outputLimit === undefined ? <NotGiven /> : formatCount(specs.outputLimit) },
    ] : []),
    // A model may take six kinds of input, so the lists have a line each and never fold inside a column.
    { key: 'inputs', isWide: true, label: t('models.input_modalities'), value: <Modalities values={specs.inputs} /> },
    { key: 'outputs', isWide: true, label: t('models.output_modalities'), value: <Modalities values={specs.outputs} /> },
    ...(specs.efforts ? [{ key: 'efforts', isWide: true, label: t('models.reasoning_efforts'), value: <span className={styles.tags}>{specs.efforts.map(level => <EffortTag key={level} effort={level} />)}</span> }] : []),
    ...(specs.defaultEffort ? [{ key: 'default-effort', label: t('models.default_effort'), value: <EffortTag effort={specs.defaultEffort} /> }] : []),
    { key: 'reasoning', label: t('models.reasoning'), value: <Reasoning mode={specs.reasoning} /> },
    { key: 'tools', label: t('models.tool_call'), value: <Support isSupported={specs.hasTools} /> },
    { key: 'structured', label: t('models.structured_output'), value: <Support isSupported={specs.hasStructuredOutput} /> },
    { key: 'knowledge', label: t('models.knowledge'), value: specs.knowledge ? <span className="glyph-label">{specs.knowledge}</span> : <NotGiven /> },
    // Only an open-weight model names a repository; a closed one has nothing to report missing.
    ...(isSafeReferenceURL(weights) ? [{
      key: 'weights', isWide: true, label: t('models.weights'),
      value: <a className={cn(styles.link, 'terminal-mono')} href={weights} target="_blank" rel="noopener noreferrer" referrerPolicy="no-referrer"><span className="glyph-label">{repository}</span><ExternalLinkOutlined /></a>,
    }] : []),
  ];
  return (
    <section>
      <SectionHeading title={heading} />
      <dl className={styles.facts}>{facts.map(({ key, label, value, isWide }) => <div key={key} data-wide={isWide || undefined}><dt><span className="glyph-label">{label}</span></dt><dd>{value}</dd></div>)}</dl>
      {parameters.length > 0 && <>
        <button type="button" className={styles.disclosure} aria-expanded={isUnfolded} aria-controls={foldId} onClick={() => setIsUnfolded(!isUnfolded)}>
          <span className="glyph-label">{t('models.supported_parameters')}</span><span className="count">{parameters.length}</span><DropdownCaret />
        </button>
        <Fold isOpen={isUnfolded} id={foldId} className={styles.parameters}>{parameters.map(name => <Tag key={name} size="small" className="terminal-mono">{name}</Tag>)}</Fold>
      </>}
    </section>
  );
};

const targetKey = (target: ModelPricingTarget) => JSON.stringify([target.channel, target.model]);

/**
 * Who answers the name. One price reads as the model's own and is edited from the heading; where
 * connections price it apart, each states and edits its own on its line.
 */
const Connections: React.FC<Pick<ModelDetailsProps, 'listing' | 'ledger' | 'connections' | 'pricing' | 'onSetPrice'> & { identity: string }> = ({ identity, listing, ledger, connections, pricing, onSetPrice }) => {
  const t = useT();
  const { price, pricingTargets } = ledger;
  const isPricedApart = pricingTargets.length > 1;
  const rows = listing.entry.routes.flatMap(route => {
    const connection = connections.get(route.provider_id);
    return connection ? [{ route, connection, target: isPricedApart ? routePricingTarget(route, pricing, pricingTargets) : undefined }] : [];
  });
  const onRows = new Set(rows.flatMap(row => row.target ? [targetKey(row.target)] : []));
  // A target no listed connection carries still needs a way to be priced.
  const loose = pricingTargets.filter(target => !onRows.has(targetKey(target)));
  const edit = (target: ModelPricingTarget, scope?: string) => onSetPrice && (
    <Button key={targetKey(target)} size="sm" variant={target.price ? 'ghost' : 'secondary'} onClick={() => onSetPrice(target)}>
      {t(target.price ? 'pricing.edit' : 'pricing.set_price')}{scope && <span className={styles.scope}>{scope}</span>}
    </Button>
  );
  if (rows.length === 0 && loose.length === 0) return null;
  return (
    <section data-testid="model-cost">
      <SectionHeading
        title={t('models.section_connections_pricing')}
        extra={loose.length > 0 && <span className={styles.actions}>{loose.map(target => edit(target, isPricedApart ? `${target.channelLabel || target.channel || ''} ${target.model}`.trim() : undefined))}</span>}
      />
      {price.status === 'unpriced' && !isPricedApart && <Notice tone="warning" title={t('pricing.unpriced_note')} />}
      <ul className={styles.connections}>
        {rows.map(({ route, connection, target }) => (
          <li key={`${route.provider_id}\n${route.upstream_model}`}>
            <ProviderBrandIcon mark={connection.mark} size={16} />
            <span className={styles.served}>
              <span className={styles['served-name']}>{connection.name}</span>
              <MetaLine>
                {connection.origin}
                {route.upstream_model && route.upstream_model !== identity && <code data-tip={t('models.upstream_model')}>{route.upstream_model}</code>}
              </MetaLine>
            </span>
            {target && <span className={styles.price}>
              {target.price
                ? <span {...tipCard({ heading: t('models.price_head'), notes: [t('models.per_million')] })}>{formatRatePer1M(target.price.prompt_price_per_1m)} / {formatRatePer1M(target.price.completion_price_per_1m)}</span>
                : <StatusLabel tone="warn">{t('models.unpriced')}</StatusLabel>}
              {edit(target)}
            </span>}
          </li>
        ))}
      </ul>
    </section>
  );
};

const Elsewhere: React.FC<{ identity: string; metadata?: ModelReference }> = ({ identity, metadata }) => {
  const t = useT();
  return (
    <section className={styles.elsewhere} aria-label={t('models.external_resources')}>
      <span>{t('models.external_resources')}</span>
      {buildModelReferenceLinks(identity, metadata).filter(link => isSafeReferenceURL(link.url)).map(link => (
        <a key={link.url} className={styles.link} href={link.url} target="_blank" rel="noopener noreferrer" referrerPolicy="no-referrer"><span className="glyph-label">{link.label}</span><ExternalLinkOutlined /></a>
      ))}
    </section>
  );
};
