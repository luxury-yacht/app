package snapshot

import (
	"context"
	"errors"
	"testing"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/domain"
)

type stubDetailProvider struct {
	details ObjectDetail
	err     error
	calls   int
	gvk     schema.GroupVersionKind
	meta    ObjectHeaderMetadata
	metaErr error
}

func (s *stubDetailProvider) FetchObjectDetails(_ context.Context, gvk schema.GroupVersionKind, _ string, _ string) (ObjectDetail, error) {
	s.calls++
	s.gvk = gvk
	return s.details, s.err
}

func (s *stubDetailProvider) FetchObjectHeaderMetadata(_ context.Context, _ schema.GroupVersionKind, _ string, _ string) (ObjectHeaderMetadata, error) {
	return s.meta, s.metaErr
}

func TestObjectDetailsBuilderUsesProviderWhenAvailable(t *testing.T) {
	provider := &stubDetailProvider{
		details: ObjectDetail{Type: "pod", Details: map[string]string{"foo": "bar"}},
		// The object's source version (snapshot Version) comes from the header
		// metadata read, not the per-kind detail fetcher.
		meta: ObjectHeaderMetadata{ResourceVersion: "42"},
	}

	builder := &ObjectDetailsBuilder{
		provider:         provider,
		metadataProvider: provider,
	}

	snapshot, err := builder.Build(context.Background(), "default:/v1:Pod:demo")
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	if provider.calls != 1 {
		t.Fatalf("expected provider to be called once, got %d", provider.calls)
	}
	if provider.gvk.Group != "" || provider.gvk.Version != "v1" || provider.gvk.Kind != "Pod" {
		t.Fatalf("expected provider to receive full core Pod GVK, got %v", provider.gvk)
	}

	payload, ok := snapshot.Payload.(ObjectDetailsSnapshotPayload)
	if !ok {
		t.Fatalf("unexpected payload type: %T", snapshot.Payload)
	}

	if payload.Details == nil {
		t.Fatalf("expected details from provider, got nil")
	}
	// The frontend narrows the payload on this tag to type its details.
	if payload.Type != "pod" {
		t.Fatalf("expected the provider's detail type, got %q", payload.Type)
	}

	if snapshot.Version != 42 {
		t.Fatalf("expected version 42, got %d", snapshot.Version)
	}
}

func TestObjectDetailsBuilderFallsBackToGenericDetails(t *testing.T) {
	provider := &stubDetailProvider{err: ErrObjectDetailNotImplemented}

	builder := &ObjectDetailsBuilder{
		provider: provider,
	}

	ctx := WithClusterMeta(context.Background(), ClusterMeta{ClusterID: "cluster-a", ClusterName: "Cluster A"})
	snapshot, err := builder.Build(ctx, "cluster-a|default:/v1:configmap:demo")
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	if provider.calls != 1 {
		t.Fatalf("expected provider to be consulted once, got %d", provider.calls)
	}

	if snapshot.Version != 0 {
		t.Fatalf("expected generic fallback version 0, got %d", snapshot.Version)
	}

	payload, ok := snapshot.Payload.(ObjectDetailsSnapshotPayload)
	if !ok {
		t.Fatalf("unexpected payload type: %T", snapshot.Payload)
	}

	if payload.Type != GenericObjectDetailType {
		t.Fatalf("expected the generic detail type, got %q", payload.Type)
	}
	details, ok := payload.Details.(GenericObjectDetails)
	if !ok {
		t.Fatalf("expected generic details, got %T", payload.Details)
	}
	if details.Kind != "Configmap" || details.Name != "demo" || details.Namespace != "default" {
		t.Fatalf("unexpected generic details: %#v", details)
	}
	if payload.ClusterID != "cluster-a" || payload.ClusterName != "Cluster A" {
		t.Fatalf("expected cluster metadata on fallback payload, got %#v", payload.ClusterMeta)
	}
	if payload.ResourceModel == nil {
		t.Fatal("expected generic fallback to include a resource model")
	}
	ref := payload.ResourceModel.Ref
	if ref.ClusterID != "cluster-a" || ref.Group != "" || ref.Version != "v1" || ref.Kind != "configmap" || ref.Namespace != "default" || ref.Name != "demo" {
		t.Fatalf("expected full resource model ref, got %#v", ref)
	}
}

