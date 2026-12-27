/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Yaml/yamlTransaction.ts
 *
 * Owns the object YAML edit transaction: baseline capture, draft updates,
 * live reload/merge, apply, post-apply verification, and refresh ordering.
 */

import { YAML_TAB_DIFF_BUDGETS } from '@shared/components/diff/diffBudgets';
import { formatTooLargeDiffMessage } from '@shared/components/diff/diffUtils';
import type { DiffLine } from '@shared/components/diff/lineDiff';
import { computeBudgetedLineDiff } from '@shared/components/diff/lineDiff';
import { errorHandler } from '@utils/errorHandler';
import { errorStatusOf } from '@utils/errorStatus';
import { useCallback, useEffect, useMemo, useRef } from 'react';
import {
  readObjectYAMLForRef,
  requestData,
  requestRefreshDomain,
  useScopedRefreshDomainLifecycle,
} from '@/core/data-access';
import { printYamlValues } from './kubernetesYaml';
import {
  compareDriftFields,
  copyDriftField,
  type DriftField,
  wroteBlockAround,
} from './yamlDriftFields';
import { useYamlEditState, type YamlEditSession, type YamlEditState } from './yamlEditSession';
import { hasUnsavedYamlEdits } from './yamlPanelGuard';
import { LINT_DEBOUNCE_MS } from './yamlTabConfig';
import {
  applyResourceVersionToYaml,
  applyYamlOnServer,
  checkYamlOwnershipOnServer,
  mergeYamlWithLatestOnServer,
  normalizeYamlString,
  type ObjectYamlConflict,
  type ObjectYamlOwnershipConflict,
  sanitizeYamlForSemanticCompare,
} from './yamlTabUtils';
import {
  type ObjectIdentity,
  parseObjectIdentity,
  type ValidationSuccess,
  validateYamlDraft,
} from './yamlValidation';

export type YamlTransactionDiffResult = {
  lines: DiffLine[];
  tooLarge: boolean;
  tooLargeMessage: string | null;
};

export type YamlPostApplyNotice = {
  kind: 'diff' | 'warning' | 'stale';
  message: string;
  diff: YamlTransactionDiffResult | null;
};

export type VerifiedPostApplyState = {
  identity: ObjectIdentity;
  semanticYaml: string;
};

/** YAML read by a save or merge, shown until the watched object is as new. */
export type ManualYamlOverride = { yaml: string };

export type YamlEditBaseline = { identity: ObjectIdentity; yaml: string };

// A save held back by the ownership warning. The dialog is modal, so the
// captured validated payload cannot go stale while it is open.
export type PendingOwnershipWarning = {
  conflicts: ObjectYamlOwnershipConflict[];
  identity: ObjectIdentity;
  validation: ValidationSuccess;
  baselineYaml: string;
};

export interface UseYamlTransactionArgs {
  /** Holds the edit, so it outlives the tab (yamlEditSession.ts). */
  session: YamlEditSession;
  scope: string | null;
  isActive: boolean;
  canEdit: boolean;
  clusterId: string | null | undefined;
  yamlContent: string;
  prepareVisibleDraftYaml: (rawYaml: string) => string;
}

export interface UseYamlTransactionResult {
  isEditing: boolean;
  draftYaml: string;
  lintError: string | null;
  actionError: string | null;
  actionDetails: string[];
  protectedEditMessage: string | null;
  setProtectedEditMessage: (message: string | null) => void;
  isSaving: boolean;
  /** A save or merge is running: the editor and its actions are locked. */
  isBusy: boolean;
  effectiveYamlContent: string;
  hasRemoteDrift: boolean;
  driftForced: boolean;
  backendDriftCurrentYaml: string | null;
  /** The live object was deleted and recreated (new uid) since editing began. */
  objectReplaced: boolean;
  /** Fields someone else changed since editing began, with the draft's values. */
  driftFields: DriftField[];
  /** While editing, the draft holds edits Save would apply. */
  hasUnsavedEdits: boolean;
  /** The value chosen for each field both sides changed, by field key. */
  driftChoices: ReadonlyMap<string, DriftChoiceView>;
  /** Why drift keeps Save unavailable, or null. */
  saveBlockedReason: string | null;
  /** Why merging the live changes into the draft is unavailable, or null. */
  mergeBlockedReason: string | null;
  /** Copies their value of a field both sides changed into the draft. */
  chooseTheirs: (field: DriftField) => void;
  /** Keeps your value of a field both sides changed, restoring it after theirs. */
  chooseYours: (field: DriftField) => void;
  /** Discards the draft and edits the recreated object instead. */
  editNewObject: () => void;
  postApplyNotice: YamlPostApplyNotice | null;
  dismissPostApplyNotice: () => void;
  hasServerYamlError: boolean;
  handleEditorChange: (value: string) => void;
  handleEnterEdit: () => void;
  handleCancelClick: () => void;
  handleReloadAndMerge: () => Promise<void>;
  handleSaveClick: () => Promise<void>;
  pendingOwnershipConflicts: ObjectYamlOwnershipConflict[] | null;
  confirmOwnershipAndSave: () => Promise<void>;
  cancelOwnershipWarning: () => void;
}

const isSameObjectReference = (left: ObjectIdentity, right: ObjectIdentity): boolean =>
  left.apiVersion === right.apiVersion &&
  left.kind === right.kind &&
  left.name === right.name &&
  (left.uid && right.uid ? left.uid === right.uid : true) &&
  (left.namespace ?? '') === (right.namespace ?? '');

const RESOURCE_VERSION_PATTERN = /^[1-9]\d*$/;

/**
 * Kubernetes orders the versions of one resource
 * (k8s.io/apimachinery/pkg/util/resourceversion). A version it cannot order is
 * never older, so the watched object is not held back forever.
 */
