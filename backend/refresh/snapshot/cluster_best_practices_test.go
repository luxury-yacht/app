package snapshot

import (
	"context"
	"encoding/gob"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	"github.com/luxury-yacht/app/backend/bestpractices"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domainpermissions"
	"github.com/luxury-yacht/app/backend/refresh/doorbell"
	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	pdbres "github.com/luxury-yacht/app/backend/resources/poddisruptionbudget"
)

type bestPracticesFixture struct {
	meta    ClusterMeta
	bell    *recordingBell
	index   *clusterBestPracticesIndex
	builder *ClusterBestPracticesBuilder
	// readiness is each store's data state as one cluster-wide partition;
	// unset means ready. parts, when set for a store, lists its partitions
	// instead.
	readiness map[schema.GroupVersionResource]refresh.ResourceReadiness
	parts     map[schema.GroupVersionResource][]ingest.PartitionReadiness
}

func newBestPracticesFixture(t *testing.T, namespacesReadable bool) *bestPracticesFixture {
	t.Helper()
	meta := ClusterMeta{ClusterID: "cluster-a", ClusterName: "A"}
	bell := newRecordingBell()
	t.Cleanup(bell.Stop)
	index := newClusterBestPracticesIndex(meta, bell)
	index.namespacesReadable = namespacesReadable
	index.services.readable = true
	index.budgets.readable = true
	f := &bestPracticesFixture{
		meta: meta, bell: bell, index: index,
		builder: &ClusterBestPracticesBuilder{
			index:   index,
			sources: clusterBestPracticesSources(func(string, string) bool { return true }),
		},
		readiness: map[schema.GroupVersionResource]refresh.ResourceReadiness{},
		parts:     map[schema.GroupVersionResource][]ingest.PartitionReadiness{},
	}
	index.partitions = func(gvr schema.GroupVersionResource) []ingest.PartitionReadiness {
		if parts, ok := f.parts[gvr]; ok {
			return parts
		}
		state, ok := f.readiness[gvr]
		if !ok {
			state = refresh.ResourceReadinessReady
		}
		return []ingest.PartitionReadiness{{State: state}}
	}
	return f
}

func (f *bestPracticesFixture) syncServices(t *testing.T, services ...*corev1.Service) {
	t.Helper()
	bundles := make([]ingest.Bundle, 0, len(services))
	for _, service := range services {
		bundles = append(bundles, projectedBundle(t, NewServiceIngestProjector(f.meta), service))
	}
	f.index.serviceSink().ReplaceBundles(bundles)
}

func (f *bestPracticesFixture) syncBudgets(budgets ...*policyv1.PodDisruptionBudget) {
	bundles := make([]ingest.Bundle, 0, len(budgets))
	for _, budget := range budgets {
		bundles = append(bundles, f.budgetBundle(budget))
	}
	f.index.budgetSink().ReplaceBundles(bundles)
}

// budgetBundle is the generic store's projection of the halves the index
// reads: the catalog summary and the descriptor's Practices half.
func (f *bestPracticesFixture) budgetBundle(budget *policyv1.PodDisruptionBudget) ingest.Bundle {
	return ingest.Bundle{
		Catalog:   objectcatalog.SummaryProjector(f.meta.ClusterID, pdbres.Identity)(budget),
		Practices: pdbres.StreamDescriptor.PracticesRow(budget),
	}
}

// joinDeployment passes every static check at baseline, so only the join
// checks can find it. Its pods carry app=<name>.
func joinDeployment(namespace, name string, replicas int32, probed bool) *appsv1.Deployment {
	container := sizedContainer()
	if probed {
		container.ReadinessProbe = &corev1.Probe{ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(8080)}}}
	}
	deployment := bestPracticesDeployment(namespace, name, corev1.PodSpec{Containers: []corev1.Container{container}})
	deployment.Spec.Replicas = ptr.To(replicas)
	deployment.Spec.Template.Labels = map[string]string{"app": name}
	return deployment
}

func joinService(namespace, name string, selector map[string]string) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, UID: types.UID("svc-" + namespace + "-" + name)},
		Spec:       corev1.ServiceSpec{Selector: selector},
	}
}

func joinBudget(namespace, name string, selector *metav1.LabelSelector) *policyv1.PodDisruptionBudget {
	return &policyv1.PodDisruptionBudget{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, UID: types.UID("pdb-" + namespace + "-" + name)},
		Spec:       policyv1.PodDisruptionBudgetSpec{Selector: selector},
	}
}

func (f *bestPracticesFixture) syncDeployments(t *testing.T, deployments ...*appsv1.Deployment) {
	t.Helper()
	project := NewDeploymentIngestProjector(f.meta)
	bundles := make([]ingest.Bundle, 0, len(deployments))
	for _, deployment := range deployments {
		bundles = append(bundles, projectedBundle(t, project, deployment))
	}
	f.index.objectSink(DeploymentGVR).ReplaceBundles(bundles)
}

func (f *bestPracticesFixture) build(t *testing.T, ctx context.Context, query string) ClusterBestPracticesSnapshot {
	t.Helper()
	if ctx == nil {
		ctx = context.Background()
	}
	snapshot, err := f.builder.Build(WithClusterMeta(ctx, f.meta), refresh.JoinClusterScope(f.meta.ClusterID, query))
	require.NoError(t, err)
	return snapshot.Payload.(ClusterBestPracticesSnapshot)
}

func (f *bestPracticesFixture) syncNamespaces(t *testing.T, namespaces ...*corev1.Namespace) {
	t.Helper()
	bundles := make([]ingest.Bundle, 0, len(namespaces))
	for _, namespace := range namespaces {
		bundles = append(bundles, projectedBundle(t, NewNamespaceIngestProjector(f.meta), namespace))
	}
	f.index.namespaceSink().ReplaceBundles(bundles)
}

func projectedBundle(t *testing.T, project ingest.ProjectFunc, obj runtime.Object) ingest.Bundle {
	t.Helper()
	raw, err := project(obj)
	require.NoError(t, err)
	return raw.(ingest.Bundle)
}

// sizedContainer passes every Resources and image check and the baseline
// standard, but not restricted (it does not declare runAsNonRoot).
func sizedContainer() corev1.Container {
	return corev1.Container{
		Name: "app", Image: "app:1.0",
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
			Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Mi")},
		},
	}
}

func hostNetworkSpec() corev1.PodSpec {
	return corev1.PodSpec{HostNetwork: true, Containers: []corev1.Container{sizedContainer()}}
}

func unsizedSpec() corev1.PodSpec {
	return corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "app:1.0"}}}
}

func bestPracticesDeployment(namespace, name string, spec corev1.PodSpec) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, UID: types.UID(namespace + "-" + name)},
		Spec:       appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: spec}},
	}
}

func bestPracticesNamespace(name string, labels map[string]string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("ns-" + name), Labels: labels}}
}

func bestPracticeRow(payload ClusterBestPracticesSnapshot, kind, name string) *BestPracticeFinding {
	for index := range payload.Rows {
		if payload.Rows[index].Ref.Kind == kind && payload.Rows[index].Ref.Name == name {
			return &payload.Rows[index]
		}
	}
	return nil
}

func bestPracticeCauseTypes(row *BestPracticeFinding) []string {
	if row == nil {
		return nil
	}
	ids := make([]string, 0, len(row.Causes))
	for _, cause := range row.Causes {
		ids = append(ids, cause.Type)
	}
	return ids
}

// A namespace labelled privileged must never flash Security findings while
// its labels are still unknown, and the findings must appear once they are.
func TestBestPracticesWithholdSecurityFindingsUntilNamespacesSync(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	spec := hostNetworkSpec()
	spec.Containers[0].Resources = corev1.ResourceRequirements{}
	f.index.objectSink(DeploymentGVR).ReplaceBundles([]ingest.Bundle{
		projectedBundle(t, NewDeploymentIngestProjector(f.meta), bestPracticesDeployment("apps", "web", spec)),
	})

	before := f.build(t, nil, "?limit=50")
	require.Contains(t, bestPracticeIssueKinds(before), "Namespace", "the table says Security findings are waiting")
	causes := bestPracticeCauseTypes(bestPracticeRow(before, "Deployment", "web"))
	require.Contains(t, causes, string(bestpractices.CheckBestEffort), "other categories do not wait for namespaces")
	require.NotContains(t, causes, string(bestpractices.CheckHostNamespaces))

	f.syncNamespaces(t, bestPracticesNamespace("apps", nil))
	after := f.build(t, nil, "?limit=50")
	require.NotContains(t, bestPracticeIssueKinds(after), "Namespace")
	require.Contains(t, bestPracticeCauseTypes(bestPracticeRow(after, "Deployment", "web")), string(bestpractices.CheckHostNamespaces))
}

