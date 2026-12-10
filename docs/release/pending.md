### Added

- Cost
  - Cost sidebar group with Nodes, Namespaces, Workloads, and Pods views, each
    with hourly, daily, and monthly costs and its totals in the table footer.
  - Cost card on the Cluster Overview for clusters with prices: the
    hourly, daily, and monthly run rate and idle cost, then each workload
    kind and the highest-cost namespaces ranked by cost with their share.
  - Settings → Cost Data has a Separate idle costs toggle: off shares each
    node's idle capacity among its pods, on shows it separately as Idle, in
    the Cost views and the Overview card.
  - Prices for EC2 and EKS Fargate nodes, Linux AKS VMs, and GKE Standard
    VMs. Azure prices come from Microsoft's public price list and need no
    credentials; GCP prices come from Google's public price catalog with an
    API key from a project that has the Cloud Billing API enabled.
  - Spot nodes on AWS, Azure, and GCP are priced at their current Spot price
    rather than the on-demand rate.
  - Node Overview shows a node's hourly cost, marked On-Demand or Spot.
  - Settings → Cost Data lists cost providers (AWS profiles or access keys,
    Azure's public prices, and GCP API keys) grouped by cloud. A provider assigned to a cluster is always used for it;
    other clusters use their cloud's default, the first in its group.
  - Where no provider covers a cluster, the Cost views and Node Overview link
    to Settings → Cost Data.

### Changed

- Cluster Overview
  - Resource Utilization and Latest Warning Events span the full width, with
    CPU and Memory side by side.
  - Pod Status has its own full-width card at the top, separate from
    Workloads, with the pod states and signals on one line.
  - CPU use, memory use, and workloads break down under a By Kind heading,
    and these and node health show a bar and share for each row; kind rows
    rank largest first.

### Fixed

- Scrollbars sit on their scroll area's edge and follow the pointer when the
  app zoom is not 100%.
