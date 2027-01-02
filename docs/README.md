# Agent Documentation

These docs help agents change Luxury Yacht correctly. Keep them short,
contract-focused, and cheaper to maintain than re-reading the code. A durable
doc answers: which invariant must not break, who owns it, where to start, and
what to validate. It is not for implementation inventories, UI walkthroughs,
completed plans, or test lists that `rg` can find.

Start with [Architecture in five minutes](architecture/ownership.md) for the
owner, implementation path and a regression example. Use the matching question
below for the detailed contract. Within a long document, read its shared
invariants and the sections selected by the task. Follow links only when the
changed producer/consumer path needs that contract; links are not a recursive
reading checklist.

## Reading a section

A Markdown fragment names a heading; it does not limit a file read. For a link
such as `gridtable-columns.md#column-definitions`, list headings with
`rg -n '^#{1,6} ' docs/frontend/gridtable-columns.md`. Find the target heading and
the next heading at the same or higher level, then use `sed -n 'START,ENDp'` with
the start line through the line before that next heading (or EOF) to read only
that section, including its subsections. Read shared invariants when first
entering the subsystem; expand only for affected contracts. Small documents can
be read in full.

## Product

| Question | Start here |
| --- | --- |
| What is the app for, and which ideas were already turned down? | [product-decisions.md](product-decisions.md) |
| Which structural changes are already settled? | [settled-findings.md](settled-findings.md) |
| Which gaps and postponed work are already known? | [todo.md](todo.md) |

## Architecture Contracts

