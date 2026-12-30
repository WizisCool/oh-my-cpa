import React from 'react';
import { DirectionProvider } from '@base-ui/react/direction-provider';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { createMemoryRouter, RouterProvider, useRouteError } from 'react-router-dom';
import { DeferredMount } from '../src/shared/components/common/DeferredMount';
import { AuthGate } from '../src/shared/components/common/AuthGate';
import { RouteErrorPage } from '../src/shared/components/common/RouteErrorPage';
import * as chunkRecovery from '../src/shared/utils/chunkRecovery';
import { api, ApiError } from '../src/shared/api/client';
import { clearReloadRecoveryState, consumeStandaloneRoute, readAuthShellHint, saveStandaloneRoute, writeAuthShellHint } from '../src/shared/utils/reloadRecovery';
import { Tooltip } from '../src/shared/components/common/Tooltip';
import { TooltipContent, TooltipRoot, TooltipTrigger, TOOLTIP_HOVER_GRACE_MS, TOOLTIP_PROTECTED_SWITCH_MS } from '../src/shared/components/ui/tooltip';
import { RequestTooltipLayer } from '../src/features/usage/components/RequestTooltip';
import { resetHintWarmup } from '../src/shared/components/common/tooltipIntent';
import { progressTasks } from '../src/shared/utils/progressTasks';
import { AppDrawer } from '../src/shared/components/common/AppDrawer';
import { recordPager } from '../src/shared/components/common/DrawerPager';
import { recordProps } from '../src/shared/keyboard/useRecordKeys';
import { buildNavGroups } from '../src/shared/components/common/navigation';
import { CommandLauncher } from '../src/features/command/CommandLauncher';
import { DataTable } from '../src/shared/components/common/DataTable';
import { ConfirmAction } from '../src/shared/components/common/ConfirmAction';
import { EmptyState } from '../src/shared/components/common/EmptyState';
import { Fold } from '../src/shared/components/common/Fold';
import { Meter } from '../src/shared/components/common/Meter';
import { NumberInput } from '../src/shared/components/common/NumberInput';
import { Pager } from '../src/shared/components/common/Pager';
import { PanelTitle } from '../src/shared/components/common/PanelTitle';
import { SectionHeading } from '../src/shared/components/common/SectionHeading';
import { SelectionBar } from '../src/shared/components/common/SelectionBar';
import { EffortTag, Tag, ToggleTag } from '../src/shared/components/common/Tag';
import { ClearFiltersButton, FilterDisclosure } from '../src/shared/components/common/FilterDisclosure';
import { GlyphBadge } from '../src/shared/components/common/GlyphBadge';
import { Button } from '../src/shared/components/ui/button';
import { Tabs, TabsList, TabsTrigger } from '../src/shared/components/ui/tabs';
import { ToggleGroup, ToggleGroupItem } from '../src/shared/components/ui/toggle-group';
import { HeaderAction } from '../src/shared/components/common/HeaderAction';
import { InfoHint } from '../src/shared/components/common/InfoHint';
import { PageHeader } from '../src/shared/components/common/PageHeader';
import { SettingRow } from '../src/shared/components/common/SettingRow';
import { SummaryStrip } from '../src/shared/components/common/SummaryStrip';
import { MaskedText } from '../src/shared/components/common/MaskedText';
import { MarkArtwork } from '../src/shared/components/common/MarkArtwork';
import { RemoteImage } from '../src/shared/components/common/RemoteImage';
import { Field, FieldControl, FieldDescription, FieldError, FieldGroup, FieldLabel, FieldLegend, FieldRoot, FieldSet } from '../src/shared/components/ui/field';
import { Input } from '../src/shared/components/ui/input';
import { I18nProvider, useI18n } from '../src/shared/i18n';
import { ThemeProvider } from '../src/shared/theme/ThemeContext';
import { renderWithOmc } from './support/render';
import { installOmcApi } from './support/omcApi';

describe('EmptyState', () => {
  it('draws the mark for a block and omits it inside a panel', () => {
    const { container, rerender } = render(<EmptyState title="No plugins installed" />);
    expect(container.querySelector('.empty-state.is-block .empty-state-mark')).not.toBeNull();

    rerender(<EmptyState size="compact" title="No plugins installed" />);

    expect(container.querySelector('.empty-state.is-compact')).not.toBeNull();
    expect(container.querySelector('.empty-state-mark')).toBeNull();
  });

  it('renders the second line and the action only when given', () => {
    const { container, rerender } = render(<EmptyState title="No requests" />);
    expect(container.querySelector('.empty-state-description')).toBeNull();
    expect(container.querySelector('.empty-state-action')).toBeNull();

    rerender(<EmptyState title="No requests" description="Nothing matches these filters."><button type="button">Clear filters</button></EmptyState>);

    expect(screen.getByText('Nothing matches these filters.')).toBeTruthy();
    expect(container.querySelector('.empty-state-action button')?.textContent).toBe('Clear filters');
  });
});

describe('SectionHeading', () => {
  it('uses the element the outline asks for and carries the count inside the title', () => {
    render(<SectionHeading as="h2" level="section" title="Models" count={12} id="models-heading" />);
    const heading = screen.getByRole('heading', { level: 2 });
    expect(heading.id).toBe('models-heading');
    expect(heading.textContent).toBe('Models12');
    expect(heading.closest('.section-head')?.classList.contains('is-section')).toBe(true);
  });

  it('gives a label no description and renders an absent extra as nothing', () => {
    const { container, rerender } = render(
      <SectionHeading level="label" title="Details" description="Ignored at this weight" extra={false} />,
    );
    expect(container.querySelector('.section-head-description')).toBeNull();
    expect(container.querySelector('.section-head-extra')).toBeNull();

    rerender(<SectionHeading title="Sources" description="Where plugins install from" descriptionId="sources-desc" extra={<button type="button">Add</button>} />);

    expect(container.querySelector('#sources-desc')?.textContent).toBe('Where plugins install from');
    expect(container.querySelector('.section-head-extra button')?.textContent).toBe('Add');
  });
});

describe('CommandLauncher', () => {
  beforeEach(() => { window.localStorage.setItem('omc-lang', 'en'); });

  const navGroups = buildNavGroups([]);

  it('opens on its key, lists what was typed and goes where Enter points', async () => {
    installOmcApi();
    const onNavigate = vi.fn();
    renderWithOmc(<ThemeProvider><CommandLauncher navGroups={navGroups} isGatewayReady onNavigate={onNavigate} onRefresh={vi.fn()} /></ThemeProvider>, { route: '/' });
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    const field = await screen.findByRole('combobox', { name: 'Search and commands' });
    expect(screen.getAllByRole('option')[0].textContent).toBe('Dashboard');

    fireEvent.change(field, { target: { value: 'request-retry' } });
    const [first] = screen.getAllByRole('option');
    expect(first.getAttribute('aria-selected')).toBe('true');
    expect(field.getAttribute('aria-activedescendant')).toBe(first.id);

    // Enter that confirms an input method's candidate is not a choice from the list.
    fireEvent.keyDown(field, { key: 'Enter', isComposing: true });
    expect(onNavigate).not.toHaveBeenCalled();
    fireEvent.keyDown(field, { key: 'Enter' });
    expect(onNavigate).toHaveBeenCalledExactlyOnceWith('/config?field=requestRetry');
    await waitFor(() => expect(screen.queryByRole('combobox', { name: 'Search and commands' })).toBeNull());
  });

  it('leads to a model by the name people say, whatever it is called by', async () => {
    const api = installOmcApi();
    api.on('GET', '/management/model-square', () => ({
      models: [{ id: 'coding-best', call_point: 'coding-best', vision: 'unknown' }], providers: [], partial: [],
      routes: [{ provider_id: 'relay', upstream_model: 'claude-opus-5-6', call_point: 'coding-best' }],
      model_info: { 'claude-opus-5-6': { id: 'anthropic/claude-opus-5.6', name: 'Anthropic: Claude Opus 5.6', input_modalities: [], output_modalities: [], supported_parameters: [] } },
    }));
    const onNavigate = vi.fn();
    renderWithOmc(<ThemeProvider><CommandLauncher navGroups={navGroups} isGatewayReady onNavigate={onNavigate} onRefresh={vi.fn()} /></ThemeProvider>, { route: '/' });
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    const field = await screen.findByRole('combobox', { name: 'Search and commands' });
    fireEvent.change(field, { target: { value: 'opus 5.6' } });
    await waitFor(() => expect(screen.getAllByRole('option')[0].textContent).toBe('coding-bestAnthropic'));
    fireEvent.keyDown(field, { key: 'Enter' });
    expect(onNavigate).toHaveBeenCalledExactlyOnceWith('/model-square?model=coding-best');
  });

  it('answers to English names in any language, and hands focus back after a command that acts in place', async () => {
    window.localStorage.setItem('omc-lang', 'zh');
    installOmcApi();
    const onRefresh = vi.fn();
    renderWithOmc(<ThemeProvider><button type="button">before</button><CommandLauncher navGroups={navGroups} isGatewayReady onNavigate={vi.fn()} onRefresh={onRefresh} /></ThemeProvider>, { route: '/usage/events' });
    const before = screen.getByRole('button', { name: 'before' });
    act(() => before.focus());
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    const field = await screen.findByRole('combobox');
    fireEvent.change(field, { target: { value: 'request records' } });
    await waitFor(() => expect(screen.getAllByRole('option')[0].textContent).toContain('请求记录'));
    // It is the page already on screen, so there is nowhere to move on to.
    fireEvent.keyDown(field, { key: 'Enter' });
    await waitFor(() => expect(document.activeElement).toBe(before));

    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    const again = await screen.findByRole('combobox');
    fireEvent.change(again, { target: { value: 'refresh' } });
    fireEvent.keyDown(again, { key: 'Enter' });
    expect(onRefresh).toHaveBeenCalledOnce();
    await waitFor(() => expect(document.activeElement).toBe(before));
  });

  it('offers nothing that needs the gateway while CPA cannot be managed', async () => {
    installOmcApi();
    renderWithOmc(<ThemeProvider><CommandLauncher navGroups={navGroups} isGatewayReady={false} onNavigate={vi.fn()} onRefresh={vi.fn()} /></ThemeProvider>, { route: '/' });
    fireEvent.click(screen.getByTestId('command-open'));
    fireEvent.change(await screen.findByRole('combobox', { name: 'Search and commands' }), { target: { value: 'request-retry' } });
    expect(screen.queryByRole('option')).toBeNull();
    expect(screen.getByText('No matches')).toBeTruthy();
  });

  it('stays shut over a drawer, whose unsaved draft it could otherwise leave behind', async () => {
    installOmcApi();
    renderWithOmc(
      <ThemeProvider>
        <AppDrawer open widthKey="record" title="Record">draft</AppDrawer>
        <CommandLauncher navGroups={navGroups} isGatewayReady={false} onNavigate={vi.fn()} onRefresh={vi.fn()} />
      </ThemeProvider>,
      { route: '/' },
    );
    await waitFor(() => expect(document.querySelector('[data-slot="sheet-content"][data-open]')).toBeTruthy());
    fireEvent.keyDown(window, { key: 'k', ctrlKey: true });
    expect(screen.queryByTestId('command-palette')).toBeNull();
  });

  it('walks the rows that open something with J and K, and opens the focused one on Enter', () => {
    installOmcApi();
    const onOpen = vi.fn();
    renderWithOmc(
      <main>
        <input aria-label="Filter" />
        <DataTable
          rowKey="id"
          dataSource={[{ id: 'a' }, { id: 'b' }]}
          columns={[{ key: 'id', dataIndex: 'id', title: 'Id' }]}
          onRow={(row) => ({ onClick: () => onOpen(row.id) })}
        />
        <CommandLauncher navGroups={navGroups} isGatewayReady onNavigate={vi.fn()} onRefresh={vi.fn()} />
      </main>,
    );
    fireEvent.keyDown(screen.getByLabelText('Filter'), { key: 'j' });
    expect(document.activeElement).toBe(document.body);
    fireEvent.keyDown(document.body, { key: 'j' });
    fireEvent.keyDown(document.activeElement!, { key: 'j' });
    expect(document.activeElement?.getAttribute('data-record')).toBe('b');
    fireEvent.keyDown(document.activeElement!, { key: 'k' });
    fireEvent.keyDown(document.activeElement!, { key: 'Enter' });
    expect(onOpen).toHaveBeenCalledExactlyOnceWith('a');
  });
});

