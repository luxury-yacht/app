# Cost Data

Cost data is a live run-rate estimate: each node's public list price in USD per
hour, shared among the pods scheduled on it. There is no history, and no
discounts (Reserved Instances, Savings Plans, sustained or committed use,
negotiated rates) apply. A day is 24 hours and a month 730.

Providers and their credentials are settings
([app-preferences](app-preferences.md)); the report and estimate read paths,
deadlines, and reuse are in [data-access](data-access.md#compute-cost-estimates)
and [data-freshness](data-freshness.md).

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
- The report reads pods only after a node can be priced and the provider's
  price lookup opens, so unsupported, unconfigured, and credential-failure
  reports never list pods. A cluster with a namespace scope is never read
  cluster-wide: the report checks the scope first and again just before it
  lists pods, so a scope saved while it waited on prices still applies.
- A missing price stays distinct from a known zero price through allocation,
  totals, and display.
- The calculator rejects inputs for another cluster, incomplete object
  references, duplicate nodes or pods, and invalid numbers rather than produce
  misleading totals.
- A pricing failure is a typed issue (credentials, access denied, missing rate,
  request failed); the cloud's detail is logged once per cluster, provider, and
  issue for the session. Prices still loading are not a failure: the report or
  estimate is `pending`, nothing is logged, and the view reads it again.
- A report looks up each price once per region and instance type (and zone,
  for AWS Spot, the only zonal price), since one deadline covers every node.
- Credentials never appear in a URL, error, or log. Paged lookups follow page
  links only on their own endpoint, and the GCP lookup refuses redirects
  because Go forwards its key header to another host.

## Allocation

A node's hourly price is shared by its pods' CPU and memory requests: each
pod's share is the average of its CPU and memory fractions. Request-based
allocation (the default) divides by the pods' total requests, so only nodes
without pods are idle. Capacity-based allocation (Separate idle costs, in
Settings → Cost Data or a Cost view's toolbar) divides by the node's
allocatable resources, or the requests if larger, and the remainder is idle. Fargate nodes bill their whole
price to their pod in both modes. A pod's workload is its controlling owner,
with ReplicaSets rolled up to their Deployment and Jobs to their CronJob; the owner's scope comes
from the catalog, so a Node that controls mirror pods in several namespaces gets
a cluster-scoped row in each. View totals cover every row the filters keep,
across pages; idle cost belongs to no row, so a filtered total leaves it out.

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

Compute Engine bills vCPUs and memory separately, so a GKE machine's rate is
its vCPUs at its series' core rate plus its GiB at the series' memory rate.
Predefined types take their memory from the class (for example 4 GiB per vCPU
for `n2-standard`) except for Google's documented exceptions; E2 shared-core
types bill a fraction of a vCPU, and `f1-micro` and `g1-small` one instance.
Custom types bill memory up to the series' per-vCPU maximum at the custom rate
and the rest (`-ext`) at the extended rate. Rates per GB rather than GiB are
converted. Local SSD (`-lssd`), bare metal, memory- and storage-optimized, GPU,
and shared-core custom types have no price, and neither does a region with no
rate or conflicting rates. The catalog cannot be filtered, so one read is the
whole Compute Engine price list (about 45 MB). It is shared per API key, kept
for six hours, and outlives the request that started it. A stale catalog
answers while a newer one is read. A failed read answers lookups for a minute
before the catalog is read again, so a report's lookups do not each repeat it;
a failure the key is refused for also drops a saved catalog. A lookup whose
deadline ends while a read runs reports the prices as still loading
(`ErrPricesLoading`): the report and Node Overview show them as loading and read
again on a backoff, and each later read waits on the same download. The report
loads the catalog before it lists pods (`LoadPrices`), so a catalog still
loading or refused costs no Kubernetes reads. It waits on the catalog for at
most 10 s of its 30 s deadline, so a catalog that loads late leaves the pod
reads their time; one still loading then makes the report pending. The key is
sent only in the `X-Goog-Api-Key` header.

## Spot nodes

A list-priced node is Spot when a label says so:
`karpenter.sh/capacity-type=spot` (Karpenter, and AKS node auto-provisioning),
`eks.amazonaws.com/capacityType=SPOT`, `kubernetes.azure.com/scalesetpriority=spot`,
`cloud.google.com/gke-spot=true`, `cloud.google.com/gke-preemptible=true`, or
`cloud.google.com/gke-provisioning=spot`. A Spot instance nothing labels cannot
be told apart and is priced on demand.

- AWS: the latest Linux/UNIX price from EC2 `DescribeSpotPriceHistory` for the
  node's availability zone (`topology.kubernetes.io/zone`); a Spot node without
  a zone has no price. Needs `ec2:DescribeSpotPriceHistory`. The app signs this
  one request with the core SDK's SigV4 signer instead of importing the EC2 SDK
  module, which added 27 MB to the binary. Because the region becomes part of
  the `ec2.<region>.amazonaws.com` host, a region that is not a valid host label
  sends nothing. Commercial and GovCloud regions are covered. The request is not
  retried; the report's own retry covers a failure.
- Azure: the Linux Spot row beside the pay-as-you-go one.
- GCP: the catalog's Spot Preemptible vCPU and memory rates.

## Validation

`go test ./backend/costdata/ ./backend/resources/nodes/` covers the price
lookups against local fixtures of each API, and `go test ./backend/ -run Cost`
covers reports, estimates, and providers through the resource gateway. A price
lookup change needs a check against the cloud's own published prices; the
fixtures only prove the parsing.
