package system

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	apiextensionsfake "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset/fake"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/internal/config"
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/nodemaintenance"
	"github.com/luxury-yacht/app/backend/refresh"
)

// reviewTransport answers each access review with the result of review, which
// gets the review's request body.
type reviewTransport struct {
	review func(req *http.Request, body string) (*http.Response, error)
}

func (r *reviewTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(req.URL.Path, "/selfsubjectaccessreviews") {
		return jsonResponse(req, http.StatusNotFound, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`), nil
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	return r.review(req, string(body))
}

func reviewResult(req *http.Request, allowed bool) (*http.Response, error) {
	if allowed {
		return jsonResponse(req, http.StatusCreated, `{"kind":"SelfSubjectAccessReview","apiVersion":"authorization.k8s.io/v1","status":{"allowed":true}}`), nil
	}
	return jsonResponse(req, http.StatusCreated, `{"kind":"SelfSubjectAccessReview","apiVersion":"authorization.k8s.io/v1","status":{"allowed":false}}`), nil
}

func refusedConnection() error {
	return &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
}

func buildWithReviews(t *testing.T, review func(*http.Request, string) (*http.Response, error)) (*Subsystem, error) {
	t.Helper()
	restCfg := &rest.Config{
		Host: "https://cluster.invalid", Transport: &reviewTransport{review: review}, QPS: -1,
		ContentConfig: rest.ContentConfig{ContentType: runtime.ContentTypeJSON},
	}
	client, err := kubernetes.NewForConfig(restCfg)
	require.NoError(t, err)
	subsystem, err := NewSubsystemWithServices(t.Context(), Config{
		KubernetesClient: client, RestConfig: restCfg, ClusterID: "cluster-a",
		APIExtensionsClient: apiextensionsfake.NewClientset(),
		DynamicClient:       dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
		Logger:              applog.Noop, ObjectDetailsProvider: noopObjectDetailProvider{},
		NodeMaintenanceStore: nodemaintenance.NewStore(5),
		MetricsInterval:      time.Minute,
	})
	if subsystem != nil {
		t.Cleanup(func() {
			subsystem.ResourceStream.Stop()
			subsystem.IngestManager.Stop()
		})
	}
	return subsystem, err
}

func domainReadError(t *testing.T, subsystem *Subsystem, domain string) errorstatus.Status {
	t.Helper()
	config, ok := subsystem.Registry.Get(domain)
	require.True(t, ok)
	_, err := config.BuildSnapshot(t.Context(), refresh.JoinClusterScope("cluster-a", ""))
	require.Error(t, err)
	return errorstatus.Classify(err)
}

// A cluster that answers no permission check has no data services to offer.
// Building them anyway would present every view as forbidden to the user.
func TestUnreachableClusterGetsNoDataServices(t *testing.T) {
	silent := func(err error) func(*http.Request) (*http.Response, error) {
		return func(*http.Request) (*http.Response, error) { return nil, err }
	}
	for name, review := range map[string]func(*http.Request) (*http.Response, error){
		"refused": silent(refusedConnection()),
		"timeout": func(req *http.Request) (*http.Response, error) {
			<-req.Context().Done()
			return nil, req.Context().Err()
		},
		"no route":                 silent(&net.OpError{Op: "dial", Net: "tcp", Err: syscall.EHOSTUNREACH}),
		"proxy cannot reach it":    silent(errors.New("Bad Gateway")),
		"credential helper failed": silent(errors.New("getting credentials: exec: executable aws failed with exit code 255")),
		"sign-in page": func(req *http.Request) (*http.Response, error) {
			return jsonResponse(req, http.StatusOK, "<html>Sign in to the network</html>"), nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				subsystem, err := buildWithReviews(t, func(req *http.Request, _ string) (*http.Response, error) {
					return review(req)
				})
				require.Error(t, err)
				require.True(t, subsystem == nil)
				status := errorstatus.Classify(err)
				require.True(t, status.Retryable, "the cluster may answer later")
				require.True(t, status.Expected, "an unreachable cluster is not an application failure")
				require.NotEqual(t, errorstatus.ReasonForbidden, status.Reason)
				require.Less(t, time.Since(start), config.ClusterOperationTimeout,
					"a silent cluster must not use up the time of the operation that connects it")
			})
		})
	}
}

// Only the answer "no" is a denial. A check that got no answer leaves the view
// waiting, because the user may well have access.
func TestUnansweredReviewIsNotADenial(t *testing.T) {
	for name, silence := range map[string]func(*http.Request) (*http.Response, error){
		"refused": func(*http.Request) (*http.Response, error) { return nil, refusedConnection() },
		"overloaded": func(req *http.Request) (*http.Response, error) {
			return jsonResponse(req, http.StatusServiceUnavailable, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"ServiceUnavailable","code":503}`), nil
		},
	} {
		for _, unanswered := range []struct{ domain, resource, verb string }{
			{domain: "namespaces", resource: "namespaces"},
			// Namespaces requires WATCH. Nodes can also be served by listing alone.
			{domain: "namespaces", resource: "namespaces", verb: "watch"},
			{domain: "nodes", resource: "nodes", verb: "list"},
		} {
			t.Run(fmt.Sprintf("%s/%s %s", name, unanswered.verb, unanswered.resource), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					subsystem, err := buildWithReviews(t, func(req *http.Request, body string) (*http.Response, error) {
						if strings.Contains(body, `"resource":"`+unanswered.resource+`"`) && strings.Contains(body, `"verb":"`+unanswered.verb) {
							return silence(req)
						}
						return reviewResult(req, true)
					})
					require.NoError(t, err)
					status := domainReadError(t, subsystem, unanswered.domain)
					require.Equal(t, errorstatus.ReasonClusterNotReady, status.Reason)
					require.True(t, status.Retryable)
				})
			})
		}
	}
}

// A cluster that forbids the check itself, or denies the permission, has
// answered: waiting for a better answer would never end.
func TestAnsweredReviewsStayDenials(t *testing.T) {
	for name, answer := range map[string]func(*http.Request) (*http.Response, error){
		"denied": func(req *http.Request) (*http.Response, error) { return reviewResult(req, false) },
		"reviews are forbidden": func(req *http.Request) (*http.Response, error) {
			return jsonResponse(req, http.StatusForbidden, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403}`), nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				subsystem, err := buildWithReviews(t, func(req *http.Request, _ string) (*http.Response, error) { return answer(req) })
				require.NoError(t, err)
				require.Equal(t, errorstatus.ReasonForbidden, domainReadError(t, subsystem, "namespaces").Reason)
			})
		})
	}
}
