import { ApiError } from '../../src/shared/api/client.ts';
import {
  isVerificationNotApplied,
  renewalDetail,
  renewalKind,
  renewalLabel,
  renewalTone,
  VERIFICATION_OUTCOME_MESSAGES,
  VERIFICATION_OUTCOME_TONES,
  VERIFICATION_OUTCOMES,
  verificationOutcomeFromError,
  verificationOutcomeFromResult,
} from '../../src/features/oauth/credentials/credentialRecovery.ts';
import { buildCredentialQuotaBoard, resolveCredentialQuotaStatusDetail } from '../../src/features/dashboard/components/credentialQuotaLogic.ts';
import assert from 'node:assert/strict';
import { test } from 'vitest';
import { MANAGEMENT_RENEWAL_STATES, type ManagementAuthFile } from '../../src/shared/types/managementAuthFile.ts';
import {
  OAUTH_MANAGEMENT_VIEW_PREFERENCE,
  resolveOAuthSkeletonLayout,
} from '../../src/shared/types/oauth.ts';
import type { QuotaItem } from '../../src/shared/types/quota.ts';
import {
  evaluateQuotaWindows,
  groupScopeQuotaPool,
  QUOTA_EVALUATION_POLICIES,
  QUOTA_GROUP_LABEL_SEPARATOR,
  quotaExhaustedPoolsOf,
  quotaPartialExhaustionOf,
  quotaRecoveryAtMS,
} from '../../src/shared/types/quotaPolicy.ts';
import {
  applyOAuthManagementViewChanges,
  buildOAuthWorkspaceProjection,
  buildQuotaRefreshTargets,
  consumeOneShotIntent,
  describeOAuthCompletion,
  executeBatchReleaseSessionAffinity,
  findCompletedCredentialRecord,
  pageOfRecord,
  resolveOAuthCompletion,
  sessionAffinityReservationKeyOf,
  sessionAffinitySelectorOf,
  withoutListFilters,
  DEFAULT_OAUTH_MANAGEMENT_VIEW,
  filterOAuthWorkspaceRecords,
  legacyOAuthManagementRedirect,
  matchesQuotaFilter,
  parseOAuthManagementView,
  parseOAuthWorkspaceQuery,
  quotaConditionOf,
  resolveAuthorizationProviderId,
  resolveOAuthWorkspaceDiagnostics,
  resolveOAuthWorkspaceProvider,
  quotaRefreshOutcomeKind,
  sortOAuthWorkspaceRecords,
  updateWorkspaceSearch,
  workspaceProviderOptions,
} from '../../src/features/oauth/oauthWorkspaceLogic.ts';
import { canonicalDisplayProviderKey } from '../../src/shared/types/credentialIdentity.ts';
import { PRIMARY_CREDENTIAL_PROVIDERS } from '../../src/shared/types/credentialProviders.ts';
import { classifyOAuthStatusOutcome, pluginOAuthProviderChoices, type OAuthProviderChoice } from '../../src/features/oauth/oauthProviderLogic.ts';
import { pluginMultiPortalKeys, pluginOAuthProviderTitles } from '../../src/shared/types/pluginOAuthProviders.ts';
import { planLabelForProvider, providerDisplayName } from '../../src/shared/types/providerMetadata.ts';
import { orderQuotaWindows, quotaWindowFullName, quotaWindowGroupKey, quotaWindowKindOf, quotaWindowParts } from '../../src/features/quota/quotaWindowSelection.ts';
import { applyKeyOrder, moveKey, nearestSlot, parseGroupedOrder, parseRankOrder, rankedKeys, ranksOf } from '../../src/shared/types/displayOrder.ts';
import { credentialStatusOf, missingQuotaFallbackKey, compareSections, quotaCellsOf, quotaDetailWindowFullName, quotaDetailWindowName, quotaLinesOf, quotaReadingLabels, quotaReadingName, packQuotaLines, sortByQuotaColumn, isListQuotaFamilyExcluded, buildCredentialSections, orderBySection, providersInSectionOrder } from '../../src/features/oauth/credentialSections.ts';
import {
  DEFAULT_QUOTA_AUTO_PAUSE,
  autoPauseOverridesEqual,
  autoPauseRemainingThreshold,
  autoPauseUsedThreshold,
  describeAutoPause,
  describeAutoPauseRules,
  getAutoPauseOverride,
  isActiveAutoPausePercent,
  parseQuotaAutoPause,
  withAutoPauseOverride,
} from '../../src/shared/types/quotaAutoPause.ts';
import type { QuotaWindow } from '../../src/shared/types/quota.ts';
import {
  claudeResetGrantTotalLeft,
  formatResetReadError,
  formatShortDateTime,
  isUnusedFullCodexFiveHourWindow,
  orderClaudeResetGrants,
  quotaPlanLabel,
  quotaRemainingPercent,
  quotaRemainingText,
  quotaResetCountdown,
  quotaResetText,
  resetAccuracyMarker,
} from '../../src/features/quota/quotaFormat.ts';
import { matchesStatusFilter } from '../../src/features/oauth/credentials/authFileLogic.ts';
import { healthBucketOf, healthCounts, matchesHealthLens, parseHealthLens, providerSummaries } from '../../src/features/oauth/fleetPresentation.ts';
import { siwcBadgeState } from '../../src/features/oauth/credentials/siwcBadge.ts';
import type { CredentialWarmup } from '../../src/features/oauth/credentials/warmupStatus.ts';
import { credentialFacts, credentialNoticeIds, noticeNames, parseNoticeId, renewalFacts, type CredentialActions } from '../../src/features/oauth/credentialFacts.ts';
import { configureTimeZone } from '../../src/shared/utils/time.ts';
import { makeT, type TFunc } from '../../src/shared/i18n/index.tsx';
import { formatMessage } from '../../src/shared/i18n/format.ts';
import { languageLocale } from '../../src/shared/i18n/language.ts';
import quotaZh from '../../src/shared/i18n/locales/zh/quota.ts';
import quotaEn from '../../src/shared/i18n/locales/en/quota.ts';
import quotaZhHant from '../../src/shared/i18n/locales/zh-Hant/quota.ts';
import quotaMs from '../../src/shared/i18n/locales/ms/quota.ts';
import settingsZh from '../../src/shared/i18n/locales/zh/settings.ts';
import settingsEn from '../../src/shared/i18n/locales/en/settings.ts';
import settingsZhHant from '../../src/shared/i18n/locales/zh-Hant/settings.ts';
import settingsMs from '../../src/shared/i18n/locales/ms/settings.ts';

/** Stands in for the dictionary: the countdown assertions only need the arguments back. */
const echoT: TFunc = (key, vars) => (vars ? `${key}:${Object.values(vars).join('/')}` : key);

const choices: OAuthProviderChoice[] = [
  { id: 'anthropic', group: 'builtin', title: 'Claude', description: '', iconId: 'Claude', flow: 'manual-callback', loginLabel: '' },
  { id: 'codex', group: 'builtin', title: 'Codex', description: '', iconId: 'Codex', flow: 'manual-callback', loginLabel: '' },
  { id: 'kimi', group: 'builtin', title: 'Kimi', description: '', iconId: 'Kimi', flow: 'device', loginLabel: '' },
  { id: 'iflow', group: 'plugin', title: 'iFlow', description: '', iconId: '', flow: 'manual-callback', loginLabel: '', pluginId: 'iflow-auth' },
];

function file(overrides: Partial<ManagementAuthFile> = {}): ManagementAuthFile {
  return {
    name: 'credential.json',
    auth_index: 'index-1',
    type: 'codex',
    provider: 'codex',
    disabled: false,
    unavailable: false,
    runtime_only: false,
    success: 0,
    failed: 0,
    ...overrides,
  };
}

function quota(overrides: Partial<QuotaItem> = {}): QuotaItem {
  return {
    auth_index: 'index-1',
    name: 'credential.json',
    type: 'codex',
    provider: 'codex',
    disabled: false,
    status: 'healthy',
    observed_at_ms: 1,
    windows: [{ id: 'weekly', label: 'Weekly', kind: 'weekly', scope: 'standard', remaining_percent: 80 }],
    recommendation: { status: 'healthy', priority: 'none', action: 'none', reason: '' },
    capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: true, auto_pause_supported: true },
    quota_exceeded: false,
    ...overrides,
  };
}

test('model cooldown requires attention without classifying the whole credential as blocked', () => {
  const projection = buildOAuthWorkspaceProjection(
    [file()],
    [quota({ model_cooldowns: [{ is_active: true, model: 'gpt-5', backoff_level: 6 }] })],
    choices,
  );
  assert.equal(projection.records[0].quotaCondition, 'warning');
  assert.equal(projection.records[0].canClearCooldown, true);
  const board = buildCredentialQuotaBoard([file()], [quota({ model_cooldowns: [{ is_active: true, model: 'gpt-5' }] })]);
  assert.equal(board.rows[0].state, 'model-cooldown');
  assert.equal(board.blockedCount, 0);
  assert.equal(board.servingCount, 1);
});

test('join: auth files own membership and unique exact indexes join their quota', () => {
  const projection = buildOAuthWorkspaceProjection(
    [file(), file({ name: 'second.json', auth_index: 'index-2' })],
    [quota(), quota({ auth_index: 'index-2', name: 'second.json' })],
    choices,
  );
  assert.equal(projection.records.length, 2);
  assert.equal(projection.records[0].quota?.auth_index, 'index-1');
  assert.equal(projection.records[0].quotaMatch, 'matched');
  assert.equal(projection.quotaOnly.length, 0);
});

test('join: no fallback is made from filename, email, provider or order', () => {
  const projection = buildOAuthWorkspaceProjection(
    [file({ auth_index: 'actual', email: 'same@example.test' })],
    [quota({ auth_index: 'different', name: 'credential.json', provider: 'codex' })],
    choices,
  );
  assert.equal(projection.records[0].quota, undefined);
  assert.equal(projection.records[0].quotaMatch, 'missing-quota');
  assert.equal(projection.quotaOnly.length, 1);
  assert.equal(projection.quotaOnly[0].auth_index, 'different');
});

test('join: a missing or duplicate file index never becomes an ambiguous quota target', () => {
  const projection = buildOAuthWorkspaceProjection(
    [
      file({ name: 'one.json', auth_index: 'duplicate' }),
      file({ name: 'two.json', auth_index: 'duplicate' }),
      file({ name: 'runtime.json', auth_index: undefined, runtime_only: true }),
    ],
    [quota({ auth_index: 'duplicate' })],
    choices,
  );
  assert.equal(projection.records[0].quotaMatch, 'ambiguous-file-index');
  assert.equal(projection.records[0].quota, undefined);
  assert.equal(projection.records[0].canRefreshQuota, false);
  assert.equal(projection.records[2].quotaMatch, 'missing-index');
  assert.equal(projection.missingAuthIndexCount, 1);
  assert.deepEqual(projection.duplicateAuthIndexes, ['duplicate']);
});

test('join: duplicate quota observations are ambiguous and quota-only races stay diagnostics', () => {
  const projection = buildOAuthWorkspaceProjection(
    [file({ auth_index: 'index-1' }), file({ name: 'other.json', auth_index: 'other' })],
    [quota({ auth_index: 'index-1' }), quota({ auth_index: 'index-1' }), quota({ auth_index: 'race' })],
    choices,
  );
  assert.equal(projection.records[0].quotaMatch, 'ambiguous-quota-index');
  assert.equal(projection.records[0].quota, undefined);
  assert.equal(projection.records[1].quotaMatch, 'missing-quota');
  assert.equal(projection.quotaOnly.length, 1, 'the racing index remains a diagnostic without creating a row');
});

test('diagnostics: quota-only waits until both queries settle while file diagnostics stay immediate', () => {
  const transientMismatch = buildOAuthWorkspaceProjection(
    [file({ name: 'a.json', auth_index: 'idx-a' })],
    [
      quota({ auth_index: 'idx-a', name: 'a.json' }),
      quota({ auth_index: 'idx-b', name: 'b.json' }),
      quota({ auth_index: 'idx-c', name: 'c.json' }),
    ],
    choices,
  );
  assert.deepEqual(
    resolveOAuthWorkspaceDiagnostics(transientMismatch, { isFilesSettled: true, isQuotaSettled: false }),
    { duplicateIndexes: 0, duplicateFiles: 0, missingIndexes: 0, quotaOnly: 0, hasIssues: false },
  );
  assert.deepEqual(
    resolveOAuthWorkspaceDiagnostics(transientMismatch, { isFilesSettled: false, isQuotaSettled: true }),
    { duplicateIndexes: 0, duplicateFiles: 0, missingIndexes: 0, quotaOnly: 0, hasIssues: false },
  );
  assert.deepEqual(
    resolveOAuthWorkspaceDiagnostics(transientMismatch, { isFilesSettled: true, isQuotaSettled: true }),
    { duplicateIndexes: 0, duplicateFiles: 0, missingIndexes: 0, quotaOnly: 2, hasIssues: true },
  );

  const mixed = buildOAuthWorkspaceProjection(
    [
      file({ name: 'dup.json', auth_index: 'idx-dup' }),
      file({ name: 'dup.json', auth_index: 'idx-dup' }),
      file({ name: 'runtime.json', auth_index: undefined, runtime_only: true }),
    ],
    [quota({ auth_index: 'idx-deleted', name: 'deleted.json' })],
    choices,
  );
  assert.deepEqual(
    resolveOAuthWorkspaceDiagnostics(mixed, { isFilesSettled: true, isQuotaSettled: false }),
    { duplicateIndexes: 1, duplicateFiles: 1, missingIndexes: 1, quotaOnly: 0, hasIssues: true },
  );
  assert.deepEqual(
    resolveOAuthWorkspaceDiagnostics(mixed, { isFilesSettled: true, isQuotaSettled: true }),
    { duplicateIndexes: 1, duplicateFiles: 1, missingIndexes: 1, quotaOnly: 1, hasIssues: true },
  );

  // Holds an established quota-only count during routine refreshes, and clears it on query error.
  assert.deepEqual(
    resolveOAuthWorkspaceDiagnostics(transientMismatch, {
      isFilesSettled: false,
      isQuotaSettled: false,
      previousQuotaOnly: 1,
    }),
    { duplicateIndexes: 0, duplicateFiles: 0, missingIndexes: 0, quotaOnly: 1, hasIssues: true },
  );
  assert.deepEqual(
    resolveOAuthWorkspaceDiagnostics(transientMismatch, {
      isFilesSettled: true,
      isQuotaSettled: false,
      hasError: true,
      previousQuotaOnly: 1,
    }),
    { duplicateIndexes: 0, duplicateFiles: 0, missingIndexes: 0, quotaOnly: 0, hasIssues: false },
  );
});

test('identity: duplicate filenames disable writes even when auth indexes differ', () => {
  const projection = buildOAuthWorkspaceProjection(
    [
      file({ name: 'same.json', auth_index: 'one' }),
      file({ name: 'same.json', auth_index: 'two' }),
    ],
    [],
    choices,
  );
  assert.equal(projection.records.every((record) => record.canEditFile === false), true);
  assert.deepEqual(projection.duplicateFileNames, ['same.json']);
});

test('providers: Claude maps to anthropic while unknown providers remain selection-safe', () => {
  assert.equal(canonicalDisplayProviderKey(file({ type: 'claude', provider: undefined }), undefined), 'claude');
  assert.equal(resolveAuthorizationProviderId('claude', choices), 'anthropic');
  assert.equal(resolveAuthorizationProviderId('iflow', choices), 'iflow');
  assert.equal(resolveAuthorizationProviderId('mystery-plugin', choices), undefined);
  assert.notEqual(resolveAuthorizationProviderId('gemini', choices), 'antigravity');
});

test('providers: a multi-portal plugin files each credential under the portal that issued it', () => {
  const plugins = [
    // Switched off, it still names and draws its credentials, so it still splits them.
    {
      id: 'harbor-oauth', configured: true, registered: true, enabled: false, effective_enabled: false, supports_oauth: true, oauth_providers: ['harbor', 'harbor-cn'],
      oauth_provider_entries: [{ identifier: 'harbor', name: 'Harbor' }, { identifier: 'harbor-cn', name: 'Harbor CN' }],
      metadata: { name: 'Harbor' }, config_fields: [],
    },
    { id: 'acme', configured: true, registered: true, enabled: true, effective_enabled: true, supports_oauth: true, oauth_provider: 'acme-login', metadata: { name: 'Acme' }, config_fields: [] },
  ];
  const portals = pluginMultiPortalKeys(plugins);
  assert.deepEqual([...portals].sort(), ['harbor', 'harbor-cn']);
  const key = (overrides: Partial<ManagementAuthFile>) => canonicalDisplayProviderKey(file(overrides), undefined, portals);
  assert.equal(key({ type: 'harbor', oauth_provider: 'harbor' }), 'harbor');
  assert.equal(key({ type: 'harbor', oauth_provider: 'Harbor-CN' }), 'harbor-cn');
  // A gateway that reports no portal, or a single-portal plugin, groups exactly as before.
  assert.equal(key({ type: 'harbor', oauth_provider: undefined }), 'harbor');
  assert.equal(key({ type: 'acme', oauth_provider: 'acme-login' }), 'acme');
  // The portal's group reads with the portal's own name and signs in through that portal.
  assert.equal(providerDisplayName('harbor-cn', pluginOAuthProviderTitles(plugins)), 'Harbor CN');
  const portalChoices = pluginOAuthProviderChoices([{ ...plugins[0], enabled: true, effective_enabled: true }], echoT);
  const projection = buildOAuthWorkspaceProjection([file({ type: 'harbor', oauth_provider: 'harbor-cn' })], [], portalChoices, portals);
  assert.equal(projection.records[0].displayProvider, 'harbor-cn');
  assert.equal(projection.records[0].authorizationProviderId, 'harbor-cn');
});

test('providers: workspace sections retain portal names across credential-family aliases', () => {
  const plugins = [{
    id: 'buddy', configured: true, registered: true, enabled: true, effective_enabled: true, supports_oauth: true, config_fields: [],
    oauth_providers: ['codebuddy', 'workbuddy', 'workbuddy-ai'], metadata: { name: 'Buddy' },
    oauth_provider_entries: [
      { identifier: 'codebuddy', name: 'CodeBuddy' },
      { identifier: 'workbuddy', name: 'Workbuddy' },
      { identifier: 'workbuddy-ai', name: 'Workbuddy AI' },
    ],
  }];
  const portalChoices = pluginOAuthProviderChoices(plugins, echoT);
  const projection = buildOAuthWorkspaceProjection([
    file({ name: 'work.json', auth_index: 'work', type: 'codebuddy', oauth_provider: 'workbuddy' }),
    file({ name: 'ai.json', auth_index: 'ai', type: 'codebuddy', oauth_provider: 'workbuddy-ai' }),
  ], [], portalChoices, pluginMultiPortalKeys(plugins));
  const titles = pluginOAuthProviderTitles(plugins);
  assert.deepEqual(projection.records.map((record) => providerDisplayName(record.displayProvider, titles)), ['Workbuddy', 'Workbuddy AI']);
  assert.deepEqual(projection.records.map((record) => record.authorizationProviderId), ['workbuddy', 'workbuddy-ai']);
});

test('quota conditions: capability is independent from observed health and authenticity', () => {
  const projection = buildOAuthWorkspaceProjection(
    [file()],
    [quota({
      status: 'warning',
      capabilities: { refresh_supported: false, clear_cooldown_supported: false, reset_credit_supported: false, auto_pause_supported: true },
    })],
    choices,
  );
  const record = projection.records[0];
  assert.equal(record.isQuotaUnsupported, true);
  assert.equal(record.isQuotaAttention, false, 'a low but usable reading is not a credential that needs a look');
  assert.equal(matchesQuotaFilter(record, 'unsupported'), true);
  assert.equal(matchesQuotaFilter(record, 'attention'), false);
  assert.equal(matchesQuotaFilter(record, 'warning'), true);
});