// A namespace spill written before its store listed restores rows but no
// baseline, so the store still reads as syncing. Its rows may be stale (here
// the namespace is privileged now), so Security findings wait for the LIST,
// which then releases them and rings.
func TestBestPracticesWithholdSecurityFindingsAfterAnUnlistedNamespaceRestore(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncDeployments(t, bestPracticesDeployment("apps", "web", hostNetworkSpec()))
	project := NewNamespaceIngestProjector(f.meta)
	registerSpilledHalves(projectedBundle(t, project, bestPracticesNamespace("apps", nil)))
	spilled := ingest.NewProjectingStore(project)
	require.NoError(t, spilled.Add(bestPracticesNamespace("apps", nil)))
	path := filepath.Join(t.TempDir(), "namespaces.bundles")
	require.NoError(t, spilled.SpillBundles(path))

	restored := ingest.NewProjectingStore(project)
	restored.AddBundleSink(f.index.namespaceSink())
	_, err := restored.RestoreBundles(path, []string{""}, []string{""})
	require.NoError(t, err)
	// The manager reads a partition the restore did not cover as pending.
	f.readiness[NamespaceGVR] = refresh.ResourceReadinessPending

	before := f.build(t, nil, "?limit=50")
	require.Equal(t, []string{"Namespace"}, bestPracticeIssueKinds(before), "the table says Security findings are waiting")
	require.NotContains(t, bestPracticeCauseTypes(bestPracticeRow(before, "Deployment", "web")), string(bestpractices.CheckHostNamespaces))

	rings := len(f.ringsFor(ClusterBestPracticesDomainName))
	privileged := bestPracticesNamespace("apps", map[string]string{"pod-security.kubernetes.io/enforce": "privileged"})
	require.NoError(t, restored.Replace([]interface{}{privileged}, "5"))
	f.readiness[NamespaceGVR] = refresh.ResourceReadinessReady
	require.Greater(t, len(f.ringsFor(ClusterBestPracticesDomainName)), rings, "the first LIST rings")
	after := f.build(t, nil, "?limit=50")
	require.Empty(t, bestPracticeIssueKinds(after))
	require.NotContains(t, bestPracticeCauseTypes(bestPracticeRow(after, "Deployment", "web")), string(bestpractices.CheckHostNamespaces),
		"the namespace is privileged")
}

// registerSpilledHalves registers a bundle's halves for a spill, as the ingest
// manager does for its kinds. gob panics on a type registered twice.
func registerSpilledHalves(bundle ingest.Bundle) {
	for _, half := range []any{bundle.Table, bundle.Catalog, bundle.ObjectMap, bundle.Aggregate, bundle.Practices} {
		if half != nil {
			func() {
				defer func() { _ = recover() }()
				gob.Register(half)
			}()
		}
	}
}

// When namespaces cannot be listed, every namespace is held to baseline and
// the table says levels are unknown.
func TestBestPracticesHoldUnreadableNamespacesToBaseline(t *testing.T) {
	cases := []struct {
		name string
		f    func(t *testing.T) (*bestPracticesFixture, context.Context)
	}{
		{"namespaces not permitted", func(t *testing.T) (*bestPracticesFixture, context.Context) {
			return newBestPracticesFixture(t, false), nil
		}},
		{"namespace access revoked", func(t *testing.T) (*bestPracticesFixture, context.Context) {
			f := newBestPracticesFixture(t, true)
			f.syncNamespaces(t, bestPracticesNamespace("apps", map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}))
			f.readiness[NamespaceGVR] = refresh.ResourceReadinessUnavailable
			return f, nil
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, ctx := tc.f(t)
			spec := hostNetworkSpec()
			f.index.objectSink(DeploymentGVR).ReplaceBundles([]ingest.Bundle{
				projectedBundle(t, NewDeploymentIngestProjector(f.meta), bestPracticesDeployment("apps", "web", spec)),
			})
			payload := f.build(t, ctx, "?limit=50")
			require.Contains(t, bestPracticeIssueKinds(payload), "Namespace")
			causes := bestPracticeCauseTypes(bestPracticeRow(payload, "Deployment", "web"))
			require.Contains(t, causes, string(bestpractices.CheckHostNamespaces))
			require.NotContains(t, causes, string(bestpractices.CheckRunAsNonRoot), "restricted findings need a namespace that declares restricted")
		})
	}
}

// The namespace's Pod Security level decides which Security findings show:
// none for privileged, baseline when unlabelled, and restricted only where
// declared. Other categories apply everywhere.
func TestBestPracticesFollowTheNamespaceSecurityLevel(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t,
		bestPracticesNamespace("system", map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}),
		bestPracticesNamespace("apps", nil),
		bestPracticesNamespace("secure", map[string]string{"pod-security.kubernetes.io/warn": "restricted"}),
	)
	spec := hostNetworkSpec()
	spec.Containers[0].Image = "app:latest"
	var bundles []ingest.Bundle
	for _, namespace := range []string{"system", "apps", "secure"} {
		bundles = append(bundles, projectedBundle(t, NewDeploymentIngestProjector(f.meta), bestPracticesDeployment(namespace, namespace+"-web", spec)))
	}
	f.index.objectSink(DeploymentGVR).ReplaceBundles(bundles)

	payload := f.build(t, nil, "?limit=50")
	require.Equal(t, []string{string(bestpractices.CheckImageTag)}, bestPracticeCauseTypes(bestPracticeRow(payload, "Deployment", "system-web")))
	apps := bestPracticeCauseTypes(bestPracticeRow(payload, "Deployment", "apps-web"))
	require.Equal(t, []string{string(bestpractices.CheckHostNamespaces), string(bestpractices.CheckImageTag)}, apps)
	secure := bestPracticeCauseTypes(bestPracticeRow(payload, "Deployment", "secure-web"))
	require.Contains(t, secure, string(bestpractices.CheckHostNamespaces))
	require.Contains(t, secure, string(bestpractices.CheckRunAsNonRoot))
	require.Contains(t, secure, string(bestpractices.CheckImageTag))
}

// Replicas are checked through their template, so a Deployment's pods and a
// CronJob's Jobs add no rows; a pod with no owner is checked and reported bare.
func TestBestPracticesReportTemplatesNotReplicas(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("apps", nil))
	controller := func(apiVersion, kind string) []metav1.OwnerReference {
		return []metav1.OwnerReference{{APIVersion: apiVersion, Kind: kind, Name: "owner", UID: "owner-uid", Controller: ptr.To(true)}}
	}
	podProject := NewPodIngestProjector(f.meta, PodOwnerSources{})
	f.index.objectSink(PodGVR).ReplaceBundles([]ingest.Bundle{
		projectedBundle(t, podProject, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "web-abc", UID: "p1", OwnerReferences: controller("apps/v1", "ReplicaSet")}, Spec: unsizedSpec()}),
		projectedBundle(t, podProject, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "debug", UID: "p2"}, Spec: unsizedSpec()}),
	})
	f.index.objectSink(JobGVR).ReplaceBundles([]ingest.Bundle{
		projectedBundle(t, NewJobIngestProjector(f.meta), &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "nightly-1", UID: "j1", OwnerReferences: controller("batch/v1", "CronJob")},
			Spec:       batchv1.JobSpec{Template: corev1.PodTemplateSpec{Spec: unsizedSpec()}},
		}),
	})

	payload := f.build(t, nil, "?limit=50")
	require.Len(t, payload.Rows, 1)
	require.Contains(t, bestPracticeCauseTypes(bestPracticeRow(payload, "Pod", "debug")), string(bestpractices.CheckBarePod))
}

// One kind's relist replaces only that kind's findings.
func TestBestPracticesRelistReplacesOnlyItsOwnKind(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("apps", nil))
	f.index.objectSink(StatefulSetGVR).ReplaceBundles([]ingest.Bundle{
		projectedBundle(t, NewStatefulSetIngestProjector(f.meta), &appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "db", UID: "s1"},
			Spec:       appsv1.StatefulSetSpec{Template: corev1.PodTemplateSpec{Spec: unsizedSpec()}},
		}),
	})
	deployments := f.index.objectSink(DeploymentGVR)
	deployments.ReplaceBundles([]ingest.Bundle{projectedBundle(t, NewDeploymentIngestProjector(f.meta), bestPracticesDeployment("apps", "web", unsizedSpec()))})
	deployments.ReplaceBundles(nil)

	payload := f.build(t, nil, "?limit=50")
	require.Len(t, payload.Rows, 1)
	require.NotNil(t, bestPracticeRow(payload, "StatefulSet", "db"))
}

