import React from 'react';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClientProvider } from '@tanstack/react-query';
import { animate, frame, motion, motionValue } from 'motion/react';
import { describe, expect, it, onTestFinished, vi } from 'vitest';
import { AssistantRuntimeProvider, ThreadPrimitive, useExternalStoreRuntime, type ThreadMessageLike } from '@assistant-ui/react';
import { AppDrawer } from '../src/shared/components/common/AppDrawer';
import { AppModal } from '../src/shared/components/common/AppModal';
import { confirmModal } from '../src/shared/components/feedback';
import { ResponsiveSegmented } from '../src/shared/components/common/ResponsiveSegmented';
import { Switch } from '../src/shared/components/common/Switch';
import { StatTiles } from '../src/shared/components/common/StatTiles';
import { DropdownMenu, DropdownMenuContent, DropdownMenuGroup, DropdownMenuItem, DropdownMenuLabel, DropdownMenuLinkItem, DropdownMenuSeparator, DropdownMenuTrigger } from '../src/shared/components/ui/dropdown-menu';
import { Button } from '../src/shared/components/ui/button';
import { Collapse } from '../src/shared/components/common/Collapse';
import { Select } from '../src/shared/components/ui/select';
import { DeclarativeTabs } from '../src/shared/components/common/DeclarativeTabs';
import { Combobox } from '../src/shared/components/ui/combobox';
import { AutoComplete } from '../src/shared/components/ui/autocomplete';
import { DirectionProvider } from '../src/shared/components/ui/direction';
import { TooltipReadout } from '../src/shared/components/ui/tooltip';
import { Sheet, SheetBody, SheetContent, SheetTitle } from '../src/shared/components/ui/sheet';
import { DataTable } from '../src/shared/components/common/DataTable';
import { Dialog, DialogBody, DialogContent, DialogFooter, DialogHeader, DialogTitle, OVERLAY_Z } from '../src/shared/components/ui/dialog';
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput, InputGroupText, InputGroupTextarea } from '../src/shared/components/ui/input-group';
import { AgentUserMessage } from '../src/features/agent/AgentMessage';
import { I18nProvider } from '../src/shared/i18n';
import { ThemeProvider } from '../src/shared/theme/ThemeContext';
import { StackedColumns, type StackedSeries } from '../src/shared/charts/StackedColumns';
import { InsightsTrendChart } from '../src/features/insights/charts/InsightsTrendChart';
import { FOLDED_ID, type TrendGroup } from '../src/shared/types/insightsCube';
import { DashboardTrendChart } from '../src/shared/charts/DashboardTrendChart';
import { RollingNumber, RollingNumberGroup } from '../src/shared/components/common/RollingNumber';
import { formatCacheRate } from '../src/shared/theme/cacheScale';
import { RoutingPanel } from '../src/features/dashboard/components/routing/RoutingPanel';
import { createPacketPlayer, type PacketRoute } from '../src/features/dashboard/components/routing/routingPackets';
import type { UsageEvent } from '../src/shared/types/usageEvents';
import { LoadingRegion, Placeholder } from '../src/shared/components/common/Placeholder';
import { PAGE_SKELETON_REGISTRY, RouteSkeleton, type RouteLoadingBody } from '../src/shared/components/common/PageLoading';
import { ShellLoading } from '../src/shared/components/common/ShellLoading';
import { ThreadPlaceholder } from '../src/shared/components/workspace/ThreadPlaceholder';
import { ensureAnimationFrameShim, releaseAnimationFramesOnExit } from './support/animationFrame';
import { createTestQueryClient, openSelect, renderWithOmc } from './support/render';
import { installOmcApi, json } from './support/omcApi';

