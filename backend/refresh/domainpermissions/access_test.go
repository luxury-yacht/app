package domainpermissions

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/stretchr/testify/require"
)

func TestRuntimeAccessAllowsUnknownDomain(t *testing.T) {
	access := NewRuntimeAccess()
	require.False(t, access.IsEmpty())
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(ctx context.Context, group, resource, verb, _ string) (bool, error) {
		t.Fatalf("unexpected permission review for unknown domain")
		return false, nil
	})

	decision, err := access.Check(context.Background(), "unknown", checker)
	require.NoError(t, err)
	require.True(t, decision.Allowed)
	require.Empty(t, decision.DeniedReason)
}

func TestRuntimeAccessZeroValueIsEmpty(t *testing.T) {
	var access RuntimeAccess
	require.True(t, access.IsEmpty())
}

func TestRuntimeAccessDeniedReason(t *testing.T) {
	access := NewRuntimeAccess()

	reason, ok := access.DeniedReason("namespace-config")
	require.True(t, ok)
	require.Equal(t, "core/configmaps,secrets", reason)

	_, ok = access.DeniedReason("unknown")
	require.False(t, ok)
}

func TestRuntimeAccessRequiresAllPolicyRequirements(t *testing.T) {
	access := NewRuntimeAccess()
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(ctx context.Context, group, resource, verb, _ string) (bool, error) {
		return !(group == "" && resource == "namespaces" && verb == "list"), nil
	})

	decision, err := access.Check(context.Background(), "namespaces", checker)
	require.NoError(t, err)
	require.False(t, decision.Allowed)
	require.Equal(t, "core/namespaces", decision.DeniedReason)
}

func TestRuntimeAccessAllowsAnyPolicyRequirement(t *testing.T) {
	access := NewRuntimeAccess()
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(ctx context.Context, group, resource, verb, _ string) (bool, error) {
		return resource == "secrets" && (verb == "list" || verb == "watch"), nil
	})

	decision, err := access.Check(context.Background(), "namespace-config", checker)
	require.NoError(t, err)
	require.True(t, decision.Allowed)
}

func TestMaintainedTablesCannotServeRetainedRowsWithOnlyListAccess(t *testing.T) {
	access := NewRuntimeAccess()
	checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, _, verb, _ string) (bool, error) {
		return verb == "list", nil
	})
	for _, name := range []string{
		"namespace-config", "namespace-storage", "namespace-autoscaling", "namespace-quotas", "namespace-rbac",
		"namespace-helm", "cluster-storage", "cluster-config", "cluster-rbac",
	} {
		decision, err := access.Check(t.Context(), name, checker)
		require.NoError(t, err)
		require.False(t, decision.Allowed, name)
	}
}

func TestRuntimeAccessDeniesAnyPolicyWhenNoRequirementsAllowed(t *testing.T) {
	access := NewRuntimeAccess()
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(ctx context.Context, group, resource, verb, _ string) (bool, error) {
		return false, nil
	})

	decision, err := access.Check(context.Background(), "namespace-config", checker)
	require.NoError(t, err)
	require.False(t, decision.Allowed)
	require.Equal(t, "core/configmaps,secrets", decision.DeniedReason)
}

func TestRuntimeAccessKeepsOptionalAttentionSourcesWhenAllAreDenied(t *testing.T) {
	access := NewRuntimeAccess()
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(context.Context, string, string, string, string) (bool, error) {
		return false, nil
	})

	decision, err := access.Check(context.Background(), "cluster-attention", checker)
	require.NoError(t, err)
	require.True(t, decision.Allowed)
	require.NotEmpty(t, decision.AllowedResources)
	for _, allowed := range decision.AllowedResources {
		require.False(t, allowed)
	}
}

