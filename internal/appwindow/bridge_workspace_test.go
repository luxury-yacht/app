package appwindow

import (
	"context"
	"errors"
	"testing"

	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/stretchr/testify/require"
)

type sharedWorkspaceBridgeRecorder struct {
	args []any
	err  error
}

func (r *sharedWorkspaceBridgeRecorder) record(args ...any) error                  { r.args = args; return r.err }
func (r *sharedWorkspaceBridgeRecorder) WithdrawRendererReady(string, int64) error { return nil }

func (r *sharedWorkspaceBridgeRecorder) AcknowledgePanelWorkspaceReady(windowName string, page int64) error {
	return r.record(windowName, page)
}
func (r *sharedWorkspaceBridgeRecorder) GetPanelWorkspace(windowName, clusterID string) (panelwindow.WorkspaceSnapshot, error) {
	return panelwindow.WorkspaceSnapshot{Revision: 7}, r.record(windowName, clusterID)
}
func (r *sharedWorkspaceBridgeRecorder) OpenPanelWorkspaceObject(windowName string, tab panelwindow.TabSnapshot) (panelwindow.PanelOpenResult, error) {
	return panelwindow.PanelOpenResult{Panel: panelwindow.WorkspacePanel{Tab: tab}, Render: true}, r.record(windowName, tab)
}
func (r *sharedWorkspaceBridgeRecorder) ClosePanelWorkspaceObject(windowName, clusterID, panelID string) error {
	return r.record(windowName, clusterID, panelID)
}
func (r *sharedWorkspaceBridgeRecorder) RequestPanelView(windowName, clusterID, panelID string, request panelwindow.PanelViewRequest) error {
	return r.record(windowName, clusterID, panelID, request)
}
func (r *sharedWorkspaceBridgeRecorder) ApplyWorkspaceCommand(windowName string, edit panelwindow.WorkspaceEdit) (uint64, error) {
	return 42, r.record(windowName, edit)
}
func (r *sharedWorkspaceBridgeRecorder) OpenClusterWindow(windowName, clusterID string) error {
	return r.record(windowName, clusterID)
}
func (r *sharedWorkspaceBridgeRecorder) RequestClusterTabTransfer(windowName string, request panelwindow.ClusterTabTransferRequest) error {
	return r.record(windowName, request)
}
func (r *sharedWorkspaceBridgeRecorder) AcceptClusterTabTransfer(windowName, id string, snapshot panelwindow.ClusterViewSnapshot) error {
	return r.record(windowName, id, snapshot)
}
func (r *sharedWorkspaceBridgeRecorder) AcknowledgeClusterTabTransfer(windowName, id string) error {
	return r.record(windowName, id)
}
func (r *sharedWorkspaceBridgeRecorder) FailClusterTabTransfer(windowName, id string) error {
	return r.record(windowName, id)
}

