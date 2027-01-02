package genrefreshcontracts

import (
	"reflect"

	"github.com/luxury-yacht/app/backend/internal/containerlogs"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/kind/objectmap"
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/nodemaintenance"
	"github.com/luxury-yacht/app/backend/objectaction"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/rbacaccess"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/containerlogsstream"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/streammux"
	"github.com/luxury-yacht/app/backend/refresh/telemetry"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/argocd"
	"github.com/luxury-yacht/app/backend/resources/certmanager"
	"github.com/luxury-yacht/app/backend/resources/crdfacts"
	"github.com/luxury-yacht/app/backend/resources/externalsecrets"
	"github.com/luxury-yacht/app/backend/resources/flux"
	"github.com/luxury-yacht/app/backend/resources/prometheus"

	"github.com/luxury-yacht/app/backend/resources/customresource"
	"github.com/luxury-yacht/app/backend/resources/karpenter"
	restypes "github.com/luxury-yacht/app/backend/resources/types"
)

type typeSpec struct {
	name   string
	typeOf reflect.Type
}

type enumSpec struct {
	name       string
	typeOf     reflect.Type
	values     []string
	valuesName string
}

type aliasSpec struct {
	name   string
	target string
}

type domainSpec struct {
	domain                    string
	payload                   string
	frontendOwned             bool
	cachePolicy               string
	category                  string
	sourceClocks              []string
	backendRegistration       string
	backendPermission         string
	backendResourceStream     bool
	backendBypassSingleflight bool
	frontendOrchestrator      string
	frontendDiagnosticsStream string
	periodic                  bool
	queryTimingInterval       int
	queryTimingTimeout        int
	frontendPriority          int
	frontendHasPriority       bool
	frontendRegistrationOrder int
	scopeSelectors            []string
	scopeQuery                string
}

func typeOf[T any]() reflect.Type {
	return reflect.TypeOf((*T)(nil)).Elem()
}

