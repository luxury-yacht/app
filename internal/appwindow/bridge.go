package appwindow

import (
	"context"
	"fmt"

	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/wailsapp/wails/v3/pkg/application"
)

type nativeWindowRegistry interface {
	OpenNamedWorkspace(context.Context, string, panelwindow.NamedWorkspace) error
	AcknowledgeNamedWorkspaceRestore(string, string) error
	CaptureNamedWorkspace(context.Context, string) (panelwindow.NamedWorkspace, error)
	SubmitNamedWorkspaceCapture(string, string, panelwindow.NamedWorkspaceAppView, string, panelwindow.WorkspaceCursor) error
	panelwindow.SharedWorkspaceCommands
	PrepareApplicationQuit() bool
	FocusMostRecent()
	CreateWorkspaceWindow() error
	WindowDescriptor(string) (panelwindow.NativeDescriptor, error)
	BeginPanelWindowOpen(panelwindow.GroupSnapshot) (panelwindow.WindowDescriptor, error)
	AcknowledgePanelWindowReady(string, string) (panelwindow.WindowDescriptor, error)
	BeginPanelWindowDock(string, string, panelwindow.GroupSnapshot) error
	AcknowledgePanelTransfer(string, string, bool) error
	FailPanelWindowTransfer(string, string, string) error
	AcknowledgePanelWindowClose(string) error
	AcknowledgeWorkspaceWindowClose(string) error
	RoutePanelWindowCommand(string, panelwindow.WorkspaceCommand) error
	PublishPanelWindowGroup(string, panelwindow.WorkspaceGroup) error
	RequestPanelTabClose(string, string) error
	RequestPanelTabTransfer(string, panelwindow.TabTransferRequest) error
	AcceptPanelTabTransfer(string, string) error
	FailPanelTabTransfer(string, string) error
	AcknowledgeApplicationQuitPreflight(string, string, bool) error
}

func (bridge *Bridge) CaptureNamedWorkspace(ctx context.Context, window string) (panelwindow.NamedWorkspace, error) {
	registry, err := bridge.registryOrError()
	if err != nil {
		return panelwindow.NamedWorkspace{}, err
	}
	return registry.CaptureNamedWorkspace(ctx, window)
}

func (bridge *Bridge) SubmitNamedWorkspaceCapture(window, id string, view panelwindow.NamedWorkspaceAppView, failure string, cursor panelwindow.WorkspaceCursor) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.SubmitNamedWorkspaceCapture(window, id, view, failure, cursor)
}

// Bridge breaks the startup cycle between backend composition
// and the native-window registry. It is bound once after both sides exist.
type Bridge struct {
	registry nativeWindowRegistry
}

func (bridge *Bridge) Bind(registry nativeWindowRegistry) {
	bridge.registry = registry
}

func (bridge *Bridge) registryOrError() (nativeWindowRegistry, error) {
	if bridge.registry == nil {
		return nil, fmt.Errorf("native window registry is not available")
	}
	return bridge.registry, nil
}

func (bridge *Bridge) PrepareApplicationQuit() bool {
	if bridge.registry == nil {
		return true
	}
	return bridge.registry.PrepareApplicationQuit()
}

func (bridge *Bridge) OnSecondInstanceLaunch(application.SecondInstanceData) {
	if bridge.registry != nil {
		bridge.registry.FocusMostRecent()
	}
}

func (bridge *Bridge) CreateWorkspaceWindow() error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.CreateWorkspaceWindow()
}

func (bridge *Bridge) IsWorkspaceWindow(windowName string) bool {
	if bridge.registry == nil {
		return false
	}
	descriptor, err := bridge.registry.WindowDescriptor(windowName)
	return err == nil && descriptor.Role == panelwindow.NativeRoleWorkspace
}

func (bridge *Bridge) NativeWindowDescriptor(
	windowName string,
) (panelwindow.NativeDescriptor, error) {
	registry, err := bridge.registryOrError()
	if err != nil {
		return panelwindow.NativeDescriptor{}, err
	}
	return registry.WindowDescriptor(windowName)
}

func (bridge *Bridge) BeginPanelWindowOpen(
	snapshot panelwindow.GroupSnapshot,
) (panelwindow.WindowDescriptor, error) {
	registry, err := bridge.registryOrError()
	if err != nil {
		return panelwindow.WindowDescriptor{}, err
	}
	return registry.BeginPanelWindowOpen(snapshot)
}

func (bridge *Bridge) AcknowledgePanelReady(
	windowName, transferID string,
) (panelwindow.WindowDescriptor, error) {
	registry, err := bridge.registryOrError()
	if err != nil {
		return panelwindow.WindowDescriptor{}, err
	}
	return registry.AcknowledgePanelWindowReady(windowName, transferID)
}

func (bridge *Bridge) BeginPanelWindowDock(
	windowName, targetPosition string,
	snapshot panelwindow.GroupSnapshot,
) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.BeginPanelWindowDock(windowName, targetPosition, snapshot)
}

func (bridge *Bridge) AcknowledgePanelTransfer(
	callerWindowName, transferID string,
	mounted bool,
) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.AcknowledgePanelTransfer(callerWindowName, transferID, mounted)
}

func (bridge *Bridge) FailPanelTransfer(
	callerWindowName, windowName, transferID string,
) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.FailPanelWindowTransfer(callerWindowName, windowName, transferID)
}

func (bridge *Bridge) AcknowledgePanelClose(windowName string) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.AcknowledgePanelWindowClose(windowName)
}

func (bridge *Bridge) AcknowledgeWorkspaceClose(callerWindowName string) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.AcknowledgeWorkspaceWindowClose(callerWindowName)
}

func (bridge *Bridge) RoutePanelCommand(windowName string, command panelwindow.WorkspaceCommand) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.RoutePanelWindowCommand(windowName, command)
}

func (bridge *Bridge) PublishPanelGroup(
	windowName string,
	group panelwindow.WorkspaceGroup,
) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.PublishPanelWindowGroup(windowName, group)
}

func (bridge *Bridge) RequestPanelTabClose(windowName, panelID string) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.RequestPanelTabClose(windowName, panelID)
}

func (bridge *Bridge) RequestPanelTabTransfer(
	callerWindowName string,
	request panelwindow.TabTransferRequest,
) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.RequestPanelTabTransfer(callerWindowName, request)
}

func (bridge *Bridge) AcceptPanelTabTransfer(
	callerWindowName, transferID string,
) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.AcceptPanelTabTransfer(callerWindowName, transferID)
}

func (bridge *Bridge) FailPanelTabTransfer(
	callerWindowName, transferID string,
) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.FailPanelTabTransfer(callerWindowName, transferID)
}

func (bridge *Bridge) AcknowledgeApplicationQuit(
	callerWindowName, transactionID string,
	allowed bool,
) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.AcknowledgeApplicationQuitPreflight(callerWindowName, transactionID, allowed)
}

func (bridge *Bridge) OpenNamedWorkspace(ctx context.Context, window string, snapshot panelwindow.NamedWorkspace) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.OpenNamedWorkspace(ctx, window, snapshot)
}

func (bridge *Bridge) AcknowledgeNamedWorkspaceRestore(window, failure string) error {
	registry, err := bridge.registryOrError()
	if err != nil {
		return err
	}
	return registry.AcknowledgeNamedWorkspaceRestore(window, failure)
}
