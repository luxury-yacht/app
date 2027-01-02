// This feature is type-checked by TestSessionAndWorkspaceOwnership.
package ownership

import (
	views "github.com/luxury-yacht/app/internal/panelwindow"
	"k8s.io/client-go/dynamic"
	core "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/tools/cache"
)

func unownedWatches(pods core.PodInterface, custom dynamic.ResourceInterface, list *cache.ListWatch, local preview) {
	_ = pods.Watch
	_ = custom.Watch
	_ = cache.NewListWatchFromClient
	_ = list.WatchWithContext
	_ = list.WatchFunc
	_ = list.WatchFuncWithContext
	local.Watch()
}

// This local UI callback does not create a Kubernetes watch.
func (p preview) Watch() { p.SetWindowClusters([]string{"preview"}) }

func bypass(directory *views.WorkspaceDirectory) {
	write := directory.SetWindowClusters
	write("peer", []string{"cluster"})
	_ = views.NewWorkspaceDirectory()
	directory.ForgetAllWorkspacePages()
	directory.RemoveWindow("peer")
}

func indirect(directory *views.WorkspaceDirectory) {
	var writer interface{ SetWindowClusters(string, []string) } = directory
	writer.SetWindowClusters("peer", nil)
}

func secondDirectory() {
	type local = views.WorkspaceDirectory
	_ = &local{}
	_ = new(views.WorkspaceDirectory)
	_ = make([]views.WorkspaceDirectory, 2)
	_ = make([]*views.WorkspaceDirectory, 2) // references do not allocate a directory
}

type preview struct {
	SetWindowClusters func([]string)
}

// A real directory read and an unrelated local callback are both allowed.
func display(directory *views.WorkspaceDirectory, local preview) {
	window := directory.WorkspaceWindow("peer")
	local.SetWindowClusters(window.ClusterIDs)
}