test('quota conditions: idle without evidence is unobserved, not exhausted or unlimited', () => {
  const projection = buildOAuthWorkspaceProjection(
    [file()],
    [quota({ status: 'idle', windows: [], recommendation: { status: 'idle', priority: 'none', action: 'refresh', reason: '' } })],
    choices,
  );
  const record = projection.records[0];
  assert.equal(record.quotaCondition, 'unobserved');
  assert.equal(record.isQuotaAttention, false);
  assert.equal(matchesQuotaFilter(record, 'unobserved'), true);
});

test('quota conditions: an empty reading is unobserved without asking for another read', () => {
  // A provider that answered without publishing a window is a different status from an unread
  // credential, and the difference is carried by the status and the card's copy. Triage keeps both
  // in one bucket on purpose: an operator looking for a credential without a usable reading wants
  // them together, and only the card distinguishes which of the two happened.
  const projection = buildOAuthWorkspaceProjection(
    [file()],
    [quota({ status: 'unpublished', windows: [], recommendation: { status: 'unpublished', priority: 'low', action: 'none', reason: '' } })],
    choices,
  );
  const record = projection.records[0];
  assert.equal(record.quotaCondition, 'unobserved');
  assert.equal(record.isQuotaAttention, false);
  assert.equal(matchesQuotaFilter(record, 'unobserved'), true);
  assert.equal(missingQuotaFallbackKey(record, false), 'quota.usage_not_published');
  assert.equal(missingQuotaFallbackKey(record, true), 'omc.fleet_no_reading');

  const idleProjection = buildOAuthWorkspaceProjection(
    [file()],
    [quota({ status: 'idle', windows: [], recommendation: { status: 'idle', priority: 'low', action: 'refresh', reason: '' } })],
    choices,
  );
  assert.equal(missingQuotaFallbackKey(idleProjection.records[0], false), 'omc.fleet_no_reading');
});

test('attention: stale is independently filterable and is not attention by itself', () => {
  const projection = buildOAuthWorkspaceProjection([file()], [quota({ status: 'stale' })], choices);
  const record = projection.records[0];
  assert.equal(record.isQuotaAttention, false);
  assert.equal(matchesQuotaFilter(record, 'stale'), true);
  assert.equal(matchesQuotaFilter(record, 'attention'), false);
});

test('credential facts: one verdict with its cause, and everything else that needs a look as ordered notices', () => {
  const t = makeT('en');
  const nowMS = Date.parse('2026-10-10T08:00:00Z');
  const actions = {
    isBusy: () => false, isRefreshingQuota: () => false, siwcBadge: () => undefined, onManageWarmup: () => {},
  } as unknown as CredentialActions;
  const factsOf = (fileOverrides: Partial<ManagementAuthFile>, quotaOverrides?: Partial<QuotaItem>, overrides: Partial<CredentialActions> = {}) => credentialFacts(
    buildOAuthWorkspaceProjection([file(fileOverrides)], quotaOverrides ? [quota(quotaOverrides)] : [], choices).records[0],
    { ...actions, ...overrides },
    nowMS,
    t,
  );
  const told = (facts: ReturnType<typeof factsOf>) => ({ state: facts.verdict.title, cause: facts.verdict.cause, fix: facts.verdict.fix, notices: facts.notices.map((notice) => notice.id) });
  const failedRefresh = { attempted_at_ms: nowMS - 60_000, outcome: 'failed', error: 'HTTP 500: upstream' } as const;

  assert.deepEqual(told(factsOf({}, { status: 'healthy' })), { state: 'Normal', cause: null, fix: undefined, notices: [] });

  // A cooldown is the verdict, with when it ends and what lifts it; the models resting with it are a notice
  // that does not offer the same action again.
  const cooling = factsOf({}, {
    status: 'cooldown',
    active_cooldown: { is_active: true, recover_at_ms: nowMS + 42 * 60_000 },
    model_cooldowns: [{ is_active: true, model: 'gpt-5.4', recover_at_ms: nowMS + 60_000 }],
  });
  assert.deepEqual(told(cooling), { state: 'CPA cooldown', cause: '42m left to recover', fix: 'clear-cooldown', notices: ['model-cooldown'] });
  assert.equal(cooling.notices[0].fix, undefined);
  assert.equal(factsOf({}, { status: 'healthy', model_cooldowns: [{ is_active: true, model: 'gpt-5.4' }] }).notices[0].fix, 'clear-cooldown');

  // A signed-out or restricted credential says so, and the cooldown behind it keeps its end and its fix;
  // a disabled credential is switched off and stays quiet.
  const cooldown = { status: 'cooldown', active_cooldown: { is_active: true, recover_at_ms: nowMS + 42 * 60_000, backoff_level: 2 } } as const;
  for (const reason of [{ requires_sign_in: true }, { refresh_error: { code: 'account_on_hold' } }]) {
    const facts = factsOf(reason, cooldown);
    assert.deepEqual(facts.notices.map(({ id, fix, isPassing }) => ({ id, fix, isPassing })), [{ id: 'cooldown', fix: 'clear-cooldown', isPassing: true }]);
    assert.deepEqual(facts.notices[0].facts?.map((fact) => fact.label), ['Expected recovery', 'Backoff level']);
  }
  assert.deepEqual(factsOf({ disabled: true }, cooldown).notices, []);

  // A failed read that left numbers standing is a notice beside a healthy verdict; a verdict that is
  // itself about the failure carries it and repeats nothing.
  const standing = factsOf({}, { status: 'healthy', last_refresh: failedRefresh });
  assert.deepEqual(told(standing).notices, ['refresh-failed']);
  assert.match(standing.notices[0].details[0], /HTTP 500: upstream/);
  const unauthorised = factsOf({}, {
    status: 'error', last_refresh: { ...failedRefresh, error: 'HTTP 401' },
    recommendation: { status: 'needs_reauth', priority: 'critical', action: 'reauth', reason: '' },
  });
  assert.equal(unauthorised.verdict.fix, 'signin');
  assert.match(unauthorised.verdict.details[0], /HTTP 401/);
  assert.deepEqual(unauthorised.notices, []);
  const signedOut = factsOf({ requires_sign_in: true }, { status: 'healthy', last_refresh: failedRefresh });
  assert.match(signedOut.verdict.details.join(' '), /HTTP 500: upstream/);
  // An older record holds only the reading's own error, with no attempt beside it.
  assert.deepEqual(factsOf({}, { status: 'error', error: 'HTTP 502' }).verdict.details, ['HTTP 502']);

  // The account's own message explains the verdict, whatever it is: under a credential that is off it
  // drops the word the verdict already says, localises bare machine codes while keeping the raw text,
  // and keeps an appeal link with it as the way out.
  const message = { status: 'error', status_message: 'token revoked' };
  const problem = factsOf(message);
  assert.equal(problem.verdict.cause, 'Authorization revoked');
  assert.equal(problem.verdict.raw, 'token revoked');
  assert.deepEqual(problem.notices, []);
  const truncatedJsonProblem = factsOf({ status: 'error', status_message: '{ "error": { "code": 429, "messag' });
  assert.equal(truncatedJsonProblem.verdict.cause, 'Rate limited');
  assert.equal(truncatedJsonProblem.verdict.raw, '{ "error": { "code": 429, "messag');
  // Inherited Object.prototype property names never resolve through the reason map.
  const protoWord = factsOf({ status: 'error', status_message: 'constructor' });
  assert.equal(protoWord.verdict.cause, 'constructor');
  assert.equal(protoWord.verdict.raw, undefined);
  const switchedOff = factsOf({ disabled: true, status_message: 'disabled (invalid grant)' });
  assert.deepEqual(told(switchedOff), { state: 'Disabled', cause: 'Authorization invalid', fix: undefined, notices: [] });
  assert.equal(switchedOff.verdict.raw, 'disabled (invalid grant)');
  assert.equal(
    factsOf({ disabled: true, status_message: 'disabled: account suspended (contact support)' }).verdict.cause,
    'account suspended (contact support)',
  );
  assert.equal(factsOf({ disabled: true, status_message: 'disabled' }).verdict.cause, null);
  const suspended = factsOf({ disabled: true, status_message: 'tos_violation', tos_appeal_url: 'https://example.com/appeal' });
  assert.deepEqual(told(suspended), { state: 'Disabled', cause: 'Terms-of-service violation', fix: undefined, notices: [] });
  assert.equal(suspended.verdict.raw, 'tos_violation');
  assert.equal(suspended.verdict.link?.url, 'https://example.com/appeal');
  // Only a runtime credential, whose verdict is no state, carries the message as a notice.
  const runtime = factsOf({ ...message, runtime_only: true });
  assert.deepEqual(told(runtime).notices, ['account-message']);
  assert.equal(runtime.notices[0].title, 'Authorization revoked');

  // A spent model group leaves the others serving: the state stays Normal and the group is a notice that
  // passes when its window resets.
  const spentGroup = factsOf({ type: 'antigravity', provider: 'antigravity' }, {
    type: 'antigravity', provider: 'antigravity', status: 'warning', exhausted_pools: ['Claude and GPT models'],
    windows: [
      { id: 'ag_claude_5h', label: 'Claude and GPT models · 5小时限制 (5-Hour)', scope: 'group', period_hours: 5, remaining_percent: 0, reset_at_ms: nowMS + 3_600_000 },
      { id: 'ag_gem_5h', label: 'Gemini Models · 5小时限制 (5-Hour)', scope: 'group', period_hours: 5, remaining_percent: 60 },
    ],
  });
  assert.deepEqual(told(spentGroup), { state: 'Normal', cause: null, fix: undefined, notices: ['pool-exhausted'] });
  assert.equal(spentGroup.notices[0].isPassing, true);
  assert.deepEqual(spentGroup.notices[0].facts?.map((fact) => fact.key), ['recover']);
  // When no remaining pool is known to serve, keep the partial-exhaustion warning on the verdict itself.
  const spentUnknownPeer = factsOf({ type: 'antigravity', provider: 'antigravity' }, {
    type: 'antigravity', provider: 'antigravity', status: 'warning', exhausted_pools: ['Claude and GPT models'],
    windows: [
      { id: 'ag_claude_5h', label: 'Claude and GPT models · 5小时限制 (5-Hour)', scope: 'group', period_hours: 5, remaining_percent: 0, reset_at_ms: nowMS + 3_600_000 },
      { id: 'ag_gem_5h', label: 'Gemini Models · 5小时限制 (5-Hour)', scope: 'group', period_hours: 5 },
    ],
  });
  assert.equal(spentUnknownPeer.verdict.status.tone, 'warn');
  assert.equal(spentUnknownPeer.verdict.status.labelKey, 'quota.status_partial_exhausted');
  assert.deepEqual(spentUnknownPeer.notices, []);
  // A credential that is off stays quiet on list/card rows and filters, while its drawer retains full subsystem conditions.
  const disabledNoisySources: Partial<CredentialActions> = {
    siwcBadge: () => 'rebind',
    warmup: () => ({ state: 'failed', hasIssue: true, tasks: [{ task: { enabled: true }, latest: { outcome: 'failed', message: 'HTTP 401' } }] }) as unknown as CredentialWarmup,
  };
  const disabledWithSubsystems = factsOf(
    { disabled: true, status_message: 'disabled (invalid grant)', renewal_state: 'retry_scheduled' },
    { status: 'cooldown', last_refresh: failedRefresh, plan: { subscription_active: false }, reset_grants_error: 'rate_limited', model_cooldowns: [{ is_active: true, model: 'gpt-5.4' }] } as Partial<QuotaItem>,
    disabledNoisySources,
  );
  assert.deepEqual(disabledWithSubsystems.notices, []);
  assert.ok(disabledWithSubsystems.drawerNotices.some((notice) => notice.id === 'siwc-rebind'));
  assert.ok(disabledWithSubsystems.drawerNotices.some((notice) => notice.id === 'reset-read-failed'));
  // Plan labels omit exact provider echoes and trim redundant leading provider prefixes (including spaced separators).
  assert.equal(planLabelForProvider('Google AI Ultra', 'google-ultra', 'Google AI Ultra'), undefined);
  assert.equal(planLabelForProvider('Claude Pro', 'claude', 'Claude'), 'Pro');
  assert.equal(planLabelForProvider('Claude - Pro', 'claude', 'Claude'), 'Pro');
  assert.equal(planLabelForProvider('Claude: Pro', 'claude', 'Claude'), 'Pro');
  assert.equal(planLabelForProvider('Claude Max 20x', 'claude', 'Claude'), 'Max 20x');
  assert.equal(planLabelForProvider('Claude-3', 'claude', 'Claude'), 'Claude-3');
  assert.equal(planLabelForProvider('Ultra Lite', 'antigravity', 'Antigravity'), 'Ultra Lite');
  // Display-only buckets and unexhausted low-fraction pools never dictate quota recovery timing.
  assert.equal(
    quotaRecoveryAtMS({
      provider: 'workbuddy',
      windows: [
        { id: 'total', label: 'Total credits', scope: 'group', remaining_percent: 0, reset_at_ms: nowMS + 7_200_000 },
        { id: 'base', label: 'Credits', scope: 'group', remaining_percent: 0, reset_at_ms: nowMS + 14_400_000, is_display_only: true },
      ],
    }),
    nowMS + 7_200_000,
  );
  assert.equal(
    quotaRecoveryAtMS({
      type: 'antigravity',
      provider: 'antigravity',
      windows: [
        { id: 'ag_claude_5h', label: 'Claude and GPT models · 5小时限制 (5-Hour)', scope: 'group', remaining_percent: 0, reset_at_ms: nowMS + 7_200_000 },
        { id: 'ag_gem_5h', label: 'Gemini Models · 5小时限制 (5-Hour)', scope: 'group', remaining_percent: 0.4, reset_at_ms: nowMS + 600_000 },
      ],
    }),
    nowMS + 7_200_000,
  );

  // A short account masks to nothing at all, so the headline is its file, masked alike.
  assert.equal(factsOf({ email: '', project_id: 'wb42', name: 'workbuddy-wb42.json' }).headline, 'workbuddy-•••.json');
  // WorkBuddy returns usernames rather than emails, so non-email accounts stay unmasked; emails stay masked.
  const wbFacts = factsOf({ type: 'codebuddy', oauth_provider: 'workbuddy', email: '', project_id: 'wb42', name: 'workbuddy-wb42.json' });
  assert.equal(wbFacts.headline, 'wb42');
  assert.equal(wbFacts.accountLabel, 'wb42');
  const wbNamed = factsOf({ type: 'workbuddy', display_name: 'Main WB', email: '', project_id: 'wb42', name: 'workbuddy-wb42.json' });
  assert.equal(wbNamed.headline, 'Main WB');
  assert.equal(wbNamed.accountLabel, 'wb42');
  assert.equal(factsOf({ type: 'workbuddy', email: 'alice@example.com', name: 'wb.json' }).headline, 'al•••e@example.com');
  // A plugin's summary figure named like a bar's bucket only restates the bar.
  const buckets = factsOf({}, {
    status: 'healthy',
    windows: [{ id: 'total', label: 'WorkBuddy · Total credits', scope: 'group', remaining_percent: 59 }],
    plan: { metrics: [{ key: 'total', label: 'Total credits', value: 823 }, { key: 'gift', label: 'Gift tokens', value: 12 }] },
  } as Partial<QuotaItem>);
  assert.deepEqual(buckets.quotaMetrics.map((metric) => metric.key), ['gift']);

  // What waits for the operator leads, whatever order it was read in; what passes by itself follows.
  const failedTask = { task: { enabled: true }, latest: { outcome: 'failed', message: 'model_unavailable' } };
  const sources: Partial<CredentialActions> = {
    siwcBadge: () => 'rebind',
    warmup: () => ({ state: 'running', hasIssue: true, tasks: [failedTask, failedTask] }) as unknown as CredentialWarmup,
  };
  const troubled = {
    status: 'healthy', last_refresh: failedRefresh, plan: { subscription_active: false },
    reset_credits: { available_count: 0, applicable_available_count: 0, error: 'HTTP 403' },
    model_cooldowns: [{ is_active: true, model: 'gpt-5.4' }],
  } as Partial<QuotaItem>;
  const many = factsOf({ renewal_state: 'retry_scheduled' }, troubled, sources);
  assert.deepEqual(many.notices.map((notice) => [notice.id, notice.fix, notice.isPassing]), [
    ['siwc-rebind', 'siwc', false], ['refresh-failed', 'refresh', false], ['warmup-issue', 'warmup', false],
    ['subscription-inactive', undefined, false], ['reset-read-failed', 'refresh', false],
    ['model-cooldown', 'clear-cooldown', true], ['renewal-retry', 'renewal', true],
  ]);
  // A run under way does not hide that others failed, and one reason behind two of them reads once.
  const warmup = many.notices.find((notice) => notice.id === 'warmup-issue')!;
  assert.equal(warmup.title, 'Warmup failed');
  assert.deepEqual(warmup.details, ['model_unavailable']);
  // Resets still counted are worth more than the read that failed after them.
  assert.deepEqual(factsOf({}, { status: 'healthy', reset_credits: { available_count: 2, applicable_available_count: 2, error: 'HTTP 403' } } as Partial<QuotaItem>).notices, []);

  // The filter finds credentials by the same notices, under the same order and names.
  const [record] = buildOAuthWorkspaceProjection([file({ renewal_state: 'retry_scheduled' })], [quota(troubled)], choices).records;
  const ids = credentialNoticeIds(record, { ...actions, ...sources }, nowMS, t);
  assert.deepEqual(ids, many.notices.map((notice) => notice.id));
  assert.deepEqual(noticeNames(t).filter(({ id }) => ids.includes(id)).map(({ id }) => id), ids);
  assert.equal(parseOAuthWorkspaceQuery(new URLSearchParams('notice=siwc-rebind')).notice, 'siwc-rebind');
  assert.equal(parseNoticeId('gone'), undefined);
});

test('filters and sorting preserve the shared collection semantics', () => {
  const projection = buildOAuthWorkspaceProjection(
    [
      file({ name: 'b.json', auth_index: 'b', success: 10, priority: 1 }),
      file({ name: 'a.json', auth_index: 'a', success: 2, priority: 9, email: 'alice@example.test' }),
    ],
    [quota({ auth_index: 'a', status: 'exhausted' }), quota({ auth_index: 'b', status: 'healthy' })],
    choices,
  );
  assert.deepEqual(
    filterOAuthWorkspaceRecords(projection.records, 'alice', 'all', 'all', 'all').map((record) => record.fileName),
    ['a.json'],
  );
  assert.deepEqual(
    sortOAuthWorkspaceRecords(projection.records, 'priority-desc').map((record) => record.fileName),
    ['a.json', 'b.json'],
  );
});

test('refresh planning deduplicates indexes and reports every skip reason', () => {
  const projection = buildOAuthWorkspaceProjection(
    [
      file({ name: 'ok.json', auth_index: 'ok' }),
      file({ name: 'disabled.json', auth_index: 'disabled', disabled: true }),
      file({ name: 'unsupported.json', auth_index: 'unsupported' }),
      file({ name: 'missing.json', auth_index: 'missing' }),
      file({ name: 'no-index.json', auth_index: undefined }),
      file({ name: 'duplicate-a.json', auth_index: 'duplicate' }),
      file({ name: 'duplicate-b.json', auth_index: 'duplicate' }),
    ],
    [
      quota({ auth_index: 'ok' }),
      quota({ auth_index: 'disabled' }),
      quota({ auth_index: 'unsupported', capabilities: { refresh_supported: false, clear_cooldown_supported: false, reset_credit_supported: false, auto_pause_supported: true } }),
    ],
    choices,
  );
  const plan = buildQuotaRefreshTargets(projection.records);
  assert.deepEqual(plan.eligibleIndexes, ['ok']);
  assert.deepEqual(
    plan.skipped.map((item) => item.reason).sort(),
    ['ambiguous-auth-index', 'ambiguous-auth-index', 'credential-disabled', 'missing-auth-index', 'missing-quota-observation', 'refresh-unsupported'].sort(),
  );
});

