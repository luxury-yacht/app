# Object Catalog Contract

The object catalog is the per-cluster source of truth for Kubernetes object
existence, discovery, GVK/GVR identity, resource descriptors, and namespace
metadata. Keep it `catalog-first`, not `catalog-only`: consumers project rows
from catalog identity and fetch rich payloads once identity is known. Typed
refresh rows are enrichments, not competing identity systems.

## Agent Contract

- Catalog rows are not detail, status, YAML, log, Helm, metric, or action
  payloads. Opening, navigation, diff, YAML, permissions, and actions keep
  catalog identity even when a typed view fetches richer data.
- When discovery is degraded, keep known identity and show the lower confidence
  instead of acting on ambiguous objects.
- Namespace, Kind, and API-group filters use catalog metadata, never the current
  rows. The core group's query value is `"(core)"`. API Groups is upstream of
  Kinds, and changing it invalidates the Kind selection first.
- Structural scope and pinned namespaces travel separately from user filters and
  are never a second user filter. `unfilteredTotal` keeps the structural scope.
- Catalog state in the frontend resets on a scope change before React commits, so
  old rows cannot enter the next view's replay cache.
- Custom Resources tables join objects with visible, established CRDs. When CRDs
  cannot be listed they say so, and Browse still shows readable objects.

## Lifecycle And Publication

- A catalog belongs to the refresh generation whose ingest feeds it reads. Stop
  the catalog and its bridges before those feeds. Retiring an older generation
  never stops the new catalog.
- First collection waits for the ingest stores it reads with `HasSyncedFor`, never
  raw sync, because a partition the identity cannot read never syncs. On the
  deadline, continue with what settled and retry.
- A built-in kind reports an incomplete collection until its store settles, then
  LISTs each partition without a synced watch. A runtime-discovered kind LISTs its
  pending partitions at once.
- Rejected: live-LISTing a built-in kind whose store is still syncing. It repeats the
  first LIST on large clusters and can bring back rows deleted before the sync.
- A resync keeps the published rows, counts, and facets until the replacement is
  ready, then publishes before it signals.
- Until the first full read is published, every answer carries `loading`: its rows,
  counts, and facets may be empty or partial. Readers show what came and ask again on a
  timer, because no signal arrives while auto-refresh is off. They never treat a missing
  object, kind, or namespace in it as gone. `isFinal` only says there is no next page.
- An object is missing only when `Service.LookupObject` says `Absent` or the cluster does
  not serve its kind. A kind that could not be listed is an error, never "not found".
- Rows, counts, facets, UIDs, and finalizer findings change together under one
  publication, and a query holds the read lock across all of them.
- Ingest callbacks can run with their source store locked. They never wait for the
  catalog's publication lock. On contention they queue the object's newest change; a
  whole-kind delivery queues a reread by partition, which replaces the kind's queued
  changes. Never take these locks in reverse.
- The worker takes queued work only once it holds the publication lock, and a change
  that publishes at once removes the object's queued one. Otherwise an older row could
  overwrite a newer one.
- A delete that takes the place of a queued upsert removes the catalog's row under any UID.
  That upsert would have overwritten the row, so an object recreated and deleted while the
  catalog was busy leaves nothing behind. Any other delete applies only to its own UID.
