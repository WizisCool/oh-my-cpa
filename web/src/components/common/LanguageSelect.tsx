import React from 'react';
import clsx from 'clsx';
import type { ComboboxOption } from '@/components/ui/combobox';
import {
  LANGUAGES,
  languageExonym,
  matchesLanguageQuery,
  useI18n,
  useT,
  type Lang,
  type LanguageOption,
} from '../../i18n';
import { GlobalOutlined } from '../icons';
import { SearchSelect } from './SearchSelect';
import styles from './LanguageSelect.module.css';

interface LanguageSelectOption extends ComboboxOption {
  value: Lang;
  label: string;
  language: LanguageOption;
}

/**
 * Renders one language entry: its endonym in its own script (tagged with `lang` for assistive
 * tech and CJK glyph shaping), paired with its region-free exonym in the active reading language
 * when distinct. Shared by `LanguageSelect` and the header's compact language menu.
 */
export const LanguageOptionLabel: React.FC<{
  language: LanguageOption;
  displayLang: Lang;
}> = ({ language, displayLang }) => {
  const exonym = languageExonym(language, displayLang);
  return (
    <span className={styles['language-option']}>
      <span className={styles['language-endonym']} lang={language.locale}>
        {language.name}
      </span>
      {exonym && <span className={styles['language-exonym']}>{exonym}</span>}
    </span>
  );
};

export interface LanguageSelectProps {
  /** Controlled reading language; defaults to the active console language from `useI18n()`. */
  value?: Lang;
  /** Called when a language is picked; defaults to `useI18n().setLang`. */
  onChange?: (lang: Lang) => void;
  size?: 'sm' | 'default' | 'lg';
  block?: boolean;
  disabled?: boolean;
  id?: string;
  className?: string;
  popupClassName?: string;
  'aria-label'?: string;
  'aria-labelledby'?: string;
  'data-testid'?: string;
}

/**
 * Reusable reading-language picker.
 *
 * Uses a globe glyph and each language's endonym — never country flags — so a reader stuck in an
 * unfamiliar language can still find their own script. Renders a searchable popover on desktop and
 * a bottom sheet on narrow viewports so the control scales cleanly as languages are added.
 */
export const LanguageSelect: React.FC<LanguageSelectProps> = ({
  value,
  onChange,
  size = 'default',
  block = false,
  disabled = false,
  id,
  className,
  popupClassName,
  'aria-label': ariaLabel,
  'aria-labelledby': ariaLabelledBy,
  'data-testid': testId,
}) => {
  const t = useT();
  const { lang: activeLang, setLang } = useI18n();
  const selectedLang = value ?? activeLang;
  const handleSelect = onChange ?? setLang;

  const options = React.useMemo<LanguageSelectOption[]>(
    () =>
      LANGUAGES.map((language) => ({
        value: language.id,
        label: language.name,
        language,
      })),
    [],
  );

  const byId = React.useMemo(
    () => new Map<Lang, LanguageOption>(LANGUAGES.map((language) => [language.id, language])),
    [],
  );

  return (
    <SearchSelect<Lang, LanguageSelectOption>
      id={id}
      size={size}
      disabled={disabled}
      label={ariaLabel ?? t('omc.language')}
      aria-label={ariaLabel ?? (ariaLabelledBy ? undefined : t('omc.language'))}
      aria-labelledby={ariaLabelledBy}
      data-testid={testId}
      className={clsx(styles['language-select'], block && styles['is-block'], className)}
      classNames={{ popup: { root: clsx(styles['language-popup'], popupClassName) } }}
      popupMatchSelectWidth={false}
      listHeight={320}
      prefix={<GlobalOutlined />}
      value={selectedLang}
      options={options}
      onChange={(next) => {
        if (byId.has(next)) handleSelect(next);
      }}
      showSearch={{
        filterOption: (input, option) =>
          option ? matchesLanguageQuery(option.language, input, activeLang) : true,
      }}
      labelRender={({ value: current }) => {
        const matched = byId.get(current as Lang);
        if (!matched) return String(current);
        return (
          <span className={styles['language-selected']} lang={matched.locale}>
            {matched.name}
          </span>
        );
      }}
      optionRender={(option) => (
        <LanguageOptionLabel language={option.data.language} displayLang={activeLang} />
      )}
    />
  );
};