// Fixing an object's spec, or deleting it, removes its findings.
func TestBestPracticesFollowObjectUpdatesAndDeletes(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("apps", nil))
	sink := f.index.objectSink(DeploymentGVR)
	project := NewDeploymentIngestProjector(f.meta)
	sink.UpsertBundle(projectedBundle(t, project, bestPracticesDeployment("apps", "web", unsizedSpec())))
	sink.UpsertBundle(projectedBundle(t, project, bestPracticesDeployment("apps", "api", unsizedSpec())))
	require.Len(t, f.build(t, nil, "?limit=50").Rows, 2)

	fixed := bestPracticesDeployment("apps", "web", corev1.PodSpec{Containers: []corev1.Container{sizedContainer()}})
	sink.UpsertBundle(projectedBundle(t, project, fixed))
	sink.DeleteBundle(projectedBundle(t, project, bestPracticesDeployment("apps", "api", unsizedSpec())))
	require.Empty(t, f.build(t, nil, "?limit=50").Rows)
}

// Ignore rules share Attention's model: one object (pinned to its UID), one
// cluster, or every cluster.
func TestBestPracticesApplySharedIgnoreRules(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("apps", nil))
	spec := hostNetworkSpec()
	spec.Containers[0].Image = "app:latest"
	project := NewDeploymentIngestProjector(f.meta)
	web := projectedBundle(t, project, bestPracticesDeployment("apps", "web", spec))
	f.index.objectSink(DeploymentGVR).ReplaceBundles([]ingest.Bundle{web, projectedBundle(t, project, bestPracticesDeployment("apps", "api", unsizedSpec()))})
	webRef := projectedCatalogRef(t, web)
	staleRef := webRef
	staleRef.UID = "replaced-uid"

	f.index.SetIgnoreRules(AttentionIgnoreRules{
		ObjectFindings: []AttentionObjectFindingIgnore{
			{Ref: webRef, FindingType: string(bestpractices.CheckImageTag)},
			{Ref: staleRef, FindingType: string(bestpractices.CheckHostNamespaces)},
		},
		ClusterFindingTypes: []string{string(bestpractices.CheckNoCPURequest)},
		GlobalFindingTypes:  []string{string(bestpractices.CheckNoMemoryLimit)},
	})
	payload := f.build(t, nil, "?limit=50")
	require.Equal(t, []string{string(bestpractices.CheckHostNamespaces)}, bestPracticeCauseTypes(bestPracticeRow(payload, "Deployment", "web")))
	require.Equal(t, []string{string(bestpractices.CheckBestEffort), string(bestpractices.CheckNoMemoryRequest)},
		bestPracticeCauseTypes(bestPracticeRow(payload, "Deployment", "api")))
	require.Equal(t, AttentionIgnoreRules{
		ObjectFindings: []AttentionObjectFindingIgnore{
			{Ref: webRef, FindingType: string(bestpractices.CheckImageTag)},
			{Ref: staleRef, FindingType: string(bestpractices.CheckHostNamespaces)},
		},
		ClusterFindingTypes: []string{string(bestpractices.CheckNoCPURequest)},
		GlobalFindingTypes:  []string{string(bestpractices.CheckNoMemoryLimit)},
	}, payload.IgnoreRules)
}

func projectedCatalogRef(t *testing.T, bundle ingest.Bundle) resourcemodel.ResourceRef {
	t.Helper()
	catalog, ok := bundle.Catalog.(objectcatalog.Summary)
	require.True(t, ok)
	return catalog.Ref
}

// The Ignored list names every check of this view, including checks no object
// fails right now, so restoring an ignored check always shows its label.
func TestBestPracticesPublishEveryCheckAsAFindingType(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t)

	payload := f.build(t, nil, "?limit=50")
	expected := make([]AttentionFindingTypeDefinition, 0, len(bestpractices.Checks()))
	for _, check := range bestpractices.Checks() {
		expected = append(expected, AttentionFindingTypeDefinition{ID: string(check.ID), Label: check.Label})
	}
	require.Equal(t, expected, payload.FindingTypes)
}

// The Category and Check filters list the failing checks in the registry's
// fixed worst-first order, not alphabetically, and leave out passing checks.
func TestBestPracticesFilterOptionsFollowTheRegistryOrder(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("apps", nil))
	latest := corev1.PodSpec{Containers: []corev1.Container{sizedContainer()}}
	latest.Containers[0].Image = "app:latest"
	project := NewDeploymentIngestProjector(f.meta)
	f.index.objectSink(DeploymentGVR).ReplaceBundles([]ingest.Bundle{
		projectedBundle(t, project, bestPracticesDeployment("apps", "web", unsizedSpec())),
		projectedBundle(t, project, bestPracticesDeployment("apps", "api", hostNetworkSpec())),
		projectedBundle(t, project, bestPracticesDeployment("apps", "beta", latest)),
	})

	options := map[string][]string{}
	for _, facet := range f.build(t, nil, "?limit=50").FacetValues {
		for _, option := range facet.Options {
			options[facet.Key] = append(options[facet.Key], option.Value)
		}
	}
	require.Equal(t, []string{"security", "reliability", "resources"}, options["categories"])
	var expected []string
	for _, check := range bestpractices.Checks() {
		if slices.Contains(options["checks"], string(check.ID)) {
			expected = append(expected, string(check.ID))
		}
	}
	require.Equal(t, expected, options["checks"])
	require.Equal(t, string(bestpractices.CheckHostNamespaces), options["checks"][0])
	require.Contains(t, options["checks"], string(bestpractices.CheckImageTag))
	require.NotContains(t, options["checks"], string(bestpractices.CheckPrivileged))
}

// Clicking a check or category filters the table to the objects failing it,
// and the check sort orders objects by the worst check they fail (severity,
// then display order), then name: alpha's missing memory limit (Medium)
// outranks beta's latest tag (Low).
func TestBestPracticesFilterAndSortByCheck(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("apps", nil))
	latest := corev1.PodSpec{Containers: []corev1.Container{sizedContainer()}}
	latest.Containers[0].Image = "app:latest"
	project := NewDeploymentIngestProjector(f.meta)
	f.index.objectSink(DeploymentGVR).ReplaceBundles([]ingest.Bundle{
		projectedBundle(t, project, bestPracticesDeployment("apps", "zeta", hostNetworkSpec())),
		projectedBundle(t, project, bestPracticesDeployment("apps", "alpha", unsizedSpec())),
		projectedBundle(t, project, bestPracticesDeployment("apps", "beta", latest)),
		projectedBundle(t, project, bestPracticesDeployment("apps", "gamma", hostNetworkSpec())),
	})
	names := func(payload ClusterBestPracticesSnapshot) []string {
		result := make([]string, 0, len(payload.Rows))
		for _, row := range payload.Rows {
			result = append(result, row.Ref.Name)
		}
		return result
	}

	require.Equal(t, []string{"gamma", "zeta", "alpha", "beta"}, names(f.build(t, nil, "?limit=50&sort=check&sortDirection=asc")))
	require.Equal(t, []string{"gamma", "zeta"}, names(f.build(t, nil, "?limit=50&sort=check&facet.checks="+string(bestpractices.CheckHostNamespaces))))
	require.Equal(t, []string{"alpha"}, names(f.build(t, nil, "?limit=50&sort=check&facet.categories=resources")))
	require.Equal(t, []string{"gamma", "zeta", "alpha", "beta"}, names(f.build(t, nil, "")), "the unqueried window uses the same order")
}

func (f *bestPracticesFixture) ringsFor(domain string) []doorbell.Change {
	return slices.DeleteFunc(f.bell.Changes(), func(change doorbell.Change) bool {
		return change.Domain != domain
	})
}

