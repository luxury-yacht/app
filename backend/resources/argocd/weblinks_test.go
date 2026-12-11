package argocd

import (
	"context"
	"testing"

	"github.com/luxury-yacht/app/backend/objectaction"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"
)

// argoSettings is Argo CD's settings ConfigMap with its external web address.
func argoSettings(namespace, url string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": "argocd-cm", "namespace": namespace},
		"data":     map[string]any{"url": url},
	}}
}

// An Application opens at the address Argo CD serves its UI under, on the page
// Argo's own UI links it to (applications/<namespace>/<name>).
func TestApplicationsOpenAtArgoCDsWebAddress(t *testing.T) {
	for _, test := range []struct {
		name     string
		settings *unstructured.Unstructured
		status   string
		want     string
	}{
		{"web address", argoSettings("team-a", "https://argo.example.com"), `{}`, "https://argo.example.com/applications/team-a/shop"},
		{"served under a path", argoSettings("team-a", "https://example.com/argocd/"), `{}`, "https://example.com/argocd/applications/team-a/shop"},
		// Apps in any namespace: the settings live in Argo CD's control-plane namespace.
		{"control-plane namespace", argoSettings("argocd", "http://argo.internal"), `{"controllerNamespace":"argocd"}`, "http://argo.internal/applications/team-a/shop"},
	} {
		t.Run(test.name, func(t *testing.T) {
			resolver := NewResolver("cluster-a", dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), test.settings))

			links := resolver.WebLinks(context.Background(), resource("Application", `{}`, test.status))

			require.Equal(t, []objectaction.FamilyWebLink{{ID: "argocd-open", URL: test.want}}, links)
		})
	}
}

// Without a usable web address the link is still offered, disabled with the
// reason, so a restricted or unconfigured install degrades visibly.
func TestApplicationsExplainWhyArgoCDCannotBeOpened(t *testing.T) {
	forbidden := func(client *dynamicfake.FakeDynamicClient) {
		client.PrependReactor("get", "configmaps", func(ktesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "argocd-cm", nil)
		})
	}
	for _, test := range []struct {
		name    string
		objects []runtime.Object
		react   func(*dynamicfake.FakeDynamicClient)
	}{
		{"address unset", []runtime.Object{argoSettings("team-a", "")}, nil},
		{"not a web address", []runtime.Object{argoSettings("team-a", "argo.example.com")}, nil},
		{"not http", []runtime.Object{argoSettings("team-a", "ftp://argo.example.com")}, nil},
		{"settings missing", nil, nil},
		{"settings forbidden", []runtime.Object{argoSettings("team-a", "https://argo.example.com")}, forbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), test.objects...)
			if test.react != nil {
				test.react(client)
			}

			links := NewResolver("cluster-a", client).WebLinks(context.Background(), resource("Application", `{}`, `{}`))

			require.Len(t, links, 1)
			require.Equal(t, "argocd-open", links[0].ID)
			require.Empty(t, links[0].URL)
			require.NotEmpty(t, links[0].DisabledReason)
		})
	}
}

// Only Applications have a page; a table of many Applications reads Argo CD's
// settings once per namespace.
func TestWebLinksReadArgoCDsSettingsOncePerNamespace(t *testing.T) {
	client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), argoSettings("team-a", "https://argo.example.com"))
	resolver := NewResolver("cluster-a", client)

	require.Empty(t, resolver.WebLinks(context.Background(), resource("AppProject", `{}`, `{}`)))
	require.Empty(t, resolver.WebLinks(context.Background(), resource("ApplicationSet", `{}`, `{}`)))
	require.Empty(t, client.Actions())

	shop := resource("Application", `{}`, `{}`)
	checkout := resource("Application", `{}`, `{}`)
	checkout.SetName("checkout")
	require.Equal(t, "https://argo.example.com/applications/team-a/shop", resolver.WebLinks(context.Background(), shop)[0].URL)
	require.Equal(t, "https://argo.example.com/applications/team-a/checkout", resolver.WebLinks(context.Background(), checkout)[0].URL)
	require.Len(t, client.Actions(), 1)
}