func TestObjectDetailsBuilderIncludesCreationTimestampOnTypedPath(t *testing.T) {
	provider := &stubDetailProvider{
		details: ObjectDetail{Type: "pod", Details: map[string]string{"foo": "bar"}},
		meta:    ObjectHeaderMetadata{CreationTimestamp: "2023-01-02T03:04:05Z", LastModified: "5m"},
	}

	builder := &ObjectDetailsBuilder{provider: provider, metadataProvider: provider}

	snapshot, err := builder.Build(context.Background(), "default:/v1:Pod:demo")
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	payload, ok := snapshot.Payload.(ObjectDetailsSnapshotPayload)
	if !ok {
		t.Fatalf("unexpected payload type: %T", snapshot.Payload)
	}
	if payload.CreationTimestamp != "2023-01-02T03:04:05Z" {
		t.Fatalf("expected creation timestamp on typed path, got %q", payload.CreationTimestamp)
	}
	if payload.LastModified != "5m" {
		t.Fatalf("expected last modified on typed path, got %q", payload.LastModified)
	}
}

// The panel sends this UID with its actions, so they reach only the object its
// details describe. Typed and generic details both carry it.
func TestObjectDetailsBuilderNamesTheLiveObjectByUID(t *testing.T) {
	for name, provider := range map[string]*stubDetailProvider{
		"typed details":   {details: ObjectDetail{Type: "pod", Details: map[string]string{}}, meta: ObjectHeaderMetadata{UID: "uid-demo"}},
		"generic details": {err: ErrObjectDetailNotImplemented, meta: ObjectHeaderMetadata{UID: "uid-demo"}},
	} {
		t.Run(name, func(t *testing.T) {
			builder := &ObjectDetailsBuilder{provider: provider, metadataProvider: provider}

			snapshot, err := builder.Build(context.Background(), "default:/v1:Pod:demo")
			if err != nil {
				t.Fatalf("Build failed: %v", err)
			}

			if uid := snapshot.Payload.(ObjectDetailsSnapshotPayload).UID; uid != "uid-demo" {
				t.Fatalf("details name UID %q, want the live object's", uid)
			}
		})
	}
}

func TestObjectDetailsBuilderIncludesDeletionMetadataOnTypedPath(t *testing.T) {
	deletion := &ObjectDeletionMetadata{
		DeletionTimestamp: "2026-08-09T12:34:56Z",
		Finalizers:        []string{"example.com/cleanup"},
	}
	provider := &stubDetailProvider{
		details: ObjectDetail{Type: "pod", Details: map[string]string{"foo": "bar"}},
		meta:    ObjectHeaderMetadata{Deletion: deletion},
	}

	builder := &ObjectDetailsBuilder{provider: provider, metadataProvider: provider}

	snapshot, err := builder.Build(context.Background(), "default:/v1:Pod:demo")
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	payload, ok := snapshot.Payload.(ObjectDetailsSnapshotPayload)
	if !ok {
		t.Fatalf("unexpected payload type: %T", snapshot.Payload)
	}
	if payload.Deletion == nil {
		t.Fatal("expected deletion metadata on typed path")
	}
	if payload.Deletion.DeletionTimestamp != deletion.DeletionTimestamp {
		t.Fatalf("expected deletion timestamp %q, got %q", deletion.DeletionTimestamp, payload.Deletion.DeletionTimestamp)
	}
	if len(payload.Deletion.Finalizers) != 1 || payload.Deletion.Finalizers[0] != "example.com/cleanup" {
		t.Fatalf("expected finalizers on typed path, got %#v", payload.Deletion.Finalizers)
	}
}

