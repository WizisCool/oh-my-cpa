import React from 'react';
import { flushSync } from 'react-dom';
import { cn } from '@/shared/lib/utils';
import { Button } from '@/shared/components/ui/button';
import { Checkbox } from '@/shared/components/ui/checkbox';
import { Count } from '../../shared/components/common/Count';
import { MetaLine } from '../../shared/components/common/MetaLine';
import { isRecordBodyClick } from '../../shared/components/common/recordClick';
import { StatusLabel } from '../../shared/components/common/StatusLabel';
import { tipCard } from '../../shared/components/common/tipCard';
import { ArrowDownOutlined, ArrowRightOutlined } from '../../shared/components/icons';
import { ProviderBrandIcon } from '../../shared/components/LobeIcon';
import { useT } from '../../shared/i18n';
import type { MessageKey } from '../../shared/i18n/catalog';
import { useShortcut } from '../../shared/keyboard/shortcuts';
import { useIsRouteActive } from '../../shared/performance/routeContract';
import { sharedResizeObserverHub } from '../../shared/performance/resizeObserverHub';
import type { ModelLedger, ModelLedgerEntry } from '../../shared/types/modelSquareLedger';
import { isRangeCheckboxClick, rowClickIntent, type RowClickIntent } from '../../shared/types/rowSelection';
import { servingConnections, type ModelConnections, type ServingConnection } from './modelConnections';
import { formatContextWindow, formatCount, formatPriceSpan, MODEL_SORT_KEYS, readModelPrice, type ModelListing, type ModelSort, type ModelSortKey } from './modelListing';
import { ModelGlyph, modelIconOf } from './ModelMarks';
import { connectionCard, specCard } from './modelTips';
import { bandAround, coversView, layoutSections, rowsInBand, type ListBand, type ListMetrics } from './modelWindow';
import styles from './ModelList.module.css';

/** The sizes the stylesheet draws; both layouts keep every row at one height. */
const WIDE_METRICS: ListMetrics = { row: 40, heading: 40, gap: 24 };
const PHONE_METRICS: ListMetrics = { row: 56, heading: 40, gap: 12 };
const FIRST_BAND = bandAround(0, 900);
/** How long after the last scroll the rows answer the pointer again. */
const SCROLL_IDLE_MS = 120;
/** How long the check mark stands in for the copy glyph, matching `CopyButton`. */
const COPIED_MS = 1500;

export interface ModelListSection {
  id: string;
  heading: React.ReactNode;
  listings: readonly ModelListing[];
}

export interface ModelListHandle {
  /** Brings a row on screen, drawing it first where the reader has not scrolled yet. */
  reveal: (identity: string) => void;
  /** Goes back to the first row, where the reader is somewhere below it. */
  rewind: () => void;
}

export interface ModelListProps {
  sections: readonly ModelListSection[];
  ledger: ModelLedger;
  connections: ModelConnections;
  modelIcons: Record<string, string>;
  /** Marks what was typed in each name; `undefined` with nothing typed. */
  highlight?: RegExp;
  sort?: ModelSort;
  /** Turns a column through its orders; without one, returns to the page's own. */
  onSort: (key?: ModelSortKey) => void;
  openIdentity?: string;
  selected: ReadonlySet<string>;
  isSelecting: boolean;
  onOpen: (identity: string) => void;
  onCopy: (identity: string) => Promise<boolean>;
  onPick: (identity: string, isRange: boolean) => void;
  onSetPrice?: (identity: string) => void;
  isPhone: boolean;
  /** The list runs by how much each name is called, which a phone's shorter line then has to say. */
  isByRequests: boolean;
  label: string;
}

export const SORT_LABELS: Readonly<Record<ModelSortKey, MessageKey>> = {
  context: 'models.col_context',
  input: 'models.input_price',
  output: 'models.output_price',
  requests: 'models.col_requests',
};

/**
 * The band of the list near the viewport of the scroller it stands in. It is a place on the page, so
 * a list that grows or shrinks moves none of it; a scroller left standing past the end of a shorter
 * one says so with a scroll.
 */
