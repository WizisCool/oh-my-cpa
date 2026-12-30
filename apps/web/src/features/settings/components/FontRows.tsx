import type { MessageKey } from '../../../shared/i18n/catalog';
import { MetaLine } from '../../../shared/components/common/MetaLine';
import React from 'react';
import { AutoComplete } from '@/shared/components/ui/autocomplete';
import type { SelectOptionItem } from '@/shared/components/ui/select';
import { Button } from '@/shared/components/ui/button';
import { useMutation, useQueryClient } from '@tanstack/react-query';

import { api, apiErrorCode } from '../../../shared/api/client';
import { useT } from '../../../shared/i18n';
import { useDeviceFonts, useFontLibrary, useFontRoles, useLocalFonts } from '../../../shared/hooks/useFonts';
import { forgetLibraryFont, registerLibraryFont } from '../../../shared/theme/fontLibrary';
import { isFontAvailable, type LocalFont } from '../../../shared/theme/localFonts';
import {
  BUILT_IN_FONTS,
  FONT_PREFERENCE_KEY,
  FONT_ROLES,
  FONT_UPLOAD_ACCEPT,
  FONTS_QUERY_KEY,
  GOOGLE_FONT_SUGGESTIONS,
  builtInRef,
  fontStackFor,
  libraryRef,
  localFamilyOf,
  localRef,
  withDeviceFonts,
  type FontRole,
  type InstalledFont,
} from '../../../shared/types/fonts';
import { formatBytes, joinPhrases } from '../../../shared/utils/format';
import { ConfirmAction } from '../../../shared/components/common/ConfirmAction';
import { EmptyState } from '../../../shared/components/common/EmptyState';
import { SearchSelect } from '../../../shared/components/common/SearchSelect';
import { SettingRow } from '../../../shared/components/common/SettingRow';
import { useToast } from '../../../shared/components/feedback';
import { CloudDownloadOutlined, DeleteOutlined, ExternalLinkOutlined, UploadOutlined } from '../../../shared/components/icons';
import { AppModal } from '../../../shared/components/common/AppModal';
import { omcSettingRowId } from '../../../shared/types/omcSettings';
import { DialogSettingRow } from './DialogSettingRow';
import styles from './FontRows.module.css';

const ROLE_ROWS = {
  ui: { id: 'font-ui', label: 'omc.font_ui', description: 'omc.font_ui_desc' },
  mono: { id: 'font-mono', label: 'omc.font_mono', description: 'omc.font_mono_desc' },
} as const satisfies Record<FontRole, { id: string; label: MessageKey; description: MessageKey }>;

const ERROR_KEYS: Record<string, MessageKey> = {
  font_invalid_file: 'omc.font_error_invalid',
  font_too_large: 'omc.font_error_too_large',
  font_limit: 'omc.font_error_limit',
  font_invalid_family: 'omc.font_error_family',
  font_not_found: 'omc.font_error_missing',
  font_google_family_not_found: 'omc.font_error_google_missing',
  font_google_unreachable: 'omc.font_error_google_unreachable',
};

function useFontErrorText() {
  const t = useT();
  return React.useCallback((error: unknown) => {
    const key = ERROR_KEYS[apiErrorCode(error) ?? ''];
    return key ? t(key) : undefined;
  }, [t]);
}

type DeviceFonts = ReturnType<typeof useLocalFonts>;

/**
 * The console's typefaces: one picker per role, and the library behind them.
 *
 * The library is one collection of installed families, filled by upload or from Google Fonts, from which
 * each role is chosen, so "which fonts this deployment has" stays apart from "which font this role uses".
 * Installing switches nothing and switching downloads nothing: every family in a picker is already stored
 * here or on the device, so a choice repaints the console on the frame it is made.
 */
