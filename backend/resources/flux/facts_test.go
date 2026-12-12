package flux

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func object(apiVersion, kind, spec, status string) *unstructured.Unstructured {
	item := &unstructured.Unstructured{}
	if err := item.UnmarshalJSON([]byte(`{"apiVersion":"` + apiVersion + `","kind":"` + kind + `","metadata":{"name":"shop","namespace":"flux-system","generation":2},"spec":` + spec + `,"status":` + status + `}`)); err != nil {
		panic(err)
	}
	return item
}

func TestOtherFluxKindsAndOtherGroupsHaveNoFluxFacts(t *testing.T) {
	for _, item := range []*unstructured.Unstructured{
		object("source.toolkit.fluxcd.io/v1", "ExternalArtifact", `{}`, `{}`),
		object("image.toolkit.fluxcd.io/v1", "ImagePolicy", `{}`, `{}`),
		object("kustomize.config.k8s.io/v1beta1", "Kustomization", `{}`, `{}`),
	} {
		require.Nil(t, BuildFacts("cluster-a", item), item.GetKind())
		_, _, _, ok := PrimaryStatus(item)
		require.False(t, ok, item.GetKind())
	}
}

func TestKustomizationFactsLinkItsSourceAndDependenciesInTheRightNamespace(t *testing.T) {
	item := object("kustomize.toolkit.fluxcd.io/v1", "Kustomization",
		`{"interval":"10m","suspend":true,"path":"./apps/shop","prune":true,"targetNamespace":"shop","serviceAccountName":"deployer",
		  "sourceRef":{"kind":"GitRepository","name":"platform","namespace":"sources"},
		  "dependsOn":[{"name":"infra"},{"name":"crds","namespace":"base"}],
		  "kubeConfig":{"secretRef":{"name":"remote"}},
		  "postBuild":{"substitute":{"token":"do-not-project"}}}`,
		`{"lastAppliedRevision":"main@sha1:0123456789abcdef0123456789abcdef01234567","lastAttemptedRevision":"main@sha1:fedcba9876543210fedcba9876543210fedcba98"}`)
	facts := BuildFacts("cluster-a", item)
	require.NotNil(t, facts)
	require.Equal(t, ReconcileSuspended, facts.Reconcile)
	require.Equal(t, "10m", facts.Interval)
	require.Equal(t, "main@sha1:0123456789abcdef0123456789abcdef01234567", facts.Revision)
	kustomization := facts.Kustomization
	require.NotNil(t, kustomization)
	require.Equal(t, "./apps/shop", kustomization.Path)
	require.True(t, kustomization.Prune)
	require.True(t, kustomization.Remote)
	require.Equal(t, "shop", kustomization.TargetNamespace)
	require.Equal(t, "deployer", kustomization.ServiceAccountName)
	require.Equal(t, "main@sha1:fedcba9876543210fedcba9876543210fedcba98", kustomization.LastAttemptedRevision)
	source := kustomization.Source.Display
	require.Equal(t, "cluster-a", source.ClusterID)
	require.Equal(t, SourceGroup, source.Group)
	require.Equal(t, "GitRepository", source.Kind)
	require.Equal(t, "sources", source.Namespace)
	require.Equal(t, "platform", source.Name)
	require.Len(t, kustomization.DependsOn, 2)
	// A dependency without a namespace is in the Kustomization's own namespace.
	require.Equal(t, "flux-system", kustomization.DependsOn[0].Display.Namespace)
	require.Equal(t, "infra", kustomization.DependsOn[0].Display.Name)
	require.Equal(t, KustomizeGroup, kustomization.DependsOn[0].Display.Group)
	require.Equal(t, "Kustomization", kustomization.DependsOn[0].Display.Kind)
	require.Equal(t, "base", kustomization.DependsOn[1].Display.Namespace)
	encoded, err := json.Marshal(facts)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "do-not-project")
}

