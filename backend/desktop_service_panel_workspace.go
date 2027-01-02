//go:build !headless

package backend

import (
	"context"
	"github.com/luxury-yacht/app/internal/panelwindow"
)

func (s *DesktopService) OpenClusterWindow(ctx context.Context, windowName, clusterID string) error {
	if err := validatePanelCommandCaller(ctx, windowName); err != nil {
		return err
	}
	return s.panelWindows.OpenClusterWindow(windowName, clusterID)
}

// WithdrawRendererReady is a window's renderer saying it cannot answer registry
// requests: its page has just started loading, or a crash screen replaced its
// app tree. page is the number of the page that sent it.
func (s *DesktopService) WithdrawRendererReady(ctx context.Context, windowName string, page int64) error {
	if err := validatePanelCommandCaller(ctx, windowName); err != nil {
		return err
	}
	return s.panelWindows.WithdrawRendererReady(windowName, page)
}

// AcknowledgePanelWorkspaceReady is a window's renderer announcing that it can
// answer registry requests. page is the number of the page that sent it.
func (s *DesktopService) AcknowledgePanelWorkspaceReady(ctx context.Context, windowName string, page int64) error {
	if err := validatePanelCommandCaller(ctx, windowName); err != nil {
		return err
	}
	return s.panelWindows.AcknowledgePanelWorkspaceReady(windowName, page)
}

func (s *DesktopService) GetPanelWorkspace(ctx context.Context, windowName, clusterID string) (panelwindow.WorkspaceSnapshot, error) {
	if err := validatePanelCommandCaller(ctx, windowName); err != nil {
		return panelwindow.WorkspaceSnapshot{}, err
	}
	return s.panelWindows.GetPanelWorkspace(windowName, clusterID)
}

func (s *DesktopService) OpenPanelWorkspaceObject(ctx context.Context, windowName string, tab panelwindow.TabSnapshot) (panelwindow.PanelOpenResult, error) {
	if err := validatePanelCommandCaller(ctx, windowName); err != nil {
		return panelwindow.PanelOpenResult{}, err
	}
	return s.panelWindows.OpenPanelWorkspaceObject(windowName, tab)
}

// ClosePanelWorkspaceObject removes a panel this renderer closed; publications
// only report arrangement, so a close must be explicit.
func (s *DesktopService) ClosePanelWorkspaceObject(ctx context.Context, windowName, clusterID, panelID string) error {
	if err := validatePanelCommandCaller(ctx, windowName); err != nil {
		return err
	}
	return s.panelWindows.ClosePanelWorkspaceObject(windowName, clusterID, panelID)
}

// RequestPanelView asks the window showing a panel to switch it to a view, such
// as Open Map or Edit YAML chosen in another window.
func (s *DesktopService) RequestPanelView(ctx context.Context, windowName, clusterID, panelID string, request panelwindow.PanelViewRequest) error {
	if err := validatePanelCommandCaller(ctx, windowName); err != nil {
		return err
	}
	return s.panelWindows.RequestPanelView(windowName, clusterID, panelID, request)
}

func (s *DesktopService) ApplyWorkspaceCommand(ctx context.Context, windowName string, edit panelwindow.WorkspaceEdit) (uint64, error) {
	if err := validatePanelCommandCaller(ctx, windowName); err != nil {
		return 0, err
	}
	return s.panelWindows.ApplyWorkspaceCommand(windowName, edit)
}

func (s *DesktopService) RequestClusterTabTransfer(ctx context.Context, windowName string, request panelwindow.ClusterTabTransferRequest) error {
	if err := validatePanelCommandCaller(ctx, windowName); err != nil {
		return err
	}
	return s.panelWindows.RequestClusterTabTransfer(windowName, request)
}

func (s *DesktopService) AcceptClusterTabTransfer(ctx context.Context, windowName, transferID string, snapshot panelwindow.ClusterViewSnapshot) error {
	if err := validatePanelCommandCaller(ctx, windowName); err != nil {
		return err
	}
	return s.panelWindows.AcceptClusterTabTransfer(windowName, transferID, snapshot)
}

func (s *DesktopService) AcknowledgeClusterTabTransfer(ctx context.Context, windowName, transferID string) error {
	if err := validatePanelCommandCaller(ctx, windowName); err != nil {
		return err
	}
	return s.panelWindows.AcknowledgeClusterTabTransfer(windowName, transferID)
}

func (s *DesktopService) FailClusterTabTransfer(ctx context.Context, windowName, transferID string) error {
	if err := validatePanelCommandCaller(ctx, windowName); err != nil {
		return err
	}
	return s.panelWindows.FailClusterTabTransfer(windowName, transferID)
}

func (s *DesktopService) CloseClusterView(ctx context.Context, windowName, clusterID string, page int64) (bool, error) {
	if err := validatePanelCommandCaller(ctx, windowName); err != nil {
		return false, err
	}
	return s.panelWindows.CloseClusterView(ctx, windowName, clusterID, page)
}

func (s *DesktopService) AcknowledgeClusterPanelClose(ctx context.Context, windowName, transactionID string, allowed bool) error {
	if err := validatePanelCommandCaller(ctx, windowName); err != nil {
		return err
	}
	return s.panelWindows.AcknowledgeClusterPanelClose(windowName, transactionID, allowed)
}
