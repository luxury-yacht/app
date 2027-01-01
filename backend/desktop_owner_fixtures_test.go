//go:build !headless

package backend

import (
	"testing"

	sentryreporting "github.com/luxury-yacht/app/internal/sentry"
)

type lifecycleOwnerFixture struct {
	*engineOwnerFixture
	Lifecycle    *ApplicationLifecycle
	DesktopShell *DesktopShell
}

func newLifecycleOwnerFixture(t testing.TB, reporters ...sentryreporting.Reporter) *lifecycleOwnerFixture {
	t.Helper()
	base := newEngineOwnerFixture(reporters...)
	shell := NewDesktopShell(nil, base.signals.runtimeAvailable, base.signals.emitEvent, base.AppLogs.Logger(), DesktopShellBindings{KubeconfigSearchPaths: base.searchPaths.read})
	return &lifecycleOwnerFixture{engineOwnerFixture: base, DesktopShell: shell}
}

type desktopWorkspaceTestFixture struct {
	*workspaceCoordinatorTestFixture
	Lifecycle    *ApplicationLifecycle
	DesktopShell *DesktopShell
}

func newDesktopWorkspaceTestFixture(t testing.TB, reporters ...sentryreporting.Reporter) *desktopWorkspaceTestFixture {
	t.Helper()
	host := newLifecycleOwnerFixture(t, reporters...)
	owner := host.cluster(host.DesktopShell, reporters...).refresh().workspace(t)
	return &desktopWorkspaceTestFixture{
		workspaceCoordinatorTestFixture: owner,
		DesktopShell:                    host.DesktopShell,
		Lifecycle: newApplicationLifecycle(host.signals, ApplicationLifecycleDependencies{
			DesktopShell: host.DesktopShell, Logger: owner.AppLogs.Logger(),
			Preferences: owner.Preferences, ErrorReporting: owner.ErrorReporting,
			ClusterRuntime: owner.ClusterRuntime, Refresh: owner.Refresh, Workspace: owner.Workspace, Operations: owner.Operations,
		}),
	}
}

type updateCoordinatorTestFixture struct {
	*lifecycleOwnerFixture
	Updates *UpdateCoordinator
}

func newUpdateCoordinatorTestFixture(t testing.TB, configured ...ApplicationUpdateOptions) *updateCoordinatorTestFixture {
	t.Helper()
	base := newLifecycleOwnerFixture(t)
	var options ApplicationUpdateOptions
	if len(configured) > 0 {
		options = configured[0]
	}
	updates := NewUpdateCoordinator(
		base.DesktopShell, base.signals.CtxOrBackground, base.signals.emitEvent,
		base.AppLogs.Logger(), options,
	)
	base.Lifecycle = newApplicationLifecycle(base.signals, ApplicationLifecycleDependencies{
		DesktopShell: base.DesktopShell, Logger: base.AppLogs.Logger(), Updates: updates,
	})
	return &updateCoordinatorTestFixture{lifecycleOwnerFixture: base, Updates: updates}
}

// settingsEffectsTestFixture includes every owner targeted by the single
// PreferencesService settings-effect dispatcher, plus reset persistence.
type settingsEffectsTestFixture struct {
	*desktopWorkspaceTestFixture
	ErrorReporting *ErrorReportingService
	Favorites      *FavoritesService
	UIState        *UIStateStore
	Updates        *UpdateCoordinator
	DataManagement *DataManagementCoordinator
}

func newSettingsEffectsTestFixture(t testing.TB, reporters ...sentryreporting.Reporter) *settingsEffectsTestFixture {
	t.Helper()
	fixture := newDesktopWorkspaceTestFixture(t, reporters...)
	errorReporting := fixture.ErrorReporting
	updates := NewUpdateCoordinator(
		fixture.DesktopShell, fixture.signals.CtxOrBackground, fixture.signals.emitEvent,
		fixture.AppLogs.Logger(), ApplicationUpdateOptions{},
	)
	favorites := NewFavoritesService()
	uiState := NewUIStateStore(fixture.Workspace.PanelWorkspaceDirectory(), func(revision uint64) {
		fixture.signals.emitEvent(viewsResetEventName, revision)
	})
	staticState := newStaticAppStateCleaner("luxury-yacht")
	dataManagement := NewDataManagementCoordinator(DataManagementDependencies{
		Preferences: fixture.Preferences, Favorites: favorites, UIState: uiState,
		Updates: updates, StaticState: staticState,
		Attention: fixture.Attention, ErrorReporting: errorReporting,
		AppLogs: fixture.AppLogs, DesktopShell: fixture.DesktopShell,
		RuntimeAvailable: fixture.signals.runtimeAvailable, Context: fixture.signals.CtxOrBackground,
		FinishReset: fixture.Workspace.finishFactoryReset,
		WorkspaceMutation: func(name string, action func() error) error {
			return fixture.Workspace.runPreemptingSelectionMutation(name, func(_ *selectionMutation) error { return action() })
		},
		ClearSelection:    fixture.Workspace.clearKubeconfigSelection,
		ResetRuntime:      fixture.Refresh.ResetRuntimeState,
		ChangeSearchPaths: fixture.Workspace.changeKubeconfigSearchPaths,
	})
	fixture.Lifecycle = newApplicationLifecycle(fixture.signals, ApplicationLifecycleDependencies{
		DesktopShell: fixture.DesktopShell, Logger: fixture.AppLogs.Logger(), StartupState: staticState, Preferences: fixture.Preferences,
		ErrorReporting: errorReporting, ClusterRuntime: fixture.ClusterRuntime, Refresh: fixture.Refresh,
		Workspace: fixture.Workspace, Operations: fixture.Operations, Updates: updates,
	})
	return &settingsEffectsTestFixture{
		desktopWorkspaceTestFixture: fixture,
		ErrorReporting:              errorReporting,
		Favorites:                   favorites,
		UIState:                     uiState,
		Updates:                     updates,
		DataManagement:              dataManagement,
	}
}