func TestHelmReleaseFactsReportTheLatestReleaseAndChartSource(t *testing.T) {
	item := object("helm.toolkit.fluxcd.io/v2", "HelmRelease",
		`{"interval":"5m","releaseName":"shop","targetNamespace":"store","storageNamespace":"store",
		  "chart":{"spec":{"chart":"podinfo","version":">=6.0.0","sourceRef":{"kind":"HelmRepository","name":"podinfo"}}},
		  "dependsOn":[{"name":"database"}],
		  "values":{"password":"do-not-project"}}`,
		`{"lastAttemptedRevision":"6.7.1","installFailures":1,"upgradeFailures":2,
		  "history":[{"name":"shop","namespace":"store","version":3,"status":"deployed","chartName":"podinfo","chartVersion":"6.7.1","appVersion":"6.7.1","lastDeployed":"2026-12-01T10:00:00Z","firstDeployed":"2026-11-01T10:00:00Z","digest":"sha256:x","configDigest":"sha256:y"},
		             {"name":"shop","namespace":"store","version":2,"status":"superseded","chartName":"podinfo","chartVersion":"6.7.0"}]}`)
	facts := BuildFacts("cluster-a", item)
	require.NotNil(t, facts)
	require.Equal(t, ReconcileActive, facts.Reconcile)
	require.Equal(t, "6.7.1", facts.Revision)
	release := facts.HelmRelease
	require.NotNil(t, release)
	require.Equal(t, "podinfo", release.Chart)
	require.Equal(t, ">=6.0.0", release.Version)
	require.Equal(t, "store", release.TargetNamespace)
	require.Equal(t, int64(1), release.InstallFailures)
	require.Equal(t, int64(2), release.UpgradeFailures)
	require.Equal(t, "HelmRepository", release.Source.Display.Kind)
	require.Equal(t, "flux-system", release.Source.Display.Namespace)
	require.Equal(t, HelmGroup, release.DependsOn[0].Display.Group)
	require.Equal(t, "HelmRelease", release.DependsOn[0].Display.Kind)
	latest := release.LastRelease
	require.NotNil(t, latest)
	require.Equal(t, "shop", latest.Name)
	require.Equal(t, 3, latest.Version)
	require.Equal(t, "deployed", latest.Status)
	require.Equal(t, "ready", latest.StatusPresentation)
	require.Equal(t, "6.7.1", latest.ChartVersion)
	require.Equal(t, "2026-12-01T10:00:00Z", latest.LastDeployed)
	encoded, err := json.Marshal(facts)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "do-not-project")
}

func TestHelmReleaseChartRefLinksAnOCIRepository(t *testing.T) {
	item := object("helm.toolkit.fluxcd.io/v2", "HelmRelease",
		`{"interval":"5m","chartRef":{"kind":"OCIRepository","name":"podinfo-chart","namespace":"charts"}}`,
		`{"history":[{"name":"flux-system-shop","status":"failed","chartName":"podinfo","chartVersion":"6.7.1","version":1}]}`)
	release := BuildFacts("cluster-a", item).HelmRelease
	require.Equal(t, SourceGroup, release.Source.Display.Group)
	require.Equal(t, "OCIRepository", release.Source.Display.Kind)
	require.Equal(t, "charts", release.Source.Display.Namespace)
	require.Equal(t, "error", release.LastRelease.StatusPresentation)
}