test('query parsing clamps unknown state and keeps one-shot OAuth intent separate', () => {
  const parsed = parseOAuthWorkspaceQuery(new URLSearchParams(
    'provider=CODEX&q=ops&status=bogus&quota=attention&sort=weight-desc&page=-4&page_size=99&density=compact&action=connect&connect_provider=iflow&focus=quota&code=secret',
  ));
  assert.equal(parsed.provider, 'codex');
  assert.equal(parsed.query, 'ops');
  assert.equal(parsed.status, 'all');
  assert.equal(parsed.quota, 'attention');
  assert.equal(parsed.sort, 'weight-desc');
  assert.equal(parsed.page, 1);
  assert.equal(parsed.pageSize, 12);
  assert.equal(parsed.density, 'compact');
  // A link or a saved view from before the request-count sort was retired reads as the default.
  assert.equal(parseOAuthWorkspaceQuery(new URLSearchParams('sort=requests-desc')).sort, 'custom');
  const durable = consumeOneShotIntent(new URLSearchParams(
    'provider=codex&q=ops&density=compact&action=connect&connect_provider=iflow&focus=quota',
  ));
  assert.equal(durable.get('provider'), 'codex');
  assert.equal(durable.get('q'), 'ops');
  assert.equal(durable.get('density'), 'compact');
  assert.equal(durable.has('action'), false);
  assert.equal(durable.has('connect_provider'), false);
  assert.equal(durable.has('focus'), false);
});

test('a credential opened by address brings the list to its page', () => {
  const records = ['a', 'b', 'c', 'd', 'e'].map((key) => ({ key }));
  assert.deepEqual(['a', 'b', 'c', 'e', 'missing'].map((key) => pageOfRecord(records, key, 2)), [1, 1, 2, 3, 1]);
  // Where a filter hides it, every credential is listed; `all` stays in the address, over the saved view.
  assert.equal(
    withoutListFilters(new URLSearchParams('credential=auth-7&provider=codex&notice=expired&layout=cards')).toString(),
    'credential=auth-7&provider=all&layout=cards&status=all&quota=all',
  );
});

test('legacy redirects preserve only documented navigation intent', () => {
  assert.equal(
    legacyOAuthManagementRedirect('/oauth', new URLSearchParams('provider=claude')),
    '/oauth-management?provider=claude&action=connect&connect_provider=anthropic',
  );
  assert.equal(
    legacyOAuthManagementRedirect('/oauth', new URLSearchParams('provider=codex&state=secret&code=abc')),
    '/oauth-management?provider=codex&action=connect&connect_provider=codex',
  );
  assert.equal(
    legacyOAuthManagementRedirect('/auth-files', new URLSearchParams('provider=claude&q=example')),
    '/oauth-management?provider=claude&q=example',
  );
  assert.equal(
    legacyOAuthManagementRedirect('/quota', new URLSearchParams('provider=codex&session_id=secret')),
    '/oauth-management?provider=codex&density=expanded&focus=quota',
  );
});

test('runtime-null quota arrays remain unobserved instead of crashing the workspace', () => {
  const malformed = {
    ...quota({ status: 'idle' }),
    windows: null,
    recommendation: null,
    capabilities: null,
  } as unknown as QuotaItem;
  const projection = buildOAuthWorkspaceProjection([file()], [malformed], choices);
  assert.equal(projection.records[0].quotaCondition, 'unobserved');
  assert.equal(projection.records[0].isQuotaUnsupported, true);
  assert.equal(projection.records[0].isQuotaAttention, false);
});

test('provider strip lists display families without duplicate or authorization-only ids', () => {
  const projection = buildOAuthWorkspaceProjection(
    [file({ type: 'claude', provider: 'claude' }), file({ name: 'other.json', auth_index: 'two', type: 'mystery', provider: 'mystery' })],
    [],
    choices,
  );
  const pluginChoices = pluginOAuthProviderChoices([{
    id: 'relay', configured: true, registered: true, enabled: true, effective_enabled: true,
    supports_oauth: true, oauth_provider: 'relay-primary', config_fields: [],
    oauth_providers: ['relay-primary', ' RELAY-SECONDARY ', 'relay-secondary', 'bad/path'],
  }], echoT);
  const options = workspaceProviderOptions(projection.records, [...choices, ...pluginChoices]);
  assert.equal(options.includes('all'), false);
  assert.equal(options.includes('anthropic'), false);
  assert.equal(options.includes('claude'), true);
  assert.equal(options.includes('iflow'), true, 'plugin authorization ids are displayable when they are their own family');
  assert.equal(options.includes('mystery'), true, 'unknown observed providers remain filterable');
  assert.equal(options.includes('relay-secondary'), true);
  assert.equal(options.includes('relay'), false, 'the owning plugin id is not another login portal');
  assert.equal(options.filter((provider) => provider === 'relay-secondary').length, 1);
});

test('auth-index joining is exact, so whitespace near-misses remain diagnostics', () => {
  const projection = buildOAuthWorkspaceProjection(
    [file({ name: 'exact.json', auth_index: 'index-1' })],
    [quota({ auth_index: ' index-1' })],
    choices,
  );
  assert.equal(projection.records[0].quota, undefined);
  assert.equal(projection.records[0].quotaMatch, 'missing-quota');
  assert.equal(projection.quotaOnly[0].auth_index, ' index-1');
});

test('the all sentinel does not erase a literal search for the word all', () => {
  const updated = updateWorkspaceSearch(new URLSearchParams('provider=codex&q=old'), { q: 'all', page: null });
  assert.equal(updated.get('q'), 'all');
  assert.equal(updated.get('provider'), 'codex');
});

test('a daily limit leads its own weekly limit', () => {
  const daily = { id: 'devin_daily', label: 'daily', kind: 'daily', scope: 'standard' } as const;
  const weekly = { id: 'devin_weekly', label: 'weekly', kind: 'weekly', scope: 'standard' } as const;
  assert.deepEqual(
    orderQuotaWindows([weekly, daily]).map((window) => window.id),
    ['devin_daily', 'devin_weekly'],
    'the shorter limit binds first even when the provider lists the weekly one first',
  );
});

test('a countdown rounds up to the next minute without clamping a five-hour window', () => {
  const now = 1_700_000_000_000;
  const fiveHours = 5 * 3_600_000;
  assert.equal(quotaResetCountdown({ reset_at_ms: now + fiveHours }, now, echoT), 'quota.in_hours:5');
  assert.equal(quotaResetCountdown({ reset_at_ms: now + fiveHours + 1 }, now, echoT), 'quota.in_hours_min:5/1');
  assert.equal(quotaResetCountdown({ reset_at_ms: now + fiveHours + 60_000 }, now, echoT), 'quota.in_hours_min:5/1');
});

test('a countdown marks an instant the provider did not state exactly', () => {
  const now = 1_700_000_000_000;
  const inTwoHours = now + 2 * 3_600_000;
  assert.equal(resetAccuracyMarker('exact'), '');
  assert.equal(resetAccuracyMarker('derived'), '~');
  assert.equal(resetAccuracyMarker(undefined), '');
  assert.equal(
    quotaResetCountdown({ reset_at_ms: inTwoHours, reset_accuracy: 'exact' }, now, echoT),
    'quota.in_hours:2',
    'an exact instant reads as a plain countdown',
  );
  assert.equal(
    quotaResetCountdown({ reset_at_ms: inTwoHours, reset_accuracy: 'derived' }, now, echoT),
    '~quota.in_hours:2',
    'a derived instant keeps its marker rather than reading as a verified deadline',
  );
  assert.equal(
    quotaResetCountdown({ reset_at_ms: now - 60_000, reset_accuracy: 'exact' }, now, echoT),
    'quota.recovered',
  );
  assert.equal(
    quotaResetCountdown({ reset_at_ms: now - 60_000, reset_accuracy: 'derived', reset_label: '已恢复' }, now, echoT),
    '~已恢复',
    'a passed derived instant defers to what upstream stated instead of claiming recovery',
  );
  assert.equal(
    quotaResetCountdown({ reset_at_ms: now - 60_000, reset_accuracy: 'approximate' }, now, echoT),
    '',
    'nothing is claimed when upstream stated neither recovery nor a label',
  );
  assert.equal(
    quotaResetText({ reset_at_ms: inTwoHours, reset_accuracy: 'derived' }, now, echoT),
    `~quota.time_with_countdown:${formatShortDateTime(inTwoHours)}/quota.in_hours:2`,
    'the tooltip keeps the marker too, so the two readings cannot disagree',
  );
});

test('a window without a kind is named from the period it covers', () => {
  const groupWindow = (periodHours: number) => ({ id: `w-${periodHours}`, label: 'Gemini Models · Five Hour Limit Remaining', scope: 'group' as const, period_hours: periodHours });
  assert.equal(quotaWindowKindOf(groupWindow(5)), 'five_hour');
  assert.equal(quotaWindowKindOf(groupWindow(24)), 'daily');
  assert.equal(quotaWindowKindOf(groupWindow(168)), 'weekly');
  assert.equal(quotaWindowKindOf(groupWindow(720)), 'monthly');
  assert.equal(quotaWindowKindOf(groupWindow(2)), undefined, 'an unknown period stays unnamed rather than being forced into a bucket');
  assert.equal(quotaWindowKindOf({ ...groupWindow(2), kind: 'custom' }), 'custom', 'an explicit kind always wins');
});

test('a stored group label is read once and shown as its two parts', () => {
  const window = { label: 'Gift plans \u00b7 ZCODE WEEKEND BUILD \u00b7 glm-5.3-flash', scope: 'group' as const };
  // Only the first dot is the group's: a plugin's own window name may carry the same glyph.
  assert.deepEqual(quotaWindowParts(window), { group: 'Gift plans', name: 'ZCODE WEEKEND BUILD \u00b7 glm-5.3-flash' });
  assert.equal(quotaWindowFullName(window), 'Gift plans ZCODE WEEKEND BUILD \u00b7 glm-5.3-flash');
  assert.deepEqual(quotaWindowParts({ label: '5h', scope: 'standard' }), { group: null, name: '5h' });
});

const creditInfo = (available: number, applicable: number): QuotaItem['reset_credits'] => ({
  available_count: available,
  applicable_available_count: applicable,
});

test('redeeming is offered whenever the account holds a reset credit', () => {
  const projection = buildOAuthWorkspaceProjection(
    [file({ type: 'codex', provider: 'codex' })],
    [quota({ reset_credits: creditInfo(2, 0) })],
    choices,
  );
  assert.equal(
    projection.records[0].canRedeemCredit,
    true,
    'an applicable count of zero gates nothing: Codex resets voluntarily and reports the outcome itself',
  );
});

test('applicability alone never offers a redemption the account cannot spend', () => {
  const projection = buildOAuthWorkspaceProjection(
    [file({ type: 'codex', provider: 'codex' })],
    [quota({ reset_credits: creditInfo(0, 3) })],
    choices,
  );
  assert.equal(projection.records[0].canRedeemCredit, false);
});

test('the redemption offer respects capability, disablement and identity ambiguity', () => {
  const noCreditSupport = buildOAuthWorkspaceProjection(
    [file({ type: 'claude', provider: 'claude' })],
    [quota({ capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: false, auto_pause_supported: true }, reset_credits: creditInfo(1, 1) })],
    choices,
  );
  assert.equal(noCreditSupport.records[0].canRedeemCredit, false);

  const disabledFile = buildOAuthWorkspaceProjection(
    [file({ type: 'codex', provider: 'codex', disabled: true })],
    [quota({ reset_credits: creditInfo(1, 1) })],
    choices,
  );
  assert.equal(disabledFile.records[0].canRedeemCredit, false);

  const ambiguousIndex = buildOAuthWorkspaceProjection(
    [file({ name: 'one.json', auth_index: 'duplicate' }), file({ name: 'two.json', auth_index: 'duplicate' })],
    // The quota carries spendable credits so this case fails if identity protection
    // is; a quota without them would disable both records for the wrong reason.
    [quota({ auth_index: 'duplicate', reset_credits: creditInfo(2, 2) })],
    choices,
  );
  assert.deepEqual(ambiguousIndex.records.map((record) => record.canRedeemCredit), [false, false]);
});

test('the list summary and the status filter agree on what is healthy', () => {
  // The page counts "Active" and filters "enabled" over the same records. Both must read the
  // shared predicates, or a row could be counted active and filtered out of the enabled list.
  const statusMessage = 'token expired';
  const cases: Array<[string, ManagementAuthFile, string[]]> = [
    ['a plainly enabled file', file({ type: 'codex', provider: 'codex' }), ['all', 'enabled']],
    ['a disabled file', file({ disabled: true }), ['all', 'disabled']],
    ['an unavailable file', file({ unavailable: true }), ['all', 'problem']],
    ['a file whose status is error', file({ status: 'error' }), ['all', 'problem']],
    ['a file carrying a warning message', file({ status_message: statusMessage }), ['all', 'problem']],
    ['a file whose message is a healthy one', file({ status_message: 'healthy' }), ['all', 'enabled']],
  ];
  for (const [label, authFile, expected] of cases) {
    const projection = buildOAuthWorkspaceProjection([authFile], [], choices);
    const record = projection.records[0];
    for (const filter of ['all', 'enabled', 'disabled', 'problem'] as const) {
      const matched = filterOAuthWorkspaceRecords([record], '', 'all', filter, 'all').length === 1;
      assert.equal(
        matched,
        expected.includes(filter),
        `${label}: filter "${filter}" ${matched ? 'matched' : 'did not match'}`,
      );
    }
    // The summary strip is built from the same two predicates, so it can only agree.
    const countedActive = !record.file.disabled && matchesStatusFilter(record.file, 'enabled');
    assert.equal(
      countedActive,
      expected.includes('enabled'),
      `${label}: the Active count and the enabled filter disagree`,
    );
  }
});

test('a refresh is acknowledged or reported, chosen by whether it needs inspecting', () => {
  assert.equal(
    quotaRefreshOutcomeKind({ failed: 0, unknown: 0 }),
    'acknowledgement',
    'a run whose targets all answered is an acknowledgement that leaves on its own',
  );
  assert.equal(
    quotaRefreshOutcomeKind({ failed: 1, unknown: 0 }),
    'report',
    'a failure needs its per-target reason, so its toast stays until it is closed',
  );
  assert.equal(
    quotaRefreshOutcomeKind({ failed: 0, unknown: 2 }),
    'report',
    'a target the response never mentioned is as inspectable as a failure',
  );
});

test('one model’s limits form one family whatever period each covers', () => {
  // The label carries the period, so keying the family by label would split one model into
  // two and let the row and the Drawer pick from different sets.
  const fiveHour = {
    id: 'addl_0_p', label: 'gpt-reserve 5小时配额', kind: 'model_scoped', scope: 'model', model: 'gpt-reserve',
  } as const;
  const weekly = {
    id: 'addl_0_s', label: 'gpt-reserve 每周配额', kind: 'model_scoped', scope: 'model', model: 'gpt-reserve',
  } as const;
  assert.equal(quotaWindowGroupKey(fiveHour), quotaWindowGroupKey(weekly));
  assert.notEqual(
    quotaWindowGroupKey(weekly),
    quotaWindowGroupKey({ ...weekly, id: 'addl_1_s', model: 'o-series' }),
    'two models are still two families',
  );
});

test('a limit outside the plan’s windows is not folded into them', () => {
  const standard = { id: 'weekly', label: 'Weekly', kind: 'weekly', scope: 'standard' } as const;
  const codeReview = { id: 'code_review_weekly', label: '代码审查 每周配额', scope: 'code_review' } as const;
  assert.equal(quotaWindowGroupKey(standard), 'standard');
  assert.notEqual(
    quotaWindowGroupKey(codeReview),
    quotaWindowGroupKey(standard),
    'a code-review allowance is not one of the credential’s five-hour or weekly limits',
  );
});

test('a target nobody could refresh is reported, not counted as clean', () => {
  // A conflict is resolved before the run, so it must not be filed with the credentials that
  // were never eligible: a run whose every target was held elsewhere refreshed nothing, and
  // `skipped` is the count the clean acknowledgement is built from.
  const kindFor = (failed: number, unknown: number) => quotaRefreshOutcomeKind({ failed, unknown });
  assert.equal(kindFor(0, 3), 'report', 'a fully conflicted run is not an acknowledgement');
  assert.equal(kindFor(0, 0), 'acknowledgement');
});

test('an allowance outside the plan is one family, not one per window', () => {
  // Keyed by id as well, the code-review allowance's five-hour and weekly windows became two
  // families of one window each, so a credential whose only limits were those would show one
  // of them and hide the other.
  const fiveHour = { id: 'code_review_5h', label: '代码审查 5小时配额', scope: 'code_review' } as const;
  const weekly = { id: 'code_review_weekly', label: '代码审查 每周配额', scope: 'code_review' } as const;
  assert.equal(quotaWindowGroupKey(fiveHour), quotaWindowGroupKey(weekly));
  assert.notEqual(quotaWindowGroupKey(weekly), quotaWindowGroupKey({ id: 'weekly', label: 'Weekly', scope: 'standard' }));
});

test('siwc badge: the row names the one SIWC state the operator acts on', () => {
  const cases: Array<[string, Partial<ManagementAuthFile>, Parameters<typeof siwcBadgeState>[1], ReturnType<typeof siwcBadgeState>]> = [
    ['not codex', { type: 'claude', provider: 'claude', siwc_bind_supported: true }, undefined, undefined],
    ['unsupported and unbound', { siwc_bind_supported: false }, undefined, undefined],
    ['runtime-only cannot bind', { siwc_bind_supported: true, runtime_only: true }, undefined, undefined],
    ['supported and unbound', { siwc_bind_supported: true, siwc_bound: false }, undefined, 'bind'],
    ['bound, not used', { siwc_bind_supported: true, siwc_bound: true, use_siwc: false, siwc_status: 'off' }, undefined, 'off'],
    ['bound and used', { siwc_bind_supported: true, siwc_bound: true, use_siwc: true, siwc_status: 'valid' }, undefined, 'active'],
    ['bound where binding is unavailable keeps its switch', { siwc_bind_supported: false, siwc_bound: true, use_siwc: true }, undefined, 'active'],
    ['locally invalid outranks use', { siwc_bind_supported: true, siwc_bound: true, use_siwc: true, siwc_status: 'invalid' }, undefined, 'rebind'],
    ['pending attempt outranks everything', { siwc_bind_supported: true, siwc_bound: true, siwc_status: 'invalid' }, { phase: 'waiting', callbackUrl: '', isBusy: false }, 'pending'],
    ['finished attempt falls back to the summary', { siwc_bind_supported: true, siwc_bound: false }, { phase: 'cancelled', callbackUrl: '', isBusy: false }, 'bind'],
  ];
  for (const [name, overrides, session, expected] of cases) {
    assert.equal(siwcBadgeState(file({ provider: 'codex', ...overrides }), session), expected, name);
  }
});

const quotaRecord = (name: string, windows: QuotaWindow[], provider = 'antigravity') =>
  buildOAuthWorkspaceProjection([file({ name, auth_index: name, type: provider, provider })], [quota({ auth_index: name, name, type: provider, provider, windows })], choices).records[0];

