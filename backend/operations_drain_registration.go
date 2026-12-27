package backend

import (
	"fmt"
	"strings"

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

// NodeDrains is what the app knows about the drains of a node, newest first. The version
// is that of the cluster's maintenance snapshots, so the higher one is newer.
type NodeDrains struct {
	Version uint64                     `json:"version"`
	Drains  []nodemaintenance.DrainJob `json:"drains"`
}

// ListNodeDrains reads the drains from this app, whatever their cluster answers: while it
// reconnects, it serves no maintenance snapshot, but its drains go on. Read them again
// whenever the runtime operations are published.
func (o *OperationsCoordinator) ListNodeDrains(clusterID, nodeName string) NodeDrains {
	if o == nil || o.drainStore == nil {
		return NodeDrains{}
	}
	drains, version := o.drainStore.Snapshot(clusterID, nodeName)
	return NodeDrains{Version: version, Drains: drains.Drains}
}

// CancelDrainNodeJob asks the cluster nothing, not even for permission: cancelling only
// ends requests of this app. The kubeconfig can name another server or account by now,
// and the drain would go on where it began.
func (o *OperationsCoordinator) CancelDrainNodeJob(clusterID, jobID string) error {
	if o == nil || o.drainStore == nil {
		return fmt.Errorf("drain store not initialized")
	}
	if err := o.drainStore.CancelDrainForCluster(jobID, clusterID); err != nil {
		return err
	}
	o.setRuntimeOperationStatus(strings.TrimSpace(jobID), string(nodemaintenance.DrainStatusCanceling), "")
	return nil
}