const isOlderVersion = (snapshot: ObjectIdentity, shown: ObjectIdentity | null): boolean => {
  const [older, newer] = [snapshot.resourceVersion ?? '', shown?.resourceVersion ?? ''];
  return (
    RESOURCE_VERSION_PATTERN.test(older) &&
    RESOURCE_VERSION_PATTERN.test(newer) &&
    BigInt(older) < BigInt(newer)
  );
};

// The conflict code for an object deleted and recreated since editing began
// (backend/object_yaml_mutation.go, backend/object_yaml_reload_merge.go).
const OBJECT_REPLACED_CONFLICT_CODE = 'ObjectUIDMismatch';

/**
 * The live object differs from the edit baseline in content the user edits,
 * not only in status or server-managed metadata (the field policy's semantic
 * compare), so routine controller churn is not drift.
 */
const differsFromBaseline = (baselineYaml: string, liveYaml: string): boolean => {
  const baseline = sanitizeYamlForSemanticCompare(baselineYaml);
  const live = sanitizeYamlForSemanticCompare(normalizeYamlString(liveYaml));
  // The baseline is the text the user saved when that save could not be read back.
  return baseline !== live && printYamlValues(baseline) !== printYamlValues(live);
};

/** The live object has the edited object's name but a different uid. */
const isReplacementOf = (baseline: ObjectIdentity | null, live: ObjectIdentity | null): boolean =>
  Boolean(baseline?.uid && live?.uid && baseline.uid !== live.uid);

/** A conflict's live object, and the watched snapshot when the conflict arrived. */
export type ConflictLiveObject = { yaml: string; watchedYaml: string };

// The live YAML the drift notice compares with: a conflict's live object until
// the watched snapshot changes, or the watched snapshot once it has drifted
// from the baseline or been replaced. A conflict starts a read that cancels
// any read already out, so the watched snapshot changes only with a read sent
// after the conflict.
const driftLiveYamlOf = ({
  isEditing,
  conflictLiveObject,
  watchedYaml,
  hasRemoteDrift,
  objectReplaced,
  liveYaml,
}: {
  isEditing: boolean;
  conflictLiveObject: ConflictLiveObject | null;
  watchedYaml: string;
  hasRemoteDrift: boolean;
  objectReplaced: boolean;
  liveYaml: string;
}): string | null => {
  if (conflictLiveObject?.watchedYaml === watchedYaml) {
    return conflictLiveObject.yaml;
  }
  return isEditing && (hasRemoteDrift || objectReplaced) ? liveYaml : null;
};

export type DriftChoice = 'theirs' | 'yours';

/** A field's chosen value, and your value to show while theirs is chosen. */
export type DriftChoiceView = { choice: DriftChoice; yours: string | undefined };

/**
 * A choice on a field both sides changed, made while their value was `now`.
 * `yoursDraftYaml` is a draft holding your value, to restore it from.
 */
export type ConflictChoice = DriftChoiceView & {
  now: string | undefined;
  path: DriftField['path'];
  yoursDraftYaml: string;
};

// A choice holds while their value is unchanged and the draft still matches
// it: theirs while the draft has their value, yours while it has another.
const choiceOf = (
  field: DriftField,
  choices: ReadonlyMap<string, ConflictChoice>
): ConflictChoice | null => {
  const recorded = choices.get(field.key);
  if (!recorded || recorded.now !== field.now) {
    return null;
  }
  return (recorded.choice === 'yours') === field.conflict ? recorded : null;
};

// Records `choice` on `field`. While the field is a conflict the draft holds
// your value; once theirs is in the draft, the earlier record still does.
const withChoice = (
  choices: ReadonlyMap<string, ConflictChoice>,
  field: DriftField,
  choice: DriftChoice,
  draftYaml: string
): ReadonlyMap<string, ConflictChoice> => {
  const recorded = choices.get(field.key);
  const held =
    field.conflict || !recorded
      ? { yours: field.draft, yoursDraftYaml: draftYaml }
      : { yours: recorded.yours, yoursDraftYaml: recorded.yoursDraftYaml };
  return new Map(choices).set(field.key, { choice, now: field.now, path: field.path, ...held });
};

// The draft to put your value for `field` back from. Where you have none and
// another pick of theirs wrote out the block around it, that is the draft from
// before that pick, so the block does not look like yours. It must still give
// back the draft you have now, which you may have edited since.
const draftHoldingYours = (
  draftYaml: string,
  theirsYaml: string,
  choices: ReadonlyMap<string, ConflictChoice>,
  field: DriftField
): string => {
  if (field.draft !== undefined) {
    return draftYaml;
  }
  const earlier = [...choices.values()].find(
    ({ choice, path, yoursDraftYaml }) =>
      choice === 'theirs' && wroteBlockAround(yoursDraftYaml, path, field.path)
  )?.yoursDraftYaml;
  return earlier !== undefined &&
    printYamlValues(copyDriftField(theirsYaml, earlier, field.path)) === printYamlValues(draftYaml)
    ? earlier
    : draftYaml;
};

const fieldList = (fields: DriftField[]): string => fields.map((field) => field.label).join(', ');

type DriftGates = {
  driftChoices: ReadonlyMap<string, DriftChoiceView>;
  /** Fields where your value was chosen over theirs. */
  yoursFields: DriftField[];
  saveBlockedReason: string | null;
  mergeBlockedReason: string | null;
};