test('quota lines: a family per line, five-hour then weekly, a lone limit across both columns', () => {
  const group = (name: string, bucket: string, hours: number): QuotaWindow => ({ id: `ag_${name}_${bucket}`, label: `${name} · ${hours === 5 ? '5小时限制 (5-Hour)' : '每周限制 (Weekly)'}`, scope: 'group', period_hours: hours });
  // Each line reads as "label: slot slot", where a lone limit reads "span".
  const cases: Array<[string, QuotaWindow[], string[], string?]> = [
    ['antigravity Pro: Gemini on one line, Argon weekly across both columns, Claude and GPT not listed', [
      group('Gemini models', 'week', 168), group('Gemini models', '5h', 5),
      group('Claude and GPT models', 'week', 168), group('Claude and GPT models', '5h', 5),
      group('Gemini 4 Argon', 'week', 168),
    ], ['Gemini: short long', 'Gemini 4 Argon: span']],
    ['a weekly-only plan is one long bar', [
      { id: 'weekly', label: 'Weekly', kind: 'weekly', scope: 'standard' },
    ], ['plan: span'], 'codex'],
    ['a second weekly limit in the plan, and each model, gets a line of its own', [
      { id: 'five_hour', label: '5小时滚动用量 (5-Hour)', scope: 'standard', period_hours: 5 },
      { id: 'seven_day', label: '每周总用量上限 (Weekly)', scope: 'standard', period_hours: 168 },
      { id: 'seven_day_oauth_apps', label: '第三方应用 每周用量', scope: 'standard', period_hours: 168 },
      { id: 'seven_day_opus', label: 'Opus 每周用量', scope: 'model', model: 'claude-3-opus', period_hours: 168 },
    ], ['plan: short long', '第三方应用: span', 'Opus: span'], 'claude'],
    ['a period with no name is placed by its hours', [
      { id: 'meta_window', label: '3-hour window', scope: 'standard', period_hours: 3 },
      { id: 'meta_weekly', label: 'Weekly', kind: 'weekly', scope: 'standard', period_hours: 168 },
    ], ['plan: short long'], 'meta'],
    ['a limit with no period at all is a line named by the provider', [
      { id: 'weekly', label: 'Weekly', kind: 'weekly', scope: 'standard' },
      { id: 'burst', label: 'Burst', scope: 'standard' },
    ], ['plan: span', 'Burst: span'], 'meta'],
    ['the code-review allowance leads with the plan before it', [
      { id: 'code_review_weekly', label: '代码审查 每周配额', scope: 'code_review', period_hours: 168 },
      { id: 'five_hour', label: '5h', kind: 'five_hour', scope: 'standard' },
    ], ['plan: span', 'code_review: span'], 'codex'],
    ['no readings, no lines', [], []],
  ];
  for (const [name, windows, expected, provider] of cases) {
    const lines = quotaLinesOf(quotaRecord('cred', windows, provider));
    const shown = lines.map((line) => `${line.label ?? (line.scope === 'standard' ? 'plan' : line.scope)}: ${line.cells.map((cell) => (cell.spans ? 'span' : cell.slot)).join(' ')}`);
    assert.deepEqual(shown, expected, name);
  }
});

// Synthetic windows reproduce the standard plugin quota shape without account data or reset times.
test('Factory list keeps all six group windows and names monthly extras in the console language', async () => {
  const windows: QuotaWindow[] = ['Standard', 'Core'].flatMap((group) => [
    { id: `${group}_5h`, label: `${group} · 5小时限制 (5-Hour)`, scope: 'group', period_hours: 5 },
    { id: `${group}_7d`, label: `${group} · 每周限制 (Weekly)`, scope: 'group', period_hours: 168 },
    { id: `${group}_30d`, label: `${group} · 每月限制 (Monthly)`, scope: 'group', period_hours: 720 },
  ]);
  const placed = packQuotaLines(quotaLinesOf(quotaRecord('factory', windows, 'factory')));
  assert.deepEqual(placed.map(({ cell }) => cell.window.id), [
    'Standard_5h', 'Standard_7d', 'Standard_30d', 'Core_5h', 'Core_7d', 'Core_30d',
  ]);
  const expected = {
    zh: ['5 小时 Standard', '每周 Standard', '每月 Standard', '5 小时 Core', '每周 Core', '每月 Core'],
    en: ['5 hours Standard', 'Weekly Standard', 'Monthly Standard', '5 hours Core', 'Weekly Core', 'Monthly Core'],
    'zh-Hant': ['5 小時 Standard', '每週 Standard', '每月 Standard', '5 小時 Core', '每週 Core', '每月 Core'],
    ms: ['Standard 5 jam', 'Standard Mingguan', 'Standard Bulanan', 'Core 5 jam', 'Core Mingguan', 'Core Bulanan'],
  };
  const quotaCatalogs: Record<'zh' | 'en' | 'zh-Hant' | 'ms', Record<string, string>> = {
    zh: { ...quotaZh, ...settingsZh },
    en: { ...quotaEn, ...settingsEn },
    'zh-Hant': { ...quotaZhHant, ...settingsZhHant },
    ms: { ...quotaMs, ...settingsMs },
  };
  for (const lang of ['zh', 'en', 'zh-Hant', 'ms'] as const) {
    const catalog = quotaCatalogs[lang];
    const t: TFunc = (key, vars) => formatMessage(catalog[key], vars, languageLocale(lang));
    assert.deepEqual(placed.map(({ line, cell }) => quotaReadingName(line, cell, t)), expected[lang], lang);
  }
});

test('quota reading names preserve model scope and provider text for unknown group periods', () => {
  const windows: QuotaWindow[] = [
    { id: 'model_5h', label: 'Sonnet 5小时用量', scope: 'model', model: 'claude-sonnet', period_hours: 5 },
    { id: 'model_7d', label: 'Sonnet 每周用量', scope: 'model', model: 'claude-sonnet', period_hours: 168 },
    { id: 'model_30d', label: 'Sonnet 每月用量', scope: 'model', model: 'claude-sonnet', period_hours: 720 },
    { id: 'group_7d', label: 'Standard · 每周限制 (Weekly)', scope: 'group', period_hours: 168 },
    { id: 'group_custom', label: 'Standard · Custom allowance', scope: 'group', period_hours: 48 },
    { id: 'group_unknown', label: 'Standard · Burst allowance', scope: 'group' },
  ];
  const placed = packQuotaLines(quotaLinesOf(quotaRecord('custom', windows, 'factory')));
  assert.deepEqual(placed.map(({ cell }) => [cell.window.id, cell.window.scope, cell.window.model]), [
    ['model_5h', 'model', 'claude-sonnet'], ['model_7d', 'model', 'claude-sonnet'], ['model_30d', 'model', 'claude-sonnet'],
    ['group_7d', 'group', undefined], ['group_custom', 'group', undefined], ['group_unknown', 'group', undefined],
  ]);
  for (const lang of ['zh', 'en'] as const) {
    assert.deepEqual(placed.map(({ line, cell }) => quotaReadingName(line, cell, makeT(lang))), lang === 'zh' ? [
      '5 小时 Sonnet', '每周 Sonnet', '每月 Sonnet', '每周 Standard', 'Standard（Custom allowance）', 'Standard（Burst allowance）',
    ] : [
      '5 hours Sonnet', 'Weekly Sonnet', 'Monthly Sonnet', 'Weekly Standard', 'Standard (Custom allowance)', 'Standard (Burst allowance)',
    ]);
  }
});

test('group allowance names survive unknown periods and duplicate known periods in any source order', () => {
  const burst: QuotaWindow = { id: 'burst', label: 'Standard · Burst allowance', scope: 'group', period_hours: 48 };
  const general: QuotaWindow = { id: 'general', label: 'Standard · General allowance', scope: 'group', period_hours: 168 };
  const partner: QuotaWindow = { id: 'partner', label: 'Standard · Partner allowance', scope: 'group', period_hours: 168 };
  for (const windows of [[burst], [general, burst], [burst, general], [general, partner], [partner, general]]) {
    const placed = packQuotaLines(quotaLinesOf(quotaRecord('allowances', windows, 'factory')));
    const names = Object.fromEntries(placed.map(({ line, cell }) => [cell.window.id, quotaReadingName(line, cell, makeT('en'))]));
    assert.equal(placed.length, windows.length);
    if (windows.includes(burst)) assert.equal(names.burst, 'Standard (Burst allowance)');
    if (windows.includes(general) && windows.includes(partner)) {
      assert.equal(names.general, 'Weekly Standard (General allowance)');
      assert.equal(names.partner, 'Weekly Standard (Partner allowance)');
      const zhNames = Object.fromEntries(placed.map(({ line, cell }) => [cell.window.id, quotaReadingName(line, cell, makeT('zh'))]));
      assert.equal(zhNames.general, '每周 Standard（General allowance）');
      assert.equal(zhNames.partner, '每周 Standard（Partner allowance）');
    }
  }
  // Under its provider's heading a group named after the provider is told by its allowance, in the
  // console's words where the plugin's bucket is a known one.
  const workbuddy = (bucket: string): QuotaWindow => ({ id: bucket, label: `WorkBuddy · ${bucket}`, scope: 'group' });
  const buckets = packQuotaLines(quotaLinesOf(quotaRecord('wb', [workbuddy('Total credits'), workbuddy('Credits')], 'workbuddy')));
  assert.deepEqual(buckets.map(({ line, cell }) => quotaReadingName(line, cell, makeT('zh'), { key: 'codebuddy', heading: 'WorkBuddy' })), ['总积分', '积分']);
  assert.deepEqual(buckets.map(({ line, cell }) => quotaReadingName(line, cell, makeT('en'))), ['WorkBuddy (Total credits)', 'WorkBuddy (Credits)']);
});

test('a row pairs further single limits two to a line and draws a leftover one across both columns', () => {
  const plan = (id: string, hours: number, label = id): QuotaWindow => ({ id, label, scope: 'standard', period_hours: hours });
  const model = (name: string): QuotaWindow => ({ id: `seven_day_${name}`, label: `${name} 每周用量`, scope: 'model', model: name, period_hours: 168 });
  const placement = (windows: QuotaWindow[]) => packQuotaLines(quotaLinesOf(quotaRecord('cred', windows, 'claude')))
    .map(({ cell }) => `${cell.window.id}:${cell.spans ? 'span' : cell.slot}`);
  assert.deepEqual(
    placement([plan('five_hour', 5), plan('seven_day', 168), plan('seven_day_oauth_apps', 168, '第三方应用 每周用量'), model('Sonnet'), model('Opus')]),
    ['five_hour:short', 'seven_day:long', 'seven_day_oauth_apps:short', 'seven_day_Sonnet:long', 'seven_day_Opus:span'],
  );
  // The first line keeps its columns even when it has one limit: it is what the headers describe.
  assert.deepEqual(placement([plan('seven_day', 168), model('Sonnet'), model('Opus')]), ['seven_day:span', 'seven_day_Sonnet:short', 'seven_day_Opus:long']);
});

test('every credential lands in one health bucket, most demanding first', () => {
  const projection = buildOAuthWorkspaceProjection([
    file({ name: 'ok', auth_index: 'ok' }),
    file({ name: 'off', auth_index: 'off', disabled: true }),
    file({ name: 'broken', auth_index: 'broken', status: 'error' }),
    file({ name: 'cooling', auth_index: 'cooling' }),
    file({ name: 'old', auth_index: 'old' }),
    file({ name: 'off-cooling', auth_index: 'off-cooling', disabled: true }),
    file({ name: 'key', auth_index: 'key', runtime_only: true }),
  ], [
    quota({ auth_index: 'ok', name: 'ok' }),
    quota({ auth_index: 'cooling', name: 'cooling', status: 'cooldown' }),
    quota({ auth_index: 'old', name: 'old', status: 'stale' }),
    quota({ auth_index: 'off-cooling', name: 'off-cooling', status: 'cooldown' }),
  ], choices);
  const buckets = Object.fromEntries(projection.records.map((record) => [record.fileName, healthBucketOf(record)]));
  assert.deepEqual(buckets, { ok: 'healthy', off: 'disabled', broken: 'attention', cooling: 'attention', old: 'stale', 'off-cooling': 'disabled', key: 'disabled' });
  const counts = healthCounts(projection.records);
  assert.deepEqual(counts, { attention: 2, stale: 1, healthy: 1, disabled: 3 });
  assert.equal(projection.records.filter((record) => matchesHealthLens(record, 'attention')).length, counts.attention);
  assert.equal(parseHealthLens('stale'), 'stale');
  assert.equal(parseHealthLens('bogus'), 'all');
});

test('the provider column lists providers with credentials in the arranged order, with their exceptions', () => {
  const projection = buildOAuthWorkspaceProjection([
    file({ name: 'a', auth_index: 'a', type: 'codex', provider: 'codex' }),
    file({ name: 'b', auth_index: 'b', type: 'codex', provider: 'codex', status: 'error' }),
    file({ name: 'c', auth_index: 'c', type: 'claude', provider: 'claude', disabled: true }),
  ], [], choices);
  assert.deepEqual(providerSummaries(projection.records, ['gemini', 'codex', 'claude']), [
    { provider: 'codex', total: 2, attention: 1, disabled: 0, warmupAttention: 0 },
    { provider: 'claude', total: 1, attention: 0, disabled: 1, warmupAttention: 0 },
  ]);
});

test('a warmup issue flags its provider apart from the credential health it leaves alone', () => {
  const projection = buildOAuthWorkspaceProjection([
    file({ name: 'a', auth_index: 'a', type: 'codex', provider: 'codex' }),
    file({ name: 'b', auth_index: 'b', type: 'codex', provider: 'codex', status: 'error' }),
    file({ name: 'c', auth_index: 'c', type: 'claude', provider: 'claude' }),
  ], [], choices);
  const keyOf = (name: string) => projection.records.find((record) => record.fileName === name)!.key;
  // A healthy Codex credential whose warmup failed: Codex is flagged for warmup, its health count unchanged.
  const summaries = providerSummaries(projection.records, ['codex', 'claude'], new Set([keyOf('a')]));
  assert.deepEqual(summaries.map(({ provider, attention, warmupAttention }) => ({ provider, attention, warmupAttention })), [
    { provider: 'codex', attention: 1, warmupAttention: 1 },
    { provider: 'claude', attention: 0, warmupAttention: 0 },
  ]);
  assert.equal(healthBucketOf(projection.records.find((record) => record.fileName === 'a')!), 'healthy');
  assert.deepEqual(healthCounts(projection.records), { attention: 1, stale: 0, healthy: 2, disabled: 0 });
  // The broken credential's own health keeps the dot once its warmup recovers.
  assert.deepEqual(providerSummaries(projection.records, ['codex', 'claude'], new Set()).map((summary) => summary.attention), [1, 0]);
});

test('the workspace query keeps its layout, health lens and quota orders', () => {
  const query = parseOAuthWorkspaceQuery(new URLSearchParams('layout=cards&health=attention&sort=quota-desc'));
  assert.deepEqual([query.layout, query.health, query.sort], ['cards', 'attention', 'quota-desc']);
  const fallback = parseOAuthWorkspaceQuery(new URLSearchParams('layout=grid&health=everything'));
  assert.deepEqual([fallback.layout, fallback.health], ['list', 'all']);
});

test('section columns: a repeated window id is one reading', () => {
  const week: QuotaWindow = { id: 'weekly', label: 'Weekly', kind: 'weekly', scope: 'standard', remaining_percent: 80 };
  const cells = quotaCellsOf([week, { ...week, remaining_percent: 75 }]);
  assert.equal(cells.size, 1);
  assert.equal(cells.get('standard|weekly')?.remaining_percent, 80);
});

test('section columns sort by reading, with missing readings last either way', () => {
  const weekly = (remaining?: number): QuotaWindow[] => remaining === undefined ? [] : [{ id: 'weekly', label: 'Weekly', kind: 'weekly', scope: 'standard', remaining_percent: remaining }];
  const records = [quotaRecord('a', weekly(40)), quotaRecord('b', weekly()), quotaRecord('c', weekly(90))];
  assert.deepEqual(sortByQuotaColumn(records, 'asc').map((record) => record.fileName), ['a', 'c', 'b']);
  assert.deepEqual(sortByQuotaColumn(records, 'desc').map((record) => record.fileName), ['c', 'a', 'b']);
});

test('sections keep a fixed order: pinned providers, then the rest alphabetically', () => {
  const providers = ['zeta-plugin', 'codex', 'gemini', 'claude', 'acme-plugin', 'meta'];
  assert.deepEqual([...providers].sort(compareSections), ['claude', 'codex', 'meta', 'acme-plugin', 'gemini', 'zeta-plugin']);
});

test('renewal evidence stays independent of healthy quota, SIWC and inference', () => {
  const [record] = buildOAuthWorkspaceProjection([file({ requires_sign_in: true, renewal_state: 'sign_in_required', siwc_status: 'valid' })], [quota()], choices).records;
  assert.equal(record.quotaCondition, 'healthy');
  assert.equal(record.isQuotaAttention, true);
  assert.equal(credentialStatusOf(record, false, false).needsReauth, true);
  assert.equal(renewalLabel(record.file), 'recovery.sign_in_required');
  assert.equal(renewalTone(record.file), 'warn');
  assert.equal(renewalLabel(file({ inference_verified: true, adopted: true })), 'recovery.unknown');
  assert.equal(renewalTone(file({ inference_verified: true, adopted: true })), 'neutral');
  assert.equal(renewalDetail(file({ renewal_state: 'renewal_verified' })), 'recovery.detail_verified');
  assert.equal(renewalDetail(file({ renewal_state: 'retry_scheduled' })), 'recovery.detail_retry');
  assert.equal(renewalLabel(file({ renewal_state: 'awaiting_first_renewal' })), 'recovery.awaiting_first_renewal');
  assert.equal(renewalKind(file({ renewal_state: 'renewal_verified' })), 'verified');
  assert.equal(renewalKind(file({ renewal_state: 'awaiting_first_renewal' })), 'awaiting');
  assert.equal(renewalKind(file({ renewal_state: 'retry_scheduled' })), 'retry');
  assert.equal(renewalKind(file({ requires_sign_in: true })), 'reauth');
  assert.equal(renewalKind(file({ recovery_supported: false })), 'unknown');
  assert.equal(renewalKind(file({ inference_verified: true, adopted: true })), 'unknown');
});

test('quota reauthentication takes precedence over generic refresh failures', () => {
  const credential = file({
    provider: 'claude', type: 'claude', status: 'error', unavailable: true,
    requires_sign_in: false, renewal_state: 'retry_scheduled', refresh_error: { code: 'invalid_grant', http_status: 400 },
  });
  for (const [status, recommendation] of [
    ['error', { status: 'needs_reauth', action: 'reauth' }],
    ['error', { status: 'needs_reauth', action: 'none' }],
    ['stale', { status: 'warning', action: 'reauth' }],
  ] as const) {
    const [record] = buildOAuthWorkspaceProjection([credential], [quota({
      provider: 'claude', type: 'claude', status, error: 'HTTP 401',
      recommendation: { ...recommendation, priority: 'critical', reason: '' },
    })], choices).records;
    assert.equal(record.quotaCondition, 'reauth');
    assert.equal(matchesQuotaFilter(record, 'attention'), true);
    assert.deepEqual(credentialStatusOf(record, false, true), {
      tone: 'danger', labelKey: 'omc.status_reauth', canRefreshFix: false, needsReauth: true,
    });
  }

  const [retry] = buildOAuthWorkspaceProjection([credential], [quota({
    status: 'error', error: 'HTTP 503', recommendation: { status: 'warning', priority: 'medium', action: 'refresh', reason: '' },
  })], choices).records;
  assert.equal(retry.quotaCondition, 'error');
  assert.equal(credentialStatusOf(retry, false, true).labelKey, 'af.status_problem');
  assert.equal(renewalLabel(retry.file), 'recovery.retry_scheduled');
  assert.equal(credentialStatusOf(retry, false, true).needsReauth, false);
});

test('explicit upstream account restrictions take precedence over disabled and sign-in states', () => {
  for (const [code, disabled, hint] of [
    ['account_on_hold', false, 'recovery.account_on_hold_hint'],
    ['tos_violation', true, 'recovery.tos_violation_hint'],
  ] as const) {
    const credential = file({
      disabled, requires_sign_in: true, renewal_state: 'retry_scheduled', refresh_error: { code },
    });
    const [record] = buildOAuthWorkspaceProjection([credential], [], choices).records;
    assert.deepEqual(credentialStatusOf(record, disabled, false), {
      tone: 'danger', labelKey: 'recovery.account_restricted', canRefreshFix: false, needsReauth: false,
    });
    assert.equal(renewalKind(record.file), 'restricted');
    assert.equal(renewalLabel(record.file), 'recovery.account_restricted');
    assert.equal(renewalTone(record.file), 'danger');
    assert.equal(renewalDetail(record.file), hint);
  }
});