describe('AppDrawer', () => {
  beforeEach(() => { window.localStorage.setItem('omc-lang', 'en'); });

  it('resizes a trailing RTL drawer from its physical right edge and preserves other saved widths', async () => {
    window.localStorage.setItem('omc:pref:omc_drawer_widths', JSON.stringify({ price: 700, audit: 680 }));
    const omc = installOmcApi();
    renderWithOmc(<DirectionProvider direction="rtl"><AppDrawer open widthKey="price" title="Edit price">body</AppDrawer></DirectionProvider>);
    const edge = await screen.findByRole('separator', { name: 'Resize panel' });
    const popup = screen.getByRole('dialog', { name: 'Edit price' });
    expect(popup.getAttribute('data-side')).toBe('left');
    // jsdom measures no width, so Home first establishes the physical resize engine's upper bound.
    fireEvent.keyDown(edge, { key: 'Home' });
    await waitFor(() => expect(JSON.parse(window.localStorage.getItem('omc:pref:omc_drawer_widths')!)).toEqual({ price: 776, audit: 680 }));
    fireEvent.keyDown(edge, { key: 'ArrowLeft' });
    await waitFor(() => expect(JSON.parse(window.localStorage.getItem('omc:pref:omc_drawer_widths')!)).toEqual({ price: 752, audit: 680 }));
    expect(omc.preferenceWrites()).toHaveLength(0);
  });

  it('names its close control and lays the footer out as two slots', () => {
    installOmcApi();
    const onClose = vi.fn();
    renderWithOmc(
      <AppDrawer open widthKey="price" title="Edit price" onClose={onClose} footerStart="Applies to new requests" footer={<button type="button">Save</button>}>
        body
      </AppDrawer>,
    );
    expect(document.querySelector('.app-drawer-footer-start')?.textContent).toBe('Applies to new requests');
    expect(document.querySelector('.app-drawer-footer-actions button')?.textContent).toBe('Save');

    fireEvent.click(screen.getByRole('button', { name: 'Close' }));

    expect(onClose).toHaveBeenCalledTimes(1);
  });

  it('keeps showing what it showed while open as it closes, though the caller has cleared it', () => {
    installOmcApi();
    let select!: (record: string | null) => void;
    const Host = () => {
      const [record, setRecord] = React.useState<string | null>('request 42');
      select = setRecord;
      return (
        <AppDrawer open={record !== null} widthKey="record" title={record} footer={record && <button type="button">Copy {record}</button>}>
          {record && <p>Body of {record}</p>}
        </AppDrawer>
      );
    };
    renderWithOmc(<Host />);

    act(() => select(null));

    expect(screen.getByText('Body of request 42')).toBeTruthy();
    expect(document.querySelector('[data-slot="sheet-title"]')?.textContent).toBe('request 42');
    expect(document.querySelector('.app-drawer-footer-actions button')?.textContent).toBe('Copy request 42');
  });

  it('pages through its list from the keyboard, but not while something is being typed', () => {
    installOmcApi();
    const onStep = vi.fn();
    const Host = () => {
      const [record, setRecord] = React.useState('b');
      const pager = recordPager(['a', 'b', 'c'], record, setRecord)!;
      return (
        <AppDrawer open widthKey="record" title={`Record ${record}`} pager={{ ...pager, onStep: (direction) => { onStep(direction); pager.onStep(direction); } }}>
          <input aria-label="Note" />
        </AppDrawer>
      );
    };
    renderWithOmc(<Host />);
    const panel = document.querySelector<HTMLElement>('[data-slot="sheet-content"]')!;
    const title = () => document.querySelector('[data-slot="sheet-title"]')?.textContent;
    expect(screen.getByRole('group', { name: '2 of 3' })).toBeTruthy();

    fireEvent.keyDown(panel, { key: 'j' });
    expect(title()).toBe('Record c');
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Next' }).disabled).toBe(true);
    // Past the end there is nowhere to go, and a caller that guards a draft is not asked about one.
    onStep.mockClear();
    fireEvent.keyDown(panel, { key: 'j' });
    expect(onStep).not.toHaveBeenCalled();
    // The keys these drawers had before still page them.
    fireEvent.keyDown(panel, { key: '[' });
    fireEvent.keyDown(panel, { key: 'ArrowUp', altKey: true });
    expect(title()).toBe('Record a');

    fireEvent.keyDown(screen.getByLabelText('Note'), { key: 'j' });
    expect(title()).toBe('Record a');
    fireEvent.click(screen.getByRole('button', { name: 'Next' }));
    expect(title()).toBe('Record b');
  });

  it('returns focus to the record it last showed, not the one it was opened from', async () => {
    installOmcApi();
    const Host = () => {
      const [record, setRecord] = React.useState<string | null>(null);
      return (
        <main>
          {['a', 'b'].map((key) => <div key={key} {...recordProps(key, () => setRecord(key))}>{key}</div>)}
          <AppDrawer open={record !== null} widthKey="record" title={record} pager={recordPager(['a', 'b'], record, setRecord)} record={record ?? undefined} onClose={() => setRecord(null)} />
        </main>
      );
    };
    const { container } = renderWithOmc(<Host />);
    const row = container.querySelector<HTMLElement>('[data-record="a"]')!;
    act(() => row.focus());
    fireEvent.keyDown(row, { key: 'Enter' });
    fireEvent.click(await screen.findByRole('button', { name: 'Next' }));
    fireEvent.click(screen.getByRole('button', { name: 'Close' }));
    await waitFor(() => expect(document.activeElement?.getAttribute('data-record')).toBe('b'));
  });

  it('remembers a dragged width per panel within the window\'s bounds, and forgets it on a click', async () => {
    // jsdom's window is 1024px wide: a medium panel may grow until 248px of the page is left.
    window.localStorage.setItem('omc:pref:omc_drawer_widths', JSON.stringify({ audit: 700 }));
    const omc = installOmcApi();
    renderWithOmc(<AppDrawer open widthKey="price" title="Edit price">body</AppDrawer>);
    const edge = await screen.findByRole('separator', { name: 'Resize panel' });
    expect(edge.getAttribute('aria-valuemax')).toBe('776');
    expect(edge.getAttribute('aria-valuemin')).toBe('600');

    fireEvent.keyDown(edge, { key: 'Home' });
    await waitFor(() => expect(JSON.parse(window.localStorage.getItem('omc:pref:omc_drawer_widths')!)).toEqual({
      audit: 700,
      price: 776,
    }));
    expect(edge.getAttribute('aria-valuetext')).toBe('Panel width 776 pixels');

    // Enter is the keyboard's click on the edge.
    fireEvent.keyDown(edge, { key: 'Enter' });
    await waitFor(() => expect(JSON.parse(window.localStorage.getItem('omc:pref:omc_drawer_widths')!)).toEqual({ audit: 700 }));
    expect(omc.preferenceWrites()).toHaveLength(0);
  });
});

describe('Tag', () => {
  it('hides its decorative glyph from assistive technology', () => {
    const { container } = render(<Tag icon={<svg />}>Unsaved</Tag>);
    expect(container.querySelector('svg')?.parentElement?.getAttribute('aria-hidden')).toBe('true');
  });

  it('as a toggle reports the opposite of its pressed state', () => {
    const onChange = vi.fn();
    render(<ToggleTag checked={false} onChange={onChange}>Providers (12)</ToggleTag>);
    const toggle = screen.getByRole('button', { name: 'Providers (12)' });
    expect(toggle.getAttribute('aria-pressed')).toBe('false');

    fireEvent.click(toggle);

    expect(onChange.mock.calls).toEqual([[true]]);
  });

  it('as an effort spells the parameter and colours only a ranked level that reasons', () => {
    for (const [effort, label, hue] of [['max', 'Max', 'var(--effort-6)'], ['xhigh', 'xHigh', 'var(--effort-5)'], ['high', 'High', 'var(--effort-4)'], ['low', 'Low', 'var(--effort-2)'], ['none', 'None', ''], ['ultra', 'Ultra', '']]) {
      const { container, unmount } = render(<EffortTag effort={effort} />);
      const tag = container.querySelector<HTMLElement>('.effort-tag')!;
      expect(tag.textContent, effort).toBe(label);
      expect(tag.classList.contains('is-small'), effort).toBe(true);
      expect(tag.style.getPropertyValue('--effort-hue'), effort).toBe(hue);
      unmount();
    }
    expect(render(<EffortTag effort="" />).container.innerHTML).toBe('');
  });

  // On Windows Segoe UI, untrimmed labels sit visibly low inside chips and beside icons even when
  // macOS SF Pro looks centred. Shared primitives must wrap bare text across every child shape so
  // callers never have to remember `.glyph-label` by hand.
  it('wraps bare text in glyph-label across Tag, ToggleTag, Button, GlyphBadge, TabsTrigger and ToggleGroupItem', () => {
    const tagPlain = render(<Tag>WebSockets</Tag>);
    expect(tagPlain.container.querySelector('.glyph-label')?.textContent).toBe('WebSockets');
    tagPlain.unmount();

    const tagInlineIcon = render(<Tag><svg data-icon="proto" />{' '}Chat Completions</Tag>);
    expect(tagInlineIcon.container.querySelector('.glyph-label')?.textContent).toBe('Chat Completions');
    expect(tagInlineIcon.container.querySelector('[data-icon="proto"]')?.closest('.glyph-label')).toBeNull();
    tagInlineIcon.unmount();

    const toggleTag = render(<ToggleTag checked={false} onChange={() => {}}>Providers ({12})</ToggleTag>);
    const toggleLabels = toggleTag.container.querySelectorAll('.glyph-label');
    expect(toggleLabels).toHaveLength(1);
    expect(toggleLabels[0]?.textContent).toBe('Providers (12)');
    toggleTag.unmount();

    const buttonArray = render(
      <Button icon={<svg data-icon="filter" />}>
        More filters
        <span data-count="1">2</span>
      </Button>,
    );
    expect(buttonArray.container.querySelector('.glyph-label')?.textContent).toBe('More filters');
    buttonArray.unmount();

    const buttonContiguous = render(<Button>{['v', 2, '.0']}</Button>);
    const buttonLabels = buttonContiguous.container.querySelectorAll('.glyph-label');
    expect(buttonLabels).toHaveLength(1);
    expect(buttonLabels[0]?.textContent).toBe('v2.0');
    buttonContiguous.unmount();

    const badge = render(<GlyphBadge glyph={<svg data-icon="tier" />} label="1 tier" isStatic>{1}</GlyphBadge>);
    expect(badge.container.querySelector('.glyph-label')?.textContent).toBe('1');
    badge.unmount();

    const tabs = render(
      <Tabs value="a">
        <TabsList>
          <TabsTrigger value="a">Models</TabsTrigger>
        </TabsList>
      </Tabs>,
    );
    expect(tabs.container.querySelector('.glyph-label')?.textContent).toBe('Models');
    tabs.unmount();

    const toggles = render(
      <ToggleGroup value={['a']}>
        <ToggleGroupItem value="a">Tokens</ToggleGroupItem>
      </ToggleGroup>,
    );
    expect(toggles.container.querySelector('.glyph-label')?.textContent).toBe('Tokens');
    toggles.unmount();

    const panelSingle = render(<PanelTitle icon={<svg data-icon="sys" />}>Versions &amp; updates</PanelTitle>);
    expect(panelSingle.container.querySelector('.panel-title')?.classList.contains('is-wrapping')).toBe(false);
    expect(panelSingle.container.querySelector('.panel-title-icon')?.classList.contains('glyph-lead')).toBe(false);
    expect(panelSingle.container.querySelector('.panel-title-text')?.classList.contains('is-clipped')).toBe(true);
    panelSingle.unmount();

    const panelWrapped = render(<PanelTitle wrap icon={<svg data-icon="sys" />}>Component health</PanelTitle>);
    expect(panelWrapped.container.querySelector('.panel-title')?.classList.contains('is-wrapping')).toBe(true);
    expect(panelWrapped.container.querySelector('.panel-title-icon')?.classList.contains('glyph-lead')).toBe(true);
    expect(panelWrapped.container.querySelector('.panel-title-text')?.classList.contains('glyph-label')).toBe(true);
    expect(panelWrapped.container.querySelector('.panel-title-text')?.classList.contains('is-clipped')).toBe(false);
    panelWrapped.unmount();
  });
});

describe('HeaderAction', () => {
  // A header action's label can arrive as a fragment - the star count spreads a mark and a number
  // through `<>` - and a folded label clips at its zero-width track, so each part has to be wrapped
  // where a word sits beside a glyph and given the descender room back.
  it('wraps the text of a fragment label and gives a folded one its descender room', () => {
    const { container, unmount } = render(
      <HeaderAction label="Open project on GitHub" tooltip={false} icon={<svg data-icon="mark" />}>
        <>
          <svg data-icon="star" />
          {'1,234'}
        </>
      </HeaderAction>,
    );
    const [wrapped] = container.querySelectorAll<HTMLElement>('.glyph-label');
    expect(wrapped?.textContent).toBe('1,234');
    expect(container.querySelector('[data-icon="star"]')?.closest('.glyph-label')).toBeNull();
    expect(wrapped?.classList.contains('is-clipped')).toBe(false);
    unmount();

    const folded = render(
      <HeaderAction label="Open project on GitHub" tooltip={false} isLabelFolded icon={<svg data-icon="mark" />}>
        {'1,234'}
      </HeaderAction>,
    );
    expect(folded.container.querySelector<HTMLElement>('.glyph-label')?.classList.contains('is-clipped')).toBe(true);
  });
});

describe('FilterDisclosure', () => {
  // The trigger shares the search's row with the toolbar's glyph tools, so its width must not follow
  // the locale: a worded trigger took up to 104px of a 320px row away from the search field.
  it('folds phone filters behind a named glyph and summarises the selection only while folded', () => {
    const matchMedia = vi.spyOn(window, 'matchMedia').mockImplementation((query: string) => ({
      matches: query.includes('max-width: 640px'),
      media: query,
      onchange: null,
      addEventListener: () => undefined,
      removeEventListener: () => undefined,
      addListener: () => undefined,
      removeListener: () => undefined,
      dispatchEvent: () => false,
    } as MediaQueryList));
    try {
      renderWithOmc(
        <FilterDisclosure
          activeLabel={['Official', false]}
          clear={<ClearFiltersButton label="Clear filters" onClick={() => undefined} />}
        >
          <Input aria-label="Source" />
        </FilterDisclosure>,
      );
      const trigger = screen.getByRole('button', { name: 'Filters' });
      expect(trigger.textContent).toBe('');
      expect(trigger.getAttribute('aria-expanded')).toBe('false');
      expect(trigger.getAttribute('data-variant')).toBe('secondary');
      expect(screen.getByText('Official')).toBeTruthy();

      fireEvent.click(trigger);
      expect(trigger.getAttribute('aria-expanded')).toBe('true');
      expect(trigger.getAttribute('data-variant')).toBe('active');
      expect(screen.getByRole('textbox', { name: 'Source' })).toBeTruthy();
      expect(screen.queryByText('Official')).toBeNull();
      expect(screen.getByRole('button', { name: 'Clear filters' }).closest('.phone-filter-content')).not.toBeNull();

      fireEvent.click(trigger);
      expect(trigger.getAttribute('aria-expanded')).toBe('false');
      expect(screen.getByRole('button', { name: 'Clear filters' }).closest('.phone-filter-summary')).not.toBeNull();
    } finally {
      matchMedia.mockRestore();
    }
  });
});

describe('ConfirmAction', () => {
  it('fixes the cancel label, names the confirming button and colours a destructive one', () => {
    const onConfirm = vi.fn();
    render(
      <I18nProvider>
        <ConfirmAction open title="Delete this key?" confirmLabel="Delete" isDanger onConfirm={onConfirm}>
          <button type="button">Remove</button>
        </ConfirmAction>
      </I18nProvider>,
    );
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeTruthy();
    const confirm = screen.getByRole('button', { name: 'Delete' });
    expect(confirm.hasAttribute('data-danger')).toBe(true);

    fireEvent.click(confirm);

    expect(onConfirm).toHaveBeenCalledTimes(1);
  });

  it("puts the trigger's tooltip away while the confirmation is open", async () => {
    render(
      <I18nProvider>
        <ConfirmAction title="Delete this key?" confirmLabel="Delete" tooltip="Delete key">
          <button type="button">Remove</button>
        </ConfirmAction>
      </I18nProvider>,
    );
    const trigger = screen.getByRole('button', { name: 'Remove' });
    fireEvent.pointerMove(trigger, { pointerType: 'mouse' });
    await waitFor(() => expect(screen.getByRole('tooltip').textContent).toBe('Delete key'));

    fireEvent.click(trigger);

    await screen.findByRole('button', { name: 'Cancel' });
    // jsdom never ends a motion, so a tooltip on its way out keeps its node in the leave state.
    await waitFor(() => {
      const tooltip = screen.queryByRole('tooltip');
      expect(!tooltip || tooltip.hasAttribute('data-ending-style')).toBe(true);
    });
  });
});

describe('SelectionBar', () => {
  it('leads with the way out, announces the count, and keeps the actions at the trailing edge', () => {
    const onClear = vi.fn();
    const { container } = render(
      <SelectionBar label="Selection" summary="3 selected" note="2 on other pages" onClear={onClear} clearLabel="Clear selection">
        <button type="button">Delete</button>
      </SelectionBar>,
    );
    expect(screen.getByRole('status').textContent).toBe('3 selected');
    expect(container.querySelector('.selection-bar-start')?.firstElementChild?.getAttribute('aria-label')).toBe('Clear selection');
    expect(container.querySelector('.selection-bar-note')?.textContent).toBe('2 on other pages');
    expect(container.querySelector('.selection-bar-actions button')?.textContent).toBe('Delete');

    fireEvent.click(screen.getByRole('button', { name: 'Clear selection' }));
    expect(onClear).toHaveBeenCalledTimes(1);
  });
});

describe('NumberInput', () => {
  /** Dispatches one notch over the field; a prevented wheel is one the field took for itself. */
  const wheelOver = (input: HTMLElement, deltaY: number) =>
    input.dispatchEvent(new WheelEvent('wheel', { deltaY, bubbles: true, cancelable: true }));

  it('steps the field only once the caret is in it, so a wheel crossing it still scrolls', () => {
    const onChange = vi.fn();
    render(<NumberInput value={2} onChange={onChange} />);
    const input = screen.getByRole('spinbutton');

    // A wheel that only crosses the field belongs to the page: the value holds, the caret stays out,
    // and the event is left uncancelled so the scroll it was meant for still happens.
    expect(wheelOver(input, -100)).toBe(true);
    expect(onChange).not.toHaveBeenCalled();
    expect(document.activeElement).not.toBe(input);

    act(() => input.focus());

    // Holding the caret, the field takes the notch as its own step.
    expect(wheelOver(input, -100)).toBe(false);
    expect(onChange.mock.calls).toEqual([[3]]);
  });

  it('leaves the wheel to the page when it is disabled', () => {
    const onChange = vi.fn();
    render(<NumberInput value={2} onChange={onChange} disabled />);
    const input = screen.getByRole('spinbutton');

    expect(wheelOver(input, -100)).toBe(true);
    expect(onChange).not.toHaveBeenCalled();
  });

  it('forwards object and callback refs directly to the underlying spinbutton input', () => {
    const objectRef = React.createRef<HTMLInputElement>();
    const { unmount } = render(<NumberInput ref={objectRef} value={7} />);
    const spinbutton = screen.getByRole('spinbutton');
    expect(objectRef.current).toBe(spinbutton);

    act(() => objectRef.current?.focus());
    expect(document.activeElement).toBe(spinbutton);
    unmount();

    const seen: Array<HTMLInputElement | null> = [];
    const cleanedUp = vi.fn();
    const stringView = render(
      <NumberInput<string>
        stringMode
        value="1.25"
        onChange={() => undefined}
        ref={(node) => {
          seen.push(node);
          return cleanedUp;
        }}
      />,
    );
    expect(seen).toEqual([screen.getByRole('spinbutton')]);
    stringView.unmount();
    expect(cleanedUp).toHaveBeenCalledTimes(1);
  });
});