| Question | Start here |
| --- | --- |
| How is the backend decomposed into services, and which dependency directions are allowed? | [architecture/backend-services.md](architecture/backend-services.md) |
| How is cluster data isolated? | [architecture/multi-cluster.md](architecture/multi-cluster.md) |
| How does a per-cluster namespace scope ("accessible namespaces") change data paths? | [architecture/namespace-scope.md](architecture/namespace-scope.md) |
| How does the cluster Identities view derive User/Group subjects? | [architecture/cluster-identities.md](architecture/cluster-identities.md) |
| How does service account Details show what the account can do, and why? | [architecture/service-account-permissions.md](architecture/service-account-permissions.md) |
| What do the Best Practices view and Details section check, and how are Services, budgets and namespace levels joined? | [architecture/best-practices.md](architecture/best-practices.md) |
| Where do the API Resources table and Explain get their data? | [architecture/catalog.md](architecture/catalog.md#api-resources) |
| When should retained data paint, refresh, stream, poll, or create background work? | [architecture/data-freshness.md](architecture/data-freshness.md) |
| How do refresh domains, snapshots, streams, and scopes work? | [architecture/refresh-system.md](architecture/refresh-system.md) |
| How does the backend store, ingest, and serve table data (store, ingest, governor, delivery)? | [architecture/data-layer.md](architecture/data-layer.md) |
| How should resource utilization metrics be read and refreshed? | [architecture/resource-metrics.md](architecture/resource-metrics.md) |
| How are node prices looked up and shared among pods for cost data? | [architecture/cost-data.md](architecture/cost-data.md) |
| What owns object existence and GVK/GVR identity? | [architecture/catalog.md](architecture/catalog.md) |
| What owns object refs, status, facts, and links? | [architecture/shared-resource-model.md](architecture/shared-resource-model.md) |
| How is per-kind behavior declared and dispatched, and where does the kind vocabulary live? | [architecture/resource-kind-registry.md](architecture/resource-kind-registry.md) |
| Where should cross-layer contracts live? | [architecture/shared-contracts.md](architecture/shared-contracts.md) |
| Who owns settings schema, preference persistence, rollback, and runtime effects? | [architecture/app-preferences.md](architecture/app-preferences.md) |
| How should frontend reads reach backend data? | [architecture/data-access.md](architecture/data-access.md) |
| How do permission gates and action capabilities work? | [architecture/permissions.md](architecture/permissions.md) |
| How are auth failures represented and recovered? | [architecture/auth.md](architecture/auth.md) |
| How is Sentry error reporting configured and bounded? | [architecture/error-reporting.md](architecture/error-reporting.md) |
| How do Wails startup, readiness, windows, chrome/menus, single-instance launches, quit/shutdown, Factory Reset, and the shared panel-workspace directory work? | [architecture/application-lifecycle.md](architecture/application-lifecycle.md) |
| What are the large-data table rules (table modes, typed queries, paging, producers, budgets)? | [architecture/large-data.md](architecture/large-data.md) |
| How do YAML edits save, merge, and check field ownership? | [architecture/yaml-editing.md](architecture/yaml-editing.md) |

## Frontend Contracts

| Question | Start here |
| --- | --- |
| Where should frontend code live? | [frontend/component-structure.md](frontend/component-structure.md) |
| How are Global and per-cluster workspaces separated? | [frontend/navigation.md](frontend/navigation.md) |
| How should shared tables be built? | [frontend/gridtable.md](frontend/gridtable.md) |
| How should dedicated CRD-family tables and overviews be presented? | [frontend/custom-resource-views.md](frontend/custom-resource-views.md) |
| How should object age text update? | [frontend/live-age.md](frontend/live-age.md) |
| How are shortcuts and focus owned? | [frontend/keyboard.md](frontend/keyboard.md) |
| How should blocking modals work? | [frontend/modals.md](frontend/modals.md) |
| How do shared tabs and tab dragging work? | [frontend/tabs.md](frontend/tabs.md) |
| How do docked/floating object panels work? | [frontend/dockable-panels.md](frontend/dockable-panels.md) |
| How should shared YAML editors work? | [frontend/yaml-editor.md](frontend/yaml-editor.md) |
| How do frontend tests run the app's real state? | [frontend/test-harness.md](frontend/test-harness.md) |
| How are Biome rules and exceptions governed? | [frontend/biome.md](frontend/biome.md) |
| How are Sonar findings remediated without regression? | [frontend/sonar.md](frontend/sonar.md) |

## Workflow Contracts

| Question | Start here |
| --- | --- |
| Which recurring implementation mistakes must agents prevent? | [workflows/common-mistakes.md](workflows/common-mistakes.md) |
| Which checks enforce the architecture and how do I run them? | [workflows/architecture-checks.md](workflows/architecture-checks.md) |
| Which tests are worth adding or retaining? | [workflows/testing.md](workflows/testing.md) |
| What evidence does finished work need? | [workflows/completion.md](workflows/completion.md) |
| How do local Kind clusters, restricted credentials, and optional stress workloads work? | [workflows/kind-clusters.md](workflows/kind-clusters.md) |
| How does the object map work? | [workflows/object-map.md](workflows/object-map.md) |
| How are live operations tracked and cleaned up? | [workflows/operation-lifecycle.md](workflows/operation-lifecycle.md) |
| How do shell exec and debug containers work? | [workflows/shell-debug.md](workflows/shell-debug.md) |
| How are files copied to and from containers? | [workflows/file-copy.md](workflows/file-copy.md) |
| How are application updates discovered, authenticated, published, applied, and recovered? | [workflows/application-updates.md](workflows/application-updates.md) |
| Which logs doc applies? | [workflows/logs/overview.md](workflows/logs/overview.md) |
| How do I diagnose a frozen backend (views stuck loading, suspected deadlock)? | [goroutine-dump](../.agents/skills/native-check/references/goroutine-dump.md), in the native-check skill |

## Maintenance Policy

- Keep each durable doc under roughly 150 lines unless the extra detail prevents
  repeated mistakes. That is a guide: no check enforces it, and no real rule is cut
  to reach it. State each rule once, in its owning doc, and link to it
  elsewhere. Never restate root `AGENTS.md` (always loaded) or the scoped
  `backend/AGENTS.md` / `frontend/AGENTS.md`.
- **Docs or skills:** rules, decisions, known gaps, and commands people run belong in
  docs. A skill holds the steps an agent follows for one kind of task, and links to those
  docs. Never leave a rule about the app or its code only in a skill: an agent that does
  not open it never sees it. Rules for the skill's own steps stay with them.
- Keep entry rules and skill bodies focused on shared invariants and task
  routing. Put substantial conditional steps in the skill's references. Add a route
  block when it selects a meaningful subset or redirects to another file, not merely to
  repeat the document's headings.
- Run `mise exec -- wails3 task qc:docs` after changing Markdown links or
  headings. It checks local link targets and heading anchors in versioned and
  untracked, non-ignored Markdown; external URLs, code-span paths, and dynamic
  release-template destinations are excluded. Code comments also cite docs by
  path and heading text (`git grep -n 'docs/.*\.md' -- ':!*.md'`); keep those
  targets or update the comments.
- Prefer links to owning code over copied implementation detail. When a test or shared
  contract comes to enforce something, leave only the rule.
- When condensing docs, pick them by padding, not length, and check the sentences
  you keep against the code too. Before deleting a fact because another doc has it,
  open that doc. Afterwards, have a reviewer who did not do the cutting compare old
  and new, once every edit is finished.
- Do not index plans here; `docs/plans/` holds only active plans.