describe('Base UI Select, Tabs, Combobox & AutoComplete contracts', () => {
  it('inherits input direction by default and accepts explicit direction changes', () => {
    const view = renderWithOmc(<AutoComplete aria-label="Direction" />);
    const direction = () => screen.getByRole('combobox', { name: 'Direction' }).getAttribute('dir');
    expect(direction()).toBeNull();
    view.rerender(<AutoComplete aria-label="Direction" dir="ltr" />);
    expect(direction()).toBe('ltr');
    view.rerender(<AutoComplete aria-label="Direction" dir="rtl" />);
    expect(direction()).toBe('rtl');
    view.rerender(<AutoComplete aria-label="Direction" dir={null} />);
    expect(direction()).toBeNull();
  });
  it('keeps an initially empty controlled Select synchronized across external updates and clear', () => {
    function Harness() {
      const [val, setVal] = React.useState<string | undefined>(undefined);
      return (
        <div>
          <button type="button" onClick={() => setVal('claude')}>Set Claude</button>
          <Select
            aria-label="Protocol"
            allowClear
            placeholder="All protocols"
            value={val}
            onChange={(next) => setVal(next)}
            options={[
              { value: 'alpha', label: 'Alpha' },
              { value: 'claude', label: 'Claude' },
            ]}
          />
        </div>
      );
    }
    renderWithOmc(<Harness />);
    const trigger = screen.getByRole('combobox', { name: 'Protocol' });
    expect(trigger.textContent).toContain('All protocols');

    fireEvent.click(screen.getByRole('button', { name: 'Set Claude' }));
    expect(trigger.textContent).toContain('Claude');

    fireEvent.click(screen.getByRole('button', { name: 'Clear' }));
    expect(trigger.textContent).toContain('All protocols');
  });

  it('wraps ungrouped and mixed Select options inside SelectGroup in input order without breaking selection', async () => {
    const onUngroupedChange = vi.fn();
    const ungroupedView = renderWithOmc(
      <Select
        aria-label="Simple scope"
        placeholder="Pick one"
        onChange={onUngroupedChange}
        options={[
          { value: 'alpha', label: 'Alpha' },
          { value: 'beta', label: 'Beta' },
        ]}
      />,
    );

    fireEvent.click(screen.getByRole('combobox', { name: 'Simple scope' }));
    const simpleList = await waitFor(() => {
      const list = document.querySelector<HTMLElement>('[data-slot="select-list"]');
      expect(list).not.toBeNull();
      return list!;
    });
    expect(simpleList.querySelectorAll(':scope > [data-slot="select-item"]')).toHaveLength(0);
    const simpleGroups = simpleList.querySelectorAll<HTMLElement>(':scope > [data-slot="select-group"]');
    expect(simpleGroups).toHaveLength(1);
    expect(simpleGroups[0].querySelector('[data-slot="select-group-label"]')).toBeNull();
    expect(
      Array.from(simpleGroups[0].querySelectorAll('[role="option"]')).map((node) => node.textContent?.trim()),
    ).toEqual(['Alpha', 'Beta']);

    fireEvent.click(screen.getByRole('option', { name: 'Beta' }));
    expect(onUngroupedChange).toHaveBeenCalledWith('beta', { value: 'beta', label: 'Beta' });
    ungroupedView.unmount();

    const onMixedChange = vi.fn();
    renderWithOmc(
      <Select
        aria-label="Mixed scope"
        placeholder="Pick mixed"
        onChange={onMixedChange}
        options={[
          { value: 'auto', label: 'Auto' },
          { value: 'fast', label: 'Fast' },
          {
            label: 'Providers',
            options: [
              { value: 'openai', label: 'OpenAI' },
              { value: 'claude', label: 'Claude' },
            ],
          },
          { value: 'custom', label: 'Custom' },
          {
            label: 'Fallback',
            options: [{ value: 'local', label: 'Local' }],
          },
        ]}
      />,
    );

    const mixedTrigger = screen.getByRole('combobox', { name: 'Mixed scope' });
    fireEvent.click(mixedTrigger);
    const mixedList = await waitFor(() => {
      const list = document.querySelector<HTMLElement>('[data-slot="select-list"]');
      expect(list).not.toBeNull();
      return list!;
    });
    expect(mixedList.querySelectorAll(':scope > [data-slot="select-item"]')).toHaveLength(0);
    const mixedGroups = Array.from(mixedList.querySelectorAll<HTMLElement>(':scope > [data-slot="select-group"]'));
    expect(mixedGroups).toHaveLength(4);

    const groupSummary = mixedGroups.map((group) => {
      const label = group.querySelector<HTMLElement>('[data-slot="select-group-label"]');
      return {
        label: label?.textContent?.trim() ?? null,
        labelledByMatches: label ? group.getAttribute('aria-labelledby') === label.id : group.getAttribute('aria-labelledby') === null,
        options: Array.from(group.querySelectorAll('[role="option"]')).map((node) => node.textContent?.trim()),
      };
    });
    expect(groupSummary).toEqual([
      { label: null, labelledByMatches: true, options: ['Auto', 'Fast'] },
      { label: 'Providers', labelledByMatches: true, options: ['OpenAI', 'Claude'] },
      { label: null, labelledByMatches: true, options: ['Custom'] },
      { label: 'Fallback', labelledByMatches: true, options: ['Local'] },
    ]);

    fireEvent.click(screen.getByRole('option', { name: 'Custom' }));
    expect(onMixedChange).toHaveBeenCalledWith('custom', { value: 'custom', label: 'Custom' });
    expect(mixedTrigger.textContent).toContain('Custom');
  });

  it('keeps requestAnimationFrame and Select opening alive after fake-interval timers tear down mid-frame', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] });
    try {
      window.requestAnimationFrame(() => {});
    } finally {
      vi.useRealTimers();
    }

    let phaseOneRafFired = false;
    window.requestAnimationFrame(() => { phaseOneRafFired = true; });
    await waitFor(() => expect(phaseOneRafFired).toBe(true));

    vi.useFakeTimers({ shouldAdvanceTime: true });
    let animatedView: ReturnType<typeof renderWithOmc> | undefined;
    try {
      frame.update(() => {});
      animatedView = renderWithOmc(
        <motion.div initial={{ opacity: 0 }} animate={{ opacity: 1 }}>Animated</motion.div>,
      );
    } finally {
      animatedView?.unmount();
      vi.useRealTimers();
    }

    let phaseTwoRafFired = false;
    let siblingCancelledInSameBatchRan = false;
    let siblingHandle = 0;
    window.requestAnimationFrame(() => {
      phaseTwoRafFired = true;
      window.cancelAnimationFrame(siblingHandle);
    });
    siblingHandle = window.requestAnimationFrame(() => {
      siblingCancelledInSameBatchRan = true;
    });
    await waitFor(() => expect(phaseTwoRafFired).toBe(true));
    expect(siblingCancelledInSameBatchRan).toBe(false);

    // A multi-frame Motion animation still running when file cleanup releases the rAF timer must
    // finish its scheduled batch rather than leaving motion-dom's batcher wedged with runNextFrame=true.
    const progress = motionValue(0);
    const controls = animate(progress, 1, { duration: 0.7 });
    releaseAnimationFramesOnExit();
    ensureAnimationFrameShim();
    let motionFrameFired = false;
    frame.update(() => { motionFrameFired = true; });
    await waitFor(() => expect(motionFrameFired).toBe(true));
    controls.stop();

    const selectView = renderWithOmc(
      <Select
        aria-label="Recovered select"
        placeholder="Pick one"
        options={[
          { value: 'codex', label: 'Codex' },
          { value: 'claude', label: 'Claude' },
        ]}
      />,
    );
    const trigger = screen.getByRole('combobox', { name: 'Recovered select' });
    const listbox = await openSelect(trigger);
    fireEvent.click(within(listbox).getByRole('option', { name: 'Codex' }));
    await waitFor(() => expect(trigger.getAttribute('aria-expanded')).toBe('false'));

    // Pointer mousedown still relies on requestAnimationFrame in Base UI and must recover too.
    fireEvent.mouseDown(trigger);
    await waitFor(() => expect(trigger.getAttribute('aria-expanded')).toBe('true'));
    fireEvent.click(await screen.findByRole('option', { name: 'Claude' }));
    expect(trigger.textContent).toContain('Claude');
    selectView.unmount();
  });

  it('reports trigger expanded state immediately when openSelect fails to open a Select', async () => {
    renderWithOmc(
      <Select
        aria-label="Locked select"
        placeholder="Pick one"
        open={false}
        options={[{ value: 'codex', label: 'Codex' }]}
      />,
    );
    const trigger = screen.getByRole('combobox', { name: 'Locked select' });
    await expect(openSelect(trigger)).rejects.toThrow(
      /Select "Locked select" failed to expand after click \(aria-expanded=false/,
    );
  });

  it('renders DropdownMenuGroup, DropdownMenuLabel, and DropdownMenuLinkItem with expected slots and semantics', async () => {
    const onLinkClick = vi.fn((event: React.MouseEvent<HTMLAnchorElement>) => {
      event.preventDefault();
    });
    const onStayOpenClick = vi.fn((event: React.MouseEvent<HTMLAnchorElement>) => {
      event.preventDefault();
    });
    const onOpenChange = vi.fn();

    renderWithOmc(
      <DropdownMenu onOpenChange={onOpenChange}>
        <DropdownMenuTrigger render={<button type="button">Row actions</button>} />
        <DropdownMenuContent>
          <DropdownMenuGroup>
            <DropdownMenuLabel>Resources</DropdownMenuLabel>
            <DropdownMenuItem>Edit</DropdownMenuItem>
            <DropdownMenuLinkItem
              href="https://example.com/docs"
              target="_blank"
              rel="noopener noreferrer"
              icon={<span data-testid="docs-icon">icon</span>}
              onClick={onLinkClick}
            >
              Documentation
            </DropdownMenuLinkItem>
            <DropdownMenuLinkItem
              href="https://example.com/status"
              target="_blank"
              rel="noopener noreferrer"
              closeOnClick={false}
              onClick={onStayOpenClick}
            >
              Status page
            </DropdownMenuLinkItem>
          </DropdownMenuGroup>
          <DropdownMenuSeparator />
          <DropdownMenuGroup>
            <DropdownMenuLabel>Danger</DropdownMenuLabel>
            <DropdownMenuItem danger>Delete</DropdownMenuItem>
          </DropdownMenuGroup>
        </DropdownMenuContent>
      </DropdownMenu>,
    );

    const trigger = screen.getByRole('button', { name: 'Row actions' });
    fireEvent.click(trigger);

    const content = await waitFor(() => {
      const node = document.querySelector<HTMLElement>('[data-slot="dropdown-menu-content"]');
      expect(node).not.toBeNull();
      return node!;
    });

    const groups = Array.from(content.querySelectorAll<HTMLElement>('[data-slot="dropdown-menu-group"]'));
    expect(groups).toHaveLength(2);
    for (const [index, expectedLabel] of ['Resources', 'Danger'].entries()) {
      const group = groups[index]!;
      const label = group.querySelector<HTMLElement>('[data-slot="dropdown-menu-label"]');
      expect(group.getAttribute('role')).toBe('group');
      expect(label).not.toBeNull();
      expect(label?.textContent?.trim()).toBe(expectedLabel);
      expect(label?.id).toBeTruthy();
      expect(group.getAttribute('aria-labelledby')).toBe(label?.id);
    }

    const docsLink = screen.getByRole('menuitem', { name: 'Documentation' });
    expect(docsLink.tagName.toLowerCase()).toBe('a');
    expect(docsLink.getAttribute('data-slot')).toBe('dropdown-menu-link-item');
    expect(docsLink.getAttribute('href')).toBe('https://example.com/docs');
    expect(docsLink.getAttribute('target')).toBe('_blank');
    expect(docsLink.getAttribute('rel')).toBe('noopener noreferrer');
    expect(docsLink.querySelector('[data-testid="docs-icon"]')).not.toBeNull();

    // closeOnClick={false} keeps the menu open when clicked.
    fireEvent.click(screen.getByRole('menuitem', { name: 'Status page' }));
    expect(onStayOpenClick).toHaveBeenCalledTimes(1);
    expect(document.querySelector('[data-slot="dropdown-menu-content"]')).not.toBeNull();

    // Default closeOnClick={true} closes the menu after clicking a link item.
    fireEvent.click(docsLink);
    expect(onLinkClick).toHaveBeenCalledTimes(1);
    expect(onOpenChange).toHaveBeenLastCalledWith(false);
  });

  it('retains visited Tabs panel state when destroyOnHidden is false and discards it when true', () => {
    function CounterPanel({ label }: { label: string }) {
      const [count, setCount] = React.useState(0);
      return (
        <button type="button" onClick={() => setCount((c) => c + 1)}>
          {label}: {count}
        </button>
      );
    }
    const { rerender } = renderWithOmc(
      <DeclarativeTabs
        defaultActiveKey="tail"
        items={[
          { key: 'tail', label: 'Tail', children: <CounterPanel label="Tail count" /> },
          { key: 'errors', label: 'Errors', children: <CounterPanel label="Error count" /> },
        ]}
      />,
    );

    // Lazy initial mount: inactive Errors panel is not mounted before first visit.
    expect(screen.queryByRole('button', { name: /Error count/ })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: 'Tail count: 0' }));
    expect(screen.getByRole('button', { name: 'Tail count: 1' })).toBeTruthy();

    fireEvent.click(screen.getByRole('tab', { name: 'Errors' }));
    expect(screen.getByRole('button', { name: 'Error count: 0' })).toBeTruthy();

    fireEvent.click(screen.getByRole('tab', { name: 'Tail' }));
    expect(screen.getByRole('button', { name: 'Tail count: 1' })).toBeTruthy();

    rerender(
      <DeclarativeTabs
        destroyOnHidden
        defaultActiveKey="tail"
        items={[
          { key: 'tail', label: 'Tail', children: <CounterPanel label="Tail count" /> },
          { key: 'errors', label: 'Errors', children: <CounterPanel label="Error count" /> },
        ]}
      />,
    );
    fireEvent.click(screen.getByRole('tab', { name: 'Errors' }));
    fireEvent.click(screen.getByRole('tab', { name: 'Tail' }));
    expect(screen.getByRole('button', { name: 'Tail count: 0' })).toBeTruthy();
  });

  it('wires aria-activedescendant on Combobox and AutoComplete and ignores Enter during IME composition', async () => {
    const onComboChange = vi.fn();
    const onAutoSelect = vi.fn();
    renderWithOmc(
      <div>
        <Combobox
          aria-label="Model picker"
          showSearch
          open
          options={[
            { value: 'gpt-5', label: 'GPT-5' },
            { value: 'claude-4', label: 'Claude 4' },
          ]}
          onChange={onComboChange}
        />
        <AutoComplete
          aria-label="Alias target"
          value="g"
          options={[
            { value: 'gpt-5', label: 'GPT-5' },
            { value: 'gemini', label: 'Gemini' },
          ]}
          onSelect={onAutoSelect}
        />
      </div>,
    );

    const searchInput = await screen.findByRole('combobox', { name: 'Model picker search' });
    const firstOptId = searchInput.getAttribute('aria-activedescendant');
    expect(firstOptId).toBeTruthy();
    expect(document.getElementById(firstOptId!)?.textContent).toContain('GPT-5');

    fireEvent.keyDown(searchInput, { key: 'ArrowDown' });
    const secondOptId = searchInput.getAttribute('aria-activedescendant');
    expect(secondOptId).toBeTruthy();
    expect(secondOptId).not.toBe(firstOptId);
    expect(document.getElementById(secondOptId!)?.textContent).toContain('Claude 4');

    // IME composition confirmation must not commit the highlighted option.
    fireEvent.keyDown(searchInput, { key: 'Enter', isComposing: true });
    expect(onComboChange).not.toHaveBeenCalled();

    fireEvent.keyDown(searchInput, { key: 'Enter' });
    expect(onComboChange).toHaveBeenCalledWith('claude-4', expect.objectContaining({ value: 'claude-4' }));

    const autoInput = screen.getByRole('combobox', { name: 'Alias target' });
    fireEvent.focus(autoInput);
    await waitFor(() => expect(autoInput.getAttribute('aria-expanded')).toBe('true'));
    const autoActiveId = autoInput.getAttribute('aria-activedescendant');
    expect(autoActiveId).toBeTruthy();
    expect(document.getElementById(autoActiveId!)?.textContent).toContain('GPT-5');

    fireEvent.keyDown(autoInput, { key: 'Enter', isComposing: true });
    expect(onAutoSelect).not.toHaveBeenCalled();
  });

  it('supports Combobox tags creation, grouped options, and inline tags without wiping on Escape', async () => {
    function TagsHarness() {
      const [popupTags, setPopupTags] = React.useState<string[]>(['text']);
      const [inlineTags, setInlineTags] = React.useState<string[]>(['alpha']);
      return (
        <div>
          <Combobox<string[]>
            aria-label="Modalities"
            mode="tags"
            value={popupTags}
            tokenSeparators={[',']}
            options={[
              {
                label: 'Core',
                options: [
                  { value: 'text', label: 'Text' },
                  { value: 'image', label: 'Image' },
                ],
              },
            ]}
            onChange={(next) => setPopupTags(next)}
          />
          <Combobox<string[]>
            aria-label="Inline words"
            mode="tags"
            open={false}
            tokenSeparators={[',']}
            value={inlineTags}
            onChange={(next) => setInlineTags(next)}
          />
        </div>
      );
    }
    renderWithOmc(<TagsHarness />);

    const trigger = screen.getByRole('combobox', { name: 'Modalities' });
    fireEvent.click(trigger);

    const searchInput = await screen.findByRole('combobox', { name: 'Modalities search' });
    expect(screen.getByText('Core')).toBeTruthy();

    // Enter commits a custom tag via the highlighted add row.
    fireEvent.change(searchInput, { target: { value: 'audio' } });
    fireEvent.keyDown(searchInput, { key: 'Enter' });
    await waitFor(() => expect(trigger.textContent).toContain('audio'));

    // Token separators split and commit multiple custom tags immediately.
    fireEvent.change(searchInput, { target: { value: 'video,pdf' } });
    await waitFor(() => {
      expect(trigger.textContent).toContain('video');
      expect(trigger.textContent).toContain('pdf');
    });

    // Inline tags (open={false}) commits on separator/Enter and preserves existing tags on Escape.
    const inlineInput = screen.getByRole('combobox', { name: 'Inline words' });
    fireEvent.change(inlineInput, { target: { value: 'beta,' } });
    await waitFor(() => expect(screen.getByRole('button', { name: 'Remove beta' })).toBeTruthy());

    fireEvent.keyDown(inlineInput, { key: 'Escape' });
    expect(screen.getByRole('button', { name: 'Remove alpha' })).toBeTruthy();
    expect(screen.getByRole('button', { name: 'Remove beta' })).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Remove beta' }));
    expect(screen.queryByRole('button', { name: 'Remove beta' })).toBeNull();
  });

  it('supports uncontrolled AutoComplete defaultValue, allowClear, onSelect, and Escape isolation inside AppModal', async () => {
    installOmcApi();
    const onAutoSelect = vi.fn();
    function ModalHarness() {
      const [modalOpen, setModalOpen] = React.useState(true);
      const [comboVal, setComboVal] = React.useState<string | undefined>(undefined);
      return (
        <AppModal open={modalOpen} title="Overlay Escape check" onCancel={() => setModalOpen(false)}>
          <Combobox<string>
            aria-label="Modal combobox"
            value={comboVal}
            options={[
              { value: 'a', label: 'Alpha' },
              { value: 'b', label: 'Beta' },
            ]}
            onChange={(next) => setComboVal(next)}
          />
          <AutoComplete
            aria-label="Modal autocomplete"
            defaultValue="gpt"
            allowClear
            options={[
              { value: 'gpt-5', label: 'GPT-5' },
              { value: 'gpt-4o', label: 'GPT-4o' },
            ]}
            onSelect={onAutoSelect}
          />
        </AppModal>
      );
    }
    renderWithOmc(<ModalHarness />);

    // Opening Combobox inside AppModal: first Escape from the focused search input closes only the Combobox popup, keeping AppModal open.
    const comboTrigger = screen.getByRole('combobox', { name: 'Modal combobox' });
    fireEvent.click(comboTrigger);
    await waitFor(() => expect(document.querySelector('[data-slot="combobox-content"][data-open]')).not.toBeNull());
    const comboSearch = await screen.findByRole('combobox', { name: /Modal combobox search/i });
    comboSearch.focus();
    expect(document.activeElement).toBe(comboSearch);

    fireEvent.keyDown(comboSearch, { key: 'Escape' });
    await waitFor(() => expect(document.querySelector('[data-slot="combobox-content"][data-open]')).toBeNull());
    expect(document.querySelector('[data-slot="dialog-content"][data-open]')).not.toBeNull();

    // Opening AutoComplete inside AppModal: Escape from the focused input closes only the popup and preserves the typed value.
    const autoInput = screen.getByRole('combobox', { name: 'Modal autocomplete' }) as HTMLInputElement;
    expect(autoInput.value).toBe('gpt');
    act(() => {
      autoInput.focus();
    });
    expect(document.activeElement).toBe(autoInput);
    await waitFor(() => expect(autoInput.getAttribute('aria-expanded')).toBe('true'));

    fireEvent.keyDown(autoInput, { key: 'Escape' });
    await waitFor(() => expect(autoInput.getAttribute('aria-expanded')).toBe('false'));
    expect(autoInput.value).toBe('gpt');
    expect(document.querySelector('[data-slot="dialog-content"][data-open]')).not.toBeNull();

    // Selecting an option updates uncontrolled value and invokes onSelect; allowClear resets it.
    fireEvent.pointerDown(autoInput);
    fireEvent.click(autoInput);
    fireEvent.click(await screen.findByRole('option', { name: 'GPT-5' }));
    expect(autoInput.value).toBe('gpt-5');
    expect(onAutoSelect).toHaveBeenCalledWith('gpt-5', expect.objectContaining({ value: 'gpt-5' }));

    fireEvent.click(screen.getByRole('button', { name: 'Clear' }));
    expect(autoInput.value).toBe('');

    // Once popups are closed, Escape dismisses the enclosing AppModal without wiping input text.
    fireEvent.change(autoInput, { target: { value: 'custom-value' } });
    fireEvent.keyDown(autoInput, { key: 'Escape' });
    await waitFor(() => expect(document.querySelector('[data-slot="dialog-content"][data-open]')).toBeNull());
    expect(autoInput.value).toBe('custom-value');
  });

  it('preserves hook order when toggling tags open prop, allows single-select replacement at maxCount=1, and exposes a keyboard-focusable Clear button', async () => {
    const onSingleChange = vi.fn();
    function Harness() {
      const [tagsOpen, setTagsOpen] = React.useState<boolean | undefined>(false);
      const [singleVal, setSingleVal] = React.useState<string | undefined>('a');
      return (
        <div>
          <button type="button" onClick={() => setTagsOpen((prev) => (prev === false ? true : false))}>
            Toggle tags mode
          </button>
          <Combobox<string[]>
            mode="tags"
            open={tagsOpen}
            aria-label="Dynamic tags"
            value={['one']}
            options={[{ value: 'one', label: 'One' }, { value: 'two', label: 'Two' }]}
            onChange={() => undefined}
          />
          <Combobox<string | undefined>
            aria-label="Single bounded"
            allowClear
            showSearch={false}
            maxCount={1}
            value={singleVal}
            options={[{ value: 'a', label: 'Alpha' }, { value: 'b', label: 'Beta' }]}
            onChange={(next) => {
              setSingleVal(next);
              onSingleChange(next);
            }}
          />
        </div>
      );
    }

    renderWithOmc(<Harness />);

    // Toggling `open` from false -> true -> false on a tags Combobox must not violate React hook order.
    const toggleBtn = screen.getByRole('button', { name: 'Toggle tags mode' });
    fireEvent.click(toggleBtn);
    await waitFor(() => expect(document.querySelector('[data-slot="combobox-content"][data-open]')).not.toBeNull());
    fireEvent.click(toggleBtn);
    await waitFor(() => expect(document.querySelector('[data-slot="combobox-inline-tags"]')).not.toBeNull());

    // Single-select with maxCount={1} allows replacing the current selection.
    const singleTrigger = screen.getByRole('combobox', { name: 'Single bounded' });
    fireEvent.click(singleTrigger);
    const betaOption = await screen.findByRole('option', { name: 'Beta' });
    expect(betaOption.getAttribute('aria-disabled')).not.toBe('true');
    fireEvent.click(betaOption);
    expect(onSingleChange).toHaveBeenLastCalledWith('b');

    // Clear control is a native focusable button outside the trigger, not nested inside it.
    const clearBtn = screen.getByRole('button', { name: 'Clear' });
    expect(clearBtn.tagName).toBe('BUTTON');
    expect(clearBtn.getAttribute('data-slot')).toBe('combobox-clear');
    expect(singleTrigger.contains(clearBtn)).toBe(false);
    expect(clearBtn.getAttribute('tabindex')).not.toBe('-1');
    clearBtn.focus();
    expect(document.activeElement).toBe(clearBtn);
    fireEvent.click(clearBtn);
    expect(onSingleChange).toHaveBeenLastCalledWith(undefined);
    expect(document.activeElement).toBe(singleTrigger);
  });

  it('applies caller className and style to the outer Combobox control wrapper without duplicating them on the trigger', () => {
    const { container } = renderWithOmc(
      <div className="request-filters">
        <Combobox<string[]>
          mode="multiple"
          aria-label="Model"
          className="req-facet-select"
          style={{ maxWidth: 280 }}
          allowClear
          value={['gpt-5']}
          options={[{ value: 'gpt-5', label: 'GPT-5' }]}
        />
        <Combobox<string>
          aria-label="Fixed width"
          className="w-48"
          value="a"
          options={[{ value: 'a', label: 'Alpha' }]}
        />
      </div>,
    );

    const toolbar = container.querySelector('.request-filters')!;
    const facetControl = toolbar.children[0] as HTMLElement;
    const facetTrigger = screen.getByRole('combobox', { name: 'Model' });
    const clearBtn = screen.getByRole('button', { name: 'Clear' });

    expect(facetControl.getAttribute('data-slot')).toBe('combobox-control');
    expect(facetControl.classList.contains('req-facet-select')).toBe(true);
    expect(facetControl.style.maxWidth).toBe('280px');
    expect(facetControl.contains(facetTrigger)).toBe(true);
    expect(facetControl.contains(clearBtn)).toBe(true);
    expect(facetTrigger.classList.contains('req-facet-select')).toBe(false);

    const fixedControl = screen.getByRole('combobox', { name: 'Fixed width' }).closest<HTMLElement>('[data-slot="combobox-control"]')!;
    expect(fixedControl.classList.contains('w-48')).toBe(true);
    expect(fixedControl.classList.contains('w-full')).toBe(false);
  });

  it('keeps virtualized Combobox scroll position on pointerLeave, stabilizes list across filtering, and scrolls to deep selection on reopen', async () => {
    const origClientHeight = Object.getOwnPropertyDescriptor(Element.prototype, 'clientHeight');
    const origClientWidth = Object.getOwnPropertyDescriptor(Element.prototype, 'clientWidth');
    const origScrollHeight = Object.getOwnPropertyDescriptor(Element.prototype, 'scrollHeight');
    const origOffsetHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetHeight');
    const origScrollTo = Element.prototype.scrollTo;

    let mockListHeight = 300;
    Object.defineProperty(Element.prototype, 'clientHeight', {
      configurable: true,
      get() {
        if ((this as Element).getAttribute?.('data-slot') === 'combobox-list') return mockListHeight;
        return origClientHeight?.get ? origClientHeight.get.call(this) : 0;
      },
    });
    Object.defineProperty(Element.prototype, 'clientWidth', {
      configurable: true,
      get() {
        if ((this as Element).getAttribute?.('data-slot') === 'combobox-list') return 240;
        return origClientWidth?.get ? origClientWidth.get.call(this) : 0;
      },
    });
    Object.defineProperty(Element.prototype, 'scrollHeight', {
      configurable: true,
      get() {
        if ((this as Element).getAttribute?.('data-slot') === 'combobox-list') return 4200;
        return origScrollHeight?.get ? origScrollHeight.get.call(this) : 0;
      },
    });
    Object.defineProperty(HTMLElement.prototype, 'offsetHeight', {
      configurable: true,
      get() {
        const slot = this.getAttribute?.('data-slot');
        if (slot === 'combobox-item') return 32;
        if (slot === 'combobox-group-label') return 30;
        return origOffsetHeight?.get ? origOffsetHeight.get.call(this) : 0;
      },
    });
    Element.prototype.scrollTo = function (options?: ScrollToOptions | number, y?: number) {
      const next =
        typeof options === 'object' && options !== null && typeof options.top === 'number'
          ? options.top
          : typeof options === 'number' && typeof y === 'number'
            ? y
            : undefined;
      if (next !== undefined && next !== this.scrollTop) {
        this.scrollTop = next;
        queueMicrotask(() => this.dispatchEvent(new Event('scroll')));
      }
    };

    try {
      const options = [
        {
          label: 'Built-in',
          options: [
            { value: 'builtin-0', label: 'System Sans' },
            { value: 'builtin-1', label: 'System Mono' },
          ],
        },
        {
          label: 'Local',
          options: Array.from({ length: 120 }, (_, i) => ({
            value: `local-${String(i).padStart(3, '0')}`,
            label: `Local Font ${String(i).padStart(3, '0')}`,
          })),
        },
      ];

      function VirtualHarness() {
        const [val, setVal] = React.useState<string>('builtin-0');
        return (
          <Combobox<string>
            aria-label="Font family"
            value={val}
            options={options}
            onChange={(next) => setVal(next)}
          />
        );
      }

      renderWithOmc(<VirtualHarness />);
      const trigger = screen.getByRole('combobox', { name: 'Font family' });
      fireEvent.click(trigger);

      const list = await waitFor(() => {
        const node = document.querySelector<HTMLElement>('[data-slot="combobox-list"]');
        expect(node).not.toBeNull();
        return node!;
      });

      // Scroll down, hover a visible item, then leave it (e.g. moving onto the scrollbar).
      list.scrollTop = 1200;
      fireEvent.scroll(list);
      const midItem = await screen.findByRole('option', { name: 'Local Font 038' });
      fireEvent.mouseMove(midItem);
      fireEvent.pointerLeave(midItem, { pointerType: 'mouse', relatedTarget: list });

      await waitFor(() => expect(screen.queryByRole('option', { name: 'Local Font 038' })).not.toBeNull());
      expect(list.scrollTop).toBe(1200);

      // Filtering below the 80-row threshold and clearing must keep the virtualized renderer mounted.
      const virtualCanvas = list.firstElementChild;
      const search = screen.getByRole('combobox', { name: 'Font family search' });
      fireEvent.change(search, { target: { value: 'Local Font 110' } });
      const filteredOption = await screen.findByRole('option', { name: 'Local Font 110' });
      expect(filteredOption.getAttribute('data-index')).toBe('1');
      expect(document.querySelector('[data-slot="combobox-list"]')).toBe(list);
      expect(list.firstElementChild).toBe(virtualCanvas);
      fireEvent.change(search, { target: { value: '' } });
      expect(document.querySelector('[data-slot="combobox-list"]')).toBe(list);
      expect(list.firstElementChild).toBe(virtualCanvas);

      // Select a deep option, close, and reopen: the virtualized list must scroll to that selection instead of snapping to 0.
      fireEvent.change(search, { target: { value: 'Local Font 110' } });
      fireEvent.click(await screen.findByRole('option', { name: 'Local Font 110' }));
      expect(trigger.textContent).toContain('Local Font 110');

      fireEvent.click(trigger);
      const reopenedList = await waitFor(() => {
        const node = document.querySelector<HTMLElement>('[data-slot="combobox-list"]');
        expect(node).not.toBeNull();
        return node!;
      });
      await waitFor(() => expect(reopenedList.scrollTop).toBeGreaterThan(2000));
      expect(await screen.findByRole('option', { name: 'Local Font 110' })).toBeTruthy();

      // Close first combobox, then verify a short viewport keeps the first option visible rather than jumping to the leading header.
      fireEvent.click(trigger);
      mockListHeight = 32;
      renderWithOmc(
        <Combobox<string>
          virtual
          listHeight={32}
          aria-label="Short list"
          value="builtin-1"
          options={options}
        />,
      );
      fireEvent.click(screen.getByRole('combobox', { name: 'Short list' }));
      const shortList = await waitFor(() => {
        const node = document.querySelector<HTMLElement>('[data-slot="combobox-list"]');
        expect(node).not.toBeNull();
        return node!;
      });
      await waitFor(() => expect(shortList.scrollTop).toBe(62));
      const shortSearch = screen.getByRole('combobox', { name: 'Short list search' });
      fireEvent.keyDown(shortSearch, { key: 'ArrowUp' });
      await waitFor(() => expect(shortList.scrollTop).toBe(30));
    } finally {
      if (origClientHeight) Object.defineProperty(Element.prototype, 'clientHeight', origClientHeight);
      if (origClientWidth) Object.defineProperty(Element.prototype, 'clientWidth', origClientWidth);
      if (origScrollHeight) Object.defineProperty(Element.prototype, 'scrollHeight', origScrollHeight);
      if (origOffsetHeight) Object.defineProperty(HTMLElement.prototype, 'offsetHeight', origOffsetHeight);
      Element.prototype.scrollTo = origScrollTo;
    }
  });

  it('layers AppModal above AppDrawer even when the modal portal mounted first', () => {
    installOmcApi();
    let setModalOpen!: (open: boolean) => void;
    let setDrawerOpen!: (open: boolean) => void;
    const Host = () => {
      const [modalOpen, _setModalOpen] = React.useState(true);
      const [drawerOpen, _setDrawerOpen] = React.useState(false);
      setModalOpen = _setModalOpen;
      setDrawerOpen = _setDrawerOpen;
      return (
        <>
          <AppModal open={modalOpen} title="First modal" onCancel={() => _setModalOpen(false)}>
            modal body
          </AppModal>
          <AppDrawer open={drawerOpen} widthKey="test_stacking" title="Later drawer" onClose={() => _setDrawerOpen(false)}>
            drawer body
          </AppDrawer>
        </>
      );
    };
    renderWithOmc(<Host />);

    // Close modal (kept mounted via keepMounted), open drawer later, then reopen modal.
    act(() => setModalOpen(false));
    act(() => setDrawerOpen(true));
    act(() => setModalOpen(true));

    const sheet = document.querySelector<HTMLElement>('[data-slot="sheet-content"]')!;
    const dialogBackdrop = document.querySelector<HTMLElement>('[data-slot="dialog-backdrop"]')!;
    const dialogViewport = document.querySelector<HTMLElement>('[data-slot="dialog-viewport"]')!;
    expect(Number(dialogBackdrop.style.zIndex)).toBeGreaterThan(Number(sheet.style.zIndex));
    expect(Number(dialogViewport.style.zIndex)).toBeGreaterThan(Number(dialogBackdrop.style.zIndex));

    // Pressing Escape dismisses only the top modal and keeps the underlying drawer open.
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(document.querySelector('[data-slot="dialog-content"][data-open]')).toBeNull();
    expect(document.querySelector('[data-slot="sheet-content"][data-open]')).not.toBeNull();

    // A second Escape dismisses the now-topmost drawer.
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(document.querySelector('[data-slot="sheet-content"][data-open]')).toBeNull();
  });

  it('dismisses only the topmost sibling ConfirmDialogHost or equal-zIndex AppModal on Escape', () => {
    installOmcApi();
    let setDrawerOpen!: (open: boolean) => void;
    const Host = () => {
      const [drawerOpen, _setDrawerOpen] = React.useState(true);
      const [firstModalOpen, setFirstModalOpen] = React.useState(true);
      const [secondModalOpen, setSecondModalOpen] = React.useState(true);
      setDrawerOpen = _setDrawerOpen;
      return (
        <>
          <AppDrawer open={drawerOpen} widthKey="test_confirm_stack" title="Base drawer" onClose={() => _setDrawerOpen(false)}>
            drawer body
          </AppDrawer>
          <AppModal open={firstModalOpen} title="Lower modal" onCancel={() => setFirstModalOpen(false)}>
            lower modal
          </AppModal>
          <AppModal open={secondModalOpen} title="Upper modal" onCancel={() => setSecondModalOpen(false)}>
            upper modal
          </AppModal>
        </>
      );
    };
    renderWithOmc(<Host />);

    act(() => {
      confirmModal({ title: 'Confirm action' });
    });

    const confirmAlert = screen.getByRole('alertdialog', { name: 'Confirm action' });
    expect(confirmAlert.getAttribute('data-slot')).toBe('alert-dialog-content');
    expect(screen.queryByRole('dialog', { name: 'Confirm action' })).toBeNull();

    // Escape closes ConfirmDialogHost (1081) without closing either modal or the drawer.
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(document.querySelector('[data-slot="alert-dialog-content"][data-open]')).toBeNull();
    expect(document.querySelectorAll('[data-slot="dialog-content"][data-open]')).toHaveLength(2);
    expect(document.querySelector('[data-slot="sheet-content"][data-open]')).not.toBeNull();

    // Next Escape closes only the later-DOM equal-zIndex modal ("Upper modal"), keeping "Lower modal" open.
    fireEvent.keyDown(document, { key: 'Escape' });
    const remainingDialogs = [...document.querySelectorAll('[data-slot="dialog-content"][data-open]')];
    expect(remainingDialogs).toHaveLength(1);
    expect(remainingDialogs[0].textContent).toContain('Lower modal');
    expect(document.querySelector('[data-slot="sheet-content"][data-open]')).not.toBeNull();

    // Next Escape closes "Lower modal", leaving only the drawer open.
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(document.querySelector('[data-slot="dialog-content"][data-open]')).toBeNull();
    expect(document.querySelector('[data-slot="sheet-content"][data-open]')).not.toBeNull();
    act(() => setDrawerOpen(false));
  });

  it('positions AppModal close with the absolute class without inline style, and forwards SheetContent ref with SheetTitle naming', () => {
    installOmcApi();
    const objectRef = React.createRef<HTMLDivElement>();
    const callbackNodes: Array<HTMLDivElement | null> = [];
    const callbackCleanup = vi.fn();

    const modalSurface = renderWithOmc(
      <AppModal open title="Inspect modal" onCancel={vi.fn()}>
        modal body
      </AppModal>,
    );
    const closeButton = screen.getByRole('button', { name: 'Close' });
    expect(closeButton.classList.contains('absolute')).toBe(true);
    expect(closeButton.classList.contains('position-absolute')).toBe(false);
    expect(closeButton.style.position).toBe('');
    modalSurface.unmount();

    const objectSheetSurface = renderWithOmc(
      <Sheet open>
        <SheetContent ref={objectRef} side="right" destroyOnHidden>
          <SheetTitle className="sr-only">Sheet controls</SheetTitle>
          <SheetBody>sheet body</SheetBody>
        </SheetContent>
      </Sheet>,
    );
    const dialogByTitle = screen.getByRole('dialog', { name: 'Sheet controls' });
    expect(objectRef.current).toBe(dialogByTitle);
    expect(objectRef.current?.getAttribute('data-slot')).toBe('sheet-content');
    const sheetTitleId = dialogByTitle.getAttribute('aria-labelledby');
    expect(sheetTitleId).toBeTruthy();
    expect(document.getElementById(sheetTitleId!)?.classList.contains('sr-only')).toBe(true);
    objectSheetSurface.unmount();
    expect(objectRef.current).toBeNull();

    const callbackSheetSurface = renderWithOmc(
      <Sheet open>
        <SheetContent
          ref={(node) => {
            callbackNodes.push(node);
            return callbackCleanup;
          }}
          side="left"
          destroyOnHidden
        >
          <SheetTitle className="sr-only">Callback sheet</SheetTitle>
          <SheetBody>callback body</SheetBody>
        </SheetContent>
      </Sheet>,
    );
    expect(callbackNodes).toHaveLength(1);
    expect(callbackNodes[0]).toBe(screen.getByRole('dialog', { name: 'Callback sheet' }));
    callbackSheetSurface.unmount();
    expect(callbackCleanup).toHaveBeenCalledTimes(1);
  });

  it('names the AgentUserMessage image lightbox via sr-only DialogTitle without redundant aria-label', () => {
    installOmcApi();
    const messages: readonly ThreadMessageLike[] = [
      {
        id: 'u-1',
        role: 'user',
        content: [],
        metadata: {
          custom: {
            images: [
              'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=',
              'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
            ],
          },
        },
      },
    ];
    const MessageHost = () => {
      const runtime = useExternalStoreRuntime({
        messages,
        convertMessage: (message) => message,
        onNew: async () => undefined,
      });
      return (
        <AssistantRuntimeProvider runtime={runtime}>
          <ThreadPrimitive.Root>
            <ThreadPrimitive.Messages components={{ UserMessage: AgentUserMessage, AssistantMessage: () => null }} />
          </ThreadPrimitive.Root>
        </AssistantRuntimeProvider>
      );
    };

    renderWithOmc(<MessageHost />);
    fireEvent.click(screen.getByRole('button', { name: 'Image 1' }));

    const lightbox = screen.getByRole('dialog', { name: 'Image 1' });
    expect(lightbox.getAttribute('aria-label')).toBeNull();
    const titleId = lightbox.getAttribute('aria-labelledby');
    expect(titleId).toBeTruthy();
    const titleEl = document.getElementById(titleId!);
    expect(titleEl?.classList.contains('sr-only')).toBe(true);
    expect(titleEl?.textContent).toBe('Image 1');

    fireEvent.keyDown(lightbox, { key: 'ArrowRight' });
    expect(screen.getByRole('dialog', { name: 'Image 2' })).toBe(lightbox);
    expect(titleEl?.textContent).toBe('Image 2');

    const backdrop = document.querySelector<HTMLElement>('[data-slot="dialog-backdrop"]')!;
    const viewport = document.querySelector<HTMLElement>('[data-slot="dialog-viewport"]')!;
    expect(backdrop.style.zIndex).toBe(String(OVERLAY_Z.lightbox));
    expect(viewport.style.zIndex).toBe(String(OVERLAY_Z.lightbox + 1));

    // Clicking the lightbox image keeps it open; clicking the surrounding viewport closes it.
    fireEvent.click(lightbox.querySelector('img')!);
    expect(screen.getByRole('dialog', { name: 'Image 2' })).toBe(lightbox);
    fireEvent.click(viewport);
    expect(screen.queryByRole('dialog', { name: 'Image 2' })).toBeNull();
  });

  it('applies inline OVERLAY_Z stacking, ref forwarding, title naming, and close behavior on DialogContent', () => {
    const contentRef = React.createRef<HTMLDivElement>();
    const onViewportClick = vi.fn();
    let setDialogOpen!: (open: boolean) => void;

    const Host = () => {
      const [open, setOpen] = React.useState(true);
      setDialogOpen = setOpen;
      return (
        <Dialog open={open} onOpenChange={setOpen}>
          <DialogContent
            ref={contentRef}
            zIndex={OVERLAY_Z.modal}
            showCloseButton
            closeLabel="Dismiss dialog"
            onViewportClick={onViewportClick}
          >
            <DialogHeader>
              <DialogTitle>Inspect token</DialogTitle>
            </DialogHeader>
            <DialogBody>Dialog details</DialogBody>
            <DialogFooter>Footer actions</DialogFooter>
          </DialogContent>
        </Dialog>
      );
    };

    render(<Host />);

    const dialog = screen.getByRole('dialog', { name: 'Inspect token' });
    expect(contentRef.current).toBe(dialog);
    const titleId = dialog.getAttribute('aria-labelledby');
    expect(titleId).toBeTruthy();
    expect(document.getElementById(titleId!)?.textContent).toBe('Inspect token');

    const backdrop = document.querySelector<HTMLElement>('[data-slot="dialog-backdrop"]')!;
    const viewport = document.querySelector<HTMLElement>('[data-slot="dialog-viewport"]')!;
    expect(backdrop.style.zIndex).toBe(String(OVERLAY_Z.modal));
    expect(viewport.style.zIndex).toBe(String(OVERLAY_Z.modal + 1));

    fireEvent.click(screen.getByRole('button', { name: 'Dismiss dialog' }));
    expect(screen.queryByRole('dialog', { name: 'Inspect token' })).toBeNull();

    act(() => setDialogOpen(true));
    const reopenedViewport = document.querySelector<HTMLElement>('[data-slot="dialog-viewport"]')!;
    fireEvent.click(reopenedViewport);
    expect(onViewportClick).toHaveBeenCalledTimes(1);
  });

  it('forwards InputGroup addon clicks to the sibling control without hijacking buttons and wires invalid/warning hooks', () => {
    const onAction = vi.fn();
    const { rerender } = render(
      <div>
        <InputGroup>
          <InputGroupAddon>
            <InputGroupText>https://</InputGroupText>
          </InputGroupAddon>
          <InputGroupInput aria-label="Endpoint host" status="warning" />
          <InputGroupAddon align="inline-end">
            <select aria-label="Protocol">
              <option value="https">https</option>
              <option value="http">http</option>
            </select>
            <InputGroupButton onClick={onAction}>Verify</InputGroupButton>
          </InputGroupAddon>
        </InputGroup>
        <InputGroup>
          <InputGroupTextarea aria-label="Notes" status="error" />
          <InputGroupAddon align="block-end">
            <InputGroupText>Markdown</InputGroupText>
          </InputGroupAddon>
        </InputGroup>
      </div>,
    );

    const hostInput = screen.getByRole('textbox', { name: 'Endpoint host' });
    const notesTextarea = screen.getByRole('textbox', { name: 'Notes' });
    const protocolSelect = screen.getByRole('combobox', { name: 'Protocol' });
    const verifyButton = screen.getByRole('button', { name: 'Verify' });

    expect(hostInput.getAttribute('data-slot')).toBe('input-group-control');
    expect(hostInput.getAttribute('data-status')).toBe('warning');
    expect(hostInput.getAttribute('aria-invalid')).toBeNull();

    expect(notesTextarea.getAttribute('data-slot')).toBe('input-group-control');
    expect(notesTextarea.getAttribute('aria-invalid')).toBe('true');

    fireEvent.click(screen.getByText('https://'));
    expect(document.activeElement).toBe(hostInput);

    protocolSelect.focus();
    fireEvent.click(protocolSelect);
    expect(document.activeElement).toBe(protocolSelect);

    verifyButton.focus();
    fireEvent.click(verifyButton);
    expect(onAction).toHaveBeenCalledTimes(1);
    expect(document.activeElement).toBe(verifyButton);

    fireEvent.click(screen.getByText('Markdown'));
    expect(document.activeElement).toBe(notesTextarea);

    // Explicit aria-invalid takes precedence over status="warning".
    rerender(
      <InputGroup>
        <InputGroupInput aria-label="Endpoint host" status="warning" aria-invalid />
      </InputGroup>,
    );
    const updatedInput = screen.getByRole('textbox', { name: 'Endpoint host' });
    expect(updatedInput.getAttribute('aria-invalid')).toBe('true');
    expect(updatedInput.getAttribute('data-status')).toBeNull();
  });

  it('keeps sheet centering insets on AppModal until its exit transition completes on outside press', async () => {
    installOmcApi();
    const originalInnerWidth = window.innerWidth;
    Object.defineProperty(window, 'innerWidth', { configurable: true, writable: true, value: 1280 });
    try {
      let setDrawerOpen!: (open: boolean) => void;
      let setModalOpen!: (open: boolean) => void;
      const Host = () => {
        const [drawerOpen, _setDrawerOpen] = React.useState(true);
        const [modalOpen, _setModalOpen] = React.useState(false);
        setDrawerOpen = _setDrawerOpen;
        setModalOpen = _setModalOpen;
        return (
          <AppDrawer open={drawerOpen} width="wide" widthKey="test_span_close" title="Detail drawer" onClose={() => _setDrawerOpen(false)}>
            <AppModal open={modalOpen} size="large" title="Usage forecast" onCancel={() => _setModalOpen(false)}>
              modal body
            </AppModal>
          </AppDrawer>
        );
      };
      renderWithOmc(<Host />);

      const sheet = document.querySelector<HTMLElement>('[data-slot="sheet-content"]')!;
      vi.spyOn(sheet, 'getBoundingClientRect').mockReturnValue({
        left: 512,
        right: 1272,
        top: 8,
        bottom: 712,
        width: 760,
        height: 704,
        x: 512,
        y: 8,
        toJSON: () => ({}),
      });

      act(() => setModalOpen(true));

      const dialogViewport = document.querySelector<HTMLElement>('[data-slot="dialog-viewport"]')!;
      const dialogContent = document.querySelector<HTMLElement>('[data-slot="dialog-content"]')!;
      expect(dialogViewport.style.paddingInlineStart).toBe('512px');
      expect(dialogViewport.style.paddingInlineEnd).toBe('8px');

      let resolveExit!: () => void;
      const exitFinished = new Promise<void>((resolve) => {
        resolveExit = resolve;
      });
      dialogContent.getAnimations = () => [
        {
          finished: exitFinished,
          effect: { getTiming: () => ({ duration: 180, iterations: 1 }) },
        } as unknown as Animation,
      ];

      fireEvent.pointerDown(dialogViewport, { button: 0 });
      fireEvent.click(dialogViewport);

      expect(dialogContent.hasAttribute('data-open')).toBe(false);
      expect(sheet.hasAttribute('data-open')).toBe(true);
      expect(dialogViewport.style.paddingInlineStart).toBe('512px');
      expect(dialogViewport.style.paddingInlineEnd).toBe('8px');

      await act(async () => {
        resolveExit();
        await exitFinished;
      });

      await waitFor(() => {
        expect(dialogViewport.style.paddingInlineStart).toBe('');
        expect(dialogViewport.style.paddingInlineEnd).toBe('');
      });

      // Reopening inside an open drawer re-applies the sheet centering insets,
      // while closing the drawer leaves the page clean for subsequent tests.
      act(() => setModalOpen(true));
      expect(dialogContent.hasAttribute('data-open')).toBe(true);
      expect(dialogViewport.style.paddingInlineStart).toBe('512px');
      expect(dialogViewport.style.paddingInlineEnd).toBe('8px');
      act(() => setModalOpen(false));
      act(() => setDrawerOpen(false));
    } finally {
      Object.defineProperty(window, 'innerWidth', { configurable: true, writable: true, value: originalInnerWidth });
    }
  });
});

