package snapshot

import (
	"context"
	"errors"
	"fmt"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/luxury-yacht/app/backend/bestpractices"
	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/parallel"
	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/serviceaccount"
)

const (
	objectDetailsDomain = "object-details"
)

// ErrObjectDetailNotImplemented is returned when the provider does not support a kind.
var ErrObjectDetailNotImplemented = errors.New("object detail provider not implemented")

// ObjectDetailProvider resolves rich object payloads for the object panel.
type ObjectDetailProvider interface {
	FetchObjectDetails(ctx context.Context, gvk schema.GroupVersionKind, namespace, name string) (ObjectDetail, error)
}

// ObjectDetail is an object's detail DTO tagged with its detail type: the
// detail fetcher's dispatch key, the custom-resource type, or the generic
// fallback. The tag selects the generated TypeScript type of Details, so the
// frontend narrows on it instead of casting.
type ObjectDetail struct {
	Type    string      `json:"detailType"`
	Details interface{} `json:"details"`
}

// GenericObjectDetailType tags the minimal details of kinds without a detail fetcher.
const GenericObjectDetailType = "generic"

// GenericObjectDetails is the identity sent for kinds without a detail fetcher.
type GenericObjectDetails struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Group     string `json:"group,omitempty"`
	Version   string `json:"version,omitempty"`
	Namespace string `json:"namespace,omitempty"`
}

// ObjectDeletionMetadata carries deletion fields shared by every Kubernetes
// object. Namespace spec finalizers and deletion conditions remain owned by the
// Namespace detail DTO because they are not metadata fields.
type ObjectDeletionMetadata struct {
	DeletionTimestamp string   `json:"deletionTimestamp"`
	Finalizers        []string `json:"finalizers,omitempty"`
}

// ObjectManagerLink names what deploys and reconciles an object, as that
// manager recorded it on the object: the manager, and its object that manages
// this one (an Argo CD Application). Object is display-only unless this
// cluster's catalog holds exactly that object.
type ObjectManagerLink struct {
	Manager string                     `json:"manager"`
	Object  resourcemodel.ResourceLink `json:"object"`
}

// ObjectHeaderMetadata carries the kind-agnostic fields the object panel
// derives from one live-object read.
type ObjectHeaderMetadata struct {
	// UID is the live object's metadata.uid, or "" when unavailable.
	UID string
	// CreationTimestamp is the object's creation time in RFC3339 UTC (the same
	// format the object catalog stores), or "" when unavailable. It is delivered
	// raw so the frontend formats it with the same Age formatter the Browse table
	// uses, keeping the two surfaces byte-identical.
	CreationTimestamp string
	// LastModified is the relative time of the object's most recent spec/metadata
	// change (already formatted), or "" when unavailable.
	LastModified string
	// ResourceVersion is the live object's metadata.resourceVersion, or "" when
	// unavailable. It is the object's source clock: the object-details snapshot's
	// Version (and thus the source-version ETag) is derived from it, so the panel
	// re-renders whenever the object changes (e.g. a Deployment's image tag). Read
	// from the same single live-object read as the other header fields.
	ResourceVersion string
	// Deletion is present once metadata.deletionTimestamp is set.
	Deletion *ObjectDeletionMetadata
	// ManagedBy names what deploys and reconciles the object, if anything
	// recorded it on the object.
	ManagedBy []ObjectManagerLink
	// BestPractices is the live object's best-practice check, for kinds the
	// Best Practices view checks; nil for other kinds.
	BestPractices *ObjectBestPracticesCheck
}

// ObjectBestPracticesCheck is a live object's raw best-practice check. It
// depends on the object alone, so it is cached with the header; the builder
// joins it with namespace levels and ignore rules when it serves the details.
// UID pins object ignore rules to this object.
type ObjectBestPracticesCheck struct {
	UID    string
	Result bestpractices.Result
}

// ObjectBestPracticesJoiner joins a live object's check with what the Best
// Practices view applies to it: the cluster's Best Practices index.
type ObjectBestPracticesJoiner interface {
	JoinObjectBestPractices(ctx context.Context, ref resourcemodel.ResourceRef, result bestpractices.Result) ObjectBestPractices
}

// ObjectHeaderMetadataProvider optionally resolves the header metadata for an
// object. The builder uses it when the configured provider implements it;
// otherwise the fields are omitted.
type ObjectHeaderMetadataProvider interface {
	FetchObjectHeaderMetadata(ctx context.Context, gvk schema.GroupVersionKind, namespace, name string) (ObjectHeaderMetadata, error)
}

