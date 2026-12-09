# cost data

- Only support AWS to start with, but build it with the ability to supporting others (GCP, Azure, etc.) in the future
- Add a Cost Data section in Settings that allows the user to enter multiple authentication providers, and assign them to specific clusters.
  - If no cluster assignment is provided by the user, attempt to use the first available auth provider that matches the cluster type
- For AWS, the user will need the option to either enter a access key pair, or specify an SSO profile for authentication to be able to pull cost data for nodes. Are there any other AWS authentication methods we should also support?
- Refer to the existing app in /Users/john/git/johnjeffers/kcogs that already does this. Follow how it does cost breakdowns and which cost algorithms it supports. If you think your ideas are better than what the existing kcogs app does, discuss this with me to see if I agree.

## First slice

The [backend calculator](../../backend/costdata/allocation.go) accepts priced nodes and scheduled pods for one cluster. It reports hourly USD by node, cluster, namespace, workload, and pod, with a separate idle total. The input contract leaves AWS lookup and Kubernetes collection to their respective data sources.

| Acceptance criterion | Status | Evidence |
|---|---|---|
| Request-based allocation is the default, splits a node's price by CPU and memory requests, and reports empty nodes as idle. | Passed | `TestRequestBasedAllocationRollsUpPodCostsAndKeepsEmptyNodesIdle` and `TestRequestBasedAllocationWithoutBothResourceRequests` |
| Capacity-based allocation charges against allocatable resources, reports idle capacity, and applies full-cost billing for Fargate inputs. | Passed | `TestCapacityBasedAllocationChargesOnlyReservedCapacity` |
| Allocation rejects mismatched cluster identities, incomplete references, duplicate inputs, and invalid numeric data. | Passed | `TestCalculateRejectsWrongClusterAndIncompleteObjectIdentity` and `TestCalculateRejectsInputsThatWouldProduceMisleadingTotals` |
| A known zero price remains distinguishable from a missing price. | Passed | `TestCalculateDistinguishesAnUnpricedNodeFromAKnownZeroPrice` |

The calculator tests supply node prices and scheduled pod data directly and run the real calculator.

## AWS node prices

Node Overview requests an estimate only for eligible Linux EC2 nodes. The backend resolves the node in the panel's cluster, then loads the applicable AWS profile and queries the AWS Price List API. Pricing runs separately from the object-details refresh, so a failed request can show **Unavailable**, with what to fix, alongside the node's Kubernetes details. The rate is the public on-demand Linux shared-tenancy compute price in USD per hour.

| Acceptance criterion | Status | Evidence |
|---|---|---|
| Assigning clusters to a provider, or deleting it, keeps each cluster's namespace scope. | Passed | `TestCostProvidersPreferExplicitClustersThenTheFirstForTheCloud` saves a namespace scope, then reassigns and deletes providers. |
| The same node name in two clusters uses each cluster's own explicit assignment. An empty profile library, no cluster access, or an unsupported node means no AWS request. | Passed | `TestNodeCostUsesOnlyTheNodesClusterProfile` and `TestNodeEstimateRequiresAReadableEC2Node` use real settings and the resource gateway with Kubernetes test clients. The tests replace the external price lookup. |
| A named profile signs the regional EC2 list-price query. Node Details displays the rate and lets the user retry a failed lookup. | Passed | `TestAWSOnDemandEC2PriceSignsPagedQueriesWithTheNamedProfile` uses the AWS SDK with a local API fixture. The Object Panel harness exercises retry over the Wails test boundary. Native Node Details on `fusionauth-sandbox` showed $0.0765 USD/hour, showed Unavailable after assigning a missing profile, and recovered after restoring the valid profile. The original empty assignment was restored after the check. |

## Cost providers

Settings keeps one ordered list of cost providers for every cloud; AWS is the only cloud today. Each provider has a name, a cloud, its credentials (an AWS profile or an access key), and the clusters that always use it. Settings groups the providers by cloud. Each row is a card showing the name, a labelled Credentials line, a Clusters line when clusters are assigned, and a Default tag on the cloud's first provider. Rows reorder within their cloud by drag or the arrow keys, open an editor in place for adding and editing, and delete after confirmation. To price a cluster, the backend uses the cluster's explicit provider first. Otherwise it uses the first provider for the cluster's cloud, judged from the nodes. With no match, the views show the add-a-provider message.

