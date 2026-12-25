import React from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Button } from '@/shared/components/ui/button';
import { api, apiErrorCode, describeError } from '../../../shared/api/client';
import { useT } from '../../../shared/i18n';
import dayjs from '../../../shared/utils/time';
import { useTimeZone } from '../../../shared/utils/TimeZoneProvider';
import {
  GITHUB_TOKEN_QUERY_KEY,
  type GitHubTokenStatus,
  type GitHubTokenTestResult,
} from '../../../shared/types/githubToken';
import { SettingsGroup } from '../../../shared/components/common/SettingsGroup';
import { SettingRow } from '../../../shared/components/common/SettingRow';
import { SecretInput } from '../../../shared/components/common/SecretInput';
import { StatusLabel } from '../../../shared/components/common/StatusLabel';
import { ConfirmAction } from '../../../shared/components/common/ConfirmAction';
import { MetaLine } from '../../../shared/components/common/MetaLine';
import { Fold } from '../../../shared/components/common/Fold';
import { DownOutlined, ExternalLinkOutlined, RightOutlined } from '../../../shared/components/icons';
import { LoadFailure, useToast } from '../../../shared/components/feedback';
import styles from './GitHubTokenSettings.module.css';

const GITHUB_TOKEN_TEST_TOAST_KEY = 'github-token-test';
const GITHUB_FINE_GRAINED_TOKEN_URL = 'https://github.com/settings/personal-access-tokens/new';
const GITHUB_CLASSIC_TOKEN_URL = 'https://github.com/settings/tokens/new?description=Oh+My+CPA';

