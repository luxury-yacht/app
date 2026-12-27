/*
 * backend/resources/helm/helm_releases_test.go
 *
 * Tests for Helm release operations.
 * - Covers Helm release operations behavior and edge cases.
 */

package helm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/action"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	"helm.sh/helm/v4/pkg/cli"
	"helm.sh/helm/v4/pkg/kube"
	releaseapi "helm.sh/helm/v4/pkg/release"
	releasecommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"

	"github.com/luxury-yacht/app/backend/internal/errorcapture"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/resources/common"
	sentryreporting "github.com/luxury-yacht/app/internal/sentry"
)

type recordingHelmLogger struct {
	cause     error
	operation sentryreporting.Operation
}

func (*recordingHelmLogger) Debug(string, ...string) {}
func (*recordingHelmLogger) Info(string, ...string)  {}
func (*recordingHelmLogger) Warn(string, ...string)  {}
func (*recordingHelmLogger) Error(string, ...string) {}

func (l *recordingHelmLogger) ErrorWithCauseAndOperation(
	err error,
	_ string,
	operation sentryreporting.Operation,
	_ ...string,
) {
	l.cause = err
	l.operation = operation
}

type testResourceResolver map[schema.GroupVersionKind]common.ResolvedResource

func (r testResourceResolver) ResolveResourceForGVK(_ context.Context, gvk schema.GroupVersionKind) (common.ResolvedResource, bool, error) {
	resolved, ok := r[gvk]
	return resolved, ok, nil
}

var helmTestResourceResolver = testResourceResolver{
	{Group: "", Version: "v1", Kind: "ConfigMap"}: {
		Group: "", Version: "v1", Kind: "ConfigMap", Resource: "configmaps", Namespaced: true,
	},
	{Group: "", Version: "v1", Kind: "Service"}: {
		Group: "", Version: "v1", Kind: "Service", Resource: "services", Namespaced: true,
	},
	{Group: "apps", Version: "v1", Kind: "Deployment"}: {
		Group: "apps", Version: "v1", Kind: "Deployment", Resource: "deployments", Namespaced: true,
	},
	{Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "ClusterRole"}: {
		Group: "rbac.authorization.k8s.io", Version: "v1", Kind: "ClusterRole", Resource: "clusterroles", Namespaced: false,
	},
}

// fakeKubeClient accepts every change. waiter, when set, replaces the waiter
// that reports hooks done at once.
type fakeKubeClient struct {
	waiter kube.Waiter
}

func (fakeKubeClient) Get(kube.ResourceList, bool) (map[string][]runtime.Object, error) {
	return map[string][]runtime.Object{}, nil
}
func (fakeKubeClient) Create(kube.ResourceList, ...kube.ClientCreateOption) (*kube.Result, error) {
	return &kube.Result{}, nil
}
func (fakeKubeClient) Delete(kube.ResourceList, metav1.DeletionPropagation) (*kube.Result, []error) {
	return &kube.Result{}, nil
}
func (fakeKubeClient) Update(kube.ResourceList, kube.ResourceList, ...kube.ClientUpdateOption) (*kube.Result, error) {
	return &kube.Result{}, nil
}
func (fakeKubeClient) Build(io.Reader, bool) (kube.ResourceList, error) {
	return kube.ResourceList{}, nil
}
func (fakeKubeClient) BuildTable(io.Reader, bool) (kube.ResourceList, error) {
	return kube.ResourceList{}, nil
}
func (fakeKubeClient) IsReachable() error { return nil }
func (fakeKubeClient) GetPodList(string, metav1.ListOptions) (*corev1.PodList, error) {
	return &corev1.PodList{}, nil
}
func (fakeKubeClient) OutputContainerLogsForPodList(*corev1.PodList, string, func(string, string, string) io.Writer) error {
	return nil
}

// GetWaiter refuses every strategy but the one the helm CLI defaults to: the
// others hold a delete or rollback until every object is gone or ready, and
// Helm's own client refuses an unset one.
func (c fakeKubeClient) GetWaiter(strategy kube.WaitStrategy) (kube.Waiter, error) {
	if strategy != kube.HookOnlyStrategy {
		return nil, fmt.Errorf("unexpected wait strategy %q", strategy)
	}
	if c.waiter != nil {
		return c.waiter, nil
	}
	return fakeWaiter{}, nil
}

// fakeWaiter reports every hook finished with hookErr, recording how long Helm
// would have waited for it.
type fakeWaiter struct {
	hookErr      error
	hookTimeouts *[]time.Duration
}

func (fakeWaiter) Wait(kube.ResourceList, time.Duration) error          { return nil }
func (fakeWaiter) WaitWithJobs(kube.ResourceList, time.Duration) error  { return nil }
func (fakeWaiter) WaitForDelete(kube.ResourceList, time.Duration) error { return nil }
func (w fakeWaiter) WatchUntilReady(_ kube.ResourceList, timeout time.Duration) error {
	if w.hookTimeouts != nil {
		*w.hookTimeouts = append(*w.hookTimeouts, timeout)
	}
	return w.hookErr
}

func TestExtractResourcesFromManifestDoesNotDefaultClusterScopedNamespace(t *testing.T) {
	t.Helper()

	manifest := `
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: reader
---
apiVersion: databases.example.com/v1alpha1
kind: Database
metadata:
  name: orders
---
`

	service := &Service{deps: Dependencies{Common: common.Dependencies{ResourceResolver: helmTestResourceResolver}}}
	resources := service.extractResourcesFromManifest(context.Background(), manifest, "release-ns")

	require.Equal(t, []HelmResource{
		{Kind: "ClusterRole", APIVersion: "rbac.authorization.k8s.io/v1", Name: "reader", Namespace: "", Scope: "cluster"},
		{Kind: "Database", APIVersion: "databases.example.com/v1alpha1", Name: "orders", Namespace: "release-ns"},
	}, resources)
}

