# Product Decisions

What Luxury Yacht is for, and ideas that were considered and turned down. Decisions about one
subsystem live in its owning doc. Settled structural questions are in
[settled findings](settled-findings.md).

## Principles

- **Nobody should need a second tool.** Judge a gap by the admin task it sends elsewhere
  (kubectl, helm, argocd), how often, and how badly. The app is free, so matching or beating
  another tool is never a reason by itself.
- **Clusters are changed through infrastructure as code.** The app deliberately has no object
  creation, manifest apply, or Helm install, upgrade, or values editing. Prefer features that
  help people see, understand, and verify a cluster, or that tell the IaC tool to act (Argo CD
  Refresh, Flux Reconcile). Existing actions (restart, scale, drain, delete, rollback, Edit
  YAML) stay.
- **If a kubeconfig works with kubectl, it works here.** One that kubectl accepts and the app
  refuses is a bug, however rare ([known differences](architecture/multi-cluster.md)).
- **Security means configuration.** The app points out workloads that break good practice
  ([Best Practices](architecture/best-practices.md)). It does not scan images or CVEs.
- **Quiet by default.** Show nothing that is almost always there: no badge that never clears,
  no decoration on every line, no control at rest for a rare operation. The Attention badge
  counts deliberate states too, a known exception ([to-do](todo.md)).

## Turned Down

Do not propose these again unless the reason changes.

| Idea | Why not |
| --- | --- |
| Scanner for deprecated or removed APIs (November 2026) | Helm-only coverage was too narrow. Live objects record the version in `managedFields` and the last-applied annotation, but intake drops both, so full coverage meant changing the intake of every kind for a few upcoming removals. |
| Choosing a namespace in the header or as a sidebar scope instead of the namespace tree, or adding a filter and pins to the tree (September 2026) | All three were prototyped; none was an improvement. |
| Stale-data banners, tab badges, or dimmed tables when a cluster is unreachable (June 2026); a word, chip, or different shape in the header (December 2026) | Inside a cluster's own views the header indicator is the only signal, and tables keep their last data. Its color shows that there is a problem, and hovering explains it. An authentication failure is different and has its own overlay. |
| Always-visible checkboxes, or batch actions in the toolbar (November 2026) | Batch work is rare, so at rest it gets one toolbar button. |
| A Verbs column in API Resources, or a summary of kinds in Browse (November 2026) | Browse lists objects, not descriptions of kinds. API Resources describes kinds, in one table without verbs. |
| Naming the namespaces a table could not read (December 2026) | An ordinary table says in its footer how many namespaces or which kinds are missing, and never which namespaces. Best Practices and Identities name them because their findings depend on them. |
| A `Partial` chip, a toolbar icon, or a marked total for missing data (December 2026) | The chip felt out of place, and none of the three says what is missing without hovering. The note in the table's footer does. |
| One flat Cost table with a summary strip (December 2026) | It did not look like the rest of the app. Cost is a sidebar group whose totals sit in each table's footer. |
| Pricing GKE Autopilot (December 2026) | It bills by pod request from a separate price catalog. Not worth building yet. |
| A second pane under Workloads and Nodes, a Pods dock tab, or favorites that save several panes (October 2026) | The split pane was built and removed. A row opens its Pods in place, and a favorite saves one view. |
| Restyling the Pods under a row: tiles, status dots or bars on the row, a peek card, an inset card, or drilling in with a breadcrumb (October 2026) | Mocked up; none was better than the nested table. |
| Adding single kubeconfig files in Settings (December 2026) | Zero-touch setup means reading whole folders, so new kubeconfigs appear without anyone adding them. |
| Exporting installation metrics, or a registry of installs (October 2026) | Counts inside Sentry's 30 days are enough. |
| Code signing for Windows (December 2026) | Windows builds ship unsigned. SignPath's free certificate never arrived (November 2026), and a paid one, from about $10 a month, is not worth it for the share of downloads that are for Windows, about 11%. |
| Darkening, lightening, or tinting a custom accent so that text on it is readable (December 2026) | The accent stays the color the user picked. Only the text on it changes, to white or near-black. |
| Chevrons or counts on sidebar section headings (December 2026) | Current headings kept. Ideas for organizing the app should regroup its data, not restyle the sidebar. |

**Appearance and theming review (October 2026).** These were looked at and accepted as they
are:

- colliding kind-badge colors, uppercase status chips, unlabelled header status dots, and small
  spacing drift;
- the toolbars and column widths of nested Pods tables.
