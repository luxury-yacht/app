package system

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/luxury-yacht/app/backend/refresh/ingest"
	"github.com/luxury-yacht/app/backend/refresh/permissions"
	"github.com/luxury-yacht/app/backend/resources/apiextensions"
)

// TestIngestPermissionFilterConservative pins the conservative gating contract: the
// ingest reflector for a kind is skipped ONLY on a confirmed denial (allowed==false with
// no error). On an SSAR error the part is unconfirmed, so the reflector still runs — the
// per-kind sync-deadline degrade is the backstop, so a transient permission blip never
// wrongly excludes a kind with no retry — but nothing cached for it is restored.
func TestIngestPermissionFilterConservative(t *testing.T) {
	cases := []struct {
		name   string
		review func(verb string) (bool, error)
		want   ingest.PartitionAccess
	}{
		{"both allowed -> run and restore", func(string) (bool, error) { return true, nil }, ingest.PartitionAllowed},
		{"list denied -> skip", func(verb string) (bool, error) { return verb != "list", nil }, ingest.PartitionDenied},
		{"watch denied -> skip", func(verb string) (bool, error) { return verb != "watch", nil }, ingest.PartitionDenied},
		{"list errors -> run, restore nothing", func(verb string) (bool, error) {
			if verb == "list" {
				return false, errors.New("ssar boom")
			}
			return true, nil
		}, ingest.PartitionUnconfirmed},
		{"list errors, watch denied -> skip", func(verb string) (bool, error) {
			if verb == "list" {
				return false, errors.New("ssar boom")
			}
			return false, nil
		}, ingest.PartitionDenied},
		{"both error -> run, restore nothing", func(string) (bool, error) { return false, errors.New("ssar boom") }, ingest.PartitionUnconfirmed},
	}
	// Exercise both direct checks and the CRD reflector's tracked grants.
	definitions := apiextensions.Identity
	kinds := []struct{ name, group, resource string }{
		{"custom resource", "g", "r"},
		{"CRD reflector", definitions.Group, definitions.Resource},
	}
	for _, kind := range kinds {
		for _, tc := range cases {
			t.Run(kind.name+": "+tc.name, func(t *testing.T) {
				checker := permissions.NewCheckerWithReview("test", time.Minute, func(_ context.Context, _, _, verb, _ string) (bool, error) {
					return tc.review(verb)
				})
				got := ingestPermissionFilter(checker, permissions.NewGrants(checker))(t.Context(), kind.group, kind.resource, "")
				if got != tc.want {
					t.Fatalf("ingestPermissionFilter = %v, want %v", got, tc.want)
				}
			})
		}
	}
}

// TestIngestPermissionFilterChecksThePartNamespace pins the scoped contract
// (docs/architecture/namespace-scope.md): a part's filter decision is made for ITS
// namespace, so one denied namespace skips one reflector — never the kind.
func TestIngestPermissionFilterChecksThePartNamespace(t *testing.T) {
	checker := permissions.NewCheckerWithReview("test", time.Minute, func(_ context.Context, _, _, _, namespace string) (bool, error) {
		return namespace != "prod", nil
	})
	filter := ingestPermissionFilter(checker, permissions.NewGrants(checker))

	if filter(t.Context(), "g", "r", "prod") != ingest.PartitionDenied {
		t.Fatal("prod is denied: its part must be skipped")
	}
	if filter(t.Context(), "g", "r", "dev") != ingest.PartitionAllowed {
		t.Fatal("dev is allowed: its part must run")
	}
	if filter(t.Context(), "g", "r", "") != ingest.PartitionAllowed {
		t.Fatal("cluster-wide part uses the cluster-wide check")
	}
}