test('CPA v8.1.16 disabled renewal_state preserves restriction precedence and handles non-restricted disabled credentials', () => {
  assert.deepEqual(MANAGEMENT_RENEWAL_STATES, [
    'sign_in_required',
    'expired_sign_in_required',
    'retry_scheduled',
    'awaiting_first_renewal',
    'renewal_verified',
    'disabled',
  ]);
  const holdCredential = file({
    provider: 'claude',
    type: 'claude',
    status: 'disabled',
    disabled: true,
    recovery_supported: true,
    requires_sign_in: false,
    renewal_state: 'disabled',
    recovery_stage: 'loaded',
    refresh_error: { code: 'account_on_hold', http_status: 400 },
  });
  const [holdRecord] = buildOAuthWorkspaceProjection([holdCredential], [], choices).records;
  assert.deepEqual(credentialStatusOf(holdRecord, true, false), {
    tone: 'danger', labelKey: 'recovery.account_restricted', canRefreshFix: false, needsReauth: false,
  });
  assert.equal(renewalKind(holdRecord.file), 'restricted');
  assert.equal(renewalLabel(holdRecord.file), 'recovery.account_restricted');
  assert.equal(renewalTone(holdRecord.file), 'danger');
  assert.equal(renewalDetail(holdRecord.file), 'recovery.account_on_hold_hint');

  const plainDisabled = file({
    provider: 'codex',
    type: 'codex',
    status: 'disabled',
    disabled: true,
    recovery_supported: true,
    requires_sign_in: false,
    renewal_state: 'disabled',
  });
  const [plainRecord] = buildOAuthWorkspaceProjection([plainDisabled], [], choices).records;
  assert.deepEqual(credentialStatusOf(plainRecord, true, false), {
    tone: 'neutral', labelKey: 'af.disabled', canRefreshFix: false, needsReauth: false,
  });
  assert.equal(renewalKind(plainRecord.file), 'disabled');
  assert.equal(renewalLabel(plainRecord.file), 'recovery.disabled');
  assert.equal(renewalTone(plainRecord.file), 'neutral');
  assert.equal(renewalDetail(plainRecord.file), 'recovery.detail_disabled');

  const errorDisabled = file({
    ...plainDisabled,
    refresh_error: { code: 'terminal_unauthorized', http_status: 401 },
  });
  assert.equal(renewalKind(errorDisabled), 'disabled');
  assert.equal(renewalLabel(errorDisabled), 'recovery.disabled');
  assert.equal(renewalTone(errorDisabled), 'neutral');
  assert.equal(renewalDetail(errorDisabled), 'recovery.terminal_unauthorized_hint');

  const unmappedErrorDisabled = file({
    ...plainDisabled,
    refresh_error: { code: 'refresh_failed', http_status: 500 },
  });
  assert.equal(renewalKind(unmappedErrorDisabled), 'disabled');
  assert.equal(renewalLabel(unmappedErrorDisabled), 'recovery.disabled');
  assert.equal(renewalTone(unmappedErrorDisabled), 'neutral');
  assert.equal(renewalDetail(unmappedErrorDisabled), 'recovery.detail_disabled');
});

test('an unresolved refresh has specific guidance without changing independent evidence', () => {
  const unresolved = file({
    requires_sign_in: true,
    renewal_state: 'sign_in_required',
    refresh_error: { code: 'refresh_outcome_unknown', http_status: 502 },
    last_refresh: '2026-11-07T18:30:00Z',
    access_token_expires_at: '2026-11-08T00:00:00Z',
    next_refresh_after: '2026-11-07T23:00:00Z',
    siwc_status: 'valid',
    adopted: true,
    inference_verified: true,
    renewal_verified: false,
  });
  const [record] = buildOAuthWorkspaceProjection([unresolved], [quota()], choices).records;
  assert.equal(renewalDetail(record.file), 'recovery.refresh_outcome_unknown_hint');
  assert.equal(renewalLabel(record.file), 'recovery.sign_in_required');
  assert.equal(renewalKind(record.file), 'reauth');
  assert.equal(renewalTone(record.file), 'warn');
  assert.equal(record.quotaCondition, 'healthy');
  assert.equal(record.file.last_refresh, unresolved.last_refresh);
  assert.equal(record.file.access_token_expires_at, unresolved.access_token_expires_at);
  assert.equal(record.file.inference_verified, true);
  assert.equal(record.file.renewal_verified, false);

  configureTimeZone('Asia/Shanghai', 'UTC');
  try {
    const t = makeT('en');
    assert.deepEqual(
      renewalFacts(record.file, t),
      [
        { key: 'last-refresh', label: 'Last refreshed', value: '2026-11-08 02:30:00' },
        { key: 'access', label: 'Access token expires', value: '2026-11-08 08:00:00' },
        { key: 'next', label: 'Next automatic refresh check', value: '2026-11-08 07:00:00' },
        { key: 'error', label: 'Last renewal failure', value: 'refresh_outcome_unknown (HTTP 502)' },
      ],
    );
    assert.deepEqual(renewalFacts(file(), t), []);
  } finally {
    configureTimeZone('UTC', 'UTC');
  }

  const diagnosticOnly = file({ refresh_error: unresolved.refresh_error });
  assert.equal(renewalDetail(diagnosticOnly), 'recovery.refresh_outcome_unknown_hint');
  assert.equal(renewalKind(diagnosticOnly), 'unknown');
  assert.equal(renewalLabel(diagnosticOnly), 'recovery.unknown');
  assert.equal(renewalTone(diagnosticOnly), 'neutral');
  for (const code of ['refresh_failed', 'invalid_grant', 'new_provider_error']) {
    assert.equal(renewalDetail(file({ requires_sign_in: true, refresh_error: { code } })), 'recovery.sign_in_hint');
  }
  for (const [code, expectedHint] of [
    ['antigravity_terminal_oauth_grant', 'recovery.antigravity_terminal_oauth_grant_hint'],
    ['tos_violation', 'recovery.tos_violation_hint'],
    ['validation_required', 'recovery.validation_required_hint'],
    ['terminal_unauthorized', 'recovery.terminal_unauthorized_hint'],
    ['antigravity_tos_pool_paused', 'recovery.antigravity_tos_pool_paused_hint'],
  ] as const) {
    assert.equal(renewalDetail(file({ requires_sign_in: true, refresh_error: { code } })), expectedHint);
    assert.equal(renewalDetail(file({ refresh_error: { code } })), expectedHint);
  }
});

test('verification outcomes classify 409 verification_not_applied separately from plain failure', () => {
  assert.deepEqual(VERIFICATION_OUTCOMES, ['verified', 'unconfirmed', 'verification_not_applied', 'failed']);
  assert.equal(verificationOutcomeFromResult({ verified: true }), 'verified');
  assert.equal(verificationOutcomeFromResult({ verified: false }), 'unconfirmed');

  const notApplied = new ApiError('not applied', 409, { code: 'verification_not_applied' });
  const genericConflict = new ApiError('conflict', 409, { code: 'cpa_unavailable' });
  const transportError = new Error('network down');

  assert.equal(verificationOutcomeFromError(notApplied), 'verification_not_applied');
  assert.equal(verificationOutcomeFromError(genericConflict), 'failed');
  assert.equal(verificationOutcomeFromError(transportError), 'failed');

  assert.equal(isVerificationNotApplied('verification_not_applied'), true);
  assert.equal(isVerificationNotApplied('failed'), false);
  assert.equal(isVerificationNotApplied(null), false);

  assert.equal(VERIFICATION_OUTCOME_MESSAGES.verification_not_applied, 'recovery.verify_not_applied');
  assert.equal(VERIFICATION_OUTCOME_TONES.verification_not_applied, 'warning');
  assert.equal(VERIFICATION_OUTCOME_TONES.failed, 'error');
});

test('a section keeps one plan shape together, richest first, unread last', () => {
  const group = (name: string, hours: number): QuotaWindow => ({ id: `ag_${name}_${hours}`, label: `${name} · ${hours}h`, scope: 'group', period_hours: hours, remaining_percent: 90 });
  const pro = (name: string) => quotaRecord(name, [group('Gemini Models', 5), group('Gemini Models', 168), group('Claude and GPT models', 5), group('Claude and GPT models', 168), group('Gemini 4 Argon', 168)]);
  // Claude and GPT has no column, so it does not split these Pro accounts into a shape of their own.
  const proWithoutArgon = (name: string) => quotaRecord(name, [group('Gemini Models', 5), group('Gemini Models', 168), group('Claude and GPT models', 168)]);
  const plus = (name: string) => quotaRecord(name, [group('Gemini Models', 5)]);
  const records = [plus('a-plus'), pro('b-pro'), quotaRecord('c-unread', []), proWithoutArgon('d-pro'), pro('e-pro')];
  // The chosen order holds inside each shape; a quota sort still orders the whole provider.
  assert.deepEqual(orderBySection(records).map((record) => record.fileName), ['b-pro', 'e-pro', 'a-plus', 'd-pro', 'c-unread']);
  // An arranged order leads; a credential it does not name keeps the shape order after it, a name
  // it no longer matches is ignored, and a quota sort still orders the whole provider.
  const provider = records[0].displayProvider;
  assert.deepEqual(
    orderBySection(records, {}, { [provider]: ['d-pro', 'gone', 'c-unread'] }).map((record) => record.fileName),
    ['d-pro', 'c-unread', 'b-pro', 'e-pro', 'a-plus'],
  );
  assert.deepEqual(
    orderBySection(records, { [provider]: { key: 'quota', direction: 'asc' } }, { [provider]: ['d-pro'] }).map((record) => record.fileName),
    sortByQuotaColumn(records, 'asc').map((record) => record.fileName),
  );
});

test('provider sections follow the operator\'s arrangement, and the pages are cut in it', () => {
  const records = [
    quotaRecord('c1', [], 'codex'),
    quotaRecord('a1', [], 'antigravity'),
    quotaRecord('l1', [], 'claude'),
    quotaRecord('p1', [], 'acme'),
  ];
  // The console's own order pins the providers it names and puts an upstream it has not named last.
  assert.deepEqual(providersInSectionOrder(records), ['claude', 'antigravity', 'codex', 'acme']);
  // An arrangement leads; a provider it does not name keeps the console's order after the named ones,
  // and a name it no longer matches is ignored rather than resurrecting a section.
  const arranged = ['gone', 'codex', 'acme'];
  assert.deepEqual(
    orderBySection(records, {}, undefined, arranged).map((record) => record.fileName),
    ['c1', 'p1', 'l1', 'a1'],
  );
  // The page's sections are drawn in the same arrangement the records were cut in, so a section
  // split across two pages continues in the same place on both.
  assert.deepEqual(
    buildCredentialSections(records, records, arranged).map((section) => section.provider),
    ['codex', 'acme', 'claude', 'antigravity'],
  );
});

test('a tall section held by its title bar trades places by its top edge, not its centre', () => {
  // A 1000px section above a 200px one, 12px apart.
  const spans = [{ key: 'tall', top: 0, bottom: 1000 }, { key: 'short', top: 1012, bottom: 1212 }];
  // Moved after the short one it would start at 212, so half that way down it already goes there.
  assert.equal(nearestSlot('tall', spans, 100), 'tall');
  assert.equal(nearestSlot('tall', spans, 120), 'short');
  // The short one goes above the tall one once its top is nearer 0 than its own start.
  assert.equal(nearestSlot('short', spans, 520), 'short');
  assert.equal(nearestSlot('short', spans, 490), 'tall');
  assert.equal(nearestSlot('missing', spans, 0), undefined);
});

test('a dragged row lands beside its target, and an arrangement keeps what it does not name', () => {
  const order = ['a', 'b', 'c', 'd'];
  assert.deepEqual(moveKey(order, 'a', 'c', 'after'), ['b', 'c', 'a', 'd']);
  assert.deepEqual(moveKey(order, 'd', 'b', 'before'), ['a', 'd', 'b', 'c']);
  // A drop that changes nothing hands back the same order, so nothing is written.
  assert.equal(moveKey(order, 'b', 'c', 'before'), order);
  assert.equal(moveKey(order, 'b', 'missing', 'after'), order);
  // The provider document ranks positional ids; an id it does not rank follows in its own order.
  const ranks = parseRankOrder({ 'codex-0': '2', 'claude-0': '0', 'gemini-0': '1', bogus: 'x' }) ?? {};
  const ids = ['claude-0', 'codex-0', 'meta-0', 'gemini-0'];
  assert.deepEqual(applyKeyOrder(ids, (id) => id, rankedKeys(ids, ranks)), ['claude-0', 'gemini-0', 'codex-0', 'meta-0']);
  assert.deepEqual(ranksOf(['gemini-0', 'claude-0']), { 'gemini-0': '0', 'claude-0': '1' });
  assert.equal(parseGroupedOrder(['a']), undefined);
  assert.deepEqual(parseGroupedOrder({ codex: ['a.json', 'a.json', 3, 'b.json'], empty: [] }), { codex: ['a.json', 'b.json'] });
});

test('antigravity list excludes Claude and GPT while drawer preserves all windows', () => {
  assert.equal(isListQuotaFamilyExcluded('antigravity', 'Claude and GPT'), true);
  assert.equal(isListQuotaFamilyExcluded('antigravity', 'Claude and GPT models'), true);
  assert.equal(isListQuotaFamilyExcluded('antigravity', 'Claude and GPT-Next'), false);
  assert.equal(isListQuotaFamilyExcluded('antigravity', 'Gemini'), false);
  assert.equal(isListQuotaFamilyExcluded('antigravity', 'Gemini 4 Argon'), false);
  assert.equal(isListQuotaFamilyExcluded('claude', 'Claude and GPT'), false);

  const windows: QuotaWindow[] = [
    { id: 'ag_gemini_5h', label: 'Gemini models · 5小时限制 (5-Hour)', scope: 'group', period_hours: 5 },
    { id: 'ag_gemini_week', label: 'Gemini models · 每周限制 (Weekly)', scope: 'group', period_hours: 168 },
    { id: 'ag_claude_5h', label: 'Claude and GPT models · 5小时限制 (5-Hour)', scope: 'group', period_hours: 5 },
    { id: 'ag_claude_week', label: 'Claude and GPT models · 每周限制 (Weekly)', scope: 'group', period_hours: 168 },
    { id: 'ag_argon_week', label: 'Gemini 4 Argon · 每周限制 (Weekly)', scope: 'group', period_hours: 168 },
  ];
  const rec = quotaRecord('ag-1', windows, 'antigravity');
  const sections = buildCredentialSections([rec], [rec]);
  assert.equal(sections.length, 1);
  // In the list view: only Gemini and Gemini 4 Argon are present, Claude and GPT is excluded
  assert.deepEqual(quotaLinesOf(rec).map((line) => line.label), ['Gemini', 'Gemini 4 Argon']);

  // In the drawer: orderQuotaWindows preserves all windows including Claude and GPT
  const drawerWindows = orderQuotaWindows(windows);
  assert.equal(drawerWindows.length, 5);
  const drawerLabels = drawerWindows.map((w) => w.label);
  assert.equal(drawerLabels.some((l) => l.includes('Claude and GPT')), true);
});

test('isUnusedFullCodexFiveHourWindow distinguishes unstarted windows from started zero-percent cycles', () => {
  const observedAt = 1_794_583_624_338;
  const fiveHours = 5 * 3_600_000;
  const base: QuotaWindow = {
    id: 'five_hour',
    label: '5小时用量上限 (5-Hour)',
    kind: 'five_hour',
    scope: 'standard',
    used_percent: 0,
    remaining_percent: 100,
    reset_accuracy: 'exact',
  };

  // Unstarted: reset is ~5h out from observation (even with slight jitter or 5m elapsed on the page)
  assert.equal(
    isUnusedFullCodexFiveHourWindow('codex', { ...base, reset_at_ms: observedAt + fiveHours + 676 }, observedAt, observedAt + 5 * 60_000),
    true,
  );
  // Unstarted: reset_at_ms slightly below 5h due to whole-second truncation upstream
  assert.equal(
    isUnusedFullCodexFiveHourWindow('codex', { ...base, reset_at_ms: observedAt + fiveHours - 271 }, observedAt, observedAt),
    true,
  );
  // Unstarted: no reset timestamp reported at all
  assert.equal(
    isUnusedFullCodexFiveHourWindow('codex', base, observedAt, observedAt),
    true,
  );

  // Active cycle that started ~2h ago (e.g. warmup / small requests rounding to 0% used)
  assert.equal(
    isUnusedFullCodexFiveHourWindow('codex', { ...base, reset_at_ms: observedAt + 3 * 3_600_000 + 4 * 60_000 }, observedAt, observedAt),
    false,
  );
  // Active cycle observed 30s after starting with no local requests, evaluated 2h later
  assert.equal(
    isUnusedFullCodexFiveHourWindow(
      'codex',
      { ...base, reset_at_ms: observedAt + fiveHours - 30_000 },
      observedAt,
      observedAt + 2 * 3_600_000,
    ),
    false,
  );
  // Active cycle 2 minutes after warmup
  assert.equal(
    isUnusedFullCodexFiveHourWindow('codex', { ...base, reset_at_ms: observedAt + fiveHours - 124_000 }, observedAt, observedAt),
    false,
  );
  // Active cycle with recorded usage even inside the first minute
  assert.equal(
    isUnusedFullCodexFiveHourWindow('codex', {
      ...base,
      reset_at_ms: observedAt + fiveHours - 5_000,
      usage: { from_ms: observedAt - 5_000, to_ms: observedAt, requests: 1, priced_requests: 1, tokens: 100, cost_nanos: 100 },
    }, observedAt, observedAt),
    false,
  );
  // Stale reading past its recorded reset
  assert.equal(
    isUnusedFullCodexFiveHourWindow('codex', { ...base, reset_at_ms: observedAt + fiveHours }, observedAt, observedAt + fiveHours + 1_000),
    false,
  );
  // Positive usage, non-Codex provider, weekly or model-scoped windows
  assert.equal(isUnusedFullCodexFiveHourWindow('codex', { ...base, used_percent: 0.2, remaining_percent: 99.8 }, observedAt, observedAt), false);
  assert.equal(isUnusedFullCodexFiveHourWindow('claude', base, observedAt, observedAt), false);
  assert.equal(isUnusedFullCodexFiveHourWindow('codex', { ...base, id: 'weekly', kind: 'weekly' }, observedAt, observedAt), false);
  assert.equal(isUnusedFullCodexFiveHourWindow('codex', { ...base, scope: 'model', model: 'gpt-5' }, observedAt, observedAt), false);
});

