package appwindow

import (
	"context"

	"github.com/luxury-yacht/app/internal/panelwindow"
)

func (bridge *Bridge) OpenClusterWindow(windowName, clusterID string) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.OpenClusterWindow(windowName, clusterID)
}

func (bridge *Bridge) WithdrawRendererReady(windowName string, page int64) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.WithdrawRendererReady(windowName, page)
}

func (bridge *Bridge) AcknowledgePanelWorkspaceReady(windowName string, page int64) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.AcknowledgePanelWorkspaceReady(windowName, page)
}

func (bridge *Bridge) GetPanelWorkspace(windowName, clusterID string) (panelwindow.WorkspaceSnapshot, error) {
	registry, err := bridge.registryOrError()
	if err != nil {
		return panelwindow.WorkspaceSnapshot{}, err
	}
	return registry.GetPanelWorkspace(windowName, clusterID)
}

func (bridge *Bridge) OpenPanelWorkspaceObject(windowName string, tab panelwindow.TabSnapshot) (panelwindow.PanelOpenResult, error) {
	registry, err := bridge.registryOrError()
	if err != nil {
		return panelwindow.PanelOpenResult{}, err
	}
	return registry.OpenPanelWorkspaceObject(windowName, tab)
}

func (bridge *Bridge) ClosePanelWorkspaceObject(windowName, clusterID, panelID string) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.ClosePanelWorkspaceObject(windowName, clusterID, panelID)
}

func (bridge *Bridge) RequestPanelView(windowName, clusterID, panelID string, request panelwindow.PanelViewRequest) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.RequestPanelView(windowName, clusterID, panelID, request)
}

func (bridge *Bridge) ApplyWorkspaceCommand(windowName string, edit panelwindow.WorkspaceEdit) (uint64, error) {
	registry, err := bridge.registryOrError()
	if err != nil {
		return 0, err
	}
	return registry.ApplyWorkspaceCommand(windowName, edit)
}

func (bridge *Bridge) RequestClusterTabTransfer(windowName string, request panelwindow.ClusterTabTransferRequest) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.RequestClusterTabTransfer(windowName, request)
}

func (bridge *Bridge) AcceptClusterTabTransfer(windowName, transferID string, snapshot panelwindow.ClusterViewSnapshot) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.AcceptClusterTabTransfer(windowName, transferID, snapshot)
}

func (bridge *Bridge) AcknowledgeClusterTabTransfer(windowName, transferID string) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.AcknowledgeClusterTabTransfer(windowName, transferID)
}

func (bridge *Bridge) FailClusterTabTransfer(windowName, transferID string) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.FailClusterTabTransfer(windowName, transferID)
}

func (bridge *Bridge) CloseClusterView(ctx context.Context, windowName, clusterID string, page int64) (bool, error) {
	registry, err := bridge.registryOrError()
	if err != nil {
		return false, err
	}
	return registry.CloseClusterView(ctx, windowName, clusterID, page)
}

func (bridge *Bridge) AcknowledgeClusterPanelClose(windowName, transactionID string, allowed bool) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.AcknowledgeClusterPanelClose(windowName, transactionID, allowed)
}
