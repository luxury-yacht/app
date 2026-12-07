package snapshot

import (
	"fmt"
	"strings"

	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	corev1 "k8s.io/api/core/v1"
)

func podIPAllocationFailureTarget(clusterID string, fact *EventFact) *resourcemodel.ResourceRef {
	if fact.Type != corev1.EventTypeWarning || !strings.EqualFold(fact.Reason, "FailedCreatePodSandBox") ||
		!strings.Contains(strings.ToLower(fact.Message), "failed to assign an ip address") {
		return nil
	}
	if fact.InvolvedKind != PodGVK.Kind || fact.InvolvedAPIVersion != PodGVK.GroupVersion().String() ||
		fact.InvolvedUID == "" || fact.InvolvedNamespace == "" || fact.InvolvedName == "" {
		return nil
	}
	return &resourcemodel.ResourceRef{
		ClusterID: clusterID, Group: PodGVK.Group, Version: PodGVK.Version, Kind: PodGVK.Kind, Resource: PodGVR.Resource,
		Namespace: fact.InvolvedNamespace, Name: fact.InvolvedName, UID: fact.InvolvedUID,
	}
}

func podIPAllocationFailureMessage(row PodSummary, aggregate any) string {
	pod, ok := aggregate.(streamrows.PodAggregate)
	if !ok || !pod.AwaitingIPAllocation {
		return ""
	}
	message := "CNI failed to assign an IP address on " + row.Node
	if row.OwnerName != "" && row.OwnerName != "None" {
		message += fmt.Sprintf(" (%s %s)", row.OwnerKind, row.OwnerName)
	}
	return message
}

func podIPAllocationTargetKey(target *resourcemodel.ResourceRef) string {
	if target == nil {
		return ""
	}
	return attentionRefKey(*target)
}

// Index only matching events. Event state still owns expiry and the current target UID.
func (i *clusterAttentionIndex) updatePodIPAllocationEventLocked(eventKey string, previous, current *resourcemodel.ResourceRef) {
	previousKey, currentKey := podIPAllocationTargetKey(previous), podIPAllocationTargetKey(current)
	if previousKey != "" && previousKey != currentKey {
		events := i.podIPAllocationEvents[previousKey]
		delete(events, eventKey)
		if len(events) == 0 {
			delete(i.podIPAllocationEvents, previousKey)
		}
		i.publishMergedFindingLocked(previousKey)
	}
	if currentKey == "" {
		return
	}
	if i.podIPAllocationEvents[currentKey] == nil {
		i.podIPAllocationEvents[currentKey] = make(map[string]struct{})
	}
	i.podIPAllocationEvents[currentKey][eventKey] = struct{}{}
	i.publishMergedFindingLocked(currentKey)
}

func (i *clusterAttentionIndex) publishPodIPAllocationTargetLocked(target *resourcemodel.ResourceRef) {
	if target != nil {
		i.publishMergedFindingLocked(attentionRefKey(*target))
	}
}

func (i *clusterAttentionIndex) addPodIPAllocationCauseLocked(key string, finding *AttentionFinding) {
	pod := i.sources[key].record
	if pod.podIPAllocationMessage == "" || pod.Ref.UID != finding.Ref.UID {
		return
	}
	for eventKey := range i.podIPAllocationEvents[key] {
		event := i.sources[eventKey]
		target := event.record.podIPAllocationTarget
		if event.deadline.IsZero() || target == nil || target.UID != pod.Ref.UID {
			continue
		}
		policy := attentionPolicyForSignal(attentionSignalPodIPAllocationFailed)
		cause := signalCause(attentionSignalPodIPAllocationFailed, policy, pod.podIPAllocationMessage)
		finding.Causes = append(append([]AttentionCause(nil), finding.Causes...), cause)
		return
	}
}