test('detail window helpers and unknown-plan sentinel localize consistently in English and Chinese', () => {
  const en = makeT('en');
  const zh = makeT('zh');
  const ag: QuotaWindow = { id: 'ag_Gemini Models_5h', label: 'Gemini Models \u00b7 5小时限制 (5-Hour)', scope: 'group', period_hours: 5 };
  const sonnet: QuotaWindow = { id: 'seven_day_sonnet', label: 'Sonnet 每周用量', scope: 'model', model: 'claude-3-5-sonnet', period_hours: 168 };
  const oauthApps: QuotaWindow = { id: 'seven_day_oauth_apps', label: '第三方应用 每周用量', scope: 'standard', period_hours: 168 };
  const xai: QuotaWindow = { id: 'xai_credit_usage', label: '额度总使用率 (Credit Usage)', scope: 'standard', period_hours: 168 };

  assert.equal(quotaDetailWindowName(ag, en), '5-hour limit');
  assert.equal(quotaDetailWindowFullName(ag, en), 'Gemini Models 5-hour limit');
  assert.equal(quotaDetailWindowName(sonnet, en), 'Weekly Sonnet');
  assert.equal(quotaDetailWindowName(oauthApps, en), 'Weekly OAuth apps');
  assert.equal(quotaDetailWindowName(xai, en), 'Credit usage');
  assert.equal(quotaDetailWindowName(xai, zh), '额度用量');
  assert.equal(quotaReadingLabels([xai], en).get('xai_credit_usage'), 'Credit usage');

  assert.equal(quotaPlanLabel({ plan_label: '未知套餐' }, en), 'Unknown plan');
  assert.equal(quotaPlanLabel({ plan_label: '未知套餐' }, zh), '未知套餐');
  assert.equal(quotaPlanLabel({ plan_label: 'Pro' }, en), 'Pro');

  // Custom non-standard duration like an 8-hour Codex window renders "8h" / "8小时" rather than stale "5小时用量上限 (5-Hour)".
  const codex8h: QuotaWindow = { id: 'standard_primary', label: '5小时用量上限 (5-Hour)', kind: 'model_scoped', scope: 'standard', period_hours: 8 };
  assert.equal(quotaDetailWindowName(codex8h, en), '8h');
  assert.equal(quotaDetailWindowName(codex8h, zh), '8小时');
  const spark5h: QuotaWindow = { id: 'spark_5h', label: 'Spark 5小时', kind: 'model_scoped', scope: 'model', model: 'spark', period_hours: 5 };
  const spark7d: QuotaWindow = { id: 'spark_7d', label: 'Spark 每周', kind: 'model_scoped', scope: 'model', model: 'spark', period_hours: 168 };
  const sparkLabels = quotaReadingLabels([spark5h, spark7d], en);
  assert.equal(sparkLabels.get('spark_5h'), '5 hours Spark');
  assert.equal(sparkLabels.get('spark_7d'), 'Weekly Spark');

  // Warmup/compact model windows with unknown custom durations retain their duration-bearing label.
  const spark8h: QuotaWindow = { id: 'addl_spark_8h', label: 'Spark 8小时配额', scope: 'model' };
  const spark48h: QuotaWindow = { id: 'addl_spark_48h', label: 'Spark 48小时配额', scope: 'model' };
  assert.equal(quotaDetailWindowName(spark8h, en), 'Spark 8小时配额');
  assert.equal(quotaDetailWindowName(spark48h, en), 'Spark 48小时配额');
  assert.notEqual(quotaDetailWindowName(spark8h, en), quotaDetailWindowName(spark48h, en));

  // Explicitly custom noncanonical durations (like 4.5h) are not rounded into 5-hour limits,
  // short sub-hour custom durations keep 2 decimal places (0.05h),
  // and exact unrounded custom durations like 28860s (8.0167h) still display cleanly as "8h".
  const custom45h: QuotaWindow = { id: 'custom_4.5h', label: '4.5小时用量上限 (4.5h)', kind: 'custom', scope: 'standard', period_hours: 4.5 };
  assert.equal(quotaWindowKindOf(custom45h), 'custom');
  assert.equal(quotaDetailWindowName(custom45h, en), '4.5h');
  assert.equal(quotaDetailWindowName({ id: 'custom_short', label: '3m', kind: 'custom', scope: 'standard', period_hours: 0.05 }, en), '0.05h');
  assert.equal(quotaDetailWindowName({ id: 'custom_8h', label: '8小时用量上限 (8h)', kind: 'custom', scope: 'standard', period_hours: 28860 / 3600 }, en), '8h');

  // Same-group, same-period sibling allowances retain their discriminator in detail and full names.
  const agReq: QuotaWindow = { id: 'ag_req', label: 'Gemini Models · Requests', scope: 'group', period_hours: 5 };
  const agTok: QuotaWindow = { id: 'ag_tok', label: 'Gemini Models · Tokens', scope: 'group', period_hours: 5 };
  assert.equal(quotaDetailWindowName(agReq, en, [agReq, agTok]), '5-hour limit (Requests)');
  assert.equal(quotaDetailWindowFullName(agTok, en, [agReq, agTok]), 'Gemini Models 5-hour limit (Tokens)');
  assert.equal(quotaDetailWindowFullName(ag, en, [ag]), 'Gemini Models 5-hour limit');

  // Dashboard status detail distinguishes low-quota cooldowns and credits_available from stale or failed readings.
  const lowCooldown = buildCredentialQuotaBoard(
    [file({ auth_index: 'low-cooldown', name: 'low-cooldown.json' })],
    [quota({
      auth_index: 'low-cooldown',
      status: 'warning',
      windows: [{ id: 'five_hour', label: '5-Hour', kind: 'five_hour', scope: 'standard', remaining_percent: 10 }],
      model_cooldowns: [{ is_active: true, model: 'gpt-5', backoff_level: 1 }],
      recommendation: { status: 'warning', priority: 'low', action: 'none', reason: '配额余量偏低（不足 20%）' },
    })],
  ).rows[0];
  const lowCredits = buildCredentialQuotaBoard(
    [file({ auth_index: 'low-credits', name: 'low-credits.json' })],
    [quota({
      auth_index: 'low-credits',
      status: 'warning',
      windows: [{ id: 'five_hour', label: '5-Hour', kind: 'five_hour', scope: 'standard', remaining_percent: 10 }],
      model_cooldowns: [{ is_active: true, model: 'gpt-5', backoff_level: 1 }],
      recommendation: { status: 'credits_available', priority: 'medium', action: 'redeem_credit', reason: '配额余量低于 20%' },
    })],
  ).rows[0];
  const staleWarning = buildCredentialQuotaBoard(
    [file({ auth_index: 'stale-warn', name: 'stale-warn.json' })],
    [quota({
      auth_index: 'stale-warn',
      status: 'stale',
      windows: [{ id: 'five_hour', label: '5-Hour', kind: 'five_hour', scope: 'standard', remaining_percent: 10 }],
      recommendation: { status: 'warning', priority: 'low', action: 'refresh', reason: '已过期' },
    })],
  ).rows[0];
  const errorReading = buildCredentialQuotaBoard(
    [file({ auth_index: 'error-warn', name: 'error-warn.json' })],
    [quota({
      auth_index: 'error-warn',
      status: 'error',
      windows: [],
      recommendation: { status: 'warning', priority: 'high', action: 'refresh', reason: '读取失败' },
    })],
  ).rows[0];
  assert.equal(resolveCredentialQuotaStatusDetail(lowCooldown, en), 'Quota is running low');
  assert.equal(resolveCredentialQuotaStatusDetail(lowCredits, en), 'Quota is running low');
  assert.equal(resolveCredentialQuotaStatusDetail(staleWarning, en), 'This reading is past its own window reset; refresh for the current quota');
  assert.equal(resolveCredentialQuotaStatusDetail(errorReading, en), 'The reading could not be fetched');
});

test('WorkBuddy displays the breakdown but uses the binding balance for status, Dashboard, and sorting', () => {
  const wb = file({ type: 'workbuddy', provider: 'workbuddy' });
  const other = file({ name: 'other.json', auth_index: 'other', type: 'workbuddy', provider: 'workbuddy' });
  const total: QuotaWindow = { id: 'total', scope: 'group', label: 'WorkBuddy \u00b7 Total credits', remaining_percent: 100 / 773 * 100 };
  const base: QuotaWindow = { id: 'base', scope: 'group', label: 'WorkBuddy \u00b7 Credits', remaining_percent: 0, is_display_only: true };
  const extra: QuotaWindow = { id: 'extra', scope: 'group', label: 'WorkBuddy \u00b7 Extra credits', remaining_percent: 100 / 273 * 100, is_display_only: true };
  const reading = quota({ type: 'workbuddy', provider: 'workbuddy', status: 'warning', windows: [base, total, extra] });
  const otherReading = quota({ ...reading, auth_index: 'other', windows: [{ ...total, remaining_percent: 8 }] });
  const board = buildCredentialQuotaBoard([wb], [reading]);
  assert.equal(board.blockedCount, 0);
  assert.equal(board.rows[0].state, 'low');
  assert.equal(board.rows[0].bindingWindow?.id, total.id);
  assert.equal(board.rows[0].remainingPercent, 13);
  assert.equal(evaluateQuotaWindows(reading).isAllExhausted, false);

  const { records } = buildOAuthWorkspaceProjection([wb, other], [reading, otherReading], []);
  assert.equal(records[0].quotaCondition, 'warning');
  assert.equal(credentialStatusOf(records[0], false, false).labelKey, 'quota.status_normal');
  assert.deepEqual(quotaLinesOf(records[0]).flatMap((line) => line.cells).map(({ window }) => window.id).sort(), ['base', 'extra', 'total']);
  assert.equal(sortByQuotaColumn(records, 'asc')[0].authIndex, 'other');
  const spent: QuotaItem = { ...reading, status: 'exhausted', windows: [base, { ...total, remaining_percent: 0 }, { ...extra, remaining_percent: 0 }] };
  assert.equal(buildCredentialQuotaBoard([wb], [spent]).blockedCount, 1);
  const [unread] = buildOAuthWorkspaceProjection([wb], [{ ...reading, status: 'idle', windows: [base, extra] }], []).records;
  assert.equal(unread.quotaCondition, 'unobserved');
});

test('workspaceProviderOptions uses PRIMARY_CREDENTIAL_PROVIDERS including copilot and projects Copilot credentials cleanly', () => {
  assert.deepEqual(workspaceProviderOptions([], []), [...PRIMARY_CREDENTIAL_PROVIDERS]);
  assert.ok(PRIMARY_CREDENTIAL_PROVIDERS.includes('copilot'));
  assert.equal(providerDisplayName('copilot'), 'GitHub Copilot');
  assert.equal(resolveAuthorizationProviderId('copilot', []), 'copilot');
  assert.equal(
    legacyOAuthManagementRedirect('/oauth', new URLSearchParams('provider=copilot')),
    '/oauth-management?provider=copilot&action=connect&connect_provider=copilot',
  );

  const projection = buildOAuthWorkspaceProjection(
    [file({ name: 'copilot-work.json', auth_index: 'idx-copilot', type: 'copilot', provider: 'copilot', email: 'dev@example.test' })],
    [],
    choices,
  );
  assert.equal(projection.records.length, 1);
  assert.equal(projection.records[0].displayProvider, 'copilot');
  assert.equal(providerDisplayName(projection.records[0].displayProvider), 'GitHub Copilot');
  assert.equal(projection.records[0].authorizationProviderId, 'copilot');

  assert.ok(PRIMARY_CREDENTIAL_PROVIDERS.includes('google-ultra'));
  assert.equal(providerDisplayName('google-ultra'), 'Google AI Ultra');
  assert.equal(resolveAuthorizationProviderId('google-ultra', []), 'google-ultra');
  assert.equal(
    legacyOAuthManagementRedirect('/oauth', new URLSearchParams('provider=google-ai-ultra')),
    '/oauth-management?provider=google-ultra&action=connect&connect_provider=google-ultra',
  );
  const ultraProjection = buildOAuthWorkspaceProjection(
    [file({ name: 'google-ultra-main.json', auth_index: 'idx-ultra', type: 'google-ultra', provider: 'google-ultra', email: 'ultra@example.test' })],
    [],
    choices,
  );
  assert.equal(ultraProjection.records[0].displayProvider, 'google-ultra');
  assert.equal(providerDisplayName(ultraProjection.records[0].displayProvider), 'Google AI Ultra');
  assert.equal(ultraProjection.records[0].authorizationProviderId, 'google-ultra');
});

test('Claude reset grants ordering, totals, error formatting, and workspace observation detection', () => {
  const nowMS = 1_750_000_000_000;
  const grants = [
    { id: 'grant-undated-b', label: 'Bonus B', resets_total: 1, resets_left: 1 },
    { id: 'grant-expired', label: 'Expired', resets_total: 2, resets_left: 1, ends_at_ms: nowMS - 1_000 },
    { id: 'grant-at-now', label: 'Ended', resets_total: 2, resets_left: 1, ends_at_ms: nowMS },
    { id: 'grant-later', label: 'Monthly', resets_total: 3, resets_left: 2, ends_at_ms: 2_000_000_000_000 },
    { id: 'grant-spent', label: 'Spent', resets_total: 2, resets_left: 0, ends_at_ms: 1_900_000_000_000 },
    { id: 'grant-soonest', label: 'Weekly', resets_total: 2, resets_left: 1, ends_at_ms: 1_800_000_000_000 },
    { id: 'grant-undated-a', label: 'Bonus A', resets_total: 1, resets_left: 1 },
  ];
  const ordered = orderClaudeResetGrants(grants, nowMS);
  assert.deepEqual(ordered.map((grant) => grant.id), ['grant-soonest', 'grant-later', 'grant-undated-a', 'grant-undated-b']);
  assert.equal(claudeResetGrantTotalLeft(grants, nowMS), 5);
  assert.equal(claudeResetGrantTotalLeft([{ id: 'expired', resets_total: 1, resets_left: 1, ends_at_ms: nowMS - 1 }], nowMS), 0);
  assert.equal(claudeResetGrantTotalLeft([{ id: 'spent', resets_total: 1, resets_left: 0 }], nowMS), 0);

  const en = makeT('en');
  assert.equal(formatResetReadError('rate_limited', en), 'Upstream rate limited; reset info will retry shortly');
  assert.equal(formatResetReadError('auth_error', en), 'Authorization failed while reading reset info');
  assert.equal(formatResetReadError('upstream_error', en), 'Could not load reset info from upstream');
  assert.equal(formatResetReadError('invalid_payload', en), 'Upstream returned an unexpected reset info payload');
  assert.equal(formatResetReadError('HTTP 403', en), 'Could not load reset info (HTTP 403)');
  assert.equal(formatResetReadError('   ', en), null);

  // Claude credentials carrying reset grants or a reset-grants error count as observed without enabling Codex redemption.
  const claudeFile = file({ name: 'claude-pro.json', auth_index: 'idx-claude', type: 'claude', provider: 'claude' });
  const withoutGrants = buildOAuthWorkspaceProjection(
    [claudeFile],
    [quota({ auth_index: 'idx-claude', provider: 'claude', status: 'unpublished', windows: [] })],
    choices,
  );
  assert.equal(withoutGrants.records[0].isQuotaObserved, false);

  const withGrants = buildOAuthWorkspaceProjection(
    [claudeFile],
    [quota({
      auth_index: 'idx-claude',
      provider: 'claude',
      status: 'unpublished',
      windows: [],
      reset_grants: [{ id: 'g-1', label: 'Weekly', resets_total: 2, resets_left: 2 }],
    })],
    choices,
  );
  assert.equal(withGrants.records[0].isQuotaObserved, true);
  assert.equal(withGrants.records[0].canRedeemCredit, false);

  const withError = buildOAuthWorkspaceProjection(
    [claudeFile],
    [quota({
      auth_index: 'idx-claude',
      provider: 'claude',
      status: 'unpublished',
      windows: [],
      reset_grants_error: 'rate_limited',
    })],
    choices,
  );
  assert.equal(withError.records[0].isQuotaObserved, true);
});

test('quota auto-pause policy helpers and credentialStatusOf distinction', () => {
  assert.equal(parseQuotaAutoPause(null), undefined);
  assert.equal(parseQuotaAutoPause({ five_hour_max_used_percent: 0 }), undefined);
  assert.equal(parseQuotaAutoPause({ weekly_max_used_percent: 101 }), undefined);
  assert.equal(parseQuotaAutoPause({ monthly_max_used_percent: 0 }), undefined);
  assert.equal(parseQuotaAutoPause({ monthly_max_used_percent: 101 }), undefined);
  assert.equal(isActiveAutoPausePercent(100), false);
  assert.equal(isActiveAutoPausePercent(99), true);
  assert.equal(isActiveAutoPausePercent(1), true);
  assert.equal(isActiveAutoPausePercent(null), false);
  // The console states thresholds as remaining quota over the stored used-percent contract.
  assert.equal(autoPauseRemainingThreshold(90), 10);
  assert.equal(autoPauseRemainingThreshold(100), null);
  assert.equal(autoPauseRemainingThreshold(null), null);
  assert.equal(autoPauseUsedThreshold(10), 90);
  assert.equal(autoPauseUsedThreshold(null), null);

  const parsed = parseQuotaAutoPause({
    five_hour_max_used_percent: 90,
    weekly_max_used_percent: null,
    monthly_max_used_percent: 99,
    overrides: {
      'idx-1': { mode: 'custom', five_hour_max_used_percent: 80, monthly_max_used_percent: 95 },
      'idx-2': { mode: 'off' },
      'idx-3': { mode: 'inherit' },
    },
  });
  assert.deepEqual(parsed, {
    five_hour_max_used_percent: 90,
    weekly_max_used_percent: null,
    monthly_max_used_percent: 99,
    overrides: {
      'idx-1': { mode: 'custom', five_hour_max_used_percent: 80, weekly_max_used_percent: null, monthly_max_used_percent: 95 },
      'idx-2': { mode: 'off' },
    },
  });

  assert.deepEqual(getAutoPauseOverride(parsed!, 'idx-1'), {
    mode: 'custom',
    five_hour_max_used_percent: 80,
    weekly_max_used_percent: null,
    monthly_max_used_percent: 95,
  });
  assert.equal(
    autoPauseOverridesEqual(
      { mode: 'custom', five_hour_max_used_percent: 80, weekly_max_used_percent: null, monthly_max_used_percent: 90 },
      { mode: 'custom', five_hour_max_used_percent: 80, weekly_max_used_percent: null, monthly_max_used_percent: 85 },
    ),
    false,
  );
  assert.equal(
    autoPauseOverridesEqual(
      { mode: 'custom', five_hour_max_used_percent: 80, weekly_max_used_percent: null, monthly_max_used_percent: 90 },
      { mode: 'custom', five_hour_max_used_percent: 80, weekly_max_used_percent: null, monthly_max_used_percent: 90 },
    ),
    true,
  );
  const cleared = withAutoPauseOverride(parsed!, 'idx-1', { mode: 'inherit' });
  assert.equal(cleared.overrides?.['idx-1'], undefined);
  assert.deepEqual(DEFAULT_QUOTA_AUTO_PAUSE, {
    five_hour_max_used_percent: null,
    weekly_max_used_percent: null,
    monthly_max_used_percent: null,
  });

  const en = makeT('en');
  const nowMS = 1_750_000_000_000;
  const autoPausedProjection = buildOAuthWorkspaceProjection(
    [
      file({ name: 'codex-paused.json', auth_index: 'idx-paused', type: 'codex', provider: 'codex', disabled: true }),
      file({ name: 'codex-manual.json', auth_index: 'idx-manual', type: 'codex', provider: 'codex', disabled: true }),
    ],
    [
      quota({
        auth_index: 'idx-paused',
        disabled: true,
        auto_pause: {
          is_active: true,
          reason_window: 'five_hour',
          used_percent: 92,
          threshold_percent: 90,
          paused_at_ms: nowMS - 60_000,
          reset_at_ms: nowMS + 3_540_000,
          recover_at_ms: nowMS + 3_600_000,
        },
      }),
      quota({ auth_index: 'idx-manual', disabled: true }),
    ],
    choices,
  );
  const pausedStatus = credentialStatusOf(autoPausedProjection.records[0], true, false);
  const manualStatus = credentialStatusOf(autoPausedProjection.records[1], true, false);
  assert.equal(pausedStatus.tone, 'warn');
  assert.equal(pausedStatus.labelKey, 'auto_pause.status_paused');
  assert.equal(manualStatus.tone, 'neutral');
  assert.equal(manualStatus.labelKey, 'af.disabled');
  assert.match(describeAutoPause(autoPausedProjection.records[0].quota!.auto_pause!, nowMS, en), /8% remaining \(threshold 10%\)/);
  assert.match(
    describeAutoPause({
      is_active: true,
      reason_window: 'monthly',
      used_percent: 100,
      threshold_percent: 99,
      paused_at_ms: nowMS - 60_000,
      reset_at_ms: nowMS + 16 * 86_400_000,
      recover_at_ms: nowMS + 16 * 86_400_000 + 60_000,
    }, nowMS, en),
    /Monthly limit at 0% remaining \(threshold 1%\)/,
  );
  assert.equal(describeAutoPauseRules(90, 100, 99, en), '5-hour pauses at 10% remaining, weekly off, monthly pauses at 1% remaining');
});

