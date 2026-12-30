# Large Data Measurements

Dated evidence for the stated fixture (Apple M2 Max / arm64 unless noted), not a
system-wide guarantee. Use when measuring scale or reconsidering a recorded
decision. Shared contracts live in [large data](large-data.md).

## Current Browse Budget

Synthetic catalog benchmark, 2026-05-31:

| Rows | First page | Cursor page | Per-cluster index residency |
| ---: | ---: | ---: | ---: |
| 100k | 4.32 ms, 160 KB | 7.07 ms, 151 KB | 26.75 MB |
| 250k | 11.45 ms, 161 KB | 17.67 ms, 151 KB | 66.80 MB |

Three 100k clusters: 80.19 MB aggregate index residency.

- Anchored jump (`BenchmarkStoreQueryAround`, limit 50, 2026-07-06): one counted
  O(rank + limit) walk per user-initiated jump. 100k: 3.24 ms at rank N/2,
  6.92 ms at N-1; 250k: 14.35 ms / 33.16 ms. The deep worst case exceeds the
  page-serve budget (b-tree iteration costs more per entry than the flat scan);
  accepted for a one-shot jump.
- Per-Build page turn (`BenchmarkPerBuildPageTurn`, 100k, 2026-07-06): uncached
  618.9 ms; single-slot store cache hit 0.024 ms; churn (version bump per
  request) 627.6 ms. The cache helps quiet domains only, by design; its key is
  the domain's refetch identity (source version watermark + metric revision +
  matched-set inputs).

## Resource-Row Efficiency Measurements

Ref-only rows (one complete `ref`, no flat identity copies) versus the prior
shape (commit `eb5edf70`), 2026-07-21. Producer benchmark
`BenchmarkRepresentativeResourceRowWireEncode`
(`backend/refresh/snapshot/resource_row_wire_benchmark_test.go`), 1,000-row
JSON array:

| Family | Before | Ref-only | Reduction |
| --- | ---: | ---: | ---: |
| Config | 372,001 B | 244,001 B | 34.4% |
| Events | 787,894 B | 656,894 B | 16.6% |
| Pods | 598,001 B | 492,001 B | 17.7% |
| Workloads | 605,001 B | 472,001 B | 22.0% |
| Nodes | 703,001 B | 608,001 B | 13.5% |
| Custom resources | 642,001 B | 462,001 B | 28.0% |

- Frontend (`canonicalResourceRowWire.bench.ts`, 1,000 rows): static (catalog)
  parse and validation 0.492 ms, plus whole-row sharing 1.019 ms; dynamic
  (Nodes) parse, validation, and ref-only sharing 1.433 ms. The fixtures
  differ; on identical rows (`structuralShareResourceRows.bench.ts`) whole-row
  comparison costs 0.579 ms and ref-only 0.375 ms. Retained heap for 100,000
  Config rows: 29.21 → 18.74 MB p50 (row storage only, not total app heap).
- Rendered surfaces: static Browse (250 rows) and Config (11 rows) recorded
  zero ref changes across two applies (7.47 / 5.28 ms average render);
  metric-bearing Nodes (19 rows) recorded 16 ref changes across 18 applies
  (23.84 ms). This is why dynamic families use ref-only sharing.
- Custom metadata (2026-08-25): one small label adds ~45 B per metadata-bearing
  row, ~11.25 KB per 250-row page. A small-value fixture, not a maximum.
- Rejected: best-speed gzip, response compression middleware, and page
  dictionaries. At 1,000 rows gzip shrank Events to 48,921 B, Pods to 16,333 B,
  and custom resources to 16,396 B, but raised encode time from 0.68–0.86 ms to
  1.42–2.02 ms and allocations from 0.50–0.68 MB to 1.77–2.39 MB; ref-only
  payloads meet the target without CPU, allocation, protocol, or version-skew
  costs.

## Catalog full resync

