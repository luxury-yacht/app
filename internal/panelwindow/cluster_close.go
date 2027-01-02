package panelwindow

import "context"

type ClusterPanelCloseCommands interface {
	CloseClusterView(context.Context, string, string, int64) (bool, error)
	AcknowledgeClusterPanelClose(string, string, bool) error
}

// ClusterViewClose identifies the page and the scope of its panel approval.
// A shared view may leave without obtaining the floating panels' approval.
type ClusterViewClose struct {
	WindowName string
	ClusterID  string
	Page       int64
	Shared     bool
}

type ClusterPanelCloseEvent struct {
	TransactionID string `json:"transactionId"`
	WindowName    string `json:"windowName"`
	ClusterID     string `json:"clusterId"`
}

const (
	ClusterPanelCloseRequestedEventName = "cluster-panel-close:requested"
	ClusterPanelCloseSettledEventName   = "cluster-panel-close:settled"
)
