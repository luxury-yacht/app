//go:build !headless

package backend

import (
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/stretchr/testify/require"
	"github.com/wailsapp/wails/v3/pkg/application"
)

func workspaceNativeDescriptor(name string) (panelwindow.NativeDescriptor, error) {
	if name != "workspace-1" {
		return panelwindow.NativeDescriptor{}, fmt.Errorf("native window %q is not registered", name)
	}
	return panelwindow.NativeDescriptor{
		SchemaVersion: panelwindow.NativeDescriptorSchemaVersion,
		Role:          panelwindow.NativeRoleWorkspace,
		Workspace:     &panelwindow.WorkspaceDescriptor{WindowName: name},
	}, nil
}

func TestNewWindowCommandReportsCreationRefusal(t *testing.T) {
	refused := fmt.Errorf("workspace switch in progress")
	shell := NewDesktopShell(nil, func() bool { return true }, nil, NewLogger(10), DesktopShellBindings{
		CreateWorkspaceWindow: func() error { return refused },
	})
	require.ErrorIs(t, shell.ExecuteApplicationMenuCommand("workspace-1", ApplicationMenuCommandNewWindow), refused)
}

func menuItems(menu *application.Menu) []*application.MenuItem {
	items := []*application.MenuItem{}
	for index := 0; ; index++ {
		item := menu.ItemAt(index)
		if item == nil {
			return items
		}
		items = append(items, item)
	}
}

func findSubmenu(t *testing.T, menu *application.Menu, label string) *application.Menu {
	t.Helper()
	for _, item := range menuItems(menu) {
		if item.Label() == label && item.GetSubmenu() != nil {
			return item.GetSubmenu()
		}
	}
	t.Fatalf("expected submenu %q", label)
	return nil
}

func TestAddMenuTextPreservesAccelerator(t *testing.T) {
	menu := application.NewMenu()
	addMenuText(menu, "Open Cluster", "CmdOrCtrl+o", func() {})

	want := "Ctrl+O"
	if runtime.GOOS == "darwin" {
		want = "Cmd+O"
	}
	require.Equal(t, want, menu.ItemAt(0).GetAccelerator())
}

func TestMenuEventCallbacksRequireRuntimeReadiness(t *testing.T) {
	ready := false
	events := []string{}
	app := NewDesktopShell(nil, func() bool { return ready }, func(name string, _ ...interface{}) {
		events = append(events, name)
	}, NewLogger(10), DesktopShellBindings{NativeWindowDescriptor: workspaceNativeDescriptor})
	require.Error(
		t,
		app.ExecuteApplicationMenuCommand("workspace-1", ApplicationMenuCommandOpenCluster),
	)
	require.Empty(t, events)

	ready = true
	require.NoError(
		t,
		app.ExecuteApplicationMenuCommand("workspace-1", ApplicationMenuCommandOpenCluster),
	)
	require.Equal(t, []string{"open-cluster"}, events)
}

func TestZoomInAcceleratorUsesThePhysicalEqualsKeyOnMacOS(t *testing.T) {
	require.Equal(t, "CmdOrCtrl+=", zoomInAccelerator("darwin"))
	require.Equal(t, "", zoomInAccelerator("windows"))
}

func TestDebugMenuEventsUseReadinessGuard(t *testing.T) {
	events := []string{}
	app := NewDesktopShell(nil, func() bool { return true }, func(name string, _ ...interface{}) {
		events = append(events, name)
	}, NewLogger(10), DesktopShellBindings{NativeWindowDescriptor: workspaceNativeDescriptor})

	for _, command := range []ApplicationMenuCommand{
		ApplicationMenuCommandOpenInspector,
		ApplicationMenuCommandToggleFocusDebug,
		ApplicationMenuCommandTogglePanelDebug,
		ApplicationMenuCommandToggleMapDebug,
		ApplicationMenuCommandToggleIconDebug,
		ApplicationMenuCommandToggleErrorDebug,
	} {
		require.NoError(t, app.ExecuteApplicationMenuCommand("workspace-1", command))
	}

	require.Equal(t, []string{
		"debug:open-inspector",
		"debug:toggle-focus-overlay",
		"debug:toggle-panel-overlay",
		"debug:toggle-map-overlay",
		"debug:toggle-icon-overlay",
		"debug:toggle-error-overlay",
	}, events)
}

func TestFileMenuOffersNewWindowAccelerator(t *testing.T) {
	fileMenu := findSubmenu(t, CreateMenu(&DesktopShell{sidebarVisible: true}), "File")
	for _, item := range menuItems(fileMenu) {
		if item.Label() != "New Window" {
			continue
		}
		want := "Ctrl+N"
		if runtime.GOOS == "darwin" {
			want = "Cmd+N"
		}
		require.Equal(t, want, item.GetAccelerator())
		return
	}
	t.Fatal("New Window menu item not found")
}