export const FontRows: React.FC = () => {
  const t = useT();
  const library = useFontLibrary();
  const local = useLocalFonts();
  const fonts = React.useMemo(() => library.data ?? [], [library.data]);
  const [isLibraryOpen, setIsLibraryOpen] = React.useState(false);

  // Each picker option draws its family's own name in that family. That is the preview: the
  // browser fetches only the slices those few characters need.
  React.useEffect(() => {
    fonts.forEach((font) => registerLibraryFont(font));
  }, [fonts]);

  return (
    <>
      {FONT_ROLES.map((role) => (
        <SettingRow
          key={role}
          id={omcSettingRowId(ROLE_ROWS[role].id)}
          label={t(ROLE_ROWS[role].label)}
          hint={t(ROLE_ROWS[role].description)}
          controlWidth="medium"
          control={<FontPicker role={role} fonts={fonts} localFonts={local.fonts} />}
        />
      ))}
      <DialogSettingRow
        id="font-library"
        label={t('omc.font_library')}
        hint={t('omc.font_library_desc')}
        value={fonts.length > 0 ? t('omc.font_library_count', { n: fonts.length }) : undefined}
        onEdit={() => setIsLibraryOpen(true)}
      />
      <FontLibraryDialog open={isLibraryOpen} fonts={fonts} local={local} isLoading={library.isPending} onClose={() => setIsLibraryOpen(false)} />
    </>
  );
};

type FontOption = SelectOptionItem<string> & { searchText: string };

function fontOption(value: string, name: string, stack: string, label: React.ReactNode = name): FontOption {
  return { value, title: name, searchText: name, label: <span style={{ fontFamily: stack }}>{label}</span> };
}

/**
 * One role's picker: the built-ins, the library, and the families on this device. The mono
 * role lists only the device's monospaced families, though a family typed by name is offered
 * to either role.
 *
 * A built-in or library family is the shared choice and follows the operator to every device.
 * A device family is kept by this browser alone and stands over the shared choice here; picking
 * a shared one again hands the role back to it.
 */
const FontPicker: React.FC<{ role: FontRole; fonts: readonly InstalledFont[]; localFonts: readonly LocalFont[] }> = ({ role, fonts, localFonts }) => {
  const t = useT();
  const { value: shared, loaded, setRole } = useFontRoles();
  const { device, setDeviceFont } = useDeviceFonts();
  const value = withDeviceFonts(shared, device);
  const [query, setQuery] = React.useState('');
  const choose = (next: string) => {
    setQuery('');
    const family = localFamilyOf(next);
    setDeviceFont(role, family);
    if (family === undefined && next !== shared[role]) void setRole(role, next);
  };

  const options = React.useMemo(() => {
    const builtIns = BUILT_IN_FONTS.map((font) => fontOption(builtInRef(font.id), t(font.nameKey), font.stack));
    const installed = fonts.map((font) => fontOption(libraryRef(font.id), font.family, fontStackFor(libraryRef(font.id), role, fonts)));
    const families = localFonts.filter((font) => role === 'ui' || font.isMonospace).map((font) => font.family);
    const chosen = localFamilyOf(value[role]);
    if (chosen !== undefined && !families.includes(chosen)) families.unshift(chosen);
    const typed = query.trim();
    const isKnown = (family: string) => families.some((candidate) => candidate.toLocaleLowerCase() === family.toLocaleLowerCase());
    const onDevice = families.map((family) => fontOption(localRef(family), family, fontStackFor(localRef(family), role, fonts)));
    if (typed && !isKnown(typed) && isFontAvailable(typed)) {
      onDevice.unshift(fontOption(localRef(typed), typed, fontStackFor(localRef(typed), role, fonts), t('omc.font_local_use', { family: typed })));
    }
    const groups = [
      { label: t('omc.font_group_builtin'), options: builtIns },
      { label: t('omc.font_group_library'), options: installed },
      { label: t('omc.font_group_local'), options: onDevice },
    ];
    return groups.filter((group) => group.options.length > 0);
  }, [fonts, localFonts, query, role, t, value]);

  return (
    <SearchSelect<string, FontOption>
      label={t(ROLE_ROWS[role].label)}
      value={value[role]}
      disabled={!loaded}
      onChange={choose}
      onOpenChange={(isOpen) => { if (!isOpen) setQuery(''); }}
      showSearch={{ searchValue: query, onSearch: setQuery, optionFilterProp: 'searchText' }}
      popupMatchSelectWidth={false}
      options={options as unknown as FontOption[]}
    />
  );
};

const GOOGLE_FONTS_SITE = 'https://fonts.google.com/';

