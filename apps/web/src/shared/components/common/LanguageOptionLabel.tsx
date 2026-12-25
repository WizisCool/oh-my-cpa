import type { FC } from 'react';
import { languageExonym, type Lang, type LanguageOption } from '../../i18n/language';
import styles from './LanguageOptionLabel.module.css';

/**
 * Renders one language entry: its endonym in its own script (tagged with `lang` for assistive
 * tech and CJK glyph shaping), paired with its region-free exonym in the active reading language
 * when distinct. Shared by `LanguageSelect` and the header's compact language menu.
 */
export const LanguageOptionLabel: FC<{
  language: LanguageOption;
  displayLang: Lang;
}> = ({ language, displayLang }) => {
  const exonym = languageExonym(language, displayLang);
  return (
    <span className={styles['language-option']}>
      <span className={styles['language-endonym']} lang={language.locale} dir={language.dir}>
        {language.name}
      </span>
      {exonym && <span className={styles['language-exonym']}>{exonym}</span>}
    </span>
  );
};
