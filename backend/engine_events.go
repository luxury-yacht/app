package backend

const (
	appLogsAddedEventName               = "app-logs:added"
	appUpdateEventName                  = "app-update"
	clusterAuthFailedEventName          = "cluster:auth:failed"
	clusterAuthProgressEventName        = "cluster:auth:progress"
	clusterAuthRecoveredEventName       = "cluster:auth:recovered"
	clusterAuthRecoveringEventName      = "cluster:auth:recovering"
	clusterHealthDegradedEventName      = "cluster:health:degraded"
	clusterHealthHealthyEventName       = "cluster:health:healthy"
	clusterLifecycleEventName           = "cluster:lifecycle"
	clusterPauseChangedEventName        = "cluster:pause:changed"
	clusterPermissionsChangedEventName  = "cluster:permissions:changed"
	clusterScopeChangedEventName        = "cluster:scope:changed"
	kubeconfigAvailableChangedEventName = "kubeconfig:available-changed"
	appearanceModeChangedEventName      = "settings:appearance-mode-changed"
	preferencesChangedEventName         = "settings:preferences-changed"
	factoryResetEventName               = "settings:factory-reset"
	viewsResetEventName                 = "settings:views-reset"
	costProvidersChangedEventName       = "settings:cost-providers-changed"
	favoritesLibraryChangedEventName    = "favorites:library-changed"
)

type AppearanceModeChangedEvent struct {
	Mode string `json:"mode"`
}

type ClusterAuthEvent struct {
	ClusterID   string `json:"clusterId"`
	ClusterName string `json:"clusterName"`
	Reason      string `json:"reason"`
	Class       string `json:"class"`
	Kind        string `json:"kind"`
	Summary     string `json:"summary"`
	ExecCommand string `json:"execCommand"`
}

type ClusterAuthProgressEvent struct {
	ClusterID         string `json:"clusterId"`
	ClusterName       string `json:"clusterName"`
	Reason            string `json:"reason"`
	Class             string `json:"class"`
	Kind              string `json:"kind"`
	Summary           string `json:"summary"`
	ExecCommand       string `json:"execCommand"`
	SecondsUntilRetry int    `json:"secondsUntilRetry"`
	ErrorClass        string `json:"errorClass"`
}

type ClusterHealthEvent struct {
	ClusterID   string `json:"clusterId"`
	ClusterName string `json:"clusterName"`
	Reason      string `json:"reason,omitempty"`
}

type ClusterLifecycleEvent struct {
	ClusterID   string `json:"clusterId"`
	ClusterName string `json:"clusterName"`
	// Kubeconfig is the cluster's path:context, which tells same-named clusters apart.
	Kubeconfig    string                `json:"kubeconfig"`
	State         ClusterLifecycleState `json:"state"`
	PreviousState string                `json:"previousState"`
}

// ClusterPauseChangedEvent carries the new ClusterWorkspaceClusterState.PausedAt.
type ClusterPauseChangedEvent struct {
	ClusterID string `json:"clusterId"`
	PausedAt  int64  `json:"pausedAt"`
}

type ClusterPermissionsChangedEvent struct {
	ClusterID string `json:"clusterId"`
}

type ClusterScopeChangedEvent struct {
	ClusterID string `json:"clusterId"`
}
