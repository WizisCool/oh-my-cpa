import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { Renderer } from '@openuidev/react-lang';
import { omcGenUILibrary } from '../src/features/agent/conversation/openui/library';
import { renderInterfaces } from '../src/features/agent/conversation/openui/staticRender';
import { openUITheme } from '../src/features/agent/conversation/openui/theme';
import { SNAPSHOT_CSS, SNAPSHOT_FONT_CSS } from '../src/features/agent/conversation/conversationStyles';
import libraryCSS from '../src/features/agent/conversation/openui/library.css?raw';

describe('OMC-native Streaming GenUI Renderer', () => {
  it('progressively renders partial programs during streaming and settles into sortable table and tabs', () => {
    const partial = [
      'root = Card([hdr, kpis, tbl])',
      'hdr = CardHeader("Usage Breakdown", "Last 24h")',
      'kpis = KpiGrid([Metric("Requests", 1240, "+12%", "success")])',
    ].join('\n');

    const { rerender } = render(
      <Renderer response={partial} library={omcGenUILibrary} isStreaming={true} />,
    );

    expect(screen.getByText('Usage Breakdown')).toBeTruthy();
    expect(screen.getByText('1,240')).toBeTruthy();
    expect(screen.getByText('+12%')).toBeTruthy();

    const full = [
      partial,
      'tbl = Table([Col("Model", ["gpt-5", "claude-sonnet"]), Col("Requests", [400, 840], "number")], true, true)',
    ].join('\n');

    rerender(<Renderer response={full} library={omcGenUILibrary} isStreaming={false} />);

    expect(screen.getByText('gpt-5')).toBeTruthy();
    expect(screen.getByText('claude-sonnet')).toBeTruthy();

    // Sort by Requests descending puts claude-sonnet (840) before gpt-5 (400).
    fireEvent.click(screen.getByText('Requests', { selector: 'th' }));
    const rowsAfterSort = Array.from(document.querySelectorAll('tbody tr')).map(row => row.textContent);
    expect(rowsAfterSort[0]).toContain('claude-sonnet');
    expect(rowsAfterSort[1]).toContain('gpt-5');

    // Search filters rows in place.
    fireEvent.change(screen.getByLabelText('Filter table rows'), { target: { value: 'gpt-5' } });
    const filteredRows = Array.from(document.querySelectorAll('tbody tr'));
    expect(filteredRows).toHaveLength(1);
    expect(filteredRows[0].textContent).toContain('gpt-5');
  });

  it('switches Tabs and triggers FollowUp actions when settled', () => {
    const onAction = vi.fn();
    const program = [
      'root = Card([tabs, next])',
      't1 = TabItem("a", "Overview", [Text("First panel")])',
      't2 = TabItem("b", "Details", [Text("Second panel")])',
      'tabs = Tabs([t1, t2])',
      'next = FollowUps([FollowUp("Drill into errors"), "Check routing health"])',
    ].join('\n');

    render(<Renderer response={program} library={omcGenUILibrary} isStreaming={false} onAction={onAction} />);

    expect(screen.getByText('First panel')).toBeTruthy();
    fireEvent.click(screen.getByRole('tab', { name: 'Details' }));
    expect(screen.getByText('Second panel')).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Drill into errors' }));
    fireEvent.click(screen.getByRole('button', { name: 'Check routing health' }));
    expect(onAction).toHaveBeenCalledTimes(2);
    expect(onAction.mock.calls[0][0]).toMatchObject({
      type: 'continue_conversation',
      humanFriendlyMessage: 'Drill into errors',
    });
    expect(onAction.mock.calls[1][0]).toMatchObject({
      type: 'continue_conversation',
      humanFriendlyMessage: 'Check routing health',
    });
  });

  it('renders legacy stored OpenUI programs via compatibility aliases', () => {
    const legacyProgram = [
      'root = Card([hdr, summary, stats, note])',
      'hdr = CardHeader("Last 7 days")',
      'summary = TextContent("Total 42 requests")',
      'stat = OverviewCardItem("req", Text("text", "Requests"), MetricIndicatorInline("42"))',
      'stats = OverviewCardBlock([stat])',
      'note = TextCallout("neutral", "Window", "UTC")',
    ].join('\n');

    render(<Renderer response={legacyProgram} library={omcGenUILibrary} isStreaming={false} />);

    expect(screen.getByText('Last 7 days')).toBeTruthy();
    expect(screen.getByText('Total 42 requests')).toBeTruthy();
    expect(screen.getByText('Requests')).toBeTruthy();
    expect(screen.getByText('42')).toBeTruthy();
    expect(screen.getByText('Window')).toBeTruthy();
  });

  it('matches complete status words and formats percent columns in 0-100 percentage points', () => {
    const program = [
      'root = Card([tbl])',
      'tbl = Table([Col("State", ["unhealthy", "inactive", "revoked", "healthy", "ok"], "status"), Col("Rate", [0.5, 1, 100, 12.5, 0], "percent")], false, false)',
    ].join('\n');

    render(<Renderer response={program} library={omcGenUILibrary} isStreaming={false} />);

    const toneOf = (label: string) => screen.getByText(label).closest('.omc-genui-badge')?.getAttribute('data-tone');
    expect(toneOf('unhealthy')).toBe('danger');
    expect(toneOf('revoked')).toBe('danger');
    expect(toneOf('inactive')).toBe('warning');
    expect(toneOf('healthy')).toBe('success');
    expect(toneOf('ok')).toBe('success');

    expect(screen.getByText('0.5%')).toBeTruthy();
    expect(screen.getByText('1%')).toBeTruthy();
    expect(screen.getByText('100%')).toBeTruthy();
    expect(screen.getByText('12.5%')).toBeTruthy();
  });

  it('renders legacy stock Callout(variant, title, description) and Stack gap tokens', () => {
    const program = [
      'root = Card([stk])',
      'stk = Stack([c1, c2], "column", "m")',
      'c1 = Callout("warning", "Quota low", "20% left")',
      'c2 = Callout("All clear", "No cooldowns", "success")',
    ].join('\n');

    const { container } = render(<Renderer response={program} library={omcGenUILibrary} isStreaming={false} />);

    expect(container.querySelector('.omc-genui-stack')?.getAttribute('data-gap')).toBe('md');
    const callouts = container.querySelectorAll('.omc-genui-callout');
    expect(callouts).toHaveLength(2);
    expect(callouts[0].getAttribute('data-tone')).toBe('warning');
    expect(callouts[0].querySelector('.omc-genui-callout-title')?.textContent).toBe('Quota low');
    expect(callouts[0].querySelector('.omc-genui-callout-desc')?.textContent).toBe('20% left');
    expect(callouts[1].getAttribute('data-tone')).toBe('success');
    expect(callouts[1].querySelector('.omc-genui-callout-title')?.textContent).toBe('All clear');
  });

  it('preserves initial values of unbound Input, Select, and Switch fields', () => {
    const program = [
      'root = Card([frm])',
      'frm = Form("prefs", Buttons([Button("Save", @ToAssistant("save"), "primary")]), [f1, f2, f3])',
      'f1 = FormControl("Label", Input("label", "Enter label", "Default label"))',
      'f2 = FormControl("Mode", Select("mode", [SelectItem("a", "Alpha"), SelectItem("b", "Beta")], "Choose", "b"))',
      'f3 = FormControl("Enabled", Switch("enabled", "Turn on", true))',
    ].join('\n');

    render(<Renderer response={program} library={omcGenUILibrary} isStreaming={false} />);

    expect((screen.getByDisplayValue('Default label') as HTMLInputElement).value).toBe('Default label');
    expect((screen.getByRole('combobox') as HTMLSelectElement).value).toBe('b');
    expect((screen.getByRole('checkbox') as HTMLInputElement).checked).toBe(true);
  });

  it('exports charts outside ThemeProvider with every library CSS token defined', async () => {
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
      x: 0, y: 0, top: 0, left: 0, right: 724, bottom: 250, width: 724, height: 250, toJSON: () => ({}),
    });
    let drawn: Awaited<ReturnType<typeof renderInterfaces>>;
    try {
      drawn = await renderInterfaces(
        ['root = Card([LineChart(["Mon", "Tue"], [Series("Requests", [10, 20])])])'],
        { theme: openUITheme(['#111111', '#222222', '#333333', '#444444', '#555555', '#666666']), mode: 'light', width: 760 },
      );
    } finally {
      rectSpy.mockRestore();
      document.getElementById('recharts_measurement_span')?.remove();
    }
    expect(drawn.markup).toHaveLength(1);
    expect(drawn.markup[0]).toContain('omc-genui-chart');
    expect(drawn.markup[0]).toContain('<svg');
    expect(drawn.markup[0]).toContain('var(--series-1)');
    expect(drawn.themeCSS).toContain('--series-1:#111111;');
    expect(drawn.themeCSS).toContain('--series-6:#666666;');

    const exportedTokens = new Set<string>([
      'bg', 'surface', 'hover', 'fg', 'fg-2', 'muted', 'meta', 'border', 'border-soft',
      'accent', 'accent-hover', 'accent-active', 'accent-on', 'primary', 'primary-on',
      'success', 'warn', 'danger', 'series-1', 'series-2', 'series-3', 'series-4', 'series-5', 'series-6',
    ]);
    for (const css of [SNAPSHOT_CSS, SNAPSHOT_FONT_CSS, drawn.themeCSS]) {
      for (const match of css.matchAll(/--([a-z0-9-]+)\s*:/g)) {
        exportedTokens.add(match[1]);
      }
    }
    const referenced = new Set<string>();
    for (const match of libraryCSS.matchAll(/var\(--([a-z0-9-]+)\)/g)) {
      referenced.add(match[1]);
    }
    const missing = [...referenced].filter(token => !exportedTokens.has(token));
    expect(missing).toEqual([]);
  });
});
