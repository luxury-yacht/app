// This feature is type-checked by TestSessionAndWorkspaceOwnership.
package ownership

import views "github.com/luxury-yacht/app/internal/panelwindow"

func bypass(directory *views.WorkspaceDirectory) {
	write := directory.SetWindowClusters
	write("peer", []string{"cluster"})
	_ = views.NewWorkspaceDirectory()
}

type preview struct {
	SetWindowClusters func([]string)
}

// A real directory read and an unrelated local callback are both allowed.
func display(directory *views.WorkspaceDirectory, local preview) {
	window := directory.WorkspaceWindow("peer")
	local.SetWindowClusters(window.ClusterIDs)
}