func TestBestPracticesRefreshOpenDetailsWhenJoinedDataChanges(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	const web = "apps:apps/v1:Deployment:web"
	const sibling = "apps:apps/v1:deployment:other"
	const other = "other:/v1:Pod:server"
	const job = "apps:batch/v1:Job:worker"
	seen := 0
	check := func(expected ...string) {
		t.Helper()
		changes := f.ringsFor(objectDetailsDomain)
		if len(expected) == 0 {
			require.Len(t, changes, seen, "no change to open Details")
			return
		}
		require.Len(t, changes, seen+1)
		change := changes[seen]
		seen++
		require.Equal(t, doorbell.SourceObject, change.Source)
		matches, ok := change.Target.Matcher()
		require.True(t, ok)
		for _, scope := range []string{web, sibling, other, job, "apps:/v1:Service:web", "apps:custom.io/v1:Deployment:web", "apps:apps/v2:Deployment:web", "invalid"} {
			require.Equal(t, slices.Contains(expected, scope), matches(scope), scope)
		}
	}

	f.syncNamespaces(t)
	check(web, sibling, job, other)
	privileged := bestPracticesNamespace("apps", map[string]string{"pod-security.kubernetes.io/enforce": "privileged"})
	f.syncNamespaces(t, privileged)
	check(web, sibling, job)
	f.syncNamespaces(t, privileged)
	check()
	f.index.namespaceSink().DeleteBundle(projectedBundle(t, NewNamespaceIngestProjector(f.meta), privileged))
	check(web, sibling, job)

	services := f.index.serviceSink()
	service := projectedBundle(t, NewServiceIngestProjector(f.meta), joinService("apps", "web", map[string]string{"app": "web"}))
	services.BeginRelist("apps")
	services.UpsertBundle(service)
	check()
	services.EndRelist("apps")
	check(web, sibling, job)
	services.UpsertBundle(service)
	check()
	services.DeleteBundle(service)
	check(web, sibling, job)
	budgets := f.index.budgetSink()
	budgets.BeginRelist("other")
	budgets.EndRelist("other")
	check(other)
	f.syncBudgets(joinBudget("apps", "web", &metav1.LabelSelector{}))
	check(web, sibling)
	f.syncBudgets()
	check(web, sibling)
	f.syncDeployments(t, joinDeployment("apps", "web", 2, false))
	check() // The object's own change already has its per-object signal.
}

func TestBestPracticesRefreshOnlyAffectedDetailsOnIgnoreAndRestore(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	ref := resourcemodel.ResourceRef{ClusterID: f.meta.ClusterID, Group: "apps", Version: "v1", Kind: "Deployment", Namespace: "apps", Name: "web", UID: "apps-web"}
	rules := AttentionIgnoreRules{ObjectFindings: []AttentionObjectFindingIgnore{{Ref: ref, FindingType: string(bestpractices.CheckBestEffort)}}}
	f.index.SetIgnoreRules(rules)
	f.index.SetIgnoreRules(rules)
	f.index.SetIgnoreRules(AttentionIgnoreRules{})
	f.index.SetIgnoreRules(AttentionIgnoreRules{ClusterFindingTypes: []string{"replica-mismatch"}})
	f.index.SetIgnoreRules(AttentionIgnoreRules{GlobalFindingTypes: []string{string(bestpractices.CheckBestEffort)}})
	changes := f.ringsFor(objectDetailsDomain)
	require.Len(t, changes, 3)
	for index, change := range changes {
		matches, ok := change.Target.Matcher()
		require.True(t, ok)
		require.True(t, matches("apps:apps/v1:Deployment:web"))
		require.Equal(t, index == 2, matches("apps:apps/v1:Deployment:other"))
		require.Equal(t, index == 2, matches("other:/v1:Pod:worker"))
		require.False(t, matches("apps:/v1:Service:web"))
	}
}

// The doorbell rings when served findings change, and not for re-delivered
// objects whose checks did not change (pod status churn).
func TestBestPracticesRingOnlyWhenFindingsChange(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	sink := f.index.objectSink(DeploymentGVR)
	project := NewDeploymentIngestProjector(f.meta)
	web := bestPracticesDeployment("apps", "web", unsizedSpec())
	rings := func() int { return len(f.ringsFor(ClusterBestPracticesDomainName)) }

	sink.UpsertBundle(projectedBundle(t, project, web))
	require.Equal(t, 1, rings())
	web.Status.ReadyReplicas = 3
	web.ResourceVersion = "2"
	sink.UpsertBundle(projectedBundle(t, project, web))
	require.Equal(t, 1, rings(), "a status-only change keeps the same findings")

	f.syncNamespaces(t, bestPracticesNamespace("apps", nil))
	require.Equal(t, 2, rings(), "the first namespace sync releases Security findings")
	f.syncNamespaces(t, bestPracticesNamespace("apps", map[string]string{"team": "a"}))
	require.Equal(t, 2, rings(), "a label that keeps the level changes nothing")
	f.syncNamespaces(t, bestPracticesNamespace("apps", map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}))
	require.Equal(t, 3, rings())

	rules := AttentionIgnoreRules{ClusterFindingTypes: []string{string(bestpractices.CheckBestEffort)}}
	f.index.SetIgnoreRules(rules)
	f.index.SetIgnoreRules(rules)
	require.Equal(t, 4, rings())

	for _, change := range f.ringsFor(ClusterBestPracticesDomainName) {
		require.Equal(t, ClusterBestPracticesDomainName, change.Domain)
		require.Equal(t, refresh.ClusterSelector().String(), firstExplicitScope(t, change))
	}
}

func firstExplicitScope(t *testing.T, change doorbell.Change) string {
	t.Helper()
	scopes, ok := change.Target.ExplicitScopes()
	require.True(t, ok)
	require.Len(t, scopes, 1)
	return scopes[0]
}

// Attention and Best Practices persist ignores in one store, so their finding
// type IDs must never collide.
func TestFindingTypeIDsAreUniqueAcrossViews(t *testing.T) {
	attention := make([]string, 0)
	for _, definition := range AttentionFindingTypes() {
		attention = append(attention, definition.ID)
	}
	for _, check := range bestpractices.Checks() {
		require.False(t, slices.Contains(attention, string(check.ID)), "%s is also an Attention finding type", check.ID)
		require.True(t, IsIgnorableFindingType(string(check.ID)))
	}
	require.True(t, IsIgnorableFindingType(attention[0]))
	require.False(t, IsIgnorableFindingType("not-a-finding"))
}

// One cluster's persisted rules reach both views.
func TestFindingIgnoreTargetsReachBothViews(t *testing.T) {
	meta := ClusterMeta{ClusterID: "cluster-a"}
	attention := newTestAttentionIndex(meta, nil)
	t.Cleanup(attention.stopForTest)
	practices := newClusterBestPracticesIndex(meta, newRecordingBell())
	rules := AttentionIgnoreRules{ClusterFindingTypes: []string{string(bestpractices.CheckBestEffort)}}

	(&FindingIgnoreTargets{Attention: attention, BestPractices: practices}).SetIgnoreRules(rules)
	require.Equal(t, rules.ClusterFindingTypes, attention.IgnoreRules().ClusterFindingTypes)
	require.Equal(t, rules.ClusterFindingTypes, practices.IgnoreRules().ClusterFindingTypes)
}

func bestPracticeIssueKinds(payload ClusterBestPracticesSnapshot) []string {
	return issueKinds(payload.Issues)
}

// details serves obj's object-details payload as the object panel reads it:
// the live object's check from the header read, joined by the index.
func (f *bestPracticesFixture) details(t *testing.T, obj runtime.Object, gvk schema.GroupVersionKind) *ObjectBestPractices {
	t.Helper()
	result, checked := bestpractices.CheckObject(obj)
	require.True(t, checked)
	object, err := apimeta.Accessor(obj)
	require.NoError(t, err)
	provider := &stubDetailProvider{
		details: ObjectDetail{Type: strings.ToLower(gvk.Kind), Details: struct{}{}},
		meta:    ObjectHeaderMetadata{BestPractices: &ObjectBestPracticesCheck{UID: string(object.GetUID()), Result: result}},
	}
	builder := &ObjectDetailsBuilder{
		provider: provider, metadataProvider: provider,
		bestPractices: func() ObjectBestPracticesJoiner { return f.index },
	}
	scope := object.GetNamespace() + ":" + gvk.Group + "/" + gvk.Version + ":" + gvk.Kind + ":" + object.GetName()
	snapshot, err := builder.Build(WithClusterMeta(context.Background(), f.meta), scope)
	require.NoError(t, err)
	return snapshot.Payload.(ObjectDetailsSnapshotPayload).BestPractices
}

func bestPracticeDetailTypes(causes []BestPracticeCause) []string {
	ids := make([]string, 0, len(causes))
	for _, cause := range causes {
		ids = append(ids, cause.Type)
	}
	return ids
}

