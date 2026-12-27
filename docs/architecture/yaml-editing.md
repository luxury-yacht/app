# YAML Editing, Saving, and Field Ownership

How object YAML edits read, merge, save, and check field ownership across the
backend and object panel. Editor mechanics: [YAML editor](../frontend/yaml-editor.md).

## Ownership

- Save/validate/ownership/merge: `backend/object_yaml_mutation.go`,
  `object_yaml_ownership.go`, `object_yaml_reload_merge.go`
- GVK-strict read and resolution: `backend/object_yaml_by_gvk.go`,
  `object_yaml_resolver.go`
- Field policy (shared Go↔TS contract): `backend/objectyaml/field_policy.go` +
  `field-policy-contract.json`, imported by the frontend as
  `@yaml-field-policy-contract`; `field_policy_test.go` keeps them in sync.
- Edit transaction state machine:
  `frontend/src/modules/object-panel/components/ObjectPanel/Yaml/yamlTransaction.ts`
- The edit itself (draft, baseline, save and merge state):
  `yamlEditSession.ts` beside it, keyed by panel id

## Invariants

1. **Saves are kubectl-edit-style update patches, never server-side apply.**
   The backend builds a two-way merge patch between the editor baseline and
   the edited YAML (strategic merge for scheme-registered kinds, JSON merge
   patch for CRDs) and sends a plain `PATCH` with field manager
   `luxury-yacht-yaml-editor` (an `Update` operation).
   PodDisruptionBudgets use the JSON merge patch too (`usesJSONMergePatch`):
   a strategic one sends their selector whole even when it did not change,
   which would undo someone else's change to it. A test fails if a Kubernetes
   update adds another kind like that.
2. **resourceVersion is deliberately neutralized.** `PreserveFields` rewrites
   rv in base and desired to the live value so the patch never carries it,
   and the request's `resourceVersion` is not enforced. Delta-only patches
   already merge non-overlapping concurrent edits safely.
3. **Identity is checked, not trusted.** The live UID must match the editor's
   tracked UID; patch preconditions reject changes to `apiVersion`, `kind`,
   `metadata.name`, and `metadata.managedFields`.
4. **The field policy contract is the single source for field handling.**
   `EnforceFieldPolicy`/`PreserveFields` enforce `reject`/`strip`/`preserve`/
   `allow`; the frontend renders the same entries as protected ranges and
   semantic-compare filters. Change Go rules and JSON together.
5. **The frontend reads and prints YAML as the API server does.** Object YAML
   goes through `ObjectPanel/Yaml/kubernetesYaml.ts`, never `yaml` directly. It
   follows `sigs.k8s.io/yaml`: YAML 1.1, where an unquoted `yes` is true and
   `0644` is octal, except that dates and times such as `10:30` are strings.
   Printing a string the server would read as something else quotes it. Text such
   as `123e456` that the server doesn't read as a number stays text. Whole
   numbers are BigInt, so large ones keep every digit; `JSON.stringify` rejects
   them. The backend reads edited YAML with whole numbers exact too
   (`parseYAMLToUnstructured`): a plain Go map would round them past 2^53, and
   a save would store the rounded value. The read-only view prints the parsed document, not JavaScript objects,
   which would lose quotes. The parser finds repeated keys in one pass; the
   library's own check slows down sharply on objects with thousands of keys, so
   it runs only to word the error once a repeated key is found.
6. **The ownership check is advisory, dry-run, and fail-open.**
   `CheckObjectYamlOwnership` applies the save's own patch to the live object
   and sends the result (without `resourceVersion` and `status`, so rv churn
   cannot surface; never the whole draft, whose stale fields would look like
   edits) as a server-side apply dry run (`force=false`); the API server reports per-field
   conflicts with manager names and persists nothing, so no co-ownership is
   recorded. `object_yaml_ownership.go` filters routine managers (the editor's
   own, `kubectl*`). Surviving conflicts open a save anyway / keep editing /
   cancel edit dialog before apply. If the check errors (no SSA, transient
   failure), the failure is reported operationally (no toast) and the save
   proceeds without a prompt; it must never block saving. An identity change
   found by the check comes back as `yamlConflict` and is likewise ignored;
   Apply reports it.
