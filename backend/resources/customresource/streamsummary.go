/*
 * backend/resources/customresource/streamsummary.go
 *
 * Stream-summary builders for CRD-backed custom resources, owned by the
 * customresource package. They produce the neutral streamrows custom row types so
 * catalog-backed table hydration can reuse rich kind-specific summaries. No
 * snapshot import.
 */

package customresource

import (
	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/resourcekind"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/argocd"
	"github.com/luxury-yacht/app/backend/resources/flux"
	"github.com/luxury-yacht/app/backend/resources/karpenter"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// BuildNamespaceStreamSummary builds a namespaced custom row for one namespaced
// custom resource. defaultNamespace is used when the object carries no namespace.
func BuildNamespaceStreamSummary(meta streamrows.ClusterMeta, resource *unstructured.Unstructured, descriptor Descriptor, defaultNamespace string) streamrows.NamespaceCustomSummary {
	if resource == nil {
		return streamrows.NamespaceCustomSummary{
			CertManager:     certManagerSummary(meta.ClusterID, resource),
			ExternalSecrets: externalSecretsSummary(meta.ClusterID, resource),
			Prometheus:      prometheusSummary(meta.ClusterID, resource),
			Ref: resourcemodel.NewResourceRef(resourcemodel.ResourceRef{
				ClusterID: meta.ClusterID, Group: descriptor.GVR.Group, Version: descriptor.GVR.Version,
				Kind: descriptor.KindFallback, Resource: descriptor.GVR.Resource,
			}),
			CRDName: descriptor.CRDName,
		}
	}
	facts := BuildFacts(resource)
	model := buildResourceModel(meta.ClusterID, resource, descriptor, resourcemodel.ResourceScopeNamespaced, defaultNamespace, facts)
	return streamrows.NamespaceCustomSummary{
		CertManager:        certManagerSummary(meta.ClusterID, resource),
		ExternalSecrets:    externalSecretsSummary(meta.ClusterID, resource),
		Prometheus:         prometheusSummary(meta.ClusterID, resource),
		ArgoCD:             argoCDTableSummary(argocd.BuildFacts(meta.ClusterID, resource), model.Status),
		Flux:               fluxTableSummary(flux.BuildFacts(meta.ClusterID, resource)),
		Ref:                model.Ref,
		CRDName:            descriptor.CRDName,
		Status:             model.Status.Label,
		StatusState:        model.Status.State,
		StatusPresentation: model.Status.Presentation,
		Ready:              facts.Ready,
		ObservedGeneration: facts.ObservedGeneration,
		Conditions:         facts.Conditions,
		Age:                streamrows.FormatAge(model.Metadata.CreationTimestamp.Time),
		Labels:             model.Metadata.Labels,
		Annotations:        model.Metadata.Annotations,
		FamilyActions:      familyActionAvailability(resourcekind.FamilyForResource(descriptor.GVR.Group, model.Ref.Kind, true), resource),
	}
}

// BuildClusterStreamSummary builds a cluster-scoped custom row for one cluster-scoped
// custom resource.
func BuildClusterStreamSummary(meta streamrows.ClusterMeta, resource *unstructured.Unstructured, descriptor Descriptor) streamrows.ClusterCustomSummary {
	if resource == nil {
		return streamrows.ClusterCustomSummary{
			CertManager:     certManagerSummary(meta.ClusterID, resource),
			ExternalSecrets: externalSecretsSummary(meta.ClusterID, resource),
			Prometheus:      prometheusSummary(meta.ClusterID, resource),
			Ref: resourcemodel.NewResourceRef(resourcemodel.ResourceRef{
				ClusterID: meta.ClusterID, Group: descriptor.GVR.Group, Version: descriptor.GVR.Version,
				Kind: descriptor.KindFallback, Resource: descriptor.GVR.Resource,
			}),
			CRDName: descriptor.CRDName,
		}
	}
	facts := BuildFacts(resource)
	model := buildResourceModel(meta.ClusterID, resource, descriptor, resourcemodel.ResourceScopeCluster, "", facts)
	return streamrows.ClusterCustomSummary{
		CertManager:        certManagerSummary(meta.ClusterID, resource),
		ExternalSecrets:    externalSecretsSummary(meta.ClusterID, resource),
		Prometheus:         prometheusSummary(meta.ClusterID, resource),
		Karpenter:          karpenterTableSummary(karpenter.BuildFacts(meta.ClusterID, resource)),
		Ref:                model.Ref,
		CRDName:            descriptor.CRDName,
		Status:             model.Status.Label,
		StatusState:        model.Status.State,
		StatusPresentation: model.Status.Presentation,
		Ready:              facts.Ready,
		ObservedGeneration: facts.ObservedGeneration,
		Conditions:         facts.Conditions,
		Age:                streamrows.FormatAge(model.Metadata.CreationTimestamp.Time),
		Labels:             model.Metadata.Labels,
		Annotations:        model.Metadata.Annotations,
		FamilyActions:      familyActionAvailability(resourcekind.FamilyForResource(descriptor.GVR.Group, model.Ref.Kind, false), resource),
	}
}

func karpenterTableSummary(facts *karpenter.Facts) *streamrows.KarpenterSummary {
	if facts == nil {
		return nil
	}
	return &streamrows.KarpenterSummary{
		NodePool: facts.NodePool, NodeClass: facts.NodeClass,
		InstanceType: facts.InstanceType, CapacityType: facts.CapacityType,
		LimitUsage: facts.LimitUsage,
	}
}

func argoCDTableSummary(facts *argocd.Facts, status resourcemodel.ResourceStatusPresentation) *streamrows.ArgoCDSummary {
	if facts == nil {
		return nil
	}
	summary := &streamrows.ArgoCDSummary{}
	if facts.Application != nil || facts.ApplicationSet != nil || status.Presentation == "terminating" {
		summary.Health = status.Label
		summary.HealthPresentation = status.Presentation
	}
	var spec argocd.ApplicationSpec
	if facts.Application != nil {
		spec = facts.Application.Spec
		summary.Sync = facts.Application.Sync
		summary.SyncPresentation = facts.Application.SyncPresentation
		autoSync := spec.SyncPolicy.AutoSyncEnabled()
		summary.AutoSync = &autoSync
	}
	if facts.ApplicationSet != nil {
		spec = facts.ApplicationSet.Template
	}
	summary.Project = spec.Project
	summary.Destination = spec.Destination.DisplayName()
	summary.DestinationNamespace = spec.Destination.Namespace
	return summary
}

func fluxTableSummary(facts *flux.Facts) *streamrows.FluxSummary {
	if facts == nil {
		return nil
	}
	summary := &streamrows.FluxSummary{Reconcile: facts.Reconcile, Revision: facts.Revision, Interval: facts.Interval}
	switch {
	case facts.Kustomization != nil:
		summary.Source = facts.Kustomization.Source
	case facts.HelmRelease != nil:
		summary.Source = facts.HelmRelease.Source
	case facts.Source != nil:
		summary.Source = facts.Source.ChartSource
		summary.URL = facts.Source.URL
	}
	return summary
}
