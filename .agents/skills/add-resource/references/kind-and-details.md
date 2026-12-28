# Kind, Identity, Model, and Detail Steps

Rules live in [resource-kind-registry](../../../../docs/architecture/resource-kind-registry.md)
and [shared-resource-model](../../../../docs/architecture/shared-resource-model.md).

## Per-kind package (`backend/resources/<kind>/`)

- `identity.go`: the kind's one `resourcekind.Identity`.
- `descriptor.go`: one `kindspec.Descriptor` with only the facets the kind supports.
  `Display` is required. Register it once in `backend/kind/kindregistry/registry.go`.
- `model.go` and `facts.go`: status presentation, typed facts, and `ResourceLink`
  relationships on `backend/resourcemodel` primitives. Details, rows, events, links, and
  graph nodes project this model instead of deriving their own.
- `dto.go`: the detail wire shape. Fragments shared across kinds stay in
  `backend/resources/types`.

## Built-in identity

- Add `<kind>.Identity` to `BuiltinResources` in
  `backend/resourcecontract/builtin_resources.go`, which seeds the catalog, and the matching
  row to `builtin-resource-identities.json` beside it, which the
  [frontend lookup](frontend-surfaces.md#built-in-gvk-capabilities-and-yaml) reads. A test
  keeps the two equal.
- Never add CRDs or custom resources; discovery supplies their group and version.

## Detail service

- `details.go` takes `common.Dependencies` and uses its context, cluster ID, and clients. It
  never builds a client or uses an unscoped background context.
- Find related objects through Kubernetes relationships or selectors, and return a
  display-ready `<Kind>Details`. Raw, sensitive, or tab-specific payloads stay detail-only.
  Embed `restypes.StatusProjection` when the kind has a primary status.
- Declare `appbinding.go` like `backend/resources/deployment/appbinding.go`, attach it to the
  descriptor, and run `mise exec -- go generate ./backend`. Never hand-edit the generated
  dispatch.
- Add a `detailFetcherVersionPins` entry (`backend/object_detail_provider.go`) only when the
  built-in contract lists the kind under more than one version.
- Never add a per-kind fallback to `backend/refresh/snapshot/object_details.go`.
- `go generate` does not write the Wails bindings. After DTO changes, run
  `mise exec -- wails3 task qc:bindings`, which prints the command that regenerates them when
  they are stale, then run the frontend typecheck.

## Tests

Cover identity, status, facts, relationships, service output, and at least one retrieval or
error boundary, using `backend/testsupport`.