func TestReleaseDetailsReturnsHistoryAndResources(t *testing.T) {
	t.Helper()

	now := time.Now()
	current := buildTestRelease("demo", "default", 2, now.Add(-3*time.Hour), now.Add(-time.Hour))
	current.Info.Description = "Upgrade complete"
	current.Info.Notes = "All good"
	current.Manifest = `
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: demo-config
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: demo
  namespace: default
`
	current.Labels = map[string]string{"owner": "platform"}

	previous := buildTestRelease("demo", "default", 1, now.Add(-6*time.Hour), now.Add(-5*time.Hour))
	previous.Info.Status = releasecommon.StatusSuperseded
	previous.Info.Description = "Initial install"
	previous.Manifest = current.Manifest

	service := newHelmServiceWithReleases(t, "default", previous, current)

	details, err := service.ReleaseDetails(context.Background(), "default", "demo")
	require.NoError(t, err)

	require.Equal(t, "helmrelease", details.Kind)
	require.Equal(t, "demo", details.Name)
	require.Equal(t, "default", details.Namespace)
	require.Equal(t, "demo-1.2.3", details.Chart)
	require.Equal(t, "2.0.0", details.AppVersion)
	require.Equal(t, 2, details.Revision)
	require.Equal(t, "deployed", details.Status)
	require.Equal(t, "deployed", details.StatusState)
	require.Equal(t, "ready", details.StatusPresentation)
	require.Equal(t, "info.status", details.StatusReason)
	require.Equal(t, current.Config, details.Values)
	require.Equal(t, "Upgrade complete", details.Description)
	require.Equal(t, "All good", details.Notes)
	require.Equal(t, map[string]string{"owner": "platform"}, details.Labels)
	require.Len(t, details.Resources, 2)
	require.Len(t, details.History, 2)
	require.Equal(t, 1, details.History[0].Revision)
	require.Equal(t, "superseded", details.History[0].Status)
	require.Equal(t, "ready", details.History[0].StatusPresentation)
	require.Equal(t, "info.status", details.History[0].StatusReason)
	require.Equal(t, 2, details.History[1].Revision)
	require.Equal(t, "deployed", details.History[1].Status)
	require.Equal(t, "ready", details.History[1].StatusPresentation)
}

func TestReleaseDetailsInitError(t *testing.T) {
	service := NewService(Dependencies{
		Common: common.Dependencies{
			EnsureClient: func(string) error { return nil },
		},
		ActionConfigFactory: func(*cli.EnvSettings, string) (*action.Configuration, error) {
			return nil, fmt.Errorf("init failure")
		},
	})

	_, err := service.ReleaseDetails(context.Background(), "default", "demo")
	require.Error(t, err)
	require.Contains(t, err.Error(), "init failure")
}

func TestReleaseDetailsReturnsErrorWhenReleaseMissing(t *testing.T) {
	store := storage.Init(driver.NewMemory())
	service := NewService(Dependencies{
		Common: common.Dependencies{
			EnsureClient: func(string) error { return nil },
		},
		ActionConfigFactory: func(*cli.EnvSettings, string) (*action.Configuration, error) {
			return &action.Configuration{
				Releases:   store,
				KubeClient: &fakeKubeClient{},
			}, nil
		},
	})

	_, err := service.ReleaseDetails(context.Background(), "default", "missing")
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to get release")
}

// The Values tab compares what the chart ships, what the user supplied, and
// what Helm rendered with; all three must come from the same stored revision.
func TestReleaseValuesBuildsChartDefaultsMergedAndOverridesFromOneRevision(t *testing.T) {
	release := buildTestRelease("demo", "observability", 4, time.Now().Add(-4*time.Hour), time.Now().Add(-30*time.Minute))
	release.Chart.Values = map[string]interface{}{
		"replicaCount":   1,
		"image":          map[string]interface{}{"repository": "nginx", "tag": ""},
		"podAnnotations": map[string]interface{}{},
		"legacy":         "chart",
	}
	release.Chart.SetDependencies(&chart.Chart{
		Metadata: &chart.Metadata{Name: "redis", Version: "1.0.0"},
		Values:   map[string]interface{}{"port": 6379},
	})
	release.Config = map[string]interface{}{
		"replicaCount": 3,
		"image":        map[string]interface{}{"tag": "v2"},
		"legacy":       nil,
	}
	service := newHelmServiceWithReleases(t, "observability", release)

	values, revision, err := service.ReleaseValues("observability", "demo")
	require.NoError(t, err)
	require.Equal(t, 4, revision)

	// Defaults keep overridden keys, empty maps, and subchart defaults.
	require.Equal(t, map[string]interface{}{
		"replicaCount":   1,
		"image":          map[string]interface{}{"repository": "nginx", "tag": ""},
		"podAnnotations": map[string]interface{}{},
		"legacy":         "chart",
		"redis":          map[string]interface{}{"port": 6379, "global": map[string]interface{}{}},
	}, values.Defaults)
	// Merged is what Helm rendered with: overrides win and null removes a key.
	require.Equal(t, map[string]interface{}{
		"replicaCount":   3,
		"image":          map[string]interface{}{"repository": "nginx", "tag": "v2"},
		"podAnnotations": map[string]interface{}{},
		"redis":          map[string]interface{}{"port": 6379, "global": map[string]interface{}{}},
	}, values.Merged)
	// Overrides are the user-supplied values exactly, including the null.
	require.Equal(t, map[string]interface{}{
		"replicaCount": 3,
		"image":        map[string]interface{}{"tag": "v2"},
		"legacy":       nil,
	}, values.Overrides)
}