var contractTypes = []typeSpec{
	{name: "CertManagerFacts", typeOf: typeOf[certmanager.Facts]()},
	{name: "CertManagerCertificate", typeOf: typeOf[certmanager.Certificate]()},
	{name: "CertManagerRequest", typeOf: typeOf[certmanager.Request]()},
	{name: "CertManagerAuthority", typeOf: typeOf[certmanager.Authority]()},
	{name: "CertManagerOrder", typeOf: typeOf[certmanager.Order]()},
	{name: "CertManagerChallenge", typeOf: typeOf[certmanager.Challenge]()},
	{name: "OperatorCondition", typeOf: typeOf[crdfacts.Condition]()},
	{name: "OperatorLabelSelector", typeOf: typeOf[crdfacts.LabelSelector]()},
	{name: "ExternalSecretsFacts", typeOf: typeOf[externalsecrets.Facts]()},
	{name: "ExternalSecretFacts", typeOf: typeOf[externalsecrets.ExternalSecret]()},
	{name: "ExternalSecretStoreFacts", typeOf: typeOf[externalsecrets.Store]()},
	{name: "ClusterExternalSecretFacts", typeOf: typeOf[externalsecrets.ClusterExternalSecret]()},
	{name: "PrometheusFacts", typeOf: typeOf[prometheus.Facts]()},
	{name: "PrometheusMonitor", typeOf: typeOf[prometheus.Monitor]()},
	{name: "PrometheusEndpoint", typeOf: typeOf[prometheus.Endpoint]()},
	{name: "PrometheusRuleGroup", typeOf: typeOf[prometheus.RuleGroup]()},
	{name: "PrometheusInstance", typeOf: typeOf[prometheus.Instance]()},
	{name: "CertManagerSummary", typeOf: typeOf[streamrows.CertManagerSummary]()},
	{name: "ExternalSecretsSummary", typeOf: typeOf[streamrows.ExternalSecretsSummary]()},
	{name: "PrometheusSummary", typeOf: typeOf[streamrows.PrometheusSummary]()},
	{name: "ResourceFamilies", typeOf: typeOf[objectcatalog.ResourceFamilies]()},

	{name: "ArgoCDFacts", typeOf: typeOf[argocd.Facts]()},
	{name: "ArgoCDApplicationFacts", typeOf: typeOf[argocd.ApplicationFacts]()},
	{name: "ArgoCDManagedResource", typeOf: typeOf[argocd.ManagedResource]()},
	{name: "ArgoCDApplicationSpec", typeOf: typeOf[argocd.ApplicationSpec]()},
	{name: "ArgoCDApplicationSetFacts", typeOf: typeOf[argocd.ApplicationSetFacts]()},
	{name: "ArgoCDDestination", typeOf: typeOf[argocd.Destination]()},
	{name: "ArgoCDSource", typeOf: typeOf[argocd.Source]()},
	{name: "ArgoCDSyncPolicy", typeOf: typeOf[argocd.SyncPolicy]()},
	{name: "ArgoCDAutomatedSync", typeOf: typeOf[argocd.AutomatedSync]()},
	{name: "ArgoCDOperation", typeOf: typeOf[argocd.Operation]()},
	{name: "ArgoCDGenerator", typeOf: typeOf[argocd.Generator]()},
	{name: "ArgoCDProjectFacts", typeOf: typeOf[argocd.ProjectFacts]()},
	{name: "ArgoCDResourceRestriction", typeOf: typeOf[argocd.ResourceRestriction]()},
	{name: "ArgoCDProjectRole", typeOf: typeOf[argocd.ProjectRole]()},
	{name: "ArgoCDSyncWindow", typeOf: typeOf[argocd.SyncWindow]()},
	{name: "ArgoCDCondition", typeOf: typeOf[argocd.Condition]()},
	{name: "ArgoCDSummary", typeOf: typeOf[streamrows.ArgoCDSummary]()},
	{name: "FluxFacts", typeOf: typeOf[flux.Facts]()},
	{name: "FluxKustomizationFacts", typeOf: typeOf[flux.KustomizationFacts]()},
	{name: "FluxHelmReleaseFacts", typeOf: typeOf[flux.HelmReleaseFacts]()},
	{name: "FluxRelease", typeOf: typeOf[flux.Release]()},
	{name: "FluxSourceFacts", typeOf: typeOf[flux.SourceFacts]()},
	{name: "FluxSourceRef", typeOf: typeOf[flux.SourceRef]()},
	{name: "FluxSummary", typeOf: typeOf[streamrows.FluxSummary]()},
	{name: "KarpenterSummary", typeOf: typeOf[streamrows.KarpenterSummary]()},
	{name: "KarpenterFacts", typeOf: typeOf[karpenter.Facts]()},
	{name: "KarpenterRequirement", typeOf: typeOf[karpenter.Requirement]()},
	{name: "KarpenterTaint", typeOf: typeOf[karpenter.Taint]()},
	{name: "KarpenterBudget", typeOf: typeOf[karpenter.Budget]()},
	{name: "LimitUsage", typeOf: typeOf[resourcemodel.LimitUsage]()},
	{name: "CustomResourceDetails", typeOf: typeOf[customresource.Details]()},
	{name: "FamilyActionAvailability", typeOf: typeOf[objectaction.FamilyActionAvailability]()},
	{name: "FamilyWebLink", typeOf: typeOf[objectaction.FamilyWebLink]()},
	{name: "RefreshManualJob", typeOf: typeOf[refresh.ManualRefreshJob]()},
	{name: "ErrorStatus", typeOf: typeOf[errorstatus.Status]()},
	{name: "ErrorStatusDetails", typeOf: typeOf[errorstatus.Details]()},
	{name: "ErrorStatusObjectRef", typeOf: typeOf[errorstatus.ObjectRef]()},
	{name: "SnapshotStats", typeOf: typeOf[refresh.SnapshotStats]()},
	{name: "ResourceRef", typeOf: typeOf[resourcemodel.ResourceRef]()},
	{name: "DisplayRef", typeOf: typeOf[resourcemodel.DisplayRef]()},
	{name: "ResourceLink", typeOf: typeOf[resourcemodel.ResourceLink]()},
	{name: "DetailSegment", typeOf: typeOf[resourcemodel.DetailSegment]()},
	{name: "ResourceMetadata", typeOf: typeOf[resourcemodel.ResourceMetadata]()},
	{name: "ResourceTableMetadata", typeOf: typeOf[resourcemodel.ResourceTableMetadata]()},
	{name: "ResourceStatusSignal", typeOf: typeOf[resourcemodel.ResourceStatusSignal]()},
	{name: "ResourceStatusBadge", typeOf: typeOf[resourcemodel.ResourceStatusBadge]()},
	{name: "ResourceLifecycle", typeOf: typeOf[resourcemodel.ResourceLifecycle]()},
	{name: "ResourceStatusPresentation", typeOf: typeOf[resourcemodel.ResourceStatusPresentation]()},
	{name: "ResourceModel", typeOf: typeOf[resourcemodel.ResourceModel]()},
	{name: "ConditionFacts", typeOf: typeOf[resourcemodel.ConditionFacts]()},
	{name: "NamespaceSummary", typeOf: typeOf[snapshot.NamespaceSummary]()},
	{name: "NamespaceSnapshotPayload", typeOf: typeOf[snapshot.NamespaceSnapshot]()},
	{name: "NamespaceMetric", typeOf: typeOf[snapshot.NamespaceMetric]()},
	{name: "NamespaceMetricsSnapshotPayload", typeOf: typeOf[snapshot.NamespaceMetricsSnapshot]()},
	{name: "DrainNodeOptionsPayload", typeOf: typeOf[restypes.DrainNodeOptions]()},
	{name: "NodeMaintenanceDrainEvent", typeOf: typeOf[nodemaintenance.DrainEvent]()},
	{name: "NodeMaintenanceDrainJob", typeOf: typeOf[nodemaintenance.DrainJob]()},
	{name: "NodeMaintenanceSnapshotPayload", typeOf: typeOf[nodemaintenance.Snapshot]()},
	{name: "ClusterNodeSnapshotEntry", typeOf: typeOf[streamrows.NodeSummary]()},
	{name: "NodeTaint", typeOf: typeOf[streamrows.NodeTaint]()},
	{name: "NodeMetricsInfo", typeOf: typeOf[snapshot.NodeMetricsInfo]()},
	{name: "ClusterNodeSnapshotPayload", typeOf: typeOf[snapshot.NodeSnapshot]()},
	{name: "ClusterOverviewMetrics", typeOf: typeOf[snapshot.ClusterOverviewMetrics]()},
	{name: "WorkloadTypeResourceUsage", typeOf: typeOf[snapshot.WorkloadTypeResourceUsage]()},
	{name: "WorkloadResourceUsage", typeOf: typeOf[snapshot.WorkloadResourceUsage]()},
	{name: "ClusterOverviewPayload", typeOf: typeOf[snapshot.ClusterOverviewPayload]()},
	{name: "RecentEventEntry", typeOf: typeOf[snapshot.RecentEvent]()},
	{name: "ClusterOverviewSnapshotPayload", typeOf: typeOf[snapshot.ClusterOverviewSnapshot]()},
	{name: "ClusterAttentionFinding", typeOf: typeOf[snapshot.AttentionFinding]()},
	{name: "AttentionCause", typeOf: typeOf[snapshot.AttentionCause]()},
	{name: "AttentionFindingTypeDefinition", typeOf: typeOf[snapshot.AttentionFindingTypeDefinition]()},
	{name: "AttentionObjectFindingIgnore", typeOf: typeOf[snapshot.AttentionObjectFindingIgnore]()},
	{name: "AttentionIgnoreRules", typeOf: typeOf[snapshot.AttentionIgnoreRules]()},
	{name: "AttentionSeverityCounts", typeOf: typeOf[snapshot.AttentionSeverityCounts]()},
	{name: "ClusterAttentionSnapshot", typeOf: typeOf[snapshot.ClusterAttentionSnapshot]()},
	{name: "BestPracticeFinding", typeOf: typeOf[snapshot.BestPracticeFinding]()},
	{name: "BestPracticeCause", typeOf: typeOf[snapshot.BestPracticeCause]()},
	{name: "ClusterBestPracticesSnapshot", typeOf: typeOf[snapshot.ClusterBestPracticesSnapshot]()},
	{name: "ClusterIdentity", typeOf: typeOf[snapshot.ClusterIdentity]()},
	{name: "ClusterIdentityBinding", typeOf: typeOf[snapshot.ClusterIdentityBinding]()},
	{name: "ClusterIdentitiesSnapshot", typeOf: typeOf[snapshot.ClusterIdentitiesSnapshot]()},
	{name: "ClusterAPIResourceEntry", typeOf: typeOf[snapshot.ClusterAPIResourceEntry]()},
	{name: "ClusterAPIResourcesSnapshot", typeOf: typeOf[snapshot.ClusterAPIResourcesSnapshot]()},
	{name: "ClusterRBACEntry", typeOf: typeOf[streamrows.ClusterRBACEntry]()},
	{name: "ClusterRBACSnapshotPayload", typeOf: typeOf[snapshot.ClusterRBACSnapshot]()},
	{name: "ClusterStorageEntry", typeOf: typeOf[streamrows.ClusterStorageEntry]()},
	{name: "ClusterStorageSnapshotPayload", typeOf: typeOf[snapshot.ClusterStorageSnapshot]()},
	{name: "ClusterConfigEntry", typeOf: typeOf[streamrows.ClusterConfigEntry]()},
	{name: "ClusterConfigSnapshotPayload", typeOf: typeOf[snapshot.ClusterConfigSnapshot]()},
	{name: "ClusterEventEntry", typeOf: typeOf[snapshot.ClusterEventEntry]()},
	{name: "ClusterEventsSnapshotPayload", typeOf: typeOf[snapshot.ClusterEventsSnapshot]()},
	{name: "KindInfo", typeOf: typeOf[objectcatalog.KindInfo]()},
	{name: "CatalogItem", typeOf: typeOf[objectcatalog.Summary]()},
	{name: "CatalogActionFacts", typeOf: typeOf[objectcatalog.ActionFacts]()},
	{name: "CatalogNamespaceGroup", typeOf: typeOf[snapshot.CatalogNamespaceGroup]()},
	{name: "CatalogSnapshotPayload", typeOf: typeOf[snapshot.CatalogSnapshot]()},
	{name: "CustomResourceSummary", typeOf: typeOf[snapshot.CustomResourceSummary]()},
	{name: "ResourceQueryAnchor", typeOf: typeOf[snapshot.ResourceQueryAnchor]()},
	{name: "ResourceQueryAnchorResult", typeOf: typeOf[snapshot.ResourceQueryAnchorResult]()},
	{name: "ResourceQueryCapabilities", typeOf: typeOf[snapshot.ResourceQueryCapabilities]()},
	{name: "ResourceQueryFacetDescriptor", typeOf: typeOf[snapshot.ResourceQueryFacetDescriptor]()},
	{name: "ResourceQueryFacetOption", typeOf: typeOf[snapshot.ResourceQueryFacetOption]()},
	{name: "ResourceQueryFacetValues", typeOf: typeOf[snapshot.ResourceQueryFacetValues]()},
	{name: "ResourceQueryIssue", typeOf: typeOf[snapshot.ResourceQueryIssue]()},
	{name: "ResourceQueryDynamicRef", typeOf: typeOf[snapshot.ResourceQueryDynamicRef]()},
	{name: "PodSnapshotEntry", typeOf: typeOf[streamrows.PodSummary]()},
	{name: "PodMetricsInfo", typeOf: typeOf[snapshot.PodMetricsInfo]()},
	{name: "PodSnapshotPayload", typeOf: typeOf[snapshot.PodSnapshot]()},
	{name: "ObjectDeletionMetadata", typeOf: typeOf[snapshot.ObjectDeletionMetadata]()},
	{name: "ObjectManagerLink", typeOf: typeOf[snapshot.ObjectManagerLink]()},
	{name: "ObjectBestPractices", typeOf: typeOf[snapshot.ObjectBestPractices]()},
	{name: "RBACSubject", typeOf: typeOf[rbacaccess.Subject]()},
	{name: "RBACRule", typeOf: typeOf[rbacaccess.Rule]()},
	{name: "RBACBindingMatch", typeOf: typeOf[rbacaccess.Match]()},
	{name: "RBACGrant", typeOf: typeOf[rbacaccess.Grant]()},
	{name: "RBACRoleProblem", typeOf: typeOf[rbacaccess.RoleProblem]()},
	{name: "ObjectPermissionsSource", typeOf: typeOf[snapshot.ObjectPermissionsSource]()},
	{name: "ObjectPermissions", typeOf: typeOf[snapshot.ObjectPermissions]()},
	{name: "ObjectDetailsSnapshotPayload", typeOf: typeOf[snapshot.ObjectDetailsSnapshotPayload]()},
	{name: "GenericObjectDetails", typeOf: typeOf[snapshot.GenericObjectDetails]()},
	{name: "ObjectEventSummary", typeOf: typeOf[snapshot.ObjectEventSummary]()},
	{name: "ObjectEventsSnapshotPayload", typeOf: typeOf[snapshot.ObjectEventsSnapshotPayload]()},
	{name: "ObjectMapReference", typeOf: typeOf[snapshot.ObjectMapReference]()},
	{name: "ObjectMapNode", typeOf: typeOf[snapshot.ObjectMapNode]()},
	{name: "ObjectMapActionFacts", typeOf: typeOf[objectmap.ActionFacts]()},
	{name: "ObjectMapStatus", typeOf: typeOf[snapshot.ObjectMapStatus]()},
	{name: "ObjectMapEdge", typeOf: typeOf[snapshot.ObjectMapEdge]()},
	{name: "ObjectMapSnapshotPayload", typeOf: typeOf[snapshot.ObjectMapSnapshotPayload]()},
	{name: "ObjectYAMLSnapshotPayload", typeOf: typeOf[snapshot.ObjectYAMLSnapshotPayload]()},
	{name: "ObjectHelmManifestSnapshotPayload", typeOf: typeOf[snapshot.ObjectHelmManifestSnapshotPayload]()},
	{name: "ObjectHelmValuesSnapshotPayload", typeOf: typeOf[snapshot.ObjectHelmValuesSnapshotPayload]()},
	{name: "NamespaceWorkloadSummary", typeOf: typeOf[streamrows.WorkloadSummary]()},
	{name: "NamespaceWorkloadSnapshotPayload", typeOf: typeOf[snapshot.NamespaceWorkloadsSnapshot]()},
	{name: "NamespaceConfigSummary", typeOf: typeOf[streamrows.ConfigSummary]()},
	{name: "NamespaceConfigSnapshotPayload", typeOf: typeOf[snapshot.NamespaceConfigSnapshot]()},
	{name: "NamespaceNetworkSummary", typeOf: typeOf[streamrows.NetworkSummary]()},
	{name: "NamespaceNetworkSnapshotPayload", typeOf: typeOf[snapshot.NamespaceNetworkSnapshot]()},
	{name: "NamespaceRBACSummary", typeOf: typeOf[streamrows.RBACSummary]()},
	{name: "NamespaceRBACSnapshotPayload", typeOf: typeOf[snapshot.NamespaceRBACSnapshot]()},
	{name: "NamespaceStorageSummary", typeOf: typeOf[streamrows.StorageSummary]()},
	{name: "NamespaceStorageSnapshotPayload", typeOf: typeOf[snapshot.NamespaceStorageSnapshot]()},
	{name: "NamespaceAutoscalingSummary", typeOf: typeOf[streamrows.AutoscalingSummary]()},
	{name: "NamespaceAutoscalingSnapshotPayload", typeOf: typeOf[snapshot.NamespaceAutoscalingSnapshot]()},
	{name: "NamespaceQuotaSummary", typeOf: typeOf[streamrows.QuotaSummary]()},
	{name: "QuotaStatus", typeOf: typeOf[streamrows.QuotaStatus]()},
	{name: "NamespaceQuotasSnapshotPayload", typeOf: typeOf[snapshot.NamespaceQuotasSnapshot]()},
	{name: "NamespaceEventSummary", typeOf: typeOf[snapshot.EventSummary]()},
	{name: "NamespaceEventsSnapshotPayload", typeOf: typeOf[snapshot.NamespaceEventsSnapshot]()},
	{name: "NamespaceHelmSummary", typeOf: typeOf[snapshot.NamespaceHelmSummary]()},
	{name: "NamespaceHelmSnapshotPayload", typeOf: typeOf[snapshot.NamespaceHelmSnapshot]()},
	{name: "ContainerLogsWireEntry", typeOf: typeOf[containerlogsstream.Entry]()},
	{name: "ContainerLogsWarning", typeOf: typeOf[containerlogs.Warning]()},
	{name: "ContainerLogsTargetIssue", typeOf: typeOf[containerlogs.TargetIssue]()},
	{name: "ContainerLogsStreamEventPayload", typeOf: typeOf[containerlogsstream.EventPayload]()},
	{name: "ContainerLogsResumePoint", typeOf: typeOf[containerlogsstream.ResumePoint]()},
	{name: "ContainerLogsStreamRequest", typeOf: typeOf[containerlogsstream.Request]()},
	{name: "ResourceStreamClientMessage", typeOf: typeOf[streammux.ClientMessage]()},
	{name: "ResourceStreamServerMessage", typeOf: typeOf[streammux.ServerMessage]()},
	{name: "TelemetrySnapshotStatus", typeOf: typeOf[telemetry.SnapshotStatus]()},
	{name: "TelemetryMetricsStatus", typeOf: typeOf[telemetry.MetricsStatus]()},
	{name: "TelemetryClusterMetricsStatus", typeOf: typeOf[telemetry.ClusterMetricsStatus]()},
	{name: "TelemetryStreamStatus", typeOf: typeOf[telemetry.StreamStatus]()},
	{name: "TelemetryCatalogStatus", typeOf: typeOf[telemetry.CatalogStatus]()},
	{name: "TelemetryConnectionStats", typeOf: typeOf[telemetry.ConnectionStats]()},
	{name: "TelemetrySummary", typeOf: typeOf[telemetry.Summary]()},
}

