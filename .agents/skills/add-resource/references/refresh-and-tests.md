# Catalog, Refresh, Map, and Validation

## Tables and live updates

- Identify the table's [projection path](../../refresh-subsystem/references/domain-wiring.md#streamed-tables)
  before choosing a kind facet. Check [table and column consumers](../../../../docs/architecture/ownership.md#add-a-table-or-column)
  of the row DTO.
- Follow [domain wiring](../../refresh-subsystem/references/domain-wiring.md) for the
  snapshot builder, registration, permission gates, generated types, change signals,
  diagnostics, and frontend mappings. Frontend stream domains derive from the generated
  contract; never hand-add one.
- Use the browse-tables skill for substantial table behavior.

## Object map and catalog priority

- Use the object-map skill when the kind adds graph nodes or edges.
- Catalog rules are in [catalog](../../../../docs/architecture/catalog.md). Change
  `streamingResourcePriority` in `backend/objectcatalog/service.go` only with evidence that
  the kind needs earlier catalog availability.

## What to test

- Kind and model: identity, status, facts, links, and relationships.
- Details: the happy path, a relevant error, frontend typecheck, Overview render, and drift
  check.
- Table: snapshot, permission denial, table specs, and diagnostics.
- Stream: registration, single-cluster scope, update and delete, and snapshot parity.
- Object map: backend graph cases, and frontend model, render, and navigation specs.
