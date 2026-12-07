package snapshot

import (
	"fmt"
	"strings"

	"github.com/luxury-yacht/app/backend/kind/streamrows"
	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/resourcemodel"
	"github.com/luxury-yacht/app/backend/resources/persistentvolumeclaim"
	corev1 "k8s.io/api/core/v1"
)

type attentionStartupFailure struct {
	target resourcemodel.ResourceRef
	signal attentionSignal
}

func startupFailureFromEvent(clusterID string, fact *EventFact) *attentionStartupFailure {
	if fact.Type != corev1.EventTypeWarning || fact.InvolvedAPIVersion != "v1" ||
		fact.InvolvedUID == "" || fact.InvolvedNamespace == "" || fact.InvolvedName == "" {
		return nil
	}
	signal, resource := startupFailureSignal(fact)
	if signal == "" {
		return nil
	}
	return &attentionStartupFailure{
		signal: signal,
		target: resourcemodel.ResourceRef{
			ClusterID: clusterID, Group: "", Version: fact.InvolvedAPIVersion, Kind: fact.InvolvedKind, Resource: resource,
			Namespace: fact.InvolvedNamespace, Name: fact.InvolvedName, UID: fact.InvolvedUID,
		},
	}
}

func startupFailureSignal(fact *EventFact) (attentionSignal, string) {
	switch fact.InvolvedKind {
	case PodGVK.Kind:
		switch strings.ToLower(fact.Reason) {
		case "failedmount", "failedattachvolume", "failedmapvolume":
			return attentionSignalPodVolumeSetupFailed, PodGVR.Resource
		case "failedcreatepodsandbox":
			if strings.Contains(strings.ToLower(fact.Message), "failed to assign an ip address") {
				return attentionSignalPodIPAllocationFailed, PodGVR.Resource
			}
		}
	case persistentvolumeclaim.Identity.Kind:
		switch fact.Reason {
		case "ProvisioningFailed", "FailedBinding":
			return attentionSignalPVCProvisioningFailed, persistentvolumeclaim.Identity.Resource
		}
	}
	return "", ""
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

func podAwaitingVolumeSetup(pod *corev1.Pod) bool {
	if pod.Spec.NodeName == "" || pod.Status.Phase != corev1.PodPending || pod.DeletionTimestamp != nil {
		return false
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReadyToStartContainers && condition.Status == corev1.ConditionTrue {
			return false
		}
	}
	return true
}

func podVolumeSetupPending(aggregate any) bool {
	pod, ok := aggregate.(streamrows.PodAggregate)
	return ok && pod.AwaitingVolumeSetup
}

func startupFailureTargetKey(failure *attentionStartupFailure) string {
	if failure == nil {
		return ""
	}
	return attentionRefKey(failure.target)
}

// Only matching Events are indexed. The Event's source record owns expiry and UID.
func (i *clusterAttentionIndex) updateStartupFailureEventLocked(eventKey string, previous, current *attentionStartupFailure) {
	previousKey, currentKey := startupFailureTargetKey(previous), startupFailureTargetKey(current)
	if previousKey != "" && previousKey != currentKey {
		events := i.startupFailureEvents[previousKey]
		delete(events, eventKey)
		if len(events) == 0 {
			delete(i.startupFailureEvents, previousKey)
		}
		i.publishMergedFindingLocked(previousKey)
	}
	if currentKey == "" {
		return
	}
	if i.startupFailureEvents[currentKey] == nil {
		i.startupFailureEvents[currentKey] = make(map[string]struct{})
	}
	i.startupFailureEvents[currentKey][eventKey] = struct{}{}
	i.publishMergedFindingLocked(currentKey)
}

func (i *clusterAttentionIndex) publishStartupFailureTargetLocked(failure *attentionStartupFailure) {
	if failure != nil {
		i.publishMergedFindingLocked(attentionRefKey(failure.target))
	}
}

func (i *clusterAttentionIndex) healthWithStartupFailuresLocked(key string) (AttentionFinding, bool) {
	health, hasHealth := i.healthFindings[key]
	if len(i.startupFailureEvents[key]) == 0 {
		return health, hasHealth
	}
	record := i.sources[key].record
	causes := i.startupFailureCausesLocked(key, record)
	if len(causes) == 0 {
		return health, hasHealth
	}
	if !hasHealth {
		record.Status = string(corev1.ClaimPending)
		return *findingEvaluation(record, causes).Finding, true
	}
	health.Causes = append(append([]AttentionCause(nil), health.Causes...), causes...)
	return health, true
}

func (i *clusterAttentionIndex) startupFailureCausesLocked(key string, record attentionSourceRecord) []AttentionCause {
	var latest map[attentionSignal]attentionSourceRecord
	for eventKey := range i.startupFailureEvents[key] {
		event := i.sources[eventKey]
		failure := event.record.startupFailure
		if event.deadline.IsZero() || failure == nil || failure.target.UID != record.Ref.UID {
			continue
		}
		if latest == nil {
			latest = make(map[attentionSignal]attentionSourceRecord)
		}
		if previous := latest[failure.signal]; compareStartupFailures(event.record, previous) {
			latest[failure.signal] = event.record
		}
	}
	return activeStartupFailureCauses(record, latest)
}

func compareStartupFailures(next, previous attentionSourceRecord) bool {
	return next.AgeTimestamp > previous.AgeTimestamp ||
		(next.AgeTimestamp == previous.AgeTimestamp && next.Ref.Name > previous.Ref.Name)
}

func activeStartupFailureCauses(record attentionSourceRecord, events map[attentionSignal]attentionSourceRecord) []AttentionCause {
	var causes []AttentionCause
	for _, signal := range []attentionSignal{attentionSignalPodIPAllocationFailed, attentionSignalPodVolumeSetupFailed, attentionSignalPVCProvisioningFailed} {
		event, exists := events[signal]
		if !exists {
			continue
		}
		if message := activeStartupFailureMessage(record, event, signal); message != "" {
			causes = append(causes, signalCause(signal, attentionPolicyForSignal(signal), message))
		}
	}
	return causes
}

func activeStartupFailureMessage(record, event attentionSourceRecord, signal attentionSignal) string {
	switch signal {
	case attentionSignalPodIPAllocationFailed:
		return record.podIPAllocationMessage
	case attentionSignalPodVolumeSetupFailed:
		if record.awaitingVolumeSetup {
			return firstNonEmpty(event.Message, event.StatusReason)
		}
	case attentionSignalPVCProvisioningFailed:
		for _, phase := range record.ReportedStatuses[objectcatalog.ReportedStatusHealth] {
			if phase == string(corev1.ClaimPending) {
				return firstNonEmpty(event.Message, event.StatusReason)
			}
		}
	}
	return ""
}
