import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { PriceEditorDrawer } from '../src/features/pricing/components/PriceEditorDrawer';
import { CostBreakdownView } from '../src/features/pricing/components/CostBreakdownView';
import type { ModelPrice, PricingModelDetail, PricingResponse, UpstreamModel } from '../src/shared/types/pricing';
import { installOmcApi, type OmcApi } from './support/omcApi';
import { renderWithOmc } from './support/render';

const SHARED: ModelPrice = {
  model: 'gpt-5', prompt_price_per_1m: 2, completion_price_per_1m: 8, cache_read_price_per_1m: 0.5, cache_write_price_per_1m: 2,
  price_multiplier: 1, tiers: null, source: 'manual', upstream_id: '', match_kind: '', mode: 'custom', synced_at_ms: 0, updated_at_ms: 0,
};

const BOOK: PricingResponse = {
  source: 'openrouter', upstream_count: 0, unpriced: [], channel_models: [],
  models: [{ ...SHARED, usage_30d: { requests: 0, priced_requests: 0 } }],
  providers: [{ id: 'relay-0', family: 'openai-compatibility', name: 'Relay', channel: 'relay', priority: 1, is_oauth: false, models: ['gpt-5'] }],
  channels: [{ channel: 'relay', multiplier: 0.5, note: '', updated_at_ms: 0, is_configured: true, usage_30d: { requests: 0, priced_requests: 0 } }],
  sync: { known: true, running: false, state: { source: 'openrouter', last_error: '', last_matched: 0, last_unmatched: 0, updated_at_ms: 0 } },
};

function detail(channel: string | null): PricingModelDetail {
  return {
    model: 'gpt-5', price: SHARED, automatic: null, suggestions: [], candidate: null, versions: [],
    ...(channel ? { channel, is_inherited: true } : {}),
  };
}

function servePricing(api: OmcApi, price = SHARED) {
  api.on('GET', /\/pricing$/, () => BOOK);
  api.on('GET', /\/pricing\/models\/gpt-5$/, (request) => ({ ...detail(request.query.get('channel')), price }));
  api.on('PUT', /\/pricing\/models\/gpt-5$/, (request) => ({ price: { ...SHARED, ...(request.body as object), channel: request.query.get('channel') ?? undefined } }));
}

it('prices a channel separately only after the operator chooses to, and saves it to that channel', async () => {
  const api = installOmcApi();
  servePricing(api);
  const view = renderWithOmc(<PriceEditorDrawer model="gpt-5" channel="relay" isOpen onClose={vi.fn()} />);
  try {
    const inherited = await screen.findByTestId('pricing-scope-inherited');
    expect(within(inherited).getByText('Uses the shared price')).toBeTruthy();
    expect(screen.queryByTestId('pricing-editor-save')).toBeNull();

    fireEvent.click(within(inherited).getByTestId('pricing-scope-override'));
    const prompt = await screen.findByTestId('pricing-rate-prompt');
    fireEvent.change(prompt.querySelector('input') ?? prompt, { target: { value: '1' } });
    fireEvent.click(screen.getByTestId('pricing-editor-save'));

    await waitFor(() => expect(api.writes('/pricing/models/gpt-5')).toHaveLength(1));
    const [write] = api.writes('/pricing/models/gpt-5');
    expect(write.query.get('channel')).toBe('relay');
    expect(write.body).toMatchObject({ mode: 'custom', prompt_price_per_1m: 1, completion_price_per_1m: 8 });
  } finally {
    view.unmount();
  }
});

it('asks before a scope change discards an edit', async () => {
  const api = installOmcApi();
  servePricing(api);
  const view = renderWithOmc(<PriceEditorDrawer model="gpt-5" isOpen onClose={vi.fn()} />);
  try {
    const prompt = await screen.findByTestId('pricing-rate-prompt');
    const tabs = await screen.findAllByTestId('pricing-scope-tab');
    expect(tabs.map((tab) => tab.textContent)).toEqual(['Shared', 'Relay']);

    fireEvent.change(prompt.querySelector('input') ?? prompt, { target: { value: '3' } });
    fireEvent.click(tabs[1]);
    expect(await screen.findByText('Discard unsaved changes?')).toBeTruthy();
    expect(screen.queryByTestId('pricing-scope-inherited')).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: 'Discard' }));
    expect(await screen.findByTestId('pricing-scope-inherited')).toBeTruthy();
    expect(api.writes('/pricing/models/gpt-5')).toHaveLength(0);
  } finally {
    view.unmount();
  }
});