// A field both sides changed blocks Save and Merge until a value is chosen.
const resolveDriftGates = (
  fields: DriftField[],
  choices: ReadonlyMap<string, ConflictChoice>,
  objectReplaced: boolean
): DriftGates => {
  const driftChoices = new Map<string, DriftChoiceView>();
  const undecided: DriftField[] = [];
  const yoursFields: DriftField[] = [];
  for (const field of fields) {
    const chosen = choiceOf(field, choices);
    if (chosen) {
      driftChoices.set(field.key, { choice: chosen.choice, yours: chosen.yours });
    } else if (field.conflict) {
      undecided.push(field);
    }
    if (chosen?.choice === 'yours') {
      yoursFields.push(field);
    }
  }
  const choiceNeeded =
    undecided.length > 0
      ? `You both changed ${fieldList(undecided)}. Choose which value to keep.`
      : null;
  return {
    driftChoices,
    yoursFields,
    saveBlockedReason: objectReplaced
      ? 'The object was recreated, so this draft cannot be saved to it.'
      : choiceNeeded,
    mergeBlockedReason: choiceNeeded,
  };
};

type PostApplySnapshotDecision =
  | { kind: 'ignore' }
  | { kind: 'reset' }
  | { kind: 'clear-stale' }
  | { kind: 'stale'; notice: YamlPostApplyNotice };

const classifyPostApplySnapshot = ({
  verifiedPostApply,
  isEditing,
  hasManualOverride,
  yamlContent,
}: {
  verifiedPostApply: VerifiedPostApplyState | null;
  isEditing: boolean;
  hasManualOverride: boolean;
  yamlContent: string;
}): PostApplySnapshotDecision => {
  if (!verifiedPostApply || isEditing || hasManualOverride || !yamlContent) {
    return { kind: 'ignore' };
  }
  const snapshotYaml = normalizeYamlString(yamlContent);
  const snapshotIdentity = parseObjectIdentity(snapshotYaml);
  if (!snapshotIdentity || !isSameObjectReference(snapshotIdentity, verifiedPostApply.identity)) {
    return { kind: 'reset' };
  }
  const verifiedResourceVersion = verifiedPostApply.identity.resourceVersion ?? null;
  const snapshotResourceVersion = snapshotIdentity.resourceVersion ?? null;
  if (
    !verifiedResourceVersion ||
    !snapshotResourceVersion ||
    snapshotResourceVersion === verifiedResourceVersion
  ) {
    return { kind: 'clear-stale' };
  }
  const snapshotSemanticYaml = sanitizeYamlForSemanticCompare(snapshotYaml);
  if (snapshotSemanticYaml === verifiedPostApply.semanticYaml) {
    return { kind: 'clear-stale' };
  }
  return {
    kind: 'stale',
    notice: {
      kind: 'stale',
      message:
        'The live object changed again after save. Review the diff below for later controller mutations or concurrent edits.',
      diff: buildYamlTransactionDiff(verifiedPostApply.semanticYaml, snapshotSemanticYaml),
    },
  };
};

const clearStalePostApplyNotice = (
  current: YamlPostApplyNotice | null
): YamlPostApplyNotice | null => (current?.kind === 'stale' ? null : current);

type PreparedYamlMerge = {
  normalizedLatestYaml: string;
  preparedLatestYaml: string;
  mergedDraftYaml: string;
  latestIdentity: ObjectIdentity;
};

const resolveYamlIdentity = (
  normalizedLatestYaml: string,
  effectiveIdentity: ObjectIdentity,
  resourceVersion: string | null | undefined
): ObjectIdentity => {
  const parsedIdentity = parseObjectIdentity(normalizedLatestYaml);
  if (parsedIdentity) {
    return {
      ...parsedIdentity,
      resourceVersion: parsedIdentity.resourceVersion ?? resourceVersion ?? null,
    };
  }
  return {
    apiVersion: effectiveIdentity.apiVersion,
    kind: effectiveIdentity.kind,
    name: effectiveIdentity.name,
    namespace: effectiveIdentity.namespace ?? null,
    uid: effectiveIdentity.uid ?? null,
    resourceVersion: resourceVersion ?? null,
  };
};

const prepareYamlMerge = (
  mergeResult: Awaited<ReturnType<typeof mergeYamlWithLatestOnServer>>,
  effectiveIdentity: ObjectIdentity,
  prepareVisibleDraftYaml: (rawYaml: string) => string
): PreparedYamlMerge => {
  const normalizedLatestYaml = normalizeYamlString(mergeResult.currentYAML);
  return {
    normalizedLatestYaml,
    preparedLatestYaml: prepareVisibleDraftYaml(normalizedLatestYaml),
    mergedDraftYaml: prepareVisibleDraftYaml(normalizeYamlString(mergeResult.mergedYAML)),
    latestIdentity: resolveYamlIdentity(
      normalizedLatestYaml,
      effectiveIdentity,
      mergeResult.resourceVersion
    ),
  };
};

const requestPreparedYamlMerge = async ({
  clusterId,
  baselineMergeYaml,
  sourceYaml,
  draftYaml,
  effectiveIdentity,
  prepareVisibleDraftYaml,
}: {
  clusterId: string;
  baselineMergeYaml: string;
  sourceYaml: string;
  draftYaml: string;
  effectiveIdentity: ObjectIdentity;
  prepareVisibleDraftYaml: (rawYaml: string) => string;
}): Promise<PreparedYamlMergeResult> => {
  const mergeBaseYaml =
    baselineMergeYaml || prepareVisibleDraftYaml(normalizeYamlString(sourceYaml));
  const mergeResult = await mergeYamlWithLatestOnServer(
    clusterId,
    mergeBaseYaml,
    draftYaml,
    effectiveIdentity
  );
  if (mergeResult.yamlConflict) {
    return { kind: 'conflict', conflict: mergeResult.yamlConflict };
  }
  return {
    kind: 'merged',
    merge: prepareYamlMerge(mergeResult, effectiveIdentity, prepareVisibleDraftYaml),
  };
};

