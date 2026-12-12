/*
 * backend/resources/flux/facts.go
 *
 * Display facts for Flux's deployers (Kustomization, HelmRelease) and sources
 * (GitRepository, OCIRepository, HelmRepository, HelmChart, Bucket), read from
 * the objects as Flux v2 records them. Helm values, post-build substitutions,
 * decryption settings and credentials never enter these projections.
 */

package flux

import (
	"github.com/luxury-yacht/app/backend/resourcekind"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/crdfacts"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Flux's API groups.
const (
	KustomizeGroup = "kustomize.toolkit.fluxcd.io"
	HelmGroup      = "helm.toolkit.fluxcd.io"
	SourceGroup    = "source.toolkit.fluxcd.io"
)

// Facts holds what one Flux object shows; exactly one of Kustomization,
// HelmRelease and Source is set.
type Facts struct {
	Kustomization *KustomizationFacts `json:"kustomization,omitempty"`
	HelmRelease   *HelmReleaseFacts   `json:"helmRelease,omitempty"`
	Source        *SourceFacts        `json:"source,omitempty"`
	// Reconcile says whether Flux reconciles the object; empty for an OCI
	// HelmRepository, which Flux keeps no reconciler for.
	Reconcile ReconcileState `json:"reconcile,omitempty"`
	Interval  string         `json:"interval,omitempty"`
	// Revision is the revision `flux get` shows: a Kustomization's last applied
	// revision, a HelmRelease's last attempted chart version, a source's artifact.
	Revision string `json:"revision,omitempty"`
	// ManagedResources is a deployer's inventory, filled for details only by
	// EnrichManagedResources.
	ManagedResources []resourcemodel.ResourceLink `json:"managedResources,omitempty"`
}

type KustomizationFacts struct {
	Source             *resourcemodel.ResourceLink  `json:"source,omitempty"`
	Path               string                       `json:"path,omitempty"`
	TargetNamespace    string                       `json:"targetNamespace,omitempty"`
	Prune              bool                         `json:"prune"`
	ServiceAccountName string                       `json:"serviceAccountName,omitempty"`
	DependsOn          []resourcemodel.ResourceLink `json:"dependsOn,omitempty"`
	// Remote is set when spec.kubeConfig deploys to another cluster.
	Remote                bool   `json:"remote,omitempty"`
	LastAttemptedRevision string `json:"lastAttemptedRevision,omitempty"`
}

type HelmReleaseFacts struct {
	Chart            string                       `json:"chart,omitempty"`
	Version          string                       `json:"version,omitempty"`
	Source           *resourcemodel.ResourceLink  `json:"source,omitempty"`
	ReleaseName      string                       `json:"releaseName,omitempty"`
	TargetNamespace  string                       `json:"targetNamespace,omitempty"`
	StorageNamespace string                       `json:"storageNamespace,omitempty"`
	DependsOn        []resourcemodel.ResourceLink `json:"dependsOn,omitempty"`
	Remote           bool                         `json:"remote,omitempty"`
	InstallFailures  int64                        `json:"installFailures,omitempty"`
	UpgradeFailures  int64                        `json:"upgradeFailures,omitempty"`
	LastRelease      *Release                     `json:"lastRelease,omitempty"`
}

// Release is the newest entry of a HelmRelease's status.history.
type Release struct {
	Name               string `json:"name,omitempty"`
	Namespace          string `json:"namespace,omitempty"`
	Version            int    `json:"version,omitempty"`
	Status             string `json:"status,omitempty"`
	StatusPresentation string `json:"statusPresentation,omitempty"`
	ChartName          string `json:"chartName,omitempty"`
	ChartVersion       string `json:"chartVersion,omitempty"`
	AppVersion         string `json:"appVersion,omitempty"`
	LastDeployed       string `json:"lastDeployed,omitempty"`
}

type SourceFacts struct {
	// URL is where the source fetches from; a Bucket's endpoint.
	URL        string     `json:"url,omitempty"`
	Ref        *SourceRef `json:"ref,omitempty"`
	Provider   string     `json:"provider,omitempty"`
	Type       string     `json:"type,omitempty"`
	BucketName string     `json:"bucketName,omitempty"`
	// Chart, ChartVersion and ChartSource describe a HelmChart.
	Chart           string                      `json:"chart,omitempty"`
	ChartVersion    string                      `json:"chartVersion,omitempty"`
	ChartSource     *resourcemodel.ResourceLink `json:"chartSource,omitempty"`
	ArtifactUpdated string                      `json:"artifactUpdated,omitempty"`
}

// SourceRef is the Git or OCI reference a source follows.
type SourceRef struct {
	Branch string `json:"branch,omitempty"`
	Tag    string `json:"tag,omitempty"`
	SemVer string `json:"semver,omitempty"`
	Commit string `json:"commit,omitempty"`
	Name   string `json:"name,omitempty"`
	Digest string `json:"digest,omitempty"`
}

type objectReference struct {
	APIVersion string `json:"apiVersion,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Name       string `json:"name,omitempty"`
	Namespace  string `json:"namespace,omitempty"`
}

// ReconcileState says whether Flux reconciles an object (Facts.Reconcile).
type ReconcileState string

const (
	ReconcileActive ReconcileState = "Active"
	// ReconcileSuspended is spec.suspend: Flux does not reconcile the object while
	// it is set.
	ReconcileSuspended ReconcileState = "Suspended"
)

// Kinds are the Flux kinds this family shows: the deployers and the sources they
// read from (resourcekind's Flux family).
var Kinds = []string{"Kustomization", "HelmRelease", "GitRepository", "OCIRepository", "HelmRepository", "HelmChart", "Bucket"}

// Matches reports whether object is one of the Flux kinds this family shows.
func Matches(object *unstructured.Unstructured) bool {
	if object == nil {
		return false
	}
	gvk := object.GroupVersionKind()
	return resourcekind.FamilyForResource(gvk.Group, gvk.Kind, true) == resourcekind.FluxFamily
}

// BuildFacts projects a Flux object, or returns nil for anything else.
func BuildFacts(clusterID string, object *unstructured.Unstructured) *Facts {
	if !Matches(object) {
		return nil
	}
	facts := &Facts{
		Reconcile: reconcileState(object),
		Interval:  crdfacts.Text(object.Object, "spec", "interval"),
	}
	switch object.GetKind() {
	case "Kustomization":
		facts.Kustomization = kustomization(clusterID, object)
		facts.Revision = crdfacts.Text(object.Object, "status", "lastAppliedRevision")
	case "HelmRelease":
		facts.HelmRelease = helmRelease(clusterID, object)
		facts.Revision = crdfacts.Text(object.Object, "status", "lastAttemptedRevision")
	default:
		facts.Source = source(clusterID, object)
		facts.Revision = crdfacts.Text(object.Object, "status", "artifact", "revision")
	}
	return facts
}

func kustomization(clusterID string, object *unstructured.Unstructured) *KustomizationFacts {
	fields := object.Object
	return &KustomizationFacts{
		Source:                reference(clusterID, object, SourceGroup, "spec", "sourceRef"),
		Path:                  crdfacts.Text(fields, "spec", "path"),
		TargetNamespace:       crdfacts.Text(fields, "spec", "targetNamespace"),
		Prune:                 isTrue(crdfacts.Bool(fields, "spec", "prune")),
		ServiceAccountName:    crdfacts.Text(fields, "spec", "serviceAccountName"),
		DependsOn:             dependencies(clusterID, object, KustomizeGroup),
		Remote:                Remote(object),
		LastAttemptedRevision: crdfacts.Text(fields, "status", "lastAttemptedRevision"),
	}
}

func helmRelease(clusterID string, object *unstructured.Unstructured) *HelmReleaseFacts {
	fields := object.Object
	facts := &HelmReleaseFacts{
		Chart:            crdfacts.Text(fields, "spec", "chart", "spec", "chart"),
		Version:          crdfacts.Text(fields, "spec", "chart", "spec", "version"),
		Source:           reference(clusterID, object, SourceGroup, "spec", "chart", "spec", "sourceRef"),
		ReleaseName:      crdfacts.Text(fields, "spec", "releaseName"),
		TargetNamespace:  crdfacts.Text(fields, "spec", "targetNamespace"),
		StorageNamespace: crdfacts.Text(fields, "spec", "storageNamespace"),
		DependsOn:        dependencies(clusterID, object, HelmGroup),
		Remote:           Remote(object),
		InstallFailures:  count(crdfacts.Number(fields, "status", "installFailures")),
		UpgradeFailures:  count(crdfacts.Number(fields, "status", "upgradeFailures")),
		LastRelease:      lastRelease(object),
	}
	if facts.Source == nil {
		// A chartRef names an OCIRepository or HelmChart instead of a chart template.
		facts.Source = reference(clusterID, object, SourceGroup, "spec", "chartRef")
	}
	return facts
}

// lastRelease is the newest status.history entry; helm-controller keeps the
// newest first.
func lastRelease(object *unstructured.Unstructured) *Release {
	history, _, _ := unstructured.NestedSlice(object.Object, "status", "history")
	if len(history) == 0 {
		return nil
	}
	release := crdfacts.Read[Release](map[string]any{"release": history[0]}, "release")
	if release == nil {
		return nil
	}
	release.StatusPresentation = resourcemodel.HelmReleaseStatusPresentation(release.Status)
	return release
}

func source(clusterID string, object *unstructured.Unstructured) *SourceFacts {
	fields := object.Object
	facts := &SourceFacts{
		URL:             crdfacts.Text(fields, "spec", "url"),
		Ref:             crdfacts.Read[SourceRef](fields, "spec", "ref"),
		Provider:        crdfacts.Text(fields, "spec", "provider"),
		Type:            crdfacts.Text(fields, "spec", "type"),
		BucketName:      crdfacts.Text(fields, "spec", "bucketName"),
		ArtifactUpdated: crdfacts.Text(fields, "status", "artifact", "lastUpdateTime"),
	}
	switch object.GetKind() {
	case "Bucket":
		facts.URL = crdfacts.Text(fields, "spec", "endpoint")
	case "HelmChart":
		facts.Chart = crdfacts.Text(fields, "spec", "chart")
		facts.ChartVersion = crdfacts.Text(fields, "spec", "version")
		facts.ChartSource = reference(clusterID, object, SourceGroup, "spec", "sourceRef")
	}
	return facts
}

// reference links the object a Flux reference names: in its apiVersion's group
// (else defaultGroup) and its namespace (else the referring object's).
func reference(clusterID string, object *unstructured.Unstructured, defaultGroup string, fields ...string) *resourcemodel.ResourceLink {
	ref := crdfacts.Read[objectReference](object.Object, fields...)
	if ref == nil || ref.Kind == "" {
		return nil
	}
	group := defaultGroup
	if ref.APIVersion != "" {
		group, _ = resourcemodel.SplitAPIVersion(ref.APIVersion)
	}
	return crdfacts.Reference(clusterID, group, ref.Kind, namespaceOr(ref.Namespace, object), ref.Name)
}

// dependencies links spec.dependsOn: objects of the same kind, in the
// object's own namespace unless one is named.
func dependencies(clusterID string, object *unstructured.Unstructured, group string) []resourcemodel.ResourceLink {
	entries, _, _ := unstructured.NestedSlice(object.Object, "spec", "dependsOn")
	var links []resourcemodel.ResourceLink
	for _, entry := range entries {
		ref := crdfacts.Read[objectReference](map[string]any{"ref": entry}, "ref")
		if ref == nil {
			continue
		}
		if link := crdfacts.Reference(clusterID, group, object.GetKind(), namespaceOr(ref.Namespace, object), ref.Name); link != nil {
			links = append(links, *link)
		}
	}
	return links
}

func namespaceOr(namespace string, object *unstructured.Unstructured) string {
	if namespace != "" {
		return namespace
	}
	return object.GetNamespace()
}

// Remote reports a deployer that applies to another cluster (spec.kubeConfig).
func Remote(object *unstructured.Unstructured) bool {
	kubeConfig, found, _ := unstructured.NestedMap(object.Object, "spec", "kubeConfig")
	return found && len(kubeConfig) > 0
}

// reconcileState is Facts.Reconcile. An OCI HelmRepository is static: Flux keeps
// no reconciler for it and ignores its spec.suspend (source-controller's
// HelmRepository spec, Suspend), so it has no reconcile state.
func reconcileState(object *unstructured.Unstructured) ReconcileState {
	switch {
	case object.GetKind() == "HelmRepository" && crdfacts.Text(object.Object, "spec", "type") == "oci":
		return ""
	case isTrue(crdfacts.Bool(object.Object, "spec", "suspend")):
		return ReconcileSuspended
	default:
		return ReconcileActive
	}
}

func isTrue(value *bool) bool { return value != nil && *value }

func count(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

// PrimaryStatus is a Flux object's Ready condition, with Flux's in-progress and
// stalled states. A condition recorded for an earlier spec no longer holds, as
// Flux has yet to reconcile the current one, unless the object is suspended:
// Flux does not reconcile it, so the spec change that suspended it leaves its
// conditions as Flux last recorded them.
func PrimaryStatus(object *unstructured.Unstructured) (state, label, presentation string, ok bool) {
	if !Matches(object) {
		return "", "", "", false
	}
	suspended := reconcileState(object) == ReconcileSuspended
	conditions := crdfacts.Conditions(object)
	if suspended {
		conditions = crdfacts.RecordedConditions(object)
	}
	if stalled := crdfacts.FindCondition(conditions, "Stalled"); stalled != nil && stalled.Status == "True" &&
		(suspended || crdfacts.IsCurrent(object, *stalled)) {
		return "Stalled", "Stalled", "error", true
	}
	ready := crdfacts.FindCondition(conditions, "Ready")
	if reconciling := crdfacts.FindCondition(conditions, "Reconciling"); reconciling != nil && reconciling.Status == "True" &&
		(ready == nil || ready.Status == "Unknown") {
		return "Unknown", "Reconciling", "progressing", true
	}
	state, label, presentation = crdfacts.Readiness(conditions, "Ready")
	return state, label, presentation, true
}

// AttentionStatus is what a Flux object reports to Attention.
type AttentionStatus struct {
	// NotReady is true when its last reconcile failed (Ready=False, not
	// progressing) or it is Stalled; never while it is being deleted.
	NotReady bool
	// Suspended is true when spec.suspend stops Flux reconciling it
	// (ReconcileSuspended).
	Suspended bool
}

// ReportedAttentionStatus returns the AttentionStatus of a Flux object; ok is
// false for every other object.
func ReportedAttentionStatus(object *unstructured.Unstructured) (status AttentionStatus, ok bool) {
	_, _, presentation, ok := PrimaryStatus(object)
	if !ok {
		return AttentionStatus{}, false
	}
	return AttentionStatus{
		NotReady:  (presentation == "warning" || presentation == "error") && object.GetDeletionTimestamp() == nil,
		Suspended: reconcileState(object) == ReconcileSuspended,
	}, true
}

// ResolveLinks resolves every reference through the caller's cluster catalog.
func (facts *Facts) ResolveLinks(resolve func(*resourcemodel.ResourceLink) *resourcemodel.ResourceLink) {
	resolveAll := func(links []resourcemodel.ResourceLink) {
		for index := range links {
			if resolved := resolve(&links[index]); resolved != nil {
				links[index] = *resolved
			}
		}
	}
	if facts.Kustomization != nil {
		facts.Kustomization.Source = resolve(facts.Kustomization.Source)
		resolveAll(facts.Kustomization.DependsOn)
	}
	if facts.HelmRelease != nil {
		facts.HelmRelease.Source = resolve(facts.HelmRelease.Source)
		resolveAll(facts.HelmRelease.DependsOn)
	}
	if facts.Source != nil {
		facts.Source.ChartSource = resolve(facts.Source.ChartSource)
	}
}