it('configures weekday, China holiday, and custom excluded dates on a time window and saves them', async () => {
  const api = installOmcApi();
  servePricing(api);
  const view = renderWithOmc(<PriceEditorDrawer model="gpt-5" isOpen onClose={vi.fn()} />);
  try {
    await screen.findByTestId('pricing-rate-prompt');
    fireEvent.click(screen.getByTestId('pricing-add-window-tier'));

    const windowRow = await screen.findByTestId('pricing-tier-row');
    const timeInputs = windowRow.querySelectorAll<HTMLInputElement>('input[type="time"]');
    expect(timeInputs).toHaveLength(2);
    fireEvent.change(timeInputs[0], { target: { value: '09:00' } });
    fireEvent.change(timeInputs[1], { target: { value: '12:00' } });

    // Default has all 7 weekdays pressed; unselect Sat and Sun for Mon–Fri peak schedule.
    const weekdayGroup = within(windowRow).getByTestId('pricing-tier-weekdays');
    fireEvent.click(within(weekdayGroup).getByRole('button', { name: 'Sat' }));
    fireEvent.click(within(weekdayGroup).getByRole('button', { name: 'Sun' }));

    // Enable built-in China public holiday exclusion.
    fireEvent.click(within(windowRow).getByTestId('pricing-tier-holiday-cn'));

    // Add a custom excluded date range and a single date.
    fireEvent.click(within(windowRow).getByTestId('pricing-tier-add-exclude-dates'));
    fireEvent.change(within(windowRow).getByTestId('pricing-tier-exclude-start'), { target: { value: '2026-10-01' } });
    fireEvent.change(within(windowRow).getByTestId('pricing-tier-exclude-end'), { target: { value: '2026-10-07' } });
    fireEvent.click(within(windowRow).getByTestId('pricing-tier-exclude-confirm'));

    fireEvent.change(within(windowRow).getByTestId('pricing-tier-exclude-start'), { target: { value: '2026-12-25' } });
    fireEvent.click(within(windowRow).getByTestId('pricing-tier-exclude-confirm'));

    const tags = within(windowRow).getByTestId('pricing-tier-exclude-tags');
    expect(tags.textContent).toContain('2026-10-01–2026-10-07');
    expect(tags.textContent).toContain('2026-12-25');

    // Double input rate inside the peak window (base is $2 -> peak is $4).
    const tierPrompt = within(windowRow).getByTestId('pricing-tier-prompt');
    fireEvent.change(tierPrompt.querySelector('input') ?? tierPrompt, { target: { value: '2' } });

    // Price overview ladder summarizes the weekday, holiday, and custom exclusions.
    const schedule = await screen.findByTestId('pricing-schedule');
    expect(schedule.textContent).toContain('Mon–Fri');
    expect(schedule.textContent).toContain('Excludes Chinese public holidays');

    // Save and verify the persisted tier wire payload.
    fireEvent.click(screen.getByTestId('pricing-editor-save'));
    await waitFor(() => expect(api.writes('/pricing/models/gpt-5')).toHaveLength(1));
    const [write] = api.writes('/pricing/models/gpt-5');
    expect(write.body).toMatchObject({
      mode: 'custom',
      tiers: [{
        utc_start: 900,
        utc_end: 1200,
        weekdays: [1, 2, 3, 4, 5],
        holiday_calendar: 'cn',
        exclude_dates: ['2026-10-01..2026-10-07', '2026-12-25'],
        prompt_price_per_1m: 4,
      }],
    });
  } finally {
    view.unmount();
  }
});

it('saves edits to a stored weekend tier without adding hours', async () => {
  const api = installOmcApi();
  servePricing(api, { ...SHARED, tiers: [{ weekdays: [6, 7], prompt_price_per_1m: 1 }] });
  const view = renderWithOmc(<PriceEditorDrawer model="gpt-5" isOpen onClose={vi.fn()} />);
  try {
    const row = await screen.findByTestId('pricing-tier-row');
    const prompt = within(row).getByTestId('pricing-tier-prompt');
    fireEvent.change(prompt.querySelector('input') ?? prompt, { target: { value: '0.25' } });

    fireEvent.click(screen.getByTestId('pricing-editor-save'));
    await waitFor(() => expect(api.writes('/pricing/models/gpt-5')).toHaveLength(1));
    expect(api.writes('/pricing/models/gpt-5')[0].body).toHaveProperty('tiers', [
      { weekdays: [6, 7], prompt_price_per_1m: 0.5 },
    ]);
  } finally {
    view.unmount();
  }
});