| Acceptance criterion | Status | Evidence |
|---|---|---|
| An explicit provider always wins. Otherwise the first provider for the cluster's cloud in list order is used, and with none the estimate is unconfigured. | Passed | `TestCostProvidersPreferExplicitClustersThenTheFirstForTheCloud` reorders, reassigns, and deletes providers in persisted settings. `TestNodeCostUsesOnlyTheNodesClusterProfile` runs node estimates through the resource gateway with test Kubernetes clients and a test price lookup. |
| Saving a provider sets exactly its clusters, taking a cluster from another provider. Deleting returns its clusters to automatic matching, including contexts no longer in a kubeconfig. | Passed | `TestCostProvidersPreferExplicitClustersThenTheFirstForTheCloud`; the Cost Data harness lists a removed context's assignment. |
| Names, clouds, credentials methods, profiles, keys, cluster IDs, and orders are validated. | Passed | `TestCostProviderEditsAreValidated`. |
| Providers are added and edited in their row, with clusters picked from kubeconfig contexts. They reorder from the keyboard, the Default tag follows the first provider, and they delete after confirmation. A failed save keeps the editor open with the reason. | Passed in the harness; native not run | `CostDataSection.test.tsx` over the Wails test boundary; `SettingsReorderList.test.ts` covers drop order. The native check was skipped because the developer's own app held the single-instance lock. |
| Grouping by cloud keeps the backend's single list: a group's first provider is the cloud's automatic choice, and reordering one cloud leaves the others' positions alone. | Passed | `CostProviders.test.ts` with interleaved clouds. |
| The cards and editor fit the Settings column in dark and light, with long cluster names and many picked clusters. | Passed outside the app | The component's harness DOM, rendered by WebKit (Quick Look) with the built CSS at the Settings column width. Not seen in the native window. |
| Any provider change reloads every cluster's cost data. | Passed | The Cost view harness emits `settings:cost-providers-changed` and counts the report read. |

## Access keys and live reports

Cost Data accepts named AWS profiles and access-key providers with an optional session token. Both share the same saved order and per-cluster assignments. Local settings store the provider; its key lives in the credential store under the provider ID. Editing without a new key keeps it. Switching to a profile, deleting the provider, or resetting settings removes the credential-store record.

The cluster **Costs** view builds an on-demand report from cluster-wide node and running pod reads. Both allocation modes use the same price snapshot. The report lists node, namespace, workload, and pod costs alongside idle compute and the number of nodes priced. Its table presents one ordered report with shared local pagination and no bulk operations. Clusters restricted to specific namespaces get an explicit unavailable state so hidden pods cannot inflate the visible workloads' shares. EKS Fargate estimates use regional vCPU and memory rates and the pod's provisioned size when reported.

