# Cost Data

Cost data is a live run-rate estimate: each node's public list price in USD per
hour, shared among the pods scheduled on it. There is no history, and no
discounts (Reserved Instances, Savings Plans, sustained or committed use,
negotiated rates) apply. A day is 24 hours and a month 730.

Providers and their credentials are settings ([app-preferences](app-preferences.md)).
When a loaded report is reused or read again is in
[data-freshness](data-freshness.md#retention-and-leases).

## Starting points

- `backend/resources/nodes/pricing.go`: which nodes are list-priced, on which
  cloud, and at which capacity (on demand or Spot).
- `backend/costdata/`: the allocation calculator and each cloud's price lookup.
- `backend/cluster_cost_report.go` and `backend/node_cost_service.go`: the
  cluster report and Node Overview estimate, provider resolution, and pricing
  issues.

## Invariants

- Prices come only from documented cloud pricing APIs, never from files behind
  pricing web pages.
- A cluster is priced on one cloud: the first, in Settings' cloud order, with a
  node it can price. Nodes of other clouds stay unpriced. Only that cloud's
  provider (the cluster's explicit one, or the cloud's first) prices it; a
  provider for another cloud leaves the cluster unconfigured.
- **Read order:** namespace scope, then nodes, then the provider's price lookup, then
  pods. Unsupported and unconfigured reports, and credentials that fail before the first
  price request, therefore never list pods. GCP's price list also loads before pods; AWS
  and Azure prices are read after them. A cluster with a namespace scope is never read cluster-wide, and the scope is
  checked again just before pods are listed.
- A report needs cluster-wide `list` on nodes and pods. `list` on ReplicaSets and Jobs is
  used only when allowed, to attribute pods to Deployments and CronJobs.
- Node Overview asks for an estimate only once the node's details mark it eligible, and
  the details stay available when pricing is not.
- A missing price stays distinct from a known zero price through allocation,
  totals, and display.
- The calculator rejects inputs for another cluster, incomplete object
  references, duplicate nodes or pods, and invalid numbers rather than produce
  misleading totals.
- A pricing failure is a typed issue (credentials, access denied, missing rate,
  request failed), so the UI can say what to fix; the cloud's detail is logged once per
  cluster, provider, and issue for the session. Prices still loading are not a failure:
  the report or estimate is `pending`, nothing is logged, and the view reads it again.
- One 30-second deadline covers a report's Kubernetes reads and price requests, so it
  looks up each price once per region and instance type (and zone, for AWS Spot, the only
  zonal price).
- Credentials never appear in a URL, error, or log. Paged lookups follow page
  links only on their own endpoint, and the GCP lookup refuses redirects
  because Go forwards its key header to another host.
- Rejected: depending on Kubecost or OpenCost, a price feed run by this project, and
  gcloud credentials for GCP, which uses an API key only.
- Wording stays currency-neutral in labels, identifiers, docs, and release notes: say "two
  decimal places", never the name of a coin. No icon uses a currency sign.

## Allocation

- A pod's share of its node's price is the average of its CPU and memory fractions.
- Request-based allocation (the default) divides by the pods' total requests, so only
  nodes without pods are idle. Capacity-based allocation (the Separate idle costs setting)
  divides by the node's allocatable resources, or the requests if larger, and the
  remainder is idle. A report carries both, so switching never reads again.
- Fargate nodes bill their whole price to their pod in both modes.
- A pod's workload is its controlling owner, with ReplicaSets rolled up to their
  Deployment and Jobs to their CronJob. The owner's scope comes from the catalog, so a
  Node that controls mirror pods gets a cluster-scoped row in each of their namespaces.
- View totals cover every row the filters keep, across pages. Idle cost belongs to no row,
  so a filtered total leaves it out.

## Node prices

A VM node is priced only if it runs Linux and has region and instance-type
labels (`topology.kubernetes.io/region`, `node.kubernetes.io/instance-type`).
A Fargate node is priced from its region and its pod's billed size; one without
running pods costs nothing.

| Cloud | Nodes | Price source |
| --- | --- | --- |
| AWS | EC2 (`aws://`), and EKS Fargate (`eks.amazonaws.com/compute-type=fargate`) | Price List API `GetProducts`: the Linux, shared-tenancy, on-demand rate; Fargate's regional vCPU and GB rates at the pod's billed size (`CapacityProvisioned`), else its node's. Needs `pricing:GetProducts`. |
| Azure | `azure://`, not virtual nodes (`type=virtual-kubelet`) | Retail Prices API (`prices.azure.com`), no credentials: the Linux pay-as-you-go row for the VM size and region. Windows, Low Priority, Cloud Services, and Dedicated Host rows are left out, and the remaining rows must agree. |
| GCP | `gce://`, not Autopilot (`gk3-` names, billed by pod requests) or GPU nodes (`cloud.google.com/gke-accelerator`) | Cloud Billing Catalog (Compute Engine service `6F81-5844-456A`) with an API key that needs only the Cloud Billing API enabled in its project. |

**GKE machine rates** (`gcp_machine.go`): Compute Engine bills vCPUs and memory
separately, so a machine's rate is built from its series' two rates. Custom and
extended-memory types have their own rates, and shared-core types their own charges. A
type it cannot price exactly (Local SSD, bare metal, GPU, or a series it does not list)
has no price, and neither does a region with no rate or conflicting rates.

**The GCP catalog** (`gcp_catalog.go`) cannot be filtered, so one read is the whole
Compute Engine price list (about 45 MB). One read per API key is shared, outlives the
request that started it, and is kept for six hours; a stale catalog answers while a newer
one is read. The report loads the catalog before it lists pods and waits at most 10 s of
its deadline, so a late or refused catalog costs no pod reads and a slow one leaves them
their time.

## Spot nodes

A list-priced node is Spot when a label says so:
`karpenter.sh/capacity-type=spot` (Karpenter, and AKS node auto-provisioning),
`eks.amazonaws.com/capacityType=SPOT`, `kubernetes.azure.com/scalesetpriority=spot`,
`cloud.google.com/gke-spot=true`, `cloud.google.com/gke-preemptible=true`, or
`cloud.google.com/gke-provisioning=spot`. A Spot instance nothing labels cannot
be told apart and is priced on demand.

- AWS: the latest Linux/UNIX price from EC2 `DescribeSpotPriceHistory` for the
  node's availability zone (`topology.kubernetes.io/zone`); a Spot node without
  a zone has no price. Needs `ec2:DescribeSpotPriceHistory`. Rejected: the EC2 SDK
  module, which added 27 MB to the binary for this one request, so the app signs it itself.
  The region becomes part of the host, so one that is not a valid host label sends
  nothing.
- Azure: the Linux Spot row beside the pay-as-you-go one.
- GCP: the catalog's Spot Preemptible vCPU and memory rates.

## Validation

A price lookup change needs a check against the cloud's own published prices; the
fixtures in `backend/costdata` only prove the parsing.