// The Values tab marks subchart copies of global overrides, which needs the
// value path of every subchart, nested ones included.
func TestReleaseValuesReportsNestedSubchartPaths(t *testing.T) {
	release := buildTestRelease("demo", "observability", 2, time.Now().Add(-time.Hour), time.Now())
	sentinel := &chart.Chart{Metadata: &chart.Metadata{Name: "sentinel", Version: "1.0.0"}}
	redis := &chart.Chart{Metadata: &chart.Metadata{Name: "redis", Version: "1.0.0"}}
	redis.SetDependencies(sentinel)
	release.Chart.SetDependencies(redis, &chart.Chart{Metadata: &chart.Metadata{Name: "postgresql", Version: "1.0.0"}})
	service := newHelmServiceWithReleases(t, "observability", release)

	values, _, err := service.ReleaseValues("observability", "demo")
	require.NoError(t, err)
	require.Equal(t, [][]string{{"redis"}, {"redis", "sentinel"}, {"postgresql"}}, values.SubchartPaths)
}

func newHelmServiceWithReleases(t *testing.T, namespace string, releases ...*release.Release) *Service {
	t.Helper()
	store := storage.Init(driver.NewMemory())
	for _, rel := range releases {
		// Ensure namespace matches the request scope.
		rel.Namespace = namespace
		require.NoError(t, store.Create(rel))
	}

	factory := func(_ *cli.EnvSettings, _ string) (*action.Configuration, error) {
		return &action.Configuration{
			Releases:   store,
			KubeClient: &fakeKubeClient{},
		}, nil
	}

	return NewService(Dependencies{
		Common: common.Dependencies{
			EnsureClient: func(string) error { return nil },
		},
		ActionConfigFactory: factory,
	})
}

func buildTestRelease(name, namespace string, version int, first, last time.Time) *release.Release {
	ch := &chart.Chart{
		Metadata: &chart.Metadata{
			Name:        name,
			Version:     "1.2.3",
			AppVersion:  "2.0.0",
			Annotations: map[string]string{"maintainer": "team"},
		},
		Values: map[string]interface{}{
			"replicaCount": 1,
			"service": map[string]interface{}{
				"type": "LoadBalancer",
			},
		},
	}

	return &release.Release{
		Name:      name,
		Namespace: namespace,
		Chart:     ch,
		Config: map[string]interface{}{
			"service": map[string]interface{}{
				"type": "LoadBalancer",
			},
		},
		Manifest: "",
		Version:  version,
		Info: &release.Info{
			FirstDeployed: first,
			LastDeployed:  last,
			Status:        releasecommon.StatusDeployed,
			Description:   "Deploy succeeded",
			Notes:         "Chart deployed",
		},
	}
}

func TestReleaseManifestEnsureClientError(t *testing.T) {
	service := NewService(Dependencies{
		Common: common.Dependencies{
			EnsureClient: func(kind string) error {
				require.Equal(t, "HelmRelease", kind)
				return errors.New("no kube client")
			},
		},
	})

	_, _, err := service.ReleaseManifest("default", "web")
	require.Error(t, err)
	require.Contains(t, err.Error(), "no kube client")
}

func TestReleaseManifestInitError(t *testing.T) {
	tempDir := t.TempDir()
	missingConfig := filepath.Join(tempDir, "missing-kubeconfig")

	service := NewService(Dependencies{
		Common: common.Dependencies{
			EnsureClient:       func(string) error { return nil },
			SelectedKubeconfig: missingConfig,
		},
	})

	_, _, err := service.ReleaseManifest("default", "web")
	require.Error(t, err)
	require.Contains(t, err.Error(), "cluster unreachable")
}

func TestReleaseDetailsEnsureClientError(t *testing.T) {
	service := NewService(Dependencies{Common: common.Dependencies{
		EnsureClient: func(kind string) error {
			require.Equal(t, "HelmRelease", kind)
			return fmt.Errorf("ensure fail")
		},
	}})

	_, err := service.ReleaseDetails(context.Background(), "default", "demo")
	require.Error(t, err)
	require.Contains(t, err.Error(), "ensure fail")
}

func TestReleaseValuesEnsureClientError(t *testing.T) {
	service := NewService(Dependencies{Common: common.Dependencies{
		EnsureClient: func(string) error { return fmt.Errorf("ensure") },
	}})

	_, _, err := service.ReleaseValues("default", "demo")
	require.Error(t, err)
	require.Contains(t, err.Error(), "ensure")
}

func TestDeleteReleaseEnsureClientError(t *testing.T) {
	service := NewService(Dependencies{Common: common.Dependencies{
		EnsureClient: func(string) error { return fmt.Errorf("ensure") },
	}})

	_, err := service.DeleteRelease("default", "demo")
	require.Error(t, err)
	require.Contains(t, err.Error(), "ensure")
}

