import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { AppModal } from '../src/shared/components/common/AppModal';
import { confirmModal } from '../src/shared/components/feedback';
import { CpaLogPanel } from '../src/features/logs/components/CpaLogPanel';
import { ServiceLogPanel } from '../src/features/logs/components/ServiceLogPanel';
import { LogFileViewer } from '../src/features/logs/components/LogFileViewer';
import { LogList } from '../src/features/logs/components/LogList';
import { I18nProvider } from '../src/shared/i18n';
import { sharedResizeObserverHub } from '../src/shared/performance/resizeObserverHub';
import { MAX_LOG_PREVIEW_BYTES, type LogViewerTarget } from '../src/shared/types/logs';
import { installOmcApi } from './support/omcApi';
import { renderWithOmc } from './support/render';

const REFUSED_LOG = '=== REQUEST INFO ===\nURL: /v1/messages\n\n=== RESPONSE ===\nStatus: 503\nauth_unavailable: no auth available\n';

function Surface({ target, onClose = () => {}, missingAction }: { target: LogViewerTarget | null; onClose?: () => void; missingAction?: React.ReactNode }) {
  const [client] = React.useState(() => new QueryClient());
  return (
    <React.StrictMode>
      <QueryClientProvider client={client}>
        <I18nProvider><LogFileViewer target={target} onClose={onClose} missingAction={missingAction} /></I18nProvider>
      </QueryClientProvider>
    </React.StrictMode>
  );
}

/** Answers every read with one response and records the paths that were asked for. */
function stubLogRead(respond: () => Response): string[] {
  const paths: string[] = [];
  const api = installOmcApi();
  api.on('GET', /^\/management\/request(-error)?-logs\//, request => {
    paths.push(`/api/v1${request.path}`);
    return respond();
  });
  api.on('GET', /^\/usage\/events\/\d+\/request-log$/, request => {
    paths.push(`/api/v1${request.path}`);
    return respond();
  });
  return paths;
}

const downloadButton = () => screen.getByRole('button', { name: /Download/ }) as HTMLButtonElement;
const copyButton = () => screen.getByRole('button', { name: /Copy/ }) as HTMLButtonElement;