var contractEnums = []enumSpec{
	{name: "DrainEventKind", typeOf: typeOf[nodemaintenance.DrainEventKind]()},
	{name: "DrainEventPhase", typeOf: typeOf[nodemaintenance.DrainEventPhase]()},
	{name: "DrainStatus", typeOf: typeOf[nodemaintenance.DrainStatus]()},
	{name: "CatalogItemScope", typeOf: typeOf[objectcatalog.Scope]()},
	{name: "ResourceQueryProvider", typeOf: typeOf[snapshot.ResourceQueryProvider]()},
	{name: "ResourceQueryCompleteness", typeOf: typeOf[snapshot.ResourceQueryCompleteness]()},
	{name: "NamespaceScopeStatus", typeOf: typeOf[snapshot.NamespaceScopeStatus]()},
	{name: "NamespaceSignalState", typeOf: typeOf[snapshot.NamespaceSignalState]()},
	{name: "NamespaceQuotaPressure", typeOf: typeOf[snapshot.NamespaceQuotaPressure]()},
	{name: "AttentionSeverity", typeOf: typeOf[snapshot.AttentionSeverity]()},
	{name: "RBACRoleState", typeOf: typeOf[rbacaccess.RoleState]()},
	{name: "ObjectPermissionsSourceState", typeOf: typeOf[snapshot.ObjectPermissionsSourceState]()},
	{name: "FluxReconcileState", typeOf: typeOf[flux.ReconcileState]()},
	{name: "ResourceQueryAnchorReason", typeOf: typeOf[snapshot.ResourceQueryAnchorReason]()},
	{name: "ResourceSource", typeOf: typeOf[resourcemodel.ResourceSource]()},
	{name: "ResourceScope", typeOf: typeOf[resourcemodel.ResourceScope]()},
	{name: "ResourceStatusSignalType", typeOf: typeOf[resourcemodel.StatusSignalType]()},
	{name: "TelemetrySnapshotLastStatus", typeOf: typeOf[telemetry.SnapshotLastStatus]()},
	{name: "TelemetryStreamLeafKind", typeOf: typeOf[telemetry.StreamLeafKind](), valuesName: "TELEMETRY_STREAM_LEAF_KINDS"},
	{name: "ResourceStreamMessageType", typeOf: typeOf[streammux.MessageType](), valuesName: "RESOURCE_STREAM_MESSAGE_TYPES"},
	{name: "ResourceStreamSource", typeOf: typeOf[streammux.Source](), valuesName: "RESOURCE_STREAM_SOURCES"},
	{name: "ResourceStreamSignal", typeOf: typeOf[streammux.Signal](), valuesName: "RESOURCE_STREAM_SIGNALS"},
	{name: "ContainerLogsWarningKind", typeOf: typeOf[containerlogs.WarningKind]()},
	{name: "ContainerLogsLimitScope", typeOf: typeOf[containerlogs.LimitScope]()},
	{name: "ContainerLogsIssueState", typeOf: typeOf[containerlogs.IssueState]()},
	{name: "RefreshJobState", typeOf: typeOf[refresh.JobState]()},
	{name: "ErrorStatusReason", typeOf: typeOf[errorstatus.Reason](), valuesName: "ERROR_STATUS_REASONS"},
	{name: "ErrorStatusCategory", typeOf: typeOf[errorstatus.Category](), valuesName: "ERROR_STATUS_CATEGORIES"},
}

var contractAliases = []aliasSpec{
	{name: "ClusterNodeRow", target: "ClusterNodeSnapshotEntry"},
}

var snapshotEnvelopeType = typeOf[refresh.Snapshot]()
var telemetrySummaryType = typeOf[telemetry.Summary]()
