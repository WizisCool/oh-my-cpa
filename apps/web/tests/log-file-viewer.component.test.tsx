import React from 'react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { AppModal } from '../src/shared/components/common/AppModal';
import { confirmModal } from '../src/shared/components/feedback';
import { CpaLogPanel } from '../src/features/logs/components/CpaLogPanel';
import { LogFileViewer } from '../src/features/logs/components/LogFileViewer';
import { LogList } from '../src/features/logs/components/LogList';
import { I18nProvider } from '../src/shared/i18n';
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
  it('holds the reading position until the reader jumps back or a filter leaves no history to scroll', () => {
    let setLineCount!: (count: number) => void;
    function Tail() {
      const [count, setCount] = React.useState(310);
      setLineCount = setCount;
      return (
        <LogList
          items={Array.from({ length: count }, (_, index) => `Line ${index + 1}`)}
          itemKey={(line) => line}
          renderItem={(line) => line}
          isLoading={false}
          emptyText="No logs"
        />
      );
    }
    renderWithOmc(<Tail />);
    const list = screen.getByText('Line 310').parentElement!;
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