describe('RoutingPanel', () => {
  it('renders the topology skeleton inside RoutingPanel while initial routing data is pending and swaps to the live map on resolve', async () => {
    const api = installOmcApi();
    const held = api.hold('GET', '/usage/routing');

    renderWithOmc(<ThemeProvider><RoutingPanel /></ThemeProvider>, { route: '/' });

    const panel = screen.getByTestId('dashboard-routing');
    const skeleton = screen.getByTestId('routing-skeleton');
    expect(panel.contains(skeleton)).toBe(true);
    expect(skeleton.closest('[role="status"][aria-busy="true"]')).not.toBeNull();
    expect(screen.queryByTestId('routing-map')).toBeNull();

    await held.arrived;
    held.release(json({
      as_of_ms: 1_760_000_000_000,
      window_ms: 60_000,
      records: [],
      cooldowns: [],
      has_more: false,
    }));

    await waitFor(() => {
      expect(screen.queryByTestId('routing-skeleton')).toBeNull();
      expect(screen.getByTestId('routing-empty')).toBeTruthy();
    });
  });

  it('plays each request a later read brings along the lanes it took, nothing on the first read, and states a refusal only where it happened', async () => {
    const api = installOmcApi();
    const asOf = Date.now();
    const record = (id: number, client: string, auth: string, fields: Record<string, unknown> = {}) => ({
      id, event_key: `e${id}`, timestamp_ms: asOf - 2_000 + id, latency_ms: 100, provider: 'codex', auth_index: auth,
      model: 'gpt-5', client_agent: client, failed: false, generate: true, tokens: {}, has_request_log: false, ...fields,
    });
    const reads = [
      { records: [record(2, 'claude-code', 'auth-2', { failed: true, fail_status_code: 500 }), record(1, 'codex-cli', 'auth-1')] },
      { records: [record(3, 'codex-cli', 'auth-1')] },
    ];
    api.on('GET', '/usage/routing', () => json({
      as_of_ms: Date.now(), window_ms: 60_000, cooldowns: [], has_more: false, ...(reads.shift() ?? { records: [] }),
    }));
    // jsdom lays nothing out: give the plane a width and lanes a length, so the layout places the
    // nodes and a request travels its lanes for real hops instead of landing on the first frame.
    const box = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
      () => ({ left: 0, right: 1200, top: 0, bottom: 300, width: 1200, height: 300, x: 0, y: 0, toJSON() {} }) as DOMRect,
    );
    vi.stubGlobal('ResizeObserver', class {
      constructor(private readonly callback: ResizeObserverCallback) {}
      observe(target: Element) {
        this.callback([{ target, contentRect: { width: 1200, height: 300 } } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver);
      }
      unobserve() {}
      disconnect() {}
    });
    Object.defineProperty(SVGElement.prototype, 'getTotalLength', { configurable: true, value: () => 100 });
    onTestFinished(() => {
      box.mockRestore();
      delete (SVGElement.prototype as { getTotalLength?: unknown }).getTotalLength;
    });

    const { client } = renderWithOmc(<ThemeProvider><RoutingPanel /></ThemeProvider>, { route: '/' });
    const map = await screen.findByTestId('routing-map');
    await waitFor(() => expect(map.querySelectorAll('[data-node]')).toHaveLength(5));
    expect(map.querySelectorAll('[data-testid="routing-lane"]')).toHaveLength(4);
    expect(map.querySelector('[data-testid="routing-lane"]')?.getAttribute('d')).toMatch(/^M .* C /);
    expect(screen.queryByRole('button')).toBeNull();

    // The refused attempt is stated on the credential that refused it, not on its client or model.
    const failures = [...map.querySelectorAll('[data-node]')].filter((node) => node.textContent?.includes('failed'));
    expect(failures.map((node) => node.getAttribute('data-node'))).toEqual(['auth:auth-2']);

    // Nothing travels on the first read: it is the minute so far, not the moment it ran.
    const packets = () => map.querySelectorAll('[data-testid="routing-packets"] g').length;
    expect(packets()).toBe(0);

    // The live stream's signal re-reads the window; the record it brings is what the map plays.
    await act(async () => {
      await client.refetchQueries({ queryKey: ['usage-routing'] });
    });
    await waitFor(() => expect(packets()).toBe(1));
    expect(screen.getByTestId('routing-pulse-requests').textContent).toContain('3');

  });

  it('washes a verdict on the credential alone, and plays only requests whose every lane is drawn', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'requestAnimationFrame', 'cancelAnimationFrame', 'performance'] });
    onTestFinished(() => { vi.useRealTimers(); });
    const nodes = ['client:a', 'model:m', 'auth:k'];
    const washes = new Map(nodes.map((id) => [id, document.createElement('span')]));
    const layer = document.createElementNS('http://www.w3.org/2000/svg', 'g');
    const pathOf = (d: string) => {
      const path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
      path.setAttribute('d', d);
      return path;
    };
    const lanes = new Map([['a>m', pathOf('M 0 0 C 50 0, 50 40, 100 40')], ['m>k', pathOf('M 100 40 C 150 40, 150 0, 200 0')]]);
    const player = createPacketPlayer({
      layer: () => layer,
      path: (key) => lanes.get(key) ?? null,
      wash: (key) => washes.get(key) ?? null,
      halo: () => null,
      lane: (route) => `${route.clientId === 'client:a' ? 'a' : 'x'}>m`,
      edge: () => 'm>k',
      classNames: { packet: 'p', packetHead: 'h', packetTail: 't', washRequest: 'wr', washSuccess: 'ws', washFailure: 'wf' },
    });
    onTestFinished(() => player.dispose());
    const event = { id: 1, latency_ms: 100, failed: false } as UsageEvent;
    const route = (clientId: string) => ({ key: clientId, clientId, modelId: 'model:m', attempts: [{ event, targetId: 'auth:k' }] }) as unknown as PacketRoute;

    // Eight requests from a client that is not drawn would fill the replay limit; the one that can
    // make its trip still plays.
    player.play([route('client:a'), ...Array.from({ length: 8 }, (_, index) => route(`client:hidden-${index}`))]);
    await vi.advanceTimersByTimeAsync(5_000);
    expect(washes.get('auth:k')?.dataset.tone).toBe('success');
    expect(washes.get('model:m')?.dataset.tone).toBe('request');
    expect(washes.get('client:a')?.dataset.tone).toBe('request');
  });

  it('keeps a phone card\'s name and state one focus away when the card is its mark alone', async () => {
    const api = installOmcApi();
    const asOf = Date.now();
    api.on('GET', '/usage/routing', () => json({
      as_of_ms: Date.now(), window_ms: 60_000, cooldowns: [], has_more: false,
      records: [{
        id: 1, event_key: 'e1', timestamp_ms: asOf - 1_000, latency_ms: 100, provider: 'codex', auth_index: 'auth-2',
        model: 'gpt-5', client_agent: 'codex-cli', failed: true, fail_status_code: 500, generate: true, tokens: {}, has_request_log: false,
      }],
    }));
    const box = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
      () => ({ left: 0, right: 360, top: 0, bottom: 300, width: 360, height: 300, x: 0, y: 0, toJSON() {} }) as DOMRect,
    );
    vi.stubGlobal('ResizeObserver', class {
      constructor(private readonly callback: ResizeObserverCallback) {}
      observe(target: Element) {
        this.callback([{ target, contentRect: { width: 360, height: 300 } } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver);
      }
      unobserve() {}
      disconnect() {}
    });
    onTestFinished(() => box.mockRestore());

    renderWithOmc(<ThemeProvider><RoutingPanel /></ThemeProvider>, { route: '/' });
    const map = await screen.findByTestId('routing-map');
    await waitFor(() => expect(map.querySelectorAll('[data-node]')).toHaveLength(3));
    const credential = map.querySelector<HTMLElement>('[data-node="auth:auth-2"]')!;
    expect(credential.tabIndex).toBe(0);
    expect(credential.getAttribute('data-tip')).toContain('failed');
    // The refusal is also a shape on the mark, so it never rests on colour alone.
    expect(credential.querySelector('[class*="corner-refusing"]')).not.toBeNull();
    const model = map.querySelector<HTMLElement>('[data-node="model:gpt-5"]')!;
    expect(model.getAttribute('data-tip')).not.toContain('failed');
  });

  it('names when a resting phone card comes back as a clock time, which cannot go stale while its readout is open', async () => {
    const api = installOmcApi();
    const asOf = Date.now();
    api.on('GET', '/usage/routing', () => json({
      as_of_ms: Date.now(), window_ms: 60_000, has_more: false,
      cooldowns: [{ auth_index: 'auth-2', provider: 'codex', status_code: 429, quota_exceeded: false, until_at_ms: asOf + 90_000 }],
      records: [{
        id: 1, event_key: 'e1', timestamp_ms: asOf - 1_000, latency_ms: 100, provider: 'codex', auth_index: 'auth-2',
        model: 'gpt-5', client_agent: 'codex-cli', failed: false, generate: true, tokens: {}, has_request_log: false,
      }],
    }));
    const box = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
      () => ({ left: 0, right: 360, top: 0, bottom: 300, width: 360, height: 300, x: 0, y: 0, toJSON() {} }) as DOMRect,
    );
    vi.stubGlobal('ResizeObserver', class {
      constructor(private readonly callback: ResizeObserverCallback) {}
      observe(target: Element) {
        this.callback([{ target, contentRect: { width: 360, height: 300 } } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver);
      }
      unobserve() {}
      disconnect() {}
    });
    onTestFinished(() => box.mockRestore());

    renderWithOmc(<ThemeProvider><RoutingPanel /></ThemeProvider>, { route: '/' });
    const map = await screen.findByTestId('routing-map');
    const credential = await waitFor(() => {
      const element = map.querySelector<HTMLElement>('[data-node="auth:auth-2"]');
      expect(element).not.toBeNull();
      return element!;
    });
    await waitFor(() => expect(credential.getAttribute('data-tip')).toMatch(/\d{2}:\d{2}/));
    const readout = credential.getAttribute('data-tip')!;
    // A clock time, not "back in 1 min": the same text stays true for as long as it is open.
    expect(readout).not.toMatch(/back in|后恢复/);
    expect(credential.querySelector('[class*="corner-resting"]')).not.toBeNull();
  });

  it('shows a card again when it returns while it was fading out under its replacement', async () => {
    const { RoutingMap } = await import('../src/features/dashboard/components/routing/RoutingMap');
    const { buildRoutingTopology } = await import('../src/shared/types/usageRouting');
    const box = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
      () => ({ left: 0, right: 1200, top: 0, bottom: 320, width: 1200, height: 320, x: 0, y: 0, toJSON() {} }) as DOMRect,
    );
    vi.stubGlobal('ResizeObserver', class {
      constructor(private readonly callback: ResizeObserverCallback) {}
      observe(target: Element) {
        this.callback([{ target, contentRect: { width: 1200, height: 320 } } as unknown as ResizeObserverEntry], this as unknown as ResizeObserver);
      }
      unobserve() {}
      disconnect() {}
    });
    onTestFinished(() => box.mockRestore());
    const now = Date.now();
    const topologyOf = (model: string) => buildRoutingTopology([{
      id: 1, event_key: 'e1', timestamp_ms: now - 1_000, latency_ms: 100, provider: 'codex', auth_index: 'auth-1',
      model, client_agent: 'codex-cli', failed: false, generate: true, tokens: {}, has_request_log: false,
    } as unknown as UsageEvent], [], now);
    const sources = { credentials: new Map(), providerIcons: {}, pluginLogos: {} } as unknown as Parameters<typeof RoutingMap>[0]['sources'];
    const arrivals = { id: 0, routes: [] };
    const client = createTestQueryClient();
    const view = (model: string) => (
      <QueryClientProvider client={client}>
        <I18nProvider>
          <ThemeProvider><RoutingMap topology={topologyOf(model)} nowMs={now} skewMs={0} sources={sources} arrivals={arrivals} /></ThemeProvider>
        </I18nProvider>
      </QueryClientProvider>
    );

    const { rerender } = render(view('model-a'));
    const map = await screen.findByTestId('routing-map');
    await waitFor(() => expect(map.querySelector('[data-node="model:model-a"]')).not.toBeNull());
    const first = map.querySelector<HTMLElement>('[data-node="model:model-a"]')!;

    // B takes A's slot: A, fading out there, is hidden rather than drawn under B.
    rerender(view('model-b'));
    await waitFor(() => expect(first.style.visibility).toBe('hidden'));

    // A comes back before its fade ends and reuses its card: it must be seen again.
    rerender(view('model-a'));
    await waitFor(() => expect(map.querySelector('[data-node="model:model-a"]')?.getAttribute('data-phase')).not.toBe('exiting'));
    expect(map.querySelector<HTMLElement>('[data-node="model:model-a"]')!.style.visibility).toBe('');
  });
});

