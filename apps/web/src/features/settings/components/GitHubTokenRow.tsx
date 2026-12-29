import React from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { cn } from '@/shared/lib/utils';
import { Button } from '@/shared/components/ui/button';
import { Field } from '@/shared/components/ui/field';
import { api, apiErrorCode, describeError } from '../../../shared/api/client';
import { AppModal } from '../../../shared/components/common/AppModal';
import { ConfirmAction } from '../../../shared/components/common/ConfirmAction';
import { Fold } from '../../../shared/components/common/Fold';
import { MetaLine } from '../../../shared/components/common/MetaLine';
import { SecretInput } from '../../../shared/components/common/SecretInput';
import { DownOutlined, ExternalLinkOutlined } from '../../../shared/components/icons';
import { LoadFailure, useToast } from '../../../shared/components/feedback';
import { useT } from '../../../shared/i18n';
import type { MessageKey } from '../../../shared/i18n/catalog';
import {
  GITHUB_TOKEN_QUERY_KEY,
  type GitHubTokenStatus,
  type GitHubTokenTestResult,
} from '../../../shared/types/githubToken';
import dayjs from '../../../shared/utils/time';
import { useTimeZone } from '../../../shared/utils/TimeZoneProvider';
import { DialogSettingRow } from './DialogSettingRow';
import styles from './GitHubTokenRow.module.css';

const GITHUB_TOKEN_TEST_TOAST_KEY = 'github-token-test';

/** The two kinds of token GitHub issues, and what each needs for reading public repositories. */
const TOKEN_KINDS = [
  {
    prefix: 'ghp_',
    href: 'https://github.com/settings/tokens/new?description=Oh+My+CPA',
    titleKey: 'omc.github_token_guide_classic_title',
    permissionsKey: 'omc.github_token_guide_classic_permissions',
    expirationKey: 'omc.github_token_guide_classic_expiration',
    openKey: 'omc.github_token_guide_open_classic',
  },
  {
    prefix: 'github_pat_',
    href: 'https://github.com/settings/personal-access-tokens/new',
    titleKey: 'omc.github_token_guide_fine_grained_title',
    permissionsKey: 'omc.github_token_guide_fine_grained_permissions',
    expirationKey: 'omc.github_token_guide_fine_grained_expiration',
    openKey: 'omc.github_token_guide_open_fine_grained',
  },
] as const satisfies readonly Record<string, MessageKey | string>[];

/**
 * CPA's `server.github-token`, the one value behind CPA's plugin store and artifact downloads and OMC's
 * release checks alike. It is edited here, in CPA's configuration or in config.yaml, and is the same
 * token in all three.
 */
export function GitHubTokenRow() {
  const t = useT();
  const query = useQuery({ queryKey: GITHUB_TOKEN_QUERY_KEY, queryFn: api.getGitHubToken });
  const status = query.data;
  const [isEditing, setIsEditing] = React.useState(false);
  return (
    <>
      <DialogSettingRow
        id="github-token"
        label={t('omc.section_github_token')}
        hint={t('omc.github_token_desc')}
        value={status && (status.configured
          ? status.masked_token ? <code>{status.masked_token}</code> : t('omc.github_token_configured')
          : t('omc.github_token_not_configured'))}
        isDisabled={!status}
        onEdit={() => setIsEditing(true)}
      />
      {query.isError && !status && (
        <div className="settings-inline-notice">
          <LoadFailure
            title={t('omc.github_token_load_failed')}
            error={query.error}
            onRetry={() => { void query.refetch(); }}
          />
        </div>
      )}
      {status && <GitHubTokenDialog open={isEditing} status={status} onClose={() => setIsEditing(false)} />}
    </>
  );
}

