import { LoadFailure } from '@/shared/components/feedback';
import { EmptyState } from '@/shared/components/common/EmptyState';
import { useT } from '@/shared/i18n';
import type { ManagementOAuthProviderModel } from '@/shared/types/managementOAuthModelAlias';
import { OAuthModelAliasesEditor } from './OAuthModelAliasesEditor';
import { OAUTH_MODEL_ALIAS_ENTRY_LIMIT, type ManagementOAuthModelAliasDraft } from './oauthModelAliasLogic';
import type { OAuthModelCatalogState } from './OAuthExcludedModelsPanel';
import styles from './OAuthModelRulesDrawer.module.css';

interface OAuthModelAliasPanelProps {
  isVertex: boolean;
  drafts: ManagementOAuthModelAliasDraft[];
  onChange: (aliases: ManagementOAuthModelAliasDraft[]) => void;
  catalog: ManagementOAuthProviderModel[];
  catalogState: OAuthModelCatalogState;
  catalogError: unknown;
  onRetryCatalog: () => void;
  excludedRules: string[];
  isDisabled: boolean;
}

export function OAuthModelAliasPanel({
  drafts, isVertex, onChange, catalog, catalogState, catalogError, onRetryCatalog, excludedRules, isDisabled,
}: OAuthModelAliasPanelProps) {
  const t = useT();
  const catalogHint = () => {
    if (catalogState === 'loading') return t('af.rules_catalog_loading');
    if (catalogState === 'ready' && catalog.length > 0) return t('af.alias_catalog_ready', { n: catalog.length });
    return t('af.alias_catalog_unavailable');
  };
  return (
    <div className={styles.pane} data-testid="oauth-model-alias-panel">
      {catalogState === 'error' ? (
        <LoadFailure title={t('af.rules_catalog_failed')} error={catalogError} onRetry={onRetryCatalog} />
      ) : (
        <p className={styles.hint} data-testid="oauth-model-alias-catalog-hint">
          {catalogHint()}
        </p>
      )}
      <div>
        {drafts.length === 0 && <EmptyState size="compact" title={t('af.alias_empty')} />}
        <OAuthModelAliasesEditor
          aliases={drafts}
          onChange={onChange}
          isVertex={isVertex}
          limit={OAUTH_MODEL_ALIAS_ENTRY_LIMIT}
          catalog={catalog}
          excludedRules={excludedRules}
          isDisabled={isDisabled}
        />
      </div>
    </div>
  );
}