func TestSourceFactsReportWhereTheyFetchAndWhatTheyFetched(t *testing.T) {
	git := BuildFacts("cluster-a", object("source.toolkit.fluxcd.io/v1", "GitRepository",
		`{"interval":"1m","url":"https://github.com/example/shop","ref":{"branch":"main"},"secretRef":{"name":"git-credentials"}}`,
		`{"artifact":{"revision":"main@sha1:0123456789abcdef0123456789abcdef01234567","lastUpdateTime":"2026-12-01T10:00:00Z","url":"http://source-controller/x.tar.gz","path":"x","digest":"sha256:y"}}`))
	require.Equal(t, "main@sha1:0123456789abcdef0123456789abcdef01234567", git.Revision)
	require.Equal(t, "https://github.com/example/shop", git.Source.URL)
	require.Equal(t, "main", git.Source.Ref.Branch)
	require.Equal(t, "2026-12-01T10:00:00Z", git.Source.ArtifactUpdated)

	oci := BuildFacts("cluster-a", object("source.toolkit.fluxcd.io/v1", "OCIRepository",
		`{"interval":"10m","url":"oci://ghcr.io/example/manifests","ref":{"semver":">=1.0.0"},"provider":"aws"}`, `{}`))
	require.Equal(t, ">=1.0.0", oci.Source.Ref.SemVer)
	require.Equal(t, "aws", oci.Source.Provider)

	bucket := BuildFacts("cluster-a", object("source.toolkit.fluxcd.io/v1", "Bucket",
		`{"interval":"10m","endpoint":"minio.example.com","bucketName":"manifests","provider":"generic"}`, `{}`))
	require.Equal(t, "minio.example.com", bucket.Source.URL)
	require.Equal(t, "manifests", bucket.Source.BucketName)

	repository := BuildFacts("cluster-a", object("source.toolkit.fluxcd.io/v1", "HelmRepository",
		`{"interval":"1h","url":"oci://ghcr.io/example/charts","type":"oci"}`, `{}`))
	require.Equal(t, "oci", repository.Source.Type)

	chart := BuildFacts("cluster-a", object("source.toolkit.fluxcd.io/v1", "HelmChart",
		`{"interval":"10m","chart":"podinfo","version":"6.x","sourceRef":{"kind":"HelmRepository","name":"podinfo"}}`,
		`{"artifact":{"revision":"6.7.1"}}`))
	require.Equal(t, "6.7.1", chart.Revision)
	require.Equal(t, "podinfo", chart.Source.Chart)
	require.Equal(t, "6.x", chart.Source.ChartVersion)
	require.Equal(t, "HelmRepository", chart.Source.ChartSource.Display.Kind)
	require.Equal(t, "flux-system", chart.Source.ChartSource.Display.Namespace)
}