describe('Meter', () => {
  it('draws the share, clamps a reading outside the range and names itself only when labelled', () => {
    const { container, rerender } = render(<Meter value={3} max={12} label="3 of 12 excluded" />);
    const meter = screen.getByRole('meter', { name: '3 of 12 excluded' });
    expect(meter.getAttribute('aria-valuenow')).toBe('3');
    expect((container.querySelector('.meter-fill') as HTMLElement).style.width).toBe('25%');

    rerender(<Meter value={140} color="var(--danger)" size="thick" />);

    const hidden = container.querySelector('.meter.is-thick') as HTMLElement;
    expect(hidden.getAttribute('aria-hidden')).toBe('true');
    expect(hidden.getAttribute('role')).toBeNull();
    expect((container.querySelector('.meter-fill') as HTMLElement).style.width).toBe('100%');
  });

  it('draws an empty track for a range with nothing in it', () => {
    const { container } = render(<Meter value={0} max={0} label="0 of 0" />);
    expect((container.querySelector('.meter-fill') as HTMLElement).style.width).toBe('0%');
  });
});

describe('Pager', () => {

  it('renders nothing when the list fits on one page', () => {
    const { container } = render(<Pager page={1} pageSize={20} total={20} onChange={() => undefined} />);
    expect(container.querySelector('.pager')).toBeNull();
  });

  it('reports the page chosen and offers no page-size menu', () => {
    const onChange = vi.fn();
    const { container } = render(<Pager page={1} pageSize={20} total={48} onChange={onChange} />);
    expect(container.querySelector('select')).toBeNull();

    fireEvent.click(container.querySelector('[data-page="2"]') as HTMLElement);

    expect(onChange).toHaveBeenCalledWith(2, 20);
  });

  it('steps through pages without a field to type in', () => {
    const { container } = render(<Pager variant="stepped" page={2} pageSize={10} total={48} onChange={() => undefined} />);
    expect(container.querySelector('[data-variant="stepped"]')).toBeTruthy();
    expect(container.querySelector('input')).toBeNull();
  });

  it('updates disabled/current states and preserves focus rings and non-overlapping touch hit areas across modes', () => {
    const onChange = vi.fn();
    const { container, rerender } = render(<Pager page={1} pageSize={10} total={48} onChange={onChange} />);
    const nav = container.querySelector<HTMLElement>('[data-slot="pager"]')!;
    expect(nav.className).toContain('gap-1');
    expect(nav.className).toContain('[@media(pointer:coarse)]:gap-2');

    const prevButton = container.querySelector<HTMLButtonElement>('button[aria-label="Previous page"]')!;
    const nextButton = container.querySelector<HTMLButtonElement>('button[aria-label="Next page"]')!;
    expect(prevButton.disabled).toBe(true);
    expect(nextButton.disabled).toBe(false);
    expect(container.querySelector('[data-page="1"]')?.getAttribute('aria-current')).toBe('page');

    fireEvent.click(nextButton);
    expect(onChange).toHaveBeenCalledWith(2, 10);

    rerender(<Pager page={2} pageSize={10} total={48} onChange={onChange} />);
    expect(container.querySelector<HTMLButtonElement>('button[aria-label="Previous page"]')!.disabled).toBe(false);
    expect(container.querySelector('[data-page="2"]')?.getAttribute('aria-current')).toBe('page');

    const numberedButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('button'));
    expect(numberedButtons.length).toBeGreaterThanOrEqual(5);
    for (const button of numberedButtons) {
      expect(button.className).toContain('shadow-control');
      expect(button.className).toContain('focus-visible:outline-hidden');
      expect(button.className).toContain('focus-visible:shadow-focus');
      expect(button.className).toContain('[@media(pointer:coarse)]:before:-inset-1');
      expect(button.className).not.toContain('[@media(pointer:coarse)]:before:-inset-1.5');
      expect(button.className).not.toContain('[@media(pointer:coarse)]:size-9');
      expect(button.className).not.toContain('[@media(pointer:coarse)]:min-h-9');
      expect(button.className).not.toContain('[@media(pointer:coarse)]:min-w-9');
    }

    rerender(<Pager variant="stepped" page={2} pageSize={10} total={48} onChange={onChange} />);
    const steppedButtons = Array.from(container.querySelectorAll<HTMLButtonElement>('button'));
    expect(steppedButtons).toHaveLength(2);
    for (const button of steppedButtons) {
      expect(button.className).toContain('focus-visible:shadow-focus');
      expect(button.className).toContain('[@media(pointer:coarse)]:before:-inset-1');
    }
    fireEvent.click(steppedButtons[0]);
    expect(onChange).toHaveBeenCalledWith(1, 10);
  });
});