// ObjectDetailsBuilder resolves object details for the object panel.
type ObjectDetailsBuilder struct {
	provider         ObjectDetailProvider
	metadataProvider ObjectHeaderMetadataProvider
	// bestPractices returns the cluster's Best Practices index, or nil when
	// that domain is not registered.
	bestPractices func() ObjectBestPracticesJoiner
	// permissions builds the Permissions section of service accounts; nil
	// serves none.
	permissions ObjectPermissionsJoiner
}

// ObjectDetailsSnapshotPayload is returned to the frontend.
type ObjectDetailsSnapshotPayload struct {
	ClusterMeta
	ObjectDetail
	// UID names the live object these details describe; the panel's actions are
	// held to it. Omitted when unavailable.
	UID string `json:"uid,omitempty"`
	// CreationTimestamp is the object's creation time (RFC3339 UTC); the
	// frontend formats it into the Age field for every kind. Omitted when
	// unavailable.
	CreationTimestamp string `json:"creationTimestamp,omitempty"`
	// LastModified is the relative time of the object's most recent
	// spec/metadata change (same format as Age); omitted when unavailable.
	LastModified string `json:"lastModified,omitempty"`
	// Deletion is present while the live object is terminating.
	Deletion      *ObjectDeletionMetadata      `json:"deletion,omitempty"`
	ManagedBy     []ObjectManagerLink          `json:"managedBy,omitempty"`
	ResourceModel *resourcemodel.ResourceModel `json:"resourceModel,omitempty"`
	// BestPractices is the Best Practices section, for kinds the view checks.
	BestPractices *ObjectBestPractices `json:"bestPractices,omitempty"`
	// Permissions is the Permissions section, for service accounts.
	Permissions *ObjectPermissions `json:"permissions,omitempty"`
}

// RegisterObjectDetailsDomain wires the object-details domain into the
// registry. bestPractices returns the cluster's Best Practices index, or nil
// when that domain is not registered; a nil func serves no Best Practices.
// permissions builds service accounts' Permissions section; nil serves none.
func RegisterObjectDetailsDomain(
	reg *domain.Registry,
	provider ObjectDetailProvider,
	bestPractices func() ObjectBestPracticesJoiner,
	permissions ObjectPermissionsJoiner,
) error {
	if provider == nil {
		return fmt.Errorf("object detail provider is required")
	}
	builder := &ObjectDetailsBuilder{
		provider:      provider,
		bestPractices: bestPractices,
		permissions:   permissions,
	}
	// Header metadata (creation + last-modified) resolution is optional: only
	// wired when the provider supports it, so other providers remain unaffected.
	if hm, ok := provider.(ObjectHeaderMetadataProvider); ok {
		builder.metadataProvider = hm
	}
	return reg.Register(refresh.DomainConfig{
		Name:          objectDetailsDomain,
		BuildSnapshot: builder.Build,
	})
}

func (b *ObjectDetailsBuilder) Build(ctx context.Context, scope string) (*refresh.Snapshot, error) {
	identity, err := refresh.ParseObjectScope(scope)
	if err != nil {
		return nil, err
	}
	namespace := identity.Namespace
	gvk := identity.GVK
	kind := gvk.Kind
	name := identity.Name

	if b.provider != nil {
		if detail, err := b.provider.FetchObjectDetails(ctx, gvk, namespace, name); err == nil {
			return b.buildSnapshot(ctx, scope, identity, detail, nil), nil
		} else if !errors.Is(err, ErrObjectDetailNotImplemented) {
			return nil, err
		}
	}

	// Provide a minimal details payload rather than surfacing an error so the
	// frontend can render generic metadata for custom resources. Rich built-in
	// details belong in the app-level ObjectDetailProvider, not in refresh/snapshot.
	details := GenericObjectDetails{
		Kind:      cases.Title(language.English, cases.NoLower).String(kind),
		Name:      name,
		Group:     gvk.Group,
		Version:   gvk.Version,
		Namespace: namespace,
	}
	resourceModel := genericObjectResourceModel(ClusterMetaFromContext(ctx), gvk, namespace, name)
	detail := ObjectDetail{Type: GenericObjectDetailType, Details: details}
	return b.buildSnapshot(ctx, scope, identity, detail, &resourceModel), nil
}