test('independent pool policy prevents Antigravity partial exhaustion from blocking credential and supports policy adjustments', () => {
  const en = makeT('en');
  const agWindows: QuotaWindow[] = [
    { id: 'ag_claude_5h', label: 'Claude and GPT models · 5小时限制 (5-Hour)', scope: 'group', period_hours: 5, remaining_percent: 0 },
    { id: 'ag_claude_7d', label: 'Claude and GPT models · 每周限制 (Weekly)', scope: 'group', period_hours: 168, remaining_percent: 50 },
    { id: 'ag_gem_5h', label: 'Gemini Models · 5小时限制 (5-Hour)', scope: 'group', period_hours: 5, remaining_percent: 26 },
    { id: 'ag_gem_7d', label: 'Gemini Models · 每周限制 (Weekly)', scope: 'group', period_hours: 168, remaining_percent: 82 },
  ];

  const evalPartial = evaluateQuotaWindows({ provider: 'antigravity', type: 'antigravity', windows: agWindows });
  assert.equal(evalPartial.isAllExhausted, false);
  assert.equal(evalPartial.isPartiallyExhausted, true);
  assert.deepEqual(evalPartial.exhaustedPools, ['Claude and GPT models']);
  assert.equal(evalPartial.availableMinRemaining, 26);

  // Removing Antigravity from the policy list reverts it to all_required; adding a new provider enables it.
  const reverted = evaluateQuotaWindows({ provider: 'antigravity', type: 'antigravity', windows: agWindows }, []);
  assert.equal(reverted.isAllExhausted, true);
  assert.equal(reverted.isPartiallyExhausted, false);
  const customAdded = evaluateQuotaWindows(
    { provider: 'custom-provider', type: 'custom-provider', windows: agWindows },
    [...QUOTA_EVALUATION_POLICIES, { provider: 'custom-provider', mode: 'independent_pools', poolOf: groupScopeQuotaPool }],
  );
  assert.equal(customAdded.isPartiallyExhausted, true);
  assert.deepEqual(customAdded.exhaustedPools, ['Claude and GPT models']);

  // OAuth workspace projection & status: partial exhaustion leaves the state Normal (its notice says it), outside attention/exhausted filters.
  const partialQuota = quota({
    auth_index: 'ag-partial',
    name: 'student-pro.json',
    type: 'antigravity',
    provider: 'antigravity',
    status: 'warning',
    exhausted_pools: ['Claude and GPT models'],
    windows: agWindows,
    model_cooldowns: [{ is_active: true, model: 'claude-opus-5-5-high', backoff_level: 1 }],
  });
  const agFile = file({ name: 'student-pro.json', auth_index: 'ag-partial', type: 'antigravity', provider: 'antigravity' });
  const projection = buildOAuthWorkspaceProjection([agFile], [partialQuota], choices);
  const record = projection.records[0]!;
  assert.equal(record.quotaCondition, 'warning');
  assert.equal(record.isQuotaAttention, false);
  assert.equal(healthBucketOf(record), 'healthy');
  assert.equal(matchesQuotaFilter(record, 'exhausted'), false);
  assert.deepEqual(credentialStatusOf(record, false, false), {
    tone: 'success',
    labelKey: 'quota.status_normal',
    canRefreshFix: false,
    needsReauth: false,
  });
  assert.deepEqual(quotaExhaustedPoolsOf({ provider: 'antigravity', windows: agWindows }), ['Claude and GPT models']);

  // Dashboard board skips the exhausted pool even when it appears first in windows, and stays Serving.
  const board = buildCredentialQuotaBoard([agFile], [partialQuota]);
  assert.equal(board.servingCount, 1);
  assert.equal(board.blockedCount, 0);
  assert.equal(board.rows[0]!.slots[0]?.id, 'ag_gem_5h');
  assert.equal(board.rows[0]!.slots[1]?.id, 'ag_gem_7d');
  assert.equal(board.rows[0]!.state, 'model-cooldown');

  const cleanPartialQuota = quota({
    auth_index: 'ag-clean',
    name: 'turkey-ultra.json',
    type: 'antigravity',
    provider: 'antigravity',
    status: 'warning',
    exhausted_pools: ['Claude and GPT models'],
    windows: [
      ...agWindows.slice(0, 2),
      { id: 'ag_gem_5h', label: 'Gemini Models · 5小时限制 (5-Hour)', scope: 'group', period_hours: 5, remaining_percent: 100 },
      { id: 'ag_gem_7d', label: 'Gemini Models · 每周限制 (Weekly)', scope: 'group', period_hours: 168, remaining_percent: 100 },
    ],
    recommendation: { status: 'warning', priority: 'low', action: 'none', reason: '部分模型组配额已耗尽' },
  });
  const cleanBoard = buildCredentialQuotaBoard(
    [file({ name: 'turkey-ultra.json', auth_index: 'ag-clean', type: 'antigravity', provider: 'antigravity' })],
    [cleanPartialQuota],
  );
  assert.equal(cleanBoard.servingCount, 1);
  assert.equal(cleanBoard.blockedCount, 0);
  assert.equal(cleanBoard.rows[0]!.state, 'healthy');
  assert.match(resolveCredentialQuotaStatusDetail(cleanBoard.rows[0]!, en) ?? '', /Claude and GPT models/);

  // Stale cached payloads marked exhausted still fall back to partial exhaustion on the frontend when another pool remains available,
  // while fully exhausted Antigravity payloads report empty quotaExhaustedPoolsOf and stay exhausted.
  const staleExhaustedPartial = quota({
    auth_index: 'ag-stale-partial',
    name: 'stale.json',
    type: 'antigravity',
    provider: 'antigravity',
    status: 'exhausted',
    quota_exceeded: true,
    windows: agWindows,
  });
  const staleProjection = buildOAuthWorkspaceProjection([file({ name: 'stale.json', auth_index: 'ag-stale-partial', type: 'antigravity', provider: 'antigravity' })], [staleExhaustedPartial], choices);
  assert.equal(staleProjection.records[0]!.quotaCondition, 'warning');
  assert.deepEqual(credentialStatusOf(staleProjection.records[0]!, false, false), {
    tone: 'success',
    labelKey: 'quota.status_normal',
    canRefreshFix: false,
    needsReauth: false,
  });

  const allExhaustedAg = quota({
    auth_index: 'ag-all-spent',
    name: 'spent.json',
    type: 'antigravity',
    provider: 'antigravity',
    status: 'exhausted',
    quota_exceeded: true,
    windows: agWindows.map((w) => ({ ...w, remaining_percent: 0 })),
  });
  assert.deepEqual(quotaExhaustedPoolsOf(allExhaustedAg), []);

  // An exhausted pool paired with an unreadable peer pool does not count as all-exhausted.
  const unreadablePeerEval = evaluateQuotaWindows({
    provider: 'antigravity',
    type: 'antigravity',
    windows: [
      { id: 'ag_gem_5h', label: 'Gemini Models · 5小时限制 (5-Hour)', scope: 'group', remaining_percent: 0 },
      { id: 'ag_claude_5h', label: 'Claude and GPT models · 5小时限制 (5-Hour)', scope: 'group' },
    ],
  });
  assert.equal(unreadablePeerEval.isAllExhausted, false);
  assert.equal(unreadablePeerEval.isPartiallyExhausted, true);
  assert.deepEqual(unreadablePeerEval.exhaustedPools, ['Gemini Models']);
  assert.equal(unreadablePeerEval.hasCapacity, false);

  // Dashboard board skips both exhausted and unreadable pools in favor of a readable available pool.
  const mixedThreePoolsQuota = quota({
    auth_index: 'ag-three-pools',
    name: 'three-pools.json',
    type: 'antigravity',
    provider: 'antigravity',
    status: 'warning',
    windows: [
      { id: 'ag_a_5h', label: 'Pool A · 5小时限制 (5-Hour)', scope: 'group', period_hours: 5, remaining_percent: 0 },
      { id: 'ag_b_5h', label: 'Pool B · 5小时限制 (5-Hour)', scope: 'group', period_hours: 5 },
      { id: 'ag_c_5h', label: 'Pool C · 5小时限制 (5-Hour)', scope: 'group', period_hours: 5, remaining_percent: 80 },
    ],
  });
  const threePoolBoard = buildCredentialQuotaBoard(
    [file({ name: 'three-pools.json', auth_index: 'ag-three-pools', type: 'antigravity', provider: 'antigravity' })],
    [mixedThreePoolsQuota],
  );
  assert.equal(threePoolBoard.rows[0]!.slots[0]?.id, 'ag_c_5h');
  assert.equal(threePoolBoard.rows[0]!.remainingPercent, 80);
  assert.equal(threePoolBoard.rows[0]!.state, 'healthy');

  // Exhausted independent-pool recovery takes the earliest pool recovery across groups
  // (while taking the latest exhausted-window reset within each pool).
  const nowMS = 1_750_000_000_000;
  const oneHourLater = nowMS + 3_600_000;
  const fiveHoursLater = nowMS + 5 * 3_600_000;
  const sevenDaysLater = nowMS + 7 * 24 * 3_600_000;
  const allExhaustedRecoveryBoard = buildCredentialQuotaBoard(
    [file({ name: 'all-spent-recovery.json', auth_index: 'ag-all-rec', type: 'antigravity', provider: 'antigravity' })],
    [quota({
      auth_index: 'ag-all-rec',
      name: 'all-spent-recovery.json',
      type: 'antigravity',
      provider: 'antigravity',
      status: 'exhausted',
      quota_exceeded: true,
      windows: [
        { id: 'ag_claude_5h', label: 'Claude and GPT models · 5小时限制 (5-Hour)', scope: 'group', period_hours: 5, remaining_percent: 0, reset_at_ms: fiveHoursLater },
        { id: 'ag_claude_7d', label: 'Claude and GPT models · 每周限制 (Weekly)', scope: 'group', period_hours: 168, remaining_percent: 0, reset_at_ms: sevenDaysLater },
        { id: 'ag_gem_5h', label: 'Gemini Models · 5小时限制 (5-Hour)', scope: 'group', period_hours: 5, remaining_percent: 0, reset_at_ms: oneHourLater },
        { id: 'ag_gem_7d', label: 'Gemini Models · 每周限制 (Weekly)', scope: 'group', period_hours: 168, remaining_percent: 40, reset_at_ms: sevenDaysLater },
      ],
    })],
  );
  assert.equal(allExhaustedRecoveryBoard.rows[0]!.state, 'exhausted');
  assert.equal(allExhaustedRecoveryBoard.rows[0]!.recoverAtMS, oneHourLater);

  const partialUnknownPeer = quota({
    auth_index: 'ag-unknown-peer',
    name: 'unknown-peer.json',
    type: 'antigravity',
    provider: 'antigravity',
    status: 'warning',
    windows: [
      { id: 'ag_claude_5h', label: 'Claude and GPT models · 5小时限制 (5-Hour)', scope: 'group', remaining_percent: 0 },
      { id: 'ag_gem_5h', label: 'Gemini Models · 5小时限制 (5-Hour)', scope: 'group', remaining_percent: 100 },
      { id: 'ag_gem_7d', label: 'Gemini Models · 每周限制 (Weekly)', scope: 'group' },
    ],
  });
  assert.deepEqual(quotaPartialExhaustionOf(partialUnknownPeer), {
    exhaustedPools: ['Claude and GPT models'],
    hasKnownAvailable: false,
  });
  const unknownPeerBoard = buildCredentialQuotaBoard(
    [file({ name: 'unknown-peer.json', auth_index: 'ag-unknown-peer', type: 'antigravity', provider: 'antigravity' })],
    [partialUnknownPeer],
  );
  assert.match(resolveCredentialQuotaStatusDetail(unknownPeerBoard.rows[0]!, en) ?? '', /unknown/i);
});

test('resolveOAuthSkeletonLayout honors URL override, cached preference, and default list layout', () => {
  assert.equal(resolveOAuthSkeletonLayout(undefined, ''), 'list');
  assert.equal(resolveOAuthSkeletonLayout({}, ''), 'list');
  assert.equal(
    resolveOAuthSkeletonLayout({ [OAUTH_MANAGEMENT_VIEW_PREFERENCE]: { layout: 'cards' } }, ''),
    'cards',
  );
  assert.equal(
    resolveOAuthSkeletonLayout({ [OAUTH_MANAGEMENT_VIEW_PREFERENCE]: { layout: 'cards' } }, '?layout=list'),
    'list',
  );
  assert.equal(
    resolveOAuthSkeletonLayout({ [OAUTH_MANAGEMENT_VIEW_PREFERENCE]: { layout: 'list' } }, '?layout=cards'),
    'cards',
  );
  assert.equal(
    resolveOAuthSkeletonLayout({ [OAUTH_MANAGEMENT_VIEW_PREFERENCE]: { layout: 'invalid' } }, '?layout=bogus'),
    'list',
  );
});

test('Google AI Ultra pooled monthly window uses all_required policy and renders localized monthly labels', () => {
  const monthlyWindow: QuotaWindow = {
    id: 'monthly',
    label: 'Monthly allowance',
    kind: 'monthly',
    scope: 'standard',
    remaining_percent: 82.4,
    used_percent: 17.6,
  };

  // Canonical and legacy aliases resolve to all_required (one shared account-level monthly pool).
  for (const alias of ['google-ultra', 'google_ultra', 'google-ai-ultra']) {
    const evaluated = evaluateQuotaWindows({ provider: alias, type: alias, windows: [monthlyWindow] });
    assert.equal(evaluated.policy.mode, 'all_required', alias);
    assert.equal(evaluated.isAllExhausted, false, alias);
    assert.equal(evaluated.isPartiallyExhausted, false, alias);
    assert.equal(evaluated.availableMinRemaining, 82.4, alias);
  }

  const exhausted = evaluateQuotaWindows({
    provider: 'google-ultra',
    type: 'google-ultra',
    windows: [{ ...monthlyWindow, remaining_percent: 0, used_percent: 100 }],
  });
  assert.equal(exhausted.isAllExhausted, true);

  const placed = packQuotaLines(quotaLinesOf(quotaRecord('ultra', [monthlyWindow], 'google-ultra')));
  assert.deepEqual(
    placed.map(({ cell }) => `${cell.window.id}:${cell.spans ? 'span' : cell.slot}`),
    ['monthly:span'],
  );
  assert.equal(quotaReadingName(placed[0]!.line, placed[0]!.cell, makeT('en')), 'Monthly');
  assert.equal(quotaReadingName(placed[0]!.line, placed[0]!.cell, makeT('zh')), '每月');
  assert.equal(quotaDetailWindowName(monthlyWindow, makeT('en')), 'Monthly limit');
  assert.equal(quotaDetailWindowName(monthlyWindow, makeT('zh')), '每月限额');

  // Stored legacy per-model group readings keep independent_pools until refreshed.
  const sep = QUOTA_GROUP_LABEL_SEPARATOR;
  const legacyEvaluated = evaluateQuotaWindows({
    provider: 'google-ultra',
    type: 'google-ultra',
    windows: [
      { id: 'google_ultra_gemini-4-hydrogen_tokens', label: `gemini-4-hydrogen${sep}TOKENS`, scope: 'group', remaining_percent: 0, used_percent: 100 },
      { id: 'google_ultra_gemini-4-neon_tokens', label: `gemini-4-neon${sep}TOKENS`, scope: 'group', remaining_percent: 75, used_percent: 25 },
    ],
  });
  assert.equal(legacyEvaluated.policy.mode, 'independent_pools');
  assert.equal(legacyEvaluated.isPartiallyExhausted, true);
});

test('unperiodized group buckets localize TOKENS/REQUESTS names and pack two per row', () => {
  const sep = QUOTA_GROUP_LABEL_SEPARATOR;
  const groupWindows: QuotaWindow[] = [
    { id: 'grp_a_tokens', label: `gemini-4-hydrogen${sep}TOKENS`, scope: 'group', model: 'gemini-4-hydrogen', remaining_percent: 0, used_percent: 100 },
    { id: 'grp_a_requests', label: `gemini-4-hydrogen${sep}REQUESTS`, scope: 'group', model: 'gemini-4-hydrogen', remaining_percent: 80, used_percent: 20 },
    { id: 'grp_b_tokens', label: `gemini-4-neon${sep}TOKENS`, scope: 'group', model: 'gemini-4-neon', remaining_percent: 62, used_percent: 38 },
    { id: 'grp_c_tokens', label: `gemini-4-carbon${sep}TOKENS`, scope: 'group', model: 'gemini-4-carbon', remaining_percent: 91, used_percent: 9 },
  ];

  const placed = packQuotaLines(quotaLinesOf(quotaRecord('group', groupWindows, 'antigravity')));
  assert.deepEqual(
    placed.map(({ cell }) => `${cell.window.id}:${cell.spans ? 'span' : cell.slot}`),
    [
      'grp_a_tokens:short',
      'grp_a_requests:long',
      'grp_b_tokens:short',
      'grp_c_tokens:long',
    ],
  );
  assert.deepEqual(
    placed.map(({ line, cell }) => quotaReadingName(line, cell, makeT('en'))),
    [
      'gemini-4-hydrogen (Tokens)',
      'gemini-4-hydrogen (Requests)',
      'gemini-4-neon (Tokens)',
      'gemini-4-carbon (Tokens)',
    ],
  );
  assert.deepEqual(
    placed.map(({ line, cell }) => quotaReadingName(line, cell, makeT('zh'))),
    [
      'gemini-4-hydrogen（Token）',
      'gemini-4-hydrogen（请求数）',
      'gemini-4-neon（Token）',
      'gemini-4-carbon（Token）',
    ],
  );
  assert.equal(quotaDetailWindowName(groupWindows[0]!, makeT('en'), groupWindows.slice(0, 2)), 'Tokens');
  assert.equal(quotaDetailWindowName(groupWindows[1]!, makeT('en'), groupWindows.slice(0, 2)), 'Requests');
  assert.equal(quotaDetailWindowName(groupWindows[1]!, makeT('zh'), groupWindows.slice(0, 2)), '请求数');
  assert.equal(quotaDetailWindowFullName(groupWindows[0]!, makeT('en'), groupWindows.slice(0, 2)), 'gemini-4-hydrogen Tokens');
});

test('OAuth view preference parses, patches, and resolves saved provider availability cleanly', () => {
  assert.deepEqual(parseOAuthManagementView({ pageSize: 24 }), {
    ...DEFAULT_OAUTH_MANAGEMENT_VIEW,
    pageSize: 24,
  });
  assert.equal(parseOAuthManagementView({ provider: ' CODEX ' })?.provider, 'codex');
  assert.equal(parseOAuthManagementView({ provider: 'zcode-bigmodel' })?.provider, 'zcode-bigmodel');
  assert.equal(parseOAuthManagementView({ provider: '   ' })?.provider, 'all');
  assert.equal(parseOAuthManagementView({ provider: 42 })?.provider, 'all');

  // Patching one view dimension keeps unrelated saved dimensions intact (no deep-link bleed).
  const saved = { ...DEFAULT_OAUTH_MANAGEMENT_VIEW, provider: 'codex', pageSize: 24 as const, status: 'enabled' as const };
  assert.deepEqual(applyOAuthManagementViewChanges(saved, { layout: 'cards' }), {
    ...saved,
    layout: 'cards',
  });
  assert.deepEqual(
    applyOAuthManagementViewChanges(saved, { q: null, status: null, quota: null, sort: null, health: null, page: null }),
    { ...saved, status: 'all' },
  );
  assert.equal(applyOAuthManagementViewChanges(saved, { provider: 'all' }).provider, 'all');
  assert.equal(applyOAuthManagementViewChanges(saved, { provider: null }).provider, 'all');
  assert.equal(applyOAuthManagementViewChanges(saved, { provider: 'ANTIGRAVITY' }).provider, 'antigravity');

  const claudeFile = file({ name: 'claude.json', type: 'claude', provider: 'claude' });
  const portalFile = file({ name: 'zcode.json', type: 'zcode', provider: 'zcode', oauth_provider: 'zcode-bigmodel' });
  const unknownFile = file({ name: 'mystery.json', type: '', provider: '' });

  // Explicit URL override always wins, even when the provider currently has no credentials.
  assert.equal(
    resolveOAuthWorkspaceProvider('xai', { hasUrlProvider: true, availableProviders: ['claude'], files: [claudeFile] }),
    'xai',
  );
  // Restored preference waits until auth files have loaded before evaluating availability.
  assert.equal(
    resolveOAuthWorkspaceProvider('codex', { hasUrlProvider: false, availableProviders: [] }),
    'codex',
  );
  // Available saved provider is restored; unavailable saved provider falls back to "all".
  assert.equal(
    resolveOAuthWorkspaceProvider('claude', { hasUrlProvider: false, availableProviders: ['claude'], files: [claudeFile] }),
    'claude',
  );
  assert.equal(
    resolveOAuthWorkspaceProvider('xai', { hasUrlProvider: false, availableProviders: ['claude'], files: [claudeFile], isPluginsPending: true, isQuotaPending: true }),
    'all',
  );
  // Multi-portal plugin provider waits for pluginsQuery when a credential carries that oauth_provider.
  assert.equal(
    resolveOAuthWorkspaceProvider('zcode-bigmodel', { hasUrlProvider: false, availableProviders: ['zcode'], files: [portalFile], isPluginsPending: true }),
    'zcode-bigmodel',
  );
  assert.equal(
    resolveOAuthWorkspaceProvider('zcode-bigmodel', { hasUrlProvider: false, availableProviders: ['zcode'], files: [portalFile], isPluginsPending: false }),
    'all',
  );
  // Unknown-family credential waits for quotaQuery before falling back.
  assert.equal(
    resolveOAuthWorkspaceProvider('codex', { hasUrlProvider: false, availableProviders: ['unknown'], files: [unknownFile], isQuotaPending: true }),
    'codex',
  );
  assert.equal(
    resolveOAuthWorkspaceProvider('codex', { hasUrlProvider: false, availableProviders: ['unknown'], files: [unknownFile], isQuotaPending: false }),
    'all',
  );
});