describe('Tooltip', () => {
  it('evaluates a reading only on intent and keeps the focused trigger and its draft through the popup lifecycle', async () => {
    const reading = vi.fn(() => 'Current reading');
    const { rerender } = render(<Tooltip title={reading} open={false}><input aria-label="Draft" defaultValue="initial" aria-describedby="field-hint" /></Tooltip>);
    const trigger = screen.getByRole('textbox', { name: 'Draft' });
    fireEvent.change(trigger, { target: { value: 'unfinished draft' } });
    trigger.focus();
    expect(reading).not.toHaveBeenCalled();

    rerender(<Tooltip title={reading} open><input aria-label="Draft" defaultValue="initial" aria-describedby="field-hint" /></Tooltip>);
    await waitFor(() => expect(screen.getByRole('tooltip').textContent).toBe('Current reading'));
    expect(screen.getByRole('textbox', { name: 'Draft' })).toBe(trigger);
    expect(document.activeElement).toBe(trigger);
    expect(trigger.getAttribute('aria-describedby')?.split(' ')).toContain('field-hint');
    expect((trigger as HTMLInputElement).value).toBe('unfinished draft');

    rerender(<Tooltip title={reading} open={false}><input aria-label="Draft" defaultValue="initial" aria-describedby="field-hint" /></Tooltip>);
    expect(screen.getByRole('textbox', { name: 'Draft' })).toBe(trigger);
    expect(document.activeElement).toBe(trigger);
    expect(trigger.getAttribute('aria-describedby')).toBe('field-hint');
  });

  it('lets the pointer enter the open hint, select its text, and dismiss it with Escape', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    try {
      resetHintWarmup();
      renderWithOmc(
        <Tooltip title="Exact: 1,234,567 tokens">
          <button type="button" aria-label="Token count">1.2M</button>
        </Tooltip>,
      );
      const trigger = screen.getByRole('button', { name: 'Token count' });
      fireEvent.pointerMove(trigger, { pointerType: 'mouse' });
      await act(async () => { await vi.advanceTimersByTimeAsync(350); });
      const popup = screen.getByRole('tooltip');
      expect(popup.className).not.toContain('pointer-events-none');

      // The pointer leaves the trigger and reaches the popup inside the exit grace.
      fireEvent.pointerLeave(trigger, { pointerType: 'mouse' });
      fireEvent.pointerEnter(popup, { pointerType: 'mouse' });
      await act(async () => { await vi.advanceTimersByTimeAsync(2000); });
      expect(screen.getByRole('tooltip')).toBe(popup);

      // A press inside selects the hint's text instead of dismissing it.
      fireEvent.pointerDown(popup, { pointerType: 'mouse' });
      expect(screen.getByRole('tooltip')).toBe(popup);

      // Escape dismisses it without moving the pointer.
      fireEvent.keyDown(document, { key: 'Escape' });
      await act(async () => { await vi.advanceTimersByTimeAsync(0); });
      expect(screen.queryByRole('tooltip')).toBeNull();
    } finally {
      resetHintWarmup();
      vi.useRealTimers();
    }
  });

  it('opens a tap-readable or delegated data-tip on mobile touch and reliably closes on outside tap, repeat tap, or scroll', async () => {
    const { ChartContainer, ChartTooltipContent } = await import('../src/shared/components/ui/chart');
    const { DelegatedTooltipLayer } = await import('../src/shared/components/ui/tooltip');

    render(
      <div>
        <DelegatedTooltipLayer />
        <span data-testid="tip-badge" data-tip="Exact: 1,234,567 tokens">1.2M</span>
        <div data-testid="outside">Outside area</div>
        <ChartContainer config={{ val: { label: 'Tokens', color: '#00a2fb' } }} responsive={false} data-testid="mobile-chart">
          <ChartTooltipContent active label="12:00" payload={[{ name: 'val', dataKey: 'val', value: 4200, payload: { t: 1 } }]} />
        </ChartContainer>
      </div>,
    );

    const badge = screen.getByTestId('tip-badge');
    const outside = screen.getByTestId('outside');
    const chart = screen.getByTestId('mobile-chart');

    // 1. Mobile tap on non-interactive data-tip opens it, outside tap closes it immediately.
    fireEvent.pointerDown(badge, { pointerType: 'touch', clientX: 20, clientY: 20 });
    fireEvent.pointerUp(badge, { pointerType: 'touch', clientX: 20, clientY: 20 });
    await waitFor(() => expect(screen.getByText('Exact: 1,234,567 tokens')).toBeTruthy());

    fireEvent.pointerDown(outside, { pointerType: 'touch', clientX: 200, clientY: 200 });
    await waitFor(() => expect(screen.queryByText('Exact: 1,234,567 tokens')).toBeNull());

    // 2. ChartTooltipContent on mobile touch: visible on tap, closes on outside tap and on scroll.
    fireEvent.pointerDown(chart, { pointerType: 'touch', clientX: 50, clientY: 50 });
    fireEvent.pointerUp(chart, { pointerType: 'touch', clientX: 50, clientY: 50 });
    expect(chart.querySelector('[data-slot="chart-tooltip"]')).not.toBeNull();

    // Repeat tap on same active point toggles chart tooltip off!
    fireEvent.pointerDown(chart, { pointerType: 'touch', clientX: 50, clientY: 50 });
    fireEvent.pointerUp(chart, { pointerType: 'touch', clientX: 50, clientY: 50 });
    expect(chart.querySelector('[data-slot="chart-tooltip"]')).toBeNull();

    // Tap again to open, then scroll page -> closes immediately!
    fireEvent.pointerDown(chart, { pointerType: 'touch', clientX: 60, clientY: 50 });
    fireEvent.pointerUp(chart, { pointerType: 'touch', clientX: 60, clientY: 50 });
    expect(chart.querySelector('[data-slot="chart-tooltip"]')).not.toBeNull();

    fireEvent.scroll(document);
    expect(chart.querySelector('[data-slot="chart-tooltip"]')).toBeNull();
  });

  it('dismisses a chart readout with Escape without moving the pointer', async () => {
    const { ChartContainer, ChartTooltipContent } = await import('../src/shared/components/ui/chart');
    render(
      <ChartContainer config={{ val: { label: 'Tokens', color: '#00a2fb' } }} responsive={false} data-testid="escape-chart">
        <ChartTooltipContent active label="12:00" payload={[{ name: 'val', dataKey: 'val', value: 4200, payload: { t: 1 } }]} />
      </ChartContainer>,
    );
    const chart = screen.getByTestId('escape-chart');
    expect(chart.querySelector('[data-slot="chart-tooltip"]')).not.toBeNull();

    fireEvent.keyDown(document, { key: 'Escape' });
    await waitFor(() => expect(chart.querySelector('[data-slot="chart-tooltip"]')).toBeNull());
  });

  it('shares the root TooltipProvider warmup group across adjacent controls and honors overrides and intent guards', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    try {
      let setFixtureState!: React.Dispatch<
        React.SetStateAction<{ echoTitle: string; mountDisabledRoot: boolean }>
      >;
      function TooltipGroupFixture() {
        const [state, update] = React.useState({ echoTitle: 'Save draft', mountDisabledRoot: false });
        setFixtureState = update;
        return (
          <div>
            <Tooltip title="Edit provider">
              <button type="button" aria-label="Edit provider">E</button>
            </Tooltip>
            <Tooltip title="Delete provider">
              <button type="button" aria-label="Delete provider">D</button>
            </Tooltip>
            <Tooltip title="Copy key">
              <button type="button" aria-label="Copy key">C</button>
            </Tooltip>
            <Tooltip title="Custom delayed" mouseEnterDelay={120}>
              <button type="button" aria-label="Custom delayed">M</button>
            </Tooltip>
            <Tooltip title={state.echoTitle}>
              <button type="button">Save</button>
            </Tooltip>
            <Tooltip title="Expanded menu">
              <button type="button" aria-expanded="true">Menu</button>
            </Tooltip>
            {state.mountDisabledRoot ? (
              <TooltipRoot open disabled>
                <TooltipTrigger render={<button type="button" aria-label="Disabled root">X</button>} />
                <TooltipContent>Hidden disabled tooltip</TooltipContent>
              </TooltipRoot>
            ) : null}
          </div>
        );
      }
      const view = renderWithOmc(<TooltipGroupFixture />);
      try {
        const editBtn = screen.getByRole('button', { name: 'Edit provider' });
        const deleteBtn = screen.getByRole('button', { name: 'Delete provider' });
        const copyBtn = screen.getByRole('button', { name: 'Copy key' });
        const customBtn = screen.getByRole('button', { name: 'Custom delayed' });
        const echoBtn = screen.getByRole('button', { name: 'Save' });
        const expandedBtn = screen.getByRole('button', { name: 'Menu' });

        // Cold hover waits the root provider's 350ms delay.
        fireEvent.pointerMove(editBtn, { pointerType: 'mouse' });
        await act(async () => { await vi.advanceTimersByTimeAsync(349); });
        expect(screen.queryByRole('tooltip')).toBeNull();
        await act(async () => { await vi.advanceTimersByTimeAsync(1); });
        expect(screen.getByRole('tooltip').textContent).toBe('Edit provider');

        // A disabled controlled TooltipRoot must not register or close an already-open sibling tooltip.
        await act(async () => {
          setFixtureState((prev) => ({ ...prev, mountDisabledRoot: true }));
        });
        expect(screen.getByRole('tooltip').textContent).toBe('Edit provider');

        // Stationary pointerenter while warm must NOT open; moving onto an adjacent control opens in 0ms.
        fireEvent.pointerLeave(editBtn, { pointerType: 'mouse' });
        await act(async () => { await vi.advanceTimersByTimeAsync(TOOLTIP_HOVER_GRACE_MS); });
        fireEvent.pointerEnter(deleteBtn, { pointerType: 'mouse' });
        expect(screen.queryByRole('tooltip')).toBeNull();
        fireEvent.pointerMove(deleteBtn, { pointerType: 'mouse' });
        expect(screen.getByRole('tooltip').textContent).toBe('Delete provider');

        // Leaving and waiting past the 400ms warmup timeout cools the group back to 350ms.
        fireEvent.pointerLeave(deleteBtn, { pointerType: 'mouse' });
        await act(async () => { await vi.advanceTimersByTimeAsync(TOOLTIP_HOVER_GRACE_MS); });
        expect(screen.queryByRole('tooltip')).toBeNull();
        await act(async () => { await vi.advanceTimersByTimeAsync(400); });

        // Changing title to match the trigger's visible text mid-wait blocks opening on expiry.
        fireEvent.pointerMove(echoBtn, { pointerType: 'mouse' });
        await act(async () => { await vi.advanceTimersByTimeAsync(100); });
        await act(async () => {
          setFixtureState((prev) => ({ ...prev, echoTitle: 'Save' }));
        });
        await act(async () => { await vi.advanceTimersByTimeAsync(300); });
        expect(screen.queryByRole('tooltip')).toBeNull();
        fireEvent.pointerLeave(echoBtn, { pointerType: 'mouse' });

        fireEvent.pointerMove(copyBtn, { pointerType: 'mouse' });
        await act(async () => { await vi.advanceTimersByTimeAsync(349); });
        expect(screen.queryByRole('tooltip')).toBeNull();
        await act(async () => { await vi.advanceTimersByTimeAsync(1); });
        expect(screen.getByRole('tooltip').textContent).toBe('Copy key');
        fireEvent.pointerLeave(copyBtn, { pointerType: 'mouse' });
        await act(async () => { await vi.advanceTimersByTimeAsync(TOOLTIP_HOVER_GRACE_MS); });

        // Explicit mouseEnterDelay override still applies even while the group is warm.
        fireEvent.pointerMove(customBtn, { pointerType: 'mouse' });
        await act(async () => { await vi.advanceTimersByTimeAsync(119); });
        expect(screen.queryByRole('tooltip')).toBeNull();
        await act(async () => { await vi.advanceTimersByTimeAsync(1); });
        expect(screen.getByRole('tooltip').textContent).toBe('Custom delayed');
        fireEvent.pointerLeave(customBtn, { pointerType: 'mouse' });
        await act(async () => { await vi.advanceTimersByTimeAsync(TOOLTIP_HOVER_GRACE_MS); });

        // Echo and open-popup guards keep redundant hints quiet even while warm.
        fireEvent.pointerMove(echoBtn, { pointerType: 'mouse' });
        fireEvent.pointerMove(expandedBtn, { pointerType: 'mouse' });
        await act(async () => { await vi.advanceTimersByTimeAsync(500); });
        expect(screen.queryByRole('tooltip')).toBeNull();
      } finally {
        view.unmount();
      }
    } finally {
      resetHintWarmup();
      vi.useRealTimers();
    }
  });

  it('keeps an interactive dialog tooltip open while crossing intervening Tooltip and data-tip siblings toward it, yet opens a sibling when the pointer stops there', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    const mockRect = (el: HTMLElement, left: number, top: number, width: number, height: number) => {
      const rect = {
        left,
        top,
        width,
        height,
        right: left + width,
        bottom: top + height,
        x: left,
        y: top,
        toJSON: () => ({}),
      } as DOMRect;
      vi.spyOn(el, 'getBoundingClientRect').mockReturnValue(rect);
    };
    try {
      resetHintWarmup();
      const onRefresh = vi.fn();
      const view = renderWithOmc(
        <div>
          <span data-testid="row-icon" data-tip="Change icon">Icon</span>
          <Tooltip title="DeepSeek off-peak-price period">
            <span data-testid="price-marker" tabIndex={0}>Leaf</span>
          </Tooltip>
          <Tooltip
            isInteractive
            overlay={(
              <div>
                <div>DeepSeek balance</div>
                <Tooltip title="Check balance">
                  <button type="button" aria-label="Check balance" onClick={onRefresh}>Refresh</button>
                </Tooltip>
              </div>
            )}
          >
            <button type="button" aria-label="DeepSeek balance" data-testid="balance-trigger">¥13.04</button>
          </Tooltip>
        </div>,
      );
      try {
        const balanceTrigger = screen.getByTestId('balance-trigger');
        const priceMarker = screen.getByTestId('price-marker');
        const rowIcon = screen.getByTestId('row-icon');
        mockRect(balanceTrigger, 120, 255, 66, 20);
        mockRect(priceMarker, 182, 233, 20, 20);
        mockRect(rowIcon, 72, 237, 36, 36);

        // Open the interactive balance dialog via hover.
        fireEvent.pointerMove(balanceTrigger, { pointerType: 'mouse', clientX: 160, clientY: 260 });
        await act(async () => { await vi.advanceTimersByTimeAsync(350); });
        const dialog = screen.getByRole('dialog', { name: 'DeepSeek balance' });
        mockRect(dialog, 40, 42, 288, 207);
        dialog.dataset.side = 'top';
        if (dialog.parentElement) dialog.parentElement.style.opacity = '';

        // 1. Slow diagonal transit (260ms > TOOLTIP_HOVER_GRACE_MS) crossing BOTH a sibling Tooltip
        //    and a delegated [data-tip] element inside the corridor must NEVER close the dialog.
        fireEvent.pointerLeave(balanceTrigger, { pointerType: 'mouse', clientX: 188, clientY: 254 });
        fireEvent.pointerMove(priceMarker, { pointerType: 'mouse', clientX: 192, clientY: 253 });
        await act(async () => { await vi.advanceTimersByTimeAsync(110); });
        expect(screen.getByRole('dialog', { name: 'DeepSeek balance' })).toBe(dialog);
        expect(screen.queryByRole('tooltip')).toBeNull();

        fireEvent.pointerLeave(priceMarker, { pointerType: 'mouse', clientX: 100, clientY: 252 });
        fireEvent.pointerMove(rowIcon, { pointerType: 'mouse', clientX: 100, clientY: 252 });
        await act(async () => { await vi.advanceTimersByTimeAsync(110); });
        expect(screen.getByRole('dialog', { name: 'DeepSeek balance' })).toBe(dialog);
        expect(screen.queryByRole('tooltip')).toBeNull();

        fireEvent.pointerMove(document.body, { pointerType: 'mouse', clientX: 220, clientY: 250 });
        await act(async () => { await vi.advanceTimersByTimeAsync(40); });
        expect(screen.getByRole('dialog', { name: 'DeepSeek balance' })).toBe(dialog);

        // Land inside the dialog and verify hovering its nested ToolButton tooltip keeps the dialog open.
        fireEvent.pointerEnter(dialog, { pointerType: 'mouse', clientX: 240, clientY: 230 });
        const refreshButton = within(dialog).getByRole('button', { name: 'Check balance' });
        fireEvent.pointerMove(refreshButton, { pointerType: 'mouse', clientX: 300, clientY: 225 });
        await act(async () => { await vi.advanceTimersByTimeAsync(500); });
        const nestedTip = screen.getByRole('tooltip');
        expect(nestedTip.textContent).toBe('Check balance');
        fireEvent.pointerLeave(dialog, { pointerType: 'mouse', relatedTarget: nestedTip, clientX: 300, clientY: 195 });
        fireEvent.pointerEnter(nestedTip, { pointerType: 'mouse', clientX: 300, clientY: 195 });
        await act(async () => { await vi.advanceTimersByTimeAsync(500); });
        expect(screen.getByRole('dialog', { name: 'DeepSeek balance' })).toBe(dialog);
        fireEvent.pointerLeave(nestedTip, { pointerType: 'mouse', relatedTarget: dialog, clientX: 300, clientY: 225 });
        fireEvent.pointerEnter(dialog, { pointerType: 'mouse', clientX: 300, clientY: 225 });
        fireEvent.click(refreshButton);
        expect(onRefresh).toHaveBeenCalledTimes(1);

        // 2. Re-open and leave onto priceMarker, then STOP there: dialog closes after exit grace and
        //    priceMarker opens cleanly without deadlocking.
        fireEvent.pointerLeave(dialog, { pointerType: 'mouse', clientX: 380, clientY: 320 });
        await act(async () => { await vi.advanceTimersByTimeAsync(TOOLTIP_HOVER_GRACE_MS); });
        expect(screen.queryByRole('dialog')).toBeNull();

        fireEvent.pointerMove(balanceTrigger, { pointerType: 'mouse', clientX: 160, clientY: 260 });
        await act(async () => { await vi.advanceTimersByTimeAsync(350); });
        const reopened = screen.getByRole('dialog', { name: 'DeepSeek balance' });
        mockRect(reopened, 40, 42, 288, 207);
        reopened.dataset.side = 'top';
        if (reopened.parentElement) reopened.parentElement.style.opacity = '';

        fireEvent.pointerLeave(balanceTrigger, { pointerType: 'mouse', clientX: 192, clientY: 253 });
        fireEvent.pointerMove(priceMarker, { pointerType: 'mouse', clientX: 192, clientY: 253 });
        // Still open right after touching the sibling (no 0ms hijack).
        expect(screen.getByRole('dialog', { name: 'DeepSeek balance' })).toBe(reopened);

        // Once the pointer stops on priceMarker, the dialog closes and the sibling opens smoothly.
        await act(async () => { await vi.advanceTimersByTimeAsync(TOOLTIP_PROTECTED_SWITCH_MS); });
        expect(screen.queryByRole('dialog')).toBeNull();
        expect(screen.getByRole('tooltip').textContent).toBe('DeepSeek off-peak-price period');

        // 3. Re-open and stop on the delegated [data-tip] sibling (mounted via Toaster -> DelegatedTooltipLayer):
        //    the dialog stays up on initial entry, then hands over cleanly once the pointer pauses there.
        fireEvent.pointerLeave(priceMarker, { pointerType: 'mouse', clientX: 380, clientY: 320 });
        await act(async () => { await vi.advanceTimersByTimeAsync(TOOLTIP_HOVER_GRACE_MS + 450); });
        fireEvent.pointerMove(balanceTrigger, { pointerType: 'mouse', clientX: 160, clientY: 260 });
        await act(async () => { await vi.advanceTimersByTimeAsync(350); });
        const thirdDialog = screen.getByRole('dialog', { name: 'DeepSeek balance' });
        mockRect(thirdDialog, 40, 42, 288, 207);
        thirdDialog.dataset.side = 'top';
        if (thirdDialog.parentElement) thirdDialog.parentElement.style.opacity = '';

        fireEvent.pointerLeave(balanceTrigger, { pointerType: 'mouse', clientX: 98, clientY: 253 });
        fireEvent.pointerMove(rowIcon, { pointerType: 'mouse', clientX: 98, clientY: 253 });
        expect(screen.getByRole('dialog', { name: 'DeepSeek balance' })).toBe(thirdDialog);
        await act(async () => { await vi.advanceTimersByTimeAsync(TOOLTIP_PROTECTED_SWITCH_MS); });
        expect(screen.queryByRole('dialog')).toBeNull();
        const delegatedTip = screen.getByText('Change icon');
        expect(delegatedTip.getAttribute('data-slot')).toBe('tooltip');
        expect(rowIcon.getAttribute('aria-describedby')).toBe(delegatedTip.id);

        // 4. Pressing Escape while a deferred sibling handoff (React Tooltip or delegated [data-tip])
        //    is pending closes the dialog and cancels the pending sibling open cleanly.
        fireEvent.pointerMove(document.body, { pointerType: 'mouse', clientX: 380, clientY: 320 });
        await act(async () => { await vi.advanceTimersByTimeAsync(TOOLTIP_HOVER_GRACE_MS + 450); });
        fireEvent.pointerMove(balanceTrigger, { pointerType: 'mouse', clientX: 160, clientY: 260 });
        await act(async () => { await vi.advanceTimersByTimeAsync(350); });
        const fourthDialog = screen.getByRole('dialog', { name: 'DeepSeek balance' });
        mockRect(fourthDialog, 40, 42, 288, 207);
        fourthDialog.dataset.side = 'top';
        if (fourthDialog.parentElement) fourthDialog.parentElement.style.opacity = '';
        fireEvent.pointerLeave(balanceTrigger, { pointerType: 'mouse', clientX: 192, clientY: 253 });
        fireEvent.pointerMove(priceMarker, { pointerType: 'mouse', clientX: 192, clientY: 253 });
        fireEvent.keyDown(document, { key: 'Escape' });
        await act(async () => { await vi.advanceTimersByTimeAsync(TOOLTIP_PROTECTED_SWITCH_MS + 100); });
        expect(screen.queryByRole('dialog')).toBeNull();
        expect(screen.queryByRole('tooltip')).toBeNull();

        fireEvent.pointerMove(balanceTrigger, { pointerType: 'mouse', clientX: 160, clientY: 260 });
        await act(async () => { await vi.advanceTimersByTimeAsync(460); });
        const fifthDialog = screen.getByRole('dialog', { name: 'DeepSeek balance' });
        mockRect(fifthDialog, 40, 42, 288, 207);
        fifthDialog.dataset.side = 'top';
        if (fifthDialog.parentElement) fifthDialog.parentElement.style.opacity = '';
        fireEvent.pointerLeave(balanceTrigger, { pointerType: 'mouse', clientX: 98, clientY: 253 });
        fireEvent.pointerMove(rowIcon, { pointerType: 'mouse', clientX: 98, clientY: 253 });
        fireEvent.keyDown(document, { key: 'Escape' });
        await act(async () => { await vi.advanceTimersByTimeAsync(TOOLTIP_PROTECTED_SWITCH_MS + 100); });
        expect(screen.queryByRole('dialog')).toBeNull();
        expect(screen.queryByText('Change icon')).toBeNull();
      } finally {
        view.unmount();
      }
    } finally {
      resetHintWarmup();
      vi.useRealTimers();
    }
  });

  it('keeps RequestTooltipLayer popups open while crossing a neighboring cell inside the hover corridor', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
    const mockRect = (el: HTMLElement, left: number, top: number, width: number, height: number) => {
      const rect = {
        left,
        top,
        width,
        height,
        right: left + width,
        bottom: top + height,
        x: left,
        y: top,
        toJSON: () => ({}),
      } as DOMRect;
      vi.spyOn(el, 'getBoundingClientRect').mockReturnValue(rect);
    };
    function RequestCorridorFixture() {
      const hostRef = React.useRef<HTMLDivElement | null>(null);
      return (
        <div ref={hostRef}>
          <span data-testid="row1-cell" data-request-tooltip="Row 1 exact detail">Row 1</span>
          <span data-testid="row2-cell" data-request-tooltip="Row 2 neighbor">Row 2</span>
          <RequestTooltipLayer hostRef={hostRef} />
        </div>
      );
    }
    try {
      resetHintWarmup();
      const view = renderWithOmc(<RequestCorridorFixture />);
      try {
        const row1 = screen.getByTestId('row1-cell');
        const row2 = screen.getByTestId('row2-cell');
        mockRect(row1, 100, 200, 60, 20);
        mockRect(row2, 100, 178, 120, 20);

        fireEvent.pointerMove(row1, { pointerType: 'mouse', clientX: 130, clientY: 205 });
        await act(async () => { await vi.advanceTimersByTimeAsync(460); });
        const popup = screen.getByRole('tooltip');
        expect(popup.textContent).toBe('Row 1 exact detail');
        mockRect(popup, 60, 140, 220, 54); // bottom = 194, sideOffset = 6
        popup.dataset.side = 'top';
        if (popup.parentElement) popup.parentElement.style.opacity = '';

        // Crossing row2 in the 6px gap/corridor for 140ms (> 100ms switch delay) must not replace row1's popup.
        fireEvent.pointerOut(row1, { pointerType: 'mouse', clientX: 150, clientY: 197, relatedTarget: row2 });
        fireEvent.pointerMove(row2, { pointerType: 'mouse', clientX: 155, clientY: 196 });
        await act(async () => { await vi.advanceTimersByTimeAsync(140); });
        expect(screen.getByRole('tooltip').textContent).toBe('Row 1 exact detail');

        // Landing in the popup cancels the close and keeps row1's popup open indefinitely.
        fireEvent.pointerMove(popup, { pointerType: 'mouse', clientX: 160, clientY: 180 });
        await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
        expect(screen.getByRole('tooltip').textContent).toBe('Row 1 exact detail');

        // Leaving the popup outside its return trough rejects corridor tracking so moving onto
        // row2 switches at the normal 100ms delay rather than re-arming a 200ms approach corridor.
        fireEvent.pointerOut(popup, { pointerType: 'mouse', clientX: 250, clientY: 196, relatedTarget: document.body });
        fireEvent.pointerMove(row2, { pointerType: 'mouse', clientX: 210, clientY: 196 });
        await act(async () => { await vi.advanceTimersByTimeAsync(110); });
        expect(screen.getByRole('tooltip').textContent).toBe('Row 2 neighbor');
        fireEvent.pointerMove(row1, { pointerType: 'mouse', clientX: 130, clientY: 205 });
        await act(async () => { await vi.advanceTimersByTimeAsync(110); });
        expect(screen.getByRole('tooltip').textContent).toBe('Row 1 exact detail');

        // Leaving and re-entering row1 after its tooltip was cleared by a mutation reopens once the text returns.
        row1.dataset.requestTooltip = '';
        await act(async () => { await vi.advanceTimersByTimeAsync(20); });
        expect(screen.queryByRole('tooltip')).toBeNull();
        row1.dataset.requestTooltip = 'Row 1 exact detail';
        fireEvent.pointerOut(row1, { pointerType: 'mouse', clientX: 150, clientY: 225, relatedTarget: document.body });
        fireEvent.pointerMove(row1, { pointerType: 'mouse', clientX: 130, clientY: 205 });
        await act(async () => { await vi.advanceTimersByTimeAsync(460); });
        expect(screen.getByRole('tooltip').textContent).toBe('Row 1 exact detail');
      } finally {
        view.unmount();
      }
    } finally {
      resetHintWarmup();
      vi.useRealTimers();
    }
  });
});

