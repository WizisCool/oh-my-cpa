/**
 * Which reading language the console keeps for a browser.
 *
 * A visit reads the language the deployment pinned (`OMCPA_DEFAULT_LANGUAGE`), or its own when the
 * deployment pinned none, until the reader chooses one - and only that choice is stored. Storing
 * the language a visit arrived in would pin this browser to what happened to be in force at the
 * time, so neither a changed default nor the reader's own browser could reach it again.
 */
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { I18nProvider, LANGUAGES, useI18n, type Lang } from '../src/shared/i18n';
import { LanguageSelect } from '../src/shared/components/common/LanguageSelect';

/** The language the console is reading, and the switch a reader would use to leave it. */
function Probe() {
  const { lang, setLang } = useI18n();
  return (
    <button type="button" onClick={() => setLang('zh')}>
      {lang}
    </button>
  );
}

describe('the reading language a visit starts in', () => {
  beforeEach(() => {
    // The suite's shared default, so a test that stores nothing starts with no saved choice.
    window.localStorage.removeItem('omc-lang');
  });

  it('reads the deployment pin without storing it', () => {
    window.__OMCPA_CONFIG__ = { defaultLanguage: 'en' };
    render(<I18nProvider><Probe /></I18nProvider>);

    expect(screen.getByRole('button').textContent).toBe('en');
    expect(document.documentElement.lang).toBe('en');
    expect(window.localStorage.getItem('omc-lang')).toBeNull();
  });

  it('reads the browser language when the deployment pins none', () => {
    vi.stubGlobal('navigator', { languages: ['en-GB', 'en'], language: 'en-GB' });
    render(<I18nProvider><Probe /></I18nProvider>);

    expect(screen.getByRole('button').textContent).toBe('en');
    expect(window.localStorage.getItem('omc-lang')).toBeNull();
  });

  it('stores the language the reader picks', () => {
    window.__OMCPA_CONFIG__ = { defaultLanguage: 'en' };
    render(<I18nProvider><Probe /></I18nProvider>);

    fireEvent.click(screen.getByRole('button'));

    expect(screen.getByRole('button').textContent).toBe('zh');
    expect(window.localStorage.getItem('omc-lang')).toBe('zh');
  });

  it('loads and remembers Persian without changing the document direction', async () => {
    window.__OMCPA_CONFIG__ = { defaultLanguage: 'en' };
    function PersianProbe() {
      const { setLang, t } = useI18n();
      return <><span>{t('common.save')}</span><button onClick={() => setLang('fa')}>Persian</button></>;
    }
    const originalDirection = document.documentElement.dir;
    const tree = <I18nProvider><PersianProbe /></I18nProvider>;
    const view = render(tree);
    fireEvent.click(screen.getByRole('button', { name: 'Persian' }));
    await waitFor(() => expect(screen.getByText('ذخیره')).toBeTruthy());
    expect(document.documentElement.lang).toBe('fa-IR');
    expect(document.documentElement.dir).toBe(originalDirection);
    expect(window.localStorage.getItem('omc-lang')).toBe('fa');
    view.unmount();
    render(tree);
    await waitFor(() => expect(screen.getByText('ذخیره')).toBeTruthy());
    expect(document.documentElement.lang).toBe('fa-IR');
    expect(document.documentElement.dir).toBe(originalDirection);
  });
});