// A failure before the uninstall runs must be reported by DeleteRelease itself:
// the gateway no longer wraps Helm uninstall in a fallback capture.
func TestDeleteReleaseReportsSetupFailures(t *testing.T) {
	setupErr := errors.New("setup failed")
	tests := []struct {
		name string
		deps func(*recordingHelmLogger) Dependencies
	}{
		{
			name: "client unavailable",
			deps: func(logger *recordingHelmLogger) Dependencies {
				return Dependencies{Common: common.Dependencies{
					EnsureClient: func(string) error { return setupErr },
					Logger:       logger,
				}}
			},
		},
		{
			name: "action configuration fails",
			deps: func(logger *recordingHelmLogger) Dependencies {
				return Dependencies{
					Common: common.Dependencies{
						EnsureClient: func(string) error { return nil },
						Logger:       logger,
					},
					ActionConfigFactory: func(*cli.EnvSettings, string) (*action.Configuration, error) {
						return nil, setupErr
					},
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logger := &recordingHelmLogger{}
			_, err := NewService(tt.deps(logger)).DeleteRelease("default", "demo")

			require.ErrorIs(t, err, setupErr)
			require.ErrorIs(t, logger.cause, setupErr, "the setup failure is reported")
			require.True(t, errorcapture.IsTelemetryHandled(err), "the returned error is marked reported")
		})
	}
}

func TestDeleteReleaseRemovesRelease(t *testing.T) {
	release := buildTestRelease("demo", "default", 1, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
	store := storage.Init(driver.NewMemory())
	require.NoError(t, store.Create(release))

	service := NewService(Dependencies{
		Common: common.Dependencies{
			EnsureClient: func(string) error { return nil },
		},
		ActionConfigFactory: func(*cli.EnvSettings, string) (*action.Configuration, error) {
			return &action.Configuration{
				Releases:   store,
				KubeClient: &fakeKubeClient{},
			}, nil
		},
	})

	_, err := service.DeleteRelease("default", "demo")
	require.NoError(t, err)

	_, err = store.Get("demo", 1)
	require.Error(t, err)
}

func TestDeleteReleaseMissingReturnsError(t *testing.T) {
	store := storage.Init(driver.NewMemory())
	logger := &recordingHelmLogger{}
	service := NewService(Dependencies{
		Common: common.Dependencies{
			EnsureClient: func(string) error { return nil },
			Logger:       logger,
		},
		ActionConfigFactory: func(*cli.EnvSettings, string) (*action.Configuration, error) {
			return &action.Configuration{
				Releases:   store,
				KubeClient: &fakeKubeClient{},
			}, nil
		},
	})

	_, err := service.DeleteRelease("default", "missing")
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to delete Helm release")
	require.Error(t, logger.cause)
	require.Equal(t,
		common.DynamicResourceRequestOperation(common.DynamicResourceRequestSpec{
			Action: "delete", Group: "helm.sh", Version: "v3", Resource: "releases", Namespaced: true,
		}).WithPrivateResourceNames("missing"),
		logger.operation,
	)
}

func TestReleaseManifestReturnsContent(t *testing.T) {
	rel := buildTestRelease("demo", "ns1", 6, time.Now().Add(-time.Hour), time.Now())
	rel.Manifest = "kind: ConfigMap"
	store := storage.Init(driver.NewMemory())
	require.NoError(t, store.Create(rel))

	service := NewService(Dependencies{
		Common: common.Dependencies{
			EnsureClient: func(string) error { return nil },
		},
		ActionConfigFactory: func(*cli.EnvSettings, string) (*action.Configuration, error) {
			return &action.Configuration{
				Releases:   store,
				KubeClient: &fakeKubeClient{},
			}, nil
		},
	})

	out, revision, err := service.ReleaseManifest("ns1", "demo")
	require.NoError(t, err)
	require.Equal(t, "kind: ConfigMap", out)
	require.Equal(t, 6, revision)
}

// failingHookKubeClient stands in for a cluster where building a manifest
// fails with buildErr, creating a chart hook's objects with createErr, and
// deleting objects with deleteErr. A failing hook job is its waiter's.
type failingHookKubeClient struct {
	fakeKubeClient
	buildErr  error
	createErr error
	deleteErr error
}

func hooksFailWith(err error) failingHookKubeClient {
	return failingHookKubeClient{fakeKubeClient: fakeKubeClient{waiter: fakeWaiter{hookErr: err}}}
}

func (c failingHookKubeClient) Build(reader io.Reader, validate bool) (kube.ResourceList, error) {
	if c.buildErr != nil {
		return nil, c.buildErr
	}
	return c.fakeKubeClient.Build(reader, validate)
}

func (c failingHookKubeClient) Create(resources kube.ResourceList, options ...kube.ClientCreateOption) (*kube.Result, error) {
	if c.createErr != nil {
		return nil, c.createErr
	}
	return c.fakeKubeClient.Create(resources, options...)
}

func (c failingHookKubeClient) Delete(kube.ResourceList, metav1.DeletionPropagation) (*kube.Result, []error) {
	if c.deleteErr != nil {
		return &kube.Result{}, []error{c.deleteErr}
	}
	return &kube.Result{}, nil
}

func hookedRelease(rel *release.Release, events ...release.HookEvent) {
	rel.Hooks = []*release.Hook{{
		Name: "demo-hook", Kind: "Job", Path: "demo/templates/hook.yaml",
		Manifest: "kind: Job\nmetadata:\n  name: demo-hook\n", Events: events,
	}}
}

// A chart hook that fails in the cluster, before or after the release's objects
// are deleted, fails the delete and the user sees why; it is the chart's
// outcome, never reported as an app error.
func TestReleaseDeleteFailedByChartHookIsNotAnAppError(t *testing.T) {
	jobFailed := errors.New("job demo-hook failed: BackoffLimitExceeded")
	for _, event := range []release.HookEvent{release.HookPreDelete, release.HookPostDelete} {
		t.Run(string(event), func(t *testing.T) {
			store := storage.Init(driver.NewMemory())
			rel := buildTestRelease("demo", "default", 1, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
			hookedRelease(rel, event)
			require.NoError(t, store.Create(rel))
			logger := &recordingHelmLogger{}
			service := helmServiceOver(store, hooksFailWith(jobFailed))
			service.deps.Common.Logger = logger

			_, err := service.DeleteRelease("default", "demo")

			require.ErrorIs(t, err, jobFailed)
			require.True(t, errorstatus.Classify(err).Expected, "chart hook failure reported as an app error")
			require.True(t, errorstatus.Classify(logger.cause).Expected, "chart hook failure logged as an app error")
		})
	}
}

// A hook whose objects the cluster refuses to create fails the delete, before
// or after the release's objects go. The refusal is the cluster's answer, but
// a request only the app could have built wrong stays reportable.
func TestReleaseDeleteHookCreateFailureKeepsItsVerdict(t *testing.T) {
	jobs := schema.GroupResource{Group: "batch", Resource: "jobs"}
	for _, event := range []release.HookEvent{release.HookPreDelete, release.HookPostDelete} {
		for name, tt := range map[string]struct {
			createErr error
			expected  bool
		}{
			"denied by the cluster":            {apierrors.NewForbidden(jobs, "demo-hook", errors.New("quota exceeded")), true},
			"request the server cannot accept": {apierrors.NewGenericServerResponse(415, "create", jobs, "demo-hook", "", 0, false), false},
			// Helm's kube client joins one failure per resource.
			"one of two resources the server cannot accept": {errors.Join(
				apierrors.NewForbidden(jobs, "demo-hook", errors.New("quota exceeded")),
				apierrors.NewGenericServerResponse(415, "create", jobs, "demo-hook-config", "", 0, false)), false},
		} {
			t.Run(string(event)+"/"+name, func(t *testing.T) {
				store := storage.Init(driver.NewMemory())
				rel := buildTestRelease("demo", "default", 1, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
				hookedRelease(rel, event)
				require.NoError(t, store.Create(rel))
				logger := &recordingHelmLogger{}
				service := helmServiceOver(store, failingHookKubeClient{createErr: tt.createErr})
				service.deps.Common.Logger = logger

				_, err := service.DeleteRelease("default", "demo")

				require.ErrorIs(t, err, tt.createErr)
				require.Equal(t, tt.expected, errorstatus.Classify(err).Expected)
				require.Equal(t, tt.expected, errorstatus.Classify(logger.cause).Expected)
			})
		}
	}
}

// failingDeleteDriver is release storage whose deletes fail with err.
type failingDeleteDriver struct {
	driver.Driver
	err error
}

func (d failingDeleteDriver) Delete(string) (releaseapi.Releaser, error) { return nil, d.err }

// After a post-delete hook fails, Helm still purges the release's records and
// reports both failures as one. The hook's failure is the chart's, but a purge
// that failed for the app's own reason stays reportable.
func TestReleaseDeleteHookFailureKeepsPurgeFailureVerdict(t *testing.T) {
	secrets := schema.GroupResource{Resource: "secrets"}
	jobFailed := hooksFailWith(errors.New("job demo-hook failed: BackoffLimitExceeded"))
	// A hook the cluster refused is a Kubernetes answer, which alone would make
	// the whole failure look expected.
	hookDenied := failingHookKubeClient{createErr: apierrors.NewForbidden(schema.GroupResource{Group: "batch", Resource: "jobs"}, "demo-hook", errors.New("quota exceeded"))}
	for name, tt := range map[string]struct {
		hooks    failingHookKubeClient
		purgeErr error
		expected bool
	}{
		"purge denied by the cluster":                    {jobFailed, apierrors.NewForbidden(secrets, "sh.helm.release.v1.demo.v1", errors.New("denied")), true},
		"purge request the server cannot accept":         {jobFailed, apierrors.NewGenericServerResponse(415, "delete", secrets, "sh.helm.release.v1.demo.v1", "", 0, false), false},
		"purge application failure":                      {jobFailed, errors.New("invariant violated"), false},
		"purge application failure beside a denied hook": {hookDenied, errors.New("invariant violated"), false},
	} {
		t.Run(name, func(t *testing.T) {
			memory := driver.NewMemory()
			rel := buildTestRelease("demo", "default", 1, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
			hookedRelease(rel, release.HookPostDelete)
			require.NoError(t, storage.Init(memory).Create(rel))
			store := storage.Init(failingDeleteDriver{Driver: memory, err: tt.purgeErr})
			logger := &recordingHelmLogger{}
			service := helmServiceOver(store, tt.hooks)
			service.deps.Common.Logger = logger

			_, err := service.DeleteRelease("default", "demo")

			require.Error(t, err)
			require.Equal(t, tt.expected, errorstatus.Classify(err).Expected)
			require.Equal(t, tt.expected, errorstatus.Classify(logger.cause).Expected)
		})
	}
}

// A hook keeps the failed phase of an earlier run, such as a failed install,
// until Helm runs it again. A delete that fails before its hook runs (while
// cleaning up the hook's old objects or building its manifest) fails for its
// own reason, which stays reportable.
func TestReleaseDeleteFailureBeforeItsHookRunsStaysReportable(t *testing.T) {
	for name, kubeClient := range map[string]failingHookKubeClient{
		"hook cleanup fails": {deleteErr: errors.New("invariant violated")},
		"hook build fails":   {buildErr: errors.New("invariant violated")},
	} {
		t.Run(name, func(t *testing.T) {
			store := storage.Init(driver.NewMemory())
			rel := buildTestRelease("demo", "default", 1, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
			hookedRelease(rel, release.HookPostInstall, release.HookPreDelete)
			rel.Hooks[0].LastRun = release.HookExecution{Phase: release.HookPhaseFailed}
			require.NoError(t, store.Create(rel))

			_, err := helmServiceOver(store, kubeClient).DeleteRelease("default", "demo")

			require.Error(t, err)
			require.False(t, errorstatus.Classify(err).Expected)
		})
	}
}

// After a post-delete hook fails, Helm has already deleted the release's
// objects and still removes its history, so the failure is the only place
// left to say which objects it kept in the cluster.
func TestReleaseDeleteFailureNamesObjectsItLeftBehind(t *testing.T) {
	store := storage.Init(driver.NewMemory())
	rel := buildTestRelease("demo", "default", 1, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
	rel.Manifest = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: demo\n  annotations:\n    helm.sh/resource-policy: keep\n"
	hookedRelease(rel, release.HookPostDelete)
	require.NoError(t, store.Create(rel))
	jobFailed := errors.New("job demo-hook failed: BackoffLimitExceeded")

	_, err := helmServiceOver(store, hooksFailWith(jobFailed)).DeleteRelease("default", "demo")

	require.ErrorIs(t, err, jobFailed)
	status := errorstatus.Classify(err)
	require.Contains(t, status.Message, jobFailed.Error())
	require.Contains(t, status.Message, "[ConfigMap] demo")
	require.True(t, status.Expected, "chart hook failure reported as an app error")
}

// slowHookKubeClient stands in for a cluster where a chart hook outlasts
// Helm's wait for it: its job never finishes (finishErr is Helm's error), or
// the copy an earlier run left is still being deleted when Helm recreates it
// (deletionErr is the polling waiter's error).
type slowHookKubeClient struct {
	fakeKubeClient
	finishErr   error
	deletionErr error
}

// Build returns the hook's object for the hook's manifest; a release's own
// manifest builds to nothing, as fakeKubeClient's does.
func (c slowHookKubeClient) Build(reader io.Reader, _ bool) (kube.ResourceList, error) {
	manifest, err := io.ReadAll(reader)
	if err != nil || !strings.Contains(string(manifest), "demo-hook") {
		return kube.ResourceList{}, err
	}
	hook := &unstructured.Unstructured{}
	hook.SetAPIVersion("batch/v1")
	hook.SetKind("Job")
	hook.SetNamespace("default")
	hook.SetName("demo-hook")
	hook.SetAnnotations(map[string]string{release.HookAnnotation: "pre-delete,pre-rollback"})
	jobs := &meta.RESTMapping{
		Resource:         schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"},
		GroupVersionKind: schema.GroupVersionKind{Group: "batch", Version: "v1", Kind: "Job"},
		Scope:            meta.RESTScopeNamespace,
	}
	return kube.ResourceList{{Name: "demo-hook", Namespace: "default", Object: hook, Mapping: jobs}}, nil
}

func (c slowHookKubeClient) GetWaiter(strategy kube.WaitStrategy) (kube.Waiter, error) {
	switch strategy {
	case kube.HookOnlyStrategy:
		return fakeWaiter{hookErr: c.finishErr}, nil
	case kube.LegacyStrategy:
		return deletionWaiter{err: c.deletionErr}, nil
	}
	return nil, fmt.Errorf("unexpected wait strategy %q", strategy)
}

// deletionWaiter reports its deletion wait ending with err.
type deletionWaiter struct {
	fakeWaiter
	err error
}

func (w deletionWaiter) WaitForDelete(kube.ResourceList, time.Duration) error { return w.err }

// A chart hook that outlasts Helm's wait fails the delete or rollback as the
// chart's outcome, saying what did not happen in time. Helm's error carries its
// own deadline: left in, the delete action reads it as the cluster not
// answering, and the UI shows a generic timeout instead of Helm's message.
func TestReleaseActionsReportAHookThatOutlastsHelmsWait(t *testing.T) {
	stillRunning := errors.Join(
		errors.New("resource Job/default/demo-hook not ready. status: InProgress, message: Job in progress"),
		context.DeadlineExceeded)
	actions := map[string]func(*testing.T, kube.Interface) error{
		"delete": func(t *testing.T, kubeClient kube.Interface) error {
			store := storage.Init(driver.NewMemory())
			rel := buildTestRelease("demo", "default", 1, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
			hookedRelease(rel, release.HookPreDelete)
			require.NoError(t, store.Create(rel))
			_, err := helmServiceOver(store, kubeClient).DeleteRelease("default", "demo")
			return err
		},
		"rollback": func(t *testing.T, kubeClient kube.Interface) error {
			store := storage.Init(driver.NewMemory())
			revisions := buildRevisionChain(t, store, 2)
			hookedRelease(revisions[0], release.HookPreRollback)
			require.NoError(t, store.Update(revisions[0]))
			return helmServiceOver(store, kubeClient).RollbackRelease("default", "demo", 1)
		},
	}
	for name, tt := range map[string]struct {
		kubeClient slowHookKubeClient
		shows      string
	}{
		"hook never finishes":              {slowHookKubeClient{finishErr: stillRunning}, "status: InProgress"},
		"earlier hook still being deleted": {slowHookKubeClient{deletionErr: context.DeadlineExceeded}, "Job default/demo-hook"},
	} {
		for action, run := range actions {
			t.Run(name+"/"+action, func(t *testing.T) {
				err := run(t, tt.kubeClient)

				require.Error(t, err)
				require.NotErrorIs(t, err, context.DeadlineExceeded, "read as the cluster not answering")
				status := errorstatus.Classify(err)
				require.NotEqual(t, errorstatus.CategoryTimeout, status.Category, "shown as a generic timeout")
				require.Contains(t, status.Message, tt.shows)
				require.True(t, status.Expected, "chart hook outcome reported as an app error")
			})
		}
	}
}

func helmServiceOver(store *storage.Storage, kubeClient kube.Interface) *Service {
	return NewService(Dependencies{
		Common: common.Dependencies{
			EnsureClient: func(string) error { return nil },
		},
		ActionConfigFactory: func(*cli.EnvSettings, string) (*action.Configuration, error) {
			return &action.Configuration{
				Releases:   store,
				KubeClient: kubeClient,
			}, nil
		},
	})
}

// buildRevisionChain stores revisions 1..n of release demo in default, each
// with its own manifest and values; the last one is deployed.
func buildRevisionChain(t *testing.T, store *storage.Storage, n int) []*release.Release {
	t.Helper()
	start := time.Now().Add(-time.Duration(n+1) * time.Hour)
	revisions := make([]*release.Release, 0, n)
	for version := 1; version <= n; version++ {
		deployed := start.Add(time.Duration(version) * time.Hour)
		rel := buildTestRelease("demo", "default", version, start, deployed)
		rel.Manifest = fmt.Sprintf("kind: ConfigMap\nmetadata:\n  name: demo\ndata:\n  revision: %q\n", fmt.Sprint(version))
		rel.Config = map[string]interface{}{"revision": version}
		rel.Info.Status = releasecommon.StatusSuperseded
		if version == n {
			rel.Info.Status = releasecommon.StatusDeployed
		}
		require.NoError(t, store.Create(rel))
		revisions = append(revisions, rel)
	}
	return revisions
}

// The rollback dialog diffs each revision's rendered manifest against the
// current one. Helm's rollback replaces the latest revision whatever its
// status, so the latest is current even when its upgrade failed.
func TestReleaseHistoryReturnsEachRevisionManifestNewestFirst(t *testing.T) {
	store := storage.Init(driver.NewMemory())
	revisions := buildRevisionChain(t, store, 3)
	revisions[1].Info.Status = releasecommon.StatusDeployed
	revisions[1].Info.Description = "Upgrade complete"
	revisions[2].Info.Status = releasecommon.StatusFailed
	revisions[2].Info.Description = "Upgrade failed"
	require.NoError(t, store.Update(revisions[1]))
	require.NoError(t, store.Update(revisions[2]))

	history, err := helmServiceOver(store, &fakeKubeClient{}).ReleaseHistory("default", "demo")
	require.NoError(t, err)

	require.Len(t, history, 3)
	for index, entry := range history {
		source := revisions[len(revisions)-1-index]
		require.Equal(t, source.Version, entry.Revision)
		require.Equal(t, source.Manifest, entry.Manifest)
		require.True(t, source.Info.LastDeployed.Equal(entry.Deployed), "revision %d deploy time", entry.Revision)
		require.Equal(t, source.Info.Description, entry.Description)
		require.Equal(t, index == 0, entry.Current, "revision %d current", entry.Revision)
	}
}

func TestReleaseHistoryReportsMissingReleaseAsNotFound(t *testing.T) {
	_, err := helmServiceOver(storage.Init(driver.NewMemory()), &fakeKubeClient{}).ReleaseHistory("default", "gone")

	require.Equal(t, errorstatus.ReasonNotFound, errorstatus.Classify(err).Reason)
}

// Rolling back must reinstate the chosen revision's chart values and manifest
// as a new deployed revision and supersede the one it replaces, as `helm
// rollback` does. Hook waits keep the CLI's bound: Helm treats a zero timeout
// as no deadline, so a stuck hook would hang the rollback forever.
func TestRollbackReleaseReinstatesTheChosenRevision(t *testing.T) {
	store := storage.Init(driver.NewMemory())
	revisions := buildRevisionChain(t, store, 2)
	revisions[0].Hooks = []*release.Hook{{
		Name: "migrate", Kind: "Job", Path: "templates/migrate.yaml",
		Manifest: "kind: Job\nmetadata:\n  name: migrate\n",
		Events:   []release.HookEvent{release.HookPreRollback},
	}}
	require.NoError(t, store.Update(revisions[0]))
	var hookTimeouts []time.Duration
	kubeClient := fakeKubeClient{waiter: fakeWaiter{hookTimeouts: &hookTimeouts}}

	require.NoError(t, helmServiceOver(store, kubeClient).RollbackRelease("default", "demo", 1))

	latest := storedRevision(t, store, 3)
	require.Equal(t, 3, lastRevision(t, store))
	require.Equal(t, releasecommon.StatusDeployed, latest.Info.Status)
	require.Equal(t, revisions[0].Manifest, latest.Manifest)
	require.Equal(t, revisions[0].Config, latest.Config)
	require.Equal(t, releasecommon.StatusSuperseded, storedRevision(t, store, 2).Info.Status)
	require.Equal(t, []time.Duration{5 * time.Minute}, hookTimeouts)
}

func storedRevision(t *testing.T, store *storage.Storage, version int) *release.Release {
	t.Helper()
	record, err := store.Get("demo", version)
	require.NoError(t, err)
	rel, err := storedRelease(record)
	require.NoError(t, err)
	return rel
}

func lastRevision(t *testing.T, store *storage.Storage) int {
	t.Helper()
	record, err := store.Last("demo")
	require.NoError(t, err)
	rel, err := storedRelease(record)
	require.NoError(t, err)
	return rel.Version
}

// A delete waits for its hooks as long as `helm uninstall` does. Helm reads a
// zero timeout as 30 seconds, which would fail a delete whose hook backs up
// data or drains connections first.
func TestReleaseDeleteGivesHooksTheHelmCLITimeout(t *testing.T) {
	for _, event := range []release.HookEvent{release.HookPreDelete, release.HookPostDelete} {
		t.Run(string(event), func(t *testing.T) {
			store := storage.Init(driver.NewMemory())
			rel := buildTestRelease("demo", "default", 1, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
			hookedRelease(rel, event)
			require.NoError(t, store.Create(rel))
			var hookTimeouts []time.Duration
			kubeClient := fakeKubeClient{waiter: fakeWaiter{hookTimeouts: &hookTimeouts}}

			_, err := helmServiceOver(store, kubeClient).DeleteRelease("default", "demo")
			require.NoError(t, err)

			require.Equal(t, []time.Duration{5 * time.Minute}, hookTimeouts)
		})
	}
}

// Helm reads revision 0 as "the previous revision"; the dialog always names
// the revision it showed, so 0 and absent revisions must fail without
// writing a new revision.
func TestRollbackReleaseRejectsRevisionsNotInHistory(t *testing.T) {
	for _, revision := range []int{0, 7} {
		t.Run(fmt.Sprint(revision), func(t *testing.T) {
			store := storage.Init(driver.NewMemory())
			buildRevisionChain(t, store, 2)

			err := helmServiceOver(store, &fakeKubeClient{}).RollbackRelease("default", "demo", revision)

			require.Error(t, err)
			require.Equal(t, 2, lastRevision(t, store))
		})
	}
}

// Helm builds manifest objects that name no namespace into its settings'
// namespace, as `helm -n` does. Left unset it is the kubeconfig context's
// namespace, so a rollback or uninstall would change same-named objects in
// another namespace instead of the release's.
func TestReleaseChangesTargetTheReleaseNamespace(t *testing.T) {
	kubeconfig := filepath.Join(t.TempDir(), "config")
	require.NoError(t, os.WriteFile(kubeconfig, []byte(`apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "https://127.0.0.1:1"}}]
users: [{name: u, user: {}}]
contexts: [{name: ctx, context: {cluster: c, user: u, namespace: elsewhere}}]
current-context: ctx
`), 0o600))
	changes := map[string]func(*Service) error{
		"rollback": func(s *Service) error { return s.RollbackRelease("shop-ns", "demo", 1) },
		"delete": func(s *Service) error {
			_, err := s.DeleteRelease("shop-ns", "demo")
			return err
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			store := storage.Init(driver.NewMemory())
			for version := 1; version <= 2; version++ {
				rel := buildTestRelease("demo", "shop-ns", version, time.Now().Add(-time.Hour), time.Now())
				require.NoError(t, store.Create(rel))
			}
			var objectNamespace string
			service := NewService(Dependencies{
				Common: common.Dependencies{
					EnsureClient:       func(string) error { return nil },
					SelectedKubeconfig: kubeconfig,
					SelectedContext:    "ctx",
				},
				ActionConfigFactory: func(settings *cli.EnvSettings, _ string) (*action.Configuration, error) {
					objectNamespace = settings.Namespace()
					return &action.Configuration{Releases: store, KubeClient: &fakeKubeClient{}}, nil
				},
			})

			require.NoError(t, change(service))
			require.Equal(t, "shop-ns", objectNamespace)
		})
	}
}

// The app checks that a cluster's clients use its latest kubeconfig before it acts. Helm
// must not read the file again after that: it can name another cluster by then.
func TestHelmUsesTheConnectionThatTheAppChecked(t *testing.T) {
	var checked, later atomic.Int32
	server := func(requests *atomic.Int32) *httptest.Server {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"kind":"SecretList","apiVersion":"v1","metadata":{},"items":[]}`)
		}))
		t.Cleanup(server.Close)
		return server
	}
	connection := &rest.Config{Host: server(&checked).URL}
	for name, content := range map[string]string{
		"the file names another server now": `{apiVersion: v1, kind: Config,
clusters: [{name: c, cluster: {server: "` + server(&later).URL + `"}}],
users: [{name: u, user: {}}],
contexts: [{name: ctx, context: {cluster: c, user: u}}]}`,
		"the file is written just now":     `{apiVersion: v1, kind:`,
		"the file has other contexts only": `{apiVersion: v1, kind: Config}`,
	} {
		t.Run(name, func(t *testing.T) {
			kubeconfig := filepath.Join(t.TempDir(), "config")
			require.NoError(t, os.WriteFile(kubeconfig, []byte(content), 0o600))
			service := NewService(Dependencies{Common: common.Dependencies{
				EnsureClient:       func(string) error { return nil },
				SelectedKubeconfig: kubeconfig,
				SelectedContext:    "ctx",
				RestConfig:         connection,
			}})
			checked.Store(0)
			_, err := service.DeleteRelease("shop-ns", "demo")
			require.Error(t, err, "the cluster has no such release")
			require.NotZero(t, checked.Load())
			require.Zero(t, later.Load(), "Helm asked the server that the file names now")
		})
	}
}