describe('Field', () => {
  it('propagates invalid and disabled states across Base UI composable primitives and preserves declarative bindings', async () => {
    const onAliasClick = vi.fn();
    const { rerender } = render(
      <FieldSet disabled={false}>
        <FieldLegend>Endpoint settings</FieldLegend>
        <FieldDescription>Shared settings for upstream calls</FieldDescription>
        <FieldGroup>
          <FieldRoot data-testid="auto-field" invalid>
            <FieldLabel required>Endpoint URL</FieldLabel>
            <FieldControl defaultValue="bad-url" />
            <FieldDescription>Enter an HTTPS origin</FieldDescription>
            <FieldError errors={[{ message: 'Invalid URL' }, { message: 'Invalid URL' }]} />
          </FieldRoot>
          <Field
            data-testid="decl-field"
            label="API alias"
            htmlFor="decl-alias-input"
            hint="Optional display name"
            extra={<span data-testid="decl-extra">Live status</span>}
          >
            <Input id="decl-alias-input" defaultValue="prod" onClick={onAliasClick} />
          </Field>
          <Field
            data-testid="disabled-decl-field"
            label="Read-only key"
            htmlFor="decl-disabled-input"
            disabled
          >
            <Input id="decl-disabled-input" defaultValue="locked" disabled />
          </Field>
        </FieldGroup>
      </FieldSet>,
    );

    const group = screen.getByRole('group', { name: 'Endpoint settings' });
    expect(group.getAttribute('data-slot')).toBe('field-set');
    expect(screen.getByText('Shared settings for upstream calls').getAttribute('data-slot')).toBe('field-description');

    const autoControl = screen.getByLabelText(/Endpoint URL/) as HTMLInputElement;
    const autoField = screen.getByTestId('auto-field');
    expect(autoControl.value).toBe('bad-url');
    expect(autoField.getAttribute('data-invalid')).toBe('');
    expect(autoControl.getAttribute('data-invalid')).toBe('');
    const alertEl = screen.getByRole('alert');
    expect(alertEl.textContent).toBe('Invalid URL');
    const fieldDesc = autoField.querySelector('[data-slot="field-description"]');
    const describedBy = (autoControl.getAttribute('aria-describedby') ?? '').split(/\s+/);
    expect(alertEl.id).toBeTruthy();
    expect(describedBy).toContain(alertEl.id);
    expect(fieldDesc?.id).toBeTruthy();
    expect(describedBy).toContain(fieldDesc!.id);

    const declInput = screen.getByLabelText('API alias') as HTMLInputElement;
    const declField = screen.getByTestId('decl-field');
    const declLabel = declField.querySelector('label') as HTMLLabelElement;
    expect(declInput.id).toBe('decl-alias-input');
    expect(declLabel.control).toBe(declInput);
    fireEvent.click(declLabel);
    expect(onAliasClick).toHaveBeenCalledTimes(1);
    // Static hint lives inside the on-demand InfoHint beside the label, not inline prose.
    expect(screen.queryByText('Optional display name')).toBeNull();
    expect(screen.getByTestId('decl-extra').textContent).toBe('Live status');
    const hintButton = within(declField).getByRole('button', { name: /API alias/ });
    fireEvent.pointerDown(hintButton, { pointerType: 'touch' });
    fireEvent.click(hintButton);
    expect((await screen.findByRole('tooltip')).textContent).toBe('Optional display name');
    fireEvent.pointerDown(hintButton, { pointerType: 'touch' });
    fireEvent.click(hintButton);

    const disabledDeclField = screen.getByTestId('disabled-decl-field');
    expect(disabledDeclField.getAttribute('data-disabled')).toBe('');
    expect(disabledDeclField.hasAttribute('disabled')).toBe(false);

    // Disabling the enclosing FieldSet propagates data-disabled to nested FieldRoot and FieldControl.
    rerender(
      <FieldSet disabled>
        <FieldLegend variant="label">Endpoint settings</FieldLegend>
        <FieldGroup>
          <FieldRoot data-testid="auto-field">
            <FieldLabel>Endpoint URL</FieldLabel>
            <FieldControl defaultValue="https://api.example.com" />
          </FieldRoot>
          <Field
            data-testid="decl-field"
            label="API alias"
            htmlFor="decl-alias-input"
            hint="Optional display name"
            error="Alias already exists"
          >
            <Input id="decl-alias-input" defaultValue="prod" />
          </Field>
        </FieldGroup>
      </FieldSet>,
    );

    expect(screen.getByTestId('auto-field').getAttribute('data-disabled')).toBe('');
    expect((screen.getByLabelText('Endpoint URL') as HTMLInputElement).disabled).toBe(true);
    expect(screen.getByTestId('decl-field').getAttribute('data-invalid')).toBe('');
    expect(screen.getByRole('alert').textContent).toBe('Alias already exists');
    expect(within(screen.getByTestId('decl-field')).getByRole('button', { name: /API alias/ })).toBeTruthy();
  });

  it('attaches InfoHint to SectionHeading when hint is provided', async () => {
    const { SectionHeading } = await import('../src/shared/components/common/SectionHeading');
    render(<SectionHeading title="Error rules" hint="Checked in order; first match applies." />);
    expect(screen.queryByText('Checked in order; first match applies.')).toBeNull();
    const hintButton = screen.getByRole('button', { name: /Error rules/ });
    fireEvent.pointerDown(hintButton, { pointerType: 'touch' });
    fireEvent.click(hintButton);
    expect((await screen.findByRole('tooltip')).textContent).toBe('Checked in order; first match applies.');
  });
});

