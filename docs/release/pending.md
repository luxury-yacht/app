### Added

- New Cost data for supported cloud providers.
  - Support for AWS, Azure, and GCP.
    - Standard cluster support only for GCP, not Autopilot clusters.
  - Cost data requires configuring authentication for your cloud provider in the new Settings -> Cost Data panel.
    - AWS requires a profile name or access key pair.
    - Azure cost data is public and requires no auth.
    - GCP requires an API key with Billing API access.
  - The new INSIGHTS sidebar category contains a new Cost item, which expands to show cost data for Nodes, Namespaces, Workloads, and Pods.
  - A new Cost card appears on the Cluster Overview when cost data is available, providing a cluster-wide summary of cost data.
  - Prices for cost data are retrieved from each cloud provider's price list. Spot node pricing is supported.

### Changed

- New sidebar layout.
  - Sidebar selections are now split into INSIGHTS, CLUSTER, and NAMESPACES.
    - INSIGHTS contains information and actionable data about the cluster state.
    - CLUSTER contains cluster-scoped resources.
    - NAMESPACES contains namespaced resources.
  - The entire sidebar now scrolls (previously only namespaces were scrollable). The current category is pinned at the top.
- Cluster Overview updates.
  - The Resource Utilization card now spans the full width, with CPU and Memory graphs side by side.
  - The Latest Warning Events card now spans the full width, with more room for the event text.
  - The Pod Status card now spans the full width, and was moved to the top.
  - CPU use, memory use, and workloads are now broken down into separate graphs, so it's easier to visualize their data.

### Fixed

- Scrollbars work correctly at any zoom level.
