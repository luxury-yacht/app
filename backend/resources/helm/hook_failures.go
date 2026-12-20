package helm

import (
	"errors"
	"io"
	"slices"
	"time"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/kube"
	"helm.sh/helm/v4/pkg/release"
	"helm.sh/helm/v4/pkg/storage/driver"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
)

// uninstallFailureRecorder passes an uninstall's kube and storage calls
// through and keeps their errors, including those Helm only logs. In an
// uninstall only chart hooks create objects or wait for them, so those
// errors are hooks that failed in this run (a hook keeps the failed phase of
// an earlier run until it runs again); every other error is kept apart.
//
// Helm asks a kube client for a waiter with options when it offers one. The
// recorder does not, so every waiter comes from GetWaiter; the app sets no
// wait options to lose.
type uninstallFailureRecorder struct {
	kube.Interface
	hookFailures  []error
	otherFailures []error
}

// recordUninstallFailures makes cfg's kube client and release storage record
// their failures.
func recordUninstallFailures(cfg *action.Configuration) *uninstallFailureRecorder {
	recorder := &uninstallFailureRecorder{Interface: cfg.KubeClient}
	cfg.KubeClient = recorder
	cfg.Releases.Driver = recordingReleaseDriver{Driver: cfg.Releases.Driver, recorder: recorder}
	return recorder
}

func (r *uninstallFailureRecorder) Create(resources kube.ResourceList, options ...kube.ClientCreateOption) (*kube.Result, error) {
	result, err := r.Interface.Create(resources, options...)
	r.hookFailures = appendFailure(r.hookFailures, err)
	return result, err
}

func (r *uninstallFailureRecorder) Build(reader io.Reader, validate bool) (kube.ResourceList, error) {
	resources, err := r.Interface.Build(reader, validate)
	r.otherFailures = appendFailure(r.otherFailures, err)
	return resources, err
}

func (r *uninstallFailureRecorder) Delete(resources kube.ResourceList, policy metav1.DeletionPropagation) (*kube.Result, []error) {
	result, errs := r.Interface.Delete(resources, policy)
	r.otherFailures = append(r.otherFailures, errs...)
	return result, errs
}

func (r *uninstallFailureRecorder) GetWaiter(strategy kube.WaitStrategy) (kube.Waiter, error) {
	waiter, err := r.Interface.GetWaiter(strategy)
	if err != nil {
		r.otherFailures = append(r.otherFailures, err)
		return nil, err
	}
	return recordingWaiter{Waiter: waiter, recorder: r}, nil
}

// recordingWaiter records the failures of an uninstall's waits.
type recordingWaiter struct {
	kube.Waiter
	recorder *uninstallFailureRecorder
}

func (w recordingWaiter) WatchUntilReady(resources kube.ResourceList, timeout time.Duration) error {
	err := w.Waiter.WatchUntilReady(resources, timeout)
	w.recorder.hookFailures = appendFailure(w.recorder.hookFailures, err)
	return err
}

func (w recordingWaiter) WaitForDelete(resources kube.ResourceList, timeout time.Duration) error {
	err := w.Waiter.WaitForDelete(resources, timeout)
	w.recorder.otherFailures = appendFailure(w.recorder.otherFailures, err)
	return err
}

// recordingReleaseDriver keeps the failures of deleting release records, as
// the purge after the post-delete hooks does.
type recordingReleaseDriver struct {
	driver.Driver
	recorder *uninstallFailureRecorder
}

func (d recordingReleaseDriver) Delete(key string) (release.Releaser, error) {
	rel, err := d.Driver.Delete(key)
	d.recorder.otherFailures = appendFailure(d.recorder.otherFailures, err)
	return rel, err
}

func appendFailure(failures []error, err error) []error {
	if err == nil {
		return failures
	}
	return append(failures, err)
}

// chartHookOutcome classifies err, a failed uninstall, when one of its hooks
// failed in this run: the chart's outcome, unless another failure Helm
// reported with it is an application failure. It keeps the recorded failures
// typed in the chain under Helm's message, so a rejection of how the app built
// a request stays reportable.
func chartHookOutcome(err error, recorder *uninstallFailureRecorder) error {
	if len(recorder.hookFailures) == 0 {
		return err
	}
	failures := append(append([]error{err}, recorder.hookFailures...), recorder.otherFailures...)
	joined := errorstatus.WithMessage(err.Error(), errors.Join(failures...))
	if slices.ContainsFunc(recorder.otherFailures, isApplicationFailure) {
		return errorstatus.ApplicationFailure(joined)
	}
	return errorstatus.ClusterOutcome(joined)
}

func isApplicationFailure(err error) bool {
	return !errorstatus.Classify(err).Expected
}