7. **Drift is watched while editing, never enforced.**
   - The tab keeps its `object-yaml` lease while it is active, also while
     editing. Live snapshots never touch the draft or its baseline; only
     editor actions set them.
   - Unsaved edits are the draft against its edit baseline
     (`hasUnsavedYamlEdits`, ignoring the fields the draft leaves out), never
     against the live object, so a change made elsewhere is not an edit.
     They light Save green and Cancel red, and make closing the panel ask
     first.
   - Drift is a new resourceVersion whose content differs from the baseline
     under the field policy's semantic compare. Status, resourceVersion, uid,
     managedFields, and the other server-managed fields are ignored, so
     controller churn is not drift.
   - A drifted object shows a field table (`yamlDriftFields.ts`): each field
     changed outside the editor, with its Original Value (when editing
     began), External Edit (live), and Your Edit (the draft's value, or a
     dash where the draft still holds the original value). Named list items
     are keyed by name. Values are shown in full, never truncated: a long
     value wraps inside its cell, preferring its separators, so both
     options stay in view in a docked panel.
   - A conflict is a field the draft also changed, to a different value. Its
     row offers the external edit and your edit as value chips; clicking
     a value keeps it.
     - The external edit copies the live value into the draft. Your edit
       keeps the draft's value, and restores it after the external edit was
       chosen. Where the draft had no such block, none is left behind: an
       empty one can mean something else, such as a selector that matches
       everything.
     - A choice holds while the live value is unchanged and the draft still
       holds the chosen value.
     - Save and Merge wait until every conflict has a choice. The notice says
       which fields need one, and the merge button reads "Select values to
       keep" until then.
   - Save and merge patch labels and annotations entry by entry
     (`marshalForPatch`), also when the draft leaves them empty or out, so an
     entry added elsewhere since editing began survives. Any other map or list
     the draft leaves out or without a value is removed whole, with entries
     added since. Merge reports that as a conflict; the field table does not.
   - A strategic merge patch finds a list item by its merge key alone, but some
     lists may hold several items with the same one: ports with the same number
     (53/TCP and 53/UDP), topology spread constraints, repeated environment
     variables. Such a list, or one where the draft and a change made elsewhere
     each added a different item with the same key, is merged here instead, item
     by item (`object_yaml_shared_keys.go`), and sent whole with
     `$patch: replace`. An item added elsewhere stays behind the item it follows in
     the live object, because `$(NAME)` in an environment variable only sees the
     variables before it. A test compares the fields that tell the items apart
     with Kubernetes' schema.
   - Text can be valid YAML and still have no value, such as an unquoted
     `*.example.com`, which is an alias without an anchor. `parseKubernetesYaml` reports
     that like a syntax error, by line, so every reader finds it in
     `document.errors` and none has to guard `toJS()`. It reports a block that refers
     to itself in the same way, because its values have no end.
   - The live check, Save and Merge refuse a list entry with nothing in it
     (`findEmptyListEntry`), by line: Kubernetes would store it as an entry with
     every field unset. A written-out `null` is allowed; custom resources can use
     it. When no patch can be built because an entry lacks its merge key, the
     error names the entry (`unfinishedListEntry`).
   - "Merge changes and continue editing" is Reload & Merge, which never
     writes. It applies the draft's own edits (the two-way baseline → draft
     patch, the same family Save sends) to the live object, so a field only
     changed outside the editor keeps its live value.
     - An edit to a field the live object also changed, to a different
       value, returns a `MergeConflict` with the live YAML. This is the field
       table's conflict rule.
     - For each field where your edit was chosen, the merge request's
       baseline carries the live value, so the merge applies your edit
       instead of stopping.
     - Saving without merging also keeps others' changes to fields the draft
       did not edit, except in a list a JSON merge patch replaces whole (see
       Known Gaps).
   - A replaced object (a live uid that differs from the baseline's, or an
     `ObjectUIDMismatch` conflict from Apply) offers Copy draft and Edit the
     new object. It offers no merge (the merge refuses a different object),
     and Save is disabled.
   - Conflicts (UID mismatch, merge conflict, failed merge precondition) are
     `yamlConflict` results on the Apply, Merge and ownership-check responses,
     never errors, so the live YAML cannot reach toasts, history, or
     telemetry. Real API rejections stay errors whose status carries the field
     causes.