describe('Combobox empty-string option selection', () => {
  it('displays and marks an explicit empty-string option when value is "" and shows placeholder otherwise', () => {
    const { rerender } = renderWithOmc(
      <Combobox
        aria-label="Warmup model"
        value=""
        open
        options={[
          { value: '', label: 'Auto (gpt-6-luna)' },
          { value: 'gpt-6-luna', label: 'gpt-6-luna' },
        ]}
      />,
    );
    const trigger = screen.getByRole('combobox', { name: 'Warmup model' });
    expect(trigger.textContent).toContain('Auto (gpt-6-luna)');
    const autoOption = screen.getByRole('option', { name: 'Auto (gpt-6-luna)' });
    expect(autoOption.getAttribute('aria-selected')).toBe('true');

    rerender(
      <Combobox
        aria-label="Warmup model"
        value=""
        placeholder="Pick a model"
        options={[
          { value: 'gpt-6-luna', label: 'gpt-6-luna' },
        ]}
      />,
    );
    expect(screen.getByRole('combobox', { name: 'Warmup model' }).textContent).toContain('Pick a model');
  });
});

describe('DataTable row slots', () => {
  it('marks rendered data rows with data-slot="table-row" and omits it from empty-state rows', () => {
    const columns = [{ title: 'Name', dataIndex: 'name', key: 'name' }] as const;
    const CustomRow = (props: React.HTMLAttributes<HTMLTableRowElement>) => <tr data-custom-row="true" {...props} />;

    const { container, rerender } = render(
      <DataTable<{ id: string; name: string }>
        rowKey="id"
        columns={columns}
        dataSource={[]}
        locale={{ emptyText: 'Nothing yet' }}
      />,
    );
    expect(container.querySelectorAll('[data-slot="table-row"]')).toHaveLength(0);

    rerender(
      <DataTable<{ id: string; name: string }>
        rowKey="id"
        columns={columns}
        dataSource={[{ id: 'p1', name: 'Alpha' }]}
        components={{ body: { row: CustomRow } }}
      />,
    );
    const rows = container.querySelectorAll('tbody [data-slot="table-row"]');
    expect(rows).toHaveLength(1);
    expect(rows[0].getAttribute('data-row-key')).toBe('p1');
    expect(rows[0].getAttribute('data-custom-row')).toBe('true');
  });
});