function useListBand(listRef: React.RefObject<HTMLDivElement | null>, listHeight: number) {
  const [band, setBand] = React.useState<ListBand>(FIRST_BAND);
  const bandRef = React.useRef(band);
  const heightRef = React.useRef(listHeight);
  heightRef.current = listHeight;

  const follow = React.useCallback((isUrgent: boolean) => {
    const list = listRef.current;
    const scroller = list?.closest<HTMLElement>('[data-scroll-root]');
    // Out of view, or without a layout engine, there is nothing to follow.
    if (!list || !scroller || scroller.clientHeight === 0) return;
    const viewTop = scroller.getBoundingClientRect().top - list.getBoundingClientRect().top;
    const next = bandAround(viewTop, scroller.clientHeight);
    const current = bandRef.current;
    if (next.from === current.from && next.to === current.to) return;
    bandRef.current = next;
    // A jump past what is drawn lands on empty ground unless the rows arrive in the same frame.
    if (isUrgent && !coversView(current, viewTop, scroller.clientHeight, heightRef.current)) flushSync(() => setBand(next));
    else setBand(next);
  }, [listRef]);

  // A page kept behind another one shares its scroller, whose scrolls are then not this list's.
  const isActive = useIsRouteActive();
  React.useEffect(() => {
    const scroller = isActive ? listRef.current?.closest<HTMLElement>('[data-scroll-root]') : undefined;
    if (!scroller) return undefined;
    let idle: number | undefined;
    const settle = () => {
      idle = undefined;
      listRef.current?.removeAttribute('data-scrolling');
    };
    const onScroll = () => {
      follow(true);
      // Rows gliding under a resting pointer are not being pointed at; washing each one in and out
      // costs more than the scroll does.
      if (idle === undefined) listRef.current?.setAttribute('data-scrolling', '');
      window.clearTimeout(idle);
      idle = window.setTimeout(settle, SCROLL_IDLE_MS);
    };
    scroller.addEventListener('scroll', onScroll, { passive: true });
    const stopWatching = sharedResizeObserverHub.observe(scroller, () => follow(false));
    return () => {
      scroller.removeEventListener('scroll', onScroll);
      window.clearTimeout(idle);
      settle();
      stopWatching();
    };
  }, [follow, isActive, listRef]);
  return { band, follow };
}