// ⌘K / Ctrl+K opens the command palette; ⇧⌘P / Ctrl+Shift+P stays a renderer backup.
func TestViewMenuOffersCommandPaletteAccelerator(t *testing.T) {
	viewMenu := findSubmenu(t, CreateMenu(&DesktopShell{sidebarVisible: true}), "View")
	for _, item := range menuItems(viewMenu) {
		if item.Label() != "Command Palette" {
			continue
		}
		want := "Ctrl+K"
		if runtime.GOOS == "darwin" {
			want = "Cmd+K"
		}
		require.Equal(t, want, item.GetAccelerator())
		return
	}
	t.Fatal("Command Palette menu item not found")
}

func TestDesktopShellReceivesWorkspaceWindowCreatorAtConstruction(t *testing.T) {
	called := false
	app := NewDesktopShell(nil, nil, nil, nil, DesktopShellBindings{
		CreateWorkspaceWindow: func() error { called = true; return nil },
	})

	require.NotNil(t, app.createWorkspaceWindow)
	app.createWorkspaceWindowFromMenu()
	require.True(t, called)
}

// ⇧⌘O / Ctrl+Shift+O opens a workspace, beside ⌘O / Ctrl+O for Open Cluster.
func TestFileMenuOffersOpenWorkspaceAccelerator(t *testing.T) {
	fileMenu := findSubmenu(t, CreateMenu(&DesktopShell{sidebarVisible: true}), "File")
	for _, item := range menuItems(fileMenu) {
		if item.Label() != "Open Workspace…" {
			continue
		}
		want := "Ctrl+Shift+O"
		if runtime.GOOS == "darwin" {
			want = "Cmd+Shift+O"
		}
		require.Equal(t, want, item.GetAccelerator())
		return
	}
	t.Fatal("Open Workspace… menu item not found")
}

// The File menu offers Manage Workspaces…, and its command reaches the app
// window, whose renderer opens the dialog on the "manage-workspaces" event.
func TestFileMenuManageWorkspacesReachesTheAppWindow(t *testing.T) {
	fileMenu := findSubmenu(t, CreateMenu(&DesktopShell{sidebarVisible: true}), "File")
	labels := []string{}
	for _, item := range menuItems(fileMenu) {
		labels = append(labels, item.Label())
	}
	require.Contains(t, labels, "Manage Workspaces…")

	events := []string{}
	shell := NewDesktopShell(nil, func() bool { return true }, func(name string, _ ...interface{}) {
		events = append(events, name)
	}, NewLogger(10), DesktopShellBindings{NativeWindowDescriptor: workspaceNativeDescriptor})
	require.NoError(t, shell.ExecuteApplicationMenuCommand("workspace-1", ApplicationMenuCommandManageWorkspaces))
	require.Equal(t, []string{"manage-workspaces"}, events)
}

func TestApplicationMenuCommandsShareOneTypedRoleAwareDispatcher(t *testing.T) {
	events := []string{}
	created := false
	shell := NewDesktopShell(
		nil,
		func() bool { return true },
		func(name string, _ ...interface{}) { events = append(events, name) },
		NewLogger(10),
		DesktopShellBindings{
			CreateWorkspaceWindow:  func() error { created = true; return nil },
			NativeWindowDescriptor: workspaceNativeDescriptor,
		},
	)

	require.NoError(t, shell.ExecuteApplicationMenuCommand("", ApplicationMenuCommandNewWindow))
	require.True(t, created)
	require.NoError(t, shell.ExecuteApplicationMenuCommand("workspace-1", ApplicationMenuCommandOpenCluster))
	require.Equal(t, []string{"open-cluster"}, events)
	require.ErrorContains(
		t,
		shell.ExecuteApplicationMenuCommand("panel-1", ApplicationMenuCommandOpenCluster),
		`native window "panel-1" is not registered`,
	)
	require.ErrorContains(
		t,
		shell.ExecuteApplicationMenuCommand("workspace-1", ApplicationMenuCommand("unknown")),
		`unknown application menu command "unknown"`,
	)
}