it('folds the price overview away with the last tier, even while the base is incomplete', async () => {
  const api = installOmcApi();
  servePricing(api, { ...SHARED, tiers: [{ weekdays: [6, 7], prompt_price_per_1m: 1 }] });
  const view = renderWithOmc(<PriceEditorDrawer model="gpt-5" isOpen onClose={vi.fn()} />);
  try {
    const row = await screen.findByTestId('pricing-tier-row');
    // The nearest open ancestor is the overview's fold.
    const fold = screen.getByTestId('pricing-schedule').closest('[data-open]');
    expect(fold).not.toBeNull();
    const prompt = screen.getByTestId('pricing-rate-prompt');
    fireEvent.change(prompt.querySelector('input') ?? prompt, { target: { value: '' } });
    // An incomplete base keeps the last saveable overview while the tier is still there.
    expect(fold?.hasAttribute('data-open')).toBe(true);
    fireEvent.click(within(row).getByRole('button', { name: 'Remove tier' }));
    await waitFor(() => expect(fold?.hasAttribute('data-open')).toBe(false));
  } finally {
    view.unmount();
  }
});

it('keeps a tier being filled in quiet until a save asks for it', async () => {
  const api = installOmcApi();
  servePricing(api);
  const view = renderWithOmc(<PriceEditorDrawer model="gpt-5" isOpen onClose={vi.fn()} />);
  try {
    await screen.findByTestId('pricing-rate-prompt');
    fireEvent.click(screen.getByTestId('pricing-add-window-tier'));
    const windowRow = await screen.findByTestId('pricing-tier-row');
    // A schedule without hours yet is unfinished, not wrong.
    expect(within(windowRow).queryByRole('alert')).toBeNull();
    expect(windowRow.hasAttribute('data-invalid')).toBe(false);

    fireEvent.click(screen.getByTestId('pricing-editor-save'));
    expect((await within(windowRow).findByRole('alert')).textContent).toContain('Pick a start and a different end time');
    expect(windowRow.hasAttribute('data-invalid')).toBe(true);
    const alert = within(windowRow).getByRole('alert');
    for (const input of windowRow.querySelectorAll('input[type="time"]')) {
      expect(input.getAttribute('aria-invalid')).toBe('true');
      expect(input.getAttribute('aria-describedby')).toBe(alert.id);
    }

    const timeInputs = windowRow.querySelectorAll<HTMLInputElement>('input[type="time"]');
    fireEvent.change(timeInputs[0], { target: { value: '09:00' } });
    fireEvent.change(timeInputs[1], { target: { value: '12:00' } });
    await waitFor(() => expect(within(windowRow).queryByRole('alert')).toBeNull());

    // Once the form was whole again, a new gap stays quiet until the next save.
    const weekdayGroup = within(windowRow).getByTestId('pricing-tier-weekdays');
    for (const day of ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun']) {
      fireEvent.click(within(weekdayGroup).getByRole('button', { name: day }));
    }
    expect(within(windowRow).queryByRole('alert')).toBeNull();
    fireEvent.click(screen.getByTestId('pricing-editor-save'));
    expect((await within(windowRow).findByRole('alert')).textContent).toContain('Select at least one active day of the week');
    expect(api.writes('/pricing/models/gpt-5')).toHaveLength(0);
  } finally {
    view.unmount();
  }
});

it('displays OpenRouter endpoint provenance in the editor summary and cost breakdown without repeating identical tags', async () => {
  const api = installOmcApi();
  const autoPrice: ModelPrice = {
    ...SHARED,
    model: 'kimi-k3.1-pro',
    prompt_price_per_1m: 2,
    completion_price_per_1m: 10,
    source: 'openrouter',
    upstream_id: 'moonshotai/kimi-k3.1-pro',
    endpoint_provider: 'Moonshot AI',
    endpoint_tag: 'moonshotai/mxfp4',
    match_kind: 'exact',
    mode: 'auto',
  };
  api.on('GET', /\/pricing$/, () => ({ ...BOOK, models: [{ ...autoPrice, usage_30d: { requests: 1, priced_requests: 1 } }] }));
  api.on('GET', /\/pricing\/models\/kimi-k3\.1-pro$/, () => ({
    model: 'kimi-k3.1-pro',
    price: autoPrice,
    automatic: {
      model: {
        id: 'moonshotai/kimi-k3.1-pro',
        canonical_slug: 'moonshotai/kimi-k3.1-pro',
        name: 'Moonshot: Kimi K3.1 Pro',
        author: 'moonshotai',
        context_length: 1048576,
        prompt_price_per_1m: 2,
        completion_price_per_1m: 10,
        cache_read_price_per_1m: 0.2,
        cache_write_price_per_1m: 2,
        endpoint_provider: 'Moonshot AI',
        endpoint_tag: 'moonshotai/mxfp4',
        tiers: null,
      },
      match_kind: 'exact',
    },
    suggestions: [],
    candidate: null,
    versions: [{ id: 1, available: true, effective_from_ms: 1700000000000, price: autoPrice }],
  }));

  const drawer = renderWithOmc(<PriceEditorDrawer model="kimi-k3.1-pro" isOpen onClose={vi.fn()} />);
  try {
    const summary = await screen.findByTestId('pricing-upstream-summary');
    expect(summary.textContent).toContain('Endpoint: Moonshot AI');
    expect(summary.textContent).toContain('moonshotai/mxfp4');
  } finally {
    drawer.unmount();
  }

  const breakdown = renderWithOmc(
    <CostBreakdownView
      model="gpt-5.4"
      breakdown={{
        accounting_status: 'complete',
        status: 'priced',
        stored_nanos: 2_500_000,
        recomputed_matches: true,
        price_version: {
          id: 2,
          available: true,
          effective_from_ms: 1700000000000,
          price: {
            ...autoPrice,
            model: 'gpt-5.4',
            upstream_id: 'openai/gpt-5.4',
            endpoint_provider: 'OpenAI',
            endpoint_tag: 'openai',
          },
        },
        quote: {
          buckets: [{ kind: 'prompt', tokens: 1000, rate_per_1m: 2.5, nanos: 2_500_000 }],
          model_multiplier: 1,
          channel_multiplier: 1,
          total_nanos: 2_500_000,
        },
      }}
    />,
  );
  try {
    const card = screen.getByTestId('cost-breakdown');
    expect(card.textContent).toContain('Endpoint: OpenAI');
    expect(card.textContent).not.toContain('OpenAIopenai');
    expect(card.textContent).not.toMatch(/Endpoint: OpenAI\s*openai/);
  } finally {
    breakdown.unmount();
  }
});