/**
 * FontLibraryDialog is every family there is to choose from: installing from Google Fonts,
 * uploading, the installed families, and what the console has found on this device.
 *
 * The Google install is a field inside the dialog rather than a dialog of its own, so the
 * library never stacks a second modal over the first. The server does the download so
 * installed library families are served from the console's own origin rather than fetched
 * live by the browser while browsing; Google's catalogue is linked for previews, and an
 * installed family previews itself in the list the moment it lands.
 */
const FontLibraryDialog: React.FC<{
  open: boolean;
  fonts: readonly InstalledFont[];
  local: DeviceFonts;
  isLoading: boolean;
  onClose: () => void;
}> = ({ open, fonts, local, isLoading, onClose }) => {
  const t = useT();
  const toast = useToast();
  const queryClient = useQueryClient();
  const errorText = useFontErrorText();
  const fileInput = React.useRef<HTMLInputElement>(null);
  const [family, setFamily] = React.useState('');
  const abort = React.useRef<AbortController | null>(null);

  const addToLibrary = (font: InstalledFont) => {
    queryClient.setQueryData<InstalledFont[]>(FONTS_QUERY_KEY, (cached) => [font, ...(cached ?? [])]);
    toast.success(t('omc.font_added', { family: font.family }));
  };
  const install = useMutation({
    mutationFn: (name: string) => {
      abort.current = new AbortController();
      return api.installGoogleFont(name, abort.current.signal);
    },
    onSuccess: (font) => {
      addToLibrary(font);
      setFamily('');
    },
    onError: (error) => {
      if (error instanceof DOMException && error.name === 'AbortError') return;
      toast.error(errorText(error) ?? t('omc.font_install_failed'), { error });
    },
  });
  const upload = useMutation({
    mutationFn: (files: File[]) => api.uploadFont(files),
    onSuccess: addToLibrary,
    onError: (error) => toast.error(errorText(error) ?? t('omc.font_upload_failed'), { error }),
  });

  const trimmed = family.trim();
  const query = trimmed.toLocaleLowerCase();
  const suggestions = GOOGLE_FONT_SUGGESTIONS
    .filter((suggestion) => suggestion.family.toLocaleLowerCase().includes(query))
    .map((suggestion) => ({
      value: suggestion.family,
      label: (
        <span className={styles.suggestion}>
          <span>{suggestion.family}</span>
          <MetaLine className={styles.meta}>
            {t(`omc.font_category_${suggestion.category}`)}
            {suggestion.isCjk ? t('omc.font_cjk') : ''}
          </MetaLine>
        </span>
      ),
    }));
  const close = () => {
    abort.current?.abort();
    onClose();
  };

  return (
    <AppModal
      open={open}
      title={t('omc.font_library')}
      onCancel={close}
      footer={null}
      size="large"
      destroyOnHidden
    >
      <div className={styles.dialog}>
        <section className={styles.section} aria-label={t('omc.font_google_title')}>
          <div className={styles['section-head']}>
            <span className={styles['field-label']}>{t('omc.font_google_title')}</span>
            <a className={styles.browse} href={GOOGLE_FONTS_SITE} target="_blank" rel="noreferrer noopener">
              <span className="glyph-label">{t('omc.font_google_browse')}</span>
              <ExternalLinkOutlined aria-hidden="true" />
            </a>
          </div>
          <form
            className={styles['install-row']}
            onSubmit={(event) => {
              event.preventDefault();
              if (trimmed && !install.isPending) install.mutate(trimmed);
            }}
          >
            <AutoComplete
              className={styles['install-field']}
              value={family}
              options={suggestions}
              onChange={setFamily}
              disabled={install.isPending}
              placeholder="Noto Sans SC"
              aria-label={t('omc.font_google_family')}
            />
            <Button variant="primary" type="submit" icon={<CloudDownloadOutlined />} disabled={!trimmed} loading={install.isPending}>
              {t('omc.font_install')}
            </Button>
          </form>
          <p className={styles.note}>{t(install.isPending ? 'omc.font_google_installing' : 'omc.font_google_note')}</p>
        </section>

        <section className={styles.section} aria-label={t('omc.font_installed')}>
          <div className={styles['section-head']}>
            <span className={styles['field-label']}>{t('omc.font_installed')}</span>
            <Button size="sm" icon={<UploadOutlined />} loading={upload.isPending} onClick={() => fileInput.current?.click()}>{t('omc.font_upload')}</Button>
            <input
              ref={fileInput}
              type="file"
              multiple
              hidden
              accept={FONT_UPLOAD_ACCEPT}
              aria-label={t('omc.font_upload')}
              onChange={(event) => {
                const files = Array.from(event.target.files ?? []);
                event.target.value = '';
                if (files.length) upload.mutate(files);
              }}
            />
          </div>
          {fonts.length > 0
            ? <FontLibraryList fonts={fonts} />
            : !isLoading && <EmptyState size="compact" title={t('omc.font_library_empty')} description={t('omc.font_library_desc')} />}
        </section>

        {local.isListable && (
          <section className={styles.section} aria-label={t('omc.font_local')}>
            <div className={styles['section-head']}>
              <span className={styles['field-label']}>{t('omc.font_local')}</span>
              {!local.isComplete && (
                <Button
                  size="sm"
                  loading={local.isListing}
                  onClick={() => { void local.listAll().then((isListed) => { if (!isListed) toast.error(t('omc.font_local_denied')); }); }}
                >
                  {t('omc.font_local_list_all')}
                </Button>
              )}
            </div>
            <p className={styles.note}>{t(local.isComplete ? 'omc.font_local_all' : 'omc.font_local_common', { n: local.fonts.length })}</p>
          </section>
        )}
      </div>
    </AppModal>
  );
};

