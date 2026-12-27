package backend

import (
	"fmt"

	"github.com/luxury-yacht/app/backend/nodemaintenance"
)

func (o *OperationsCoordinator) cancelDrainForClusterLifecycle(jobID, clusterID, reason string) {
	if o != nil && o.drainStore != nil {
		o.drainStore.CancelDrainForClusterLifecycle(jobID, clusterID, reason)
	}
}

func (o *OperationsCoordinator) drainOperationFinished(jobID, clusterID string) bool {
	if o == nil || o.drainStore == nil {
		return false
	}
	current, ok := o.drainStore.JobForCluster(jobID, clusterID)
	return ok && current.Status != nodemaintenance.DrainStatusRunning && current.Status != nodemaintenance.DrainStatusCanceling
}

func (o *OperationsCoordinator) registerDrainOperation(job *nodemaintenance.DrainJob, operationEpoch uint64) bool {
	if o == nil || job == nil {
		return false
	}
	return o.registerRuntimeOperationAtEpoch(runtimeOperationFromDrainJob(job), func(reason string) error {
		o.drainStore.CancelDrainForClusterLifecycle(job.ID, job.ClusterID, reason)
		return nil
	}, operationEpoch)
}

// CancelDrainNodeJob asks the cluster nothing, not even for permission: cancelling only
// ends requests of this app. The kubeconfig can name another server or account by now,
// and the drain would go on where it began.
func (o *OperationsCoordinator) CancelDrainNodeJob(clusterID, jobID string) error {
	if o == nil || o.drainStore == nil {
		return fmt.Errorf("drain store not initialized")
	}
	return o.drainStore.CancelDrainForCluster(jobID, clusterID)
}