func TestAttentionKeepsReadableNamespacesWhenOneEndpointSliceReviewFails(t *testing.T) {
	const group, resource = "discovery.k8s.io", "endpointslices"
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(_ context.Context, _, r, _, ns string) (bool, error) {
		if ns == "prod" && r == resource {
			return false, context.DeadlineExceeded
		}
		return true, nil
	})
	checker.SetScope([]string{"dev", "prod"}, func(_, r string) bool { return r == resource })
	decision, err := NewRuntimeAccess().Check(t.Context(), "cluster-attention", checker)
	require.NoError(t, err)
	require.True(t, decision.Allowed)
	require.True(t, decision.AllowedResources.AllowsInNamespace(group, resource, "dev"))
	require.False(t, decision.AllowedResources.AllowsInNamespace(group, resource, "prod"))
	require.True(t, decision.AllowedResources.UnconfirmedInNamespace(group, resource, "prod"))
}

// The namespace-helm domain reads Helm releases from the Secrets ingest
// partitions, so under a namespace scope a per-namespace secrets grant
// registers it, exactly like namespace-config (docs/architecture/namespace-scope.md).
func TestRuntimeAccessHelmPolicyFollowsTheNamespaceScope(t *testing.T) {
	access := NewRuntimeAccess()
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(_ context.Context, _, _, _, namespace string) (bool, error) {
		// Allowed per-namespace, denied cluster-wide.
		return namespace != "", nil
	})
	checker.SetScope([]string{"prod"}, func(_, resource string) bool {
		return resource == "secrets" || resource == "configmaps"
	})

	for _, domainName := range []string{"namespace-helm", "namespace-config"} {
		decision, err := access.Check(context.Background(), domainName, checker)
		require.NoError(t, err)
		require.True(t, decision.Allowed, "%s must register on per-namespace grants", domainName)
	}
}

// The Nodes table joins each node's pods for its pod counts. Its policy checks
// pods on every request without requiring them: readable pods are reported
// allowed, and denied or unevaluable pods are reported not allowed while the
// Nodes view still loads.
func TestRuntimeAccessChecksNodePodsWithoutRequiringThem(t *testing.T) {
	access := NewRuntimeAccess()
	for _, tc := range []struct {
		name        string
		pods        func() (bool, error)
		wantPods    bool
		unconfirmed bool
	}{
		{name: "pods readable", pods: func() (bool, error) { return true, nil }, wantPods: true},
		{name: "pods denied", pods: func() (bool, error) { return false, nil }, wantPods: false},
		{name: "pods check failed", pods: func() (bool, error) { return false, errors.New("review failed") }, unconfirmed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checker := permissions.NewCheckerWithReview("cluster-a", 0, func(_ context.Context, _, resource, _, _ string) (bool, error) {
				if resource == "pods" {
					return tc.pods()
				}
				return true, nil
			})

			decision, err := access.Check(context.Background(), "nodes", checker)
			require.NoError(t, err)
			require.True(t, decision.Allowed)
			require.True(t, decision.AllowedResources.Allows("", "nodes"))
			require.Equal(t, tc.wantPods, decision.AllowedResources.Allows("", "pods"))
			require.Equal(t, tc.unconfirmed, decision.AllowedResources.UnconfirmedInNamespace("", "pods", ""))
		})
	}
}

func TestIdentitiesRequireCurrentClusterWideGrants(t *testing.T) {
	const group = "rbac.authorization.k8s.io"
	for _, elapsed := range []time.Duration{time.Minute + time.Nanosecond, time.Hour} {
		t.Run(elapsed.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				outage := false
				checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, resource, _, _ string) (bool, error) {
					if outage && resource == "clusterrolebindings" {
						return false, context.DeadlineExceeded
					}
					return true, nil
				})
				read := func() AllowedResources {
					decision, err := NewRuntimeAccess().Check(t.Context(), "cluster-identities", checker)
					require.NoError(t, err)
					require.True(t, decision.Allowed)
					return decision.AllowedResources
				}
				require.True(t, read().Allows(group, "clusterrolebindings"))
				time.Sleep(elapsed)
				outage = true
				during := read()
				require.True(t, during.Allows(group, "rolebindings"))
				require.False(t, during.Allows(group, "clusterrolebindings"))
				require.True(t, during.UnconfirmedInNamespace(group, "clusterrolebindings", ""))
				outage = false
				require.True(t, read().Allows(group, "clusterrolebindings"))
			})
		})
	}
}

