# YAML Editing, Saving, and Field Ownership

How object YAML edits read, merge, save, and check field ownership across the backend
and object panel. Editor mechanics: [YAML editor](../frontend/yaml-editor.md).

## Ownership

- Save, validate, ownership check, merge: `backend/object_yaml_mutation.go`,
  `object_yaml_ownership.go`, `object_yaml_reload_merge.go`, `object_yaml_shared_keys.go`
- GVK-strict read and resolution: `backend/object_yaml_by_gvk.go`,
  `object_yaml_resolver.go`
- Field policy: `backend/objectyaml/field_policy.go` and `field-policy-contract.json`,
  which the frontend imports. Change the Go rules and the JSON together.
- Edit transaction and its state: `yamlTransaction.ts` and `yamlEditSession.ts` under
  `ObjectPanel/Yaml/`

## Saving

- **Saves are patches like kubectl edit's, never server-side apply.** The patch is the
  difference between the editor baseline and the draft: strategic merge for kinds
  in client-go's scheme, JSON merge patch for PodDisruptionBudgets and every other kind
  (custom resources, CustomResourceDefinitions, APIServices).
- **`resourceVersion` is not enforced.** The patch never carries it, and patches of only
  the edited fields already merge with other people's edits to other fields.
- **Identity is checked, not trusted.** The live UID must match the one being edited, and
  a patch may not change `apiVersion`, `kind`, `metadata.name`, or `managedFields`.
- **The field policy is the only source for field handling:** what is rejected, stripped,
  preserved, protected in the editor, and ignored when comparing. One exception:
  `sanitizeForUpdate` keeps its own list of fields to strip for merges and the ownership
  check, so update it too.
- **The ownership check only advises.** It is a server-side apply dry run of the live
  object with this save's edits, never the whole draft, whose stale fields would look
  like edits. If it fails, the failure is reported without a toast and the save goes on.
  It must never block saving.
- **Every save is verified.** The editor reads the object again and shows a diff when its
  values differ from what was submitted.
- Labels and annotations are patched entry by entry, even when the draft leaves them out,
  so an entry added elsewhere survives. Any other map or list the draft leaves out is
  removed whole, with entries added since. If someone else changed it, Merge reports a
  conflict; the field table does not.
- A strategic merge patch finds a list item by its merge key alone, but some lists may
  repeat one (53/TCP and 53/UDP). Those lists are merged here and sent whole. Keep the
  draft's order, and put an item added elsewhere behind the item it follows in the live
  object: `$(NAME)` in an environment variable sees only the variables before it.

## Reading and comparing YAML

- Parse and print object YAML only through `kubernetesYaml.ts`; use the `yaml` package
  directly only for its node types and helpers. `kubernetesYaml.ts`
  reads text as the API server does (YAML 1.1), and prints strings so the server reads
  them back unchanged.
- Whole numbers stay exact on both sides: BigInt in the frontend, which `JSON.stringify`
  rejects, and `parseYAMLToUnstructured` in the backend. A plain Go map or a JavaScript
  number rounds them past 2^53, and a save would store the rounded value.
- The drift check and the check after a save compare by value, never by text. Quotes,
  comments, key order, and number formats are not differences, because the server does not
  keep them. The unsaved-edit check compares text, so a typed comment still blocks closing.
- `parseKubernetesYaml` reports text that is valid YAML but has no usable value as a
  document error, so callers check `errors` and need not guard `toJS()`.
- The live check, Save, and Merge refuse an empty list entry, which Kubernetes would
  store with every field unset. A written-out `null` is allowed.

## Drift and conflicts

- **Drift is watched, never enforced.** The tab keeps its `object-yaml` lease while it is
  active, also while editing. Live snapshots never touch the draft or its baseline.
- An unsaved edit is the draft against its baseline, never against the live object.
  Drift is live content against the baseline, ignoring status and server-managed fields.
- A conflict is a field that both the draft and someone else changed, to different
  values. Save and Merge wait until the user picks a value for each. A pick holds only
  while the live value is unchanged and the draft still has that value (theirs) or another
  one (yours).
