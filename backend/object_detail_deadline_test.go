/*
 * backend/object_detail_deadline_test.go
 *
 * The object panel's Details tab waits for the optional reads that fill it in
 * (what manages the object, Argo CD's settings and cluster registrations)
 * before it shows the object, so those reads must end together. These use a
 * real client against a stub server, because the fake clients never see a
 * request's context.
 */

package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/resources/argocd"
	"github.com/luxury-yacht/app/backend/resources/common"
	"github.com/luxury-yacht/app/backend/resources/flux"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Confirming an Argo CD Application reads the Application, then its Argo CD
// installation's settings and cluster registrations. One deadline covers them
// all: a slow Application read leaves less time for the later reads instead of
// each starting its own, which held the Details tab for one timeout per read.
func TestManagerLookupHoldsTheDetailsTabForOneDeadline(t *testing.T) {
	application := argoCDApplicationInArgoNamespace()
	// Named destinations make the lookup read Argo CD's cluster registrations too.
	inCluster := map[string]any{"name": "in-cluster"}
	application.Object["spec"] = map[string]any{"destination": inCluster}
	application.Object["status"].(map[string]any)["sync"] = map[string]any{"comparedTo": map[string]any{"destination": inCluster}}
	const slowRead = 500 * time.Millisecond
	app, sent := stubbedClusterServing(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/applications/shop"):
			select {
			case <-time.After(slowRead):
			case <-r.Context().Done():
				return
			}
			_ = json.NewEncoder(w).Encode(application.Object)
		case strings.HasSuffix(r.URL.Path, "/configmaps/argocd-cm"):
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"argocd-cm","namespace":"argocd"},"data":{"installationID":"hub"}}`)
		default:
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"List","items":[]}`)
		}
	}))
	publishTestCatalog(t, app.gateway, uidGuardCluster, []*metav1.APIResourceList{{
		GroupVersion: "argoproj.io/v1alpha1",
		APIResources: []metav1.APIResource{{Name: "applications", Kind: "Application", Namespaced: true, Verbs: []string{"list", "watch", "get"}}},
	}}, application)
	deps, ok := app.resourceDependenciesForClusterID(uidGuardCluster)
	require.True(t, ok)
	deployed := &unstructured.Unstructured{}
	deployed.SetGroupVersionKind(ackDBInstanceGVK)
	deployed.SetNamespace("default")
	deployed.SetName("my-db")
	deployed.SetAnnotations(map[string]string{
		"argocd.argoproj.io/tracking-id":     "shop:rds.services.k8s.aws/DBInstance:default/my-db",
		"argocd.argoproj.io/installation-id": "hub",
	})

	start := time.Now()
	managers := objectManagedBy(context.Background(), deps, app.gateway.objectCatalogServiceForCluster(uidGuardCluster), deployed)

	require.Len(t, managers, 1)
	require.NotNil(t, managers[0].Object.Ref, "every read finished in time, so the Application is confirmed")
	requests := sent.snapshot()
	require.Len(t, requests, 3, "the Application, the installation's settings and its cluster registrations")
	for _, request := range requests {
		require.True(t, request.hasDeadline, request.path)
		require.LessOrEqual(t, request.deadline.Sub(start), config.ObjectDetailsOptionalReadsTimeout+100*time.Millisecond,
			"%s must end within the one lookup deadline", request.path)
	}
}

