/*
 * backend/resources/admission/webhooks_test.go
 *
 * Test helpers for admission webhooks.
 * - Provides shared helpers for admission webhook tests.
 */

package admission

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/luxury-yacht/app/backend/internal/applog"
	"github.com/luxury-yacht/app/backend/testsupport"
)

func newAdmissionService(t testing.TB, objects ...runtime.Object) *Service {
	t.Helper()

	runtimeObjects := make([]runtime.Object, len(objects))
	for i, obj := range objects {
		runtimeObjects[i] = obj.DeepCopyObject()
	}

	client := fake.NewClientset(runtimeObjects...)
	deps := testsupport.NewResourceDependencies(
		testsupport.WithDepsKubeClient(client),
		testsupport.WithDepsLogger(applog.Noop),
		testsupport.WithDepsEnsureClient(func(string) error { return nil }),
	)
	return NewService(deps)
}

// "NS: All" for a webhook limited by expressions says it covers namespaces it skips.
func TestWebhookSummaryNamesItsNamespaceExpressions(t *testing.T) {
	expression := func(key, operator string, values ...string) LabelSelectorRequirementFacts {
		return LabelSelectorRequirementFacts{Key: key, Operator: operator, Values: values}
	}
	require.Equal(t, "1 webhook(s), NS: All", summarizeWebhookConfiguration(1, &LabelSelectorFacts{}))
	require.Equal(t, "1 webhook(s), NS: tier=gold, env notin (dev, test), !legacy, team", summarizeWebhookConfiguration(1, &LabelSelectorFacts{
		MatchLabels: map[string]string{"tier": "gold"},
		MatchExpressions: []LabelSelectorRequirementFacts{
			expression("env", "NotIn", "dev", "test"), expression("legacy", "DoesNotExist"), expression("team", "Exists"),
		},
	}))
}

func ptrToInt32(value int32) *int32 {
	return &value
}

func ptrToString(value string) *string {
	return &value
}

type logEntry struct {
	level   string
	message string
}

type capturingLogger struct {
	entries []logEntry
}

func (l *capturingLogger) Debug(msg string, source ...string) {
	l.entries = append(l.entries, logEntry{level: "DEBUG", message: msg})
}

func (l *capturingLogger) Info(msg string, source ...string) {
	l.entries = append(l.entries, logEntry{level: "INFO", message: msg})
}

func (l *capturingLogger) Warn(msg string, source ...string) {
	l.entries = append(l.entries, logEntry{level: "WARN", message: msg})
}

func (l *capturingLogger) Error(msg string, source ...string) {
	l.entries = append(l.entries, logEntry{level: "ERROR", message: msg})
}