- The backend merge applies the same rule and returns a conflict with the live YAML. Change
  `compareDriftFields` and `buildReloadMergePatch` together.
- Taking the external value and then going back leaves no block behind that the draft did
  not have. An empty one can mean something else, such as a selector matching everything.
- The field table shows values in full, wrapped and never truncated, because the choice
  needs both in view.
- **Merge never writes.** It applies the draft's own edits to the live object, so fields
  changed only elsewhere keep their live value. Where the user picked their own value,
  the request's baseline carries the live one, so the merge does not stop on it.
- A replaced object (a different UID) offers Copy draft and Edit the new object. It
  offers no merge, and Save is disabled.
- Conflicts are `yamlConflict` results, never errors, so the live YAML cannot reach
  toasts, history, or telemetry. Real API rejections stay errors with their field causes.

## Edit lifetime

- **An edit belongs to its panel, not to the mounted tab.** It ends only on save, discard,
  or when the panel closes or moves to another window. Showing another cluster unmounts
  the tab and keeps the edit; a save or merge already running finishes.
- Closing or moving the panel, its cluster, or the window asks the edit first
  (`useYamlPanelGuard`), so a draft in a background cluster also blocks.
- The editor stays on screen while editing. A failed live read shows its error above it.
  The panel of a deleted object keeps polling, so a recreated one is offered as replaced.
- The editor is locked during a save or merge, because a merge replaces the draft.
- Save, merge, and re-read failures show in the editor and go through
  `errorHandler.handleInline`, never a toast that repeats them.

## Opening in edit mode

Edit YAML in object menus calls
`openWithObject(ref, { initialTab: 'yaml', editYaml: true })`. The edit request
(`Yaml/yamlEditRequests.ts`) is recorded only in the window that shows the panel on its
YAML tab. When another window shows it, `RequestPanelView` asks that window, as Open Map,
Open Logs, Open Events, and Open Shell also do. When the panel floats into a new window,
the source forwards the unspent request before the panel leaves it. The request waits
until the tab is active, shows the YAML, and may edit.

## Known Gaps (accepted)

- Deleting a field owned by another manager does not warn: SSA dry runs cannot express
  removing an unowned field. Fixing it needs managedFields analysis of deleted paths.
- List edits on kinds that take a JSON merge patch replace the whole array and ignore
  `x-kubernetes-list-type`; only SSA or a precise JSON Patch fixes this. Saving drops
  items someone else added to that list since, including a budget's finalizers and owner
  references. For named items the field table does not show that as a conflict.
- A list sent whole is merged with the live object read just before the save; a change in
  between is overwritten.
- An item with a key of its own is the same item after its second key changes. If someone
  replaces 53/UDP with 53/TCP while you edit the UDP port, your edit goes to the TCP port.
- A list that repeats one item more than `maxItemPairs` allows (500 times) is merged as
  one value: if someone else changed it too, Merge reports a conflict and saving anyway
  writes the draft's list.
- Items that repeat their whole identity, such as an environment variable listed twice,
  are paired by content and neighbours. If you delete one repeat and change another in
  one edit, someone else's change to one of them can go to the other. If you delete one
  of two equal repeats while someone adds another value between them, that value can
  become the last one, which counts, without a conflict.
- When a patch touches a list that repeats a key, the API server stores the repeats next
  to each other. For environment variables listed twice, that can change what a `$(NAME)`
  reference between them resolves to.
- A same-field change made by someone else is flagged, but saving anyway writes the
  draft's value, like kubectl edit.

## Rejected Approaches

- SSA for writes: the editor would co-own every field and break other SSA participants.
- Optimistic locking through `resourceVersion`: status churn would 409 nearly every save
  on active objects. Do not "fix" the missing version check.
- Inline ownership underlines in the editor (implemented and reverted): controllers own
  most fields, so blanket decoration was unreadable. Ownership feedback is save-time only.

## Validation

- Backend: `go test ./backend/objectyaml ./backend`; most tests are in
  `backend/object_yaml*_test.go`
- Frontend: Vitest over `ObjectPanel/Yaml/`