func TestNativeApplicationMenuRoutesDialogsFromTheFocusedPanelToItsOwner(t *testing.T) {
	for _, test := range []struct {
		command      ApplicationMenuCommand
		ownerCommand panelwindow.WorkspaceCommand
	}{
		{ApplicationMenuCommandSettings, panelwindow.WorkspaceCommandOpenSettings},
		{ApplicationMenuCommandAbout, panelwindow.WorkspaceCommandOpenAbout},
		{ApplicationMenuCommandCheckForUpdates, panelwindow.WorkspaceCommandOpenAbout},
	} {
		t.Run(string(test.command), func(t *testing.T) {
			wailsApp := application.New(application.Options{})
			panel := wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{Name: "panel-native-menu"})
			routed := []panelwindow.WorkspaceCommand{}
			checked := make(chan []panelwindow.WorkspaceCommand, 1)
			shell := NewDesktopShell(wailsApp, func() bool { return true }, nil, NewLogger(10), DesktopShellBindings{
				NativeWindowDescriptor: func(name string) (panelwindow.NativeDescriptor, error) {
					require.Equal(t, panel.Name(), name)
					return panelwindow.NativeDescriptor{
						Role:  panelwindow.NativeRolePanel,
						Panel: &panelwindow.WindowDescriptor{WindowName: name, State: panelwindow.WindowStateLive},
					}, nil
				},
				RoutePanelCommand: func(name string, command panelwindow.WorkspaceCommand) error {
					require.Equal(t, panel.Name(), name)
					routed = append(routed, command)
					return nil
				},
				UpdateCheck: func() error {
					checked <- append([]panelwindow.WorkspaceCommand(nil), routed...)
					return nil
				},
			})
			shell.currentWindow = func() application.Window { return panel }

			applicationMenuCallback(shell, test.command)()

			require.Equal(t, []panelwindow.WorkspaceCommand{test.ownerCommand}, routed)
			if test.command == ApplicationMenuCommandCheckForUpdates {
				select {
				case commands := <-checked:
					require.Equal(t, routed, commands, "show About before starting the update check")
				case <-time.After(time.Second):
					t.Fatal("expected update check")
				}
			}
		})
	}
}

func TestUntargetedNativeApplicationCommandsDoNotRequireACurrentWindow(t *testing.T) {
	events := []string{}
	created := false
	quit := false
	checked := make(chan struct{}, 1)
	shell := NewDesktopShell(
		application.New(application.Options{}),
		func() bool { return true },
		func(name string, _ ...interface{}) { events = append(events, name) },
		NewLogger(10),
		DesktopShellBindings{
			CreateWorkspaceWindow:  func() error { created = true; return nil },
			NativeWindowDescriptor: workspaceNativeDescriptor,
			UpdateCheck:            func() error { checked <- struct{}{}; return nil },
		},
	)
	shell.quitApplication = func() { quit = true }

	require.NoError(t, shell.ExecuteApplicationMenuCommand("", ApplicationMenuCommandNewWindow))
	require.NoError(t, shell.ExecuteApplicationMenuCommand("", ApplicationMenuCommandQuit))
	require.NoError(t, shell.ExecuteApplicationMenuCommand("", ApplicationMenuCommandSettings))
	require.NoError(t, shell.ExecuteApplicationMenuCommand("", ApplicationMenuCommandAbout))
	require.NoError(t, shell.ExecuteApplicationMenuCommand("", ApplicationMenuCommandCheckForUpdates))

	require.True(t, created)
	require.True(t, quit)
	require.Equal(t, []string{"open-settings", "open-about", "open-about"}, events)
	select {
	case <-checked:
	case <-time.After(time.Second):
		t.Fatal("expected update check")
	}
}

func TestApplicationMenuCommandCatalogIsUniqueAndHandled(t *testing.T) {
	commands := []ApplicationMenuCommand{
		ApplicationMenuCommandNewWindow,
		ApplicationMenuCommandOpenCluster,
		ApplicationMenuCommandClose,
		ApplicationMenuCommandSettings,
		ApplicationMenuCommandQuit,
		ApplicationMenuCommandHide,
		ApplicationMenuCommandCut,
		ApplicationMenuCommandCopy,
		ApplicationMenuCommandPaste,
		ApplicationMenuCommandSelectAll,
		ApplicationMenuCommandCommandPalette,
		ApplicationMenuCommandZoomIn,
		ApplicationMenuCommandZoomOut,
		ApplicationMenuCommandZoomReset,
		ApplicationMenuCommandToggleSidebar,
		ApplicationMenuCommandToggleObjectDiff,
		ApplicationMenuCommandToggleAppLogs,
		ApplicationMenuCommandToggleDiagnostics,
		ApplicationMenuCommandOpenInspector,
		ApplicationMenuCommandToggleFocusDebug,
		ApplicationMenuCommandTogglePanelDebug,
		ApplicationMenuCommandToggleMapDebug,
		ApplicationMenuCommandToggleIconDebug,
		ApplicationMenuCommandToggleErrorDebug,
		ApplicationMenuCommandMinimise,
		ApplicationMenuCommandMaximise,
		ApplicationMenuCommandRestore,
		ApplicationMenuCommandToggleMaximise,
		ApplicationMenuCommandBringAllToFront,
		ApplicationMenuCommandAbout,
		ApplicationMenuCommandCheckForUpdates,
	}
	seen := make(map[ApplicationMenuCommand]struct{}, len(commands))
	shell := NewDesktopShell(
		nil,
		func() bool { return true },
		func(string, ...interface{}) {},
		NewLogger(10),
		DesktopShellBindings{NativeWindowDescriptor: workspaceNativeDescriptor},
	)

	for _, command := range commands {
		_, duplicate := seen[command]
		require.Falsef(t, duplicate, "duplicate application menu command %q", command)
		seen[command] = struct{}{}

		err := shell.ExecuteApplicationMenuCommand("workspace-1", command)
		require.NotContains(t, fmt.Sprint(err), "unknown application menu command")
	}
}

