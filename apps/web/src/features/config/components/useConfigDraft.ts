import React from 'react';

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { parseDocument, type Document } from 'yaml';

import { api, ApiError, apiErrorCode, describeError } from '../../../shared/api/client';
import { GITHUB_TOKEN_QUERY_KEY } from '../../../shared/types/githubToken';
import { useT } from '../../../shared/i18n';
import { getFieldSemanticValue, updateFieldWithBaseline, isConfigSemanticallyEqual } from './configDirty';
import { computeConfigChanges, rebaseDraft } from './configPatch';
import type { ConfigFieldActions } from './ConfigFieldControl';
import { configFieldChanges, type ConfigFieldChange } from './configFields';
import { sourceDiff, visualDiff, type ConfigSaveReview } from './configDiff';
import { describeConfigSaveError } from './configSaveErrors';
import { ALL_CONFIG_FIELDS, type ConfigFieldDefinition, type ConfigSectionId } from '../../../shared/types/configSchema';
import type { ConfigChange, ConfigScalarsResponse } from '../../../shared/types/configManagement';
import {
  isBlockingPayloadIssue,
  validatePayloadDocument,
  type PayloadValidationIssue,
  type SavedInactiveReplaceTargetEntry,
  type UnresolvedReplacePendingEntry,
} from './payloadRules';
import {
  formatPatternRulesIssue,
  type PatternRulesDraftState,
  type PatternRulesValidationIssue,
} from './PatternRulesEditor';
import {
  formatServerIdIssue,
  reconcileServerIdDraft,
  type ServerIdDraftState,
  type ServerIdValidationIssue,
} from './ServerIdField';
import { formatStringMapIssue, type StringMapDraftState, type StringMapValidationIssue } from './StringMapEditor';
import {
  formatConfigScalarIssue,
  validateConfigScalarFields,
} from './goDuration';
import type { YamlSourceEditorRef } from './YamlSourceEditor';
import { useConfirmModal, useToast } from '../../../shared/components/feedback';

interface ConfigSave {
  yamlToSave: string;
  revision: string;
  changes?: ConfigChange[];
}

function parseDraft(yaml: string) {
  try {
    const doc = parseDocument(yaml);
    return doc.errors.length === 0 ? doc : null;
  } catch {
    return null;
  }
}

/**
 * The configuration draft and the transaction that saves it.
 *
 * It is one hook because a save is a write against a revision: the draft, the
 * baseline it is compared with, the conflict it can be refused with, the
 * in-flight guard and the discard confirmations are all readings of the same
 * transaction, and splitting them would only spread its invariants.
 *
 * The two views save differently. The visual editor sends only the settings the
 * draft changed (see configPatch), which CPA v8 writes in place; the source view
 * is the whole document by definition and replaces it. Either way the server
 * answers with the document CPA now stores, rendered in CPA's own layout, and
 * that answer becomes the next baseline rather than the text that was sent.
 *
 * Two invariants are load-bearing and stated here rather than discovered:
 *
 * - The document is re-parsed from the server's YAML only when the *baseline*
 *   changes, so an in-flight save cannot clobber the operator's typing.
 * - A draft is never replaced without asking, which is why the mode switch awaits
 *   `confirmDiscardDraft` before it starts loading the other view.
 */