describe('Delegated tooltip cards', () => {
  it('draws a card as rows, keeps an echo silent, and closes the open hint when the pointer reaches it', async () => {
    const { DelegatedTooltipLayer } = await import('../src/shared/components/ui/tooltip');
    const { tipCard } = await import('../src/shared/components/common/tipCard');
    render(
      <div>
        <DelegatedTooltipLayer />
        <span data-testid="card" {...tipCard({ heading: 'Versus the previous period', rows: [
          { label: 'Change', value: '+40.2%', tone: 'up' },
          { label: 'North Relay', value: 'OAuth', mark: { iconId: 'Claude' } },
          { label: 'Efforts', value: 'Low, xHigh', efforts: ['low', 'xhigh'] },
        ], notes: ['Scaled from the robust average'] })}>40.2%</span>
        <span data-testid="echo" data-tip="1,234">1,234</span>
      </div>,
    );
    const card = screen.getByTestId('card');
    fireEvent.pointerDown(card, { pointerType: 'touch', clientX: 10, clientY: 10 });
    fireEvent.pointerUp(card, { pointerType: 'touch', clientX: 10, clientY: 10 });
    await waitFor(() => expect(document.querySelector('[data-slot="tooltip-readout"]')).not.toBeNull());
    const popup = document.querySelector('[data-slot="tooltip"]')!;
    expect(popup.className).toContain('max-w-[min(420px,calc(100vw-24px))]');
    expect(popup.textContent).toContain('Change');
    expect(popup.textContent).toContain('+40.2%');
    expect(popup.textContent).toContain('Scaled from the robust average');
    await waitFor(() => expect(within(popup as HTMLElement).getByText('North Relay').parentElement?.querySelector('img, svg, [style*="mask"]')).not.toBeNull());
    expect([...popup.querySelectorAll('.effort-tag')].map(tag => tag.textContent)).toEqual(['Low', 'xHigh']);

    // The exact count equals what the element already prints, so the tap closes the card and opens nothing.
    const echo = screen.getByTestId('echo');
    fireEvent.pointerDown(echo, { pointerType: 'touch', clientX: 40, clientY: 10 });
    fireEvent.pointerUp(echo, { pointerType: 'touch', clientX: 40, clientY: 10 });
    await waitFor(() => expect(screen.queryByText('Scaled from the robust average')).toBeNull());
    expect(screen.queryByText('1,234', { selector: '[data-slot="tooltip"] *, [data-slot="tooltip"]' })).toBeNull();
  });

  it('keeps a hovered card open while the pointer reads it and dismisses it with Escape', async () => {
    const { DelegatedTooltipLayer } = await import('../src/shared/components/ui/tooltip');
    resetHintWarmup();
    vi.useFakeTimers();
    render(
      <div>
        <DelegatedTooltipLayer />
        <span data-testid="card" data-tip="Exact: 1,234,567 tokens">1.2M</span>
      </div>,
    );
    const trigger = screen.getByTestId('card');
    fireEvent.pointerMove(trigger, { pointerType: 'mouse' });
    act(() => { vi.advanceTimersByTime(500); });
    const popup = document.querySelector('[data-slot="tooltip"]')!;
    expect(popup).not.toBeNull();
    expect(popup.className).not.toContain('pointer-events-none');

    // The pointer crosses the gap into the card; its movement there keeps the hint open.
    fireEvent.pointerLeave(trigger, { pointerType: 'mouse' });
    fireEvent.pointerEnter(popup, { pointerType: 'mouse' });
    fireEvent.pointerMove(popup, { pointerType: 'mouse' });
    act(() => { vi.advanceTimersByTime(300); });
    expect(document.querySelector('[data-slot="tooltip"]')).toBe(popup);

    fireEvent.keyDown(document, { key: 'Escape' });
    act(() => { vi.advanceTimersByTime(50); });
    expect(document.querySelector('[data-slot="tooltip"]')).toBeNull();
  });

  it('closes the card once the pointer leaves it, even after crossing the gap from the trigger', async () => {
    const { DelegatedTooltipLayer } = await import('../src/shared/components/ui/tooltip');
    resetHintWarmup();
    vi.useFakeTimers();
    render(
      <div>
        <DelegatedTooltipLayer />
        <span data-testid="card" data-tip="Exact: 1,234,567 tokens">1.2M</span>
        <div data-testid="background">Background</div>
      </div>,
    );
    const trigger = screen.getByTestId('card');
    fireEvent.pointerMove(trigger, { pointerType: 'mouse' });
    act(() => { vi.advanceTimersByTime(500); });
    const popup = document.querySelector('[data-slot="tooltip"]')!;
    expect(popup).not.toBeNull();

    // Trigger -> gap -> card: crossing the gap leaves no trigger under the pointer, so the card's
    // own exit grace cannot be inferred from what the pointer is on. Then card -> background must
    // still end the reading, which is where the pointer-only bookkeeping used to go quiet.
    fireEvent.pointerMove(document.body, { pointerType: 'mouse' });
    fireEvent.pointerMove(popup, { pointerType: 'mouse' });
    act(() => { vi.advanceTimersByTime(250); });
    expect(document.querySelector('[data-slot="tooltip"]')).toBe(popup);

    fireEvent.pointerMove(screen.getByTestId('background'), { pointerType: 'mouse' });
    act(() => { vi.advanceTimersByTime(500); });
    expect(document.querySelector('[data-slot="tooltip"]')).toBeNull();
  });

  it('opens an overflow tooltip when text is clipped even though data-tip matches textContent, and suppresses it when text fits', async () => {
    const { DelegatedTooltipLayer } = await import('../src/shared/components/ui/tooltip');
    resetHintWarmup();
    vi.useFakeTimers();
    render(
      <div>
        <DelegatedTooltipLayer />
        <span data-testid="clipped" data-tip="Endpoint: Google AI Studio" data-tip-overflow="">Endpoint: Google AI Studio</span>
        <span data-testid="fits" data-tip="Endpoint: OpenAI" data-tip-overflow="">Endpoint: OpenAI</span>
      </div>,
    );
    const clipped = screen.getByTestId('clipped');
    Object.defineProperty(clipped, 'scrollWidth', { configurable: true, value: 180 });
    Object.defineProperty(clipped, 'clientWidth', { configurable: true, value: 90 });

    const fits = screen.getByTestId('fits');
    Object.defineProperty(fits, 'scrollWidth', { configurable: true, value: 90 });
    Object.defineProperty(fits, 'clientWidth', { configurable: true, value: 90 });

    fireEvent.pointerMove(fits, { pointerType: 'mouse' });
    act(() => { vi.advanceTimersByTime(500); });
    expect(document.querySelector('[data-slot="tooltip"]')).toBeNull();

    fireEvent.pointerMove(clipped, { pointerType: 'mouse' });
    act(() => { vi.advanceTimersByTime(500); });
    const popup = document.querySelector('[data-slot="tooltip"]');
    expect(popup?.textContent).toBe('Endpoint: Google AI Studio');
  });

  it('opens an overflow tooltip when keyboard focus lands on a button wrapping a clipped label, and keeps it closed when the label fits', async () => {
    const { DelegatedTooltipLayer } = await import('../src/shared/components/ui/tooltip');
    resetHintWarmup();
    render(
      <div>
        <DelegatedTooltipLayer />
        <button type="button" data-testid="clipped-btn">
          <span data-testid="clipped-label" data-tip="Advanced & experimental" data-tip-overflow="">
            Advanced &amp; experimental
          </span>
        </button>
        <button type="button" data-testid="fits-btn">
          <span data-testid="fits-label" data-tip="Network" data-tip-overflow="">
            Network
          </span>
        </button>
        <div tabIndex={0} data-testid="outer-card">
          <button type="button" data-testid="nested-btn">
            <span data-testid="nested-label" data-tip="Nested button label" data-tip-overflow="">
              Nested button label
            </span>
          </button>
          <div role="checkbox" aria-checked="false" tabIndex={0} data-testid="nested-checkbox">
            <span data-testid="nested-checkbox-label" data-tip="Nested checkbox label" data-tip-overflow="">
              Nested checkbox label
            </span>
          </div>
        </div>
      </div>,
    );

    const clippedBtn = screen.getByTestId('clipped-btn');
    const clippedLabel = screen.getByTestId('clipped-label');
    Object.defineProperty(clippedLabel, 'scrollWidth', { configurable: true, value: 220 });
    Object.defineProperty(clippedLabel, 'clientWidth', { configurable: true, value: 140 });

    const fitsBtn = screen.getByTestId('fits-btn');
    const fitsLabel = screen.getByTestId('fits-label');
    Object.defineProperty(fitsLabel, 'scrollWidth', { configurable: true, value: 80 });
    Object.defineProperty(fitsLabel, 'clientWidth', { configurable: true, value: 140 });

    const outerCard = screen.getByTestId('outer-card');
    const nestedLabel = screen.getByTestId('nested-label');
    Object.defineProperty(nestedLabel, 'scrollWidth', { configurable: true, value: 220 });
    Object.defineProperty(nestedLabel, 'clientWidth', { configurable: true, value: 140 });

    const nestedCheckbox = screen.getByTestId('nested-checkbox');
    const nestedCheckboxLabel = screen.getByTestId('nested-checkbox-label');
    Object.defineProperty(nestedCheckboxLabel, 'scrollWidth', { configurable: true, value: 220 });
    Object.defineProperty(nestedCheckboxLabel, 'clientWidth', { configurable: true, value: 140 });

    // jsdom does not model :focus-visible from keyboard focus, so mirror the browser predicate.
    const matchesSpy = vi.spyOn(HTMLElement.prototype, 'matches').mockImplementation(function (this: HTMLElement, selector: string) {
      if (selector === ':focus-visible') return document.activeElement === this;
      return Element.prototype.matches.call(this, selector);
    });
    try {
      act(() => { fitsBtn.focus(); });
      expect(document.querySelector('[data-slot="tooltip"]')).toBeNull();

      act(() => { outerCard.focus(); });
      expect(document.querySelector('[data-slot="tooltip"]')).toBeNull();
      expect(outerCard.getAttribute('aria-describedby')).toBeNull();

      act(() => { nestedCheckbox.focus(); });
      const checkboxPopup = document.querySelector('[data-slot="tooltip"]');
      expect(checkboxPopup?.textContent).toBe('Nested checkbox label');
      expect(nestedCheckbox.getAttribute('aria-describedby')).toBe(checkboxPopup?.id);

      act(() => { clippedBtn.focus(); });
      const popup = document.querySelector('[data-slot="tooltip"]');
      expect(popup?.textContent).toBe('Advanced & experimental');
      expect(clippedBtn.getAttribute('aria-describedby')).toBe(popup?.id);

      act(() => { clippedBtn.blur(); });
      expect(document.querySelector('[data-slot="tooltip"]')).toBeNull();
      expect(clippedBtn.getAttribute('aria-describedby')).toBeNull();
    } finally {
      matchesSpy.mockRestore();
    }
  });

  it('keeps an interactive browsing card open when keyboard focus or hover reveals a delegated overflow label inside it and preserves text selection', async () => {
    resetHintWarmup();
    vi.useFakeTimers();
    const matchesSpy = vi.spyOn(HTMLElement.prototype, 'matches').mockImplementation(function (this: HTMLElement, selector: string) {
      if (selector === ':focus-visible') return document.activeElement === this;
      return Element.prototype.matches.call(this, selector);
    });
    const view = renderWithOmc(
      <Tooltip
        isInteractive
        overlay={(
          <div>
            <div>Provider balance</div>
            <button type="button" data-testid="card-clipped-btn">
              <span data-testid="card-clipped-label" data-tip="Pin backup credential key" data-tip-overflow="">
                Pin backup credential key
              </span>
            </button>
            <button type="button" data-testid="card-second-btn">
              <span data-testid="card-second-label" data-tip="Refresh secondary balance" data-tip-overflow="">
                Refresh secondary balance
              </span>
            </button>
          </div>
        )}
      >
        <button type="button" aria-label="Provider balance" data-testid="card-trigger">$12.00</button>
      </Tooltip>,
    );
    try {
      const trigger = screen.getByTestId('card-trigger');
      act(() => { trigger.focus(); });
      const dialog = screen.getByRole('dialog', { name: 'Provider balance' });
      const cardBtn = screen.getByTestId('card-clipped-btn');
      const cardLabel = screen.getByTestId('card-clipped-label');
      Object.defineProperty(cardLabel, 'scrollWidth', { configurable: true, value: 240 });
      Object.defineProperty(cardLabel, 'clientWidth', { configurable: true, value: 120 });

      const secondLabel = screen.getByTestId('card-second-label');
      Object.defineProperty(secondLabel, 'scrollWidth', { configurable: true, value: 240 });
      Object.defineProperty(secondLabel, 'clientWidth', { configurable: true, value: 120 });

      act(() => { cardBtn.focus(); });
      expect(screen.getByRole('dialog', { name: 'Provider balance' })).toBe(dialog);
      const overflowTip = document.querySelector('[data-slot="tooltip"]:not([data-interactive="true"])')!;
      expect(overflowTip.textContent).toBe('Pin backup credential key');
      expect(cardBtn.getAttribute('aria-describedby')).toBe(overflowTip.id);

      // Pressing inside the portaled delegated popup to select text must keep the host card open.
      fireEvent.pointerDown(overflowTip, { pointerType: 'mouse' });
      expect(screen.getByRole('dialog', { name: 'Provider balance' })).toBe(dialog);

      // Moving hover from label A to label B inside the open interactive card must switch cleanly
      // without being blocked by the host card's own outer-group pointer protection.
      fireEvent.pointerMove(cardLabel, { pointerType: 'mouse', clientX: 80, clientY: 80 });
      fireEvent.pointerMove(secondLabel, { pointerType: 'mouse', clientX: 80, clientY: 110 });
      act(() => { vi.advanceTimersByTime(500); });
      expect(screen.getByRole('dialog', { name: 'Provider balance' })).toBe(dialog);
      const switchedTip = document.querySelector('[data-slot="tooltip"]:not([data-interactive="true"])');
      expect(switchedTip?.textContent).toBe('Refresh secondary balance');
    } finally {
      view.unmount();
      matchesSpy.mockRestore();
      vi.useRealTimers();
    }
  });

  it('closes an interactive host card after leaving a nested delegated popup reached through the host hover corridor', async () => {
    resetHintWarmup();
    vi.useFakeTimers();
    const mockRect = (el: Element, left: number, top: number, width: number, height: number) => {
      const rect = {
        left,
        top,
        right: left + width,
        bottom: top + height,
        width,
        height,
        x: left,
        y: top,
        toJSON: () => ({}),
      } as DOMRect;
      vi.spyOn(el, 'getBoundingClientRect').mockReturnValue(rect);
    };
    const view = renderWithOmc(
      <div>
        <div data-testid="outside">Outside</div>
        <Tooltip
          isInteractive
          overlay={(
            <div>
              <div>Provider balance</div>
              <span data-testid="corridor-clipped-label" data-tip="Pin backup credential key" data-tip-overflow="">
                Pin backup credential key
              </span>
            </div>
          )}
        >
          <button type="button" aria-label="Provider balance" data-testid="corridor-trigger">$12.00</button>
        </Tooltip>
      </div>,
    );
    try {
      const trigger = screen.getByTestId('corridor-trigger');
      const outside = screen.getByTestId('outside');
      mockRect(trigger, 100, 260, 80, 24);

      fireEvent.pointerMove(trigger, { pointerType: 'mouse', clientX: 140, clientY: 270 });
      await act(async () => { await vi.advanceTimersByTimeAsync(400); });
      const dialog = screen.getByRole('dialog', { name: 'Provider balance' });
      mockRect(dialog, 60, 120, 220, 120);
      dialog.dataset.side = 'top';
      if (dialog.parentElement) dialog.parentElement.style.opacity = '';

      const clippedLabel = screen.getByTestId('corridor-clipped-label');
      Object.defineProperty(clippedLabel, 'scrollWidth', { configurable: true, value: 240 });
      Object.defineProperty(clippedLabel, 'clientWidth', { configurable: true, value: 120 });

      // Enter the host card and open the nested delegated overflow hint by hover.
      fireEvent.pointerEnter(dialog, { pointerType: 'mouse', clientX: 120, clientY: 180 });
      fireEvent.pointerMove(clippedLabel, { pointerType: 'mouse', clientX: 120, clientY: 180 });
      await act(async () => { await vi.advanceTimersByTimeAsync(500); });
      const nestedTip = document.querySelector('[data-slot="tooltip"]:not([data-interactive="true"])')!;
      expect(nestedTip.textContent).toBe('Pin backup credential key');

      // Leave the host card into the trough between card and trigger, starting the host's corridor
      // listener, then land on the registered nested delegated popup.
      fireEvent.pointerLeave(dialog, { pointerType: 'mouse', clientX: 140, clientY: 248, relatedTarget: document.body });
      fireEvent.pointerMove(nestedTip, { pointerType: 'mouse', clientX: 140, clientY: 100 });
      expect(screen.getByRole('dialog', { name: 'Provider balance' })).toBe(dialog);

      // Moving completely outside both popups must let the host close after the exit grace.
      fireEvent.pointerMove(outside, { pointerType: 'mouse', clientX: 400, clientY: 400 });
      await act(async () => { await vi.advanceTimersByTimeAsync(500); });
      expect(screen.queryByRole('dialog', { name: 'Provider balance' })).toBeNull();
    } finally {
      view.unmount();
      vi.useRealTimers();
    }
  });
});

describe('DeferredMount', () => {
  it('counts an optional editor download on first use and keeps its draft while it closes and reopens', async () => {
    const initialize = vi.fn();
    function Editor({ isOpen }: { isOpen: boolean }) {
      React.useEffect(() => { initialize(); }, []);
      return <input aria-label="Optional draft" hidden={!isOpen} defaultValue="initial" />;
    }
    let finishDownload!: (module: { default: typeof Editor }) => void;
    const LazyEditor = React.lazy(() => new Promise<{ default: typeof Editor }>((resolve) => { finishDownload = resolve; }));
    const view = (isOpen: boolean) => <DeferredMount isActive={isOpen}><LazyEditor isOpen={isOpen} /></DeferredMount>;
    const { rerender } = render(view(false));
    expect(initialize).not.toHaveBeenCalled();
    expect(screen.queryByLabelText('Optional draft')).toBeNull();
    rerender(view(true));
    expect(progressTasks.read().size).toBe(1);
    await act(async () => { finishDownload({ default: Editor }); });
    expect(progressTasks.read().size).toBe(0);
    const field = screen.getByLabelText('Optional draft');
    fireEvent.change(field, { target: { value: 'unfinished draft' } });
    rerender(view(false));
    rerender(view(true));
    expect(screen.getByLabelText('Optional draft')).toBe(field);
    expect((field as HTMLInputElement).value).toBe('unfinished draft');
    expect(initialize).toHaveBeenCalledTimes(1);
  });

  it('contains a rejected optional download without replacing the page or losing its draft', async () => {
    let rejectDownload!: (error: Error) => void;
    const LazyEditor = React.lazy(() => new Promise<{ default: React.ComponentType }>((_resolve, reject) => {
      rejectDownload = reject;
    }));
    function Page() {
      const [isActive, setIsActive] = React.useState(false);
      return <>
        <input aria-label="Page draft" defaultValue="initial" />
        <button type="button" onClick={() => setIsActive((current) => !current)}>Toggle editor</button>
        <DeferredMount isActive={isActive}><LazyEditor /></DeferredMount>
      </>;
    }
    const router = createMemoryRouter([{
      path: '/',
      element: <Page />,
      errorElement: <p role="alert">Route unavailable</p>,
    }]);
    renderWithOmc(<RouterProvider router={router} />);
    const draft = screen.getByRole('textbox', { name: 'Page draft' });
    fireEvent.change(draft, { target: { value: 'unfinished page draft' } });
    fireEvent.click(screen.getByRole('button', { name: 'Toggle editor' }));
    expect(progressTasks.read().size).toBe(1);

    await act(async () => { rejectDownload(new TypeError('Failed to fetch dynamically imported module: editor.js')); });

    expect(screen.getByRole('textbox', { name: 'Page draft' })).toBe(draft);
    expect((draft as HTMLInputElement).value).toBe('unfinished page draft');
    expect(progressTasks.read().size).toBe(0);
    expect(await screen.findByTestId('optional-surface-failure')).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Reload page' })).toBeTruthy();
    expect(screen.getByRole('textbox', { name: 'Page draft' })).toBe(draft);
  });

  it('leaves non-download failures to the route diagnostic boundary', async () => {
    const BrokenEditor: React.FC = () => {
      throw new Error('Editor render failed');
    };
    const LazyEditor = React.lazy(async () => ({ default: BrokenEditor }));
    function Page() {
      const [isActive, setIsActive] = React.useState(false);
      return <>
        <button type="button" onClick={() => setIsActive(true)}>Open editor</button>
        <DeferredMount isActive={isActive}><LazyEditor /></DeferredMount>
      </>;
    }
    function RouteFailure() {
      const error = useRouteError();
      return <p role="alert">{error instanceof Error ? error.message : 'Route unavailable'}</p>;
    }
    const router = createMemoryRouter([{ path: '/', element: <Page />, errorElement: <RouteFailure /> }]);
    renderWithOmc(<RouterProvider router={router} />);

    fireEvent.click(screen.getByRole('button', { name: 'Open editor' }));

    expect((await screen.findByRole('alert')).textContent).toBe('Editor render failed');
    expect(screen.queryByTestId('optional-surface-failure')).toBeNull();
  });

  it('recovers a route module-script error with a guarded reload and shows diagnostics if throttled', async () => {
    const attemptSpy = vi.spyOn(chunkRecovery, 'attemptChunkReload');
    function ThrowingRoute(): React.ReactNode {
      throw new TypeError('Importing a module script failed.');
    }

    try {
      attemptSpy.mockReturnValueOnce(true);
      const reloadingRouter = createMemoryRouter([{ path: '/', element: <ThrowingRoute />, errorElement: <RouteErrorPage /> }]);
      const reloadingView = renderWithOmc(
        <ThemeProvider>
          <RouterProvider router={reloadingRouter} />
        </ThemeProvider>,
      );
      await waitFor(() => expect(attemptSpy).toHaveBeenCalledTimes(1));
      expect(screen.queryByTestId('route-error-message')).toBeNull();
      reloadingView.unmount();

      attemptSpy.mockReturnValueOnce(false);
      const throttledRouter = createMemoryRouter([{ path: '/', element: <ThrowingRoute />, errorElement: <RouteErrorPage /> }]);
      const throttledView = renderWithOmc(
        <ThemeProvider>
          <RouterProvider router={throttledRouter} />
        </ThemeProvider>,
      );
      expect((await screen.findByTestId('route-error-message')).textContent).toBe('Importing a module script failed.');
      throttledView.unmount();

      // A committed route failure during the post-resume grace window defers one guarded retry
      // until grace expires, cancels that retry on unmount, and re-arms on foreground transitions.
      const graceSpy = vi.spyOn(chunkRecovery, 'getChunkReloadGraceRemainingMs').mockReturnValue(200);
      const visibilityDescriptor = Object.getOwnPropertyDescriptor(document, 'visibilityState');
      let visibilityState: DocumentVisibilityState = 'visible';
      Object.defineProperty(document, 'visibilityState', {
        configurable: true,
        get: () => visibilityState,
      });
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
      try {
        attemptSpy.mockClear();
        attemptSpy.mockReturnValueOnce(false).mockReturnValueOnce(true);
        const deferredRouter = createMemoryRouter([{ path: '/', element: <ThrowingRoute />, errorElement: <RouteErrorPage /> }]);
        const deferredView = renderWithOmc(
          <ThemeProvider>
            <RouterProvider router={deferredRouter} />
          </ThemeProvider>,
        );
        expect(attemptSpy).toHaveBeenCalledTimes(1);
        await act(async () => {
          await vi.advanceTimersByTimeAsync(260);
        });
        expect(attemptSpy).toHaveBeenCalledTimes(2);
        expect(screen.queryByTestId('route-error-message')).toBeNull();
        deferredView.unmount();

        // Unmounting before grace expires cancels the scheduled retry.
        attemptSpy.mockClear();
        attemptSpy.mockReturnValue(false);
        graceSpy.mockReturnValue(300);
        const cancelledRouter = createMemoryRouter([{ path: '/', element: <ThrowingRoute />, errorElement: <RouteErrorPage /> }]);
        const cancelledView = renderWithOmc(
          <ThemeProvider>
            <RouterProvider router={cancelledRouter} />
          </ThemeProvider>,
        );
        expect(attemptSpy).toHaveBeenCalledTimes(1);
        cancelledView.unmount();
        await act(async () => {
          await vi.advanceTimersByTimeAsync(400);
        });
        expect(attemptSpy).toHaveBeenCalledTimes(1);

        // Failing while hidden waits for foreground return, honors the new grace window, and re-arms across hide/resume.
        visibilityState = 'hidden';
        attemptSpy.mockClear();
        attemptSpy.mockReturnValueOnce(false).mockReturnValueOnce(false).mockReturnValueOnce(true);
        graceSpy.mockReturnValue(0);
        const hiddenRouter = createMemoryRouter([{ path: '/', element: <ThrowingRoute />, errorElement: <RouteErrorPage /> }]);
        const hiddenView = renderWithOmc(
          <ThemeProvider>
            <RouterProvider router={hiddenRouter} />
          </ThemeProvider>,
        );
        expect(attemptSpy).toHaveBeenCalledTimes(0);

        // Foreground return starts a 300ms grace window; hiding again cancels the pending timer.
        visibilityState = 'visible';
        graceSpy.mockReturnValue(300);
        act(() => {
          document.dispatchEvent(new Event('visibilitychange'));
        });
        expect(attemptSpy).toHaveBeenCalledTimes(1);
        visibilityState = 'hidden';
        act(() => {
          document.dispatchEvent(new Event('visibilitychange'));
        });
        await act(async () => {
          await vi.advanceTimersByTimeAsync(400);
        });
        expect(attemptSpy).toHaveBeenCalledTimes(1);

        // Returning to foreground again re-arms the deferred timer and reloads once grace expires.
        visibilityState = 'visible';
        graceSpy.mockReturnValue(250);
        act(() => {
          document.dispatchEvent(new Event('visibilitychange'));
        });
        expect(attemptSpy).toHaveBeenCalledTimes(2);
        await act(async () => {
          await vi.advanceTimersByTimeAsync(310);
        });
        expect(attemptSpy).toHaveBeenCalledTimes(3);
        expect(screen.queryByTestId('route-error-message')).toBeNull();
        hiddenView.unmount();
      } finally {
        vi.useRealTimers();
        if (visibilityDescriptor) {
          Object.defineProperty(document, 'visibilityState', visibilityDescriptor);
        } else {
          delete (document as { visibilityState?: DocumentVisibilityState }).visibilityState;
        }
        graceSpy.mockRestore();
      }
    } finally {
      attemptSpy.mockRestore();
      chunkRecovery.clearChunkReloadPending();
    }
  });
});