describe('LogFileViewer', () => {
  beforeEach(() => {
    window.localStorage.setItem('omc-lang', 'en');
    window.__OMCPA_CONFIG__ = { apiBaseUrl: '/api/v1' } as typeof window.__OMCPA_CONFIG__;
  });

  it('reads a request log by the id on its gateway line and titles it as that file', async () => {
    const paths = stubLogRead(() => new Response(REFUSED_LOG, { status: 200, headers: { 'Content-Type': 'text/plain' } }));
    render(<Surface target={{ kind: 'request', requestId: '41dbb9ee' }} />);

    expect((await screen.findByText(/auth_unavailable: no auth available/)).tagName).toBe('PRE');
    expect(screen.getByText('request-41dbb9ee.log')).toBeTruthy();
    expect(new Set(paths)).toEqual(new Set(['/api/v1/management/request-logs/41dbb9ee']));
    expect(downloadButton().disabled).toBe(false);
    expect(copyButton().disabled).toBe(false);
  });

  it('reads a named error log from the error-log route', async () => {
    const paths = stubLogRead(() => new Response(REFUSED_LOG, { status: 200 }));
    render(<Surface target={{ kind: 'file', file: { name: 'error-v1-messages-41dbb9ee.log', size: 1622, modified: 0 } }} />);

    await screen.findByText(/auth_unavailable/);
    expect(new Set(paths)).toEqual(new Set(['/api/v1/management/request-error-logs/error-v1-messages-41dbb9ee.log']));
  });

  it('words a file CPA did not keep as retention, with nothing to retry, copy or save', async () => {
    stubLogRead(() => new Response(
      JSON.stringify({ error: 'CPA holds no log file for this request', code: 'request_log_not_found' }),
      { status: 404, headers: { 'Content-Type': 'application/json' } },
    ));
    render(<Surface target={{ kind: 'request', requestId: 'deadbeef' }} />);

    const notice = await screen.findByRole('alert');
    expect(notice.classList.contains('is-warning')).toBe(true);
    expect(notice.textContent).toContain('CPA holds no log file for this request');
    expect(screen.queryByRole('button', { name: /Retry/ })).toBeNull();
    expect(downloadButton().disabled).toBe(true);
    expect(copyButton().disabled).toBe(true);
  });

  it('reports any other failed read as a failure that can be retried', async () => {
    stubLogRead(() => new Response(JSON.stringify({ error: 'CPA is unreachable' }), { status: 502, headers: { 'Content-Type': 'application/json' } }));
    render(<Surface target={{ kind: 'request', requestId: '41dbb9ee' }} />);

    const failure = await screen.findByRole('alert');
    expect(failure.classList.contains('is-error')).toBe(true);
    expect(screen.getByRole('button', { name: /Retry/ })).toBeTruthy();
  });

  it('offers a file past the preview limit as a download instead of drawing it', async () => {
    stubLogRead(() => new Response('x'.repeat(MAX_LOG_PREVIEW_BYTES + 1), { status: 200 }));
    render(<Surface target={{ kind: 'request', requestId: '41dbb9ee' }} />);

    expect((await screen.findByRole('alert')).textContent).toContain('larger than');
    expect(document.querySelector('pre')).toBeNull();
    expect(downloadButton().disabled).toBe(false);
    expect(copyButton().disabled).toBe(true);
  });

  it('asks for nothing while closed and dismisses through its close control', async () => {
    const paths = stubLogRead(() => new Response(REFUSED_LOG, { status: 200 }));
    const onClose = vi.fn();
    const { rerender } = render(<Surface target={null} onClose={onClose} />);
    expect(paths).toEqual([]);

    rerender(<Surface target={{ kind: 'request', requestId: '41dbb9ee' }} onClose={onClose} />);
    await screen.findByText(/auth_unavailable/);
    fireEvent.click(screen.getByRole('button', { name: 'Close' }));

    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('reads a usage event raw log through its event route and surfaces missingAction on 404', async () => {
    const paths = stubLogRead(() => new Response(REFUSED_LOG, { status: 200, headers: { 'Content-Type': 'text/plain' } }));
    const first = render(<Surface target={{ kind: 'usageEvent', eventId: 42, requestId: '41dbb9ee' }} />);
    await screen.findByText(/auth_unavailable: no auth available/);
    expect(new Set(paths)).toEqual(new Set(['/api/v1/usage/events/42/request-log']));
    first.unmount();

    stubLogRead(() => new Response(
      JSON.stringify({ error: 'CPA holds no log file for this request', code: 'request_log_not_found' }),
      { status: 404, headers: { 'Content-Type': 'application/json' } },
    ));
    const onEnable = vi.fn();
    render(
      <Surface
        target={{ kind: 'usageEvent', eventId: 43, requestId: 'deadbeef' }}
        missingAction={<button type="button" onClick={onEnable}>Enable request logging</button>}
      />,
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Enable request logging' }));
    expect(onEnable).toHaveBeenCalledTimes(1);
  });
});

describe('LogList', () => {
  const listContaining = (line: string) => screen.getByText(line).closest<HTMLDivElement>('.log-list')!;
  const lineProps = {
    itemKey: String,
    renderItem: String,
    formatDetail: (line: string) => `detail ${line}`,
    copyLabel: 'Copy',
    isLoading: false,
    emptyText: 'No logs',
  };

  it('holds the reading position until the reader jumps back or a filter leaves no history to scroll', () => {
    let setLineCount!: (count: number) => void;
    function Tail() {
      const [count, setCount] = React.useState(310);
      setLineCount = setCount;
      return (
        <LogList
          {...lineProps}
          items={Array.from({ length: count }, (_, index) => `Line ${index + 1}`)}
        />
      );
    }
    renderWithOmc(<Tail />);
    const list = listContaining('Line 310');
    Object.defineProperties(list, {
      clientHeight: { value: 200 },
      scrollHeight: { get: () => Math.max(list.clientHeight, list.childElementCount * 20) },
    });
    expect(screen.queryByText('Line 1')).toBeNull();
    const initialHeight = list.scrollHeight;
    fireEvent.scroll(list, { target: { scrollTop: 0 } });
    expect(screen.getByText('Line 1')).toBeTruthy();
    expect(list.scrollTop).toBe(list.scrollHeight - initialHeight);

    const position = list.scrollTop;
    act(() => setLineCount(311));
    expect(screen.getByText('Line 1')).toBeTruthy();
    expect(screen.queryByText('Line 311')).toBeNull();
    expect(list.scrollTop).toBe(position);
    fireEvent.click(screen.getByText('Back to newest'));
    expect(list.scrollTop).toBeGreaterThanOrEqual(list.scrollHeight - list.clientHeight);
    expect(screen.getByText('Line 311')).toBeTruthy();

    fireEvent.scroll(list, { target: { scrollTop: 0 } });
    act(() => setLineCount(1));
    act(() => setLineCount(311));
    expect(screen.queryByText('Line 1')).toBeNull();
  });

  it('stays anchored across ring-buffer head trims and scrollable filter narrowing', () => {
    let setItems!: React.Dispatch<React.SetStateAction<string[]>>;
    const range = (start: number, end: number) => Array.from({ length: end - start + 1 }, (_, i) => `Line ${start + i}`);

    function Tail() {
      const [items, _setItems] = React.useState(() => range(1, 350));
      setItems = _setItems;
      return <LogList {...lineProps} items={items} />;
    }

    renderWithOmc(<Tail />);
    const list = listContaining('Line 350');
    Object.defineProperties(list, {
      clientHeight: { value: 200 },
      scrollHeight: { get: () => Math.max(list.clientHeight, list.childElementCount * 20) },
    });

    // Enter history mode viewing [Line 51 .. Line 350] with 50 lines above.
    fireEvent.scroll(list, { target: { scrollTop: 500 } });
    expect(screen.getByText('Back to newest')).toBeTruthy();

    // Head-trimming poll at cap: 10 oldest lines dropped, 10 newest appended (length unchanged at 350).
    act(() => setItems(range(11, 360)));
    expect(screen.getByText('Line 51')).toBeTruthy();
    expect(screen.queryByText('Line 351')).toBeNull();
    expect(list.scrollTop).toBe(500);

    // Load the remaining earlier lines so offset reaches 0 ([Line 11 .. Line 350]), then evict 10 from the mounted head.
    fireEvent.scroll(list, { target: { scrollTop: 0 } });
    expect(screen.getByText('Line 11')).toBeTruthy();
    fireEvent.scroll(list, { target: { scrollTop: 600 } });
    act(() => setItems(range(21, 370)));
    expect(screen.queryByText('Line 20')).toBeNull();
    expect(screen.getByText('Line 21')).toBeTruthy();
    expect(screen.queryByText('Line 351')).toBeNull();
    expect(list.scrollTop).toBe(400);

    // Filter shrinks the list while keeping endKey and remaining scrollable; new arrivals stay buffered.
    act(() => setItems(range(101, 350)));
    act(() => setItems(range(101, 355)));
    expect(screen.getByText('Line 101')).toBeTruthy();
    expect(screen.queryByText('Line 351')).toBeNull();
  });

  it('reveals newer buffered chunks when scrolling down in history before resuming live mode', () => {
    let setCount!: (count: number) => void;

    function Tail() {
      const [count, _setCount] = React.useState(310);
      setCount = _setCount;
      return (
        <LogList
          {...lineProps}
          items={Array.from({ length: count }, (_, index) => `Line ${index + 1}`)}
        />
      );
    }

    renderWithOmc(<Tail />);
    const list = listContaining('Line 310');
    Object.defineProperties(list, {
      clientHeight: { value: 200 },
      scrollHeight: { get: () => Math.max(list.clientHeight, list.childElementCount * 20) },
    });

    fireEvent.scroll(list, { target: { scrollTop: 500 } });
    act(() => setCount(660));
    expect(screen.queryByText('Line 311')).toBeNull();

    // Scrolling to the bottom of [Line 11 .. Line 310] reveals [Line 311 .. Line 610] instead of teleporting to 660.
    fireEvent.scroll(list, { target: { scrollTop: list.scrollHeight - list.clientHeight } });
    expect(screen.getByText('Line 311')).toBeTruthy();
    expect(screen.getByText('Line 610')).toBeTruthy();
    expect(screen.queryByText('Line 611')).toBeNull();
    expect(screen.getByText('Back to newest')).toBeTruthy();

    // Next scroll to bottom reveals [Line 611 .. Line 660]; hitting bottom once caught up returns to live mode.
    fireEvent.scroll(list, { target: { scrollTop: list.scrollHeight - list.clientHeight } });
    expect(screen.getByText('Line 660')).toBeTruthy();
    fireEvent.scroll(list, { target: { scrollTop: list.scrollHeight - list.clientHeight } });
    expect(screen.queryByText('Back to newest')).toBeNull();
  });

  it('preserves history across hidden layouts and wrap toggles, and does not yank live scroll on row expand', () => {
    let setWrapped!: (wrapped: boolean) => void;
    let triggerRerender!: () => void;

    function Tail() {
      const [wrapped, _setWrapped] = React.useState(true);
      const [, bump] = React.useReducer((n: number) => n + 1, 0);
      setWrapped = _setWrapped;
      triggerRerender = bump;
      return (
        <LogList
          {...lineProps}
          items={Array.from({ length: 350 }, (_, index) => `Line ${index + 1}`)}
          isWrapped={wrapped}
        />
      );
    }

    const observe = vi.spyOn(sharedResizeObserverHub, 'observe');
    renderWithOmc(<Tail />);
    const list = listContaining('Line 350');
    const [, resize] = observe.mock.calls.find(([element]) => element === list)!;
    let visibleHeight = 200;
    Object.defineProperties(list, {
      clientHeight: { get: () => visibleHeight },
      scrollHeight: {
        get: () => {
          if (visibleHeight === 0) return 0;
          const rowHeight = list.classList.contains('is-wrapped') ? 40 : 20;
          const openRows = list.querySelectorAll('.log-raw').length;
          return Math.max(visibleHeight, list.childElementCount * rowHeight + openRows * 200);
        },
      },
    });

    // Expanding a row in live mode must not yank scrollTop down past the clicked row.
    list.scrollTop = list.scrollHeight - list.clientHeight;
    const beforeExpand = list.scrollTop;
    fireEvent.click(screen.getByText('Line 345'));
    expect(screen.getByText('detail Line 345')).toBeTruthy();
    expect(list.scrollTop).toBe(beforeExpand);

    // Enter history mode near the lower half in wrapped mode, then simulate a hidden/detached layout (0x0).
    fireEvent.scroll(list, { target: { scrollTop: 9000 } });
    expect(screen.getByText('Back to newest')).toBeTruthy();
    visibleHeight = 0;
    act(() => triggerRerender());
    visibleHeight = 200;
    act(() => triggerRerender());
    expect(screen.getByText('Back to newest')).toBeTruthy();

    // Unwrapping halves scrollHeight; scrollTop scales into the safe history range instead of clamping to bottom.
    act(() => setWrapped(false));
    expect(list.scrollHeight - list.scrollTop - list.clientHeight).toBeGreaterThanOrEqual(24);
    expect(list.scrollTop).toBeGreaterThan(32);
    fireEvent.scroll(list, { target: { scrollTop: list.scrollTop } });
    expect(screen.getByText('Back to newest')).toBeTruthy();

    // With only 10px of overflow, even the restored top is inside the live-follow threshold.
    fireEvent.scroll(list, { target: { scrollTop: list.scrollHeight - list.clientHeight - 100 } });
    visibleHeight = list.scrollHeight - 10;
    fireEvent.scroll(list, { target: { scrollTop: list.scrollHeight - visibleHeight } });
    act(() => resize({ width: 1024, height: visibleHeight }));
    fireEvent.scroll(list);
    expect(screen.getByText('Back to newest')).toBeTruthy();

    fireEvent.scroll(list, { target: { scrollTop: 10 } });
    expect(screen.queryByText('Back to newest')).toBeNull();
  });

  it('keeps the top visible record anchored when wrapped rows change height unevenly on resize', () => {
    const observe = vi.spyOn(sharedResizeObserverHub, 'observe');
    renderWithOmc(
      <LogList
        {...lineProps}
        items={Array.from({ length: 350 }, (_, index) => `Line ${index + 1}`)}
        isWrapped
      />,
    );
    const list = listContaining('Line 350');
    const [, resize] = observe.mock.calls.find(([element]) => element === list)!;

    let visibleWidth = 800;
    const visibleHeight = 300;
    let upperRowHeight = 20;
    let lowerRowHeight = 20;
    const rows = Array.from(list.querySelectorAll<HTMLDivElement>('.log-row'));
    const headerHeight = 20;
    const rowTop = (index: number) => {
      const upperCount = Math.min(index, 100);
      const lowerCount = Math.max(0, index - 100);
      return headerHeight + upperCount * upperRowHeight + lowerCount * lowerRowHeight;
    };
    const rowHeight = (index: number) => (index < 100 ? upperRowHeight : lowerRowHeight);

    Object.defineProperties(list, {
      clientWidth: { get: () => visibleWidth },
      clientHeight: { get: () => visibleHeight },
      scrollHeight: { get: () => rowTop(rows.length) },
    });
    list.getBoundingClientRect = () => ({
      top: 100, bottom: 100 + visibleHeight, left: 0, right: visibleWidth, width: visibleWidth, height: visibleHeight, x: 0, y: 100, toJSON: () => ({}),
    });
    rows.forEach((row, index) => {
      row.getBoundingClientRect = () => {
        const top = 100 + rowTop(index) - list.scrollTop;
        const height = rowHeight(index);
        return {
          top, bottom: top + height, left: 0, right: visibleWidth, width: visibleWidth, height, x: 0, y: top, toJSON: () => ({}),
        };
      };
    });

    // View mounted row #50 (header 20px + 50 * 20px = 1020px) scrolled 8px past its top.
    fireEvent.scroll(list, { target: { scrollTop: 1028 } });
    expect(screen.getByText('Back to newest')).toBeTruthy();

    // Narrowing wraps only rows below index 100: scrollHeight jumps without moving row #50.
    visibleWidth = 500;
    lowerRowHeight = 60;
    act(() => resize({ width: visibleWidth, height: visibleHeight }));
    expect(list.scrollTop).toBe(1028);

    // Narrowing further wraps rows above index 100 too: row #50 shifts down by 50 * 10px = 500px.
    visibleWidth = 360;
    upperRowHeight = 30;
    act(() => resize({ width: visibleWidth, height: visibleHeight }));
    expect(list.scrollTop).toBe(1528);
  });
});

it('remembers service log wrapping and levels independently of the gateway and the search', async () => {
  const gateway = { levels: ['warn'], wrapLines: true };
  window.localStorage.setItem('omc:pref:log_filters', JSON.stringify(gateway));
  const api = installOmcApi();
  api.on('GET', '/management/service-logs', () => ({
    capturing: true,
    records: [{ seq: 1, logged_at_ms: 1000, level: 'error', message: 'Failed request' }],
  }));
  const { unmount } = renderWithOmc(<ServiceLogPanel />);
  await screen.findByText('Failed request');
  const wrap = () => screen.getByRole('button', { name: 'Wrap long lines' });
  const level = () => screen.getByRole('button', { name: 'error' });
  expect(wrap().getAttribute('aria-pressed')).toBe('false');
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'private search' } });
  fireEvent.click(wrap());
  await waitFor(() => expect(JSON.parse(window.localStorage.getItem('omc:pref:service_log_filters')!)).toMatchObject({ wrapLines: true }));
  fireEvent.click(level());
  await waitFor(() => expect(JSON.parse(window.localStorage.getItem('omc:pref:service_log_filters')!)).toEqual({ levels: ['error'], wrapLines: true }));
  expect(JSON.parse(window.localStorage.getItem('omc:pref:log_filters')!)).toEqual(gateway);
  expect(api.preferenceWrites()).toHaveLength(0);
  unmount();
  renderWithOmc(<ServiceLogPanel />);
  await screen.findByText('Failed request');
  expect(wrap().getAttribute('aria-pressed')).toBe('true');
  expect(level().getAttribute('aria-pressed')).toBe('true');
});

