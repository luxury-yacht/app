package snapshot

import (
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/objectcatalog"
	"github.com/luxury-yacht/app/backend/resourcekind"
	"github.com/luxury-yacht/app/backend/resources/hpa"
	"github.com/luxury-yacht/app/backend/resources/persistentvolumeclaim"
	"github.com/stretchr/testify/require"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestAttentionReportsControllerFailuresFromCatalog(t *testing.T) {
	now := time.Date(2026, time.December, 6, 23, 0, 0, 0, time.UTC)
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index := newTestAttentionIndex(meta, func() time.Time { return now })
	t.Cleanup(index.stopForTest)
	metadata := metav1.ObjectMeta{Namespace: "apps", Name: "redis", UID: "redis-uid", CreationTimestamp: metav1.NewTime(now.Add(-time.Hour))}
	autoscaler := &autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: metadata,
		Status: autoscalingv2.HorizontalPodAutoscalerStatus{Conditions: []autoscalingv2.HorizontalPodAutoscalerCondition{
			{Type: autoscalingv2.ScalingActive, Status: corev1.ConditionFalse, Reason: "FailedGetResourceMetric"},
		}},
	}
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metadata, Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimLost}}
	secret := attentionControllerFixture(now, "external-secrets.io", "ExternalSecret", "apps", "Ready", "False", "SecretSyncedError")
	claim := attentionControllerFixture(now, "karpenter.sh", "NodeClaim", "", "Registered", "False", "NodeNotFound")
	certificate := attentionControllerFixture(now, "cert-manager.io", "Certificate", "apps", "Issuing", "False", "InvalidCertificate")
	require.NoError(t, unstructured.SetNestedField(certificate.Object, now.Format(time.RFC3339), "status", "lastFailureTime"))
	for _, sample := range []struct {
		identity resourcekind.Identity
		object   metav1.Object
		cause    string
	}{
		{hpa.Identity, autoscaler, "hpa-scaling-failed"},
		{persistentvolumeclaim.Identity, pvc, "pvc-lost"},
		{resourcekind.Identity{Group: "external-secrets.io", Version: "v1", Kind: "ExternalSecret", Resource: "externalsecrets", Namespaced: true}, secret, "external-secret-sync-failed"},
		{resourcekind.Identity{Group: "karpenter.sh", Version: "v1", Kind: "NodeClaim", Resource: "nodeclaims"}, claim, "karpenter-nodeclaim-stalled"},
		{resourcekind.Identity{Group: "cert-manager.io", Version: "v1", Kind: "Certificate", Resource: "certificates", Namespaced: true}, certificate, "certificate-issuance-failed"},
	} {
		t.Run(sample.identity.Kind, func(t *testing.T) {
			index.ReplaceReportedStatuses([]objectcatalog.ReportedStatus{attentionControllerStatus(t, meta, sample.identity, sample.object)})
			rows := index.Snapshot()
			require.Len(t, rows, 1)
			require.Equal(t, sample.identity.Kind, rows[0].Ref.Kind)
			require.Contains(t, attentionCauseTypes(rows[0].Causes), sample.cause)
		})
	}
	autoscaler.Status.Conditions[0].Reason = "ScalingDisabled"
	index.ReplaceReportedStatuses([]objectcatalog.ReportedStatus{attentionControllerStatus(t, meta, hpa.Identity, autoscaler)})
	require.Empty(t, index.Snapshot())
}

func TestAttentionTracksCertificateExpiryWithoutObjectUpdates(t *testing.T) {
	now := time.Date(2026, time.December, 6, 23, 0, 0, 0, time.UTC)
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index := newTestAttentionIndex(meta, func() time.Time { return now })
	t.Cleanup(index.stopForTest)
	certificate := attentionControllerFixture(now, "cert-manager.io", "Certificate", "apps", "Ready", "True", "Ready")
	identity := resourcekind.Identity{Group: "cert-manager.io", Version: "v1", Kind: "Certificate", Resource: "certificates", Namespaced: true}
	expires := now.Add(8 * 24 * time.Hour)
	renewal := now.Add(2 * 24 * time.Hour)
	require.NoError(t, unstructured.SetNestedField(certificate.Object, expires.Format(time.RFC3339), "status", "notAfter"))
	require.NoError(t, unstructured.SetNestedField(certificate.Object, renewal.Format(time.RFC3339), "status", "renewalTime"))
	index.ReplaceReportedStatuses([]objectcatalog.ReportedStatus{attentionControllerStatus(t, meta, identity, certificate)})
	require.Empty(t, index.Snapshot())
	index.EvaluateDue(now.Add(24 * time.Hour))
	require.Empty(t, index.Snapshot(), "the planned renewal has not arrived")
	index.EvaluateDue(renewal)
	rows := index.Snapshot()
	require.Len(t, rows, 1)
	require.Contains(t, attentionCauseTypes(rows[0].Causes), "certificate-expiring")
	index.EvaluateDue(expires)
	rows = index.Snapshot()
	require.Len(t, rows, 1)
	require.Contains(t, attentionCauseTypes(rows[0].Causes), "certificate-expired")
	require.Equal(t, AttentionSeverityError, rows[0].Severity)

	require.NoError(t, unstructured.SetNestedField(certificate.Object, now.Add(90*24*time.Hour).Format(time.RFC3339), "status", "notAfter"))
	index.ReplaceReportedStatuses([]objectcatalog.ReportedStatus{attentionControllerStatus(t, meta, identity, certificate)})
	require.Empty(t, index.Snapshot())
}