describe('AuthGate mobile session continuity', () => {
  it('shows demo sign-in, enters with any password, and returns after signing out', async () => {
    window.__OMCPA_CONFIG__ = { basePath: '/demo', demo: true };
    window.sessionStorage.clear();
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response('{"authenticated":true}', {
      headers: { 'Content-Type': 'application/json' },
    }));
    const prefsSpy = vi.spyOn(api, 'getPreferences').mockResolvedValue({});
    const renderGate = () => renderWithOmc(
      <ThemeProvider>
        <AuthGate><div data-testid="protected-console">Console ready</div></AuthGate>
      </ThemeProvider>,
    );

    try {
      const view = renderGate();
      const keyInput = await screen.findByLabelText('Management key');
      expect((keyInput as HTMLInputElement).value).toBe('');
      expect(screen.queryByTestId('protected-console')).toBeNull();
      fireEvent.change(keyInput, { target: { value: 'my arbitrary password' } });
      fireEvent.submit(keyInput.closest('form')!);
      expect(await screen.findByTestId('protected-console')).toBeTruthy();
      expect(fetchSpy.mock.calls.some(([url]) => String(url).includes('/api/auth/'))).toBe(false);

      view.unmount();
      const returningView = renderGate();
      expect(await screen.findByTestId('protected-console')).toBeTruthy();
      await api.logout();
      returningView.unmount();
      renderGate();
      const emptyInput = await screen.findByLabelText('Management key');
      expect(screen.queryByTestId('protected-console')).toBeNull();
      fireEvent.click(screen.getByRole('button', { name: 'Enter demo' }));
      expect(await screen.findByTestId('protected-console')).toBeTruthy();
      expect(emptyInput.hasAttribute('required')).toBe(false);
    } finally {
      await api.logout();
      window.sessionStorage.clear();
      fetchSpy.mockRestore();
      prefsSpy.mockRestore();
      clearReloadRecoveryState();
    }
  });

  it('requires a password before signing in to a normal deployment', async () => {
    const sessionSpy = vi.spyOn(api, 'getSession').mockResolvedValue({ authenticated: false });
    const loginSpy = vi.spyOn(api, 'login');
    try {
      renderWithOmc(
        <ThemeProvider>
          <AuthGate><div data-testid="protected-console">Console ready</div></AuthGate>
        </ThemeProvider>,
      );
      const keyInput = await screen.findByLabelText('Management key');
      expect(keyInput.hasAttribute('required')).toBe(true);
      expect(screen.getByRole('button', { name: 'Sign in' })).toBeTruthy();
      fireEvent.submit(keyInput.closest('form')!);
      expect(await screen.findByRole('alert')).toBeTruthy();
      expect(loginSpy).not.toHaveBeenCalled();
      expect(screen.queryByTestId('protected-console')).toBeNull();
    } finally {
      sessionSpy.mockRestore();
      loginSpy.mockRestore();
      clearReloadRecoveryState();
    }
  });

  it('shows shell loading with an auth hint, retries transient failures without kicking to sign-in, and preserves recovery state', async () => {
    clearReloadRecoveryState();
    writeAuthShellHint(true);
    const sessionSpy = vi.spyOn(api, 'getSession');
    const prefsSpy = vi.spyOn(api, 'getPreferences').mockResolvedValue({});
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });

    try {
      function ConsoleChild() {
        const { setLang } = useI18n();
        return (
          <div data-testid="protected-console">
            Console ready
            <button type="button" onClick={() => setLang('zh')}>Switch lang</button>
          </div>
        );
      }

      // Simulate waking up offline / transient network failure (status 0) across retries.
      sessionSpy.mockRejectedValue(new ApiError('Network request failed', 0));
      const view = renderWithOmc(
        <ThemeProvider>
          <AuthGate>
            <ConsoleChild />
          </AuthGate>
        </ThemeProvider>,
      );

      // While checking with a prior auth hint, ShellLoading stands in rather than the sign-in card
      // and must never mount protected console children before server verification succeeds.
      expect(view.container.querySelector('.shell-loading')).not.toBeNull();
      expect(screen.queryByTestId('protected-console')).toBeNull();

      // Advance deterministically past both bounded retry delays (400ms + 1200ms).
      await act(async () => {
        await vi.advanceTimersByTimeAsync(400);
      });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1200);
      });

      // After bounded retries fail transiently, AuthGate stays in reconnect mode, keeps the hint,
      // and still never mounts protected content.
      expect(screen.getByRole('button', { name: 'Retry' })).toBeTruthy();
      expect(screen.queryByLabelText('Management key')).toBeNull();
      expect(screen.queryByTestId('protected-console')).toBeNull();
      expect(readAuthShellHint()).toBe(true);

      // Once connectivity returns, clicking Retry enters the console directly.
      sessionSpy.mockResolvedValueOnce({ authenticated: true });
      await act(async () => {
        fireEvent.click(screen.getByRole('button', { name: 'Retry' }));
      });
      expect(screen.getByTestId('protected-console').textContent).toContain('Console ready');

      // Changing locale updates `t`, which must never re-run the AuthGate session check.
      const callsBeforeLocaleSwitch = sessionSpy.mock.calls.length;
      await act(async () => {
        fireEvent.click(screen.getByRole('button', { name: 'Switch lang' }));
      });
      expect(document.documentElement.lang).toBe('zh-CN');
      expect(sessionSpy.mock.calls.length).toBe(callsBeforeLocaleSwitch);

      view.unmount();
      window.localStorage.removeItem('omc-lang');

      // Even without a prior shell hint, exhausted transient transport errors remain in reconnect
      // mode and preserve saved standalone-route recovery state until the server actually refuses.
      clearReloadRecoveryState();
      saveStandaloneRoute('/trends', { isStandalone: () => true });
      sessionSpy.mockRejectedValue(new ApiError('Network request failed', 0));
      const coldOfflineView = renderWithOmc(
        <ThemeProvider>
          <AuthGate>
            <ConsoleChild />
          </AuthGate>
        </ThemeProvider>,
      );
      expect(coldOfflineView.container.querySelector('.shell-loading')).toBeNull();
      await act(async () => {
        await vi.advanceTimersByTimeAsync(400);
      });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1200);
      });
      expect(screen.getByRole('button', { name: 'Retry' })).toBeTruthy();
      expect(screen.queryByLabelText('Management key')).toBeNull();
      expect(consumeStandaloneRoute({ isStandalone: () => true })).toBe('/trends');
      coldOfflineView.unmount();
      window.localStorage.removeItem('omc-lang');
    } finally {
      vi.useRealTimers();
      window.localStorage.removeItem('omc-lang');
      sessionSpy.mockRestore();
      prefsSpy.mockRestore();
      clearReloadRecoveryState();
    }
  });

  it('withdraws mirrored credential on 401 and ignores stale 401 from abandoned probes via real api.getSession', async () => {
    clearReloadRecoveryState();
    const fetchSpy = vi.spyOn(globalThis, 'fetch');
    const prefsSpy = vi.spyOn(api, 'getPreferences').mockResolvedValue({});
    const jsonResponse = (body: unknown, status = 200) =>
      new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

    try {
      // An actual 401 from the real api.getSession clears the shell hint, withdraws mirrored CPAMC credential, and shows sign-in.
      writeAuthShellHint(true);
      window.localStorage.setItem('cli-proxy-auth', JSON.stringify({ managementKey: 'stale-secret' }));
      fetchSpy.mockResolvedValueOnce(jsonResponse({ error: 'authentication required' }, 401));
      const rejectedView = renderWithOmc(
        <ThemeProvider>
          <AuthGate>
            <div data-testid="protected-console">Console ready</div>
          </AuthGate>
        </ThemeProvider>,
      );
      expect(await screen.findByLabelText('Management key')).toBeTruthy();
      expect(readAuthShellHint()).toBe(false);
      expect(window.localStorage.getItem('cli-proxy-auth')).toBeNull();
      rejectedView.unmount();

      // A stale 401 from an abandoned reconnect probe (exercising real api.getSession) must never
      // invoke the global unauthorized handler, sign out a subsequent login, or clear its mirror.
      writeAuthShellHint(true);
      fetchSpy.mockRejectedValue(new TypeError('Failed to fetch'));
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
      const staleView = renderWithOmc(
        <ThemeProvider>
          <AuthGate>
            <div data-testid="protected-console">Console ready</div>
          </AuthGate>
        </ThemeProvider>,
      );
      await act(async () => {
        await vi.advanceTimersByTimeAsync(400);
      });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(1200);
      });
      vi.useRealTimers();
      const retryBtn = screen.getByRole('button', { name: 'Retry' });
      let resolveStaleFetch!: (response: Response) => void;
      fetchSpy.mockImplementationOnce(() => new Promise<Response>((resolve) => { resolveStaleFetch = resolve; }));
      fireEvent.click(retryBtn);
      fireEvent.click(screen.getByRole('button', { name: 'Go to sign in' }));
      const loginSpy = vi.spyOn(api, 'login').mockResolvedValueOnce({ authenticated: true });
      try {
        const keyInput = await screen.findByLabelText('Management key');
        fireEvent.change(keyInput, { target: { value: 'valid-secret' } });
        fireEvent.submit(keyInput.closest('form')!);
        expect((await screen.findByTestId('protected-console')).textContent).toContain('Console ready');
        window.localStorage.setItem('cli-proxy-auth', JSON.stringify({ managementKey: 'fresh-secret' }));

        // Stale HTTP 401 response settles through real api.getSession after login succeeded: must be ignored.
        await act(async () => {
          resolveStaleFetch(jsonResponse({ error: 'authentication required' }, 401));
        });
        expect(screen.getByTestId('protected-console').textContent).toContain('Console ready');
        expect(window.localStorage.getItem('cli-proxy-auth')).toContain('fresh-secret');
      } finally {
        window.localStorage.removeItem('cli-proxy-auth');
        loginSpy.mockRestore();
        staleView.unmount();
      }
    } finally {
      vi.useRealTimers();
      window.localStorage.removeItem('cli-proxy-auth');
      fetchSpy.mockRestore();
      prefsSpy.mockRestore();
      clearReloadRecoveryState();
    }
  });

  it('keeps the sign-in rejection notice when a background request returns 401 while already unauthenticated', async () => {
    clearReloadRecoveryState();
    const fetchSpy = vi.spyOn(globalThis, 'fetch');
    const jsonResponse = (body: unknown, status = 200) =>
      new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

    try {
      fetchSpy.mockResolvedValueOnce(jsonResponse({ authenticated: false }, 200));
      const view = renderWithOmc(
        <ThemeProvider>
          <AuthGate>
            <div data-testid="protected-console">Console ready</div>
          </AuthGate>
        </ThemeProvider>,
      );

      const keyInput = await screen.findByLabelText('Management key');
      fetchSpy.mockResolvedValueOnce(jsonResponse({ error: 'Invalid management key' }, 401));
      fireEvent.change(keyInput, { target: { value: 'wrong-key' } });
      fireEvent.submit(keyInput.closest('form')!);

      await waitFor(() => {
        expect(view.container.querySelector('.auth-alert')).not.toBeNull();
      });

      // Simulate a late unauthenticated 401 (e.g. from a retried preference read) arriving after sign-in failed.
      fetchSpy.mockResolvedValueOnce(jsonResponse({ error: 'authentication required' }, 401));
      await expect(api.getPreferences()).rejects.toThrow();

      expect(view.container.querySelector('.auth-alert')?.textContent).toContain('Invalid management key');
      view.unmount();
    } finally {
      fetchSpy.mockRestore();
      clearReloadRecoveryState();
    }
  });
});