| Acceptance criterion | Status | Evidence |
|---|---|---|
| Access keys and optional session tokens stay in the OS credential store, survive edits that type no new key, and are removed with the provider. | Passed | The Cost Data harness saves an access-key provider and edits it without resending the key. `TestCostProviderAccessKeysLiveOnlyInTheCredentialStore` and `TestCostProvidersStayConsistentWhenTheCredentialStoreIsUnavailable` exercise saving, editing, switching methods, deletion, and reset with the keyring library's in-memory provider. The native Keychain check below predates the provider list. `TestStaticAccessKeySignsFargatePricingWithSessionToken` verifies AWS SDK signing against a local HTTP fixture. In the native app, adding a temporary access-key provider created a macOS Keychain entry and cleared the form. Settings contained no key, secret, or token. Removing the provider removed the Keychain entry. The sandbox kept using its assigned profile. |
| Both algorithms calculate a live report from the same cluster data and prices. | Passed | `TestClusterCostReportAllocatesLiveNodeRatesInBothModes` uses `ResourceGateway` with test Kubernetes clients and fixture prices. `TestFargateCostUsesBilledSizeWithoutAllocatingIdleCapacity` verifies billed resources. The Costs view harness checks algorithm selection, refresh, unpriced and empty results, and navigation over the Wails test boundary. The native report on `fusionauth-sandbox` priced three nodes at $0.2125 per hour under both algorithms, showed $0.161987 per hour idle with capacity-based allocation, populated all four groups, and opened a Node Details panel from the table. |
| A request cannot bypass cluster or namespace access constraints. | Passed | `TestClusterCostReportDoesNotReadOutsideUserNamespaceScope` exercises the report's namespace gate. Resource Gateway tests and the report integration test exercise the selected cluster's resource permission path. The Costs view harness emits the workspace scope change and verifies that it discards the old cluster-wide report. |
| The table leaves the breakdown and allocation controls visible and clickable. | Passed | A native check reproduced the grid intercepting pointer input at both control positions. With the grid confined below the report controls, a 993-pixel-wide native window let the user select all four breakdowns and both allocation modes. The Costs view harness verifies the selected state and row changes from the same report. |
| The table shows hourly, daily, and monthly estimates, and the Use exact precision toggle (off by default) persists. | Passed | The Cost view harness checks both allocation modes, that costs round to cents by default, and that turning the toggle on reformats the loaded report and saves `useExactCostPrecision`. The backend test covers the off default and reloads a saved choice. Native evidence predates the toggle: a `fusionauth-sandbox` check of the old Rounded/Exact choice displayed $0.0765/hour exact and $0.08 rounded, updated Node Details and the summary, and saved the choice in the isolated settings file. The toggle is not checked natively. |
| An expired report remains visible while it refreshes. | Passed | The Costs view harness advances the clock by 15 minutes and holds a reconciliation open to verify that two revisits reuse the previous rows and share one request. The harness changes namespace scope while an old request is pending and verifies that the old reply cannot return to the table. Native manual refresh kept the previous rows visible. |
| A recent report skips the read unless cluster inputs change. Idle fallback is 15 minutes. | Passed; throttle not run | The Costs view harness observes the Nodes object signal, verifies that a metric signal leaves the report alone, and covers object changes with Costs open and away from it. The test clock confirms the fallback runs at 15 minutes. Native `fusionauth-sandbox` diagnostics recorded zero additional cost reads across two recent revisits and one for explicit refresh. |
| Node and pod changes recalculate at most once a minute after the last check; clusters with no priceable node are not watched. | Not run | The Costs view harness coalesces three signals into one read after a minute and checks that an unsupported cluster holds no Nodes lease. Written before the code; not yet run. |
| Pods are listed only after a node can be priced and the provider opens its price lookup. | Not run | `TestClusterCostReportReadsPodsOnlyForAPricedAWSCluster` counts pod list actions on the Kubernetes test client. Not yet run. |
| A pricing failure says whether credentials, permissions, a missing rate, or the request failed, and the AWS detail is logged once. | Not run | `TestPricingFailuresSayWhetherCredentialsOrPermissionsFailed` uses a local AWS API fixture. `TestNodeEstimateExplainsCredentialAndPricingFailures` and `TestClusterCostReportExplainsAndLogsPricingFailuresOnce` check the issue and the single log entry. The Costs view and Object Panel harnesses check the displayed reason. Not yet run. |
| Jobs owned by a CronJob contribute to the CronJob's workload total. | Not run | `TestClusterCostReportAllocatesLiveNodeRatesInBothModes` includes a CronJob-owned Job. Not yet run. |

## Cost sidebar group and Overview card

The single Costs view is replaced by a collapsed-by-default **Cost** sidebar group with Nodes, Namespaces, Workloads, and Pods views. Each is a standard resource table with its own filter bar, Hourly, Daily, and Monthly cost columns, and its totals on the left of the table footer. The allocation choice is a shared preference. The Cluster Overview adds a Compute Cost card while the cluster has prices. Native evidence in the sections above was gathered on the replaced Costs view; the harness checks above now run in `ClusterViewCost.test.tsx`.

| Acceptance criterion | Status | Evidence |
|---|---|---|
| The Cost group opens from the keyboard to its four views and persists its disclosure. | Passed | `Sidebar.test.tsx` over the Wails test boundary. Native window not checked. |
| Each view shows its breakdown with hourly, daily, and monthly costs; the allocation choice carries across views and opens objects from Kind and Name. | Passed | `ClusterViewCost.test.tsx`. Native window not checked. |
| Footer totals cover every row the filters keep (all pages), beside the page controls, and missing prices stay distinct from zero. Unallocated shows only while no row is filtered out. | Passed | `ClusterViewCost.test.tsx`. Native window not checked. |
| Overview shows the compute cost for the chosen allocation, warns about unpriced nodes, shows no card without prices, and reads nothing before the data services start. | Passed | `ClusterOverview.test.tsx`. Native window not checked. |