// Details show exactly the view's findings for an object, after namespace
// levels and ignore rules, and below them what it would also need to meet
// Restricted, which no ignore rule hides and no namespace at Restricted shows.
func TestBestPracticesDetailsMatchTheView(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t,
		bestPracticesNamespace("apps", nil),
		bestPracticesNamespace("system", map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}),
		bestPracticesNamespace("locked", map[string]string{"pod-security.kubernetes.io/enforce": "restricted"}),
	)
	deployments := []*appsv1.Deployment{
		bestPracticesDeployment("apps", "web", hostNetworkSpec()),
		bestPracticesDeployment("apps", "worker", unsizedSpec()),
		bestPracticesDeployment("system", "agent", hostNetworkSpec()),
		bestPracticesDeployment("locked", "strict", hostNetworkSpec()),
	}
	project := NewDeploymentIngestProjector(f.meta)
	bundles := make([]ingest.Bundle, 0, len(deployments))
	for _, deployment := range deployments {
		bundles = append(bundles, projectedBundle(t, project, deployment))
	}
	f.index.objectSink(DeploymentGVR).ReplaceBundles(bundles)
	web := resourcemodel.ResourceRef{ClusterID: f.meta.ClusterID, Group: "apps", Version: "v1", Kind: "Deployment", Namespace: "apps", Name: "web", UID: "apps-web"}
	f.index.SetIgnoreRules(AttentionIgnoreRules{
		ClusterFindingTypes: []string{string(bestpractices.CheckNoMemoryLimit)},
		ObjectFindings:      []AttentionObjectFindingIgnore{{Ref: web, FindingType: string(bestpractices.CheckHostNamespaces)}},
	})

	view := f.build(t, nil, "?limit=50")
	gaps := map[string][]string{}
	for _, deployment := range deployments {
		details := f.details(t, deployment, DeploymentGVK)
		require.NotNil(t, details, deployment.Name)
		require.False(t, details.Delegated)
		viewTypes := append([]string{}, bestPracticeCauseTypes(bestPracticeRow(view, "Deployment", deployment.Name))...)
		require.Equal(t, viewTypes, bestPracticeDetailTypes(details.Findings), deployment.Name)
		require.Empty(t, details.Issues)
		gaps[deployment.Name] = bestPracticeDetailTypes(details.Restricted)
	}
	require.Nil(t, bestPracticeRow(view, "Deployment", "web"), "web's findings are all ignored")
	require.Contains(t, gaps["web"], string(bestpractices.CheckRunAsNonRoot))
	require.NotContains(t, gaps["web"], string(bestpractices.CheckHostNamespaces), "an ignored finding is not a restricted requirement")
	require.Contains(t, gaps["agent"], string(bestpractices.CheckHostNamespaces), "a privileged namespace needs baseline too")
	require.Empty(t, gaps["strict"], "a namespace at Restricted lists nothing more")
}

// A pod created by a workload is checked on its workload's template, so its
// Details say so instead of repeating the template's findings.
func TestBestPracticesDetailsDeferDelegatedPodsToTheirTemplate(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("apps", nil))
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "web-abc", UID: "pod-web-abc", OwnerReferences: []metav1.OwnerReference{
			{APIVersion: "apps/v1", Kind: "ReplicaSet", Name: "web-5d", Controller: ptr.To(true)},
		}},
		Spec: hostNetworkSpec(),
	}
	details := f.details(t, pod, PodGVK)
	require.True(t, details.Delegated)
	require.Empty(t, details.Findings)
	require.Empty(t, details.Restricted)
}

// While namespace levels load, Details withhold Security as the view does;
// when namespaces can't be listed, they hold the object to Baseline. Both say
// why, as the view's notice does.
func TestBestPracticesDetailsExplainUnmatchedNamespaceLevels(t *testing.T) {
	deployment := bestPracticesDeployment("apps", "web", hostNetworkSpec())

	pending := newBestPracticesFixture(t, true)
	details := pending.details(t, deployment, DeploymentGVK)
	require.NotContains(t, bestPracticeDetailTypes(details.Findings), string(bestpractices.CheckHostNamespaces))
	require.Empty(t, details.Restricted, "Security waits for namespace levels")
	require.Equal(t, []string{"Namespace"}, issueKinds(details.Issues))

	unknown := newBestPracticesFixture(t, false)
	details = unknown.details(t, deployment, DeploymentGVK)
	require.Contains(t, bestPracticeDetailTypes(details.Findings), string(bestpractices.CheckHostNamespaces))
	require.Contains(t, bestPracticeDetailTypes(details.Restricted), string(bestpractices.CheckRunAsNonRoot))
	require.Equal(t, []string{"Namespace"}, issueKinds(details.Issues))
}

func issueKinds(issues []ResourceQueryIssue) []string {
	kinds := make([]string, 0, len(issues))
	for _, issue := range issues {
		kinds = append(kinds, issue.Kind)
	}
	return kinds
}

// A Service sends traffic to the pods it selects, so pods behind one need a
// readiness probe; a node drain evicts replicas together, so several need a
// disruption budget. Selectors match in the object's own namespace only, and
// an ExternalName Service selects no pods.
func TestBestPracticesJoinServicesAndBudgets(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("apps", nil), bestPracticesNamespace("other", nil))
	f.syncDeployments(t,
		joinDeployment("apps", "web", 3, false),
		joinDeployment("apps", "probed", 3, true),
		joinDeployment("apps", "single", 1, false),
	)
	agent := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: "agent", UID: "apps-agent"},
		Spec: appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{
			ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "agent"}},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{sizedContainer()}},
		}},
	}
	f.index.objectSink(DaemonSetGVR).ReplaceBundles([]ingest.Bundle{projectedBundle(t, NewDaemonSetIngestProjector(f.meta), agent)})
	external := joinService("apps", "single-external", map[string]string{"app": "single"})
	external.Spec.Type = corev1.ServiceTypeExternalName
	f.syncServices(t,
		joinService("apps", "web", map[string]string{"app": "web"}),
		joinService("apps", "probed", map[string]string{"app": "probed"}),
		joinService("apps", "agent", map[string]string{"app": "agent"}),
		external,
		joinService("other", "single", map[string]string{"app": "single"}),
	)
	f.syncBudgets(joinBudget("apps", "probed", &metav1.LabelSelector{MatchLabels: map[string]string{"app": "probed"}}))

	payload := f.build(t, nil, "?limit=50")
	web := bestPracticeRow(payload, "Deployment", "web")
	require.Equal(t, []string{string(bestpractices.CheckNoReadinessProbe), string(bestpractices.CheckNoDisruptionBudget)}, bestPracticeCauseTypes(web))
	require.Equal(t, `container "app"`, web.Causes[0].Message)
	require.Equal(t, "3 replicas", web.Causes[1].Message)
	require.Equal(t, []string{string(bestpractices.CheckNoReadinessProbe)}, bestPracticeCauseTypes(bestPracticeRow(payload, "DaemonSet", "agent")),
		"a drain does not evict DaemonSet pods")
	require.Nil(t, bestPracticeRow(payload, "Deployment", "probed"), "probed and covered by a budget")
	require.Nil(t, bestPracticeRow(payload, "Deployment", "single"), "one replica, and no Service in its namespace selects it")
	require.Empty(t, bestPracticeIssueKinds(payload))
}

// Charts expose each StatefulSet pod through its own Service, by a label
// Kubernetes adds to the pod and the template doesn't have.
func TestBestPracticesJoinServicesThatSelectOneStatefulSetPod(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("apps", nil))
	set := func(name string) *appsv1.StatefulSet {
		return &appsv1.StatefulSet{
			ObjectMeta: metav1.ObjectMeta{Namespace: "apps", Name: name, UID: types.UID("apps-" + name)},
			Spec:       appsv1.StatefulSetSpec{Template: joinDeployment("apps", name, 1, false).Spec.Template},
		}
	}
	project := NewStatefulSetIngestProjector(f.meta)
	f.index.objectSink(StatefulSetGVR).ReplaceBundles([]ingest.Bundle{
		projectedBundle(t, project, set("broker")), projectedBundle(t, project, set("other")),
	})
	f.syncServices(t, joinService("apps", "broker-0-external", map[string]string{"statefulset.kubernetes.io/pod-name": "broker-0"}))

	payload := f.build(t, nil, "?limit=50")
	require.Equal(t, []string{string(bestpractices.CheckNoReadinessProbe)}, bestPracticeCauseTypes(bestPracticeRow(payload, "StatefulSet", "broker")))
	require.Nil(t, bestPracticeRow(payload, "StatefulSet", "other"), "the Service selects another StatefulSet's pod")
	require.Equal(t, []string{string(bestpractices.CheckNoReadinessProbe)}, bestPracticeDetailTypes(f.details(t, set("broker"), StatefulSetGVK).Findings))
}