describe('SummaryStrip', () => {
  it('renders total and status items with status dots and dividers', () => {
    const { container } = render(
      <SummaryStrip
        total="共 6 个"
        totalTestId="summary-total"
        items={[
          { label: '正常 4 个', tone: 'healthy', testId: 'healthy-item' },
          { label: '需要关注 2', tone: 'attention', testId: 'attention-item' },
        ]}
      />,
    );

    expect(screen.getByTestId('summary-total').textContent).toBe('共 6 个');
    expect(screen.getByTestId('healthy-item').textContent).toBe('正常 4 个');
    expect(screen.getByTestId('attention-item').textContent).toBe('需要关注 2');

    // Dividers between total and items
    const dividers = container.querySelectorAll('[class*="summary-divider"]');
    expect(dividers.length).toBe(2);

    // Status dots inside healthy and attention items
    const healthyDot = screen.getByTestId('healthy-item').querySelector('[class*="status-dot"]');
    const attentionDot = screen.getByTestId('attention-item').querySelector('[class*="status-dot"]');
    expect(healthyDot).not.toBeNull();
    expect(attentionDot).not.toBeNull();
  });

  it('renders subcomponents and preserves custom test IDs', () => {
    render(
      <SummaryStrip>
        <SummaryStrip.Total testId="keys-count">共 1 个密钥</SummaryStrip.Total>
        <SummaryStrip.Divider />
        <SummaryStrip.Item tone="healthy" testId="active-key">
          24 小时内 1 个在用
        </SummaryStrip.Item>
      </SummaryStrip>,
    );

    expect(screen.getByTestId('keys-count').textContent).toBe('共 1 个密钥');
    expect(screen.getByTestId('active-key').textContent).toBe('24 小时内 1 个在用');
    expect(screen.getByTestId('active-key').querySelector('[class*="status-dot"]')).not.toBeNull();
  });
});

describe('MaskedText', () => {
  it('keeps a reveal only while the forms it was opened for are unchanged', () => {
    const props = { masked: 'op•••r@example.com', value: 'operator@example.com', revealLabel: 'Show account', hideLabel: 'Hide account' };
    const { rerender } = render(<MaskedText {...props} />);
    fireEvent.click(screen.getByRole('button', { name: props.masked }));
    expect(screen.getByText(props.value)).toBeTruthy();

    // A re-render of the same pair keeps the operator's reveal.
    rerender(<MaskedText {...props} />);
    expect(screen.getByText(props.value)).toBeTruthy();

    // A changed mask or value is a different thing to reveal, so it starts masked again.
    rerender(<MaskedText {...props} masked="op•••r@example.org" />);
    expect(screen.queryByText(props.value)).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'op•••r@example.org' }));
    rerender(<MaskedText {...props} masked="op•••r@example.org" value="owner@example.com" />);
    expect(screen.queryByText('owner@example.com')).toBeNull();
    expect(screen.getByText('op•••r@example.org')).toBeTruthy();
  });

  it('is plain text when nothing is hidden', () => {
    render(<MaskedText masked="Team seat" value="Team seat" revealLabel="Show account" hideLabel="Hide account" />);
    expect(screen.queryByRole('button')).toBeNull();
    expect(screen.getByText('Team seat')).toBeTruthy();
  });
});

describe('RemoteImage', () => {
  it('holds the mark’s box with the console placeholder until the bytes arrive', () => {
    const { container } = render(<RemoteImage src="https://cdn.example/plugin.png" size={24} />);
    const frame = container.querySelector<HTMLElement>('[data-remote-image="loading"]')!;
    expect(frame.style.width).toBe('24px');
    expect(frame.querySelector('.placeholder')).not.toBeNull();

    fireEvent.load(frame.querySelector('img')!);

    expect(frame.getAttribute('data-remote-image')).toBe('loaded');
    expect(frame.querySelector('.placeholder')).toBeNull();
    expect(frame.querySelector('img')?.getAttribute('src')).toBe('https://cdn.example/plugin.png');
  });

  it('does not hold a source that is already here', () => {
    const { container } = render(<RemoteImage src="data:image/svg+xml,%3Csvg/%3E" size="100%" />);
    expect(container.querySelector('[data-remote-image="loaded"]')).not.toBeNull();
    expect(container.querySelector('.placeholder')).toBeNull();
  });

  it('mounts a previously settled remote source in a single pass without flashing a placeholder', () => {
    const settledUrl = 'https://cdn.example/settled-provider-mark.png';
    const first = render(<RemoteImage src={settledUrl} size={20} />);
    expect(first.container.querySelector('[data-remote-image="loading"]')).not.toBeNull();
    fireEvent.load(first.container.querySelector('img')!);
    expect(first.container.querySelector('[data-remote-image="loaded"]')).not.toBeNull();
    first.unmount();

    const second = render(<RemoteImage src={settledUrl} size={20} />);
    expect(second.container.querySelector('[data-remote-image="loaded"]')).not.toBeNull();
    expect(second.container.querySelector('.placeholder')).toBeNull();
  });

  it('keeps probing a settled masked source so mid-session failures still fall back', () => {
    const probes: HTMLImageElement[] = [];
    const NativeImage = window.Image;
    vi.spyOn(window, 'Image').mockImplementation(function MockImage() {
      const img = new NativeImage();
      probes.push(img);
      return img;
    } as unknown as typeof Image);

    const maskedUrl = 'https://cdn.example/masked-plugin.svg';
    const first = render(
      <MarkArtwork
        artworks={[{ url: maskedUrl, isMono: true }]}
        size={20}
        fallback={<span data-fallback="" />}
      />,
    );
    expect(first.container.querySelector('[data-remote-image="loading"]')).not.toBeNull();
    act(() => {
      probes[0].onload?.(new Event('load'));
    });
    expect(first.container.querySelector('[data-remote-image="loaded"]')).not.toBeNull();
    first.unmount();

    // Second mount starts ready immediately without flashing a placeholder, yet still probes.
    const second = render(
      <MarkArtwork
        artworks={[{ url: maskedUrl, isMono: true }]}
        size={20}
        fallback={<span data-fallback="" />}
      />,
    );
    expect(second.container.querySelector('[data-remote-image="loaded"]')).not.toBeNull();
    expect(second.container.querySelector('.placeholder')).toBeNull();
    expect(probes).toHaveLength(2);

    act(() => {
      probes[1].onerror?.(new Event('error'));
    });
    expect(second.container.querySelector('[data-fallback]')).not.toBeNull();
  });

  it('hands a failed source back, so the next candidate and then the fallback draw', () => {
    const { container } = render(
      <MarkArtwork
        artworks={[{ url: 'https://cdn.example/first.png', isMono: false }, { url: 'https://cdn.example/second.png', isMono: false }]}
        size={20}
        fallback={<span data-fallback="" />}
      />,
    );
    expect(container.querySelector('img')?.getAttribute('src')).toBe('https://cdn.example/first.png');

    fireEvent.error(container.querySelector('img')!);

    const second = container.querySelector('img')!;
    expect(second.getAttribute('src')).toBe('https://cdn.example/second.png');
    expect(container.querySelector('.placeholder')).not.toBeNull();

    fireEvent.error(second);

    expect(container.querySelector('img')).toBeNull();
    expect(container.querySelector('[data-fallback]')).not.toBeNull();
    expect(container.querySelector('.placeholder')).toBeNull();
  });

  it('updates src in place without remounting, coalesces bundled mask probes with failure detection, and resets MarkArtwork failures across candidate transitions', () => {
    const probes: HTMLImageElement[] = [];
    const NativeImage = window.Image;
    vi.spyOn(window, 'Image').mockImplementation(function MockImage() {
      const img = new NativeImage();
      probes.push(img);
      return img;
    } as unknown as typeof Image);

    const firstUrl = 'https://cdn.example/first-recycle.png';
    const secondUrl = 'https://cdn.example/second-recycle.png';
    const { container, rerender } = render(<RemoteImage src={firstUrl} size={20} />);
    const imgNode = container.querySelector('img')!;
    fireEvent.load(imgNode);

    rerender(<RemoteImage src={secondUrl} size={20} />);
    expect(container.querySelector('img')).toBe(imgNode);
    expect(imgNode.getAttribute('src')).toBe(secondUrl);
    expect(container.querySelector('[data-remote-image="loading"]')).not.toBeNull();
    fireEvent.load(imgNode);
    expect(container.querySelector('[data-remote-image="loaded"]')).not.toBeNull();

    // Settled bundled static icons (/lobe-icons/...) remain visible immediately, coalesce
    // concurrent post-paint probes, and still report errors if a later reload fails.
    const staticMasked = '/lobe-icons/openai.svg';
    const firstMasked = render(<RemoteImage src={staticMasked} size={20} isMasked />);
    expect(probes).toHaveLength(1);
    act(() => {
      probes[0].onload?.(new Event('load'));
    });
    expect(firstMasked.container.querySelector('[data-remote-image="loaded"]')).not.toBeNull();
    firstMasked.unmount();

    const onErrorA = vi.fn();
    const onErrorB = vi.fn();
    const concurrentMasked = render(
      <>
        <RemoteImage src={staticMasked} size={20} isMasked onError={onErrorA} />
        <RemoteImage src={staticMasked} size={20} isMasked onError={onErrorB} />
      </>,
    );
    expect(concurrentMasked.container.querySelectorAll('[data-remote-image="loaded"]')).toHaveLength(2);
    expect(probes).toHaveLength(2);
    act(() => {
      probes[1].onerror?.(new Event('error'));
    });
    expect(onErrorA).toHaveBeenCalledTimes(1);
    expect(onErrorB).toHaveBeenCalledTimes(1);
    concurrentMasked.unmount();

    // Switching masked src A -> B never routes an old probe failure for A to B's onError.
    const staleA = 'https://cdn.example/stale-mask-a.svg';
    const freshB = 'https://cdn.example/fresh-mask-b.svg';
    const onErrorStaleA = vi.fn();
    const onErrorFreshB = vi.fn();
    const switched = render(<RemoteImage src={staleA} size={20} isMasked onError={onErrorStaleA} />);
    const probeA = probes[probes.length - 1];
    switched.rerender(<RemoteImage src={freshB} size={20} isMasked onError={onErrorFreshB} />);
    act(() => {
      probeA.onerror?.(new Event('error'));
    });
    expect(onErrorStaleA).not.toHaveBeenCalled();
    expect(onErrorFreshB).not.toHaveBeenCalled();
    switched.unmount();

    // MarkArtwork resets stored failures across A (fails) -> B (succeeds) -> A transitions.
    const markA = [{ url: 'https://cdn.example/retry-a.png', isMono: false }];
    const markB = [{ url: 'https://cdn.example/retry-b.png', isMono: false }];
    const recycled = render(
      <MarkArtwork artworks={markA} size={20} fallback={<span data-fallback="" />} />,
    );
    fireEvent.error(recycled.container.querySelector('img')!);
    expect(recycled.container.querySelector('[data-fallback]')).not.toBeNull();

    recycled.rerender(<MarkArtwork artworks={markB} size={20} fallback={<span data-fallback="" />} />);
    fireEvent.load(recycled.container.querySelector('img')!);
    expect(recycled.container.querySelector('[data-remote-image="loaded"]')).not.toBeNull();

    recycled.rerender(<MarkArtwork artworks={markA} size={20} fallback={<span data-fallback="" />} />);
    expect(recycled.container.querySelector('[data-fallback]')).toBeNull();
    expect(recycled.container.querySelector('img')?.getAttribute('src')).toBe('https://cdn.example/retry-a.png');
  });
});

describe('PageHeader', () => {
  it('renders a text subtitle in a paragraph element', () => {
    render(<PageHeader title="API 接入" subtitle="5 条接入，8 个模型" />);
    const heading = screen.getByRole('heading', { level: 1, name: 'API 接入' });
    expect(heading).toBeTruthy();

    const subtitle = document.querySelector('.terminal-subtitle');
    expect(subtitle?.tagName.toLowerCase()).toBe('p');
    expect(subtitle?.textContent).toBe('5 条接入，8 个模型');
  });

  it('renders a SummaryStrip child under the title without paragraph wrapping', () => {
    const { container } = render(
      <PageHeader title="OAuth 管理">
        <SummaryStrip total="共 6 个" items={[{ label: '正常 4 个', tone: 'healthy' }]} />
      </PageHeader>,
    );

    expect(screen.getByRole('heading', { level: 1, name: 'OAuth 管理' })).toBeTruthy();
    expect(container.querySelector('p.terminal-subtitle')).toBeNull();
    expect(container.querySelector('[class*="summary-strip"]')).not.toBeNull();
    expect(screen.getByText('共 6 个')).toBeTruthy();
  });

  it('renders a rich subtitle node in a div', () => {
    const { container } = render(
      <PageHeader title="OAuth 管理" subtitle={<SummaryStrip total="共 6 个" />} />,
    );

    const subtitle = container.querySelector('.terminal-subtitle');
    expect(subtitle?.tagName.toLowerCase()).toBe('div');
    expect(subtitle?.querySelector('[class*="summary-strip"]')).not.toBeNull();
  });
});

describe('Fold', () => {
  it('mounts folded on first open and flips data-open after animation frames so the transition always plays', () => {
    const frames: FrameRequestCallback[] = [];
    const rafSpy = vi.spyOn(window, 'requestAnimationFrame').mockImplementation((cb) => {
      frames.push(cb);
      return frames.length;
    });
    const cancelSpy = vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(() => undefined);

    try {
      const { rerender } = render(<Fold isOpen={false} id="fold-probe"><span>Guide body</span></Fold>);
      expect(document.getElementById('fold-probe')).toBeNull();

      // Opening for the first time mounts the fold in its closed (0fr) state before flipping data-open.
      rerender(<Fold isOpen id="fold-probe"><span>Guide body</span></Fold>);
      const node = document.getElementById('fold-probe');
      expect(node).not.toBeNull();
      expect(node?.hasAttribute('data-open')).toBe(false);
      expect(frames.length).toBe(1);

      act(() => { frames.shift()?.(16); });
      expect(node?.hasAttribute('data-open')).toBe(false);
      expect(frames.length).toBe(1);

      act(() => { frames.shift()?.(32); });
      expect(node?.hasAttribute('data-open')).toBe(true);

      // Closing removes data-open immediately so the fold animates shut; reopening again waits for frames.
      rerender(<Fold isOpen={false} id="fold-probe"><span>Guide body</span></Fold>);
      expect(node?.hasAttribute('data-open')).toBe(false);

      rerender(<Fold isOpen id="fold-probe"><span>Guide body</span></Fold>);
      expect(node?.hasAttribute('data-open')).toBe(false);
      act(() => { frames.shift()?.(48); });
      act(() => { frames.shift()?.(64); });
      expect(node?.hasAttribute('data-open')).toBe(true);
    } finally {
      rafSpy.mockRestore();
      cancelSpy.mockRestore();
    }
  });

  it('shows immediately with data-open when mounted already open', () => {
    render(<Fold isOpen id="fold-initial-open"><span>Open content</span></Fold>);
    expect(document.getElementById('fold-initial-open')?.hasAttribute('data-open')).toBe(true);
  });
});

describe('InfoHint and SettingRow', () => {
  beforeEach(() => {
    window.localStorage.setItem('omc-lang', 'en');
    resetHintWarmup();
  });

  it('places specific setting explanations on a tap-readable icon button without rendering an inline subtitle', async () => {
    const { container } = renderWithOmc(
      <SettingRow
        label="Time zone"
        hint="Applies to timestamps and calendar-day totals"
        control={<button type="button">UTC</button>}
      />,
    );

    expect(container.querySelector('.setting-desc')).toBeNull();
    const trigger = screen.getByRole('button', { name: 'More info: Time zone' });

    // Touch tap opens and closes the tooltip via Tooltip's `isTapReadable` contract.
    fireEvent.pointerDown(trigger, { pointerType: 'touch' });
    fireEvent.click(trigger);
    expect(await screen.findByText('Applies to timestamps and calendar-day totals')).toBeTruthy();

    fireEvent.pointerDown(trigger, { pointerType: 'touch' });
    fireEvent.click(trigger);
    await waitFor(() => expect(screen.queryByText('Applies to timestamps and calendar-day totals')).toBeNull());
  });

  it('renders nothing when InfoHint has empty content and accepts an explicit accessible label', () => {
    const { container, rerender } = renderWithOmc(<InfoHint content="" target="Time zone" />);
    expect(container.querySelector('button')).toBeNull();

    rerender(<InfoHint content="Shared across views" label="About pricing sync" />);
    expect(screen.getByRole('button', { name: 'About pricing sync' })).toBeTruthy();
  });
});
