import * as React from 'react';
import ChevronLeft from 'kubai-icons-react/line/icons/chevron-left';
import ChevronRight from 'kubai-icons-react/line/icons/chevron-right';
import { cn } from '@/shared/lib/utils';

export interface PagerProps {
  /** 1-based. */
  page: number;
  pageSize: number;
  total: number;
  onChange: (page: number, pageSize: number) => void;
  variant?: 'numbered' | 'stepped';
  hasQuickJumper?: boolean;
  className?: string;
}

function buildPageRange(current: number, totalPages: number): (number | 'ellipsis-start' | 'ellipsis-end')[] {
  if (totalPages <= 7) {
    return Array.from({ length: totalPages }, (_, i) => i + 1);
  }
  const items: (number | 'ellipsis-start' | 'ellipsis-end')[] = [1];
  const left = Math.max(2, current - 1);
  const right = Math.min(totalPages - 1, current + 1);
  if (left > 2) items.push('ellipsis-start');
  for (let p = left; p <= right; p += 1) items.push(p);
  if (right < totalPages - 1) items.push('ellipsis-end');
  items.push(totalPages);
  return items;
}

export function Pager({
  page,
  pageSize,
  total,
  onChange,
  variant = 'numbered',
  hasQuickJumper = false,
  className,
}: PagerProps) {
  const totalPages = Math.max(1, Math.ceil(total / Math.max(1, pageSize)));
  const [jumpDraft, setJumpDraft] = React.useState('');

  if (total <= pageSize || totalPages <= 1) return null;

  const safePage = Math.min(Math.max(1, page), totalPages);
  const go = (target: number) => {
    const clamped = Math.min(Math.max(1, target), totalPages);
    if (clamped !== safePage) onChange(clamped, pageSize);
  };

  const navBtnClass =
    "relative inline-flex size-7 cursor-pointer items-center justify-center rounded-sm border-0 bg-secondary p-0 text-foreground shadow-control transition-colors hover:enabled:bg-secondary-hover focus-visible:outline-hidden focus-visible:shadow-focus disabled:cursor-not-allowed disabled:opacity-45 [@media(pointer:coarse)]:before:absolute [@media(pointer:coarse)]:before:-inset-1 [@media(pointer:coarse)]:before:content-['']";

  if (variant === 'stepped') {
    return (
      <nav
        aria-label="Pagination"
        data-slot="pager"
        data-variant="stepped"
        className={cn('pager inline-flex items-center gap-2 text-caption text-muted-foreground tabular-nums', className)}
      >
        <button type="button" aria-label="Previous page" disabled={safePage <= 1} onClick={() => go(safePage - 1)} className={navBtnClass}>
          <ChevronLeft trigger="none" className="size-3.5" />
        </button>
        <span className="px-1 text-caption text-foreground">
          {safePage} / {totalPages}
        </span>
        <button type="button" aria-label="Next page" disabled={safePage >= totalPages} onClick={() => go(safePage + 1)} className={navBtnClass}>
          <ChevronRight trigger="none" className="size-3.5" />
        </button>
      </nav>
    );
  }

  const pages = buildPageRange(safePage, totalPages);

  return (
    <nav
      aria-label="Pagination"
      data-slot="pager"
      data-variant="numbered"
      className={cn(
        'pager inline-flex flex-wrap items-center gap-1 [@media(pointer:coarse)]:gap-2 text-caption tabular-nums',
        className,
      )}
    >
      <button type="button" aria-label="Previous page" disabled={safePage <= 1} onClick={() => go(safePage - 1)} className={navBtnClass}>
        <ChevronLeft trigger="none" className="size-3.5" />
      </button>
      {pages.map((entry) =>
        typeof entry === 'string' ? (
          <span key={entry} className="inline-flex size-7 items-center justify-center text-muted-foreground select-none">
            …
          </span>
        ) : (
          <button
            key={entry}
            type="button"
            data-page={entry}
            aria-current={entry === safePage ? 'page' : undefined}
            onClick={() => go(entry)}
            className={cn(
              "relative inline-flex h-7 min-w-7 cursor-pointer items-center justify-center rounded-sm border-0 px-2 text-body font-medium transition-colors focus-visible:outline-hidden focus-visible:shadow-focus [@media(pointer:coarse)]:before:absolute [@media(pointer:coarse)]:before:-inset-1 [@media(pointer:coarse)]:before:content-['']",
              entry === safePage
                ? 'bg-primary text-primary-foreground shadow-control'
                : 'bg-secondary text-foreground shadow-control hover:bg-secondary-hover',
            )}
          >
            <span className="glyph-label">{entry}</span>
          </button>
        ),
      )}
      <button type="button" aria-label="Next page" disabled={safePage >= totalPages} onClick={() => go(safePage + 1)} className={navBtnClass}>
        <ChevronRight trigger="none" className="size-3.5" />
      </button>
      {hasQuickJumper ? (
        <input
          type="text"
          inputMode="numeric"
          value={jumpDraft}
          aria-label="Jump to page"
          placeholder="#"
          onChange={(e) => setJumpDraft(e.target.value.replace(/\D/g, ''))}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && jumpDraft) {
              go(Number(jumpDraft));
              setJumpDraft('');
            }
          }}
          className="ml-1 h-7 w-12 rounded-sm border-0 bg-field px-2 text-center text-body text-foreground shadow-well outline-none focus-visible:shadow-field-focus"
        />
      ) : null}
    </nav>
  );
}