func TestBestPracticesDoNotCombineListAndWatchAcrossNamespaces(t *testing.T) {
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(_ context.Context, _, resource, verb, ns string) (bool, error) {
		switch resource {
		case "pods":
			return ns == "dev" && verb == "list" || ns == "prod" && verb == "watch", nil
		case "services":
			return ns == "prod", nil
		default:
			return false, nil
		}
	})
	checker.SetScope([]string{"dev", "prod"}, func(_, resource string) bool { return resource != "namespaces" })
	decision, err := NewRuntimeAccess().Check(t.Context(), "cluster-best-practices", checker)
	require.NoError(t, err)
	require.True(t, decision.Allowed)
	allowed := decision.AllowedResources
	require.False(t, allowed.Allows("", "pods"))
	require.True(t, allowed.AllowsInNamespace("", "services", "prod"))
	for _, ns := range []string{"dev", "other", ""} {
		require.False(t, allowed.AllowsInNamespace("", "services", ns))
	}
}

func TestBestPracticesKeepOtherStoresWhenOneSourceCannotBeChecked(t *testing.T) {
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(_ context.Context, _, resource, _, _ string) (bool, error) {
		if resource == "services" {
			return false, context.DeadlineExceeded
		}
		return true, nil
	})
	checker.SetScope([]string{"dev", "prod"}, func(_, resource string) bool { return resource != "namespaces" })
	decision, err := NewRuntimeAccess().Check(t.Context(), "cluster-best-practices", checker)
	require.NoError(t, err)
	require.True(t, decision.Allowed)
	require.True(t, decision.AllowedResources.AllowsInNamespace("", "pods", "dev"))
	require.False(t, decision.AllowedResources.Allows("", "services"))
}

func TestBestPracticesAllUnconfirmedIsAnErrorInsteadOfADenial(t *testing.T) {
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(context.Context, string, string, string, string) (bool, error) {
		return false, context.DeadlineExceeded
	})
	_, err := NewRuntimeAccess().Check(t.Context(), "cluster-best-practices", checker)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestBestPracticesUnconfirmedPartitionPreventsFalseDomainDenial(t *testing.T) {
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(_ context.Context, _, resource, _, ns string) (bool, error) {
		if ns == "dev" && resource == "pods" {
			return false, context.DeadlineExceeded
		}
		return false, nil
	})
	checker.SetScope([]string{"dev", "prod"}, func(_, resource string) bool { return resource != "namespaces" })
	_, err := NewRuntimeAccess().Check(t.Context(), "cluster-best-practices", checker)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestRelationshipInputsRequireAGrantInTheSameNamespace(t *testing.T) {
	for _, tt := range []struct{ domain, primary, group, related string }{
		{"pods", "pods", "batch", "jobs"},
		{"pods", "pods", "apps", "replicasets"},
		{"namespace-network", "services", "discovery.k8s.io", "endpointslices"},
		{"cluster-attention", "services", "discovery.k8s.io", "endpointslices"},
		{"namespace-workloads", "deployments", "autoscaling", "horizontalpodautoscalers"},
	} {
		t.Run(tt.domain+"/"+tt.related, func(t *testing.T) {
			checker := permissions.NewCheckerWithReview("cluster-a", 0, func(_ context.Context, _, resource, verb, ns string) (bool, error) {
				return resource == tt.primary || resource == tt.related && (ns == "dev" || verb == "list"), nil
			})
			checker.SetScope([]string{"dev", "prod"}, func(_, _ string) bool { return true })
			access, err := NewRuntimeAccess().Check(t.Context(), tt.domain, checker)
			require.NoError(t, err)
			require.True(t, access.Allowed)
			require.True(t, access.AllowedResources.AllowsInNamespace(tt.group, tt.related, "dev"))
			require.False(t, access.AllowedResources.AllowsInNamespace(tt.group, tt.related, "prod"))
		})
	}
}