// A YAML conflict (the object changed or was replaced) is an outcome the user
// resolves in the editor, so it arrives as data, never as an error.
type PreparedYamlMergeResult =
  { kind: 'conflict'; conflict: ObjectYamlConflict } | { kind: 'merged'; merge: PreparedYamlMerge };

// The message and field causes of a failed request, read from the backend
// status when there is one.
const describeRequestFailure = (error: unknown, fallback: string) => {
  const status = errorStatusOf(error);
  return {
    message: status?.message ?? (error instanceof Error ? error.message : fallback),
    causes: status?.details?.causes ?? [],
    // The YAML itself, or the version it was edited from, must change before
    // saving again.
    rejectsYaml: status?.category === 'VALIDATION' || status?.category === 'CONFLICT',
  };
};

const buildPostApplyDiffNotice = (
  submittedYaml: string,
  storedYaml: string
): YamlPostApplyNotice | null => {
  if (submittedYaml === storedYaml) {
    return null;
  }
  const submittedValues = printYamlValues(submittedYaml);
  const storedValues = printYamlValues(storedYaml);
  if (submittedValues === storedValues) {
    return null;
  }
  return {
    kind: 'diff',
    message:
      'Your changes were applied to the latest live object. The stored object also differs from the YAML you submitted: Kubernetes filled in, changed or ignored some fields, or something else changed the object. Review the differences below.',
    diff: buildYamlTransactionDiff(submittedValues, storedValues),
  };
};

type PreparedSaveRequest =
  | { kind: 'ignore' }
  | { kind: 'identity-error' }
  | { kind: 'validation-error'; message: string }
  | {
      kind: 'ready';
      identity: ObjectIdentity;
      validation: ValidationSuccess;
      baselineYaml: string;
    };

const prepareSaveRequest = ({
  isEditing,
  isBusy,
  effectiveIdentity,
  draftYaml,
  baselineMergeYaml,
  sourceYaml,
  prepareVisibleDraftYaml,
}: {
  isEditing: boolean;
  isBusy: boolean;
  effectiveIdentity: ObjectIdentity | null;
  draftYaml: string;
  baselineMergeYaml: string;
  sourceYaml: string;
  prepareVisibleDraftYaml: (rawYaml: string) => string;
}): PreparedSaveRequest => {
  if (!isEditing || isBusy) {
    return { kind: 'ignore' };
  }
  if (!effectiveIdentity) {
    return { kind: 'identity-error' };
  }
  const validation = validateYamlDraft(draftYaml, effectiveIdentity);
  if (!validation.isValid) {
    return { kind: 'validation-error', message: validation.message };
  }
  const baselineYaml =
    baselineMergeYaml || prepareVisibleDraftYaml(normalizeYamlString(sourceYaml));
  return { kind: 'ready', identity: effectiveIdentity, validation, baselineYaml };
};

const checkYamlOwnershipFailOpen = async ({
  clusterId,
  baselineYaml,
  validation,
  identity,
  resourceVersion,
}: {
  clusterId: string;
  baselineYaml: string;
  validation: ValidationSuccess;
  identity: ObjectIdentity;
  resourceVersion: string;
}): Promise<ObjectYamlOwnershipConflict[]> => {
  try {
    const ownership = await checkYamlOwnershipOnServer(
      clusterId,
      baselineYaml,
      validation.normalizedYAML,
      identity,
      resourceVersion
    );
    // A yamlConflict here is left to Apply, which returns the same outcome.
    return ownership?.conflicts ?? [];
  } catch (error) {
    // Advisory and fail-open: report without a toast; Apply's outcome is the
    // one result the user sees for this save.
    errorHandler.handleOperational(error, { action: 'checkYamlOwnership' });
    return [];
  }
};

const normalizeYamlTransactionDiff = (
  diff: YamlTransactionDiffResult
): YamlTransactionDiffResult => {
  if (diff.tooLarge) {
    return diff;
  }
  if (diff.lines.length > YAML_TAB_DIFF_BUDGETS.maxRenderableRows) {
    return {
      lines: [],
      tooLarge: true,
      tooLargeMessage: formatTooLargeDiffMessage(
        diff.lines.length,
        YAML_TAB_DIFF_BUDGETS.maxRenderableRows
      ),
    };
  }
  return diff;
};

const buildYamlTransactionDiff = (before: string, after: string): YamlTransactionDiffResult => {
  const diff = computeBudgetedLineDiff(before, after, YAML_TAB_DIFF_BUDGETS);
  return normalizeYamlTransactionDiff({
    lines: diff.lines,
    tooLarge: diff.tooLarge,
    tooLargeMessage:
      diff.tooLargeReason === 'input'
        ? formatTooLargeDiffMessage(
            Math.max(diff.leftLineCount, diff.rightLineCount),
            YAML_TAB_DIFF_BUDGETS.maxLinesPerSide
          )
        : null,
  });
};

// A field where yours was chosen starts from their value, so the merge applies
// yours instead of stopping on it.
const withTheirValues = (
  baselineYaml: string,
  liveYaml: string | null,
  fields: DriftField[]
): string =>
  liveYaml
    ? fields.reduce((yaml, field) => copyDriftField(yaml, liveYaml, field.path), baselineYaml)
    : baselineYaml;

// What starting an edit, leaving it, and merging into it clear.
const CLEARED_EDIT = {
  lintError: null,
  actionError: null,
  actionDetails: [],
  hasRemoteDrift: false,
  driftForced: false,
  conflictLiveObject: null,
  replacedByConflict: false,
  hasServerYamlError: false,
} satisfies Partial<YamlEditState>;