// In policy/v1 an empty budget selector covers every pod in its namespace and
// a missing one covers none.
func TestBestPracticesBudgetSelectorsFollowPolicyV1(t *testing.T) {
	cases := []struct {
		name     string
		selector *metav1.LabelSelector
		covered  bool
	}{
		{"empty selector", &metav1.LabelSelector{}, true},
		{"no selector", nil, false},
		{"set-based selector", &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{
			{Key: "app", Operator: metav1.LabelSelectorOpIn, Values: []string{"web", "api"}},
		}}, true},
		{"another workload's selector", &metav1.LabelSelector{MatchLabels: map[string]string{"app": "api"}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newBestPracticesFixture(t, true)
			f.syncNamespaces(t, bestPracticesNamespace("apps", nil))
			f.syncDeployments(t, joinDeployment("apps", "web", 2, true))
			f.syncBudgets(joinBudget("apps", "budget", tc.selector))
			row := bestPracticeRow(f.build(t, nil, "?limit=50"), "Deployment", "web")
			require.Equal(t, tc.covered, row == nil, "row: %v", bestPracticeCauseTypes(row))
		})
	}
}

// A join check whose store is still loading is withheld rather than guessed,
// and one whose store can't be listed is skipped; the table and Details say
// which, and keep the other join check.
func TestBestPracticesSkipJoinChecksWhoseStoreIsNotKnown(t *testing.T) {
	cases := []struct {
		name      string
		setup     func(f *bestPracticesFixture)
		issue     string
		withheld  bestpractices.CheckID
		remaining bestpractices.CheckID
	}{
		{"Services still loading", func(f *bestPracticesFixture) { f.readiness[ServiceGVR] = refresh.ResourceReadinessPending },
			"Service", bestpractices.CheckNoReadinessProbe, bestpractices.CheckNoDisruptionBudget},
		{"Services can't be listed", func(f *bestPracticesFixture) { f.index.services.readable = false },
			"Service", bestpractices.CheckNoReadinessProbe, bestpractices.CheckNoDisruptionBudget},
		{"budgets degraded past the sync deadline", func(f *bestPracticesFixture) { f.readiness[pdbres.Identity.GVR()] = refresh.ResourceReadinessDegraded },
			"PodDisruptionBudget", bestpractices.CheckNoDisruptionBudget, bestpractices.CheckNoReadinessProbe},
		{"budget access lost", func(f *bestPracticesFixture) {
			f.readiness[pdbres.Identity.GVR()] = refresh.ResourceReadinessUnavailable
		},
			"PodDisruptionBudget", bestpractices.CheckNoDisruptionBudget, bestpractices.CheckNoReadinessProbe},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newBestPracticesFixture(t, true)
			f.syncNamespaces(t, bestPracticesNamespace("apps", nil))
			web := joinDeployment("apps", "web", 3, false)
			f.syncDeployments(t, web)
			f.syncServices(t, joinService("apps", "web", map[string]string{"app": "web"}))
			tc.setup(f)

			payload := f.build(t, nil, "?limit=50")
			require.Equal(t, []string{tc.issue}, bestPracticeIssueKinds(payload))
			require.Equal(t, []string{string(tc.remaining)}, bestPracticeCauseTypes(bestPracticeRow(payload, "Deployment", "web")))
			details := f.details(t, web, DeploymentGVK)
			require.Equal(t, []string{string(tc.remaining)}, bestPracticeDetailTypes(details.Findings))
			require.Equal(t, []string{tc.issue}, issueKinds(details.Issues))
		})
	}
}

// Details join the same Services and budgets as the view.
func TestBestPracticesDetailsJoinServicesAndBudgets(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("apps", nil))
	deployments := []*appsv1.Deployment{
		joinDeployment("apps", "web", 3, false),
		joinDeployment("apps", "covered", 3, false),
		joinDeployment("apps", "alone", 1, false),
	}
	f.syncDeployments(t, deployments...)
	f.syncServices(t, joinService("apps", "web", map[string]string{"app": "web"}))
	f.syncBudgets(joinBudget("apps", "covered", &metav1.LabelSelector{MatchLabels: map[string]string{"app": "covered"}}))

	view := f.build(t, nil, "?limit=50")
	for _, deployment := range deployments {
		viewTypes := append([]string{}, bestPracticeCauseTypes(bestPracticeRow(view, "Deployment", deployment.Name))...)
		require.Equal(t, viewTypes, bestPracticeDetailTypes(f.details(t, deployment, DeploymentGVK).Findings), deployment.Name)
	}
	require.Len(t, bestPracticeCauseTypes(bestPracticeRow(view, "Deployment", "web")), 2)
}

// A Service or budget rings the view only when the pods it selects change, so
// label and status churn on Services never refreshes the table.
func TestBestPracticesRingWhenASelectorChanges(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	rings := func() int { return len(f.ringsFor(ClusterBestPracticesDomainName)) }
	services := f.index.serviceSink()
	project := NewServiceIngestProjector(f.meta)
	web := joinService("apps", "web", map[string]string{"app": "web"})

	services.UpsertBundle(projectedBundle(t, project, web))
	require.Equal(t, 1, rings())
	relabelled := web.DeepCopy()
	relabelled.Labels = map[string]string{"team": "a"}
	services.UpsertBundle(projectedBundle(t, project, relabelled))
	require.Equal(t, 1, rings(), "the same selector selects the same pods")
	retargeted := web.DeepCopy()
	retargeted.Spec.Selector = map[string]string{"app": "api"}
	services.UpsertBundle(projectedBundle(t, project, retargeted))
	require.Equal(t, 2, rings())
	services.DeleteBundle(projectedBundle(t, project, retargeted))
	require.Equal(t, 3, rings())
	services.DeleteBundle(projectedBundle(t, project, retargeted))
	require.Equal(t, 3, rings(), "nothing left to remove")

	budget := joinBudget("apps", "web", &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}})
	f.syncBudgets(budget)
	require.Equal(t, 4, rings())
	f.syncBudgets(budget)
	require.Equal(t, 4, rings(), "a relist that keeps every selector changes nothing")
}

// Budgets listed in one namespace say nothing about another. Where budgets
// can't be listed or haven't synced, the budget check is skipped or withheld
// in that namespace only, and the view and Details say where.
func TestBestPracticesJoinChecksFollowEachNamespacesStore(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("denied", nil), bestPracticesNamespace("covered", nil), bestPracticesNamespace("syncing", nil))
	deployments := []*appsv1.Deployment{
		joinDeployment("denied", "denied-web", 3, true),
		joinDeployment("covered", "covered-web", 3, true),
		joinDeployment("syncing", "syncing-web", 3, true),
	}
	f.syncDeployments(t, deployments...)
	f.parts[pdbres.Identity.GVR()] = []ingest.PartitionReadiness{
		{Namespace: "denied", State: refresh.ResourceReadinessUnavailable},
		{Namespace: "covered", State: refresh.ResourceReadinessReady},
		{Namespace: "syncing", State: refresh.ResourceReadinessPending},
	}

	payload := f.build(t, nil, "?limit=50")
	require.Nil(t, bestPracticeRow(payload, "Deployment", "denied-web"), "no false missing-budget finding where budgets can't be listed")
	require.Nil(t, bestPracticeRow(payload, "Deployment", "syncing-web"), "withheld while that namespace's budgets load")
	require.Equal(t, []string{string(bestpractices.CheckNoDisruptionBudget)}, bestPracticeCauseTypes(bestPracticeRow(payload, "Deployment", "covered-web")))
	require.Equal(t, []string{"PodDisruptionBudget"}, bestPracticeIssueKinds(payload))
	message := payload.Issues[0].Message
	require.Contains(t, message, "denied")
	require.Contains(t, message, "syncing")
	require.NotContains(t, message, "covered")
	// Details explain only what affects their object's namespace.
	wantIssues := map[string][]string{"denied-web": {"PodDisruptionBudget"}, "covered-web": {}, "syncing-web": {"PodDisruptionBudget"}}
	for _, deployment := range deployments {
		details := f.details(t, deployment, DeploymentGVK)
		viewTypes := append([]string{}, bestPracticeCauseTypes(bestPracticeRow(payload, "Deployment", deployment.Name))...)
		require.Equal(t, viewTypes, bestPracticeDetailTypes(details.Findings), deployment.Name)
		require.Equal(t, wantIssues[deployment.Name], issueKinds(details.Issues), deployment.Name)
	}
}