func TestApplicationMenuCommandsTargetTheAuthenticatedWindow(t *testing.T) {
	wailsApp := application.New(application.Options{})
	wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{Name: "workspace-1"})
	shell := NewDesktopShell(
		wailsApp,
		func() bool { return true },
		nil,
		NewLogger(10),
		DesktopShellBindings{
			NativeWindowDescriptor: workspaceNativeDescriptor,
		},
	)

	require.NoError(
		t,
		shell.ExecuteApplicationMenuCommand("workspace-1", ApplicationMenuCommandOpenCluster),
	)
	for _, command := range []ApplicationMenuCommand{
		ApplicationMenuCommandMinimise,
		ApplicationMenuCommandMaximise,
		ApplicationMenuCommandRestore,
		ApplicationMenuCommandToggleMaximise,
	} {
		require.NoError(t, shell.ExecuteApplicationMenuCommand("workspace-1", command))
	}
	require.ErrorContains(
		t,
		shell.executeApplicationWindowCommand("workspace-1", ApplicationMenuCommand("unknown")),
		"unknown application window command",
	)

	require.ErrorContains(
		t,
		shell.ExecuteApplicationMenuCommand("workspace-missing", ApplicationMenuCommandOpenCluster),
		`native window "workspace-missing" is not registered`,
	)
}

func TestApplicationMenuWindowCommandsCanTargetALivePanelWindow(t *testing.T) {
	wailsApp := application.New(application.Options{})
	wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{Name: "panel-1"})
	shell := NewDesktopShell(
		wailsApp,
		func() bool { return true },
		nil,
		NewLogger(10),
		DesktopShellBindings{
			NativeWindowDescriptor: func(name string) (panelwindow.NativeDescriptor, error) {
				return panelwindow.NativeDescriptor{
					SchemaVersion: panelwindow.NativeDescriptorSchemaVersion,
					Role:          panelwindow.NativeRolePanel,
					Panel: &panelwindow.WindowDescriptor{
						WindowName: name,
						State:      panelwindow.WindowStateLive,
					},
				}, nil
			},
		},
	)

	for _, command := range []ApplicationMenuCommand{
		ApplicationMenuCommandMinimise,
		ApplicationMenuCommandMaximise,
		ApplicationMenuCommandRestore,
		ApplicationMenuCommandToggleMaximise,
	} {
		require.NoError(t, shell.ExecuteApplicationMenuCommand("panel-1", command))
	}
}

func TestApplicationMenuUpdateCheckTargetsTheCallerBeforeStartingDiscovery(t *testing.T) {
	events := []string{}
	checked := make(chan struct{}, 1)
	shell := NewDesktopShell(
		nil,
		func() bool { return true },
		func(name string, _ ...interface{}) { events = append(events, name) },
		NewLogger(10),
		DesktopShellBindings{
			NativeWindowDescriptor: workspaceNativeDescriptor,
			UpdateCheck: func() error {
				checked <- struct{}{}
				return nil
			},
		},
	)

	require.NoError(
		t,
		shell.ExecuteApplicationMenuCommand("workspace-1", ApplicationMenuCommandCheckForUpdates),
	)
	require.Equal(t, []string{"open-about"}, events)
	select {
	case <-checked:
	case <-time.After(time.Second):
		t.Fatal("update check did not start")
	}
}

func TestApplicationMenuPasteWithoutReadableClipboardIsANoop(t *testing.T) {
	events := []string{}
	shell := NewDesktopShell(nil, func() bool { return true },
		func(name string, _ ...interface{}) { events = append(events, name) }, NewLogger(10),
		DesktopShellBindings{NativeWindowDescriptor: func(string) (panelwindow.NativeDescriptor, error) {
			return panelwindow.NativeDescriptor{Role: panelwindow.NativeRoleWorkspace, Workspace: &panelwindow.WorkspaceDescriptor{WindowName: "workspace-1"}}, nil
		}})
	require.NoError(t, shell.ExecuteApplicationMenuCommand("workspace-1", ApplicationMenuCommandPaste))
	require.Empty(t, events)
}