const FontLibraryList: React.FC<{ fonts: readonly InstalledFont[] }> = ({ fonts }) => {
  const t = useT();
  const toast = useToast();
  const queryClient = useQueryClient();
  const { value: roles } = useFontRoles();
  const errorText = useFontErrorText();
  const remove = useMutation({
    mutationFn: (font: InstalledFont) => api.deleteFont(font.id),
    onSuccess: (_, font) => {
      forgetLibraryFont(font.id);
      queryClient.setQueryData<InstalledFont[]>(FONTS_QUERY_KEY, (cached) => (cached ?? []).filter((candidate) => candidate.id !== font.id));
      // The server cleared every role that used the family in the same transaction; the
      // cached preference is brought into line rather than refetched, so no other key's
      // in-flight write is overwritten by an older server copy.
      queryClient.setQueryData<Record<string, unknown>>(['preferences'], (cached) => {
        const stored = cached?.[FONT_PREFERENCE_KEY];
        if (!stored || typeof stored !== 'object') return cached;
        const next = Object.fromEntries(Object.entries(stored).filter(([, ref]) => ref !== libraryRef(font.id)));
        return { ...cached, [FONT_PREFERENCE_KEY]: next };
      });
      toast.success(t('omc.font_deleted', { family: font.family }));
    },
    onError: (error) => toast.error(errorText(error) ?? t('omc.font_delete_failed'), { error }),
  });

  return (
    <ul className={styles.library} aria-label={t('omc.font_installed')}>
      {fonts.map((font) => {
        const stack = fontStackFor(libraryRef(font.id), 'ui', fonts);
        const usedBy = FONT_ROLES.filter((role) => roles[role] === libraryRef(font.id)).map((role) => t(ROLE_ROWS[role].label));
        return (
          <li key={font.id} className={styles.row}>
            <div className={styles.identity}>
              <span className={styles.family} style={{ fontFamily: stack }}>{font.family}</span>
              <MetaLine className={styles.meta}>
                {t(font.source === 'google' ? 'omc.font_source_google' : 'omc.font_source_upload')}
                {font.faces.length === 1 ? t('omc.font_file_single') : t('omc.font_files', { n: font.faces.length })}
                {formatBytes(font.byte_size)}
                {usedBy.length > 0 && <b>{t('omc.font_in_use', { roles: joinPhrases(t, usedBy) })}</b>}
              </MetaLine>
            </div>
            <ConfirmAction
              title={t('omc.font_delete_confirm', { family: font.family })}
              description={usedBy.length ? t('omc.font_delete_in_use') : undefined}
              confirmLabel={t('common.delete')}
              isDanger
              isConfirming={remove.isPending && remove.variables?.id === font.id}
              onConfirm={() => remove.mutateAsync(font).catch(() => undefined)}
            >
              <Button variant="ghost" icon={<DeleteOutlined />} aria-label={t('omc.font_delete', { family: font.family })} />
            </ConfirmAction>
          </li>
        );
      })}
    </ul>
  );
};