export function useConfigDraft() {
  const t = useT();
  const modal = useConfirmModal();
  const toast = useToast();
  const queryClient = useQueryClient();
  const editorRef = React.useRef<YamlSourceEditorRef | null>(null);

  const [viewMode, setViewMode] = React.useState<'visual' | 'source'>('visual');
  const [activeSection, setActiveSectionState] = React.useState<ConfigSectionId>('connectivity');
  const [searchQuery, setSearchQueryState] = React.useState<string>('');

  const configQuery = useQuery<ConfigScalarsResponse>({
    queryKey: ['management-config'],
    queryFn: () => api.getConfigScalars(),
    staleTime: 60000,
  });

  const initialYaml = configQuery.data?.safe_yaml ?? '';
  const initialRevision = configQuery.data?.revision || '';
  const [rawYaml, setRawYaml] = React.useState<string>(() => initialYaml);
  const [serverYaml, setServerYaml] = React.useState<string>(() => initialYaml);
  const [serverRevision, setServerRevision] = React.useState<string>(() => initialRevision);
  const [saveReview, setSaveReview] = React.useState<ConfigSaveReview | null>(null);
  const [conflictState, setConflictState] = React.useState<{ currentRevision: string } | null>(null);
  const [stringMapDrafts, setStringMapDrafts] = React.useState<Record<string, StringMapDraftState>>({});
  const [stringMapIssues, setStringMapIssues] = React.useState<Record<string, StringMapValidationIssue>>({});
  const [patternRulesDrafts, setPatternRulesDrafts] = React.useState<Record<string, PatternRulesDraftState>>({});
  const [patternRulesIssues, setPatternRulesIssues] = React.useState<Record<string, PatternRulesValidationIssue>>({});
  const [serverIdDrafts, setServerIdDrafts] = React.useState<Record<string, ServerIdDraftState>>({});
  const [serverIdIssues, setServerIdIssues] = React.useState<Record<string, ServerIdValidationIssue>>({});
  const [numberDrafts, setNumberDrafts] = React.useState<Record<string, string>>({});
  const [hasPendingPayloadEdits, setHasPendingPayloadEdits] = React.useState(false);
  const [unresolvedReplacePending, setUnresolvedReplacePending] = React.useState<UnresolvedReplacePendingEntry[]>([]);
  const [payloadResetVersion, setPayloadResetVersion] = React.useState(0);

  const docRef = React.useRef<Document | null>(null);
  const serverDocRef = React.useRef<Document | null>(null);
  const didInitDocsRef = React.useRef(false);
  if (!didInitDocsRef.current) {
    didInitDocsRef.current = true;
    if (initialYaml) {
      docRef.current = parseDraft(initialYaml);
      serverDocRef.current = parseDraft(initialYaml);
    }
  }
  const rawYamlRef = React.useRef(initialYaml);
  const serverYamlRef = React.useRef(initialYaml);
  const serverRevisionRef = React.useRef(initialRevision);
  const stringMapIssuesRef = React.useRef<Record<string, StringMapValidationIssue>>({});
  const patternRulesIssuesRef = React.useRef<Record<string, PatternRulesValidationIssue>>({});
  const serverIdIssuesRef = React.useRef<Record<string, ServerIdValidationIssue>>({});
  const numberDraftsRef = React.useRef<Record<string, string>>({});
  const hasLivePendingPositionsRef = React.useRef(false);
  const unresolvedReplacePendingRef = React.useRef<UnresolvedReplacePendingEntry[]>([]);
  const hasPendingPayloadEditsRef = React.useRef(false);
  const payloadEditorMountedRef = React.useRef(false);
  const flushPendingPayloadRef = React.useRef<(() => boolean) | null>(null);
  const clearPendingPayloadRef = React.useRef<(() => void) | null>(null);
  const savedReplaceInactiveTargetsRef = React.useRef<SavedInactiveReplaceTargetEntry[]>([]);
  const payloadIssuesRef = React.useRef<PayloadValidationIssue[]>([]);
  const firstFieldErrorMessageRef = React.useRef<string | undefined>(undefined);
  /** Guards against a second save starting before isPending propagates. */
  const saveInFlightRef = React.useRef(false);
  const savesStartedRef = React.useRef(0);

  /**
   * watchSaves starts before a read of the stored document. The check it returns says whether a save
   * has started since, finished or not: the document read may then predate it, and adopting it would
   * put the old values back.
   */
  const watchSaves = React.useCallback(() => {
    const startedBefore = savesStartedRef.current;
    return () => savesStartedRef.current !== startedBefore;
  }, []);

  const setActiveSection = React.useCallback((next: React.SetStateAction<ConfigSectionId>) => {
    flushPendingPayloadRef.current?.();
    setActiveSectionState(next);
  }, []);

  const setSearchQuery = React.useCallback((next: React.SetStateAction<string>) => {
    flushPendingPayloadRef.current?.();
    setSearchQueryState(next);
  }, []);

  React.useEffect(() => {
    stringMapIssuesRef.current = stringMapIssues;
  }, [stringMapIssues]);

  React.useEffect(() => {
    patternRulesIssuesRef.current = patternRulesIssues;
  }, [patternRulesIssues]);

  React.useEffect(() => {
    serverIdIssuesRef.current = serverIdIssues;
  }, [serverIdIssues]);

  const clearStringMapState = React.useCallback(() => {
    stringMapIssuesRef.current = {};
    setStringMapDrafts({});
    setStringMapIssues({});
  }, []);

  const clearPatternRulesState = React.useCallback(() => {
    patternRulesIssuesRef.current = {};
    setPatternRulesDrafts({});
    setPatternRulesIssues({});
  }, []);

  const clearServerIdState = React.useCallback(() => {
    serverIdIssuesRef.current = {};
    setServerIdDrafts({});
    setServerIdIssues({});
  }, []);

  const clearNumberDraftState = React.useCallback(() => {
    numberDraftsRef.current = {};
    setNumberDrafts({});
  }, []);

  const setStringMapDraft = React.useCallback((fieldId: string, state: StringMapDraftState | null) => {
    setStringMapDrafts((prev) => {
      if (state === null) {
        if (!Object.prototype.hasOwnProperty.call(prev, fieldId)) return prev;
        const next = { ...prev };
        delete next[fieldId];
        return next;
      }
      return { ...prev, [fieldId]: state };
    });
  }, []);

  const setStringMapIssue = React.useCallback((fieldId: string, issue: StringMapValidationIssue | null) => {
    setStringMapIssues((prev) => {
      if (issue === null) {
        if (!Object.prototype.hasOwnProperty.call(prev, fieldId)) return prev;
        const next = { ...prev };
        delete next[fieldId];
        stringMapIssuesRef.current = next;
        return next;
      }
      const existing = prev[fieldId];
      if (existing && existing.kind === issue.kind && (existing.kind !== 'duplicate_key' || existing.key === (issue as { key: string }).key)) {
        return prev;
      }
      const next = { ...prev, [fieldId]: issue };
      stringMapIssuesRef.current = next;
      return next;
    });
  }, []);

  const setPatternRulesDraft = React.useCallback((fieldId: string, state: PatternRulesDraftState | null) => {
    setPatternRulesDrafts((prev) => {
      if (state === null) {
        if (!Object.prototype.hasOwnProperty.call(prev, fieldId)) return prev;
        const next = { ...prev };
        delete next[fieldId];
        return next;
      }
      return { ...prev, [fieldId]: state };
    });
  }, []);

  const setPatternRulesIssue = React.useCallback((fieldId: string, issue: PatternRulesValidationIssue | null) => {
    const prev = patternRulesIssuesRef.current;
    if (issue === null) {
      if (!Object.prototype.hasOwnProperty.call(prev, fieldId)) return;
      const next = { ...prev };
      delete next[fieldId];
      patternRulesIssuesRef.current = next;
      setPatternRulesIssues(next);
      return;
    }
    const existing = prev[fieldId];
    if (
      existing
      && existing.kind === issue.kind
      && ((existing.kind !== 'unsupported_re2' && existing.kind !== 'trailing_backslash')
        || existing.pattern === (issue as { pattern: string }).pattern)
    ) {
      return;
    }
    const next = { ...prev, [fieldId]: issue };
    patternRulesIssuesRef.current = next;
    setPatternRulesIssues(next);
  }, []);

  const setServerIdDraft = React.useCallback((fieldId: string, state: ServerIdDraftState | null) => {
    setServerIdDrafts((prev) => {
      if (state === null) {
        if (!Object.prototype.hasOwnProperty.call(prev, fieldId)) return prev;
        const next = { ...prev };
        delete next[fieldId];
        return next;
      }
      return { ...prev, [fieldId]: state };
    });
  }, []);

  const setServerIdIssue = React.useCallback((fieldId: string, issue: ServerIdValidationIssue | null) => {
    const prev = serverIdIssuesRef.current;
    if (issue === null) {
      if (!Object.prototype.hasOwnProperty.call(prev, fieldId)) return;
      const next = { ...prev };
      delete next[fieldId];
      serverIdIssuesRef.current = next;
      setServerIdIssues(next);
      return;
    }
    if (prev[fieldId]?.kind === issue.kind) return;
    const next = { ...prev, [fieldId]: issue };
    serverIdIssuesRef.current = next;
    setServerIdIssues(next);
  }, []);

  const setNumberDraft = React.useCallback((fieldId: string, raw: string | null) => {
    const prev = numberDraftsRef.current;
    if (raw === null || raw === '') {
      if (!Object.prototype.hasOwnProperty.call(prev, fieldId)) return;
      const next = { ...prev };
      delete next[fieldId];
      numberDraftsRef.current = next;
      setNumberDrafts(next);
      return;
    }
    if (prev[fieldId] === raw) return;
    const next = { ...prev, [fieldId]: raw };
    numberDraftsRef.current = next;
    setNumberDrafts(next);
  }, []);

  const viewModeRef = React.useRef(viewMode);
  viewModeRef.current = viewMode;

  /** replaceDraft makes `yaml` the operator's draft. */
  const replaceDraft = React.useCallback((yaml: string) => {
    setRawYaml(yaml);
    rawYamlRef.current = yaml;
    try {
      docRef.current = parseDocument(yaml);
    } catch {
      // A malformed document is expected here: the previous draft stays in place.
    }
  }, []);

  /**
   * adoptBaseline makes a document CPA stores the one the draft is compared
   * with. A draft with edits of its own is carried over onto it (see
   * rebaseDraft) instead of being replaced; `draftBase` is the document those
   * edits were made against.
   */
  const syncPendingPayloadFlag = React.useCallback(() => {
    const next = hasLivePendingPositionsRef.current || unresolvedReplacePendingRef.current.length > 0;
    hasPendingPayloadEditsRef.current = next;
    setHasPendingPayloadEdits(next);
  }, []);

  const clearPendingPayloadState = React.useCallback(() => {
    clearPendingPayloadRef.current?.();
    savedReplaceInactiveTargetsRef.current = [];
    hasLivePendingPositionsRef.current = false;
    unresolvedReplacePendingRef.current = [];
    setUnresolvedReplacePending([]);
    hasPendingPayloadEditsRef.current = false;
    setHasPendingPayloadEdits(false);
  }, []);

  const adoptBaseline = React.useCallback(
    (yaml: string, revision: string, draftBase: Document | null, hasLocalEdits: boolean): boolean => {
      const previousYaml = serverYamlRef.current;
      const previousServerDoc = serverDocRef.current;
      setServerYaml(yaml);
      serverYamlRef.current = yaml;
      setServerRevision(revision);
      serverRevisionRef.current = revision;
      try {
        serverDocRef.current = parseDocument(yaml);
      } catch {
        // A malformed document is expected here: the previous baseline stays in place.
      }
      if (!hasLocalEdits) {
        clearStringMapState();
        clearPatternRulesState();
        clearServerIdState();
        clearNumberDraftState();
        clearPendingPayloadState();
        replaceDraft(yaml);
        return true;
      }
      // The source view's draft is the operator's own text, comments included,
      // which a structural carry-over would re-render; it is left as typed.
      if (yaml === previousYaml || !docRef.current || viewModeRef.current === 'source') return false;
      const rebased = rebaseDraft(draftBase, docRef.current, yaml);
      if (rebased !== null) {
        replaceDraft(rebased);
        const readServerIdString = (doc: Document | null, field: ConfigFieldDefinition): string => {
          if (!doc) return '';
          const raw = getFieldSemanticValue(doc, field);
          return typeof raw === 'string' ? raw.trim() : '';
        };
        setServerIdDrafts((prev) => {
          const keys = Object.keys(prev);
          if (keys.length === 0) return prev;
          let changed = false;
          const next: Record<string, ServerIdDraftState> = {};
          for (const fieldId of keys) {
            const draft = prev[fieldId];
            const field = ALL_CONFIG_FIELDS.find((entry) => entry.id === fieldId);
            if (!field) {
              next[fieldId] = draft;
              continue;
            }
            const reconciled = reconcileServerIdDraft(
              draft,
              readServerIdString(previousServerDoc, field),
              readServerIdString(serverDocRef.current, field),
            );
            next[fieldId] = reconciled;
            if (reconciled !== draft) changed = true;
          }
          return changed ? next : prev;
        });
        if (!payloadEditorMountedRef.current) {
          const recomputed = validatePayloadDocument(docRef.current, unresolvedReplacePendingRef.current);
          payloadIssuesRef.current = recomputed;
          setPayloadIssues(recomputed);
        }
        return true;
      }
      return false;
    },
    [clearNumberDraftState, clearPatternRulesState, clearPendingPayloadState, clearServerIdState, clearStringMapState, replaceDraft],
  );

  React.useEffect(() => {
    if (viewMode !== 'visual' || configQuery.data?.safe_yaml === undefined) return;
    const nextRevision = configQuery.data.revision || '';
    if (
      configQuery.data.safe_yaml === serverYamlRef.current
      && nextRevision === serverRevisionRef.current
      && docRef.current !== null
      && serverDocRef.current !== null
    ) {
      return;
    }
    // A refetch or an invalidation must never overwrite a draft the operator is
    // still writing: the draft's own edits are carried over onto the document
    // that arrived, and only a draft without edits is replaced by it.
    adoptBaseline(
      configQuery.data.safe_yaml,
      nextRevision,
      serverDocRef.current,
      rawYamlRef.current !== serverYamlRef.current
        || Object.keys(stringMapIssuesRef.current).length > 0
        || Object.keys(patternRulesIssuesRef.current).length > 0
        || Object.keys(serverIdIssuesRef.current).length > 0
        || Object.keys(numberDraftsRef.current).length > 0
        || hasPendingPayloadEditsRef.current,
    );
  }, [configQuery.data?.safe_yaml, configQuery.data?.revision, viewMode, adoptBaseline]);

  // Mirrored into refs so the hydration effect and save preparation can read the current
  // values without being re-created on every keystroke.
  rawYamlRef.current = rawYaml;
  serverYamlRef.current = serverYaml;
  serverRevisionRef.current = serverRevision;

  const hasStringMapIssues = Object.keys(stringMapIssues).length > 0;
  const hasPatternRulesIssues = Object.keys(patternRulesIssues).length > 0;
  const hasServerIdIssues = Object.keys(serverIdIssues).length > 0;
  const hasNumberDrafts = Object.keys(numberDrafts).length > 0;
  const scalarFieldIssues = React.useMemo(() => {
    if (viewMode !== 'visual') return {};
    return validateConfigScalarFields(docRef.current, numberDrafts);
    // rawYaml tracks every mutation to docRef.current.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [numberDrafts, rawYaml, viewMode]);
  const hasScalarFieldIssues = Object.keys(scalarFieldIssues).length > 0;
  const hasUncommittedFieldIssues = hasStringMapIssues || hasPatternRulesIssues || hasServerIdIssues || hasNumberDrafts;
  const hasFieldIssues = hasUncommittedFieldIssues || hasScalarFieldIssues;
  const firstStringMapErrorMessage = React.useMemo(() => {
    const first = Object.values(stringMapIssues)[0];
    return first ? formatStringMapIssue(first, t) : undefined;
  }, [stringMapIssues, t]);
  const firstPatternRulesErrorMessage = React.useMemo(() => {
    const first = Object.values(patternRulesIssues)[0];
    return first ? formatPatternRulesIssue(first, t) : undefined;
  }, [patternRulesIssues, t]);
  const firstServerIdErrorMessage = React.useMemo(() => {
    const first = Object.values(serverIdIssues)[0];
    return first ? formatServerIdIssue(first, t) : undefined;
  }, [serverIdIssues, t]);
  const firstScalarFieldErrorMessage = React.useMemo(() => {
    const first = Object.values(scalarFieldIssues)[0];
    return first ? formatConfigScalarIssue(first, t) : undefined;
  }, [scalarFieldIssues, t]);
  const firstFieldErrorMessage =
    firstServerIdErrorMessage
    ?? firstScalarFieldErrorMessage
    ?? firstStringMapErrorMessage
    ?? firstPatternRulesErrorMessage;
  firstFieldErrorMessageRef.current = firstFieldErrorMessage;

  const isDirty = rawYaml !== serverYaml || hasUncommittedFieldIssues || hasPendingPayloadEdits;

  const syncDocChanges = React.useCallback(() => {
    if (!docRef.current) return;
    if (serverDocRef.current && isConfigSemanticallyEqual(docRef.current, serverDocRef.current, ALL_CONFIG_FIELDS)) {
      rawYamlRef.current = serverYamlRef.current;
      setRawYaml(serverYamlRef.current);
      docRef.current = parseDocument(serverYamlRef.current);
    } else {
      const nextYaml = docRef.current.toString();
      rawYamlRef.current = nextYaml;
      setRawYaml(nextYaml);
    }
  }, []);

  const updateFieldsInDoc = React.useCallback(
    (updates: ReadonlyArray<readonly [ConfigFieldDefinition, unknown]>) => {
      if (updates.length === 0) return;
      let currentDoc = docRef.current;
      if (!currentDoc) {
        try {
          currentDoc = parseDocument(rawYamlRef.current || '');
          docRef.current = currentDoc;
        } catch {
          toast.error(t('cfg.yaml_syntax_error'));
          return;
        }
      }

      for (const [field, value] of updates) {
        updateFieldWithBaseline(currentDoc, serverDocRef.current, field, value);
      }

      // If after update, currentDoc is semantically identical to serverDoc across all fields and payload,
      // revert rawYaml completely back to serverYaml so no formatting artifacts trigger dirty!
      if (serverDocRef.current && isConfigSemanticallyEqual(currentDoc, serverDocRef.current, ALL_CONFIG_FIELDS)) {
        rawYamlRef.current = serverYamlRef.current;
        setRawYaml(serverYamlRef.current);
        docRef.current = parseDocument(serverYamlRef.current);
      } else {
        const nextYaml = currentDoc.toString();
        rawYamlRef.current = nextYaml;
        setRawYaml(nextYaml);
      }
    },
    [toast, t],
  );

  const updateFieldInDoc = React.useCallback(
    (field: ConfigFieldDefinition, value: unknown) => {
      updateFieldsInDoc([[field, value]]);
    },
    [updateFieldsInDoc],
  );

  /**
   * revertField puts one setting back to what CPA stores and leaves every other edit alone. Text
   * that never became a value goes with it, since it is what the setting would otherwise still show.
   *
   * Once a save is on its way it does nothing. The write cannot be recalled, and a replaced secret
   * reads back as the same placeholder it had before: undone here, the draft would look clean while
   * CPA already runs on the new one.
   */
  const revertField = React.useCallback((field: ConfigFieldDefinition) => {
    if (saveInFlightRef.current) return;
    setStringMapDraft(field.id, null);
    setStringMapIssue(field.id, null);
    setPatternRulesDraft(field.id, null);
    setPatternRulesIssue(field.id, null);
    setServerIdDraft(field.id, null);
    setServerIdIssue(field.id, null);
    setNumberDraft(field.id, null);
    updateFieldInDoc(field, getFieldSemanticValue(serverDocRef.current, field));
  }, [setNumberDraft, setPatternRulesDraft, setPatternRulesIssue, setServerIdDraft, setServerIdIssue, setStringMapDraft, setStringMapIssue, updateFieldInDoc]);

  // One object for the life of the panel, so a row whose own setting did not move is not redrawn.
  const fieldActions = React.useMemo<ConfigFieldActions>(() => ({
    update: updateFieldInDoc,
    revert: revertField,
    setNumberDraft,
    setStringMapDraft,
    setStringMapIssue,
    setPatternRulesDraft,
    setPatternRulesIssue,
    setServerIdDraft,
    setServerIdIssue,
  }), [revertField, setNumberDraft, setPatternRulesDraft, setPatternRulesIssue, setServerIdDraft, setServerIdIssue, setStringMapDraft, setStringMapIssue, updateFieldInDoc]);

  // The settings a save would write. The source view edits text rather than settings, so it has none.
  const changes = React.useMemo<ConfigFieldChange[]>(() => {
    if (!isDirty || viewMode !== 'visual') return [];
    const unsettled = new Set([stringMapIssues, patternRulesIssues, serverIdIssues, numberDrafts].flatMap(Object.keys));
    if (hasPendingPayloadEdits) unsettled.add('payloadReplaceRules');
    return configFieldChanges(docRef.current, serverDocRef.current, unsettled);
    // rawYaml is the draft's revision: the refs are rewritten before it changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isDirty, viewMode, rawYaml, serverYaml, stringMapIssues, patternRulesIssues, serverIdIssues, numberDrafts, hasPendingPayloadEdits]);
  const changedFieldIds = React.useMemo<ReadonlySet<string>>(() => new Set(changes.map((change) => change.field.id)), [changes]);

  const getFieldValue = React.useCallback(
    (field: ConfigFieldDefinition): unknown => {
      if (!docRef.current) {
        try {
          docRef.current = parseDocument(rawYaml || '');
        } catch {
          return field.defaultValue;
        }
      }
      return getFieldSemanticValue(docRef.current, field);
    },
    // rawYaml is a dependency on purpose: the document lives in a ref, so the
    // reader has to be re-created for its consumers to re-render.
    [rawYaml],
  );


  const saveMutation = useMutation({
    mutationFn: async ({ yamlToSave, revision, changes }: ConfigSave): Promise<{ yaml?: string; revision?: string }> => {
      setConflictState(null);
      if (!changes) {
        const saved = await api.updateConfigSource(yamlToSave, revision);
        return { yaml: saved.yaml, revision: saved.revision };
      }
      const saved = await api.patchConfig(changes, revision);
      return { yaml: saved.safe_yaml, revision: saved.revision };
    },
    onSuccess: (saved, variables) => {
      toast.success(t('cfg.source_save_success'));
      // The operator may have kept typing while the save was in flight: those
      // newer edits are carried over onto what was saved.
      const hasNewerDraft =
        rawYamlRef.current !== variables.yamlToSave
        || Object.keys(stringMapIssuesRef.current).length > 0
        || Object.keys(patternRulesIssuesRef.current).length > 0
        || Object.keys(serverIdIssuesRef.current).length > 0
        || Object.keys(numberDraftsRef.current).length > 0
        || hasPendingPayloadEditsRef.current;
      let savedDraft: Document | null = null;
      try {
        savedDraft = parseDocument(variables.yamlToSave);
      } catch {
        // A malformed document is expected here: the newer draft is then kept as it is.
      }
      let didRebase = false;
      if (saved.yaml !== undefined && saved.revision) {
        didRebase = adoptBaseline(saved.yaml, saved.revision, savedDraft, hasNewerDraft);
      } else {
        // The write landed but CPA could not be re-read, so the stored document is
        // unknown: the sent text stands in until a reload replaces it.
        didRebase = adoptBaseline(variables.yamlToSave, '', savedDraft, hasNewerDraft);
        if (!variables.changes) {
          // Adopted even when another save has started: without a revision that save is refused, so this
          // read cannot be older than what CPA stores, and it is what gives the next save its revision.
          void api.getConfigSource().then(
            (source) => adoptBaseline(source.yaml, source.revision, serverDocRef.current, rawYamlRef.current !== serverYamlRef.current),
            () => undefined,
          );
        }
      }
      if (!hasNewerDraft || viewModeRef.current === 'source') {
        payloadIssuesRef.current = [];
        setPayloadIssues([]);
        if (!hasNewerDraft) {
          clearStringMapState();
          clearPatternRulesState();
          clearServerIdState();
          clearNumberDraftState();
          clearPendingPayloadState();
        }
      } else if (!payloadEditorMountedRef.current || didRebase) {
        const recomputed = validatePayloadDocument(docRef.current, unresolvedReplacePendingRef.current);
        payloadIssuesRef.current = recomputed;
        setPayloadIssues(recomputed);
      }
      setShowErrorFeedback(false);
      setValidateTrigger(0);
      void queryClient.invalidateQueries({ queryKey: ['management-config'] });
      void queryClient.invalidateQueries({ queryKey: ['management-system-info'] });
      void queryClient.invalidateQueries({ queryKey: GITHUB_TOKEN_QUERY_KEY });
      void queryClient.invalidateQueries({ queryKey: ['management-config-backups'] });
      void queryClient.invalidateQueries({ queryKey: ['model-square'] });
      void queryClient.invalidateQueries({ queryKey: ['auth-file-models'] });
      void queryClient.invalidateQueries({ queryKey: ['management-oauth-provider-models'] });
    },
    onError: (err: unknown) => {
      if (err instanceof ApiError && apiErrorCode(err) === 'config_conflict') {
        const currentRev = String((err.data as Record<string, unknown>)?.current_revision || '');
        setConflictState({ currentRevision: currentRev });
        return;
      }
      const msg = describeConfigSaveError(err, t);
      toast.error(msg);
    },
  });

  const [validateTrigger, setValidateTrigger] = React.useState(0);
  const [showErrorFeedback, setShowErrorFeedback] = React.useState(false);

  const handleDiscardChanges = React.useCallback(() => {
    clearPendingPayloadState();
    rawYamlRef.current = serverYamlRef.current;
    setRawYaml(serverYamlRef.current);
    try {
      docRef.current = parseDocument(serverYamlRef.current);
      serverDocRef.current = parseDocument(serverYamlRef.current);
    } catch {
      // A malformed document is expected here: the previous baseline stays in place.
    }
    payloadIssuesRef.current = [];
    setPayloadIssues([]);
    clearStringMapState();
    clearPatternRulesState();
    clearServerIdState();
    clearNumberDraftState();
    setPayloadResetVersion((v) => v + 1);
    setShowErrorFeedback(false);
    setValidateTrigger(0);
  }, [clearNumberDraftState, clearPatternRulesState, clearPendingPayloadState, clearServerIdState, clearStringMapState]);

  const [payloadIssues, setPayloadIssues] = React.useState<PayloadValidationIssue[]>([]);

  const updatePayloadIssues = React.useCallback((next: PayloadValidationIssue[]) => {
    payloadIssuesRef.current = next;
    setPayloadIssues(next);
  }, []);

  const updateHasPendingPayloadEdits = React.useCallback((hasLivePending: boolean) => {
    hasLivePendingPositionsRef.current = hasLivePending;
    syncPendingPayloadFlag();
  }, [syncPendingPayloadFlag]);

  const updateUnresolvedReplacePending = React.useCallback(
    (next: React.SetStateAction<UnresolvedReplacePendingEntry[]>) => {
      const resolved = typeof next === 'function' ? next(unresolvedReplacePendingRef.current) : next;
      unresolvedReplacePendingRef.current = resolved;
      setUnresolvedReplacePending(resolved);
      syncPendingPayloadFlag();
      if (!payloadEditorMountedRef.current) {
        const recomputed = validatePayloadDocument(docRef.current, resolved);
        payloadIssuesRef.current = recomputed;
        setPayloadIssues(recomputed);
      }
    },
    [syncPendingPayloadFlag],
  );

  const setPayloadEditorMounted = React.useCallback((mounted: boolean) => {
    payloadEditorMountedRef.current = mounted;
  }, []);

  const isDirtyNow = React.useCallback(
    () =>
      rawYamlRef.current !== serverYamlRef.current
      || Object.keys(stringMapIssuesRef.current).length > 0
      || Object.keys(patternRulesIssuesRef.current).length > 0
      || Object.keys(serverIdIssuesRef.current).length > 0
      || Object.keys(numberDraftsRef.current).length > 0
      || hasPendingPayloadEditsRef.current,
    [],
  );

  // The visual view's text is printed from the parsed draft on every keystroke, so it is as sound as
  // that document and parsing it again would be most of what a keystroke costs. Only text typed in
  // the source view has to be read to know.
  const hasYamlErrors = React.useMemo(() => {
    const doc = docRef.current;
    return viewMode === 'visual' && doc ? doc.errors.length > 0 : !parseDraft(rawYaml);
  }, [rawYaml, viewMode]);

  const blockingPayloadIssuesCount = React.useMemo(
    () => payloadIssues.filter(isBlockingPayloadIssue).length,
    [payloadIssues],
  );

  const hasConfigErrors = hasYamlErrors || blockingPayloadIssuesCount > 0 || hasFieldIssues;
  const { isPending: isSaving, mutateAsync: saveConfig } = saveMutation;

  // Flush uncommitted inputs before taking the snapshot. The dialog and the
  // write must use the same patch and revision even if CPA refreshes in between.
  const prepareSave = React.useCallback((): ConfigSaveReview | null => {
    flushPendingPayloadRef.current?.();
    if (!isDirtyNow() || configQuery.isError || saveInFlightRef.current || isSaving) return null;
    const yamlToSave = rawYamlRef.current;
    const draftDoc = parseDraft(yamlToSave);
    if (!draftDoc) {
      setShowErrorFeedback(true);
      toast.error(t('cfg.dirty_bar_yaml_error'));
      return null;
    }
    const isVisual = viewModeRef.current === 'visual';
    const issues = payloadIssuesRef.current;
    const blockingCount = issues.filter(isBlockingPayloadIssue).length;
    if (isVisual && blockingCount > 0) {
      setValidateTrigger((v) => v + 1);
      setShowErrorFeedback(true);
      toast.warning(t('cfg.dirty_bar_payload_issues', { n: blockingCount }));
      return null;
    }
    const hasLiveScalarFieldIssues = isVisual
      && Object.keys(validateConfigScalarFields(docRef.current, numberDraftsRef.current)).length > 0;
    if (firstFieldErrorMessageRef.current || hasLiveScalarFieldIssues) {
      setShowErrorFeedback(true);
      return null;
    }

    const revision = serverRevisionRef.current;
    const baseline = serverDocRef.current;
    let changes: ConfigChange[] | undefined;
    if (isVisual) {
      try {
        changes = computeConfigChanges(baseline, draftDoc);
      } catch (err) {
        // YAML resolves aliases in toJS(), after syntax validation has passed.
        if (!(err instanceof ReferenceError)) throw err;
        toast.error(t('cfg.yaml_alias_error'));
        return null;
      }
      if (changes.length === 0) {
        // A formatting-only difference can be cleared without discarding pending inputs.
        if (yamlToSave !== serverYamlRef.current) replaceDraft(serverYamlRef.current);
        return null;
      }
    }

    const warningCount = issues.length - blockingCount;
    const warnAboutReplacement = warningCount > 0 && changes?.some(({ path, remove }) => {
      if (remove || path[0] !== 'requests') return false;
      if (path.length === 1) return true;
      return path[1] === 'payload' && (path.length === 2 || path[2] === 'replace');
    });
    return {
      diff: changes ? visualDiff(baseline, changes) : sourceDiff(serverYamlRef.current, yamlToSave),
      description: warnAboutReplacement
        ? t('cfg.source_save_confirm_regex_warn', { n: warningCount })
        : t('cfg.source_save_confirm_desc'),
      confirm: async () => {
        if (saveInFlightRef.current) return;
        saveInFlightRef.current = true;
        savesStartedRef.current += 1;
        setSaveReview(null);
        try {
          await saveConfig({ yamlToSave, revision, changes });
        } catch {
          // The mutation reports validation failures and opens the conflict dialog.
        } finally {
          saveInFlightRef.current = false;
        }
      },
    };
  }, [configQuery.isError, isDirtyNow, isSaving, replaceDraft, saveConfig, t, toast]);

  const requestSaveConfirmation = React.useCallback(() => {
    if (!saveReview) setSaveReview(prepareSave());
  }, [prepareSave, saveReview]);

  React.useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
        e.preventDefault();
        if (e.target instanceof Element && e.target.closest('[data-slot="dialog-content"], [data-slot="alert-dialog-content"]')) return;
        requestSaveConfirmation();
      }
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [requestSaveConfirmation]);

  /**
   * confirmDiscardDraft asks before a mode switch throws away unsaved edits.
   *
   * It resolves to whether the switch may proceed, so the caller can also use it
   * to decide when to *start* loading the other view: the source read must not
   * begin before the operator has accepted that its result replaces their draft.
   */

  const confirmDiscardDraft = React.useCallback(
    () =>
      new Promise<boolean>((resolve) => {
        if (!(
          rawYamlRef.current !== serverYamlRef.current
          || Object.keys(stringMapIssuesRef.current).length > 0
          || Object.keys(patternRulesIssuesRef.current).length > 0
          || Object.keys(serverIdIssuesRef.current).length > 0
          || Object.keys(numberDraftsRef.current).length > 0
          || hasPendingPayloadEditsRef.current
        )) {
          resolve(true);
          return;
        }
        modal.confirm({
          title: t('cfg.source_switch_discard'),
          okText: t('common.confirm'),
          cancelText: t('common.cancel'),
          onOk: () => resolve(true),
          onCancel: () => resolve(false),
        });
      }),
    [modal, t],
  );

  /** Resolves to whether the view changed: the operator may keep their draft, or the read may fail. */
  const handleViewModeChange = async (targetMode: 'visual' | 'source'): Promise<boolean> => {
    // A change of view lets the draft go, and a save already on its way would then come back to find
    // the old values in its place and stage them as edits that undo it.
    if (saveInFlightRef.current) return false;
    // Disposition comes first: loading the other view and only then asking would
    // either discard silently or apply a stale response over a newer draft.
    const hasSaveStarted = watchSaves();
    if (!(await confirmDiscardDraft()) || hasSaveStarted()) return false;
    if (targetMode === 'source') {
      // Reading the raw source no longer demands the management key again: this
      // page is already behind the authenticated session, and the backend keeps
      // the audit and no-store boundary. A failure here is a real read failure.
      try {
        const src = await api.getConfigSource();
        if (hasSaveStarted()) return false;
        clearPendingPayloadState();
        payloadIssuesRef.current = [];
        setPayloadIssues([]);
        setShowErrorFeedback(false);
        setValidateTrigger(0);
        rawYamlRef.current = src.yaml;
        serverYamlRef.current = src.yaml;
        serverRevisionRef.current = src.revision;
        setRawYaml(src.yaml);
        setServerYaml(src.yaml);
        setServerRevision(src.revision);
        clearStringMapState();
        clearPatternRulesState();
        clearServerIdState();
        clearNumberDraftState();
        try {
          docRef.current = parseDocument(src.yaml);
          serverDocRef.current = parseDocument(src.yaml);
        } catch {
          // A malformed document is expected here: the previous baseline stays in place.
        }
        setViewMode('source');
      } catch (err) {
        const msg = describeError(err);
        toast.error(t('cfg.source_load_failed', { msg }));
        return false;
      }
    } else {
      // Nothing is left to keep: either there was no draft, or the operator just let it go. Left in
      // place it would be carried over onto the visual view's document as an edit still to be saved.
      handleDiscardChanges();
      setViewMode('visual');
      queryClient.removeQueries({ queryKey: ['management-config-source'] });
      void configQuery.refetch();
    }
    return true;
  };

  /**
   * reloadAfterConflict answers the conflict dialog. The visual draft is a set of
   * edited settings, so they are carried over onto the latest document; the
   * source draft is whole text, which the latest document replaces (the dialog
   * offers to copy it first).
   */
  /**
   * reloadBaseline replaces the draft with the document CPA stores now, in the
   * current view. Callers only reach it with a draft that has nothing to lose:
   * the conflict dialog asked first, and a restore is refused while dirty.
   */
  const reloadBaseline = React.useCallback(async () => {
    if (viewModeRef.current === 'visual') {
      await configQuery.refetch();
      return;
    }
    void queryClient.invalidateQueries({ queryKey: ['management-config'] });
    try {
      const hasSaveStarted = watchSaves();
      const source = await api.getConfigSource();
      if (!hasSaveStarted()) adoptBaseline(source.yaml, source.revision, null, false);
    } catch (err) {
      toast.error(t('cfg.source_load_failed', { msg: describeError(err) }));
    }
  }, [adoptBaseline, configQuery, queryClient, toast, t, watchSaves]);

  const reloadAfterConflict = React.useCallback(async () => {
    setConflictState(null);
    await reloadBaseline();
  }, [reloadBaseline]);

  return {
    storedLayout: configQuery.data?.stored_layout,
    reloadAfterConflict,
    reloadBaseline,
    editorRef,
    viewMode,
    setViewMode,
    activeSection,
    setActiveSection,
    searchQuery,
    setSearchQuery,
    configQuery,
    rawYaml,
    setRawYaml,
    serverYaml,
    setServerYaml,
    serverRevision,
    conflictState,
    setConflictState,
    docRef,
    serverDocRef,
    rawYamlRef,
    serverYamlRef,
    isDirty,
    syncDocChanges,
    updateFieldInDoc,
    updateFieldsInDoc,
    revertField,
    fieldActions,
    changes,
    changedFieldIds,
    getFieldValue,
    saveMutation,
    validateTrigger,
    setValidateTrigger,
    showErrorFeedback,
    setShowErrorFeedback,
    handleDiscardChanges,
    payloadIssues,
    blockingPayloadIssuesCount,
    setPayloadIssues,
    updatePayloadIssues,
    hasPendingPayloadEdits,
    updateHasPendingPayloadEdits,
    unresolvedReplacePending,
    updateUnresolvedReplacePending,
    setPayloadEditorMounted,
    flushPendingPayloadRef,
    clearPendingPayloadRef,
    savedReplaceInactiveTargetsRef,
    payloadResetVersion,
    stringMapDrafts,
    setStringMapDraft,
    stringMapIssues,
    setStringMapIssue,
    firstStringMapErrorMessage,
    patternRulesDrafts,
    setPatternRulesDraft,
    patternRulesIssues,
    setPatternRulesIssue,
    firstPatternRulesErrorMessage,
    serverIdDrafts,
    setServerIdDraft,
    serverIdIssues,
    setServerIdIssue,
    firstServerIdErrorMessage,
    numberDrafts,
    setNumberDraft,
    scalarFieldIssues,
    firstScalarFieldErrorMessage,
    firstFieldErrorMessage,
    hasYamlErrors,
    hasConfigErrors,
    saveReview,
    cancelSaveReview: () => setSaveReview(null),
    prepareSave,
    requestSaveConfirmation,
    confirmDiscardDraft,
    handleViewModeChange,
  };
}
