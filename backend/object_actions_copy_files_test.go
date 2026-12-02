/*
 * backend/object_actions_copy_files_test.go
 *
 * Verifies the Copy Files action's generated permission gate agrees with the
 * check the file-transfer commands make before running anything in a container.
 */

package backend

import (
	"context"
	"testing"

	authorizationv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	cgotesting "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/remotecommand"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/objectaction"
)

// The menu offers Copy Files when any one of the catalog's pod exec grants is
// allowed, so each grant alone must be enough for the backend, and no grant
// outside the catalog may be.
func TestCopyFilesMenuGrantsMatchTheBackendExecCheck(t *testing.T) {
	listWithOnly := func(t *testing.T, verb, subresource string) (ran int, err error) {
		t.Helper()
		fixture := newFileTransferFixture(t, func(context.Context, containerExec, remotecommand.StreamOptions) error {
			return nil
		})
		fixture.client.Fake.PrependReactor("create", "selfsubjectaccessreviews", func(action cgotesting.Action) (bool, runtime.Object, error) {
			review := action.(cgotesting.CreateAction).GetObject().(*authorizationv1.SelfSubjectAccessReview)
			attributes := review.Spec.ResourceAttributes
			review.Status = authorizationv1.SubjectAccessReviewStatus{
				Allowed: attributes != nil && attributes.Group == "" && attributes.Resource == "pods" &&
					attributes.Subresource == subresource && attributes.Verb == verb,
			}
			return true, review, nil
		})
		_, err = fixture.operations.ListContainerDirectory(podDirectoryRequest("/"))
		return len(fixture.ranCommands()), err
	}

	if len(objectaction.PodExecPermissions) == 0 {
		t.Fatal("the catalog lists no pod exec grants")
	}
	for _, grant := range objectaction.PodExecPermissions {
		t.Run(grant.Verb, func(t *testing.T) {
			ran, err := listWithOnly(t, grant.Verb, grant.Subresource)
			if err != nil {
				t.Fatalf("%s pods/%s alone was refused: %v", grant.Verb, grant.Subresource, err)
			}
			if ran == 0 {
				t.Fatal("no command ran in the container")
			}
		})
	}
	t.Run("a grant outside the catalog", func(t *testing.T) {
		ran, err := listWithOnly(t, "update", "exec")
		if status := errorstatus.Classify(err); status.Reason != errorstatus.ReasonForbidden {
			t.Fatalf("status reason = %q, want Forbidden", status.Reason)
		}
		if ran != 0 {
			t.Fatalf("%d commands ran without an exec grant", ran)
		}
	})
}