function GitHubTokenDialog({ open, status, onClose }: { open: boolean; status: GitHubTokenStatus; onClose: () => void }) {
  useTimeZone();
  const t = useT();
  const toast = useToast();
  const queryClient = useQueryClient();
  const [draft, setDraft] = React.useState('');
  const formId = React.useId();
  const trimmedDraft = draft.trim();
  const tokenStateKey = `${status.cpa_revision}\0${status.configured ? '1' : '0'}\0${trimmedDraft}`;
  const activeTokenStateRef = React.useRef(tokenStateKey);

  // Sync the active key after commit and dismiss any previous quota-test toast when it moves.
  React.useEffect(() => {
    if (activeTokenStateRef.current === tokenStateKey) return;
    activeTokenStateRef.current = tokenStateKey;
    toast.dismiss(GITHUB_TOKEN_TEST_TOAST_KEY);
  }, [toast, tokenStateKey]);

  const syncCaches = (saved: GitHubTokenStatus) => {
    queryClient.setQueryData(GITHUB_TOKEN_QUERY_KEY, saved);
    if (!saved.cpa_revision) void queryClient.invalidateQueries({ queryKey: GITHUB_TOKEN_QUERY_KEY });
    void queryClient.invalidateQueries({ queryKey: ['management-config'] });
    void queryClient.invalidateQueries({ queryKey: ['management-system-info'] });
    void queryClient.invalidateQueries({ queryKey: ['management-plugin-store'] });
  };

  const saveMutation = useMutation({
    mutationFn: (token: string) => api.setGitHubToken({
      token,
      cpa_revision: status.cpa_revision,
    }),
    onSuccess: (saved, submittedToken) => {
      setDraft('');
      toast.dismiss(GITHUB_TOKEN_TEST_TOAST_KEY);
      syncCaches(saved);
      onClose();
      toast.success(submittedToken === '' ? t('omc.github_token_cleared') : t('omc.github_token_saved'));
    },
    onError: (error) => {
      if (apiErrorCode(error) === 'config_conflict') {
        toast.warning(t('omc.github_token_conflict'));
      } else {
        toast.error(t('omc.github_token_save_failed', { msg: describeError(error) }));
      }
      void queryClient.invalidateQueries({ queryKey: GITHUB_TOKEN_QUERY_KEY });
    },
  });

  const notifyTestResult = (result: GitHubTokenTestResult) => {
    const quotaDetail = result.limit !== undefined && result.limit > 0 && result.remaining !== undefined ? (
      <MetaLine className={styles['toast-quota']}>
        <span>
          {t('omc.github_token_quota_remaining', {
            remaining: result.remaining.toLocaleString('en'),
            limit: result.limit.toLocaleString('en'),
          })}
        </span>
        {result.reset_at_ms ? (
          <span>{t('omc.github_token_quota_reset', { time: dayjs(result.reset_at_ms).format('HH:mm') })}</span>
        ) : null}
      </MetaLine>
    ) : undefined;

    if (result.status === 'valid') {
      toast.success(t('omc.github_token_test_valid'), { detail: quotaDetail, key: GITHUB_TOKEN_TEST_TOAST_KEY });
      return;
    }
    if (result.status === 'anonymous') {
      toast.info(t('omc.github_token_test_anonymous'), { detail: quotaDetail, key: GITHUB_TOKEN_TEST_TOAST_KEY });
      return;
    }
    if (result.status === 'invalid') {
      toast.error(t('omc.github_token_test_invalid'), { key: GITHUB_TOKEN_TEST_TOAST_KEY });
      return;
    }
    toast.warning(t('omc.github_token_test_error'), {
      detail: result.message || undefined,
      key: GITHUB_TOKEN_TEST_TOAST_KEY,
    });
  };

  const testMutation = useMutation({
    mutationFn: ({ candidate }: { candidate?: string; stateKey: string }) => api.testGitHubToken(candidate),
    onSuccess: (result, variables) => {
      if (variables.stateKey !== activeTokenStateRef.current) return;
      notifyTestResult(result);
    },
    onError: (error, variables) => {
      if (variables.stateKey !== activeTokenStateRef.current) return;
      toast.error(t('omc.github_token_test_failed', { msg: describeError(error) }), {
        key: GITHUB_TOKEN_TEST_TOAST_KEY,
      });
    },
  });

  const isWriting = saveMutation.isPending;
  const isSaving = isWriting && saveMutation.variables !== '';
  const isClearing = isWriting && saveMutation.variables === '';
  const isWritable = Boolean(status.cpa_revision);
  const canSave = !isWriting && isWritable && trimmedDraft.length > 0;

  return (
    <AppModal
      open={open}
      title={t('omc.section_github_token')}
      onCancel={onClose}
      afterOpenChange={(isOpen) => { if (!isOpen) setDraft(''); }}
      footerStart={status.configured && (
        <ConfirmAction
          isDanger
          title={t('omc.github_token_clear_title')}
          description={t('omc.github_token_clear_desc')}
          confirmLabel={t('omc.github_token_clear')}
          isConfirming={isClearing}
          disabled={isWriting || !isWritable}
          onConfirm={() => saveMutation.mutateAsync('').catch(() => undefined)}
        >
          <Button danger disabled={isWriting || !isWritable}>{t('omc.github_token_clear')}</Button>
        </ConfirmAction>
      )}
      footer={(
        <>
          <Button
            loading={testMutation.isPending}
            disabled={isWriting || testMutation.isPending}
            onClick={() => testMutation.mutate({ candidate: trimmedDraft || undefined, stateKey: tokenStateKey })}
          >
            {t('omc.github_token_test')}
          </Button>
          <Button type="submit" form={formId} variant="primary" loading={isSaving} disabled={!canSave}>
            {t('common.save')}
          </Button>
        </>
      )}
      destroyOnHidden
      data-testid="omc-github-token-settings"
    >
      <form
        id={formId}
        onSubmit={(event) => {
          event.preventDefault();
          if (canSave) saveMutation.mutate(trimmedDraft);
        }}
      >
        <Field label={t('omc.github_token_input')}>
          <SecretInput
            value={draft}
            onChange={(event) => setDraft(event.target.value)}
            placeholder={status.configured ? t('omc.github_token_replace_placeholder') : 'github_pat_... / ghp_...'}
            disabled={isWriting || !isWritable}
            aria-label={t('omc.github_token_input')}
          />
        </Field>
      </form>
      <TokenGuide isInitiallyOpen={!status.configured} />
    </AppModal>
  );
}