describe('Button Base UI primitive and data-icon slots', () => {
  it('emits inline-start and inline-end data-icon attributes on text buttons and omits them on icon-only buttons', () => {
    const onDisabledHrefClick = vi.fn();
    render(
      <div>
        <Button icon={<svg data-testid="glyph-start" />}>Save</Button>
        <Button icon={<svg data-testid="glyph-end" />} iconPlacement="end">Next</Button>
        <Button icon={<svg data-testid="glyph-only" />} aria-label="Refresh" aria-busy={true} />
        <Button href="/docs" disabled onClick={onDisabledHrefClick}>Docs</Button>
        <Button render={<a href="/console" />}>Console</Button>
      </div>,
    );

    const startSlot = screen.getByTestId('glyph-start').closest('[data-slot="button-icon"]');
    const endSlot = screen.getByTestId('glyph-end').closest('[data-slot="button-icon"]');
    const onlySlot = screen.getByTestId('glyph-only').closest('[data-slot="button-icon"]');
    expect(startSlot?.getAttribute('data-icon')).toBe('inline-start');
    expect(endSlot?.getAttribute('data-icon')).toBe('inline-end');
    expect(onlySlot?.hasAttribute('data-icon')).toBe(false);
    expect(screen.getByRole('button', { name: 'Refresh' }).getAttribute('aria-busy')).toBe('true');

    const disabledLink = screen.getByRole('link', { name: 'Docs' });
    expect(disabledLink.getAttribute('href')).toBeNull();
    expect(disabledLink.getAttribute('aria-disabled')).toBe('true');
    fireEvent.click(disabledLink);
    expect(onDisabledHrefClick).not.toHaveBeenCalled();

    const renderedAnchor = screen.getByRole('link', { name: 'Console' });
    expect(renderedAnchor.getAttribute('href')).toBe('/console');
    expect(renderedAnchor.hasAttribute('role')).toBe(false);
  });

  it('renders numeric AccordionTrigger extra values such as 0', () => {
    renderWithOmc(
      <Collapse
        items={[{ key: 'zero', label: 'Zero item', extra: 0, children: 'Body' }]}
      />,
    );
    expect(screen.getByText('0')).toBeTruthy();
  });

  it('keeps DataTable outer last-row border removal from matching nested table rows', () => {
    const { container } = renderWithOmc(
      <DataTable
        rowKey="id"
        pagination={false}
        columns={[
          {
            key: 'detail',
            title: 'Detail',
            render: () => (
              <table data-testid="nested-table">
                <tbody>
                  <tr data-testid="nested-row" className="border-b">
                    <td>Nested cell</td>
                  </tr>
                </tbody>
              </table>
            ),
          },
        ]}
        dataSource={[{ id: 'row-1' }]}
      />,
    );
    const body = container.querySelector('[data-slot="table-body"]');
    expect(body?.className).toContain('[&>tr:last-child]:border-b-0');
    expect(body?.className).not.toContain('[&_tr:last-child]:border-b-0');
  });
});

describe('Select and Combobox inline action controls', () => {
  it('elevates Select clear button above the trigger touch pseudo-element and clears without opening', () => {
    const onChange = vi.fn();
    const onOpenChange = vi.fn();
    renderWithOmc(
      <Select
        aria-label="Choose option"
        value="alpha"
        allowClear
        onChange={onChange}
        onOpenChange={onOpenChange}
        options={[{ value: 'alpha', label: 'Alpha' }]}
      />,
    );
    const clearBtn = screen.getByRole('button', { name: 'Clear' });
    expect(clearBtn.className).toContain('relative');
    expect(clearBtn.className).toContain('z-[1]');
    fireEvent.click(clearBtn);
    expect(onChange).toHaveBeenCalledWith(undefined);
    expect(onOpenChange).not.toHaveBeenCalledWith(true);
  });

  it('elevates Combobox tag-remove and clear buttons above the trigger touch pseudo-element', () => {
    const onChange = vi.fn();
    const onOpenChange = vi.fn();
    renderWithOmc(
      <Combobox
        aria-label="Models"
        mode="multiple"
        allowClear
        value={['m1', 'm2']}
        onChange={onChange}
        onOpenChange={onOpenChange}
        options={[
          { value: 'm1', label: 'Model One' },
          { value: 'm2', label: 'Model Two' },
        ]}
      />,
    );
    const removeOne = screen.getByRole('button', { name: 'Remove m1' });
    const clearAll = screen.getByRole('button', { name: 'Clear' });
    expect(removeOne.className).toContain('relative');
    expect(removeOne.className).toContain('z-[1]');
    expect(clearAll.className).toContain('absolute');
    expect(clearAll.className).toContain('z-[1]');

    fireEvent.click(removeOne);
    expect(onChange.mock.calls[0][0]).toEqual(['m2']);
    expect(onOpenChange).not.toHaveBeenCalledWith(true);

    fireEvent.click(clearAll);
    expect(onChange.mock.calls[1][0]).toEqual([]);
  });

  it('renders a spinning LoaderCircle icon inside SelectTrigger when loading is true', () => {
    const { container, rerender } = render(
      <Select
        aria-label="Choose option"
        loading
        options={[{ value: 'alpha', label: 'Alpha' }]}
      />,
    );
    const getTrigger = () => container.querySelector<HTMLElement>('[data-slot="select-trigger"]');
    expect(getTrigger()).not.toBeNull();
    const spinner = getTrigger()!.querySelector<SVGSVGElement>('svg.lucide-loader-circle');
    expect(spinner).not.toBeNull();
    expect(spinner!.getAttribute('class')).toContain('animate-spin');

    rerender(
      <Select
        aria-label="Choose option"
        loading={false}
        options={[{ value: 'alpha', label: 'Alpha' }]}
      />,
    );
    expect(getTrigger()!.querySelector('svg.lucide-loader-circle')).toBeNull();
  });
});