const LOOKALIKE: UpstreamModel = {
  id: 'deepseek/deepseek-v4-flash', canonical_slug: 'deepseek/deepseek-v4-flash-20260423',
  name: 'DeepSeek: DeepSeek V4 Flash 0423', author: 'deepseek', context_length: 1_048_576,
  prompt_price_per_1m: 0.09, completion_price_per_1m: 0.18,
  cache_read_price_per_1m: 0.018, cache_write_price_per_1m: 0.09, tiers: null,
};

it('opens a model that only resembles a listed one on its own rates, never on the lookalike', async () => {
  const api = installOmcApi();
  api.on('GET', /\/pricing$/, () => BOOK);
  api.on('GET', /\/pricing\/catalog$/, () => ({ source: 'openrouter', fetched_at_ms: 0, models: [LOOKALIKE], total: 1 }));
  api.on('GET', /\/pricing\/models\/deepseek-v4\.1-flash$/, () => ({
    model: 'deepseek-v4.1-flash', price: null, automatic: null, suggestions: [LOOKALIKE], candidate: null,
    versions: [],
  }));
  api.on('PUT', /\/pricing\/models\/deepseek-v4\.1-flash$/, (request) => ({ price: { ...SHARED, model: 'deepseek-v4.1-flash', ...(request.body as object) } }));
  const view = renderWithOmc(<PriceEditorDrawer model="deepseek-v4.1-flash" isOpen onClose={vi.fn()} />);
  try {
    // The lookalike is offered, not chosen: the draft starts on the operator's own rates.
    expect((await screen.findByTestId('pricing-mode-custom')).closest('[role="radio"]')?.getAttribute('aria-checked')).toBe('true');
    expect(screen.getByTestId('pricing-mode-linked').closest('[role="radio"]')?.getAttribute('aria-checked')).toBe('false');
    // Its blank rates are asked for by a save rather than locking Save away.
    fireEvent.click(screen.getByTestId('pricing-editor-save'));
    const prompt = screen.getByTestId('pricing-rate-prompt');
    await waitFor(() => expect((prompt.querySelector('input') ?? prompt).getAttribute('aria-invalid')).toBe('true'));
    expect((prompt.querySelector('input') ?? prompt).getAttribute('aria-required')).toBe('true');
    expect(screen.getAllByText('Enter this rate')).toHaveLength(2);
    expect(api.writes('/pricing/models/deepseek-v4.1-flash')).toHaveLength(0);

    // Choosing to link now opens an unselected picker, so saving still needs a deliberate click.
    fireEvent.click(screen.getByTestId('pricing-mode-linked'));
    expect(await screen.findByRole('listbox')).toBeTruthy();
    expect((screen.getByTestId('pricing-editor-save') as HTMLButtonElement).disabled).toBe(true);

    fireEvent.click(screen.getByRole('option', { name: /deepseek\/deepseek-v4-flash/ }));
    expect((screen.getByTestId('pricing-editor-save') as HTMLButtonElement).disabled).toBe(false);
    fireEvent.click(screen.getByTestId('pricing-editor-save'));
    await waitFor(() => expect(api.writes('/pricing/models/deepseek-v4.1-flash')).toHaveLength(1));
    expect(api.writes('/pricing/models/deepseek-v4.1-flash')[0].body).toMatchObject({
      mode: 'linked', upstream_id: 'deepseek/deepseek-v4-flash',
    });
  } finally {
    view.unmount();
  }
});
