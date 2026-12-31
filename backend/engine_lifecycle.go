package backend

import "context"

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