// An Application's own Details resolve its destination through Argo CD's
// cluster registrations and its web links through Argo CD's settings. Those
// reads share one deadline too, so a slow registrations read cannot hold the
// Details tab for a second full timeout.
func TestApplicationDetailsHoldTheDetailsTabForOneDeadline(t *testing.T) {
	application := argoCDApplicationInArgoNamespace()
	const slowRead = 600 * time.Millisecond
	app, sent := stubbedClusterServing(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "selfsubjectaccessreviews"):
			fmt.Fprint(w, `{"status":{"allowed":true}}`)
		case strings.HasSuffix(r.URL.Path, "/applications/shop"):
			_ = json.NewEncoder(w).Encode(application.Object)
		case strings.HasSuffix(r.URL.Path, "/secrets"):
			select {
			case <-time.After(slowRead):
			case <-r.Context().Done():
				return
			}
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"SecretList","items":[]}`)
		case strings.HasSuffix(r.URL.Path, "/configmaps/argocd-cm"):
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"argocd-cm","namespace":"argocd"},"data":{"url":"https://argocd.example.com"}}`)
		default:
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"List","items":[]}`)
		}
	}))
	app.resolvers[uidGuardCluster] = &testCachePermissionResolver{ok: true, result: common.ResolvedResource{
		Group: "argoproj.io", Version: "v1alpha1", Kind: "Application", Resource: "applications", Namespaced: true,
	}}
	publishTestCatalog(t, app.gateway, uidGuardCluster, []*metav1.APIResourceList{{
		GroupVersion: "argoproj.io/v1alpha1",
		APIResources: []metav1.APIResource{{Name: "applications", Kind: "Application", Namespaced: true, Verbs: []string{"list", "watch", "get"}}},
	}}, application)
	ctx := snapshot.WithClusterMeta(context.Background(), snapshot.ClusterMeta{ClusterID: uidGuardCluster, ClusterName: "ctx"})

	start := time.Now()
	_, err := app.gateway.objectDetailProvider().FetchObjectDetails(ctx, application.GroupVersionKind(), "argocd", "shop")

	require.NoError(t, err)
	var optional []sentRequest
	for _, request := range sent.snapshot() {
		if strings.HasSuffix(request.path, "/secrets") || strings.HasSuffix(request.path, "/configmaps/argocd-cm") {
			optional = append(optional, request)
		}
	}
	require.Len(t, optional, 2, "the cluster registrations and the installation's settings")
	for _, request := range optional {
		require.True(t, request.hasDeadline, request.path)
		require.LessOrEqual(t, request.deadline.Sub(start), config.ObjectDetailsOptionalReadsTimeout+200*time.Millisecond,
			"%s must end within the one deadline for the Details tab's optional reads", request.path)
	}
}

// An object can carry both an Argo CD tracking marker and Flux owner labels.
// The two lookups run side by side under the one deadline, so an Argo CD read
// that uses all of it still leaves the Flux read time to confirm its owner.
func TestASlowArgoCDLookupLeavesTheFluxLookupItsDeadline(t *testing.T) {
	application := argoCDApplicationInArgoNamespace()
	kustomization := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "kustomize.toolkit.fluxcd.io/v1", "kind": "Kustomization",
		"metadata": map[string]any{"name": "apps", "namespace": "flux-system", "generation": int64(2)},
		"status": map[string]any{"observedGeneration": int64(2), "inventory": map[string]any{"entries": []any{
			map[string]any{"id": "default_my-db_rds.services.k8s.aws_DBInstance", "v": "v1alpha1"},
		}}},
	}}
	app, _ := stubbedClusterServing(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/applications/shop"):
			<-r.Context().Done() // Argo CD never answers within the deadline.
		case strings.HasSuffix(r.URL.Path, "/kustomizations/apps"):
			_ = json.NewEncoder(w).Encode(kustomization.Object)
		default:
			fmt.Fprint(w, `{"apiVersion":"v1","kind":"List","items":[]}`)
		}
	}))
	publishTestCatalog(t, app.gateway, uidGuardCluster, []*metav1.APIResourceList{
		{GroupVersion: "argoproj.io/v1alpha1", APIResources: []metav1.APIResource{{Name: "applications", Kind: "Application", Namespaced: true, Verbs: []string{"list", "watch", "get"}}}},
		{GroupVersion: "kustomize.toolkit.fluxcd.io/v1", APIResources: []metav1.APIResource{{Name: "kustomizations", Kind: "Kustomization", Namespaced: true, Verbs: []string{"list", "watch", "get"}}}},
	}, application, kustomization)
	deps, ok := app.resourceDependenciesForClusterID(uidGuardCluster)
	require.True(t, ok)
	deployed := &unstructured.Unstructured{}
	deployed.SetGroupVersionKind(ackDBInstanceGVK)
	deployed.SetNamespace("default")
	deployed.SetName("my-db")
	deployed.SetAnnotations(map[string]string{"argocd.argoproj.io/tracking-id": "shop:rds.services.k8s.aws/DBInstance:default/my-db"})
	deployed.SetLabels(map[string]string{"kustomize.toolkit.fluxcd.io/name": "apps", "kustomize.toolkit.fluxcd.io/namespace": "flux-system"})

	managers := objectManagedBy(context.Background(), deps, app.gateway.objectCatalogServiceForCluster(uidGuardCluster), deployed)

	confirmed := map[string]bool{}
	for _, manager := range managers {
		confirmed[manager.Manager] = manager.Object.Ref != nil
	}
	require.Equal(t, map[string]bool{argocd.ManagerName: false, flux.ManagerName: true}, confirmed,
		"the Application never answered, so it stays plain text; the Kustomization answered in time")
	require.Equal(t, argocd.ManagerName, managers[0].Manager, "Argo CD stays listed first")
}
