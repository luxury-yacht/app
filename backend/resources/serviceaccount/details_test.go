/*
 * backend/resources/serviceaccount/details_test.go
 *
 * Tests for the ServiceAccount detail service (co-located with the kind).
 */

package serviceaccount

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/resources/common"
	restypes "github.com/luxury-yacht/app/backend/resources/types"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	cgotesting "k8s.io/client-go/testing"
)

func newService(client kubernetes.Interface) *Service {
	return NewService(common.Dependencies{
		Logger:           applog.Noop,
		KubernetesClient: client,
		ClusterID:        "cluster-a",
	})
}

func requireRef(t *testing.T, refs []restypes.ObjectRef, index int, kind, namespace, name string) {
	t.Helper()
	require.Greater(t, len(refs), index)
	ref := refs[index]
	require.Equal(t, "cluster-a", ref.ClusterID)
	require.Equal(t, kind, ref.Kind)
	require.Equal(t, namespace, ref.Namespace)
	require.Equal(t, name, ref.Name)
}

func TestManagerServiceAccountAggregatesRelations(t *testing.T) {
	sa := &corev1.ServiceAccount{
		ObjectMeta:       metav1.ObjectMeta{Name: "builder", Namespace: "team-a"},
		Secrets:          []corev1.ObjectReference{{Name: "builder-token"}},
		ImagePullSecrets: []corev1.LocalObjectReference{{Name: "registry-creds"}},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "builder-pod", Namespace: "team-a"},
		Spec:       corev1.PodSpec{ServiceAccountName: "builder"},
	}

	client := fake.NewClientset(sa, pod)
	manager := newService(client)
	details, err := manager.ServiceAccount(context.Background(), "team-a", "builder")
	require.NoError(t, err)
	require.NotNil(t, details)
	require.Len(t, details.UsedByPods, 1)
	requireRef(t, details.UsedByPods, 0, "Pod", "team-a", "builder-pod")
	require.Len(t, details.Secrets, 1)
	requireRef(t, details.Secrets, 0, "Secret", "team-a", "builder-token")
	require.Len(t, details.ImagePullSecrets, 1)
	requireRef(t, details.ImagePullSecrets, 0, "Secret", "team-a", "registry-creds")
	require.True(t, strings.Contains(details.Details, "Used by 1 pod"))

	// The bindings come from ingest with the Permissions section, so a Details
	// poll never LISTs RoleBindings or ClusterRoleBindings.
	var reads []string
	for _, action := range client.Actions() {
		reads = append(reads, action.GetVerb()+" "+action.GetResource().Resource)
	}
	require.Equal(t, []string{"get serviceaccounts", "list pods"}, reads)
}

func TestServiceAccountGetError(t *testing.T) {
	client := fake.NewClientset()
	client.PrependReactor("get", "serviceaccounts", func(cgotesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("sa-get")
	})

	manager := newService(client)
	if _, err := manager.ServiceAccount(context.Background(), "default", "sa"); err == nil {
		t.Fatalf("expected serviceaccount get error")
	}
}