// Details and the view read namespace availability from the same stores, so
// when namespaces can no longer be listed both hold the object to Baseline,
// whatever level the namespace declared when it was last listed.
func TestBestPracticesDetailsAndViewAgreeWhenNamespacesBecomeUnreadable(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("apps", map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}))
	web := bestPracticesDeployment("apps", "web", hostNetworkSpec())
	f.syncDeployments(t, web)
	f.readiness[NamespaceGVR] = refresh.ResourceReadinessUnavailable

	view := f.build(t, nil, "?limit=50")
	require.Contains(t, bestPracticeCauseTypes(bestPracticeRow(view, "Deployment", "web")), string(bestpractices.CheckHostNamespaces))
	details := f.details(t, web, DeploymentGVK)
	require.Equal(t, bestPracticeCauseTypes(bestPracticeRow(view, "Deployment", "web")), bestPracticeDetailTypes(details.Findings))
	require.Equal(t, []string{"Namespace"}, issueKinds(details.Issues))
}

// Details must not say an object passes every check when ignore rules hid
// its findings: they say how many the rules hid.
func TestBestPracticesDetailsCountIgnoredFindings(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("apps", nil))
	web := bestPracticesDeployment("apps", "web", hostNetworkSpec())
	ref := resourcemodel.ResourceRef{ClusterID: f.meta.ClusterID, Group: "apps", Version: "v1", Kind: "Deployment", Namespace: "apps", Name: "web", UID: "apps-web"}
	f.index.SetIgnoreRules(AttentionIgnoreRules{ObjectFindings: []AttentionObjectFindingIgnore{{Ref: ref, FindingType: string(bestpractices.CheckHostNamespaces)}}})

	details := f.details(t, web, DeploymentGVK)
	require.Empty(t, details.Findings)
	require.Equal(t, 1, details.Ignored)
	require.Zero(t, f.details(t, bestPracticesDeployment("apps", "clean", corev1.PodSpec{Containers: []corev1.Container{sizedContainer()}}), DeploymentGVK).Ignored)
}

// A store's first sync in a namespace rings the view even when it adds
// nothing, because the check that waited for it now runs; later relists
// that change nothing do not ring.
func TestBestPracticesRingOnEachNamespacesFirstSync(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	rings := func() int { return len(f.ringsFor(ClusterBestPracticesDomainName)) }
	sinks := []interface {
		ingest.RelistBoundary
		ingest.BundleSink
	}{f.index.budgetSink(), f.index.serviceSink(), f.index.objectSink(DeploymentGVR)}
	want := 0
	for _, sink := range sinks {
		sink.BeginRelist("apps")
		sink.EndRelist("apps")
		want++
		require.Equal(t, want, rings(), "first sync")
		sink.BeginRelist("apps")
		sink.EndRelist("apps")
		require.Equal(t, want, rings(), "a relist that changes nothing")
		sink.BeginRelist("other")
		sink.EndRelist("other")
		want++
		require.Equal(t, want, rings(), "another namespace's first sync")
	}
}

// The snapshot service checks access before each build, and a revocation
// leaves the generation serving until a rebuild succeeds, so the view and
// Details follow the current check, not what the generation registered with:
// a source the identity can no longer read is unreadable to both.
func TestBestPracticesFollowCurrentAccess(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("apps", map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}))
	web := joinDeployment("apps", "web", 2, false)
	web.Spec.Template.Spec.HostNetwork = true
	f.syncDeployments(t, web)
	f.syncServices(t, joinService("apps", "web", map[string]string{"app": "web"}))
	f.syncBudgets()

	// Only the checked kinds stay readable: namespaces, Services and budgets
	// were revoked.
	current := domainpermissions.AllowedResources{}
	for _, source := range bestPracticeObjectSources() {
		current[permissions.ResourceKey(source.gvr.Group, source.gvr.Resource)] = true
	}
	f.index.access = func(context.Context) (domainpermissions.AccessDecision, error) {
		return domainpermissions.AccessDecision{Allowed: true, AllowedResources: current}, nil
	}
	view := f.build(t, domainpermissions.WithAllowedResources(context.Background(), ClusterBestPracticesDomainName, current), "?limit=50")
	require.Equal(t, []string{"Namespace", "Service", "PodDisruptionBudget"}, bestPracticeIssueKinds(view))
	causes := bestPracticeCauseTypes(bestPracticeRow(view, "Deployment", "web"))
	require.Contains(t, causes, string(bestpractices.CheckHostNamespaces), "held to Baseline without namespace levels")

	details := f.details(t, web, DeploymentGVK)
	require.Equal(t, causes, bestPracticeDetailTypes(details.Findings))
	require.Equal(t, bestPracticeIssueKinds(view), issueKinds(details.Issues))
}

// A failed access check confirms nothing, so Details read none of the
// optional sources rather than ones the identity may have lost. Nor does it
// prove a denial: Security findings wait for namespace levels instead of
// holding a privileged namespace to Baseline.
func TestBestPracticesDetailsReadNoOptionalSourceWhenTheAccessCheckFails(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("apps", map[string]string{"pod-security.kubernetes.io/enforce": "privileged"}))
	f.syncServices(t)
	f.syncBudgets()
	f.index.access = func(context.Context) (domainpermissions.AccessDecision, error) {
		return domainpermissions.AccessDecision{}, errors.New("review failed")
	}
	web := joinDeployment("apps", "web", 2, false)
	web.Spec.Template.Spec.HostNetwork = true
	details := f.details(t, web, DeploymentGVK)
	require.Equal(t, []string{"Namespace", "Service", "PodDisruptionBudget"}, issueKinds(details.Issues))
	require.NotContains(t, bestPracticeDetailTypes(details.Findings), string(bestpractices.CheckHostNamespaces))
}

// A replacement generation may be delayed while one of two admitted
// partitions loses access. The current view, cache and Details must agree.
func TestBestPracticesFollowNamespaceRevocation(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("dev", nil), bestPracticesNamespace("prod", nil))
	dev := joinDeployment("dev", "dev-web", 3, false)
	prod := joinDeployment("prod", "prod-web", 3, false)
	prod.Spec.Template.Spec.HostNetwork = true
	f.syncDeployments(t, dev, prod)
	f.syncServices(t, joinService("prod", "web", map[string]string{"app": "prod-web"}))
	f.syncBudgets()
	for _, gvr := range []schema.GroupVersionResource{DeploymentGVR, f.index.services.gvr, f.index.budgets.gvr} {
		f.parts[gvr] = []ingest.PartitionReadiness{
			{Namespace: "dev", State: refresh.ResourceReadinessReady},
			{Namespace: "prod", State: refresh.ResourceReadinessReady},
		}
	}
	read := func(revoked bool) (ClusterBestPracticesSnapshot, string) {
		checker := permissions.NewCheckerWithReview(f.meta.ClusterID, 0, func(_ context.Context, _, resource, verb, ns string) (bool, error) {
			lost := ns == "dev" && resource == "deployments" && verb == "list" ||
				ns == "prod" && (resource == "services" && verb == "watch" || resource == "poddisruptionbudgets" && verb == "list")
			return !revoked || !lost, nil
		})
		checker.SetScope([]string{"dev", "prod"}, func(_, resource string) bool { return resource != "namespaces" })
		access := domainpermissions.NewRuntimeAccess()
		f.index.access = func(ctx context.Context) (domainpermissions.AccessDecision, error) {
			return access.Check(ctx, ClusterBestPracticesDomainName, checker)
		}
		decision, err := f.index.access(t.Context())
		require.NoError(t, err)
		ctx := domainpermissions.WithAllowedResources(t.Context(), ClusterBestPracticesDomainName, decision.AllowedResources)
		return f.build(t, ctx, "?limit=50"), domainpermissions.AllowedResourcesFingerprint(decision.AllowedResources)
	}
	before, oldKey := read(false)
	require.Len(t, before.Rows, 2)
	require.Len(t, bestPracticeCauseTypes(bestPracticeRow(before, "Deployment", "prod-web")), 3)
	after, newKey := read(true)
	require.NotEqual(t, oldKey, newKey)
	require.Nil(t, bestPracticeRow(after, "Deployment", "dev-web"))
	require.Contains(t, bestPracticeIssueKinds(after), "Deployment")
	want := []string{string(bestpractices.CheckHostNamespaces)}
	require.Equal(t, want, bestPracticeCauseTypes(bestPracticeRow(after, "Deployment", "prod-web")))
	details := f.details(t, prod, DeploymentGVK)
	require.Equal(t, want, bestPracticeDetailTypes(details.Findings))
	require.Equal(t, []string{"Service", "PodDisruptionBudget"}, issueKinds(details.Issues))
	devDetails := f.details(t, dev, DeploymentGVK)
	require.Empty(t, devDetails.Issues)
	require.Contains(t, bestPracticeDetailTypes(devDetails.Findings), string(bestpractices.CheckNoDisruptionBudget))
}

