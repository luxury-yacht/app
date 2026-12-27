/**
 * frontend/src/modules/object-panel/components/ObjectPanel/Yaml/yamlEditSession.ts
 *
 * A panel's YAML edit: its draft, the baseline it is compared with, and the
 * state of a save or merge. It is kept outside the YAML tab, keyed by the
 * cluster-prefixed panelId, because the tab unmounts when another cluster is
 * shown while the edit, and a save already running, belong to the panel.
 * ObjectPanelStateContext evicts the session with the panel's other caches
 * when the panel closes or moves to another window; a request that settles
 * after that writes to the evicted session, which nothing reads.
 */

import { useState, useSyncExternalStore } from 'react';
import type {
  ConflictChoice,
  ConflictLiveObject,
  ManualYamlOverride,
  PendingOwnershipWarning,
  VerifiedPostApplyState,
  YamlEditBaseline,
  YamlPostApplyNotice,
} from './yamlTransaction';
import type { ObjectIdentity } from './yamlValidation';

export interface YamlEditState {
  /** Shown in the YAML the draft is prepared from, so it is fixed while editing. */
  showManagedFields: boolean;
  isEditing: boolean;
  /** Live snapshot adoption must not replace edits; only editor actions own the draft. */
  draftYaml: string;
  editBaseline: YamlEditBaseline | null;
  lintError: string | null;
  actionError: string | null;
  actionDetails: string[];
  protectedEditMessage: string | null;
  isSaving: boolean;
  isMerging: boolean;
  hasRemoteDrift: boolean;
  driftForced: boolean;
  conflictLiveObject: ConflictLiveObject | null;
  replacedByConflict: boolean;
  /** Choices on fields both sides changed, by field key. */
  conflictChoices: ReadonlyMap<string, ConflictChoice>;
  /** Set by Edit the new object: edit again once the snapshot is a new object. */
  restartFrom: { uid: string | null } | null;
  postApplyNotice: YamlPostApplyNotice | null;
  pendingOwnershipWarning: PendingOwnershipWarning | null;
  verifiedPostApply: VerifiedPostApplyState | null;
  latestObjectIdentity: ObjectIdentity | null;
  manualYamlOverride: ManualYamlOverride | null;
  hasServerYamlError: boolean;
}

const INITIAL_STATE: YamlEditState = {
  showManagedFields: false,
  isEditing: false,
  draftYaml: '',
  editBaseline: null,
  lintError: null,
  actionError: null,
  actionDetails: [],
  protectedEditMessage: null,
  isSaving: false,
  isMerging: false,
  hasRemoteDrift: false,
  driftForced: false,
  conflictLiveObject: null,
  replacedByConflict: false,
  conflictChoices: new Map(),
  restartFrom: null,
  postApplyNotice: null,
  pendingOwnershipWarning: null,
  verifiedPostApply: null,
  latestObjectIdentity: null,
  manualYamlOverride: null,
  hasServerYamlError: false,
};

type YamlEditPatch = Partial<YamlEditState>;

export class YamlEditSession {
  #state = INITIAL_STATE;
  readonly #listeners = new Set<() => void>();

  /** Focuses the editor while the YAML tab is mounted. */
  focusEditor: (() => void) | null = null;

  getState = (): YamlEditState => this.#state;

  subscribe = (listener: () => void): (() => void) => {
    this.#listeners.add(listener);
    return () => {
      this.#listeners.delete(listener);
    };
  };

  /** Applies the changed fields together; a patch that changes nothing is ignored. */
  update = (change: YamlEditPatch | ((current: YamlEditState) => YamlEditPatch)): void => {
    const patch = typeof change === 'function' ? change(this.#state) : change;
    const changed = (Object.keys(patch) as Array<keyof YamlEditState>).some(
      (field) => !Object.is(patch[field], this.#state[field])
    );
    if (!changed) {
      return;
    }
    this.#state = { ...this.#state, ...patch };
    for (const listener of this.#listeners) {
      listener();
    }
  };
}

const sessions = new Map<string, YamlEditSession>();

/** The panel's session if its YAML tab or content has asked for one. */
export const findYamlEditSession = (panelId: string): YamlEditSession | undefined =>
  sessions.get(panelId);

const yamlEditSessionFor = (panelId: string): YamlEditSession => {
  const existing = sessions.get(panelId);
  if (existing) {
    return existing;
  }
  const session = new YamlEditSession();
  sessions.set(panelId, session);
  return session;
};

export const clearYamlEditSession = (panelId: string): void => {
  sessions.delete(panelId);
};

/** Test helper to drop every session between runs. */
export const resetYamlEditSessionsForTesting = (): void => {
  sessions.clear();
};

/** The panel's session; a tab shown outside a panel keeps its own. */
export const useYamlEditSession = (panelId: string | null): YamlEditSession => {
  const [ownSession] = useState(() => new YamlEditSession());
  return panelId ? yamlEditSessionFor(panelId) : ownSession;
};

export const useYamlEditState = (session: YamlEditSession): YamlEditState =>
  useSyncExternalStore(session.subscribe, session.getState);