test('Copilot Premium formats one decimal, suppresses numeric share when unlimited, and never marks credentials exhausted', () => {
  assert.equal(quotaRemainingPercent({ id: 'copilot_premium', remaining_percent: 5.74 }), 5.7);
  assert.equal(quotaRemainingPercent({ id: 'copilot_premium', remaining_percent: 5.76 }), 5.8);
  assert.equal(quotaRemainingText({ id: 'copilot_premium', remaining_percent: 5.7 }), '5.7%');
  assert.equal(quotaRemainingText({ id: 'copilot_premium', remaining_percent: 0 }), '0%');
  assert.equal(quotaRemainingText({ id: 'copilot_premium', remaining_percent: 100 }), '100%');
  assert.equal(quotaRemainingPercent({ id: 'copilot_premium', remaining_percent: -5 }), 0);
  assert.equal(quotaRemainingPercent({ id: 'copilot_premium', remaining_percent: 120 }), 100);
  assert.equal(quotaRemainingPercent({ id: 'copilot_premium', remaining_percent: Number.NaN }), undefined);
  assert.equal(quotaRemainingText({ id: 'copilot_premium', remaining_percent: Number.POSITIVE_INFINITY }), '--');

  // Non-Copilot windows keep integer rounding.
  assert.equal(quotaRemainingText({ id: 'five_hour', remaining_percent: 5.7 }), '6%');

  // Unlimited windows never expose a numeric share even when a payload includes 0% alongside unlimited.
  assert.equal(quotaRemainingPercent({ id: 'copilot_premium', unlimited: true, remaining_percent: 0 }), undefined);
  assert.equal(quotaRemainingPercent({ id: 'copilot_premium', unlimited: true, used_percent: 100 }), undefined);
  assert.equal(quotaRemainingText({ id: 'copilot_premium', unlimited: true, remaining_percent: 0 }), '--');

  const finitePremium: QuotaWindow = {
    id: 'copilot_premium',
    label: 'Premium',
    kind: 'monthly',
    scope: 'standard',
    remaining_percent: 0,
    used_percent: 100,
    is_display_only: true,
    description: '0 / 300',
  };
  const unlimitedPremium: QuotaWindow = {
    id: 'copilot_premium',
    label: 'Premium',
    kind: 'monthly',
    scope: 'standard',
    unlimited: true,
    is_display_only: true,
  };

  const placed = packQuotaLines(quotaLinesOf(quotaRecord('copilot', [finitePremium], 'copilot')));
  assert.equal(quotaReadingName(placed[0]!.line, placed[0]!.cell, makeT('en')), 'Monthly limit');
  assert.equal(quotaReadingName(placed[0]!.line, placed[0]!.cell, makeT('zh')), '每月限额');
  assert.equal(quotaDetailWindowName(finitePremium, makeT('en')), 'Monthly limit');
  assert.equal(quotaDetailWindowName(unlimitedPremium, makeT('zh')), '每月限额');

  const spentQuota: QuotaItem = {
    auth_index: 'idx-copilot-spent',
    name: 'copilot-spent.json',
    type: 'copilot',
    provider: 'copilot',
    disabled: false,
    quota_exceeded: false,
    status: 'healthy',
    observed_at_ms: 1_700_000_000_000,
    windows: [finitePremium],
    recommendation: { status: 'healthy', priority: 'none', action: 'none', reason: '' },
    capabilities: { refresh_supported: true, clear_cooldown_supported: true, reset_credit_supported: false, auto_pause_supported: false },
  };
  const unlimitedQuota: QuotaItem = {
    ...spentQuota,
    auth_index: 'idx-copilot-unlimited',
    name: 'copilot-unlimited.json',
    windows: [unlimitedPremium],
  };

  assert.equal(quotaConditionOf(spentQuota), 'healthy');
  assert.equal(quotaConditionOf(unlimitedQuota), 'healthy');
  assert.equal(evaluateQuotaWindows(spentQuota).hasReadable, false);
  assert.equal(evaluateQuotaWindows(spentQuota).isAllExhausted, false);

  // Display-only Copilot Premium does not sort ahead of real exhausted/low windows or block the dashboard board.
  const spentRec = quotaRecord('spent', [finitePremium], 'copilot');
  const unlimitedRec = quotaRecord('unlimited', [unlimitedPremium], 'copilot');
  const sorted = sortByQuotaColumn([spentRec, unlimitedRec], 'asc');
  assert.deepEqual(sorted.map((rec) => rec.file.name), [spentRec.file.name, unlimitedRec.file.name]);

  const board = buildCredentialQuotaBoard(
    [
      file({ name: 'copilot-spent.json', auth_index: 'idx-copilot-spent', type: 'copilot', provider: 'copilot' }),
      file({ name: 'copilot-unlimited.json', auth_index: 'idx-copilot-unlimited', type: 'copilot', provider: 'copilot' }),
    ],
    [spentQuota, unlimitedQuota],
  );
  assert.equal(board.blockedCount, 0);
  assert.equal(board.servingCount, 2);
});

test('session affinity selector and reservation key match identity uniqueness rules', () => {
  const unique = buildOAuthWorkspaceProjection(
    [file({ name: 'alpha.json', auth_index: 'idx-a' })],
    [],
    choices,
  ).records[0]!;
  assert.deepEqual(sessionAffinitySelectorOf(unique), { auth_index: 'idx-a', name: 'alpha.json' });
  assert.equal(sessionAffinityReservationKeyOf(unique), 'affinity:idx-a');

  const duplicateNames = buildOAuthWorkspaceProjection(
    [
      file({ name: 'dup.json', auth_index: 'idx-1' }),
      file({ name: 'dup.json', auth_index: 'idx-2' }),
    ],
    [],
    choices,
  ).records;
  assert.deepEqual(sessionAffinitySelectorOf(duplicateNames[0]!), { auth_index: 'idx-1' });
  assert.equal(sessionAffinityReservationKeyOf(duplicateNames[0]!), 'affinity:idx-1');

  // Duplicate auth_index with distinct filenames falls back to unique filename for both selector and reservation key.
  const duplicateIndexes = buildOAuthWorkspaceProjection(
    [
      file({ name: 'first.json', auth_index: 'shared-idx' }),
      file({ name: 'second.json', auth_index: 'shared-idx' }),
    ],
    [],
    choices,
  ).records;
  assert.deepEqual(sessionAffinitySelectorOf(duplicateIndexes[0]!), { name: 'first.json' });
  assert.deepEqual(sessionAffinitySelectorOf(duplicateIndexes[1]!), { name: 'second.json' });
  assert.notEqual(
    sessionAffinityReservationKeyOf(duplicateIndexes[0]!),
    sessionAffinityReservationKeyOf(duplicateIndexes[1]!),
  );

  const ambiguous = buildOAuthWorkspaceProjection(
    [
      file({ name: 'same.json', auth_index: undefined }),
      file({ name: 'same.json', auth_index: undefined }),
    ],
    [],
    choices,
  ).records[0]!;
  assert.equal(ambiguous.canReleaseSessionAffinity, false);
  assert.equal(sessionAffinitySelectorOf(ambiguous), undefined);
});

test('executeBatchReleaseSessionAffinity runs sequentially, totals removed bindings, masks failure names, and stops on unsupported CPA', async () => {
  const projection = buildOAuthWorkspaceProjection(
    [
      file({ name: 'cred-a.json', auth_index: 'idx-a', display_name: 'Primary A' }),
      file({ name: 'cred-b.json', auth_index: 'idx-b', email: 'bob@example.com' }),
      file({ name: 'cred-c.json', auth_index: 'idx-c' }),
    ],
    [],
    choices,
  );
  const [recA, recB, recC] = projection.records;
  const isUnsupported = (error: unknown) => error instanceof ApiError && error.status === 501;

  // Clean subset release: only A and C are sent, sequentially, preserving B untouched.
  let inFlight = 0;
  let maxInFlight = 0;
  const seen: Array<{ auth_index?: string; name?: string }> = [];
  const clean = await executeBatchReleaseSessionAffinity(
    [recA!, recC!],
    async (selector) => {
      inFlight += 1;
      maxInFlight = Math.max(maxInFlight, inFlight);
      seen.push(selector);
      await Promise.resolve();
      inFlight -= 1;
      return {
        status: 'ok',
        auth_index: selector.auth_index,
        removed: selector.auth_index === 'idx-a' ? 2 : 3,
        cache_removed: 1,
        lcp_removed: 0,
        active: true,
      };
    },
    isUnsupported,
  );
  assert.equal(maxInFlight, 1);
  assert.deepEqual(seen, [
    { auth_index: 'idx-a', name: 'cred-a.json' },
    { auth_index: 'idx-c', name: 'cred-c.json' },
  ]);
  assert.deepEqual(clean, {
    removed: 5,
    active: true,
    succeededKeys: [recA!.key, recC!.key],
    failures: [],
    unsupported: false,
  });

  // Partial failure preserves completed releases and reports masked credential labels.
  const notFound = new ApiError('credential not found', 404, { code: 'credential_not_found' });
  const partial = await executeBatchReleaseSessionAffinity(
    [recA!, recB!, recC!],
    async (selector) => {
      if (selector.auth_index === 'idx-b') throw notFound;
      return {
        status: 'ok',
        auth_index: selector.auth_index,
        removed: selector.auth_index === 'idx-a' ? 2 : 1,
        cache_removed: 0,
        lcp_removed: 0,
        active: true,
      };
    },
    isUnsupported,
  );
  assert.equal(partial.removed, 3);
  assert.equal(partial.active, true);
  assert.equal(partial.unsupported, false);
  assert.deepEqual(partial.succeededKeys, [recA!.key, recC!.key]);
  assert.equal(partial.failures.length, 1);
  assert.equal(partial.failures[0]!.key, recB!.key);
  assert.equal(partial.failures[0]!.name, 'b•••@example.com');
  assert.equal(partial.failures[0]!.error, notFound);

  // Immediate unsupported short-circuit: stops after the first 501 without probing remaining targets.
  const unsupportedCalls: string[] = [];
  const unsupportedErr = new ApiError('unsupported', 501, { code: 'session_affinity_release_unsupported' });
  const unsupported = await executeBatchReleaseSessionAffinity(
    [recA!, recB!, recC!],
    async (selector) => {
      unsupportedCalls.push(selector.auth_index ?? selector.name ?? '');
      throw unsupportedErr;
    },
    isUnsupported,
  );
  assert.deepEqual(unsupportedCalls, ['idx-a']);
  assert.equal(unsupported.unsupported, true);
  assert.deepEqual(unsupported.succeededKeys, []);
  assert.deepEqual(unsupported.failures, []);

  // Mid-batch unsupported records remaining targets as failures without calling past the 501.
  const midBatchCalls: string[] = [];
  const midBatch = await executeBatchReleaseSessionAffinity(
    [recA!, recB!, recC!],
    async (selector) => {
      midBatchCalls.push(selector.auth_index ?? selector.name ?? '');
      if (selector.auth_index === 'idx-b') throw unsupportedErr;
      return { status: 'ok', auth_index: selector.auth_index, removed: 1, cache_removed: 0, lcp_removed: 0, active: true };
    },
    isUnsupported,
  );
  assert.deepEqual(midBatchCalls, ['idx-a', 'idx-b']);
  assert.equal(midBatch.unsupported, false);
  assert.equal(midBatch.removed, 1);
  assert.deepEqual(midBatch.succeededKeys, [recA!.key]);
  assert.deepEqual(midBatch.failures.map((item) => item.key), [recB!.key, recC!.key]);
});

test('oauth completion identifies the exact credential from CPA outcome and distinguishes adoption states', () => {
  const t = makeT('en');
  const existing = file({ name: 'claude-existing.json', auth_index: 'idx-existing', type: 'claude', provider: 'claude' });
  const newOne = file({ name: 'claude-new-1.json', auth_index: 'idx-new-1', type: 'claude', provider: 'claude' });
  const newTwo = file({ name: 'claude-new-2.json', auth_index: 'idx-new-2', type: 'claude', provider: 'claude' });
  const records = buildOAuthWorkspaceProjection([existing, newOne, newTwo], [], choices).records;
  const existingRecord = records.find((record) => record.fileName === 'claude-existing.json')!;
  const newOneRecord = records.find((record) => record.fileName === 'claude-new-1.json')!;
  const newTwoRecord = records.find((record) => record.fileName === 'claude-new-2.json')!;

  // Concurrent logins: two new credentials appear, but CPA's credential ref identifies the exact one.
  const concurrent = resolveOAuthCompletion(
    {
      providerId: 'anthropic',
      snapshot: new Set([existingRecord.key]),
      outcome: {
        credential: { name: 'claude-new-2.json', auth_index: 'idx-new-2' },
        saved: true,
        adopted: true,
        recovery_stage: 'loaded',
      },
    },
    records,
    false,
  );
  assert.equal(concurrent.kind, 'adopted');
  assert.equal(concurrent.recordKey, newTwoRecord.key);
  assert.deepEqual(describeOAuthCompletion(concurrent, t), {
    tone: 'success',
    title: t('omc.oauth_success_adopted'),
    detail: undefined,
  });

  // In-place replacement: the credential key was already in the pre-start snapshot, yet CPA identifies it directly.
  const replaced = resolveOAuthCompletion(
    {
      providerId: 'anthropic',
      snapshot: new Set(records.map((record) => record.key)),
      outcome: {
        credential: { name: 'claude-existing.json', auth_index: 'idx-existing' },
        saved: true,
        adopted: true,
        recovery_stage: 'quota_blocked',
      },
    },
    records,
    false,
  );
  assert.equal(replaced.kind, 'adopted');
  assert.equal(replaced.recordKey, existingRecord.key);
  assert.deepEqual(describeOAuthCompletion(replaced, t), {
    tone: 'success',
    title: t('omc.oauth_success_adopted'),
    detail: t('recovery.quota_blocked'),
  });

  // Saved to storage but not adopted into active runtime: warning tone with sanitized adoption error.
  const savedNotAdopted = resolveOAuthCompletion(
    {
      providerId: 'anthropic',
      snapshot: new Set(records.map((record) => record.key)),
      outcome: {
        saved: true,
        adopted: false,
        recovery_stage: 'credential_saved',
        adoption_error: 'Credential saved to storage, but runtime adoption failed',
      },
    },
    records,
    true,
  );
  assert.equal(savedNotAdopted.kind, 'saved-not-adopted');
  assert.equal(savedNotAdopted.recordKey, undefined);
  assert.deepEqual(describeOAuthCompletion(savedNotAdopted, t), {
    tone: 'warning',
    title: t('omc.oauth_success_saved_not_adopted'),
    detail: 'Credential saved to storage, but runtime adoption failed',
  });

  // Adoption failed without saved confirmation: error tone with detail.
  const adoptionFailed = resolveOAuthCompletion(
    {
      providerId: 'anthropic',
      snapshot: new Set(records.map((record) => record.key)),
      outcome: {
        saved: false,
        adopted: false,
        adoption_error: 'Runtime rejected credential',
      },
    },
    records,
    false,
  );
  assert.equal(adoptionFailed.kind, 'adoption-failed');
  assert.deepEqual(describeOAuthCompletion(adoptionFailed, t), {
    tone: 'error',
    title: t('omc.oauth_success_adoption_failed'),
    detail: 'Runtime rejected credential',
  });

  // Legacy CPA without outcome falls back to the pre-start snapshot diff.
  const legacySingle = resolveOAuthCompletion(
    { providerId: 'anthropic', snapshot: new Set([existingRecord.key, newTwoRecord.key]) },
    records,
    false,
  );
  assert.equal(legacySingle.kind, 'new');
  assert.equal(legacySingle.recordKey, newOneRecord.key);

  const legacyAmbiguous = resolveOAuthCompletion(
    { providerId: 'anthropic', snapshot: new Set([existingRecord.key]) },
    records,
    false,
  );
  assert.equal(legacyAmbiguous.kind, 'ambiguous');
  assert.equal(legacyAmbiguous.recordKey, undefined);

  const legacyRefreshFailed = resolveOAuthCompletion(
    { providerId: 'anthropic', snapshot: new Set([existingRecord.key]) },
    records,
    true,
  );
  assert.equal(legacyRefreshFailed.kind, 'refresh-failed');

  // Ambiguous duplicate filenames do not guess when auth_index is absent, and
  // disagreeing (name, auth_index) pairs never fall back to a partial match.
  const duplicateRecords = buildOAuthWorkspaceProjection([
    file({ name: 'dup.json', auth_index: 'idx-1' }),
    file({ name: 'dup.json', auth_index: 'idx-2' }),
  ], [], choices).records;
  assert.equal(findCompletedCredentialRecord(duplicateRecords, { name: 'dup.json' }), undefined);
  assert.equal(findCompletedCredentialRecord(duplicateRecords, { name: 'dup.json', auth_index: 'idx-2' })?.authIndex, 'idx-2');
  assert.equal(findCompletedCredentialRecord(records, { name: 'other.json', auth_index: 'idx-existing' }), undefined);

  // Unmatched explicit credential or unadopted outcome never attaches to a concurrent credential via snapshot diff.
  const unmatchedExplicit = resolveOAuthCompletion(
    {
      providerId: 'anthropic',
      snapshot: new Set([existingRecord.key, newTwoRecord.key]),
      outcome: {
        credential: { name: 'claude-missing.json', auth_index: 'idx-missing' },
        saved: true,
        adopted: true,
        recovery_stage: 'loaded',
      },
    },
    records,
    false,
  );
  assert.equal(unmatchedExplicit.kind, 'adopted');
  assert.equal(unmatchedExplicit.recordKey, undefined);

  const unadoptedConcurrent = resolveOAuthCompletion(
    {
      providerId: 'anthropic',
      snapshot: new Set([existingRecord.key, newTwoRecord.key]),
      outcome: {
        saved: true,
        adopted: false,
        recovery_stage: 'credential_saved',
        adoption_error: 'Credential saved to storage, but was not registered in active runtime',
      },
    },
    records,
    false,
  );
  assert.equal(unadoptedConcurrent.kind, 'saved-not-adopted');
  assert.equal(unadoptedConcurrent.recordKey, undefined);

  // Missing adoption evidence does not fabricate a definite not-loaded warning unless CPA supplies
  // non-adoption evidence (recovery_stage: credential_saved or adoption_error).
  assert.equal(classifyOAuthStatusOutcome({ saved: true }), undefined);
  assert.equal(classifyOAuthStatusOutcome({ saved: true, recovery_stage: 'credential_saved' }), 'saved-not-adopted');
  assert.equal(classifyOAuthStatusOutcome({ saved: true, adoption_error: 'Load failed' }), 'saved-not-adopted');
  assert.equal(classifyOAuthStatusOutcome({ saved: true, verification_error: 'Verify failed' }), 'verification-failed');
  const savedUnknownAdoption = resolveOAuthCompletion(
    {
      providerId: 'anthropic',
      snapshot: new Set([existingRecord.key]),
      outcome: {
        credential: { name: 'claude-new-1.json', auth_index: 'idx-new-1' },
        saved: true,
      },
    },
    records,
    false,
  );
  assert.equal(savedUnknownAdoption.kind, 'new');
  assert.equal(savedUnknownAdoption.recordKey, newOneRecord.key);
});
