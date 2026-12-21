package helm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/kube"
	release "helm.sh/helm/v4/pkg/release/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/cli-runtime/pkg/resource"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
)

// hookWait changes how Helm waits for chart hooks in two ways.
//
// It waits for a deleted chart hook to be gone before Helm creates the hook
// again, as Helm v3 did. Helm v4's hooks-only wait skips that wait, and a hook
// object with finalizers or dependents stays, terminating, under the name the
// new hook needs.
//
// It reports a hook that outlasts either wait as the chart's outcome, saying
// what did not happen in time (hookOutlastedWait).
//
// Helm asks a kube client for a waiter with options when it offers one. This
// wrapper does not, so every waiter comes from GetWaiter; the app sets no wait
// options to lose.
type hookWait struct {
	kube.Interface
}

// waitForHooks wraps cfg's kube client in a hookWait.
func waitForHooks(cfg *action.Configuration) {
	cfg.KubeClient = hookWait{Interface: cfg.KubeClient}
}

func (c hookWait) GetWaiter(strategy kube.WaitStrategy) (kube.Waiter, error) {
	waiter, err := c.Interface.GetWaiter(strategy)
	if err != nil || strategy != kube.HookOnlyStrategy {
		return waiter, err
	}
	return hookWaiter{Waiter: waiter, client: c.Interface}, nil
}

// hookWaiter polls deleted chart hooks until they are gone, with the waiter
// Helm v3 used. A release's other objects keep the hooks-only waiter, which
// doesn't wait for them, as Helm v3 didn't without --wait.
type hookWaiter struct {
	kube.Waiter
	client kube.Interface
}

func (w hookWaiter) WaitForDelete(resources kube.ResourceList, timeout time.Duration) error {
	hooks := resources.Filter(isChartHook)
	if len(hooks) > 0 {
		polling, err := w.client.GetWaiter(kube.LegacyStrategy)
		if err != nil {
			return err
		}
		if err := polling.WaitForDelete(hooks, timeout); err != nil {
			return hookOutlastedWait(err, "the earlier "+describeHooks(hooks)+" to be deleted", timeout)
		}
	}
	return w.Waiter.WaitForDelete(resources.Difference(hooks), timeout)
}

func (w hookWaiter) WatchUntilReady(resources kube.ResourceList, timeout time.Duration) error {
	err := w.Waiter.WatchUntilReady(resources, timeout)
	return hookOutlastedWait(err, "chart hook "+describeHooks(resources)+" to finish", timeout)
}

// hookOutlastedWait reports a hook wait that ran out of time as the chart's
// outcome, as a debug pod that never starts is: what did not happen in time,
// and what Helm saw. Helm's own deadline stays out of the error, because the
// delete action and the UI read a deadline as the cluster not answering. Any
// other failure passes through.
func hookOutlastedWait(err error, waitingFor string, timeout time.Duration) error {
	if !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	message := fmt.Sprintf("timed out after %s waiting for %s", timeout, waitingFor)
	if seen := withoutBareDeadline(err); seen != "" {
		message += ": " + seen
	}
	return errorstatus.ClusterOutcome(errors.New(message))
}

// withoutBareDeadline is what err says beside a bare deadline: Helm's status
// wait joins what it last saw of each object with the deadline itself.
func withoutBareDeadline(err error) string {
	parts := []error{err}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		parts = joined.Unwrap()
	}
	seen := make([]string, 0, len(parts))
	for _, part := range parts {
		if !errors.Is(part, context.DeadlineExceeded) || errors.Unwrap(part) != nil {
			seen = append(seen, part.Error())
		}
	}
	return strings.Join(seen, "; ")
}

// describeHooks names hook objects as "Job default/demo-hook".
func describeHooks(hooks kube.ResourceList) string {
	names := make([]string, 0, len(hooks))
	for _, hook := range hooks {
		name := hook.Name
		if hook.Namespace != "" {
			name = hook.Namespace + "/" + name
		}
		names = append(names, hook.Mapping.GroupVersionKind.Kind+" "+name)
	}
	return strings.Join(names, ", ")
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