// CRD admission records the decision when preflight did not complete, so
// restored access can bring back a reflector skipped for a denied list.
func TestSkippedCRDReflectorIsRevalidatedWithoutAPreflight(t *testing.T) {
	denied := permissions.NewCheckerWithReview("test", time.Minute, func(context.Context, string, string, string, string) (bool, error) { return false, nil })
	grants := permissions.NewGrants(denied)
	definitions := apiextensions.Identity

	if ingestPermissionFilter(denied, grants)(t.Context(), definitions.Group, definitions.Resource, "") != ingest.PartitionDenied {
		t.Fatal("a denied list must skip the reflector")
	}

	allowed := permissions.NewCheckerWithReview("test", time.Minute, func(context.Context, string, string, string, string) (bool, error) { return true, nil })
	subsystem := &Subsystem{RuntimePerms: allowed, PermissionGrants: grants}
	if !subsystem.permissionsChanged(context.Background()) {
		t.Fatal("restored access to a skipped reflector's kind must request a rebuild")
	}
}

func TestCRDReflectorAdmissionReusesPreflightGrants(t *testing.T) {
	definitions := apiextensions.Identity
	checker := permissions.NewCheckerWithReview("test", time.Minute, func(_ context.Context, _, _, _, namespace string) (bool, error) {
		return namespace == "", nil
	})
	checker.SetScope([]string{"dev", "prod"}, scopedResourcePredicate())
	grants := permissions.NewGrants(checker)
	if err := grants.Prime(t.Context(), subsystemPreflightRequests()); err != nil {
		t.Fatal(err)
	}
	if ingestPermissionFilter(checker, grants)(t.Context(), definitions.Group, definitions.Resource, "") != ingest.PartitionAllowed {
		t.Fatal("CRD admission must use cluster-wide permissions on a namespace-scoped cluster")
	}
	got := 0
	for grant := range grants.Snapshot() {
		group, resource, _ := grant.Identity()
		if group == definitions.Group && resource == definitions.Resource {
			got++
		}
	}
	if got != 2 {
		t.Fatalf("recorded %d CRD decisions, want one for LIST and one for WATCH", got)
	}
}

// A custom resource's source is admitted again on every discovery, so its
// checks are not held for revalidation: a cluster with hundreds of custom
// resources must not add hundreds of reviews to each revalidation pass, or
// rebuild the generation when one custom resource's access changes.
func TestCustomResourceAdmissionIsNotHeldForRevalidation(t *testing.T) {
	checker := permissions.NewCheckerWithReview("test", time.Minute, func(context.Context, string, string, string, string) (bool, error) { return true, nil })
	grants := permissions.NewGrants(checker)

	if ingestPermissionFilter(checker, grants)(t.Context(), "example.com", "widgets", "") != ingest.PartitionAllowed {
		t.Fatal("an allowed custom resource must be admitted")
	}
	if recorded := grants.Snapshot(); len(recorded) != 0 {
		t.Fatalf("custom resource checks must not be recorded, got %d", len(recorded))
	}
}

// The quotas table serves retained data per namespace. Revalidation must
// share its LIST checks with the reflectors and skip WATCH on denied lists.
func TestScopedReflectorRevalidationSharesListAndChecksAdmittedWatch(t *testing.T) {
	namespaces := []string{"dev", "prod"}
	onlyDev := func(_ context.Context, _, _, _, namespace string) (bool, error) { return namespace == "dev", nil }
	checker := permissions.NewCheckerWithReview("test", time.Minute, onlyDev)
	checker.SetScope(namespaces, scopedResourcePredicate())
	grants := permissions.NewGrants(checker)
	if err := grants.Prime(t.Context(), []permissions.Request{{Resource: "resourcequotas", Verb: "list"}}); err != nil {
		t.Fatal(err)
	}
	filter := ingestPermissionFilter(checker, grants)
	if filter(t.Context(), "", "resourcequotas", "prod") != ingest.PartitionDenied {
		t.Fatal("prod is denied: its reflector must be skipped")
	}
	if filter(t.Context(), "", "resourcequotas", "dev") != ingest.PartitionAllowed {
		t.Fatal("dev is allowed: its reflector must run")
	}

	var reviews atomic.Int64
	cold := permissions.NewCheckerWithReview("test", time.Minute, func(ctx context.Context, group, resource, verb, namespace string) (bool, error) {
		reviews.Add(1)
		return onlyDev(ctx, group, resource, verb, namespace)
	})
	cold.SetScope(namespaces, scopedResourcePredicate())
	unchanged := &Subsystem{RuntimePerms: cold, PermissionGrants: grants}
	if unchanged.permissionsChanged(context.Background()) {
		t.Fatal("the same access per namespace is not a change")
	}
	if got := reviews.Load(); got != int64(len(namespaces)+1) {
		t.Fatalf("revalidation performed %d reviews, want one LIST per namespace and one WATCH in dev", got)
	}
}