describe('CpaLogPanel fullscreen Escape handling', () => {
  it('keeps fullscreen active on Escape while a dialog-content or alert-dialog-content overlay is open, then exits once closed', async () => {
    const api = installOmcApi();
    api.on('GET', '/management/logs/status', () => ({ logging_to_file: true }));
    api.on('GET', '/management/logs', () => ({ lines: [], line_count: 0, latest_timestamp: 0 }));

    let setModalOpen!: (open: boolean) => void;
    const Host = () => {
      const [modalOpen, _setModalOpen] = React.useState(false);
      setModalOpen = _setModalOpen;
      return (
        <>
          <CpaLogPanel />
          <AppModal open={modalOpen} title="Inspect log entry" onCancel={() => _setModalOpen(false)}>
            modal details
          </AppModal>
        </>
      );
    };

    renderWithOmc(<Host />);

    fireEvent.click(screen.getByRole('button', { name: 'Fullscreen' }));
    expect(screen.getByRole('button', { name: 'Exit fullscreen (Esc)' }).getAttribute('aria-pressed')).toBe('true');

    // Open a dialog (`data-slot="dialog-content"`): Escape must dismiss the dialog without leaving fullscreen.
    act(() => setModalOpen(true));
    expect(screen.getByRole('dialog', { name: 'Inspect log entry' })).toBeTruthy();
    fireEvent.keyDown(document, { key: 'Escape' });
    await waitFor(() => expect(document.querySelector('[data-slot="dialog-content"][data-open]')).toBeNull());
    // Closed AppModal stays keepMounted in the DOM, and fullscreen must remain active after the first Escape.
    expect(document.querySelector('[data-slot="dialog-content"]')).not.toBeNull();
    expect(screen.getByRole('button', { name: 'Exit fullscreen (Esc)' }).getAttribute('aria-pressed')).toBe('true');

    // Next Escape exits fullscreen even though the closed keepMounted dialog node remains in the DOM.
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.getByRole('button', { name: 'Fullscreen' }).getAttribute('aria-pressed')).toBe('false');

    // Re-enter fullscreen and open ConfirmDialogHost (`data-slot="alert-dialog-content"`).
    fireEvent.click(screen.getByRole('button', { name: 'Fullscreen' }));
    expect(screen.getByRole('button', { name: 'Exit fullscreen (Esc)' }).getAttribute('aria-pressed')).toBe('true');

    act(() => {
      confirmModal({ title: 'Discard log filter?' });
    });
    expect(screen.getByRole('alertdialog', { name: 'Discard log filter?' })).toBeTruthy();

    fireEvent.keyDown(document, { key: 'Escape' });
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull());
    expect(screen.getByRole('button', { name: 'Exit fullscreen (Esc)' }).getAttribute('aria-pressed')).toBe('true');

    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.getByRole('button', { name: 'Fullscreen' }).getAttribute('aria-pressed')).toBe('false');
  });
});