- Rejected: rereading a kind when one of its changes meets a busy catalog. The reread
  keeps the catalog busy, so the next change queues another.
  [Measured](large-data-measurements.md#catalog-changes-under-load).
- A query decodes only the rows of its page, because the open view repeats its queries
  on every signal. Read filter values and menus from the store's facet counts. Only a
  jump to one object, sent once per jump, may read every row.

## Watch-To-Query Ordering

- The ingest manager owns every watch ([data-layer](data-layer.md)). The catalog
  supplies the preferred version but never owns or stops a watch, and translates
  another served version to its own descriptor.
- Visible CRDs are watched whatever their object count. Other discovered APIs keep
  the 5,000-object threshold.
- Subscribe to runtime-discovered sources before the first collection. Built-in sinks
  register after it, off the resync loop, so a slow replay cannot delay the retry.
- Read a namespace partition from ingest only when it has synced; otherwise LIST it.
- An incomplete LIST keeps the old rows of the partitions it did not read. A
  complete one replaces its partition, even with nothing. A 403 removes that
  partition's rows and blocks its older watch until a LIST succeeds.
- A namespace without WATCH still contributes the rows it may LIST. Show the
  missing watch as an issue, not as incomplete rows.
- Check the source generation before a change and the UID before a deletion, so a
  retired source or a recreated object cannot corrupt current rows.
- A CRD change that affects discovery goes through the full resync. Routine
  metadata, schema, and status updates change only the CRD's own row.
- A kind facet is a kind at one scope. Two groups that share a kind name but not a
  scope get two facets.
- Before replacing the full resync with collecting only the affected kinds, measure a
  warm full pass at realistic object counts, API LISTs separately
  ([measurements](large-data-measurements.md#catalog-full-resync)).

## API Resources

Each discovery also publishes everything the cluster serves
(`Service.APIResources`), including kinds whose objects the catalog never
collects. The `cluster-api-resources` domain serves it as the API Resources table
and the kind panel.

- One discovery call feeds both this list and the catalog descriptors.
- A resource is `Custom` when a visible CRD defines it, and stays `Custom`, without its
  definition link, until discovery stops serving the kind. `CustomKnown` says whether
  the CRD list is complete. Until then the type is unknown, never "Built-in".
- A partial or failed discovery keeps the last known resources of the groups it
  could not read and says which those are. An object or kind is gone only when its
  group was read. A successful empty answer is authoritative.
- Every row is keyed by the CRD that defines its kind, or would. "Show in list"
  for a CRD checks the exact object through `Service.LookupObject`, and hands one
  without a row (`unlisted`) to Browse. Leaving the view cancels the pending focus.
- Explain reads the cluster's OpenAPI v3 on demand with the current credentials.
  Cached bytes are reused only after a 304, and a changed document reloads the tree
  and its descriptions together.

## Discovered Resource Families

`DiscoveredResourceFamilies` reads discovered APIs before LIST permission and
collection. A family view appears only when one of its kinds is served in that
scope, and an empty installation stays visible. `resourceFamily=<family>` is a
structural boundary that totals, facets, pages, and exports keep.

To add a family:

1. List its group, kind, and scope combinations in `backend/resourcekind/family.go`
   and regenerate the refresh contracts. Family CRDs never enter the built-in
   identity registry.
2. Update `useAvailableResourceViews`, table selection and persistence cleanup, and
   the detail descriptor
   ([custom-resource views](../frontend/custom-resource-views.md)).
3. Share decoding between rows and details in `backend/resources/<family>`. It never
   imports catalog, refresh, or gateway packages.
4. Declare actions and web links there, list them in `customresource.FamilyActions`
   and `FamilyWebLinks`, and regenerate object actions
   ([object actions](permissions.md#object-actions)).

Rules for every family:

- A reference opens only on an exact match. Without a version it needs one
  unambiguous group, kind, and scope. Anything else is display-only.
- Unknown readiness stays absent, never false. Secret contents are never read,
  except the name and server in Argo CD's labelled cluster Secrets.
- Object-map support is separate work.
- **Argo CD:** classify by group and kind, because other Argo products share the
  group. Never guess a cluster or namespace from a destination or project name.
  Managed resources link only when the catalog confirms them and
  `status.sync.comparedTo.destination` is this cluster; `spec.destination` can
  change before Argo CD compares again.
- **Flux:** managed resources come from `status.inventory` and link only while that
  inventory is this cluster's (`flux.appliedHere`).
- **cert-manager, External Secrets:** a missing or ambiguous issuer or store version
  is display-only. So are the Secret and a namespaced store in a ClusterExternalSecret
  template, which have no namespace yet. A ClusterSecretStore can open.

## Ownership And Tests

- `backend/objectcatalog`, run per cluster by `backend/refresh_object_catalog.go`.
  All GVK/GVR and scope lookups go through its resolver (`identity.go`); add no
  second table and no kind-only fallback.
- `backend/refresh/snapshot/catalog.go` serves Browse, and
  `frontend/src/modules/browse/hooks/useBrowseCatalog.ts` watches the active page
  and any separate facet query. The engine shares the catalog observation
  and delivers each result at its own address.
- A watch change needs the
  [freshness evidence](data-freshness.md#required-evidence-for-resource-source-changes).
  Prove a restricted identity through the production subsystem: permission tests
  alone do not prove that its first collection completes.