export const ModelList = React.memo(React.forwardRef<ModelListHandle, ModelListProps>(function ModelList({
  sections, ledger, connections, modelIcons, highlight, sort, onSort, openIdentity, selected, isSelecting, onOpen, onCopy, onPick, onSetPrice, isPhone, isByRequests, label,
}, ref) {
  const t = useT();
  const listRef = React.useRef<HTMLDivElement>(null);
  const metrics = isPhone ? PHONE_METRICS : WIDE_METRICS;
  const boxes = React.useMemo(() => layoutSections(sections.map(section => section.listings.length), metrics), [metrics, sections]);
  const last = boxes[boxes.length - 1];
  const { band, follow } = useListBand(listRef, last ? last.top + last.height : 0);

  React.useImperativeHandle(ref, () => {
    const measure = () => {
      const list = listRef.current;
      const scroller = list?.closest<HTMLElement>('[data-scroll-root]');
      if (!list || !scroller) return undefined;
      // What stays docked over the rows: the toolbar and, under it, the heading.
      const docked = parseFloat(getComputedStyle(list).getPropertyValue('--list-dock')) || 0;
      return { scroller, docked, top: list.getBoundingClientRect().top - scroller.getBoundingClientRect().top + scroller.scrollTop };
    };
    return {
      reveal: (identity) => {
        const at = measure();
        if (!at) return;
        for (const [index, section] of sections.entries()) {
          const row = section.listings.findIndex(listing => listing.identity === identity);
          if (row < 0) continue;
          const top = at.top + boxes[index].top + metrics.heading + row * metrics.row;
          const { scroller } = at;
          const roof = scroller.scrollTop + at.docked + metrics.heading;
          if (top < roof) scroller.scrollTop = top - at.docked - metrics.heading;
          else if (top + metrics.row > scroller.scrollTop + scroller.clientHeight) scroller.scrollTop = top + metrics.row - scroller.clientHeight;
          follow(true);
          return;
        }
      },
      rewind: () => {
        const at = measure();
        if (at && at.scroller.scrollTop > at.top - at.docked) at.scroller.scrollTop = at.top - at.docked;
      },
    };
  }, [boxes, follow, metrics, sections]);

  const [copied, setCopied] = React.useState<string>();
  const copiedTimer = React.useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  React.useEffect(() => () => clearTimeout(copiedTimer.current), []);
  const copy = async (identity: string) => {
    if (!(await onCopy(identity))) return;
    setCopied(identity);
    clearTimeout(copiedTimer.current);
    copiedTimer.current = setTimeout(() => setCopied(undefined), COPIED_MS);
  };
  // A row is words and one hit area; the list answers for all of them, so a row costs no handler of its own.
  const rowOf = (target: EventTarget) => (target instanceof Element ? target.closest<HTMLElement>('[data-model-row]')?.dataset.modelRow : undefined);
  const act = (identity: string, intent: RowClickIntent) => (intent === 'open' ? onOpen(identity) : onPick(identity, intent === 'range'));
  const onClick = (event: React.MouseEvent<HTMLElement>) => {
    const identity = rowOf(event.target);
    if (identity === undefined) return;
    const control = (event.target as Element).closest<HTMLElement>('[data-row-action]')?.dataset.rowAction;
    if (control === 'copy') void copy(identity);
    else if (control === 'price') onSetPrice?.(identity);
    else if (control === 'open') onOpen(identity);
    else if (isRecordBodyClick(event)) act(identity, rowClickIntent(event, isSelecting));
  };
  const onKeyDown = (event: React.KeyboardEvent<HTMLElement>) => {
    const identity = rowOf(event.target);
    // A key pressed on a control inside a row is that control's own.
    if (identity === undefined || !(event.target as Element).matches('[data-model-row]')) return;
    if (event.key === 'Enter') act(identity, isSelecting ? 'toggle' : 'open');
  };
  // The hint that prints this key opens on focus and under a resting pointer alike, so the key
  // answers for the row that whichever of them moved last is on.
  const hasPointed = React.useRef(false);
  const isActive = useIsRouteActive();
  useShortcut('c', () => {
    const list = listRef.current;
    const pointed = list?.querySelector('[data-model-row]:hover');
    const focused = list?.contains(document.activeElement) ? document.activeElement : undefined;
    const target = hasPointed.current ? pointed ?? focused : focused ?? pointed;
    const identity = target ? rowOf(target) : undefined;
    if (identity === undefined) return;
    // Over plain HTTP a copy borrows the focus and hands it back, which is not the reader moving;
    // focus that has since gone elsewhere is.
    const wasPointed = hasPointed.current;
    const focusedBefore = document.activeElement;
    void copy(identity).then(() => { if (wasPointed && document.activeElement === focusedBefore) hasPointed.current = true; });
  }, isActive);

  const view = React.useMemo<RowView>(() => ({ isSorted: sort !== undefined, isByRequests, ledger, connections, modelIcons, highlight, isPhone, isSelecting, canPrice: onSetPrice !== undefined, onPick }), [connections, highlight, isByRequests, isPhone, isSelecting, ledger, modelIcons, onPick, onSetPrice, sort]);
  const starts = React.useMemo(() => {
    let before = 0;
    return sections.map(section => { const start = before; before += section.listings.length; return start; });
  }, [sections]);
  const rowCount = sections.length > 0 ? starts[starts.length - 1] + sections[sections.length - 1].listings.length : 0;
  return (
    <div
      ref={listRef}
      className={styles.list}
      role="table"
      aria-label={label}
      aria-rowcount={rowCount + 1}
      onClick={onClick}
      onKeyDown={onKeyDown}
      onFocus={() => { hasPointed.current = false; }}
      onPointerMove={() => { hasPointed.current = true; }}
      // Shift extends a run of rows; the text between them is not what it is for.
      onMouseDown={(event) => { if (event.shiftKey) event.preventDefault(); }}
    >
      <div className={styles.columns} role="row" aria-rowindex={1}>
        {isSelecting && <span role="columnheader" className="sr-only">{t('models.selection')}</span>}
        <span role="columnheader" className="sr-only">{t('models.col_name')}</span>
        {MODEL_SORT_KEYS.map(key => {
          const isSorted = sort?.key === key;
          return (
            <span
              key={key}
              role="columnheader"
              className={styles.column}
              data-column={key}
              aria-sort={isSorted ? (sort.isDescending ? 'descending' : 'ascending') : undefined}
            >
              <button type="button" onClick={() => onSort(key)} data-tip={key === 'input' || key === 'output' ? t('models.per_million') : undefined} data-ascending={(isSorted && !sort.isDescending) || undefined}>
                <ArrowDownOutlined aria-hidden="true" />
                <span className="glyph-label">{t(SORT_LABELS[key])}</span>
              </button>
            </span>
          );
        })}
        <span role="columnheader" className={styles.column} data-column="connections"><span className="glyph-label">{t('models.col_connections')}</span></span>
      </div>
      <div role="presentation">
        {sections.map((section, index) => {
          const { start, end } = rowsInBand(boxes[index], band, metrics);
          const holds = (identity: string | undefined) => (identity !== undefined && end > start && section.listings.some((listing, at) => at >= start && at < end && listing.identity === identity) ? identity : undefined);
          return (
            <Section
              key={section.id}
              section={section}
              start={start}
              end={end}
              firstRow={starts[index] + 2}
              height={boxes[index].height}
              rowHeight={metrics.row}
              view={view}
              onReset={sort && onSort}
              openIdentity={holds(openIdentity)}
              copied={holds(copied)}
              selected={isSelecting ? selected : NONE_SELECTED}
            />
          );
        })}
      </div>
    </div>
  );
}));