func TestBestPracticesPartialReviewFailureWithholdsOnlyUnconfirmedPartitions(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t)
	f.syncDeployments(t, joinDeployment("dev", "private", 3, false), joinDeployment("prod", "public", 3, false))
	f.syncServices(t, joinService("dev", "web", map[string]string{"app": "private"}))
	for _, gvr := range []schema.GroupVersionResource{DeploymentGVR, ServiceGVR, f.index.budgets.gvr} {
		f.parts[gvr] = []ingest.PartitionReadiness{
			{Namespace: "dev", State: refresh.ResourceReadinessReady},
			{Namespace: "prod", State: refresh.ResourceReadinessReady},
		}
	}
	read := func(allowed bool, failure error) (ClusterBestPracticesSnapshot, string) {
		checker := permissions.NewCheckerWithReview(f.meta.ClusterID, 0, func(_ context.Context, _, resource, verb, ns string) (bool, error) {
			if ns == "dev" && (resource == "deployments" && verb == "list" || resource == "services" && verb == "watch") {
				return allowed, failure
			}
			return true, nil
		})
		checker.SetScope([]string{"dev", "prod"}, func(_, resource string) bool { return resource != "namespaces" })
		f.index.access = func(ctx context.Context) (domainpermissions.AccessDecision, error) {
			return domainpermissions.NewRuntimeAccess().Check(ctx, ClusterBestPracticesDomainName, checker)
		}
		decision, err := f.index.access(t.Context())
		require.NoError(t, err)
		ctx := domainpermissions.WithAllowedResources(t.Context(), ClusterBestPracticesDomainName, decision.AllowedResources)
		return f.build(t, ctx, "?limit=50"), domainpermissions.AllowedResourcesFingerprint(decision.AllowedResources)
	}

	pending, pendingKey := read(false, context.DeadlineExceeded)
	require.Nil(t, bestPracticeRow(pending, "Deployment", "private"))
	require.NotNil(t, bestPracticeRow(pending, "Deployment", "public"))
	require.ElementsMatch(t, []string{"Deployment", "Service"}, bestPracticeIssueKinds(pending))
	for _, issue := range pending.Issues {
		require.Contains(t, issue.Message, "still syncing")
		require.Contains(t, issue.Message, "dev")
		require.NotContains(t, issue.Message, "prod")
	}
	dev := joinDeployment("dev", "private", 3, false)
	details := f.details(t, dev, DeploymentGVK)
	require.NotContains(t, bestPracticeDetailTypes(details.Findings), string(bestpractices.CheckNoReadinessProbe))
	require.Len(t, details.Issues, 1)
	require.Contains(t, details.Issues[0].Message, "still syncing")
	denied, deniedKey := read(false, nil)
	require.NotEqual(t, pendingKey, deniedKey)
	require.Nil(t, bestPracticeRow(denied, "Deployment", "private"))
	restored, restoredKey := read(true, nil)
	require.NotEqual(t, pendingKey, restoredKey)
	require.NotNil(t, bestPracticeRow(restored, "Deployment", "private"))
	require.Empty(t, restored.Issues)
}

func TestBestPracticesReadinessDependsOnServicesThatRespectReadiness(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t, bestPracticesNamespace("apps", nil))
	web := joinDeployment("apps", "web", 1, false)
	f.syncDeployments(t, web)
	publish := joinService("apps", "discovery", map[string]string{"app": "web"})
	publish.Spec.PublishNotReadyAddresses = true
	f.syncServices(t, publish)
	require.Empty(t, f.build(t, nil, "?limit=50").Rows)
	require.Empty(t, f.details(t, web, DeploymentGVK).Findings)

	ordinary := joinService("apps", "http", publish.Spec.Selector)
	f.syncServices(t, publish, ordinary)
	require.Equal(t, []string{string(bestpractices.CheckNoReadinessProbe)}, bestPracticeDetailTypes(f.details(t, web, DeploymentGVK).Findings))
}

func TestBestPracticesReportsOnlyMissingCoverageInRequestedNamespacesAndKinds(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t)
	f.parts[DeploymentGVR] = []ingest.PartitionReadiness{
		{Namespace: "restricted", State: refresh.ResourceReadinessUnavailable},
		{Namespace: "ready", State: refresh.ResourceReadinessReady},
		{Namespace: "loading", State: refresh.ResourceReadinessPending},
	}
	all := f.build(t, nil, "?limit=10")
	require.Empty(t, all.Rows)
	require.Equal(t, ResourceQueryPartial, all.Completeness)
	require.False(t, all.TotalIsExact)
	require.Equal(t, []string{"Deployment"}, bestPracticeIssueKinds(all))
	require.Contains(t, all.Issues[0].Message, "restricted")
	require.Contains(t, all.Issues[0].Message, "loading")
	for _, filter := range []string{"namespaces=ready", "kinds=Pod", "kinds=Pod&namespaces=restricted"} {
		page := f.build(t, nil, "?limit=10&"+filter)
		require.Empty(t, page.Issues, filter)
		require.Equal(t, ResourceQueryComplete, page.Completeness, filter)
	}
	for _, ns := range []string{"restricted", "loading"} {
		page := f.build(t, nil, "?limit=10&kinds=Deployment&namespaces="+ns)
		require.Equal(t, []string{"Deployment"}, bestPracticeIssueKinds(page))
		require.Equal(t, ResourceQueryPartial, page.Completeness)
	}
	f.parts[ServiceGVR] = f.parts[DeploymentGVR]
	require.Empty(t, f.build(t, nil, "?limit=10&namespaces=ready").Issues)
}

func TestBestPracticesReadersNeverSeeHalfASelectorRelist(t *testing.T) {
	f := newBestPracticesFixture(t, true)
	f.syncNamespaces(t)
	web := joinDeployment("apps", "web", 3, true)
	f.syncDeployments(t, web)
	selector := &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}
	before := joinBudget("apps", "old", selector)
	f.syncBudgets(before)
	sink := f.index.budgetSink()
	// One read acquired readiness just before the scoped store began replacing
	// one matching budget with another. It must see a complete selection.
	sink.BeginRelist("apps")
	sink.DeleteBundle(f.budgetBundle(before))
	require.Empty(t, f.build(t, nil, "?limit=10").Rows)
	require.Empty(t, f.details(t, web, DeploymentGVK).Findings)
	after := f.budgetBundle(joinBudget("apps", "new", selector))
	sink.UpsertBundle(after)
	sink.EndRelist("apps")
	require.Empty(t, f.build(t, nil, "?limit=10").Rows)
	sink.BeginRelist("apps")
	sink.DeleteBundle(after)
	sink.EndRelist("apps")
	require.Equal(t, []string{string(bestpractices.CheckNoDisruptionBudget)}, bestPracticeDetailTypes(f.details(t, web, DeploymentGVK).Findings))
}

func TestBestPracticesMissingNamespaceReviewPreservesIndependentChecks(t *testing.T) {
	f := newBestPracticesFixture(t, false)
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(_ context.Context, _, resource, _, _ string) (bool, error) {
		if resource == "namespaces" {
			return false, context.DeadlineExceeded
		}
		return true, nil
	})
	f.index.access = func(ctx context.Context) (domainpermissions.AccessDecision, error) {
		return domainpermissions.NewRuntimeAccess().Check(ctx, ClusterBestPracticesDomainName, checker)
	}
	web := joinDeployment("apps", "web", 3, true)
	web.Spec.Template.Spec.HostNetwork = true
	f.syncDeployments(t, web)
	view := f.build(t, nil, "?limit=10")
	require.Equal(t, []string{"Namespace"}, bestPracticeIssueKinds(view))
	want := []string{string(bestpractices.CheckNoDisruptionBudget)}
	require.Equal(t, want, bestPracticeCauseTypes(bestPracticeRow(view, "Deployment", "web")))
	require.Equal(t, want, bestPracticeDetailTypes(f.details(t, web, DeploymentGVK).Findings))
}