func TestSharedWorkspaceBridgePreservesIdentityAndReportsUnboundRegistry(t *testing.T) {
	tab := panelwindow.TabSnapshot{Kind: panelwindow.TabKindObject, PanelID: "api", ActiveView: "yaml", ObjectRef: panelwindow.ObjectReference{ClusterID: "production", Version: "v1", Kind: "Pod", Namespace: "payments", Name: "api"}}
	groups := []panelwindow.WorkspaceGroup{{ClusterID: "production", GroupID: "right", Tabs: []panelwindow.TabSnapshot{tab}, ActivePanelID: tab.PanelID}}
	edit := panelwindow.WorkspaceEdit{Page: 1, Sequence: 2, Views: &panelwindow.WorkspaceViews{Revision: 4}, Docked: &groups}
	viewRequest := panelwindow.PanelViewRequest{View: "yaml", EditYAML: true}
	request := panelwindow.ClusterTabTransferRequest{TransferID: "transfer-1", SourceWindowName: "workspace-1", TargetWindowName: "workspace-2", ClusterID: "production"}
	snapshot := panelwindow.ClusterViewSnapshot{SchemaVersion: 1, ViewState: "{}"}
	cases := []struct {
		name string
		call func(*Bridge) error
		want []any
	}{
		{"CloseClusterView", func(bridge *Bridge) error {
			allowed, err := bridge.CloseClusterView(context.Background(), "workspace-1", "production", 7)
			if err == nil {
				require.True(t, allowed)
			}
			return err
		}, []any{"workspace-1", "production", int64(7)}},
		{"AcknowledgeClusterPanelClose", func(bridge *Bridge) error {
			return bridge.AcknowledgeClusterPanelClose("workspace-1", "close-1", false)
		}, []any{"workspace-1", "close-1", false}},
		{"AcknowledgePanelWorkspaceReady", func(bridge *Bridge) error { return bridge.AcknowledgePanelWorkspaceReady("workspace-1", 7) }, []any{"workspace-1", int64(7)}},
		{"GetPanelWorkspace", func(bridge *Bridge) error {
			result, err := bridge.GetPanelWorkspace("workspace-1", "production")
			if err == nil {
				require.Equal(t, uint64(7), result.Revision)
			}
			return err
		}, []any{"workspace-1", "production"}},
		{"OpenPanelWorkspaceObject", func(bridge *Bridge) error {
			result, err := bridge.OpenPanelWorkspaceObject("workspace-1", tab)
			if err == nil {
				require.Equal(t, tab, result.Panel.Tab)
				require.True(t, result.Render)
			}
			return err
		}, []any{"workspace-1", tab}},
		{"ClosePanelWorkspaceObject", func(bridge *Bridge) error {
			return bridge.ClosePanelWorkspaceObject("workspace-1", "production", "api")
		}, []any{"workspace-1", "production", "api"}},
		{"RequestPanelView", func(bridge *Bridge) error {
			return bridge.RequestPanelView("workspace-1", "production", "api", viewRequest)
		}, []any{"workspace-1", "production", "api", viewRequest}},
		{"ApplyWorkspaceCommand", func(bridge *Bridge) error {
			revision, err := bridge.ApplyWorkspaceCommand("workspace-1", edit)
			if err == nil {
				require.Equal(t, uint64(42), revision)
			}
			return err
		}, []any{"workspace-1", edit}},
		{"OpenClusterWindow", func(bridge *Bridge) error {
			return bridge.OpenClusterWindow("workspace-1", "production")
		}, []any{"workspace-1", "production"}},
		{"RequestClusterTabTransfer", func(bridge *Bridge) error {
			return bridge.RequestClusterTabTransfer("workspace-1", request)
		}, []any{"workspace-1", request}},
		{"AcceptClusterTabTransfer", func(bridge *Bridge) error {
			return bridge.AcceptClusterTabTransfer("workspace-1", "transfer-1", snapshot)
		}, []any{"workspace-1", "transfer-1", snapshot}},
		{"AcknowledgeClusterTabTransfer", func(bridge *Bridge) error {
			return bridge.AcknowledgeClusterTabTransfer("workspace-1", "transfer-1")
		}, []any{"workspace-1", "transfer-1"}},
		{"FailClusterTabTransfer", func(bridge *Bridge) error {
			return bridge.FailClusterTabTransfer("workspace-1", "transfer-1")
		}, []any{"workspace-1", "transfer-1"}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			bridge := &Bridge{}
			require.ErrorContains(t, test.call(bridge), "registry is not available")
			recorder := &sharedWorkspaceBridgeRecorder{}
			bridge.Bind(&recordingNativeWindowRegistry{SharedWorkspaceCommands: recorder})
			require.NoError(t, test.call(bridge))
			require.Equal(t, test.want, recorder.args)
			recorder.err = errors.New("shared directory failed")
			require.ErrorIs(t, test.call(bridge), recorder.err)
		})
	}
}

func (r *sharedWorkspaceBridgeRecorder) CloseClusterView(ctx context.Context, windowName, clusterID string, page int64) (bool, error) {
	return true, r.record(windowName, clusterID, page)
}
func (r *sharedWorkspaceBridgeRecorder) AcknowledgeClusterPanelClose(windowName, transactionID string, allowed bool) error {
	return r.record(windowName, transactionID, allowed)
}
