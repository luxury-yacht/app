package helm

import (
	"time"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/kube"
	release "helm.sh/helm/v4/pkg/release/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/cli-runtime/pkg/resource"
)

// hookDeletionWait makes Helm wait for a deleted chart hook to be gone before
// it creates the hook again, as Helm v3 did. Helm v4's hooks-only wait skips
// that wait, and a hook object with finalizers or dependents stays,
// terminating, under the name the new hook needs.
//
// Helm asks a kube client for a waiter with options when it offers one. This
// wrapper does not, so every waiter comes from GetWaiter; the app sets no
// wait options to lose.
type hookDeletionWait struct {
	kube.Interface
}

// waitForHookDeletion wraps cfg's kube client in a hookDeletionWait.
func waitForHookDeletion(cfg *action.Configuration) {
	cfg.KubeClient = hookDeletionWait{Interface: cfg.KubeClient}
}

func (c hookDeletionWait) GetWaiter(strategy kube.WaitStrategy) (kube.Waiter, error) {
	waiter, err := c.Interface.GetWaiter(strategy)
	if err != nil || strategy != kube.HookOnlyStrategy {
		return waiter, err
	}
	return hookDeletionWaiter{Waiter: waiter, client: c.Interface}, nil
}

// hookDeletionWaiter polls deleted chart hooks until they are gone, with the
// waiter Helm v3 used. A release's other objects keep the hooks-only waiter,
// which doesn't wait for them, as Helm v3 didn't without --wait.
type hookDeletionWaiter struct {
	kube.Waiter
	client kube.Interface
}

func (w hookDeletionWaiter) WaitForDelete(resources kube.ResourceList, timeout time.Duration) error {
	hooks := resources.Filter(isChartHook)
	if len(hooks) > 0 {
		polling, err := w.client.GetWaiter(kube.LegacyStrategy)
		if err != nil {
			return err
		}
		if err := polling.WaitForDelete(hooks, timeout); err != nil {
			return err
		}
	}
	return w.Waiter.WaitForDelete(resources.Difference(hooks), timeout)
}

// isChartHook reports an object built from a chart hook's manifest, which
// carries the helm.sh/hook annotation.
func isChartHook(info *resource.Info) bool {
	object, err := meta.Accessor(info.Object)
	if err != nil {
		return false
	}
	_, ok := object.GetAnnotations()[release.HookAnnotation]
	return ok
}