const NONE_SELECTED: ReadonlySet<string> = new Set();

/** What every row of the list is drawn by; one object, so a row is redrawn only when some of it changes. */
interface RowView {
  isSorted: boolean;
  isByRequests: boolean;
  ledger: ModelLedger;
  connections: ModelConnections;
  modelIcons: Record<string, string>;
  highlight?: RegExp;
  isPhone: boolean;
  isSelecting: boolean;
  canPrice: boolean;
  onPick: (identity: string, isRange: boolean) => void;
}

interface SectionProps {
  section: ModelListSection;
  start: number;
  end: number;
  firstRow: number;
  height: number;
  rowHeight: number;
  view: RowView;
  onReset?: () => void;
  openIdentity?: string;
  copied?: string;
  selected: ReadonlySet<string>;
}

/** One maker's rows at their full height, of which only the ones near the viewport are drawn. */
const Section = React.memo(function Section({ section, start, end, firstRow, height, rowHeight, view, onReset, openIdentity, copied, selected }: SectionProps) {
  const t = useT();
  const { listings } = section;
  return (
    <section role="rowgroup" style={{ height }} data-model-group={section.id} aria-labelledby={`model-section-${section.id}`}>
      <div className={styles.heading} role="presentation">
        <h2 id={`model-section-${section.id}`} className={styles.title}>{section.heading}</h2>
        <Count>{formatCount(listings.length)}</Count>
        {onReset && <Button variant="link" size="sm" className={styles.unsort} onClick={() => onReset()}>{t('models.reset_order')}</Button>}
      </div>
      <div role="presentation" className={styles.rows} style={{ height: listings.length * rowHeight }}>
        {listings.slice(start, end).map((listing, offset) => {
          const at = start + offset;
          const isSelected = selected.has(listing.identity);
          return <ModelRow
            key={listing.identity}
            rowIndex={firstRow + at}
            top={at * rowHeight}
            listing={listing}
            view={view}
            // One model under a second name: what the row above has just said steps back.
            isEcho={!view.isSorted && at > 0 && listings[at - 1].nameKey === listing.nameKey}
            isOpen={listing.identity === openIdentity}
            hasCopied={listing.identity === copied}
            isSelected={isSelected}
            joined={isSelected ? joinedSides(selected.has(listings[at - 1]?.identity), selected.has(listings[at + 1]?.identity)) : undefined}
          />;
        })}
      </div>
    </section>
  );
});

type JoinedSides = 'above' | 'below' | 'both' | undefined;

/** Where a chosen row meets another chosen one, so a run of them is drawn as one block. */
function joinedSides(hasAbove: boolean, hasBelow: boolean): JoinedSides {
  if (hasAbove && hasBelow) return 'both';
  return hasAbove ? 'above' : hasBelow ? 'below' : undefined;
}

interface ModelRowProps {
  rowIndex: number;
  /** From the first row of its section; a row is placed rather than pushed, so its neighbours come and go without it. */
  top: number;
  listing: ModelListing;
  view: RowView;
  isEcho: boolean;
  isOpen: boolean;
  hasCopied: boolean;
  isSelected: boolean;
  joined: JoinedSides;
}

/** From these lengths on, a text may outgrow its column and is given an edge to be cut at. */
const LONG_NAME = 26;
const LONG_CONNECTION = 11;
/** A model's connections stand as marks up to this many; past it the last place counts the rest. */
const MARKS_SHOWN = 4;