func TestObjectDetailsBuilderIncludesCreationTimestampOnGenericPath(t *testing.T) {
	provider := &stubDetailProvider{
		err:  ErrObjectDetailNotImplemented,
		meta: ObjectHeaderMetadata{CreationTimestamp: "2023-01-02T03:04:05Z"},
	}

	builder := &ObjectDetailsBuilder{provider: provider, metadataProvider: provider}

	ctx := WithClusterMeta(context.Background(), ClusterMeta{ClusterID: "cluster-a", ClusterName: "Cluster A"})
	snapshot, err := builder.Build(ctx, "cluster-a|default:/v1:configmap:demo")
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	payload, ok := snapshot.Payload.(ObjectDetailsSnapshotPayload)
	if !ok {
		t.Fatalf("unexpected payload type: %T", snapshot.Payload)
	}
	if payload.CreationTimestamp != "2023-01-02T03:04:05Z" {
		t.Fatalf("expected creation timestamp on generic fallback path, got %q", payload.CreationTimestamp)
	}
}

func TestObjectDetailsBuilderIncludesDeletionMetadataOnGenericPath(t *testing.T) {
	provider := &stubDetailProvider{
		err: ErrObjectDetailNotImplemented,
		meta: ObjectHeaderMetadata{Deletion: &ObjectDeletionMetadata{
			DeletionTimestamp: "2026-08-09T12:34:56Z",
			Finalizers:        []string{"example.com/cleanup"},
		}},
	}

	builder := &ObjectDetailsBuilder{provider: provider, metadataProvider: provider}
	snapshot, err := builder.Build(context.Background(), "default:example.com/v1:Widget:demo")
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}

	payload, ok := snapshot.Payload.(ObjectDetailsSnapshotPayload)
	if !ok {
		t.Fatalf("unexpected payload type: %T", snapshot.Payload)
	}
	if payload.Deletion == nil || payload.Deletion.DeletionTimestamp != "2026-08-09T12:34:56Z" {
		t.Fatalf("expected deletion metadata on generic fallback path, got %#v", payload.Deletion)
	}
}

func TestObjectDetailsBuilderDoesNotFetchBuiltInDetailsAfterProviderNotImplemented(t *testing.T) {
	builder := &ObjectDetailsBuilder{
		provider: &stubDetailProvider{err: ErrObjectDetailNotImplemented},
	}

	snapshot, err := builder.Build(context.Background(), "default:/v1:ConfigMap:demo")
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if snapshot.Version != 0 {
		t.Fatalf("expected generic fallback version 0, got %d", snapshot.Version)
	}

	payload, ok := snapshot.Payload.(ObjectDetailsSnapshotPayload)
	if !ok {
		t.Fatalf("unexpected payload type: %T", snapshot.Payload)
	}
	details, ok := payload.Details.(GenericObjectDetails)
	if !ok || payload.Type != GenericObjectDetailType {
		t.Fatalf("expected tagged generic details, got %q %T", payload.Type, payload.Details)
	}
	if details.Kind != "ConfigMap" || details.Name != "demo" {
		t.Fatalf("unexpected generic details: %#v", details)
	}
}

func TestObjectDetailsBuilderPropagatesProviderErrors(t *testing.T) {
	expectedErr := errors.New("boom")
	provider := &stubDetailProvider{err: expectedErr}

	builder := &ObjectDetailsBuilder{
		provider: provider,
	}

	_, err := builder.Build(context.Background(), "default:/v1:Pod:demo")
	if err == nil {
		t.Fatal("expected error from provider, got nil")
	}
	if !errors.Is(err, expectedErr) {
		t.Fatalf("expected error %v, got %v", expectedErr, err)
	}
}

func TestParseObjectScopeValidClusterScope(t *testing.T) {
	identity, err := refresh.ParseObjectScope("__cluster__:/v1:Node:n1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if identity.Namespace != "" || identity.GVK.Kind != "Node" || identity.Name != "n1" {
		t.Fatalf("unexpected scope output: ns=%q kind=%q name=%q", identity.Namespace, identity.GVK.Kind, identity.Name)
	}
	if identity.GVK.Group != "" || identity.GVK.Version != "v1" {
		t.Fatalf("expected core/v1 Node GVK, got group=%q version=%q", identity.GVK.Group, identity.GVK.Version)
	}
}

