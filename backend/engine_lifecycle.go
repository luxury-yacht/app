package backend

import (
	"context"
	"time"

	"github.com/luxury-yacht/app/backend/internal/logsources"
)

const beforeCloseSelectionFlushTimeout = 2 * time.Second

type selectionDrainer interface {
	waitForSelectionMutationIdle(time.Duration) bool
}

// Login helpers can outlive cancellation. Give pending profile writes a
// chance to finish, without keeping unrelated sessions alive indefinitely.
func flushSelectionBeforeClose(workspace selectionDrainer, logger *Logger) {
	if !workspace.waitForSelectionMutationIdle(beforeCloseSelectionFlushTimeout) {
		logger.Warn("Timed out waiting for cluster selection persistence before close", logsources.App)
	}
}

func startEngine(ctx context.Context, signals *applicationRuntimeSignals, runtime lifecycleClusterRuntime, consume func(ClusterRuntimeIntent)) {
	signals.setApplicationContext(ctx)
	go runtime.consumeIntents(ctx, consume)
	runtime.initializeClusterLifecycle()
}

// Quiesce intent delivery before its producers. Operations may need their
// clients until they finish, then refresh can retire its published generations.
func stopEngine(runtime lifecycleClusterRuntime, operations operationsShutdowner, refresh refreshSubsystemTeardowner) {
	runtime.stopIntentConsumption()
	runtime.stopAuthRecovery()
	if operations != nil {
		operations.Shutdown()
	}
	runtime.stopKubeconfigWatcher()
	refresh.teardownRefreshSubsystem()
	runtime.releaseSessions()
}

type lifecycleClusterRuntime interface {
	GetKubeconfigs() (KubeconfigDiscoveryResult, error)
	clusterLabelForID(string) string
	consumeIntents(context.Context, func(ClusterRuntimeIntent))
	discoverKubeconfigs() error
	initializeClusterLifecycle()
	startKubeconfigWatcher() error
	stopAuthRecovery()
	stopIntentConsumption()
	stopKubeconfigWatcher()
	releaseSessions()
}

type refreshSubsystemTeardowner interface {
	teardownRefreshSubsystem()
}

type operationsShutdowner interface {
	Shutdown()
}
