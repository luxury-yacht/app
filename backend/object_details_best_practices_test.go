package backend

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"

	"github.com/luxury-yacht/app/backend/bestpractices"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
)

// Details check the live object with the function intake uses, from the
// header's single read: a kind the Best Practices view checks carries its
// result and UID, and other kinds carry none.
func TestObjectHeaderMetadataChecksBestPracticesOnTheLiveObject(t *testing.T) {
	client := fake.NewClientset()
	client.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{
		{GroupVersion: "apps/v1", APIResources: []metav1.APIResource{{Name: "deployments", Kind: "Deployment", Namespaced: true, Verbs: metav1.Verbs{"get", "list"}}}},
		{GroupVersion: "v1", APIResources: []metav1.APIResource{{Name: "configmaps", Kind: "ConfigMap", Namespaced: true, Verbs: metav1.Verbs{"get", "list"}}}},
	}
	deployment := &appsv1.Deployment{
		TypeMeta:   metav1.TypeMeta{APIVersion: "apps/v1", Kind: "Deployment"},
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "shop", UID: "web-uid", ResourceVersion: "1"},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			HostNetwork: true, Containers: []corev1.Container{{Name: "app", Image: "app:latest"}},
		}}},
	}
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(deployment)
	require.NoError(t, err)
	configMap := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": "settings", "namespace": "shop", "uid": "settings-uid", "resourceVersion": "1"},
	}}
	gateway := newObjectDetailResourceGateway(map[string]*clusterClients{"a": {
		meta: ClusterMeta{ID: "a", Name: "a"}, client: client, restConfig: &rest.Config{Host: "https://cluster-a"},
		dynamicClient: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), &unstructured.Unstructured{Object: content}, configMap),
	}})
	provider := gateway.objectDetailProvider().(snapshot.ObjectHeaderMetadataProvider)
	ctx := snapshot.WithClusterMeta(context.Background(), snapshot.ClusterMeta{ClusterID: "a"})

	meta, err := provider.FetchObjectHeaderMetadata(ctx, appsv1.SchemeGroupVersion.WithKind("Deployment"), "shop", "web")
	require.NoError(t, err)
	want, checked := bestpractices.CheckObject(deployment)
	require.True(t, checked)
	require.NotEmpty(t, want.Failures)
	require.Equal(t, &snapshot.ObjectBestPracticesCheck{UID: "web-uid", Result: want}, meta.BestPractices)

	meta, err = provider.FetchObjectHeaderMetadata(ctx, corev1.SchemeGroupVersion.WithKind("ConfigMap"), "shop", "settings")
	require.NoError(t, err)
	require.Nil(t, meta.BestPractices)
}