func TestParseObjectScopeRejectsEmptyKind(t *testing.T) {
	if _, err := refresh.ParseObjectScope("default:/v1::pod-1"); err == nil {
		t.Fatal("expected error for empty kind")
	}
}

func TestParseObjectScopeRejectsKindOnlyScope(t *testing.T) {
	if _, err := refresh.ParseObjectScope("default:Pod:demo"); err == nil {
		t.Fatal("expected kind-only object scope to be rejected")
	}
}

func TestParseObjectScopeGVKForm(t *testing.T) {
	identity, err := refresh.ParseObjectScope("default:rds.services.k8s.aws/v1alpha1:DBInstance:my-db")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if identity.Namespace != "default" {
		t.Fatalf("expected namespace 'default', got %q", identity.Namespace)
	}
	if identity.Name != "my-db" {
		t.Fatalf("expected name 'my-db', got %q", identity.Name)
	}
	if identity.GVK.Group != "rds.services.k8s.aws" {
		t.Fatalf("expected group 'rds.services.k8s.aws', got %q", identity.GVK.Group)
	}
	if identity.GVK.Version != "v1alpha1" {
		t.Fatalf("expected version 'v1alpha1', got %q", identity.GVK.Version)
	}
	if identity.GVK.Kind != "DBInstance" {
		t.Fatalf("expected kind 'DBInstance', got %q", identity.GVK.Kind)
	}
}

func TestParseObjectScopeGVKFormWithClusterScopedNamespace(t *testing.T) {
	identity, err := refresh.ParseObjectScope("__cluster__:rbac.authorization.k8s.io/v1:ClusterRole:admin")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if identity.Namespace != "" {
		t.Fatalf("expected empty namespace for cluster-scoped GVK form, got %q", identity.Namespace)
	}
	if identity.GVK.Group != "rbac.authorization.k8s.io" || identity.GVK.Version != "v1" || identity.GVK.Kind != "ClusterRole" {
		t.Fatalf("unexpected GVK: %v", identity.GVK)
	}
	if identity.Name != "admin" {
		t.Fatalf("expected name 'admin', got %q", identity.Name)
	}
}

func TestParseObjectScopeGVKFormCoreResource(t *testing.T) {
	// Core resources have empty group. Encoded as leading slash so
	// strings.SplitN still yields four segments.
	identity, err := refresh.ParseObjectScope("default:/v1:ConfigMap:app-cm")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if identity.GVK.Group != "" || identity.GVK.Version != "v1" || identity.GVK.Kind != "ConfigMap" {
		t.Fatalf("unexpected GVK for core resource: %v", identity.GVK)
	}
	if identity.Namespace != "default" || identity.Name != "app-cm" {
		t.Fatalf("unexpected ns/name: ns=%q name=%q", identity.Namespace, identity.Name)
	}
}

func TestRegisterObjectDetailsDomainRequiresProvider(t *testing.T) {
	reg := domain.New()
	if err := RegisterObjectDetailsDomain(reg, nil, nil, nil); err == nil {
		t.Fatal("expected error when provider is missing")
	}
}

func TestRegisterObjectDetailsDomainRegistersBuilder(t *testing.T) {
	reg := domain.New()
	provider := &stubDetailProvider{details: ObjectDetail{Type: "pod", Details: map[string]string{"ok": "true"}}}

	if err := RegisterObjectDetailsDomain(reg, provider, nil, nil); err != nil {
		t.Fatalf("RegisterObjectDetailsDomain returned error: %v", err)
	}

	cfg, ok := reg.Get("object-details")
	if !ok {
		t.Fatal("object-details domain not registered")
	}

	snap, err := cfg.BuildSnapshot(context.Background(), "default:/v1:Pod:demo")
	if err != nil {
		t.Fatalf("BuildSnapshot failed: %v", err)
	}
	if provider.calls != 1 {
		t.Fatalf("expected provider to be invoked, got %d calls", provider.calls)
	}

	payload, ok := snap.Payload.(ObjectDetailsSnapshotPayload)
	if !ok || payload.Details == nil {
		t.Fatalf("unexpected payload: %#v", snap.Payload)
	}
}