func TestRevalidateEachAdmittedOrSkippedNamespace(t *testing.T) {
	namespaces := []string{"dev", "prod"}
	checker := func(deniedVerb string) *permissions.Checker {
		c := permissions.NewCheckerWithReview("test", time.Minute, func(_ context.Context, _, _, verb, ns string) (bool, error) {
			return ns != "dev" || verb != deniedVerb, nil
		})
		c.SetScope(namespaces, scopedResourcePredicate())
		return c
	}
	for _, source := range []struct{ group, resource string }{
		{"", "services"},
		{"", "configmaps"}, // Object maps read each namespace independently.
		{"", "resourcequotas"},
		{"rbac.authorization.k8s.io", "rolebindings"},
		{"autoscaling", "horizontalpodautoscalers"},
	} {
		t.Run(source.resource, func(t *testing.T) {
			for _, tc := range []struct{ before, after string }{{"", "list"}, {"", "watch"}, {"list", ""}, {"watch", ""}} {
				start := checker(tc.before)
				grants := permissions.NewGrants(start)
				filter := ingestPermissionFilter(start, grants)
				for _, ns := range namespaces {
					filter(t.Context(), source.group, source.resource, ns)
				}
				subsystem := &Subsystem{RuntimePerms: checker(tc.after), PermissionGrants: grants}
				if !subsystem.permissionsChanged(t.Context()) {
					t.Errorf("denied verb changed from %q to %q in dev while prod remained readable", tc.before, tc.after)
				}
			}
		})
	}
}

func TestClusterWideEventsRevalidateWatchWhenOnlyListWasPrimed(t *testing.T) {
	checker := permissions.NewCheckerWithReview("test", time.Minute, func(_ context.Context, _, _, verb, _ string) (bool, error) {
		return verb == "list", nil
	})
	grants := permissions.NewGrants(checker)
	if err := grants.Prime(t.Context(), []permissions.Request{{Resource: "events", Verb: "list"}}); err != nil {
		t.Fatal(err)
	}
	if ingestPermissionFilter(checker, grants)(t.Context(), "", "events", "") != ingest.PartitionDenied {
		t.Fatal("an Event reflector requires watch")
	}
	restored := permissions.NewCheckerWithReview("test", time.Minute, func(context.Context, string, string, string, string) (bool, error) {
		return true, nil
	})
	subsystem := &Subsystem{RuntimePerms: restored, PermissionGrants: grants}
	if !subsystem.permissionsChanged(t.Context()) {
		t.Fatal("restoring watch access must restart the skipped Event source")
	}
}

func TestIngestRejectsExpiredAccessForRestoration(t *testing.T) {
	for _, resource := range []string{"configmaps", apiextensions.Identity.Resource} {
		t.Run(resource, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				group := ""
				if resource == apiextensions.Identity.Resource {
					group = apiextensions.Identity.Group
				}
				outage := false
				checker := permissions.NewCheckerWithReview("test", time.Minute, func(context.Context, string, string, string, string) (bool, error) {
					if outage {
						return false, context.DeadlineExceeded
					}
					return true, nil
				})
				filter := ingestPermissionFilter(checker, permissions.NewGrants(checker))
				if filter(t.Context(), group, resource, "") != ingest.PartitionAllowed {
					t.Fatal("valid baseline must be restorable")
				}
				outage = true
				time.Sleep(time.Minute + time.Nanosecond)
				if filter(t.Context(), group, resource, "") != ingest.PartitionUnconfirmed {
					t.Error("an expired grant cannot authorize restore during the grace window")
				}
				time.Sleep(time.Hour)
				if filter(t.Context(), group, resource, "") != ingest.PartitionUnconfirmed {
					t.Error("a transient failure cannot fall back to an expired grant for restore")
				}
			})
		})
	}
}
