# Refresh Domain Wiring

The wiring steps for a refresh domain, scope, generated payload, permission gate, or
streamed table. Rules live in [refresh-system](../../../../docs/architecture/refresh-system.md)
and, for signals,
[data-freshness](../../../../docs/architecture/data-freshness.md).

## Backend

| Concern | Code landmarks |
| --- | --- |
| Per-cluster construction and readiness | `backend/refresh_setup.go`, `backend/refresh/system/manager.go` |
| Cluster connect, reconnect, and subsystem swaps | `backend/refresh_connect.go`, `backend/refresh_subsystems.go` |
| Teardown and auth recovery | `backend/refresh_recovery.go` |
| Domain registration | `domainRegistrations()` in `backend/refresh/system/registrations.go` (dependencies set order) |
| Owned reflectors (feed) | `backend/refresh/ingest/manager.go`; readiness hub in `backend/refresh/system/ingest_hub.go` |
| Snapshot builders | `backend/refresh/snapshot` |
| Per-cluster streams; aggregate routing | `backend/refresh/system/streams.go`; `backend/refresh_setup.go` |
| Handler publication | `backend/refresh_transport.go`; `internal/bootstrap` registers streams before the sole Wails service |
| Manual refresh | `/api/v2/refresh/{domain}` in `backend/refresh/api/server.go`, `ManualQueue` in `backend/refresh/types.go` |
| Telemetry; catalog lifecycle | `backend/refresh/telemetry/recorder.go`; `backend/refresh_object_catalog.go` |

1. Add the authored entry (category, timing, orchestrator,
   diagnostics, source clocks, stream, `refreshPayloadType`, and a
   `scopeContract` with selectors, query mode, and canonical valid/invalid
   example tails) to `backend/refresh/domain/refresh-domain-contract.json`.
   Producers build its scopes with the scope codec, never by hand.
2. Register backend-owned DTOs/enums in
   `backend/internal/genrefreshcontracts/registry.go`, run
   `mise exec -- go generate ./backend`. Keep only frontend-owned reducer state in
   `frontend/src/core/refresh/types.ts`.
3. Declare the domain's resources in `backend/refresh/domainpermissions/spec.go`, which the
   runtime policy, registration, and streams share. A kind added to an existing table goes
   there too. Then pick a registration style: `direct` (runtime policy only), `list` (takes
   its checks from that spec), or `listWatch` (declares its own list and watch checks, with an
   optional list-only fallback).
4. A denied domain registers through `RegisterPermissionDeniedDomain`, and one whose check the
   cluster did not answer through `RegisterUnansweredDomain`. Neither is skipped
   (`backend/refresh/system/permission_gate.go`).
5. Change frontend mappings, manual refresh behavior, diagnostics, and stream
   descriptors in the same change; the shared contract and parity tests keep
   them synchronized.

## Streamed tables

- A kind declares `Stream` in its descriptor. Give the domain's maintained store a
  publication (`backend/refresh/snapshot/store_doorbell.go`) with its row scopes and any
  derived domain whose serve-time join reads it. Never register a separate handler or
  sink that rings; it can ring before the store holds the change.
- Projection descriptors (`backend/refresh/resourcestream/projection_descriptors.go`) are
  metadata that contract tests check. Update them with the contract.
- Add snapshot/stream parity (`backend/refresh/snapshot/parity_test.go`) for
  each domain or an explicit justified exclusion; every new summary field
  needs a population assertion.
- Typed table payloads embed the normalized query envelope.

## Frontend

| Concern | Code landmarks (under `frontend/src/core/refresh`) |
| --- | --- |
| Timing | the contract's `frontend.timing`, read through `domainRegistry.ts` |
| Domain registration and orchestration | `domainRegistrations.ts`, `orchestrator.ts` |
| Leases, polls, signal refetch, manual refresh | `orchestrator.ts`, per-scope state in `refreshRuntime.ts` |
| Streams (keep each concern in its module) | `streaming/resourceStreamDomains.ts`; connection lifecycle `resourceStreamConnection.ts`; subscription state `resourceStreamSubscriptions.ts`; wire reducer `resourceStreamProtocol.ts`; resync and effects `resourceStreamManager.ts` |
| Diagnostics config | `components/diagnostics/diagnosticsPanelConfig.ts` |

- Snapshot leases refetch on their doorbell in the orchestrator; consumers add
  no signal hook. Query-backed consumers, Browse included, reread their page on
  `useQueryStreamSignal`. Contexts do not copy domain rows; query-backed tables own
  their data and base-scope lease.
- Validate the changed domain's state in the Diagnostics panel.