function GitHubTokenForm({ status }: { status: GitHubTokenStatus }) {
  useTimeZone();
  const t = useT();
  const toast = useToast();
  const queryClient = useQueryClient();
  const [draft, setDraft] = React.useState('');
  const [isGuideOpen, setIsGuideOpen] = React.useState(false);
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
  const canSave = !isWriting && Boolean(status.cpa_revision) && trimmedDraft.length > 0;

  return (
    <>
      <SettingRow
        label={(
          <span className={styles['status-heading']}>
            <span>{t('omc.github_token_status')}</span>
            <StatusLabel tone={status.configured ? 'success' : 'neutral'}>
              {status.configured ? t('omc.github_token_configured') : t('omc.github_token_not_configured')}
            </StatusLabel>
          </span>
        )}
        description={status.configured && status.masked_token
          ? <code className={`terminal-mono ${styles['masked-token']}`}>{status.masked_token}</code>
          : undefined}
        control={(
          <div className={styles['status-actions']}>
            <Button
              loading={testMutation.isPending}
              disabled={isWriting || testMutation.isPending}
              onClick={() => testMutation.mutate({ candidate: trimmedDraft || undefined, stateKey: tokenStateKey })}
            >
              {t('omc.github_token_test')}
            </Button>
            {status.configured && (
              <ConfirmAction
                isDanger
                title={t('omc.github_token_clear_title')}
                description={t('omc.github_token_clear_desc')}
                confirmLabel={t('omc.github_token_clear')}
                isConfirming={isClearing}
                disabled={isWriting || !status.cpa_revision}
                onConfirm={() => saveMutation.mutateAsync('').catch(() => undefined)}
              >
                <Button danger disabled={isWriting || !status.cpa_revision}>
                  {t('omc.github_token_clear')}
                </Button>
              </ConfirmAction>
            )}
          </div>
        )}
      />
      <SettingRow
        label={t('omc.github_token_input')}
        hint={t('omc.github_token_desc')}
        control={(
          <form
            className={styles['input-control']}
            onSubmit={(event) => {
              event.preventDefault();
              if (canSave) saveMutation.mutate(trimmedDraft);
            }}
          >
            <SecretInput
              className={styles['token-input']}
              value={draft}
              onChange={(event) => setDraft(event.target.value)}
              placeholder={status.configured ? t('omc.github_token_replace_placeholder') : 'github_pat_... / ghp_...'}
              disabled={isWriting || !status.cpa_revision}
              aria-label={t('omc.github_token_input')}
            />
            <Button
              type="submit"
              variant="primary"
              loading={isSaving}
              disabled={!canSave}
            >
              {t('common.save')}
            </Button>
          </form>
        )}
      />
      <div className={styles['guide-shell']}>
        <button
          type="button"
          className={styles['guide-toggle']}
          aria-expanded={isGuideOpen}
          aria-controls="github-token-create-guide"
          onClick={() => setIsGuideOpen((open) => !open)}
        >
          {isGuideOpen ? <DownOutlined aria-hidden="true" /> : <RightOutlined className="rtl-mirror" aria-hidden="true" />}
          <span className="glyph-label">{t('omc.github_token_guide_toggle')}</span>
        </button>
        <Fold isOpen={isGuideOpen} id="github-token-create-guide" className={styles['guide-body']}>
          <div className={styles['guide-card']}>
            <p className={styles['guide-summary']}>{t('omc.github_token_guide_summary')}</p>
            <div className={styles['guide-grid']}>
              <div className={styles['guide-option']}>
                <div className={styles['guide-option-head']}>
                  <span className={styles['guide-option-title']}>{t('omc.github_token_guide_classic_title')}</span>
                  <code className={`terminal-mono ${styles['guide-prefix']}`}>ghp_</code>
                </div>
                <dl className={styles['guide-facts']}>
                  <dt>{t('omc.github_token_guide_label_permissions')}</dt>
                  <dd>{t('omc.github_token_guide_classic_permissions')}</dd>
                  <dt>{t('omc.github_token_guide_label_expiration')}</dt>
                  <dd>{t('omc.github_token_guide_classic_expiration')}</dd>
                </dl>
                <a
                  className={styles['guide-link']}
                  href={GITHUB_CLASSIC_TOKEN_URL}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  <span className="glyph-label">{t('omc.github_token_guide_open_classic')}</span>
                  <ExternalLinkOutlined aria-hidden="true" />
                </a>
              </div>
              <div className={styles['guide-option']}>
                <div className={styles['guide-option-head']}>
                  <span className={styles['guide-option-title']}>{t('omc.github_token_guide_fine_grained_title')}</span>
                  <code className={`terminal-mono ${styles['guide-prefix']}`}>github_pat_</code>
                </div>
                <dl className={styles['guide-facts']}>
                  <dt>{t('omc.github_token_guide_label_permissions')}</dt>
                  <dd>{t('omc.github_token_guide_fine_grained_permissions')}</dd>
                  <dt>{t('omc.github_token_guide_label_expiration')}</dt>
                  <dd>{t('omc.github_token_guide_fine_grained_expiration')}</dd>
                </dl>
                <a
                  className={styles['guide-link']}
                  href={GITHUB_FINE_GRAINED_TOKEN_URL}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  <span className="glyph-label">{t('omc.github_token_guide_open_fine_grained')}</span>
                  <ExternalLinkOutlined aria-hidden="true" />
                </a>
              </div>
            </div>
            <p className={styles['guide-private-note']}>{t('omc.github_token_guide_private_note')}</p>
          </div>
        </Fold>
      </div>
    </>
  );
}

/**
 * GitHubTokenSettings manages CPA's `server.github-token` directly from OMC Settings.
 * Both CPA (plugin store & artifact downloads) and OMC (release & star checks) share
 * that single value, so edits from OMC Settings, Configuration, or config.yaml stay unified.
 */
export const GitHubTokenSettings: React.FC = () => {
  const t = useT();
  const query = useQuery({
    queryKey: GITHUB_TOKEN_QUERY_KEY,
    queryFn: api.getGitHubToken,
  });

  return (
    <SettingsGroup id="github-token" title={t('omc.section_github_token')} testId="omc-github-token-settings">
      {query.isError && (
        <LoadFailure
          title={t('omc.github_token_load_failed')}
          error={query.error}
          onRetry={() => { void query.refetch(); }}
        />
      )}
      {query.data && <GitHubTokenForm status={query.data} />}
    </SettingsGroup>
  );
};