func TestPodGrantReviewFailureOnlyWithholdsTheUnconfirmedNamespace(t *testing.T) {
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(_ context.Context, _, resource, _, ns string) (bool, error) {
		if resource == "pods" && ns == "prod" {
			return false, context.DeadlineExceeded
		}
		return true, nil
	})
	checker.SetScope([]string{"dev", "prod"}, func(_, _ string) bool { return true })
	decision, err := NewRuntimeAccess().Check(t.Context(), "pods", checker)
	require.NoError(t, err)
	require.True(t, decision.Allowed)
	require.True(t, decision.AllowedResources.AllowsInNamespace("", "pods", "dev"))
	require.False(t, decision.AllowedResources.AllowsInNamespace("", "pods", "prod"))
	require.True(t, decision.AllowedResources.UnconfirmedInNamespace("", "pods", "prod"))
}

func TestAutoscalerAccessAloneDoesNotOpenTheWorkloadsTable(t *testing.T) {
	checker := permissions.NewCheckerWithReview("cluster-a", 0, func(_ context.Context, _, resource, _, _ string) (bool, error) {
		return resource == "horizontalpodautoscalers", nil
	})
	decision, err := NewRuntimeAccess().Check(t.Context(), "namespace-workloads", checker)
	require.NoError(t, err)
	require.False(t, decision.Allowed)
}

func TestClusterWideListGrantAdmitsDirectReadsButNotRetainedRows(t *testing.T) {
	access := NewRuntimeAccess()
	checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, _, verb, _ string) (bool, error) {
		return verb == "list", nil
	})
	for _, domain := range []string{"cluster-overview", "nodes"} {
		direct, err := access.CheckDirectList(t.Context(), domain, checker)
		require.NoError(t, err)
		require.True(t, direct.Allowed)
		require.True(t, direct.AllowedResources.Allows("", "pods"))
		retained, err := access.Check(t.Context(), domain, checker)
		require.NoError(t, err)
		require.False(t, retained.Allowed)
	}
}

func TestDirectListCacheSeparatesTheReadableNamespacesWithoutRequiringWatch(t *testing.T) {
	access := NewRuntimeAccess()
	read := func(permitted string) AllowedResources {
		checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(_ context.Context, _, resource, verb, ns string) (bool, error) {
			return resource == "pods" && verb == "list" && ns == permitted, nil
		})
		checker.SetScope([]string{"east", "west"}, func(_, resource string) bool { return resource == "pods" })
		direct, err := access.CheckDirectList(t.Context(), "cluster-overview", checker)
		require.NoError(t, err)
		require.True(t, direct.Allowed)
		cached, err := access.Check(t.Context(), "cluster-overview", checker)
		require.NoError(t, err)
		require.False(t, cached.Allowed)
		return direct.AllowedResources
	}
	east, west := read("east"), read("west")
	require.NotEqual(t, AllowedResourcesFingerprint(east), AllowedResourcesFingerprint(west))
	require.True(t, east.AllowsInNamespace("", "pods", "east"))
	require.False(t, east.AllowsInNamespace("", "pods", "west"))
}

func TestObjectMapConfirmsIndependentStoresConcurrentlyWithinTheReadDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		checker := permissions.NewCheckerWithReview("cluster-a", time.Minute, func(ctx context.Context, _, resource, verb, _ string) (bool, error) {
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(time.Second):
				return resource != "secrets" || verb != "watch", nil
			}
		})
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		decision, err := NewRuntimeAccess().Check(ctx, "object-map", checker)
		require.NoError(t, err)
		require.True(t, decision.AllowedResources.Allows("", "pods"))
		require.False(t, decision.AllowedResources.Allows("", "secrets"))
	})
}
