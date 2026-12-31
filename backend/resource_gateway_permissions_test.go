package backend

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/capabilities"
	"github.com/stretchr/testify/require"
	authorizationv1 "k8s.io/api/authorization/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiextensionsfake "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset/fake"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	cgofake "k8s.io/client-go/kubernetes/fake"
	cgotesting "k8s.io/client-go/testing"
)

func newPermissionResourceFixture(
	clusterID, clusterName string,
	client *cgofake.Clientset,
	apiextensionsClient *apiextensionsfake.Clientset,
) *resourceGatewayFixture {
	fixture := newResourceGatewayFixture()
	fixture.setCluster(clusterID, &clusterClients{
		meta:                ClusterMeta{ID: clusterID, Name: clusterName},
		kubeconfigPath:      "/path",
		kubeconfigContext:   "ctx",
		client:              client,
		apiextensionsClient: apiextensionsClient,
	})
	return fixture
}

func TestQueryPermissions_EmptyBatch(t *testing.T) {
	gateway := newResourceGatewayFixture().gateway
	resp, err := gateway.QueryPermissions(nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(resp.Results) != 0 {
		t.Errorf("expected 0 results, got %d", len(resp.Results))
	}
}

func TestQueryPermissions_FetchesNamespaceSSRRsConcurrently(t *testing.T) {
	const clusterID = "cluster-concurrent"
	const namespaceCount = 8
	client := cgofake.NewClientset()
	var active atomic.Int32
	var maxActive atomic.Int32

	fetchRules := func(context.Context, string) (*authorizationv1.SubjectRulesReviewStatus, error) {
		current := active.Add(1)
		defer active.Add(-1)
		for {
			max := maxActive.Load()
			if current <= max || maxActive.CompareAndSwap(max, current) {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)

		return &authorizationv1.SubjectRulesReviewStatus{
			ResourceRules: []authorizationv1.ResourceRule{
				{
					Verbs:     []string{"list"},
					APIGroups: []string{""},
					Resources: []string{"pods"},
				},
			},
		}, nil
	}

	gateway := newPermissionResourceFixture(clusterID, "Concurrent", client, nil).gateway
	gateway.refreshProjection.sessions.seedRules(map[string]clusterRules{
		clusterID: {client: client, cache: capabilities.NewSSRRCache(clusterID, time.Minute, 0, fetchRules, nil)},
	})

	queries := make([]capabilities.PermissionQuery, 0, namespaceCount)
	for i := range namespaceCount {
		queries = append(queries, capabilities.PermissionQuery{
			ID:           "pod-list",
			ClusterId:    clusterID,
			Group:        "",
			Version:      "v1",
			ResourceKind: "Pod",
			Verb:         "list",
			Namespace:    fmt.Sprintf("ns-%d", i),
		})
	}

	resp, err := gateway.QueryPermissions(queries)
	if err != nil {
		t.Fatalf("QueryPermissions returned error: %v", err)
	}
	for _, result := range resp.Results {
		if !result.Allowed || result.Source != "ssrr" {
			t.Fatalf("expected allowed SSRR result, got %+v", result)
		}
	}
	if maxActive.Load() < 2 {
		t.Fatalf("expected concurrent SSRR fetches, max active fetches was %d", maxActive.Load())
	}
}

func TestQueryPermissions_UsesConfiguredSSRRFetchConcurrency(t *testing.T) {
	const clusterID = "cluster-serial-ssrr"
	const namespaceCount = 4
	client := cgofake.NewClientset()
	var active atomic.Int32
	var maxActive atomic.Int32

	fetchRules := func(context.Context, string) (*authorizationv1.SubjectRulesReviewStatus, error) {
		current := active.Add(1)
		defer active.Add(-1)
		for {
			max := maxActive.Load()
			if current <= max || maxActive.CompareAndSwap(max, current) {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)

		return &authorizationv1.SubjectRulesReviewStatus{
			ResourceRules: []authorizationv1.ResourceRule{
				{
					Verbs:     []string{"list"},
					APIGroups: []string{""},
					Resources: []string{"pods"},
				},
			},
		}, nil
	}

	gateway := newPermissionResourceFixture(clusterID, "Serial", client, nil).gateway
	gateway.permissionFetchPolicy.SetPermissionFetchConcurrency(1)
	gateway.refreshProjection.sessions.seedRules(map[string]clusterRules{
		clusterID: {client: client, cache: capabilities.NewSSRRCache(clusterID, time.Minute, 0, fetchRules, nil)},
	})

	queries := make([]capabilities.PermissionQuery, 0, namespaceCount)
	for i := range namespaceCount {
		queries = append(queries, capabilities.PermissionQuery{
			ID:           fmt.Sprintf("pod-list-%d", i),
			ClusterId:    clusterID,
			Group:        "",
			Version:      "v1",
			ResourceKind: "Pod",
			Verb:         "list",
			Namespace:    fmt.Sprintf("ns-%d", i),
		})
	}

	resp, err := gateway.QueryPermissions(queries)
	if err != nil {
		t.Fatalf("QueryPermissions returned error: %v", err)
	}
	if len(resp.Results) != namespaceCount {
		t.Fatalf("expected %d results, got %d", namespaceCount, len(resp.Results))
	}
	if maxActive.Load() != 1 {
		t.Fatalf("expected SSRR fetch concurrency cap of 1, max active fetches was %d", maxActive.Load())
	}
}

// Another login, or edited credentials, give the cluster new clients. What the account
// before was denied says nothing about this one.
func TestQueryPermissions_AsksAgainWithNewClients(t *testing.T) {
	const clusterID = "cluster-edited"
	clientFor := func(verbs ...string) *clusterClients {
		client := cgofake.NewClientset()
		client.Fake.PrependReactor("create", "selfsubjectrulesreviews", func(action cgotesting.Action) (bool, runtime.Object, error) {
			review := action.(cgotesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectRulesReview)
			review.Status = authorizationv1.SubjectRulesReviewStatus{ResourceRules: []authorizationv1.ResourceRule{
				{Verbs: verbs, APIGroups: []string{""}, Resources: []string{"pods"}},
			}}
			return true, review, nil
		})
		return &clusterClients{meta: ClusterMeta{ID: clusterID, Name: "Edited"}, kubeconfigPath: "/path", kubeconfigContext: "ctx", client: client}
	}
	fixture := newResourceGatewayFixture()
	canDelete := func() bool {
		response, err := fixture.gateway.QueryPermissions([]capabilities.PermissionQuery{{
			ID: "delete", ClusterId: clusterID, Version: "v1", ResourceKind: "Pod", Verb: "delete", Namespace: "default",
		}})
		require.NoError(t, err)
		return response.Results[0].Allowed
	}
	fixture.setCluster(clusterID, clientFor("list"))
	require.False(t, canDelete())

	fixture.setCluster(clusterID, clientFor("list", "delete"))

	require.True(t, canDelete())
}

func TestQueryPermissions_ValidationErrors(t *testing.T) {
	gateway := newResourceGatewayFixture().gateway

	checks := []capabilities.PermissionQuery{
		{ID: "", Verb: "list", ResourceKind: "Pod", ClusterId: "c1"},
		{ID: "1", Verb: "", ResourceKind: "Pod", ClusterId: "c1"},
		{ID: "2", Verb: "list", ResourceKind: "", ClusterId: "c1"},
		{ID: "3", Verb: "list", ResourceKind: "Pod", ClusterId: ""},
	}

	resp, err := gateway.QueryPermissions(checks)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(resp.Results) != 4 {
		t.Fatalf("expected 4 results, got %d", len(resp.Results))
	}

	for i, r := range resp.Results {
		if r.Source != "error" {
			t.Errorf("result[%d]: expected source 'error', got %q", i, r.Source)
		}
		if r.Error == "" {
			t.Errorf("result[%d]: expected non-empty error", i)
		}
	}
}

func TestQueryPermissions_BuiltinPodBypassesDiscovery(t *testing.T) {
	const clusterID = "cluster-pods"
	client := cgofake.NewClientset()
	client.Fake.PrependReactor("create", "selfsubjectrulesreviews", func(action cgotesting.Action) (bool, runtime.Object, error) {
		createAction := action.(cgotesting.CreateAction)
		review := createAction.GetObject().(*authorizationv1.SelfSubjectRulesReview)
		review.Status = authorizationv1.SubjectRulesReviewStatus{
			ResourceRules: []authorizationv1.ResourceRule{
				{
					Verbs:     []string{"list", "delete", "get", "create"},
					APIGroups: []string{""},
					Resources: []string{"pods", "pods/log", "pods/portforward"},
				},
			},
		}
		return true, review, nil
	})

	gateway := newPermissionResourceFixture(clusterID, "Pods", client, nil).gateway

	queries := []capabilities.PermissionQuery{
		{ID: "pod-list", ClusterId: clusterID, Group: "", Version: "v1", ResourceKind: "Pod", Verb: "list", Namespace: "default"},
		{ID: "pod-delete", ClusterId: clusterID, Group: "", Version: "v1", ResourceKind: "Pod", Verb: "delete", Namespace: "default"},
		{ID: "pod-log", ClusterId: clusterID, Group: "", Version: "v1", ResourceKind: "Pod", Verb: "get", Namespace: "default", Subresource: "log"},
		{ID: "pod-portforward", ClusterId: clusterID, Group: "", Version: "v1", ResourceKind: "Pod", Verb: "create", Namespace: "default", Subresource: "portforward"},
	}

	resp, err := gateway.QueryPermissions(queries)
	if err != nil {
		t.Fatalf("QueryPermissions returned error: %v", err)
	}
	if len(resp.Results) != len(queries) {
		t.Fatalf("expected %d results, got %d", len(queries), len(resp.Results))
	}
	for _, result := range resp.Results {
		if result.Source == "error" {
			t.Fatalf("builtin pod query %q unexpectedly hit discovery/error path: %s", result.ID, result.Error)
		}
		if !result.Allowed {
			t.Fatalf("builtin pod query %q expected allowed, got source=%s reason=%s", result.ID, result.Source, result.Reason)
		}
	}
}

func TestQueryPermissions_NamespacedResourceWithoutNamespaceUsesSSAR(t *testing.T) {
	const clusterID = "cluster-drain"
	client := cgofake.NewClientset()
	client.Fake.PrependReactor("create", "selfsubjectrulesreviews", func(action cgotesting.Action) (bool, runtime.Object, error) {
		t.Fatalf("expected cluster-wide pod drain permission to use SSAR, got SSRR action %#v", action)
		return true, nil, nil
	})
	client.Fake.PrependReactor("create", "selfsubjectaccessreviews", func(action cgotesting.Action) (bool, runtime.Object, error) {
		review := action.(cgotesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
		attrs := review.Spec.ResourceAttributes
		if attrs == nil {
			t.Fatalf("expected resource attributes")
		}
		if attrs.Namespace != "" || attrs.Group != "" || attrs.Resource != "pods" || attrs.Subresource != "eviction" || attrs.Verb != "create" {
			t.Fatalf("unexpected SSAR attrs: %#v", attrs)
		}
		review.Status.Allowed = true
		return true, review, nil
	})

	gateway := newPermissionResourceFixture(clusterID, "Drain", client, nil).gateway

	resp, err := gateway.QueryPermissions([]capabilities.PermissionQuery{{
		ID:           "drain-pods",
		ClusterId:    clusterID,
		Group:        "",
		Version:      "v1",
		ResourceKind: "Pod",
		Verb:         "create",
		Subresource:  "eviction",
	}})
	if err != nil {
		t.Fatalf("QueryPermissions returned error: %v", err)
	}
	if len(resp.Results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(resp.Results))
	}
	result := resp.Results[0]
	if !result.Allowed || result.Source != "ssar" || result.Error != "" {
		t.Fatalf("expected allowed SSAR result, got %+v", result)
	}
}

func TestQueryPermissions_CachesCRDResolutionWithinBatch(t *testing.T) {
	const clusterID = "cluster-crd"
	client := cgofake.NewClientset()
	client.Fake.PrependReactor("create", "selfsubjectrulesreviews", func(action cgotesting.Action) (bool, runtime.Object, error) {
		createAction := action.(cgotesting.CreateAction)
		review := createAction.GetObject().(*authorizationv1.SelfSubjectRulesReview)
		review.Status = authorizationv1.SubjectRulesReviewStatus{
			ResourceRules: []authorizationv1.ResourceRule{
				{
					Verbs:     []string{"get", "delete"},
					APIGroups: []string{"example.com"},
					Resources: []string{"widgets"},
				},
			},
		}
		return true, review, nil
	})

	crd := &apiextensionsv1.CustomResourceDefinition{
		ObjectMeta: metav1.ObjectMeta{Name: "widgets.example.com"},
		Spec: apiextensionsv1.CustomResourceDefinitionSpec{
			Group: "example.com",
			Names: apiextensionsv1.CustomResourceDefinitionNames{
				Plural: "widgets",
				Kind:   "Widget",
			},
			Scope: apiextensionsv1.NamespaceScoped,
			Versions: []apiextensionsv1.CustomResourceDefinitionVersion{
				{Name: "v1", Served: true, Storage: true},
			},
		},
	}
	apiextClient := apiextensionsfake.NewSimpleClientset(crd)
	crdListCalls := 0
	apiextClient.Fake.PrependReactor("list", "customresourcedefinitions", func(action cgotesting.Action) (bool, runtime.Object, error) {
		crdListCalls++
		return false, nil, nil
	})

	gateway := newPermissionResourceFixture(clusterID, "CRD", client, apiextClient).gateway

	queries := []capabilities.PermissionQuery{
		{ID: "widget-get", ClusterId: clusterID, Group: "example.com", Version: "v1", ResourceKind: "Widget", Verb: "get", Namespace: "default"},
		{ID: "widget-delete", ClusterId: clusterID, Group: "example.com", Version: "v1", ResourceKind: "Widget", Verb: "delete", Namespace: "default"},
	}

	resp, err := gateway.QueryPermissions(queries)
	if err != nil {
		t.Fatalf("QueryPermissions returned error: %v", err)
	}
	if crdListCalls != 1 {
		t.Fatalf("expected CRD resolution to list CRDs once, got %d calls", crdListCalls)
	}
	for _, result := range resp.Results {
		if result.Source == "error" {
			t.Fatalf("CRD query %q unexpectedly errored: %s", result.ID, result.Error)
		}
		if !result.Allowed {
			t.Fatalf("CRD query %q expected allowed, got source=%s reason=%s", result.ID, result.Source, result.Reason)
		}
	}
}

// A Helm release is not an API object: the app's Helm storage driver keeps its
// revisions as Secrets in the release namespace, so release actions are gated
// by Secret access there. Results keep the query's release identity, which
// the frontend's permission keys are built from.
func TestQueryPermissions_HelmReleaseChecksItsSecretStorage(t *testing.T) {
	const clusterID = "cluster-helm"
	client := cgofake.NewClientset()
	client.Fake.PrependReactor("create", "selfsubjectrulesreviews", func(action cgotesting.Action) (bool, runtime.Object, error) {
		review := action.(cgotesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectRulesReview)
		review.Status = authorizationv1.SubjectRulesReviewStatus{
			ResourceRules: []authorizationv1.ResourceRule{
				{Verbs: []string{"update"}, APIGroups: []string{""}, Resources: []string{"secrets"}},
			},
		}
		return true, review, nil
	})
	gateway := newPermissionResourceFixture(clusterID, "Helm", client, apiextensionsfake.NewSimpleClientset()).gateway
	release := capabilities.PermissionQuery{ClusterId: clusterID, Group: "helm.sh", Version: "v3", ResourceKind: "HelmRelease", Namespace: "shop", Name: "web"}
	update, remove := release, release
	update.ID, update.Verb = "rollback", "update"
	remove.ID, remove.Verb = "delete", "delete"

	resp, err := gateway.QueryPermissions([]capabilities.PermissionQuery{update, remove})
	if err != nil {
		t.Fatalf("QueryPermissions returned error: %v", err)
	}

	byID := map[string]capabilities.PermissionResult{}
	for _, result := range resp.Results {
		byID[result.ID] = result
	}
	allowed := byID["rollback"]
	if !allowed.Allowed || allowed.Source != "ssrr" {
		t.Fatalf("expected Secret update rule to allow the release update, got %+v", allowed)
	}
	if allowed.Group != "helm.sh" || allowed.Version != "v3" || allowed.ResourceKind != "HelmRelease" || allowed.Name != "web" {
		t.Fatalf("expected the result to keep the release identity, got %+v", allowed)
	}
	if denied := byID["delete"]; denied.Allowed || denied.Source != "denied" {
		t.Fatalf("expected no Secret delete rule to deny the release delete, got %+v", denied)
	}
}