// Start the optional budget only after the primary object read. A slow
// manager lookup must leave the binding checks and role GETs their chance.
func (b *ObjectDetailsBuilder) optionalReads(ctx context.Context, identity refresh.ObjectScopeIdentity) (ObjectHeaderMetadata, *ObjectPermissions) {
	if b.permissions == nil || identity.GVK != serviceaccount.Identity.GVK() {
		return b.fetchHeaderMetadata(ctx, identity.GVK, identity.Namespace, identity.Name), nil
	}
	ctx, cancel := context.WithTimeout(ctx, config.ObjectDetailsOptionalReadsTimeout)
	defer cancel()
	var meta ObjectHeaderMetadata
	var section ObjectPermissions
	_ = parallel.RunLimited(ctx, 0, func(ctx context.Context) error {
		meta = b.fetchHeaderMetadata(ctx, identity.GVK, identity.Namespace, identity.Name)
		return nil
	}, func(ctx context.Context) error {
		section = b.permissions.JoinServiceAccountPermissions(ctx, identity.Namespace, identity.Name)
		return nil
	})
	return meta, &section
}

// joinBestPractices builds the Best Practices section from the live object's
// check, when the view checks its kind and the cluster has a Best Practices
// index.
func (b *ObjectDetailsBuilder) joinBestPractices(ctx context.Context, identity refresh.ObjectScopeIdentity, check *ObjectBestPracticesCheck) *ObjectBestPractices {
	if check == nil || b.bestPractices == nil {
		return nil
	}
	joiner := b.bestPractices()
	if joiner == nil {
		return nil
	}
	ref := resourcemodel.ResourceRef{
		ClusterID: ClusterMetaFromContext(ctx).ClusterID,
		Group:     identity.GVK.Group, Version: identity.GVK.Version, Kind: identity.GVK.Kind,
		Namespace: identity.Namespace, Name: identity.Name, UID: check.UID,
	}
	section := joiner.JoinObjectBestPractices(ctx, ref, check.Result)
	return &section
}

// fetchHeaderMetadata resolves the object's header metadata (creation +
// last-modified) when the provider supports it. It is best-effort: any error
// yields the zero value so a failed lookup never blocks detail rendering.
func (b *ObjectDetailsBuilder) fetchHeaderMetadata(ctx context.Context, gvk schema.GroupVersionKind, namespace, name string) ObjectHeaderMetadata {
	if b.metadataProvider == nil {
		return ObjectHeaderMetadata{}
	}
	value, err := b.metadataProvider.FetchObjectHeaderMetadata(ctx, gvk, namespace, name)
	if err != nil {
		return ObjectHeaderMetadata{}
	}
	return value
}

func (b *ObjectDetailsBuilder) buildSnapshot(ctx context.Context, scope string, identity refresh.ObjectScopeIdentity, detail ObjectDetail, resourceModel *resourcemodel.ResourceModel) *refresh.Snapshot {
	meta, permissions := b.optionalReads(ctx, identity)
	// The object's resourceVersion is the source clock: a change to the object
	// (new image tag → new resourceVersion) changes the snapshot Version.
	version := parseSnapshotResourceVersion(meta.ResourceVersion)

	return &refresh.Snapshot{
		Domain:  objectDetailsDomain,
		Scope:   scope,
		Version: version,
		Payload: ObjectDetailsSnapshotPayload{
			ClusterMeta:       ClusterMetaFromContext(ctx),
			ObjectDetail:      detail,
			UID:               meta.UID,
			CreationTimestamp: meta.CreationTimestamp,
			LastModified:      meta.LastModified,
			Deletion:          meta.Deletion,
			ManagedBy:         meta.ManagedBy,
			ResourceModel:     resourceModel,
			BestPractices:     b.joinBestPractices(ctx, identity, meta.BestPractices),
			Permissions:       permissions,
		},
		Stats: refresh.SnapshotStats{
			ItemCount: 1,
		},
	}
}

func genericObjectResourceModel(meta ClusterMeta, gvk schema.GroupVersionKind, namespace, name string) resourcemodel.ResourceModel {
	scope := resourcemodel.ResourceScopeCluster
	if namespace != "" {
		scope = resourcemodel.ResourceScopeNamespaced
	}
	return resourcemodel.ResourceModel{
		Ref: resourcemodel.ResourceRef{
			ClusterID: meta.ClusterID,
			Group:     gvk.Group,
			Version:   gvk.Version,
			Kind:      gvk.Kind,
			Namespace: namespace,
			Name:      name,
		},
		Source: resourcemodel.ResourceSourceKubernetes,
		Scope:  scope,
		Status: resourcemodel.ResourceStatusPresentation{
			Label:        "Unknown",
			State:        "unknown",
			Presentation: "unknown",
		},
	}
}
