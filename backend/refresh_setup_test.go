/*
 * backend/refresh_setup_test.go
 *
 * Tests for refresh subsystem setup orchestration.
 */

package backend

import (
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/refresh/containerlogsstream"
)

// TestSharedContainerLogsTargetLimiterDoesNotDeadlockBeforeSettingsLoad is the
// regression for the startup self-deadlock: the accessor held
// containerLogsTargetLimiterMu (and settingsMu) while loading settings, whose
// tail re-entered the accessor and blocked forever on the same non-reentrant mutex
// (stack: buildRefreshSubsystemForSelection → sharedContainerLogsTargetLimiter →
// settings load → sharedContainerLogsTargetLimiter). The accessor must return a
// limiter without ever calling back into settings loading — containerLogsTargetLimiterMu
// is a LEAF lock; the settings paths push the configured limit via SetLimit after load.
func TestSharedContainerLogsTargetLimiterDoesNotDeadlockBeforeSettingsLoad(t *testing.T) {
	refreshCoordinator := newRefreshCoordinatorTestFixture(t).Refresh // settings are not yet loaded

	done := make(chan *containerlogsstream.GlobalTargetLimiter, 1)
	go func() {
		done <- refreshCoordinator.sharedContainerLogsTargetLimiter()
	}()

	select {
	case limiter := <-done:
		if limiter == nil {
			t.Fatal("expected the accessor to create a limiter")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("sharedContainerLogsTargetLimiter deadlocked when app settings were not yet loaded")
	}
}
