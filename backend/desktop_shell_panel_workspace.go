//go:build !headless

package backend

import (
	"context"
	"fmt"
	"github.com/luxury-yacht/app/internal/panelwindow"
)

func (s *DesktopShell) OpenClusterWindow(windowName, clusterID string) error {
	if s.panelWorkspace == nil {
		return fmt.Errorf("panel workspace registry is not available")
	}
	return s.panelWorkspace.OpenClusterWindow(windowName, clusterID)
}

func (s *DesktopShell) WithdrawRendererReady(windowName string, page int64) error {
	if s.panelWorkspace == nil {
		return fmt.Errorf("panel workspace registry is not available")
	}
	return s.panelWorkspace.WithdrawRendererReady(windowName, page)
}

func (s *DesktopShell) AcknowledgePanelWorkspaceReady(windowName string, page int64) error {
	if s.panelWorkspace == nil {
		return fmt.Errorf("panel workspace registry is not available")
	}
	return s.panelWorkspace.AcknowledgePanelWorkspaceReady(windowName, page)
}

func (s *DesktopShell) GetPanelWorkspace(windowName, clusterID string) (panelwindow.WorkspaceSnapshot, error) {
	if s.panelWorkspace == nil {
		return panelwindow.WorkspaceSnapshot{}, fmt.Errorf("panel workspace registry is not available")
	}
	return s.panelWorkspace.GetPanelWorkspace(windowName, clusterID)
}

func (s *DesktopShell) OpenPanelWorkspaceObject(windowName string, tab panelwindow.TabSnapshot) (panelwindow.PanelOpenResult, error) {
	if s.panelWorkspace == nil {
		return panelwindow.PanelOpenResult{}, fmt.Errorf("panel workspace registry is not available")
	}
	return s.panelWorkspace.OpenPanelWorkspaceObject(windowName, tab)
}

func (s *DesktopShell) ClosePanelWorkspaceObject(windowName, clusterID, panelID string) error {
	if s.panelWorkspace == nil {
		return fmt.Errorf("panel workspace registry is not available")
	}
	return s.panelWorkspace.ClosePanelWorkspaceObject(windowName, clusterID, panelID)
}

func (s *DesktopShell) RequestPanelView(windowName, clusterID, panelID string, request panelwindow.PanelViewRequest) error {
	if s.panelWorkspace == nil {
		return fmt.Errorf("panel workspace registry is not available")
	}
	return s.panelWorkspace.RequestPanelView(windowName, clusterID, panelID, request)
}

func (s *DesktopShell) ApplyWorkspaceCommand(windowName string, edit panelwindow.WorkspaceEdit) (uint64, error) {
	if s.panelWorkspace == nil {
		return 0, fmt.Errorf("panel workspace registry is not available")
	}
	return s.panelWorkspace.ApplyWorkspaceCommand(windowName, edit)
}

func (s *DesktopShell) RequestClusterTabTransfer(windowName string, request panelwindow.ClusterTabTransferRequest) error {
	if s.panelWorkspace == nil {
		return fmt.Errorf("panel workspace registry is not available")
	}
	return s.panelWorkspace.RequestClusterTabTransfer(windowName, request)
}

func (s *DesktopShell) AcceptClusterTabTransfer(windowName, transferID string, snapshot panelwindow.ClusterViewSnapshot) error {
	if s.panelWorkspace == nil {
		return fmt.Errorf("panel workspace registry is not available")
	}
	return s.panelWorkspace.AcceptClusterTabTransfer(windowName, transferID, snapshot)
}

func (s *DesktopShell) AcknowledgeClusterTabTransfer(windowName, transferID string) error {
	if s.panelWorkspace == nil {
		return fmt.Errorf("panel workspace registry is not available")
	}
	return s.panelWorkspace.AcknowledgeClusterTabTransfer(windowName, transferID)
}

func (s *DesktopShell) FailClusterTabTransfer(windowName, transferID string) error {
	if s.panelWorkspace == nil {
		return fmt.Errorf("panel workspace registry is not available")
	}
	return s.panelWorkspace.FailClusterTabTransfer(windowName, transferID)
}

func (s *DesktopShell) CloseClusterView(ctx context.Context, windowName, clusterID string, page int64) (bool, error) {
	if s.panelWorkspace == nil {
		return false, fmt.Errorf("panel workspace registry is not available")
	}
	return s.panelWorkspace.CloseClusterView(ctx, windowName, clusterID, page)
}

func (s *DesktopShell) AcknowledgeClusterPanelClose(windowName, transactionID string, allowed bool) error {
	if s.panelWorkspace == nil {
		return fmt.Errorf("panel workspace registry is not available")
	}
	return s.panelWorkspace.AcknowledgeClusterPanelClose(windowName, transactionID, allowed)
}