export const useYamlTransaction = ({
  session,
  scope,
  isActive,
  canEdit,
  clusterId,
  yamlContent,
  prepareVisibleDraftYaml,
}: UseYamlTransactionArgs): UseYamlTransactionResult => {
  const {
    isEditing,
    draftYaml,
    lintError,
    actionError,
    actionDetails,
    protectedEditMessage,
    isSaving,
    isMerging,
    editBaseline,
    hasRemoteDrift,
    driftForced,
    conflictLiveObject,
    replacedByConflict,
    conflictChoices,
    restartFrom,
    postApplyNotice,
    pendingOwnershipWarning,
    verifiedPostApply,
    latestObjectIdentity,
    manualYamlOverride,
    hasServerYamlError,
  } = useYamlEditState(session);
  const { update } = session;
  const isBusy = isSaving || isMerging;

  const previousScopeRef = useRef(scope);

  const resolvedClusterId = clusterId?.trim() ?? '';
  const effectiveYamlContent = manualYamlOverride?.yaml ?? yamlContent;
  const objectIdentity = useMemo(
    () => parseObjectIdentity(effectiveYamlContent),
    [effectiveYamlContent]
  );
  const baselineIdentity = editBaseline?.identity ?? null;
  const baselineResourceVersion = baselineIdentity?.resourceVersion ?? null;
  const baselineMergeYaml = editBaseline?.yaml ?? '';
  const effectiveIdentity = baselineIdentity ?? latestObjectIdentity ?? objectIdentity ?? null;
  const liveIdentity = latestObjectIdentity ?? objectIdentity ?? null;
  const objectReplaced =
    isEditing && (replacedByConflict || isReplacementOf(baselineIdentity, liveIdentity));
  // Read when a conflict arrives, which can be after an await.
  const watchedYamlRef = useRef(yamlContent);
  watchedYamlRef.current = yamlContent;
  const driftLiveYaml = driftLiveYamlOf({
    isEditing,
    conflictLiveObject,
    watchedYaml: yamlContent,
    hasRemoteDrift,
    objectReplaced,
    liveYaml: effectiveYamlContent,
  });
  const driftFields = useMemo(
    () =>
      isEditing && driftLiveYaml
        ? compareDriftFields({
            baselineYaml: baselineMergeYaml,
            liveYaml: driftLiveYaml,
            draftYaml,
          })
        : [],
    [baselineMergeYaml, draftYaml, driftLiveYaml, isEditing]
  );
  const hasUnsavedEdits = useMemo(
    () => isEditing && hasUnsavedYamlEdits(draftYaml, baselineMergeYaml),
    [baselineMergeYaml, draftYaml, isEditing]
  );
  const { driftChoices, yoursFields, saveBlockedReason, mergeBlockedReason } = useMemo(
    () => resolveDriftGates(driftFields, conflictChoices, objectReplaced),
    [driftFields, conflictChoices, objectReplaced]
  );

  // The tab keeps watching the object while editing, so a remote change shows
  // as drift right away. Live snapshots never touch the draft or its baseline;
  // only editor actions set them.
  useScopedRefreshDomainLifecycle({
    domain: 'object-yaml',
    scope,
    enabled: isActive,
    preserveState: true,
    fetchOnEnable: 'startup',
  });

  useEffect(() => {
    if (!objectIdentity) {
      return;
    }
    update((current) => ({
      latestObjectIdentity: manualYamlOverride
        ? (current.latestObjectIdentity ?? objectIdentity)
        : objectIdentity,
    }));
  }, [manualYamlOverride, objectIdentity, update]);

  useEffect(() => {
    if (!manualYamlOverride) {
      return;
    }
    const watched = parseObjectIdentity(yamlContent);
    const shown = parseObjectIdentity(manualYamlOverride.yaml);
    if (watched && (isReplacementOf(shown, watched) || !isOlderVersion(watched, shown))) {
      update({ manualYamlOverride: null });
    }
  }, [manualYamlOverride, update, yamlContent]);

  useEffect(() => {
    if (postApplyNotice?.kind !== 'warning' || manualYamlOverride) {
      return;
    }
    update({ postApplyNotice: null });
  }, [manualYamlOverride, postApplyNotice, update]);

  useEffect(() => {
    const decision = classifyPostApplySnapshot({
      verifiedPostApply,
      isEditing,
      hasManualOverride: Boolean(manualYamlOverride),
      yamlContent,
    });
    if (decision.kind === 'ignore') {
      return;
    }
    if (decision.kind === 'stale') {
      update({ postApplyNotice: decision.notice });
      return;
    }
    update((current) => ({
      postApplyNotice: clearStalePostApplyNotice(current.postApplyNotice),
      ...(decision.kind === 'reset' ? { verifiedPostApply: null } : {}),
    }));
  }, [isEditing, manualYamlOverride, update, verifiedPostApply, yamlContent]);

  const hydrateLatestObject = useCallback(
    async (identity: ObjectIdentity) => {
      if (!identity.apiVersion) {
        throw new Error(
          `Cannot fetch latest YAML for ${identity.kind}/${identity.name}: apiVersion missing`
        );
      }
      const latestYamlResult = await requestData({
        resource: 'object-yaml-by-gvk',
        reason: 'user',
        read: () =>
          readObjectYAMLForRef({
            clusterId: resolvedClusterId,
            apiVersion: identity.apiVersion,
            kind: identity.kind,
            namespace: identity.namespace,
            name: identity.name,
          }),
      });
      const latestYamlRaw =
        latestYamlResult.status === 'executed' ? (latestYamlResult.data ?? '') : '';
      const normalizedYaml = normalizeYamlString(latestYamlRaw);
      const resolvedIdentity = resolveYamlIdentity(
        normalizedYaml,
        identity,
        identity.resourceVersion
      );

      update({
        latestObjectIdentity: resolvedIdentity,
        manualYamlOverride: { yaml: normalizedYaml },
      });
      return { latestIdentity: resolvedIdentity, normalizedYaml };
    },
    [resolvedClusterId, update]
  );

  useEffect(() => {
    if (!isEditing) {
      update({ hasRemoteDrift: false, conflictLiveObject: null, driftForced: false });
      return;
    }

    if (driftForced) {
      update({ hasRemoteDrift: true });
      return;
    }

    const currentVersion =
      latestObjectIdentity?.resourceVersion ?? objectIdentity?.resourceVersion ?? null;
    if (!baselineResourceVersion || !currentVersion) {
      update({ hasRemoteDrift: false, conflictLiveObject: null });
      return;
    }
    const driftDetected =
      currentVersion !== baselineResourceVersion &&
      differsFromBaseline(baselineMergeYaml, effectiveYamlContent);
    update({
      hasRemoteDrift: driftDetected,
      ...(driftDetected ? {} : { conflictLiveObject: null }),
    });
  }, [
    baselineMergeYaml,
    baselineResourceVersion,
    driftForced,
    effectiveYamlContent,
    isEditing,
    latestObjectIdentity,
    objectIdentity,
    update,
  ]);

  useEffect(() => {
    if (!isEditing) {
      update({ lintError: null });
      return;
    }
    const timeout = window.setTimeout(() => {
      const validation = validateYamlDraft(
        draftYaml,
        baselineIdentity ?? latestObjectIdentity ?? objectIdentity ?? null
      );
      update({ lintError: validation.isValid ? null : validation.message });
    }, LINT_DEBOUNCE_MS);
    return () => window.clearTimeout(timeout);
  }, [baselineIdentity, draftYaml, isEditing, latestObjectIdentity, objectIdentity, update]);

  const exitEditMode = useCallback(() => {
    update({
      ...CLEARED_EDIT,
      isEditing: false,
      draftYaml: '',
      editBaseline: null,
      conflictChoices: new Map(),
      isSaving: false,
      pendingOwnershipWarning: null,
    });
  }, [update]);

  useEffect(() => {
    const previousScope = previousScopeRef.current;
    previousScopeRef.current = scope;

    if (!isEditing) {
      return;
    }

    if (scope) {
      return;
    }

    // `scope` is falsy here (the guard above returned otherwise), so only the
    // transition out of a previous scope matters.
    if (previousScope) {
      update({ postApplyNotice: null });
      exitEditMode();
    }
  }, [exitEditMode, isEditing, scope, update]);

  const handleEditorChange = useCallback(
    (value: string) => {
      if (!isEditing) {
        return;
      }
      update({
        draftYaml: value,
        actionError: null,
        actionDetails: [],
        protectedEditMessage: null,
        hasServerYamlError: false,
      });
    },
    [isEditing, update]
  );

  const handleEnterEdit = useCallback(() => {
    if (!canEdit) {
      return;
    }
    const identityForEditing = latestObjectIdentity ?? objectIdentity ?? null;
    if (!identityForEditing) {
      update({
        actionError: 'Unable to resolve object identity. Reload the tab and try again.',
        actionDetails: [],
      });
      return;
    }

    const preparedDraft = prepareVisibleDraftYaml(normalizeYamlString(effectiveYamlContent));

    update({
      ...CLEARED_EDIT,
      isEditing: true,
      draftYaml: preparedDraft,
      editBaseline: { identity: identityForEditing, yaml: preparedDraft },
      protectedEditMessage: null,
      conflictChoices: new Map(),
      postApplyNotice: null,
      latestObjectIdentity: identityForEditing,
    });
  }, [
    canEdit,
    effectiveYamlContent,
    latestObjectIdentity,
    objectIdentity,
    prepareVisibleDraftYaml,
    update,
  ]);

  const handleCancelClick = useCallback(() => {
    if (isBusy) {
      return;
    }
    update({ postApplyNotice: null });
    exitEditMode();
  }, [exitEditMode, isBusy, update]);

  // A conflict carries the live object: show the draft's drift from it, and
  // note a replaced object, which cannot be merged into.
  const adoptConflictLiveObject = useCallback(
    (conflict: ObjectYamlConflict) => {
      update({
        hasRemoteDrift: true,
        driftForced: true,
        ...(conflict.code === OBJECT_REPLACED_CONFLICT_CODE ? { replacedByConflict: true } : {}),
      });
      if (conflict.currentYaml) {
        update({
          conflictLiveObject: {
            yaml: prepareVisibleDraftYaml(normalizeYamlString(conflict.currentYaml)),
            watchedYaml: watchedYamlRef.current,
          },
        });
        // A user read cancels a read already out, so the next watched snapshot
        // is at least as new as the conflict's object.
        if (scope) {
          void requestRefreshDomain({ domain: 'object-yaml', scope, reason: 'user' });
        }
      }
    },
    [prepareVisibleDraftYaml, scope, update]
  );

  // A replaced object is explained by the drift notice; other conflicts keep
  // the backend's message and causes.
  const showConflictText = useCallback(
    (conflict: ObjectYamlConflict) => {
      if (conflict.code === OBJECT_REPLACED_CONFLICT_CODE) {
        return;
      }
      update({ actionError: conflict.message, actionDetails: conflict.causes ?? [] });
    },
    [update]
  );

  const handleReloadMergeConflict = useCallback(
    (conflict: ObjectYamlConflict) => {
      showConflictText(conflict);
      update({ hasServerYamlError: false });
      adoptConflictLiveObject(conflict);
    },
    [adoptConflictLiveObject, showConflictText, update]
  );

  const handleReloadMergeError = useCallback(
    (caughtError: unknown) => {
      const failure = describeRequestFailure(caughtError, 'Failed to reload latest YAML.');
      update({ actionError: failure.message, actionDetails: failure.causes });
      errorHandler.handleInline(caughtError, { action: 'reloadAndMerge' });
    },
    [update]
  );

  const performReloadAndMerge = useCallback(
    async (identity: ObjectIdentity) => {
      // The merge replaces the draft, so nothing may be typed into it meanwhile.
      update({ isMerging: true });
      try {
        const result = await requestPreparedYamlMerge({
          clusterId: resolvedClusterId,
          baselineMergeYaml: withTheirValues(baselineMergeYaml, driftLiveYaml, yoursFields),
          sourceYaml: manualYamlOverride?.yaml ?? yamlContent,
          draftYaml,
          effectiveIdentity: identity,
          prepareVisibleDraftYaml,
        });
        if (result.kind === 'conflict') {
          handleReloadMergeConflict(result.conflict);
          return;
        }
        const { normalizedLatestYaml, preparedLatestYaml, mergedDraftYaml, latestIdentity } =
          result.merge;

        update({
          ...CLEARED_EDIT,
          isMerging: false,
          editBaseline: { identity: latestIdentity, yaml: preparedLatestYaml },
          draftYaml: mergedDraftYaml,
          latestObjectIdentity: latestIdentity,
          manualYamlOverride: { yaml: normalizedLatestYaml },
          protectedEditMessage: null,
          conflictChoices: new Map(),
          postApplyNotice: null,
          verifiedPostApply: null,
        });

        if (scope) {
          void requestRefreshDomain({ domain: 'object-yaml', scope, reason: 'user' });
        }
      } catch (error) {
        handleReloadMergeError(error);
      } finally {
        update({ isMerging: false });
      }
    },
    [
      baselineMergeYaml,
      draftYaml,
      driftLiveYaml,
      handleReloadMergeConflict,
      handleReloadMergeError,
      manualYamlOverride,
      prepareVisibleDraftYaml,
      resolvedClusterId,
      scope,
      update,
      yamlContent,
      yoursFields,
    ]
  );

  const handleReloadAndMerge = useCallback(async () => {
    if (isBusy || !effectiveIdentity || mergeBlockedReason) {
      return;
    }
    const validation = validateYamlDraft(draftYaml, effectiveIdentity);
    if (!validation.isValid) {
      update({ lintError: validation.message });
      return;
    }
    await performReloadAndMerge(effectiveIdentity);
  }, [draftYaml, effectiveIdentity, isBusy, mergeBlockedReason, performReloadAndMerge, update]);

  const verifyAppliedYaml = useCallback(
    async (identity: ObjectIdentity, immediateYaml: string) => {
      try {
        const { latestIdentity, normalizedYaml } = await hydrateLatestObject(identity);
        const submittedYaml = sanitizeYamlForSemanticCompare(immediateYaml);
        const storedYaml = sanitizeYamlForSemanticCompare(normalizedYaml);
        update({
          verifiedPostApply: { identity: latestIdentity, semanticYaml: storedYaml },
          postApplyNotice: buildPostApplyDiffNotice(submittedYaml, storedYaml),
        });
      } catch (error) {
        update({
          verifiedPostApply: null,
          postApplyNotice: {
            kind: 'warning',
            message:
              'YAML applied, but the editor could not reload the final live object. The manifest shown here is the submitted YAML with the returned resourceVersion, not a verified live read.',
            diff: null,
          },
        });
        errorHandler.handleInline(error, { action: 'loadLatestObjectYAML' });
      }
    },
    [hydrateLatestObject, update]
  );

  // The object was replaced since editing began: keep the draft and editing
  // state, and show the draft's drift from the new object.
  const handleSaveConflict = useCallback(
    (conflict: ObjectYamlConflict) => {
      showConflictText(conflict);
      update({ hasServerYamlError: true });
      adoptConflictLiveObject(conflict);
    },
    [adoptConflictLiveObject, showConflictText, update]
  );

  const handleSaveError = useCallback(
    (caughtError: unknown) => {
      const failure = describeRequestFailure(caughtError, 'Failed to save YAML changes.');
      update({
        actionError: failure.message,
        actionDetails: failure.causes,
        postApplyNotice: null,
        verifiedPostApply: null,
        hasServerYamlError: failure.rejectsYaml,
      });
      errorHandler.handleInline(caughtError, { action: 'saveObjectYAML' });
    },
    [update]
  );

  const performSave = useCallback(
    async (identity: ObjectIdentity, validation: ValidationSuccess, baselineYaml: string) => {
      update({ isSaving: true, actionError: null, protectedEditMessage: null });

      try {
        const applyResponse = await applyYamlOnServer(
          resolvedClusterId,
          baselineYaml,
          validation.normalizedYAML,
          identity,
          baselineResourceVersion ?? identity.resourceVersion ?? ''
        );
        if (applyResponse.yamlConflict) {
          handleSaveConflict(applyResponse.yamlConflict);
          return;
        }
        const appliedResourceVersion =
          applyResponse?.resourceVersion ??
          validation.resourceVersion ??
          baselineResourceVersion ??
          identity.resourceVersion ??
          '';
        const immediateYaml = applyResourceVersionToYaml(
          validation.normalizedYAML,
          appliedResourceVersion
        );
        update({
          latestObjectIdentity: { ...identity, resourceVersion: appliedResourceVersion },
          manualYamlOverride: { yaml: immediateYaml },
        });

        await verifyAppliedYaml(identity, immediateYaml);
        exitEditMode();
        // Not awaited: the save is over, and the next one may start before this lands.
        if (scope) {
          void requestRefreshDomain({ domain: 'object-yaml', scope, reason: 'user' });
        }
      } catch (error) {
        handleSaveError(error);
      } finally {
        update({ isSaving: false });
      }
    },
    [
      baselineResourceVersion,
      exitEditMode,
      handleSaveConflict,
      handleSaveError,
      resolvedClusterId,
      scope,
      update,
      verifyAppliedYaml,
    ]
  );

  const handleSaveClick = useCallback(async () => {
    if (saveBlockedReason) {
      return;
    }
    const request = prepareSaveRequest({
      isEditing,
      isBusy,
      effectiveIdentity,
      draftYaml,
      baselineMergeYaml,
      sourceYaml: manualYamlOverride?.yaml ?? yamlContent,
      prepareVisibleDraftYaml,
    });
    if (request.kind === 'ignore') {
      return;
    }
    if (request.kind === 'identity-error') {
      update({ actionError: 'Unable to resolve object identity. Reload and try again.' });
      return;
    }
    if (request.kind === 'validation-error') {
      update({ lintError: request.message });
      return;
    }
    // Advisory ownership check: warn before taking ownership of fields that
    // controllers or operators manage. Never let a failed check block saving.
    update({ isSaving: true });
    const ownershipConflicts = await checkYamlOwnershipFailOpen({
      clusterId: resolvedClusterId,
      baselineYaml: request.baselineYaml,
      validation: request.validation,
      identity: request.identity,
      resourceVersion: baselineResourceVersion ?? request.identity.resourceVersion ?? '',
    });
    if (ownershipConflicts.length > 0) {
      update({
        isSaving: false,
        pendingOwnershipWarning: {
          conflicts: ownershipConflicts,
          identity: request.identity,
          validation: request.validation,
          baselineYaml: request.baselineYaml,
        },
      });
      return;
    }
    await performSave(request.identity, request.validation, request.baselineYaml);
  }, [
    baselineMergeYaml,
    baselineResourceVersion,
    draftYaml,
    effectiveIdentity,
    isBusy,
    isEditing,
    manualYamlOverride,
    performSave,
    prepareVisibleDraftYaml,
    resolvedClusterId,
    saveBlockedReason,
    update,
    yamlContent,
  ]);

  const chooseTheirs = useCallback(
    (field: DriftField) => {
      if (!driftLiveYaml) {
        return;
      }
      update((current) => {
        const choices = current.conflictChoices;
        const theirsYaml = copyDriftField(current.draftYaml, driftLiveYaml, field.path);
        const yoursYaml = draftHoldingYours(current.draftYaml, theirsYaml, choices, field);
        return {
          conflictChoices: withChoice(choices, field, 'theirs', yoursYaml),
          draftYaml: theirsYaml,
        };
      });
    },
    [driftLiveYaml, update]
  );

  const chooseYours = useCallback(
    (field: DriftField) => {
      update((current) => {
        const recorded = current.conflictChoices.get(field.key);
        return {
          conflictChoices: withChoice(current.conflictChoices, field, 'yours', current.draftYaml),
          // Theirs is in the draft: put yours back.
          draftYaml:
            !field.conflict && recorded
              ? copyDriftField(current.draftYaml, recorded.yoursDraftYaml, field.path)
              : current.draftYaml,
        };
      });
    },
    [update]
  );

  const editNewObject = useCallback(() => {
    if (isBusy) {
      return;
    }
    update({ restartFrom: { uid: baselineIdentity?.uid ?? null } });
    exitEditMode();
    if (scope) {
      void requestRefreshDomain({ domain: 'object-yaml', scope, reason: 'user' });
    }
  }, [baselineIdentity?.uid, exitEditMode, isBusy, scope, update]);

  // Edit the new object once the snapshot shows it (a uid other than the one
  // the discarded draft was edited from).
  useEffect(() => {
    if (!restartFrom || isEditing) {
      return;
    }
    const liveUid = (latestObjectIdentity ?? objectIdentity)?.uid ?? null;
    if (restartFrom.uid && liveUid === restartFrom.uid) {
      return;
    }
    update({ restartFrom: null });
    handleEnterEdit();
  }, [handleEnterEdit, isEditing, latestObjectIdentity, objectIdentity, restartFrom, update]);

  const confirmOwnershipAndSave = useCallback(async () => {
    if (!pendingOwnershipWarning || isBusy) {
      return;
    }
    const { identity, validation, baselineYaml } = pendingOwnershipWarning;
    update({ pendingOwnershipWarning: null });
    await performSave(identity, validation, baselineYaml);
  }, [isBusy, pendingOwnershipWarning, performSave, update]);

  const cancelOwnershipWarning = useCallback(() => {
    update({ pendingOwnershipWarning: null });
  }, [update]);

  const dismissPostApplyNotice = useCallback(() => {
    update({ postApplyNotice: null });
  }, [update]);

  const setProtectedEditMessage = useCallback(
    (message: string | null) => update({ protectedEditMessage: message }),
    [update]
  );

  return {
    isEditing,
    draftYaml,
    lintError,
    actionError,
    actionDetails,
    protectedEditMessage,
    setProtectedEditMessage,
    isSaving,
    isBusy,
    effectiveYamlContent,
    hasRemoteDrift,
    driftForced,
    backendDriftCurrentYaml: conflictLiveObject?.yaml ?? null,
    objectReplaced,
    driftFields,
    hasUnsavedEdits,
    driftChoices,
    saveBlockedReason,
    mergeBlockedReason,
    chooseTheirs,
    chooseYours,
    editNewObject,
    postApplyNotice,
    dismissPostApplyNotice,
    hasServerYamlError,
    handleEditorChange,
    handleEnterEdit,
    handleCancelClick,
    handleReloadAndMerge,
    handleSaveClick,
    pendingOwnershipConflicts: pendingOwnershipWarning?.conflicts ?? null,
    confirmOwnershipAndSave,
    cancelOwnershipWarning,
  };
};