describe('LanguageSelect', () => {
  beforeEach(() => {
    window.localStorage.removeItem('omc-lang');
    window.__OMCPA_CONFIG__ = { defaultLanguage: 'en' };
  });

  it('displays endonyms with lang attributes, filters by query, and switches the active language', async () => {
    render(<I18nProvider><LanguageSelect /></I18nProvider>);

    const trigger = screen.getByRole('combobox', { name: 'Language' });
    const selected = trigger.querySelector('[lang]');
    expect(selected?.textContent).toBe('English');
    expect(selected?.getAttribute('lang')).toBe('en');

    fireEvent.click(trigger);

    const search = await screen.findByPlaceholderText('Search');
    const listbox = screen.getByRole('listbox', { name: 'Language' });
    expect(within(listbox).getAllByRole('option')).toHaveLength(LANGUAGES.length);

    // Every option tags its endonym with its own BCP 47 locale and shows a region-free exonym for non-active languages.
    const zhOption = within(listbox).getByRole('option', { name: /简体中文/ });
    expect(zhOption.querySelector('[lang="zh-CN"]')?.textContent).toBe('简体中文');
    expect(zhOption.textContent).toContain('Simplified Chinese');

    // Diacritic-insensitive search finds Vietnamese and selects it cleanly.
    fireEvent.change(search, { target: { value: 'tieng' } });
    const filtered = within(listbox).getAllByRole('option');
    expect(filtered).toHaveLength(1);
    expect(filtered[0].querySelector('[lang="vi-VN"]')?.textContent).toBe('Tiếng Việt');

    fireEvent.click(filtered[0]);
    await waitFor(() => expect(window.localStorage.getItem('omc-lang')).toBe('vi'), { timeout: 5000 });
    await waitFor(() => expect(document.documentElement.lang).toBe('vi-VN'), { timeout: 5000 });
  });

  it('supports controlled value/onChange without mutating the provider language', async () => {
    const onChange = vi.fn();
    render(
      <I18nProvider>
        <LanguageSelect value={'zh' as Lang} onChange={onChange} aria-label="Preferred language" />
      </I18nProvider>,
    );

    const trigger = screen.getByRole('combobox', { name: 'Preferred language' });
    expect(trigger.textContent).toContain('简体中文');

    fireEvent.click(trigger);
    const listbox = await screen.findByRole('listbox', { name: 'Preferred language' });
    fireEvent.click(within(listbox).getByRole('option', { name: /English/ }));

    expect(onChange).toHaveBeenCalledWith('en');
    expect(window.localStorage.getItem('omc-lang')).toBeNull();
  });

  it('opens a bottom sheet on narrow viewports so many languages stay usable on phones', async () => {
    const originalMatchMedia = window.matchMedia;
    vi.spyOn(window, 'matchMedia').mockImplementation((query: string) => ({
      matches: query.includes('max-width: 900px') || query.includes('max-width: 640px'),
      media: query,
      onchange: null,
      addEventListener: () => undefined,
      removeEventListener: () => undefined,
      addListener: () => undefined,
      removeListener: () => undefined,
      dispatchEvent: () => false,
    } as MediaQueryList));

    try {
      render(<I18nProvider><LanguageSelect /></I18nProvider>);
      fireEvent.click(screen.getByRole('combobox', { name: 'Language' }));

      const dialog = await screen.findByRole('dialog');
      const listbox = within(dialog).getByRole('listbox', { name: 'Language' });
      fireEvent.click(within(listbox).getByRole('option', { name: /简体中文/ }));

      await waitFor(() => expect(window.localStorage.getItem('omc-lang')).toBe('zh'));
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
    } finally {
      window.matchMedia = originalMatchMedia;
    }
  });

  it('opens cleanly inside ActionMenu on phone viewports without closing the picker sheet', async () => {
    const { ActionMenu } = await import('../src/shared/components/common/ActionMenu');
    const originalMatchMedia = window.matchMedia;
    vi.spyOn(window, 'matchMedia').mockImplementation((query: string) => ({
      matches: query.includes('max-width: 900px') || query.includes('max-width: 640px'),
      media: query,
      onchange: null,
      addEventListener: () => undefined,
      removeEventListener: () => undefined,
      addListener: () => undefined,
      removeListener: () => undefined,
      dispatchEvent: () => false,
    } as MediaQueryList));

    try {
      const onAction = vi.fn();
      render(
        <I18nProvider>
          <ActionMenu label="Tools">
            <LanguageSelect block aria-label="Language" />
            <button type="button" onClick={onAction}>Secondary action</button>
          </ActionMenu>
        </I18nProvider>,
      );

      fireEvent.click(screen.getByRole('button', { name: 'Tools' }));
      const trigger = await screen.findByRole('combobox', { name: 'Language' });
      fireEvent.click(trigger);

      const sheet = await screen.findByRole('dialog', { name: 'Language' });
      // Closing the portaled sheet must not bubble up and dismiss the parent ActionMenu.
      fireEvent.click(within(sheet).getByRole('button', { name: 'Close' }));
      await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Language' })).toBeNull());
      expect(document.querySelector('[data-slot="popover-content"][data-open]')).not.toBeNull();

      fireEvent.click(screen.getByRole('combobox', { name: 'Language' }));
      const reopened = await screen.findByRole('dialog', { name: 'Language' });
      const listbox = within(reopened).getByRole('listbox', { name: 'Language' });
      fireEvent.click(within(listbox).getByRole('option', { name: /简体中文/ }));

      await waitFor(() => expect(window.localStorage.getItem('omc-lang')).toBe('zh'));
      await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Language' })).toBeNull());
      expect(document.querySelector('[data-slot="popover-content"][data-open]')).not.toBeNull();

      // Clicking a genuine menu action still dismisses ActionMenu.
      fireEvent.click(screen.getByRole('button', { name: 'Secondary action' }));
      expect(onAction).toHaveBeenCalledTimes(1);
      await waitFor(() => expect(document.querySelector('[data-slot="popover-content"][data-open]')).toBeNull());
    } finally {
      window.matchMedia = originalMatchMedia;
    }
  });
});
