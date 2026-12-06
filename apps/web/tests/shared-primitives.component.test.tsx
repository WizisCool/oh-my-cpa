import React from 'react';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClientProvider } from '@tanstack/react-query';
import { animate, frame, motion, motionValue } from 'motion/react';
import { beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest';
import { createMemoryRouter, RouterProvider, useRouteError } from 'react-router-dom';
import { AssistantRuntimeProvider, ThreadPrimitive, useExternalStoreRuntime, type ThreadMessageLike } from '@assistant-ui/react';
import { DeferredMount } from '../src/shared/components/common/DeferredMount';
import { AuthGate } from '../src/shared/components/common/AuthGate';
import { RouteErrorPage } from '../src/shared/components/common/RouteErrorPage';
import * as chunkRecovery from '../src/shared/utils/chunkRecovery';
import { api, ApiError } from '../src/shared/api/client';
import {
  clearReloadRecoveryState,
  consumeStandaloneRoute,
  readAuthShellHint,
  saveStandaloneRoute,
  writeAuthShellHint,
} from '../src/shared/utils/reloadRecovery';
import { Tooltip } from '../src/shared/components/common/Tooltip';
import { TooltipContent, TooltipRoot, TooltipTrigger, TOOLTIP_HOVER_GRACE_MS } from '../src/shared/components/ui/tooltip';
import { resetHintWarmup } from '../src/shared/components/common/tooltipIntent';
import { progressTasks } from '../src/shared/utils/progressTasks';
import { AppDrawer } from '../src/shared/components/common/AppDrawer';
import { AppModal } from '../src/shared/components/common/AppModal';
import { ConfirmAction } from '../src/shared/components/common/ConfirmAction';
import { CopyButton } from '../src/shared/components/common/CopyButton';
import { confirmModal } from '../src/shared/components/feedback';
import { EmptyState } from '../src/shared/components/common/EmptyState';
import { Meter } from '../src/shared/components/common/Meter';
import { NumberInput } from '../src/shared/components/common/NumberInput';
import { Pager } from '../src/shared/components/common/Pager';
import { ResponsiveSegmented } from '../src/shared/components/common/ResponsiveSegmented';
import { SearchInput } from '../src/shared/components/common/SearchInput';
import { SecretInput } from '../src/shared/components/common/SecretInput';
import { SectionHeading } from '../src/shared/components/common/SectionHeading';
import { SelectionBar } from '../src/shared/components/common/SelectionBar';
import { Switch } from '../src/shared/components/common/Switch';
import { EffortTag, Tag, ToggleTag } from '../src/shared/components/common/Tag';
import { HeaderAction } from '../src/shared/components/common/HeaderAction';
import { ToolButton } from '../src/shared/components/common/ToolButton';
import { PageHeader } from '../src/shared/components/common/PageHeader';
import { SummaryStrip } from '../src/shared/components/common/SummaryStrip';
import { StatTiles } from '../src/shared/components/common/StatTiles';
import { MaskedText } from '../src/shared/components/common/MaskedText';
import { MarkArtwork } from '../src/shared/components/common/MarkArtwork';
import { RemoteImage } from '../src/shared/components/common/RemoteImage';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuLinkItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '../src/shared/components/ui/dropdown-menu';
import { Button } from '../src/shared/components/ui/button';
import { Collapse } from '../src/shared/components/common/Collapse';
import { Select } from '../src/shared/components/ui/select';
import { Segmented } from '../src/shared/components/ui/segmented';
import { Spinner } from '../src/shared/components/ui/spinner';
import { DeclarativeTabs } from '../src/shared/components/common/DeclarativeTabs';
import { Combobox } from '../src/shared/components/ui/combobox';
import { AutoComplete } from '../src/shared/components/ui/autocomplete';
import { Sheet, SheetBody, SheetContent, SheetTitle } from '../src/shared/components/ui/sheet';
import { DataTable } from '../src/shared/components/common/DataTable';
import {
  Field,
  FieldControl,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
  FieldLegend,
  FieldRoot,
  FieldSet,
} from '../src/shared/components/ui/field';
import { Input } from '../src/shared/components/ui/input';
import {
  Dialog,
  DialogBody,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  OVERLAY_Z,
} from '../src/shared/components/ui/dialog';
import {
  InputGroup,
  InputGroupAddon,
  InputGroupButton,
  InputGroupInput,
  InputGroupText,
  InputGroupTextarea,
} from '../src/shared/components/ui/input-group';
import { AgentUserMessage } from '../src/features/agent/AgentMessage';
import { I18nProvider, useI18n, useT, type MessageKey } from '../src/shared/i18n';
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

describe('SearchInput', () => {
  it('is named by its label, shows it as the placeholder, and reports text rather than events', () => {
    const onChange = vi.fn();
    render(<SearchInput value="" onChange={onChange} label="Search keys" />);
    const field = screen.getByRole('textbox', { name: 'Search keys' });
    expect(field.getAttribute('placeholder')).toBe('Search keys');

    fireEvent.change(field, { target: { value: 'prod' } });

    expect(onChange.mock.calls).toEqual([['prod']]);
  });

  it('keeps a longer placeholder apart from the accessible name and clears to an empty string', () => {
    const onChange = vi.fn();
    render(
      <SearchInput value="prod" onChange={onChange} label="Search requests" placeholder="Model, key or request ID" />,
    );
    expect(screen.getByRole('textbox', { name: 'Search requests' }).getAttribute('placeholder')).toBe('Model, key or request ID');

    fireEvent.click(screen.getByRole('button', { name: 'Clear' }));

    expect(onChange.mock.calls).toEqual([['']]);
  });
});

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

describe('AppDrawer', () => {
  beforeEach(() => { window.localStorage.setItem('omc-lang', 'en'); });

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

  it('remembers a dragged width per panel within the window\'s bounds, and forgets it on a click', async () => {
    // jsdom's window is 1024px wide: a medium panel may grow until 248px of the page is left.
    const omc = installOmcApi({ preferences: { omc_drawer_widths: { audit: 700 } } });
    renderWithOmc(<AppDrawer open widthKey="price" title="Edit price">body</AppDrawer>);
    const edge = await screen.findByRole('separator', { name: 'Resize panel' });
    expect(edge.getAttribute('aria-valuemax')).toBe('776');
    expect(edge.getAttribute('aria-valuemin')).toBe('600');

    fireEvent.keyDown(edge, { key: 'Home' });
    await waitFor(() => expect(omc.preferenceWrites()).toEqual([
      { key: 'omc_drawer_widths', value: { audit: 700, price: 776 } },
    ]));
    expect(edge.getAttribute('aria-valuetext')).toBe('Panel width 776 pixels');

    // Enter is the keyboard's click on the edge.
    fireEvent.keyDown(edge, { key: 'Enter' });
    await waitFor(() => expect(omc.preferenceWrites().at(-1)).toEqual({ key: 'omc_drawer_widths', value: { audit: 700 } }));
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

describe('the translator', () => {
  function UnknownIds() {
    const t = useT();
    // A miss reaches the translator as plain text: the runtime answers any string with itself, and
    // this is the one place a caller has to say so.
    return <span>{t('toString' as MessageKey)} / {t('no.such.id' as MessageKey, { n: 1 })}</span>;
  }

  it('renders an id the catalog does not define as itself, including a name the prototype carries', () => {
    render(<I18nProvider><UnknownIds /></I18nProvider>);
    expect(document.body.textContent).toContain('toString / no.such.id');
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
});

describe('Field', () => {
  it('propagates invalid and disabled states across Base UI composable primitives and preserves declarative bindings', () => {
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
    expect(screen.getByText('Optional display name')).toBeTruthy();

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
    expect(screen.queryByText('Optional display name')).toBeNull();
  });
});

describe('Delegated tooltip cards', () => {
  it('draws a card as rows, keeps an echo silent, and closes the open hint when the pointer reaches it', async () => {
    const { DelegatedTooltipLayer } = await import('../src/shared/components/ui/tooltip');
    const { tipCard } = await import('../src/shared/components/common/tipCard');
    render(
      <div>
        <DelegatedTooltipLayer />
        <span data-testid="card" {...tipCard({ heading: 'Versus the previous period', rows: [{ label: 'Change', value: '+40.2%', tone: 'up' }], notes: ['Scaled from the robust average'] })}>40.2%</span>
        <span data-testid="echo" data-tip="1,234">1,234</span>
      </div>,
    );
    const card = screen.getByTestId('card');
    fireEvent.pointerDown(card, { pointerType: 'touch', clientX: 10, clientY: 10 });
    fireEvent.pointerUp(card, { pointerType: 'touch', clientX: 10, clientY: 10 });
    await waitFor(() => expect(document.querySelector('[data-slot="tooltip-readout"]')).not.toBeNull());
    const popup = document.querySelector('[data-slot="tooltip"]')!;
    expect(popup.textContent).toContain('Change');
    expect(popup.textContent).toContain('+40.2%');
    expect(popup.textContent).toContain('Scaled from the robust average');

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
    render(
      <div>
        <DelegatedTooltipLayer />
        <span data-testid="card" data-tip="Exact: 1,234,567 tokens">1.2M</span>
      </div>,
    );
    const trigger = screen.getByTestId('card');
    fireEvent.pointerMove(trigger, { pointerType: 'mouse' });
    await waitFor(() => expect(document.querySelector('[data-slot="tooltip"]')).not.toBeNull(), { timeout: 1000 });
    const popup = document.querySelector('[data-slot="tooltip"]')!;
    expect(popup.className).not.toContain('pointer-events-none');

    // The pointer crosses the gap into the card; its movement there keeps the hint open.
    fireEvent.pointerLeave(trigger, { pointerType: 'mouse' });
    fireEvent.pointerEnter(popup, { pointerType: 'mouse' });
    fireEvent.pointerMove(popup, { pointerType: 'mouse' });
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 300)); });
    expect(document.querySelector('[data-slot="tooltip"]')).toBe(popup);

    fireEvent.keyDown(document, { key: 'Escape' });
    await waitFor(() => expect(document.querySelector('[data-slot="tooltip"]')).toBeNull());
  });

  it('closes the card once the pointer leaves it, even after crossing the gap from the trigger', async () => {
    const { DelegatedTooltipLayer } = await import('../src/shared/components/ui/tooltip');
    resetHintWarmup();
    render(
      <div>
        <DelegatedTooltipLayer />
        <span data-testid="card" data-tip="Exact: 1,234,567 tokens">1.2M</span>
        <div data-testid="background">Background</div>
      </div>,
    );
    const trigger = screen.getByTestId('card');
    fireEvent.pointerMove(trigger, { pointerType: 'mouse' });
    await waitFor(() => expect(document.querySelector('[data-slot="tooltip"]')).not.toBeNull(), { timeout: 1000 });
    const popup = document.querySelector('[data-slot="tooltip"]')!;

    // Trigger -> gap -> card: crossing the gap leaves no trigger under the pointer, so the card's
    // own exit grace cannot be inferred from what the pointer is on. Then card -> background must
    // still end the reading, which is where the pointer-only bookkeeping used to go quiet.
    fireEvent.pointerMove(document.body, { pointerType: 'mouse' });
    fireEvent.pointerMove(popup, { pointerType: 'mouse' });
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 250)); });
    expect(document.querySelector('[data-slot="tooltip"]')).toBe(popup);

    fireEvent.pointerMove(screen.getByTestId('background'), { pointerType: 'mouse' });
    await waitFor(() => expect(document.querySelector('[data-slot="tooltip"]')).toBeNull(), { timeout: 1000 });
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

describe('Base UI Select, Tabs, Combobox & AutoComplete contracts', () => {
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

describe('Canonical control sizes (sm, default, lg)', () => {
  it('applies sm, default, and lg heights and right padding on NumberInput with and without step controls', () => {
    const { container, rerender } = render(<NumberInput aria-label="Port" value={8080} size="sm" />);
    const root = () => container.querySelector<HTMLElement>('[data-slot="number-input"]')!;

    expect(root().className).toContain('h-7');
    expect(root().className).toContain('pl-2');
    expect(root().className).toContain('pr-1.5');

    rerender(<NumberInput aria-label="Port" value={8080} size="sm" controls={false} />);
    expect(root().className).toContain('h-7');
    expect(root().className).toContain('pr-2');

    rerender(<NumberInput aria-label="Port" value={8080} />);
    expect(root().className).toContain('h-8');
    expect(root().className).toContain('pl-2.5');
    expect(root().className).toContain('pr-1.5');

    rerender(<NumberInput aria-label="Port" value={8080} size="default" controls={false} />);
    expect(root().className).toContain('h-8');
    expect(root().className).toContain('pr-2.5');

    rerender(<NumberInput aria-label="Port" value={8080} size="lg" />);
    expect(root().className).toContain('h-9');
    expect(root().className).toContain('pl-3');
    expect(root().className).toContain('pr-2');

    rerender(<NumberInput aria-label="Port" value={8080} size="lg" controls={false} />);
    expect(root().className).toContain('h-9');
    expect(root().className).toContain('pl-3');
    expect(root().className).toContain('pr-3');
  });

  it('applies sm, default, and lg item heights and padding on Segmented', () => {
    const options = [
      { value: 'a', label: 'Alpha' },
      { value: 'b', label: 'Beta' },
    ] as const;
    const { container, rerender } = render(<Segmented aria-label="Mode" options={options} value="a" size="sm" />);
    const firstItem = () => container.querySelector<HTMLElement>('[data-slot="segmented-item"]')!;

    expect(firstItem().className).toContain('min-h-6');
    expect(firstItem().className).toContain('px-2.5');
    expect(firstItem().className).toContain('py-0.5');

    rerender(<Segmented aria-label="Mode" options={options} value="a" />);
    expect(firstItem().className).toContain('min-h-7');
    expect(firstItem().className).toContain('px-3');
    expect(firstItem().className).toContain('py-1');

    rerender(<Segmented aria-label="Mode" options={options} value="a" size="lg" />);
    expect(firstItem().className).toContain('min-h-8');
    expect(firstItem().className).toContain('px-3.5');
    expect(firstItem().className).toContain('py-1.5');
  });

  it('maps sm, default, and lg onto Spinner icon dimensions', () => {
    const { container, rerender } = render(<Spinner size="sm" />);
    const icon = () => container.querySelector<SVGSVGElement>('[data-slot="spinner"]')!;

    expect(icon().getAttribute('class')).toContain('size-3.5');

    rerender(<Spinner />);
    expect(icon().getAttribute('class')).toContain('size-4');

    rerender(<Spinner size="lg" />);
    expect(icon().getAttribute('class')).toContain('size-6');
  });

  it('forwards sm, default, and lg sizes cleanly through CopyButton, ToolButton, SearchInput, SecretInput, Select, Combobox, and AutoComplete', () => {
    const { container } = renderWithOmc(
      <div>
        <CopyButton text="secret-key" label="Copy key" />
        <CopyButton text="secret-key" label="Copy icon default" size="default" />
        <CopyButton text="secret-key" label="Copy compact" showLabel size="sm" />
        <CopyButton text="secret-key" label="Copy full" showLabel size="default" />
        <ToolButton icon={<svg />} label="Reload" size="sm" />
        <SearchInput value="" onChange={() => undefined} label="Find" size="sm" />
        <SecretInput value="abc" onChange={() => undefined} aria-label="Token" size="lg" />
        <Select aria-label="Picker" size="lg" options={[{ value: 'x', label: 'X' }]} />
        <Combobox aria-label="Combo" size="sm" options={[{ value: 'x', label: 'X' }]} />
        <AutoComplete aria-label="Auto" size="lg" options={[{ value: 'x', label: 'X' }]} />
      </div>,
    );

    expect(screen.getByRole('button', { name: 'Copy key' }).getAttribute('data-size')).toBe('icon-sm');
    expect(screen.getByRole('button', { name: 'Copy icon default' }).getAttribute('data-size')).toBe('icon');
    expect(screen.getByRole('button', { name: 'Copy compact' }).getAttribute('data-size')).toBe('sm');
    expect(screen.getByRole('button', { name: 'Copy full' }).getAttribute('data-size')).toBe('default');
    expect(screen.getByRole('button', { name: 'Reload' }).getAttribute('data-size')).toBe('icon-sm');
    expect(container.querySelector('[data-slot="select-trigger"]')?.getAttribute('data-size')).toBe('lg');
    expect(container.querySelector('[data-slot="combobox-trigger"]')?.getAttribute('data-size')).toBe('sm');
    expect(container.querySelector('[data-slot="autocomplete"]')?.getAttribute('data-size')).toBe('lg');

    const inputWrappers = container.querySelectorAll<HTMLElement>('[data-slot="input"]');
    expect(inputWrappers[0]?.className).toContain('h-7');
    expect(inputWrappers[1]?.className).toContain('h-9');
  });

  it('applies sm and default density classes on Collapse, DeclarativeTabs, and DataTable', () => {
    const { container, rerender } = render(
      <div>
        <Collapse size="sm" items={[{ key: 'one', label: 'Section', children: 'Details' }]} />
        <DeclarativeTabs size="sm" items={[{ key: 'a', label: 'Tab A', children: 'Panel A' }]} />
        <DataTable
          size="sm"
          rowKey="id"
          columns={[{ key: 'name', title: 'Name', dataIndex: 'name' }]}
          dataSource={[{ id: '1', name: 'Row 1' }]}
        />
      </div>,
    );

    expect(container.querySelector('[data-slot="accordion-trigger"]')?.className).toContain('px-3');
    expect(container.querySelector('[data-slot="tabs-trigger"]')?.className).toContain('min-h-8');
    expect(container.querySelector('[data-slot="table-head"]')?.className).toContain('h-8');

    rerender(
      <div>
        <Collapse items={[{ key: 'one', label: 'Section', children: 'Details' }]} />
        <DeclarativeTabs items={[{ key: 'a', label: 'Tab A', children: 'Panel A' }]} />
        <DataTable
          rowKey="id"
          columns={[{ key: 'name', title: 'Name', dataIndex: 'name' }]}
          dataSource={[{ id: '1', name: 'Row 1' }]}
        />
      </div>,
    );

    expect(container.querySelector('[data-slot="accordion-trigger"]')?.className).toContain('px-4');
    expect(container.querySelector('[data-slot="tabs-trigger"]')?.className).not.toContain('min-h-8');
    expect(container.querySelector('[data-slot="table-head"]')?.className).toContain('h-9');
  });
});