func TestPrimaryStatusFollowsFluxReadiness(t *testing.T) {
	status := func(conditions string) (string, string) {
		_, label, presentation, ok := PrimaryStatus(object("kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{}`, `{"conditions":`+conditions+`}`))
		require.True(t, ok)
		return label, presentation
	}
	ready := `{"type":"Ready","status":"True","reason":"ReconciliationSucceeded","observedGeneration":2}`
	label, presentation := status(`[` + ready + `]`)
	require.Equal(t, "Ready", label)
	require.Equal(t, "ready", presentation)

	label, presentation = status(`[{"type":"Ready","status":"False","reason":"BuildFailed","observedGeneration":2}]`)
	require.Equal(t, "Not Ready", label)
	require.Equal(t, "warning", presentation)

	// Flux marks Ready Unknown while it reconciles.
	label, presentation = status(`[{"type":"Reconciling","status":"True","reason":"Progressing","observedGeneration":2},{"type":"Ready","status":"Unknown","reason":"Progressing","observedGeneration":2}]`)
	require.Equal(t, "Reconciling", label)
	require.Equal(t, "progressing", presentation)

	// Stalled means Flux gave up until the object changes.
	label, presentation = status(`[{"type":"Stalled","status":"True","reason":"InvalidPath","observedGeneration":2},{"type":"Ready","status":"False","reason":"InvalidPath","observedGeneration":2}]`)
	require.Equal(t, "Stalled", label)
	require.Equal(t, "error", presentation)
}

// Once the spec changes, a Stalled condition Flux recorded for the earlier spec
// no longer holds: Flux has yet to reconcile the new one, so neither the table
// nor Attention reports the earlier failure.
func TestAStalledConditionForAnEarlierSpecIsNotAFailure(t *testing.T) {
	stale := object("kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{}`, `{"conditions":[
		{"type":"Stalled","status":"True","reason":"InvalidPath","observedGeneration":1},
		{"type":"Ready","status":"False","reason":"InvalidPath","observedGeneration":1}]}`)

	_, label, presentation, ok := PrimaryStatus(stale)
	require.True(t, ok)
	require.Equal(t, "Reconciling", label)
	require.Equal(t, "progressing", presentation)
	attention, ok := ReportedAttentionStatus(stale)
	require.True(t, ok)
	require.False(t, attention.NotReady)
}

// Suspending an object changes its spec, but Flux does not reconcile it, so its
// conditions stay as Flux last recorded them rather than reading as progressing.
func TestASuspendedObjectKeepsTheStatusFluxLastRecorded(t *testing.T) {
	status := func(conditions string) (label, presentation string, notReady bool) {
		suspended := object("kustomize.toolkit.fluxcd.io/v1", "Kustomization", `{"suspend":true}`, `{"conditions":`+conditions+`}`)
		_, label, presentation, ok := PrimaryStatus(suspended)
		require.True(t, ok)
		attention, _ := ReportedAttentionStatus(suspended)
		return label, presentation, attention.NotReady
	}
	label, presentation, notReady := status(`[{"type":"Ready","status":"True","reason":"ReconciliationSucceeded","observedGeneration":1}]`)
	require.Equal(t, []any{"Ready", "ready", false}, []any{label, presentation, notReady})

	label, presentation, notReady = status(`[{"type":"Ready","status":"False","reason":"HealthCheckFailed","observedGeneration":1}]`)
	require.Equal(t, []any{"Not Ready", "warning", true}, []any{label, presentation, notReady})

	label, presentation, notReady = status(`[{"type":"Stalled","status":"True","reason":"InvalidPath","observedGeneration":1},{"type":"Ready","status":"False","reason":"InvalidPath","observedGeneration":1}]`)
	require.Equal(t, []any{"Stalled", "error", true}, []any{label, presentation, notReady})
}

// Reconcile says whether Flux acts on an object. Flux keeps no reconciler for an
// OCI HelmRepository and ignores its spec.suspend, so it has no reconcile state
// and Attention never calls it suspended.
func TestReconcileStateFollowsWhatFluxActsOn(t *testing.T) {
	reconcile := func(kind, spec string) ReconcileState {
		return BuildFacts("cluster-a", object("source.toolkit.fluxcd.io/v1", kind, spec, `{}`)).Reconcile
	}
	require.Equal(t, ReconcileActive, reconcile("GitRepository", `{}`))
	require.Equal(t, ReconcileSuspended, reconcile("GitRepository", `{"suspend":true}`))
	require.Equal(t, ReconcileSuspended, reconcile("HelmRepository", `{"type":"default","suspend":true}`))
	require.Empty(t, reconcile("HelmRepository", `{"type":"oci","suspend":true}`))

	attention, ok := ReportedAttentionStatus(object("source.toolkit.fluxcd.io/v1", "HelmRepository", `{"type":"oci","suspend":true}`, `{}`))
	require.True(t, ok)
	require.False(t, attention.Suspended)
}

// Kinds feeds the Attention rules and the actions, so it must name exactly the
// kinds the Flux family shows.
func TestKindsAreTheFluxFamily(t *testing.T) {
	groups := map[string]string{
		"Kustomization": KustomizeGroup, "HelmRelease": HelmGroup, "GitRepository": SourceGroup, "OCIRepository": SourceGroup,
		"HelmRepository": SourceGroup, "HelmChart": SourceGroup, "Bucket": SourceGroup,
	}
	require.Len(t, Kinds, len(groups))
	for _, kind := range Kinds {
		require.True(t, Matches(object(groups[kind]+"/v1", kind, `{}`, `{}`)), kind)
	}
	require.False(t, Matches(object("notification.toolkit.fluxcd.io/v1beta3", "Alert", `{}`, `{}`)))
}