/**
 * One call name. Several hundred of these pass under a scrolling hand, so a row is the elements it
 * shows and nothing else: its glyphs at rest are drawn by the stylesheet, its handlers belong to the
 * list, and only a text long enough to need it is clipped.
 */
const ModelRow = React.memo(function ModelRow({ rowIndex, top, listing, view, isEcho, isOpen, hasCopied, isSelected, joined }: ModelRowProps) {
  const t = useT();
  const { identity, contextWindow, entry } = listing;
  const { isPhone, isSelecting, modelIcons, highlight, ledger } = view;
  const reading = ledger.entryFor(identity);
  const copyLabel = hasCopied ? t('common.copied') : t('models.copy_named', { model: identity });
  // A phone has no pointer to rest on a name; there the details carry all of this.
  const specs = isPhone ? undefined : specCard(listing, t);
  const nameTip = specs && {
    ...tipCard({
      heading: identity.length >= LONG_NAME ? identity : undefined,
      rows: [...specs.rows ?? [], ...(isSelecting ? [] : [{ label: t('models.copy_model'), value: 'C', keys: 'c' }])],
    }),
    'data-tip-side': 'inline-end',
  };
  const name = <CallName listing={listing} highlight={highlight} hasOwnTip={!specs} />;

  return (
    <div
      role="row"
      aria-rowindex={rowIndex}
      aria-selected={isSelecting ? isSelected : undefined}
      tabIndex={-1}
      className={styles.row}
      style={{ top }}
      data-record={identity}
      data-model-row={identity}
      data-open={isOpen || undefined}
      data-selected={isSelected || undefined}
      data-joined={joined}
      data-echo={isEcho || undefined}
    >
      {/* A mark is no column of its own until it is the box that chooses the row. */}
      <span role={isSelecting ? 'cell' : undefined} aria-hidden={!isSelecting || undefined} className={styles.mark}>
        {isSelecting
          ? <Checkbox className={styles.check} checked={isSelected} aria-label={t('models.select_named', { model: identity })} onClick={(event) => { event.preventDefault(); view.onPick(identity, isRangeCheckboxClick(event)); }} />
          : <ModelGlyph iconId={modelIconOf(listing, modelIcons)} isMixed={entry.manufacturer.id === 'multiple'} size={16} />}
      </span>
      <span role="rowheader" className={styles.name}>
        {isSelecting || isPhone ? <span className={styles.copy} {...nameTip}>{name}</span> : <button type="button" className={styles.copy} {...nameTip} data-row-action="copy" data-copy-model={identity} data-copied={hasCopied || undefined} aria-label={copyLabel}>{name}</button>}
        {listing.upstreams.length > 0 && (
          <span className={styles.upstream} data-tip={listing.upstreams.join('\n')} data-tip-overflow="">
            <ArrowRightOutlined className="rtl-mirror" aria-hidden="true" /><span className="sr-only">{t('models.upstream_model')}</span>
            <bdi dir="ltr"><Marked text={listing.upstreams.join(', ')} highlight={highlight} /></bdi>
          </span>
        )}
        <button type="button" className={styles.details} data-row-action="open" data-model-identity={identity} aria-label={t('models.details_for', { model: identity })} />
      </span>
      {isPhone ? <PhoneFacts identity={identity} contextWindow={contextWindow} entry={reading} canPrice={view.canPrice} isByRequests={view.isByRequests} /> : <>
        <span role="cell" className={styles.figure} {...tipCard(specs)}>
          {contextWindow === undefined ? null : formatContextWindow(contextWindow)}
        </span>
        <PriceCells identity={identity} entry={reading} canPrice={view.canPrice} />
        <span role="cell" className={cn(styles.figure, styles.requests)} data-idle={reading.recentRequests === 0 || undefined}>
          {reading.recentRequests === undefined ? null : formatCount(reading.recentRequests)}
        </span>
        <ServedBy served={servingConnections(entry, view.connections)} isRenamed={listing.upstreams.length > 0} />
      </>}
      {isPhone && !isSelecting && (
        <span role="cell" className={styles['phone-copy']}>
          <button type="button" data-row-action="copy" data-copied={hasCopied || undefined} aria-label={copyLabel} />
        </span>
      )}
    </div>
  );
});