Local Kind, 2026-09-22: production ingest and catalog with real clients, 10,000
extra Widget CRs, default catalog options. A CRD short-name change triggered a
warm full resync publishing 10,336 objects across 64 resource types in 155 ms
(385 ms update-to-publication), with 29 non-CRD LISTs, 64 permission reviews,
two discovery requests, and no custom-resource LIST. This supports the shared
full-resync contract for this fixture only; remote clusters and aggregated
extension APIs were absent. Re-measure them before justifying partial
recollection.

## Catalog changes under load

Local Kind, 2026-12-29: production macOS build, one cluster with 10,229 Pods on fake
nodes opened through several contexts, pausing turned off for the background case.
Each restart replaces a Deployment's 4 Pods. App CPU over 12-16 s, as a percentage of
one core. "Before" reread a kind whenever one of its changes met a busy catalog;
"after" queues the change.

| Clusters | Restarts/s | Before | After |
| --- | ---: | ---: | ---: |
| 3 in the background | 1 | 470% | 33% |
| 3 in the background | 5 | 502% | 82% |
| 1 in view | 1 | 174-188% | 151-165% |
| 1 in view | 5 | 189-198% | 213-223% |

The cluster in view did not improve, because every catalog query also decoded all
published rows (26,372 here), and the open view repeats its queries on each catalog
signal. Queries now decode only their page. Same setup, one cluster in view, two runs
each, both versions queueing changes:

| View | Restarts/s | Decodes every row | Decodes its page |
| --- | ---: | ---: | ---: |
| Overview | 1 | 126-205% | 34% |
| Overview | 5 | 195-196% | 61% |
| Browse, one namespace | 1 | 303-314% | 61-63% |
| Browse, one namespace | 5 | 291-295% | 110-112% |

What remains in Browse is mostly counting: totals and menus still check every row's
filter values, 53% of the CPU samples at 5 restarts/s. Remote clusters were not measured.

## Memory of open clusters

Local Kind, 2026-12-29: production macOS build, one cluster with 10,229 Pods opened through
several contexts, default limits unless noted. One run each. A cluster with 1,049 Pods held
about 55 MiB.

| | Pause as shipped | Full teardown for every pause |
| --- | ---: | ---: |
| Live heap: one live cluster | 351 MiB | 351 MiB |
| Added by each paused cluster | about 200 MiB | about 0 |
| Rows in Browse after opening a paused cluster | 1.5 s | 1.1 s |
| Read from the cluster on return | about 140 MiB | 0.15 MiB |

The teardown column is a scratch build. In it, the all-clusters views lost paused clusters
after a window reload, and a view not opened before stayed on "Loading" while the cluster was
unreachable.

Time from switching to a cluster until an object created just before the switch appeared:

| | Stayed live | Was paused |
| --- | ---: | ---: |
| 10,229 Pods | about 0.1 s | 1.3-2.0 s |
| 1,049 Pods | under 0.1 s | 1.1-1.6 s |
| 10,229 Pods, 150 ms added to each request | about 0.1 s | 3.3-3.9 s |
| 1,049 Pods, 150 ms added to each request | not measured | 2.6-3.6 s |

Background clusters under the default settings (2 in the background, 25% of memory), with a pretend
memory size. "In use" is the Go heap after a collection, about 1.3-1.5 times the live data:

| Computer | Open | Background clusters | In use |
| --- | --- | --- | ---: |
| 4 GB | 3 with 10,229 Pods | both paused, one at a time | 1,089 MiB |
| 8 GB | 3 with 10,229 Pods | both live | 1,404 MiB |
| 16 GB | 3 with 22,429 Pods | both live | 2,726 MiB |
| 16 GB, 12% | 3 with 22,429 Pods | both paused, one at a time | 2,301 MiB |

Before this rule, two clusters with 10,229 Pods passed a fixed 1 GiB budget, and the
background one paused and reloaded every 20 s. Larger clusters, remote clusters, Windows, and
Linux were not measured.