/** How to make a token that can do no more than this needs; unfolded for a reader who has none yet. */
function TokenGuide({ isInitiallyOpen }: { isInitiallyOpen: boolean }) {
  const t = useT();
  const bodyId = React.useId();
  const [isOpen, setIsOpen] = React.useState(isInitiallyOpen);
  return (
    <div>
      <button
        type="button"
        className={styles['guide-toggle']}
        aria-expanded={isOpen}
        aria-controls={bodyId}
        onClick={() => setIsOpen((wasOpen) => !wasOpen)}
      >
        <DownOutlined className={cn(styles['guide-caret'], 'rtl-mirror')} aria-hidden="true" />
        <span className="glyph-label">{t('omc.github_token_guide_toggle')}</span>
      </button>
      <Fold isOpen={isOpen} id={bodyId} className={styles['guide']}>
        <p>{t('omc.github_token_guide_summary')}</p>
        <div className={styles['kinds']}>
          {TOKEN_KINDS.map((kind) => (
            <div key={kind.prefix} className={styles['kind']}>
              <h3 className={styles['kind-title']}>
                {t(kind.titleKey)}
                <code>{kind.prefix}</code>
              </h3>
              <dl>
                <dt>{t('omc.github_token_guide_label_permissions')}</dt>
                <dd>{t(kind.permissionsKey)}</dd>
                <dt>{t('omc.github_token_guide_label_expiration')}</dt>
                <dd>{t(kind.expirationKey)}</dd>
              </dl>
              <a href={kind.href} target="_blank" rel="noopener noreferrer">
                <span className="glyph-label">{t(kind.openKey)}</span>
                <ExternalLinkOutlined aria-hidden="true" />
              </a>
            </div>
          ))}
        </div>
        <p>{t('omc.github_token_guide_private_note')}</p>
      </Fold>
    </div>
  );
}