func attentionControllerStatus(t *testing.T, meta ClusterMeta, identity resourcekind.Identity, obj metav1.Object) objectcatalog.ReportedStatus {
	t.Helper()
	summary := objectcatalog.SummaryProjector(meta.ClusterID, identity)(obj).(objectcatalog.Summary)
	status, ok := summary.ReportedStatus()
	require.True(t, ok, "expected catalog status for %s", identity.Kind)
	return status
}

func attentionControllerFixture(now time.Time, group, kind, namespace, condition, status, reason string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": group + "/v1", "kind": kind,
		"metadata": map[string]any{"name": "redis", "namespace": namespace, "uid": "redis-uid", "creationTimestamp": now.Add(-time.Hour).Format(time.RFC3339)},
		"status":   map[string]any{"conditions": []any{map[string]any{"type": condition, "status": status, "reason": reason}}},
	}}
}

// Every Flux kind reports Ready; one that failed (Ready=False, or Stalled) is an
// error, a suspended one is noted, and one still reconciling is neither.
func TestAttentionReportsFluxObjectsNotReadyOrSuspended(t *testing.T) {
	now := time.Date(2026, time.December, 11, 12, 0, 0, 0, time.UTC)
	meta := ClusterMeta{ClusterID: "cluster-a"}
	index := newTestAttentionIndex(meta, func() time.Time { return now })
	t.Cleanup(index.stopForTest)
	kustomization := resourcekind.Identity{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Kind: "Kustomization", Resource: "kustomizations", Namespaced: true}
	release := resourcekind.Identity{Group: "helm.toolkit.fluxcd.io", Version: "v2", Kind: "HelmRelease", Resource: "helmreleases", Namespaced: true}
	repository := resourcekind.Identity{Group: "source.toolkit.fluxcd.io", Version: "v1", Kind: "GitRepository", Resource: "gitrepositories", Namespaced: true}
	fixture := func(identity resourcekind.Identity, conditions ...map[string]any) *unstructured.Unstructured {
		object := attentionControllerFixture(now, identity.Group, identity.Kind, "flux-system", "Ready", "True", "Succeeded")
		object.SetAPIVersion(identity.Group + "/" + identity.Version)
		if len(conditions) > 0 {
			list := make([]any, len(conditions))
			for index, condition := range conditions {
				list[index] = condition
			}
			require.NoError(t, unstructured.SetNestedSlice(object.Object, list, "status", "conditions"))
		}
		return object
	}
	condition := func(kind, status, reason string) map[string]any {
		return map[string]any{"type": kind, "status": status, "reason": reason}
	}
	suspended := fixture(release)
	require.NoError(t, unstructured.SetNestedField(suspended.Object, true, "spec", "suspend"))

	for _, test := range []struct {
		name     string
		identity resourcekind.Identity
		object   *unstructured.Unstructured
		cause    string
		severity AttentionSeverity
	}{
		{"failed", kustomization, fixture(kustomization, condition("Ready", "False", "ReconciliationFailed")), "flux-not-ready", AttentionSeverityError},
		{"stalled", repository, fixture(repository, condition("Stalled", "True", "InvalidURL"), condition("Ready", "False", "InvalidURL")), "flux-not-ready", AttentionSeverityError},
		{"suspended", release, suspended, "flux-suspended", AttentionSeverityInfo},
		{"reconciling", kustomization, fixture(kustomization, condition("Reconciling", "True", "Progressing"), condition("Ready", "Unknown", "Progressing")), "", ""},
		{"ready", repository, fixture(repository), "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			index.ReplaceReportedStatuses([]objectcatalog.ReportedStatus{attentionControllerStatus(t, meta, test.identity, test.object)})
			rows := index.Snapshot()
			if test.cause == "" {
				require.Empty(t, rows)
				return
			}
			require.Len(t, rows, 1)
			require.Equal(t, test.identity.Kind, rows[0].Ref.Kind)
			require.Equal(t, []string{test.cause}, attentionCauseTypes(rows[0].Causes))
			require.Equal(t, test.severity, rows[0].Severity)
		})
	}
}