8. **An edit belongs to its panel, not to the mounted tab.**
   - It ends only when the user saves or discards it, or the panel closes or
     moves to another window. Showing another cluster unmounts the tab and
     keeps the edit; a save or merge already running still finishes.
   - Closing or moving the panel, its cluster, or the window asks the edit
     (`useYamlPanelGuard`), so a draft in a background cluster also blocks. The
     blocked action brings that cluster and its YAML tab forward.
   - The editor stays on screen while editing. A failed live read shows its
     error above the editor. A deleted object's panel keeps polling, so the
     recreated object is offered as a replaced object.
   - A merge replaces the draft, so the editor is locked while one runs, as it
     is during a save.
9. **Every save is verified.** The editor re-fetches the live object and
   shows a diff when its values differ from the submission's: Kubernetes
   filled in, changed, or ignored fields (a misspelled one, for example), or a
   controller or concurrent writer changed the object. The server
   keeps values only, so text the user typed is compared with the server's by
   value (`printYamlValues`); quotes, comments, key order, and number formats
   are not differences, there or in the drift check.
   Save, Reload & Merge, and post-save re-read failures are shown in the
   editor and reported through `errorHandler.handleInline`, never as a toast
   that would repeat them.

## Opening in edit mode

Edit YAML in object menus calls
`openWithObject(ref, { initialTab: 'yaml', editYaml: true })`. The edit request
(`Yaml/yamlEditRequests.ts`, keyed by panel id) is recorded only in the window
that shows the panel on its YAML tab, and panel eviction drops it:

- Opened or already shown here: `useObjectPanel` records it
  (`ObjectPanelStateContext.showObjectPanelView` for a panel already shown).
- Shown in another window (another app window or a native panel window): the
  directory focuses the panel there, and `RequestPanelView` asks that window to
  show the view and start the edit. Open Map, Open Logs, Open Events, and Open
  Shell use the same request without the edit.
- Floated into a new window on open (floating default): the view travels in the
  tab snapshot; the source forwards the unspent edit request with
  `RequestPanelView` when the window opens, before the panel leaves it.

The YAML tab starts editing through its own Edit path once it is active, may
edit, and shows the YAML; until then the request waits, and one made while
already editing is spent.

## Known Gaps (accepted)

- Deleting a field owned by another manager does not warn: SSA dry runs cannot
  express removing an unowned field. Fixing it needs managedFields analysis of
  deleted paths.
- CRD and PodDisruptionBudget list edits use JSON merge patch, which replaces
  whole arrays and ignores `x-kubernetes-list-type`; only SSA or precise JSON
  Patch fixes this. Saving an edit to such a list, including a budget's
  finalizers and owner references, drops items someone else added to it since.
  For named items the field table does not show that as a conflict.
- A list sent whole because its items share a merge key is merged with the live
  object read just before the save; a change to it in between is overwritten.
- An item with a key of its own is the same item after its second key changes. If
  someone replaces 53/UDP with 53/TCP while you edit the UDP port, saving applies
  your edit to the TCP port.
- A list that repeats one item more often than `maxItemPairs` allows (500 times) is
  merged as one value: if someone else changed it too, Merge reports a conflict and
  saving anyway writes the draft's list.
- Items that repeat their whole identity, such as an environment variable listed
  twice, are paired by their content and by the items around them (`pairItems`).
  Equal ones can stand in for each other (`pairEqualItems`).
  If you delete one repeat and change another in one edit, nothing says which is
  which, and a change someone else made to one of them can go to the other.
  If you delete one of two equal repeats while someone adds another value between
  them, that value can become the last one, which counts, without a conflict.
- When a patch touches a list that repeats a key, the API server stores the
  repeated items next to each other. For environment variables listed twice, that
  can change what a `$(NAME)` reference between them resolves to.
- A same-field change made by someone else during the edit is flagged as
  drift, but saving anyway still writes the draft's value, like kubectl edit.

## Rejected Approaches

- SSA for writes: the editor would co-own every field and break other SSA
  participants.
- Optimistic locking via rv in the patch: status-subresource churn would 409
  nearly every save on active objects. Do not "fix" the missing version check.
- Inline ownership underlines in the editor (implemented and reverted):
  controllers own most fields, so blanket decoration was unreadable. Ownership
  feedback is save-time only.

## Validation

- Backend: `go test ./backend -run 'ObjectYaml|YAMLFieldPolicy' ./backend/objectyaml`
- Frontend: Vitest over `frontend/src/modules/object-panel/components/ObjectPanel/Yaml/`