describe('DashboardTrendChart native SVG sparkline', () => {
  it('renders monotone SVG paths synchronously and reveals bucket tooltip on pointer hover', () => {
    const surface = renderWithOmc(
      <ThemeProvider>
        <DashboardTrendChart
          ariaLabel="Total requests"
          height={64}
          points={[
            { t: 1_700_000_000_000, v: 12, f: 0, tokens: 120 },
            { t: 1_700_000_060_000, v: 48, f: 0, tokens: 480 },
            { t: 1_700_000_120_000, v: 24, f: 0, tokens: 240 },
          ]}
          pick={(p) => p.v ?? 0}
          label={(t) => `bucket-${t}`}
          format={(v) => `${v} reqs`}
        />
      </ThemeProvider>,
    );

    const chart = screen.getByRole('img', { name: 'Total requests' });
    chart.getBoundingClientRect = () =>
      ({ left: 0, top: 0, right: 480, bottom: 64, width: 480, height: 64, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect;
    const paths = surface.container.querySelectorAll('svg path');
    expect(paths.length).toBeGreaterThanOrEqual(2);

    // At 480px host width (2x the 240 viewBox), 12px maps to viewBox x=6 -> index 0 (12 reqs),
    // and 240px maps to viewBox x=120 -> index 1 (48 reqs).
    fireEvent.pointerMove(chart, { clientX: 12, clientY: 24, pointerType: 'mouse' });
    expect(screen.getByText('12 reqs')).toBeTruthy();

    fireEvent.pointerMove(chart, { clientX: 240, clientY: 24, pointerType: 'mouse' });
    expect(screen.getByText('bucket-1700000060000')).toBeTruthy();
    expect(screen.getByText('48 reqs')).toBeTruthy();

    fireEvent.pointerLeave(chart, { pointerType: 'mouse' });
    expect(screen.queryByText('48 reqs')).toBeNull();

    // Keyboard navigation selects points with ArrowLeft / ArrowRight / Home / End and clears on Escape.
    expect(chart.getAttribute('tabindex')).toBe('0');
    fireEvent.keyDown(chart, { key: 'End' });
    expect(screen.getByText('24 reqs')).toBeTruthy();
    fireEvent.keyDown(chart, { key: 'ArrowLeft' });
    expect(screen.getByText('48 reqs')).toBeTruthy();
    fireEvent.keyDown(chart, { key: 'Home' });
    expect(screen.getByText('12 reqs')).toBeTruthy();
    fireEvent.keyDown(chart, { key: 'Escape' });
    expect(screen.queryByText('12 reqs')).toBeNull();
  });

  it('dismisses a hover readout with Escape while focus is elsewhere', () => {
    renderWithOmc(
      <ThemeProvider>
        <button type="button">Elsewhere</button>
        <DashboardTrendChart
          ariaLabel="Total requests"
          height={64}
          points={[
            { t: 1_700_000_000_000, v: 12, f: 0, tokens: 120 },
            { t: 1_700_000_060_000, v: 48, f: 0, tokens: 480 },
          ]}
          pick={(p) => p.v ?? 0}
          label={(t) => `bucket-${t}`}
          format={(v) => `${v} reqs`}
        />
      </ThemeProvider>,
    );
    const chart = screen.getByRole('img', { name: 'Total requests' });
    chart.getBoundingClientRect = () =>
      ({ left: 0, top: 0, right: 480, bottom: 64, width: 480, height: 64, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect;

    // A pointer reader stops on the line without ever focusing the chart.
    fireEvent.pointerMove(chart, { clientX: 12, clientY: 24, pointerType: 'mouse' });
    expect(screen.getByText('12 reqs')).toBeTruthy();
    expect(document.activeElement).not.toBe(chart);

    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByText('12 reqs')).toBeNull();
  });

  it('plots cache-rate percentages across idle buckets with dash readouts for them', () => {
    const surface = renderWithOmc(
      <ThemeProvider>
        <DashboardTrendChart
          ariaLabel="Cache rate"
          height={44}
          fit={{ minSpan: 10, floor: 0, ceiling: 100, weight: (p) => p.tokens ?? 0 }}
          points={[
            { t: 1_700_000_000_000, tokens: 0, cache_read: 0 },
            { t: 1_700_000_060_000, tokens: 1000, cache_read: 952, cache_rate: 95.24 },
            { t: 1_700_000_120_000, tokens: 500, cache_read: 400, cache_rate: 80 },
            { t: 1_700_000_180_000, tokens: 0, cache_read: 0 },
            { t: 1_700_000_240_000, tokens: 200, cache_read: 84, cache_rate: 42 },
            { t: 1_700_000_300_000, tokens: 0, cache_read: 0 },
            { t: 1_700_000_360_000, tokens: 300, cache_read: 0, cache_rate: 0 },
          ]}
          pick={(p) => p.cache_rate ?? null}
          label={(t) => `bucket-${t}`}
          format={formatCacheRate}
        />
      </ThemeProvider>,
    );

    const chart = screen.getByRole('img', { name: 'Cache rate' });
    chart.getBoundingClientRect = () =>
      ({ left: 0, top: 0, right: 480, bottom: 44, width: 480, height: 44, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect;
    // Idle buckets never split the curve into fragments.
    const curve = surface.container.querySelector('svg path[fill="none"]');
    expect((curve?.getAttribute('d')?.match(/M/g) ?? []).length).toBe(1);

    // Pointer hover on index 0 (null bucket at x=12px) shows '—' without an active curve dot.
    fireEvent.pointerMove(chart, { clientX: 12, clientY: 20, pointerType: 'mouse' });
    expect(screen.getByText('bucket-1700000000000')).toBeTruthy();
    expect(screen.getByText('—')).toBeTruthy();
    expect(surface.container.querySelector('[data-slot="sparkline-active-dot"]')).toBeNull();

    // Pointer hover on index 1 (95.24% at x=88px) renders active dot and percentage readout.
    fireEvent.pointerMove(chart, { clientX: 88, clientY: 20, pointerType: 'mouse' });
    expect(screen.getByText('95.2%')).toBeTruthy();
    expect(surface.container.querySelector('[data-slot="sparkline-active-dot"]')).not.toBeNull();

    fireEvent.pointerLeave(chart, { pointerType: 'mouse' });
    expect(screen.queryByText('95.2%')).toBeNull();

    // Keyboard Home lands on index 0 (null cache_rate): shows '—' without an active curve dot.
    fireEvent.keyDown(chart, { key: 'Home' });
    expect(screen.getByText('bucket-1700000000000')).toBeTruthy();
    expect(screen.getByText('—')).toBeTruthy();
    expect(surface.container.querySelector('[data-slot="sparkline-active-dot"]')).toBeNull();

    // Stepping to index 1 (95.24) renders active dot and formats percentage to 95.2%.
    fireEvent.keyDown(chart, { key: 'ArrowRight' });
    expect(screen.getByText('95.2%')).toBeTruthy();
    expect(surface.container.querySelector('[data-slot="sparkline-active-dot"]')).not.toBeNull();

    // Stepping to End (measured 0%) formats as 0% and keeps the active dot.
    fireEvent.keyDown(chart, { key: 'End' });
    expect(screen.getByText('0%')).toBeTruthy();
    expect(surface.container.querySelector('[data-slot="sparkline-active-dot"]')).not.toBeNull();
    fireEvent.keyDown(chart, { key: 'Escape' });

    // An all-idle window draws only the baseline and prints '—' on selection.
    const emptySurface = renderWithOmc(
      <ThemeProvider>
        <DashboardTrendChart
          ariaLabel="Empty cache rate"
          height={44}
          fit={{ minSpan: 10, floor: 0, ceiling: 100, weight: (p) => p.tokens ?? 0 }}
          points={[
            { t: 1_700_000_000_000, tokens: 0, cache_read: 0 },
            { t: 1_700_000_060_000, tokens: 0, cache_read: 0 },
          ]}
          pick={(p) => p.cache_rate ?? null}
          label={(t) => `empty-${t}`}
          format={formatCacheRate}
        />
      </ThemeProvider>,
    );
    expect(emptySurface.container.querySelectorAll('svg path')).toHaveLength(0);
    fireEvent.keyDown(screen.getByRole('img', { name: 'Empty cache rate' }), { key: 'Home' });
    expect(screen.getByText('empty-1700000000000')).toBeTruthy();
    expect(screen.getByText('—')).toBeTruthy();
  });

  it('updates SVG geometry directly without element-scoped view transitions and keeps the SVG host out of flow', () => {
    const startViewTransition = vi.fn((update: () => void) => {
      update();
      return { ready: Promise.resolve(), finished: Promise.resolve() };
    });
    const proto = Element.prototype as Element & { startViewTransition?: typeof startViewTransition };
    const hadOwn = Object.prototype.hasOwnProperty.call(proto, 'startViewTransition');
    const original = proto.startViewTransition;
    proto.startViewTransition = startViewTransition;
    onTestFinished(() => {
      if (hadOwn) proto.startViewTransition = original;
      else delete proto.startViewTransition;
    });

    const pickRequests = (point: { v?: number }) => point.v ?? 0;
    const initialPoints = [
      { t: 1_700_000_000_000, v: 10, f: 0, tokens: 100 },
      { t: 1_700_000_060_000, v: 30, f: 0, tokens: 300 },
    ];
    const surface = renderWithOmc(
      <ThemeProvider>
        <DashboardTrendChart
          ariaLabel="Total requests"
          height={64}
          points={initialPoints}
          pick={pickRequests}
        />
      </ThemeProvider>,
    );

    expect(surface.container.querySelector('.omc-chart-morph')).toBeNull();
    const chart = screen.getByRole('img', { name: 'Total requests' });
    expect(chart.className).toContain('absolute');
    expect(chart.className).toContain('inset-0');
    const svg = surface.container.querySelector('svg.omc-sparkline-surface');
    expect(svg?.getAttribute('height')).toBe('100%');
    const initialPath = surface.container.querySelector('svg path[fill="none"]')?.getAttribute('d');

    surface.rerender(
      <ThemeProvider>
        <DashboardTrendChart
          ariaLabel="Total requests"
          height={64}
          points={[
            { t: 1_700_000_000_000, v: 10, f: 0, tokens: 100 },
            { t: 1_700_000_060_000, v: 30, f: 0, tokens: 300 },
            { t: 1_700_000_120_000, v: 90, f: 0, tokens: 900 },
          ]}
          pick={pickRequests}
        />
      </ThemeProvider>,
    );

    const updatedPath = surface.container.querySelector('svg path[fill="none"]')?.getAttribute('d');
    expect(updatedPath).not.toBe(initialPath);
    expect(startViewTransition).not.toHaveBeenCalled();
  });

  it('starts RTL keyboard navigation from the leading edge and keeps TooltipReadout localized values bidirectional', () => {
    renderWithOmc(
      <DirectionProvider direction="rtl">
        <ThemeProvider>
          <DashboardTrendChart
            ariaLabel="RTL sparkline"
            height={44}
            points={[
              { t: 1_700_000_000_000, v: 10 },
              { t: 1_700_000_060_000, v: 20 },
              { t: 1_700_000_120_000, v: 30 },
            ]}
            pick={(p) => p.v ?? 0}
            label={(t) => `slot-${t}`}
          />
          <TooltipReadout
            rows={[
              { key: 'model', name: 'Model', value: 'gpt-5', isMono: true },
              { key: 'rate', name: 'Burn', value: '12.50%/ساعت' },
              { key: 'status', value: 'ناموفق' },
            ]}
          />
        </ThemeProvider>
      </DirectionProvider>,
    );

    const chart = screen.getByRole('img', { name: 'RTL sparkline' });
    // In RTL, slot 0 sits at the right (leading) edge: ArrowLeft steps forward (0 -> 1).
    fireEvent.keyDown(chart, { key: 'ArrowLeft' });
    expect(screen.getByText('slot-1700000000000')).toBeTruthy();
    fireEvent.keyDown(chart, { key: 'ArrowLeft' });
    expect(screen.getByText('slot-1700000060000')).toBeTruthy();

    // Clearing and pressing ArrowRight starts at the trailing (leftmost) slot and steps back (2 -> 1).
    fireEvent.keyDown(chart, { key: 'Escape' });
    fireEvent.keyDown(chart, { key: 'ArrowRight' });
    expect(screen.getByText('slot-1700000120000')).toBeTruthy();
    fireEvent.keyDown(chart, { key: 'ArrowRight' });
    expect(screen.getByText('slot-1700000060000')).toBeTruthy();

    expect(screen.getByText('gpt-5').getAttribute('dir')).toBe('ltr');
    expect(screen.getByText('12.50%/ساعت').getAttribute('dir')).toBe('auto');
    expect(screen.getByText('ناموفق').getAttribute('dir')).toBe('auto');
  });
});

describe('StackedColumns reading', () => {
  it('keeps a keyboard reading on its series when a redraw reorders the stack', () => {
    const onPickSeries = vi.fn();
    const readout = vi.fn((index: number) => ({ heading: `bucket-${index}`, rows: [] }));
    const a: StackedSeries = { id: 'a', key: 'a', color: 'red' };
    const b: StackedSeries = { id: 'b', key: 'b', color: 'blue' };
    const chart = (series: StackedSeries[], values: number[][]) => (
      <StackedColumns series={series} values={values} label="Trend" tickIndices={[0, 1]} tickLabel={(index) => `t${index}`} readout={readout} onPickSeries={onPickSeries} />
    );
    const view = render(chart([a, b], [[3, 1], [2, 2]]));
    const plot = screen.getByRole('group', { name: 'Trend' });

    fireEvent.keyDown(plot, { key: 'ArrowRight' });
    fireEvent.keyDown(plot, { key: 'ArrowUp' });
    expect(readout).toHaveBeenLastCalledWith(0, 'a');

    // A poll moves b ahead of a: the reading stays on a, now at the other rank.
    view.rerender(chart([b, a], [[1, 3], [2, 2]]));
    expect(readout).toHaveBeenLastCalledWith(0, 'a');
    fireEvent.keyDown(plot, { key: 'Enter' });
    expect(onPickSeries).toHaveBeenCalledWith('a');

    // A series no longer in the stack is not read; the column still is.
    view.rerender(chart([b], [[1], [2]]));
    expect(readout).toHaveBeenLastCalledWith(0, null);
  });

  it('keeps a chosen series lit while another series is read', () => {
    const series: StackedSeries[] = [{ id: 'a', key: 'a', color: 'red' }, { id: 'b', key: 'b', color: 'blue' }];
    const { container } = render(
      <StackedColumns series={series} values={[[3, 1], [2, 2]]} label="Trend" tickIndices={[0, 1]} tickLabel={(index) => `t${index}`} readout={() => ({ rows: [] })} focusedId="a" />,
    );
    const plot = screen.getByRole('group', { name: 'Trend' });
    expect(plot.hasAttribute('data-choosing')).toBe(true);
    // The choice marks its own segments only; it never marks the others as stepped back, so a
    // reading of another series is lit the way it would be with nothing chosen.
    const chosen = container.querySelectorAll('[data-chosen]');
    expect([...chosen].map((segment) => (segment as HTMLElement).dataset.rank)).toEqual(['0', '0']);
    expect(container.querySelector('[data-recede]')).toBeNull();

    fireEvent.keyDown(plot, { key: 'ArrowRight' });
    fireEvent.keyDown(plot, { key: 'ArrowDown' });
    const picked = container.querySelector('[data-picked]') as HTMLElement | null;
    expect(picked?.dataset.rank).toBe('1');
    expect(plot.hasAttribute('data-reading')).toBe(true);
  });

  it('pins a tap on a column and chooses a series from its readout rows, not from the tap', () => {
    const box = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
      () => ({ left: 0, right: 200, top: 0, bottom: 100, width: 200, height: 100, x: 0, y: 0, toJSON() {} }) as DOMRect,
    );
    onTestFinished(() => box.mockRestore());
    const onPickSeries = vi.fn();
    const onClear = vi.fn();
    const series: StackedSeries[] = [{ id: 'a', key: 'a', color: 'red' }, { id: 'b', key: 'b', color: 'blue' }];
    const readout = (index: number) => ({
      heading: `bucket-${index}`,
      rows: [
        { key: 'a', name: 'alpha', value: '3' },
        { key: 'b', name: 'beta', value: '1' },
        { key: 'total', name: 'Total', value: '4', isTotal: true },
      ],
    });
    render(
      <StackedColumns series={series} values={[[3, 1], [2, 2]]} label="Trend" tickIndices={[0, 1]} tickLabel={(index) => `t${index}`} readout={readout} focusedId="b" onPickSeries={onPickSeries} onClear={onClear} />,
    );
    const plot = screen.getByRole('group', { name: 'Trend' });

    // A tap on the second column reads it and stays when the finger lifts; the tap chooses nothing.
    fireEvent.pointerDown(plot, { pointerType: 'touch', clientX: 150, clientY: 90 });
    fireEvent.pointerUp(plot, { pointerType: 'touch', clientX: 150, clientY: 90 });
    fireEvent.click(plot);
    expect(screen.getByText('bucket-1')).toBeTruthy();
    expect(onPickSeries).not.toHaveBeenCalled();
    expect(onClear).not.toHaveBeenCalled();

    // Its rows choose a series; the total is not one, and the chosen series reads as pressed.
    expect(screen.queryByRole('button', { name: /Total/ })).toBeNull();
    expect(screen.getByRole('button', { name: /beta/ }).getAttribute('aria-pressed')).toBe('true');
    const alpha = screen.getByRole('button', { name: /alpha/ });
    fireEvent.pointerDown(alpha, { pointerType: 'touch', clientX: 150, clientY: 10 });
    fireEvent.click(alpha);
    expect(onPickSeries).toHaveBeenCalledWith('a');
    expect(onClear).not.toHaveBeenCalled();
    expect(screen.getByText('bucket-1')).toBeTruthy();

    // A reading key pressed on a row stays with the row: the readout stays pinned and the row a button.
    alpha.focus();
    fireEvent.keyDown(alpha, { key: 'ArrowDown' });
    fireEvent.keyDown(alpha, { key: 'ArrowLeft' });
    expect(screen.getByText('bucket-1')).toBeTruthy();
    expect(screen.getByRole('button', { name: /alpha/ })).toBe(alpha);
    expect(document.activeElement).toBe(alpha);
    // Escape from a row lets the reading go and hands focus back to the plot.
    fireEvent.keyDown(alpha, { key: 'Escape' });
    expect(screen.queryByText('bucket-1')).toBeNull();
    expect(document.activeElement).toBe(plot);
    fireEvent.pointerDown(plot, { pointerType: 'touch', clientX: 150, clientY: 90 });
    expect(screen.getByText('bucket-1')).toBeTruthy();

    // A tap outside the chart lets the reading go.
    fireEvent.pointerDown(document.body, { pointerType: 'touch' });
    expect(screen.queryByText('bucket-1')).toBeNull();

    // A tap on the time axis under the plot reads nothing, so it clears the choice.
    onPickSeries.mockClear();
    const tick = screen.getByText('t1');
    fireEvent.pointerDown(tick, { pointerType: 'touch', clientX: 150, clientY: 110 });
    fireEvent.click(tick, { clientX: 150, clientY: 110 });
    expect(onPickSeries).not.toHaveBeenCalled();
    expect(onClear).toHaveBeenCalledTimes(1);
  });

  it('gives the drawn remainder a row of its own when it is the segment read', () => {
    const group = (id: string, value: number, folded = false): TrendGroup => ({ id, folded, values: [value], samples: [1] });
    renderWithOmc(
      <ThemeProvider>
        <InsightsTrendChart
          bucketStarts={[1_700_000_000_000]}
          bucket="day"
          groupingDimension="model"
          groups={[group('opus', 6), group(FOLDED_ID, 4, true)]}
          tooltipGroups={[group('opus', 6), group('haiku', 3), group('mini', 1)]}
          totals={[10]}
          totalSamples={[3]}
          colorOf={() => 'red'}
          labelOf={(id) => (id === FOLDED_ID ? 'Others' : id)}
          metric="requests"
          showTotal={false}
          onSelectGroup={() => undefined}
          totalLabel="Total"
          label="Requests trend"
        />
      </ThemeProvider>,
    );
    const plot = screen.getByRole('group', { name: 'Requests trend' });
    fireEvent.keyDown(plot, { key: 'ArrowRight' });
    // The whole column names every contributor, the folded ones included.
    expect(screen.getByText('haiku')).toBeTruthy();
    expect(screen.queryByText('Others')).toBeNull();

    fireEvent.keyDown(plot, { key: 'ArrowDown' });
    expect(screen.getByText('Others')).toBeTruthy();
    expect(screen.queryByText('haiku')).toBeNull();
  });
});

describe('RollingNumber static box parity', () => {
  it('wraps initial pre-hydration and missing readouts in an element child so .tile-value > * container sizing applies on Frame 1', () => {
    const surface = renderWithOmc(
      <RollingNumberGroup>
        <div className="tile-value" data-testid="rpm-value">
          <RollingNumber readout={{ number: 12.5, suffix: '', format: { maximumFractionDigits: 1 } }} />
        </div>
        <div className="tile-value" data-testid="empty-value">
          <RollingNumber readout={undefined} />
        </div>
      </RollingNumberGroup>,
    );

    const rpmChild = screen.getByTestId('rpm-value').firstElementChild;
    expect(rpmChild?.tagName).toBe('SPAN');
    expect(rpmChild?.className).toBe('rolling-number-static');
    expect(rpmChild?.textContent).toBe('12.5');

    const emptyChild = screen.getByTestId('empty-value').firstElementChild;
    expect(emptyChild?.tagName).toBe('SPAN');
    expect(emptyChild?.className).toBe('rolling-number-static');
    expect(emptyChild?.textContent).toBe('—');
    surface.unmount();
  });
});

describe('StatTiles counts', () => {
  it('prints a count through the shared rolling readout and leaves a caller-supplied reading alone', () => {
    const surface = renderWithOmc(
      <StatTiles
        ariaLabel="Filter"
        selected="all"
        onSelect={() => {}}
        tileTestIdPrefix="tile"
        tiles={[
          { key: 'all', label: 'All', value: 1234 },
          { key: 'rolling', label: 'Rolling', value: <span data-testid="own-readout">1.2B</span> },
          { key: 'unknown', label: 'Unknown', value: undefined },
        ]}
      />,
    );

    const count = screen.getByTestId('tile-all').querySelector('.rolling-number-static');
    expect(count?.textContent).toBe('1,234');

    expect(screen.getByTestId('own-readout').textContent).toBe('1.2B');

    const unknown = screen.getByTestId('tile-unknown').querySelector('.rolling-number-static');
    expect(unknown?.textContent).toBe('—');
    surface.unmount();
  });
});

describe('ShellLoading and LoadingRegion continuity', () => {
  it('renders route-aware dashboard skeleton inside ShellLoading and respects cached collapsed state', () => {
    const originalPath = window.location.pathname;
    window.history.replaceState(null, '', '/');
    try {
      const client = createTestQueryClient();
      client.setQueryData(['preferences'], { omc_sidebar_collapsed: true });
      const { container } = renderWithOmc(
        <ThemeProvider>
          <ShellLoading />
        </ThemeProvider>,
        { client },
      );

      expect(screen.getAllByRole('status')).toHaveLength(1);
      const region = screen.getByRole('status');
      expect(region.getAttribute('aria-busy')).toBe('true');
      expect(region.getAttribute('data-handover')).toBe('true');
      expect(screen.getByTestId('routing-skeleton')).toBeTruthy();
      expect((container.firstElementChild as HTMLElement).style.getPropertyValue('--sider-width')).toBe('58px');
    } finally {
      window.history.replaceState(null, '', originalPath);
    }
  });

  it('renders the standalone authorization frame without a sidebar on /authorize/* routes', () => {
    const originalPath = window.location.pathname;
    window.history.replaceState(null, '', '/authorize/op_test');
    try {
      const { container } = renderWithOmc(
        <ThemeProvider>
          <ShellLoading />
        </ThemeProvider>,
      );

      expect(container.querySelector('aside')).toBeNull();
      expect(screen.queryByTestId('routing-skeleton')).toBeNull();
      expect(screen.getByRole('status').getAttribute('data-handover')).toBe('true');
    } finally {
      window.history.replaceState(null, '', originalPath);
    }
  });

  it('delays isolated loading regions while handing over sequential loading regions without a flash gap', () => {
    let clock = 5_000_000;
    const nowSpy = vi.spyOn(performance, 'now').mockImplementation(() => clock);
    try {
      const first = render(
        <I18nProvider>
          <LoadingRegion>
            <Placeholder width={120} />
          </LoadingRegion>
        </I18nProvider>,
      );
      expect(screen.getByRole('status').getAttribute('data-handover')).toBeNull();

      clock += 50;
      first.unmount();

      clock += 40;
      const second = render(
        <I18nProvider>
          <LoadingRegion>
            <Placeholder width={120} />
          </LoadingRegion>
        </I18nProvider>,
      );
      expect(screen.getByRole('status').getAttribute('data-handover')).toBe('true');
      second.unmount();

      clock += 1_000;
      const third = render(
        <I18nProvider>
          <LoadingRegion>
            <Placeholder width={120} />
          </LoadingRegion>
        </I18nProvider>,
      );
      expect(screen.getByRole('status').getAttribute('data-handover')).toBeNull();
      third.unmount();

      // Restoring an earlier clock (or rerunning in the same worker) must not trigger handover via negative elapsed time.
      clock = 100;
      const fourth = render(
        <I18nProvider>
          <LoadingRegion>
            <Placeholder width={120} />
          </LoadingRegion>
        </I18nProvider>,
      );
      expect(screen.getByRole('status').getAttribute('data-handover')).toBeNull();
      fourth.unmount();
    } finally {
      nowSpy.mockRestore();
    }
  });

  it('renders every registered route skeleton archetype cleanly with a single busy status region', () => {
    const bodies = Object.keys(PAGE_SKELETON_REGISTRY) as RouteLoadingBody[];
    for (const body of bodies) {
      const { unmount } = renderWithOmc(
        <ThemeProvider>
          <RouteSkeleton body={body} isImmediate />
        </ThemeProvider>,
      );
      const statuses = screen.getAllByRole('status');
      expect(statuses, `archetype ${body} must expose one status region`).toHaveLength(1);
      expect(statuses[0].getAttribute('aria-busy')).toBe('true');
      expect(statuses[0].getAttribute('data-handover')).toBe('true');
      unmount();
    }
  });

  it('projects cached hidden and reordered sidebar items inside ShellLoading', () => {
    const originalPath = window.location.pathname;
    window.history.replaceState(null, '', '/insights');
    try {
      const client = createTestQueryClient();
      client.setQueryData(['preferences'], {
        omc_nav_hidden: ['/agent', '/playground'],
        omc_nav_order: { operate: ['/model-square', '/dashboard'] },
      });
      const { container } = renderWithOmc(
        <ThemeProvider>
          <ShellLoading />
        </ThemeProvider>,
        { client },
      );

      // 20 static items minus 2 hidden (`/agent`, `/playground`) = 18 rendered rail rows.
      expect(container.querySelectorAll('.shell-loading-nav-item')).toHaveLength(18);
      expect(container.querySelector('.placeholder-insights-rankings')).not.toBeNull();
    } finally {
      window.history.replaceState(null, '', originalPath);
    }
  });

  it('switches the OAuth Management fleet skeleton between list and card layouts', () => {
    const originalUrl = `${window.location.pathname}${window.location.search}`;
    const originalStored = window.localStorage.getItem('omc-oauth-layout');
    const originalLocalPref = window.localStorage.getItem('omc:pref:oauth_management_view_v1');
    try {
      window.localStorage.removeItem('omc-oauth-layout');
      window.localStorage.removeItem('omc:pref:oauth_management_view_v1');
      window.history.replaceState(null, '', '/oauth-management');

      // Default without preferences or storage is list view.
      const defaultView = renderWithOmc(
        <ThemeProvider>
          <ShellLoading />
        </ThemeProvider>,
      );
      expect(defaultView.container.querySelector('.placeholder-list')).not.toBeNull();
      expect(defaultView.container.querySelector('.placeholder-cards')).toBeNull();
      defaultView.unmount();

      // Legacy cached server preference still applies when no browser-local layout exists yet.
      const legacyCardsClient = createTestQueryClient();
      legacyCardsClient.setQueryData(['preferences'], { oauth_management_view_v1: { layout: 'cards' } });
      const legacyCards = renderWithOmc(
        <ThemeProvider>
          <RouteSkeleton body="fleet" isImmediate />
        </ThemeProvider>,
        { client: legacyCardsClient },
      );
      expect(legacyCards.container.querySelector('.placeholder-cards')).not.toBeNull();
      expect(legacyCards.container.querySelector('.placeholder-list')).toBeNull();
      legacyCards.unmount();

      // Browser-local layout takes precedence over stale cached server preferences on cold boot.
      window.localStorage.setItem('omc:pref:oauth_management_view_v1', JSON.stringify({ layout: 'cards' }));
      const coldCards = renderWithOmc(
        <ThemeProvider>
          <ShellLoading />
        </ThemeProvider>,
      );
      expect(coldCards.container.querySelector('.placeholder-cards')).not.toBeNull();
      expect(coldCards.container.querySelector('.placeholder-list')).toBeNull();
      coldCards.unmount();

      const staleServerListClient = createTestQueryClient();
      staleServerListClient.setQueryData(['preferences'], { oauth_management_view_v1: { layout: 'list' } });
      const localWins = renderWithOmc(
        <ThemeProvider>
          <RouteSkeleton body="fleet" isImmediate />
        </ThemeProvider>,
        { client: staleServerListClient },
      );
      expect(localWins.container.querySelector('.placeholder-cards')).not.toBeNull();
      expect(localWins.container.querySelector('.placeholder-list')).toBeNull();
      localWins.unmount();

      // Explicit URL `?layout=list` overrides both local and legacy server preferences.
      window.history.replaceState(null, '', '/oauth-management?layout=list');
      const urlList = renderWithOmc(
        <ThemeProvider>
          <RouteSkeleton body="fleet" isImmediate />
        </ThemeProvider>,
        { client: staleServerListClient },
      );
      expect(urlList.container.querySelector('.placeholder-list')).not.toBeNull();
      expect(urlList.container.querySelector('.placeholder-cards')).toBeNull();
      urlList.unmount();
    } finally {
      if (originalStored === null) window.localStorage.removeItem('omc-oauth-layout');
      else window.localStorage.setItem('omc-oauth-layout', originalStored);
      if (originalLocalPref === null) window.localStorage.removeItem('omc:pref:oauth_management_view_v1');
      else window.localStorage.setItem('omc:pref:oauth_management_view_v1', originalLocalPref);
      window.history.replaceState(null, '', originalUrl);
    }
  });

  it('hands over parent-to-child LoadingRegion without remounting and keeps ThreadPlaceholder header inside status', () => {
    let clock = 8_000_000;
    const nowSpy = vi.spyOn(performance, 'now').mockImplementation(() => clock);
    try {
      const view = render(
        <I18nProvider>
          <LoadingRegion isLoading>
            <LoadingRegion testId="child-region" isLoading>
              <Placeholder width={120} />
            </LoadingRegion>
          </LoadingRegion>
        </I18nProvider>,
      );

      const childBefore = screen.getByTestId('child-region');
      expect(screen.getAllByRole('status')).toHaveLength(1);
      expect(childBefore.getAttribute('role')).toBeNull();

      clock += 50;
      view.rerender(
        <I18nProvider>
          <LoadingRegion isLoading={false}>
            <LoadingRegion testId="child-region" isLoading>
              <Placeholder width={120} />
            </LoadingRegion>
          </LoadingRegion>
        </I18nProvider>,
      );

      const childAfter = screen.getByTestId('child-region');
      expect(childAfter).toBe(childBefore);
      expect(childAfter.getAttribute('role')).toBe('status');
      expect(childAfter.getAttribute('aria-busy')).toBe('true');
      expect(childAfter.getAttribute('data-handover')).toBe('true');
      view.unmount();

      clock += 1_000;
      const standalone = render(
        <I18nProvider>
          <LoadingRegion testId="late-region" isLoading={false}>
            <Placeholder width={120} />
          </LoadingRegion>
        </I18nProvider>,
      );
      expect(screen.queryByRole('status')).toBeNull();
      standalone.rerender(
        <I18nProvider>
          <LoadingRegion testId="late-region" isLoading>
            <Placeholder width={120} />
          </LoadingRegion>
        </I18nProvider>,
      );
      expect(screen.getByTestId('late-region').getAttribute('data-handover')).toBeNull();
      standalone.unmount();

      clock += 1_000;
      const thread = render(
        <I18nProvider>
          <ThreadPlaceholder hasHeader testId="thread-skel" />
        </I18nProvider>,
      );
      const threadStatus = screen.getByTestId('thread-skel');
      expect(threadStatus.getAttribute('role')).toBe('status');
      expect(threadStatus.getAttribute('data-handover')).toBeNull();
      expect(threadStatus.querySelector('.thread-placeholder-head')).not.toBeNull();
      thread.unmount();
    } finally {
      nowSpy.mockRestore();
    }
  });
});

describe('ResponsiveSegmented', () => {
  const makeOptions = (count: number) =>
    Array.from({ length: count }, (_, index) => ({
      value: `opt-${index + 1}`,
      label: `Option ${index + 1}`,
      selectLabel: `Compact ${index + 1}`,
    }));

  it('keeps Segmented within the inline limit and collapses to Select once options exceed it', async () => {
    const onChange = vi.fn();
    const { rerender } = render(
      <ResponsiveSegmented
        aria-label="Archive source"
        value="opt-1"
        options={makeOptions(4)}
        onChange={onChange}
      />,
    );

    expect(screen.getByRole('radiogroup', { name: 'Archive source' })).toBeTruthy();
    expect(screen.queryByRole('combobox', { name: 'Archive source' })).toBeNull();
    fireEvent.click(screen.getByRole('radio', { name: 'Option 3' }));
    expect(onChange).toHaveBeenCalledWith('opt-3');

    rerender(
      <ResponsiveSegmented
        aria-label="Archive source"
        value="opt-1"
        options={makeOptions(5)}
        onChange={onChange}
      />,
    );

    expect(screen.queryByRole('radiogroup', { name: 'Archive source' })).toBeNull();
    const trigger = screen.getByRole('combobox', { name: 'Archive source' });
    expect(trigger.textContent).toContain('Compact 1');
    fireEvent.click(trigger);
    fireEvent.click(await screen.findByRole('option', { name: 'Compact 5' }));
    expect(onChange).toHaveBeenCalledWith('opt-5');
  });

  it('collapses 3+ options to Select on phone viewports while keeping binary choices inline', () => {
    const originalMatchMedia = window.matchMedia;
    vi.spyOn(window, 'matchMedia').mockImplementation((query: string) => ({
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
      const { rerender } = render(
        <ResponsiveSegmented aria-label="Scope" value="opt-1" options={makeOptions(2)} />,
      );
      expect(screen.getByRole('radiogroup', { name: 'Scope' })).toBeTruthy();

      rerender(<ResponsiveSegmented aria-label="Scope" value="opt-1" options={makeOptions(3)} />);
      expect(screen.queryByRole('radiogroup', { name: 'Scope' })).toBeNull();
      expect(screen.getByRole('combobox', { name: 'Scope' })).toBeTruthy();
    } finally {
      window.matchMedia = originalMatchMedia;
    }
  });

  it('preserves uncontrolled defaultValue and selections across Segmented and Select representations', async () => {
    const onChange = vi.fn();
    const { rerender } = render(
      <ResponsiveSegmented
        aria-label="Uncontrolled"
        defaultValue="opt-2"
        options={makeOptions(5)}
        onChange={onChange}
      />,
    );

    const trigger = screen.getByRole('combobox', { name: 'Uncontrolled' });
    expect(trigger.textContent).toContain('Compact 2');

    fireEvent.click(trigger);
    fireEvent.click(await screen.findByRole('option', { name: 'Compact 4' }));
    expect(onChange).toHaveBeenCalledWith('opt-4');
    expect(screen.getByRole('combobox', { name: 'Uncontrolled' }).textContent).toContain('Compact 4');

    // Shrinking back within maxInline preserves the uncontrolled selection inside Segmented.
    rerender(
      <ResponsiveSegmented
        aria-label="Uncontrolled"
        defaultValue="opt-2"
        options={makeOptions(4)}
        onChange={onChange}
      />,
    );
    expect(screen.getByRole('radio', { name: 'Option 4' }).getAttribute('aria-checked')).toBe('true');
  });
});

describe('Switch', () => {
  it('renders a native switch button with data-slot attributes and reflects controlled and uncontrolled state', () => {
    const onChange = vi.fn();
    const { rerender } = render(
      <Switch checked={false} onChange={onChange} aria-label="Auto sync" data-tip="Sync automatically" />,
    );

    const control = screen.getByRole('switch', { name: 'Auto sync' });
    expect(control.tagName).toBe('BUTTON');
    expect(control.getAttribute('type')).toBe('button');
    expect(control.getAttribute('data-slot')).toBe('switch');
    expect(control.getAttribute('aria-checked')).toBe('false');
    expect(control.hasAttribute('data-unchecked')).toBe(true);
    expect(control.hasAttribute('data-checked')).toBe(false);
    expect(control.getAttribute('data-tip')).toBe('Sync automatically');
    expect(control.querySelector('[data-slot="switch-thumb"]')).not.toBeNull();

    rerender(<Switch checked onChange={onChange} aria-label="Auto sync" />);
    expect(control.getAttribute('aria-checked')).toBe('true');
    expect(control.hasAttribute('data-checked')).toBe(true);
    expect(control.hasAttribute('data-unchecked')).toBe(false);

    const uncontrolledChange = vi.fn();
    render(<Switch defaultChecked onChange={uncontrolledChange} aria-label="Uncontrolled toggle" />);
    const uncontrolled = screen.getByRole('switch', { name: 'Uncontrolled toggle' });
    expect(uncontrolled.getAttribute('aria-checked')).toBe('true');
    fireEvent.click(uncontrolled);
    expect(uncontrolled.getAttribute('aria-checked')).toBe('false');
    expect(uncontrolledChange).toHaveBeenCalledTimes(1);
    expect(uncontrolledChange.mock.calls[0]?.[0]).toBe(false);
  });

  it('toggles controlled state on activation and passes the triggering event to onChange', () => {
    const onChange = vi.fn();
    const Controlled = () => {
      const [checked, setChecked] = React.useState(false);
      return (
        <Switch
          checked={checked}
          aria-label="Enable routing"
          onChange={(next, event) => {
            onChange(next, event);
            setChecked(next);
          }}
        />
      );
    };

    render(<Controlled />);
    const control = screen.getByRole('switch', { name: 'Enable routing' });

    fireEvent.click(control);
    expect(control.getAttribute('aria-checked')).toBe('true');

    fireEvent.click(control);
    expect(control.getAttribute('aria-checked')).toBe('false');

    expect(onChange.mock.calls.map(([next]) => next)).toEqual([true, false]);
    expect(onChange.mock.calls[0]?.[1]).toBeInstanceOf(Event);
  });

  it('respects disabled and loading states while preserving explicit aria-busy when not loading', () => {
    const onChange = vi.fn();
    const { rerender } = render(
      <Switch checked={false} disabled onChange={onChange} aria-label="Locked setting" />,
    );
    const control = screen.getByRole('switch', { name: 'Locked setting' }) as HTMLButtonElement;
    expect(control.disabled).toBe(true);
    expect(control.hasAttribute('data-disabled')).toBe(true);
    expect(control.getAttribute('aria-busy')).toBeNull();

    fireEvent.click(control);
    fireEvent.keyDown(control, { key: 'Enter' });
    fireEvent.keyDown(control, { key: ' ' });
    fireEvent.keyUp(control, { key: ' ' });
    expect(onChange).not.toHaveBeenCalled();

    rerender(<Switch checked loading onChange={onChange} aria-label="Locked setting" />);
    expect(control.disabled).toBe(true);
    expect(control.hasAttribute('data-disabled')).toBe(true);
    expect(control.getAttribute('aria-busy')).toBe('true');

    fireEvent.click(control);
    fireEvent.keyDown(control, { key: 'Enter' });
    fireEvent.keyDown(control, { key: ' ' });
    fireEvent.keyUp(control, { key: ' ' });
    expect(onChange).not.toHaveBeenCalled();

    rerender(<Switch checked aria-busy onChange={onChange} aria-label="Locked setting" />);
    expect(control.disabled).toBe(false);
    expect(control.getAttribute('aria-busy')).toBe('true');
    fireEvent.click(control);
    expect(onChange).toHaveBeenCalledTimes(1);
    expect(onChange.mock.calls[0]?.[0]).toBe(false);
  });

  it('supports label htmlFor, wrapping label, onClick stopPropagation/preventDefault, and HTMLButtonElement ref forwarding', () => {
    const onChange = vi.fn();
    const onParentClick = vi.fn();
    const ref = React.createRef<HTMLButtonElement>();

    render(
      <div>
        <label htmlFor="switch-by-id">Named by label</label>
        <div onClick={onParentClick}>
          <Switch
            id="switch-by-id"
            ref={ref}
            checked={false}
            onClick={(event) => event.stopPropagation()}
            onChange={onChange}
          />
        </div>
      </div>,
    );

    const byLabel = screen.getByLabelText('Named by label');
    expect(byLabel).toBe(ref.current);
    expect(ref.current).toBeInstanceOf(HTMLButtonElement);
    expect(byLabel.getAttribute('role')).toBe('switch');

    fireEvent.click(screen.getByText('Named by label'));
    expect(onChange).toHaveBeenCalledTimes(1);
    expect(onChange.mock.calls[0]?.[0]).toBe(true);
    expect(onParentClick).not.toHaveBeenCalled();

    ref.current?.click();
    expect(onChange).toHaveBeenCalledTimes(2);
    expect(onParentClick).not.toHaveBeenCalled();

    const preventedChange = vi.fn();
    render(
      <Switch
        checked={false}
        aria-label="Prevented switch"
        onClick={(event) => event.preventDefault()}
        onChange={preventedChange}
      />,
    );
    fireEvent.click(screen.getByRole('switch', { name: 'Prevented switch' }));
    expect(preventedChange).not.toHaveBeenCalled();

    const wrappedChange = vi.fn();
    render(
      <label>
        <span>Wrapped label</span>
        <Switch checked={false} onChange={wrappedChange} />
      </label>,
    );
    fireEvent.click(screen.getByText('Wrapped label'));
    expect(wrappedChange).toHaveBeenCalledTimes(1);
    expect(wrappedChange.mock.calls[0]?.[0]).toBe(true);
  });
});