function Marked({ text, highlight }: { text: string; highlight?: RegExp }) {
  if (!text || !highlight) return <>{text}</>;
  // The pattern captures, so every other part is a match.
  return <>{text.split(highlight).map((part, index) => (index % 2 === 1 ? <mark key={index} className="match-text">{part}</mark> : part))}</>;
}

const CallName: React.FC<{ listing: ModelListing; highlight?: RegExp; hasOwnTip: boolean }> = ({ listing, highlight, hasOwnTip }) => {
  const { prefix, name, variant } = listing.parts;
  return (
    <span className={styles.identity} data-long={listing.identity.length >= LONG_NAME || undefined} {...(hasOwnTip && { 'data-tip': listing.identity, 'data-tip-overflow': '' })}>
      {prefix && <span className={styles.aside}><Marked text={prefix} highlight={highlight} /></span>}
      <Marked text={name} highlight={highlight} />
      {variant && <span className={styles.aside}><Marked text={variant} highlight={highlight} /></span>}
    </span>
  );
};

interface PriceProps { identity: string; entry: ModelLedgerEntry; canPrice: boolean }

const PriceCells: React.FC<PriceProps> = ({ identity, entry, canPrice }) => {
  const reading = readModelPrice(entry);
  if (reading.status === 'priced') {
    return <>
      <span role="cell" className={styles.figure}>{formatPriceSpan(reading.input)}</span>
      <span role="cell" className={styles.figure}>{formatPriceSpan(reading.output)}</span>
    </>;
  }
  if (reading.status === 'unknown') return <><span role="cell" /><span role="cell" /></>;
  return <span role="cell" aria-colspan={2} className={styles.unpriced}><MissingPrice identity={identity} entry={entry} isPartial={reading.status === 'partial'} canPrice={canPrice} /></span>;
};

/** A name without a price is the one state of this list that waits for the operator, and its own way out. */
const MissingPrice: React.FC<PriceProps & { isPartial: boolean }> = ({ identity, entry, isPartial, canPrice }) => {
  const t = useT();
  const state = <StatusLabel tone="warn" size="small">{t(isPartial ? 'models.partly_unpriced' : 'models.unpriced')}</StatusLabel>;
  if (!canPrice || entry.pricingTargets.length === 0) return state;
  const action = t('pricing.set_price');
  return <button type="button" className={styles['set-price']} data-row-action="price" data-tip={action} aria-label={t('common.action_on', { action, target: identity })}>{state}</button>;
};

/** What a phone's second line has room to say: what it costs, after how much fits or the count the list is ranked by. */
const PhoneFacts: React.FC<PriceProps & { contextWindow?: number; isByRequests: boolean }> = ({ contextWindow, isByRequests, ...price }) => {
  const t = useT();
  const reading = readModelPrice(price.entry);
  const { recentRequests } = price.entry;
  return (
    <span role="cell" className={styles.facts}>
      <MetaLine>
        {isByRequests
          ? recentRequests !== undefined && t('pro.traffic_requests', { n: formatCount(recentRequests) })
          : contextWindow !== undefined && formatContextWindow(contextWindow)}
        {reading.status === 'priced' && `${formatPriceSpan(reading.input)} / ${formatPriceSpan(reading.output)}`}
        {(reading.status === 'unpriced' || reading.status === 'partial') && <MissingPrice {...price} isPartial={reading.status === 'partial'} />}
      </MetaLine>
    </span>
  );
};

/** Who answers the name: one connection by its own name, several as the row of their marks. */
const ServedBy: React.FC<{ served: readonly ServingConnection[]; isRenamed: boolean }> = ({ served, isRenamed }) => {
  const shown = served.length > MARKS_SHOWN ? served.slice(0, MARKS_SHOWN - 1) : served;
  const sole = served.length === 1 ? served[0].connection.name : undefined;
  return (
    <span role="cell" className={styles.connections} aria-label={served.map(({ connection }) => connection.name).join(', ') || undefined} {...tipCard(connectionCard(served, isRenamed))}>
      {shown.map(({ connection }) => <ProviderBrandIcon key={connection.id} mark={connection.mark} size={16} />)}
      {sole && <span className={styles['connection-name']} data-long={sole.length >= LONG_CONNECTION || undefined}>{sole}</span>}
      {served.length > shown.length && <span className={styles.more}>+{served.length - shown.length}</span>}
    </span>
  );
};
