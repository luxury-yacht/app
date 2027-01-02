// This feature is type-checked by TestSessionAndWorkspaceOwnership.
package ownership

import (
	views "github.com/luxury-yacht/app/internal/panelwindow"
	"k8s.io/apimachinery/pkg/watch"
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

type history []views.WorkspaceDirectory

func allocateDirectories() {
	_ = make(history, 2)
	_ = make(chan views.WorkspaceDirectory, 1)
	_ = make(chan *views.WorkspaceDirectory, 1)
}

func startExtraFeed(reflector *cache.Reflector, informer cache.SharedIndexInformer, local *watch.Broadcaster) {
	_ = reflector.ListAndWatch
	_ = reflector.ListAndWatchWithContext
	_ = reflector.RunWithContext
	_ = informer.RunWithContext
	_ = local.Watch // subscribes to a local queue without opening a Kubernetes watch
}

// Access by an alias of the directory owner stays with that owner. A new
// write method has no external callers until it gets an explicit contract.
type sampleDirectory struct{ selected string }
type sampleOwner = sampleDirectory

func (d *sampleOwner) selectCluster(id string) { d.selected = id }
func (d *sampleDirectory) selection() string   { return d.selected }

func extraWriter(d *sampleDirectory) {
	d.selectCluster(d.selection())
}
