package backend

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/luxury-yacht/app/backend/refresh"
	"github.com/luxury-yacht/app/backend/refresh/snapshot"
	"github.com/luxury-yacht/app/backend/refresh/streammux"
	"github.com/luxury-yacht/app/internal/panelwindow"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const scenarioWindow = "workspace-1"

type workspaceScenario struct {
	ClusterIDs  []string                        `json:"clusterIds"`
	Initial     []streammux.ServerMessage       `json:"initial"`
	Late        []streammux.ServerMessage       `json:"late"`
	Replacement []streammux.ServerMessage       `json:"replacement"`
	Revision    uint64                          `json:"revision"`
	Descriptor  panelwindow.WorkspaceDescriptor `json:"descriptor"`
}

// TestHeadlessWorkspaceScenario also supplies the real JSON frames for the
// renderer test. A late answer is held at the transport boundary until the
// same scope has been opened by a replacement reader.
func TestHeadlessWorkspaceScenario(t *testing.T) {
	pathA, sourceA := engineKubeconfig(t)
	pathB, sourceB := engineKubeconfig(t)
	engine, err := OpenEngine(t.Context(), EngineOptions{ProfileDir: t.TempDir(), KubeconfigPaths: []string{pathA, pathB}})
	require.NoError(t, err)
	t.Cleanup(engine.Close)
	directory := engine.WorkspaceDirectory()
	directory.BeginWorkspacePage(scenarioWindow, 1)
	a, b := kubeconfigSelection{Path: pathA, Context: "test-context"}, kubeconfigSelection{Path: pathB, Context: "test-context"}
	idA, idB := clusterMetaForSelection(a).ID, clusterMetaForSelection(b).ID
	require.NotEqual(t, idA, idB)
	both := []string{a.String(), b.String()}
	selectTabs := func(visible string, tabs []string) {
		t.Helper()
		result := engine.ApplyClusterWorkspace(ClusterWorkspaceCommand{WindowID: scenarioWindow, UpdateSelectedKubeconfigs: true, SelectedKubeconfigs: tabs, VisibleClusterID: visible})
		require.Nil(t, result.Error)
		require.ElementsMatch(t, tabs, result.State.SelectedKubeconfigs)
	}
	selectTabs(idA, both)
	scenario := workspaceScenario{ClusterIDs: []string{idA, idB}}
	old := openScenarioQuery(t, engine, idA, "1", "default")
	peer := openScenarioQuery(t, engine, idB, "peer", "default")
	scenario.Initial = old.start(t, "default")
	peer.start(t, "default")
	retired := scenarioNamespace("retired-only")
	sourceA.Create(t, retired)
	scenario.Late = []streammux.ServerMessage{old.awaitResult(t, "default", "retired-only")}

	selectTabs(idB, []string{b.String()})
	old.awaitType(t, streammux.MessageTypeComplete)
	_, err = engine.ReadSnapshot(t.Context(), "namespaces", refresh.Scope{ClusterID: idA, Selector: refresh.ClusterSelector()})
	require.Error(t, err)
	sourceB.Create(t, scenarioNamespace("sibling-only"))
	peer.awaitResult(t, "default", "sibling-only")

	sourceA.Delete(t, retired)
	sourceA.Create(t, scenarioNamespace("current-only"))
	selectTabs(idA, both)
	next := openScenarioQuery(t, engine, idA, "2", "default", "current-only")
	scenario.Replacement = next.start(t, "default", "current-only")
	sourceB.Create(t, scenarioNamespace("still-here"))
	peer.awaitResult(t, "default", "sibling-only", "still-here")
	scenario.Descriptor = scenarioWorkspaceReload(t, directory, idA, idB)
	scenario.Revision = scenario.Descriptor.State.Revision
	if output := os.Getenv("LY_SCENARIO_OUTPUT"); output != "" {
		data, err := json.Marshal(scenario)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(output, data, 0600))
	}
}

func scenarioNamespace(name string) *corev1.Namespace {
	return &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

func scenarioWorkspaceReload(t *testing.T, directory *panelwindow.WorkspaceDirectory, active, sibling string) panelwindow.WorkspaceDescriptor {
	t.Helper()
	views := &panelwindow.WorkspaceViews{SchemaVersion: 1, Revision: 1, Workspace: "cluster", ActiveGlobalView: "fleet", ActiveClusterID: active, Clusters: []panelwindow.ClusterView{{
		ClusterID: active, Namespace: "current-only",
		Navigation: panelwindow.TabNavigation{ViewType: "namespace", PreviousView: "overview", ActiveNamespaceView: "pods"},
		Sidebar:    &panelwindow.ViewSelection{Type: "namespace", Value: "current-only"},
	}}}
	edit := panelwindow.WorkspaceEdit{Page: 1, Sequence: 1, Views: views, Order: []string{active, sibling}}
	revision, err := directory.ApplyWorkspaceCommand(scenarioWindow, edit)
	require.NoError(t, err)
	before := directory.WorkspaceWindow(scenarioWindow)
	require.Equal(t, revision, before.Revision)
	directory.BeginWorkspacePage(scenarioWindow, 2)
	edit.Sequence++
	edit.Views.ActiveClusterID = sibling
	_, err = directory.ApplyWorkspaceCommand(scenarioWindow, edit)
	require.ErrorIs(t, err, panelwindow.ErrStaleWorkspaceEdit)
	restored := directory.WorkspaceWindow(scenarioWindow)
	require.Equal(t, before, restored)
	require.Equal(t, active, restored.Views.ActiveClusterID)
	require.Equal(t, []string{active, sibling}, restored.ClusterIDs)
	return panelwindow.WorkspaceDescriptor{WindowName: scenarioWindow, State: &restored}
}

type scenarioQuery struct {
	conn    *resourceStreamTestConn
	request streammux.ClientMessage
}

func openScenarioQuery(t *testing.T, engine *HeadlessEngine, id, query string, expected ...string) scenarioQuery {
	t.Helper()
	scope := refresh.Scope{ClusterID: id, Selector: refresh.ClusterSelector()}
	// Membership commits before a connection is ready. Wait for the exact
	// source result, including spill reconciliation on reopen.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		snap, err := engine.ReadSnapshot(t.Context(), "namespaces", scope)
		require.NoError(c, err)
		require.ElementsMatch(c, expected, scenarioNames(snap, id))
	}, 10*time.Second, 20*time.Millisecond)
	ctx, cancel := context.WithCancel(t.Context())
	conn := newResourceStreamTestConn(ctx)
	done := make(chan error, 1)
	go func() { done <- engine.ServeQueryStream(ctx, conn) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(3 * time.Second):
			t.Error("session did not release its query stream")
		}
	})
	request := streammux.ClientMessage{Type: streammux.MessageTypeWatch, QueryID: query, ClusterID: id, Domain: "namespaces", Scope: scope.String()}
	conn.incoming <- request
	return scenarioQuery{conn, request}
}

func (q scenarioQuery) start(t *testing.T, expected ...string) []streammux.ServerMessage {
	t.Helper()
	return []streammux.ServerMessage{q.awaitType(t, streammux.MessageTypeAck), q.awaitResult(t, expected...)}
}

func (q scenarioQuery) awaitType(t *testing.T, kind streammux.MessageType) streammux.ServerMessage {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		msg := q.read(t, deadline)
		if kind == streammux.MessageTypeComplete && msg.Type == streammux.MessageTypeResult {
			continue
		}
		require.Equal(t, kind, msg.Type)
		return msg
	}
}

func (q scenarioQuery) read(t *testing.T, deadline <-chan time.Time) streammux.ServerMessage {
	t.Helper()
	select {
	case msg := <-q.conn.outgoing:
		require.Nil(t, msg.ErrorDetails)
		require.Equal(t, q.request.QueryID, msg.QueryID)
		require.Equal(t, q.request.ClusterID, msg.ClusterID)
		require.Equal(t, q.request.Scope, msg.Scope)
		require.Equal(t, q.request.Domain, msg.Domain)
		return msg
	case <-deadline:
		t.Fatalf("query %s did not deliver the next frame", q.request.QueryID)
		return streammux.ServerMessage{}
	}
}

func (q scenarioQuery) awaitResult(t *testing.T, expected ...string) streammux.ServerMessage {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		msg := q.read(t, deadline)
		require.Equal(t, streammux.MessageTypeResult, msg.Type)
		require.NotNil(t, msg.Result)
		actual := scenarioNames(msg.Result, q.request.ClusterID)
		require.NotEmpty(t, actual)
		for _, name := range actual {
			require.True(t, slices.Contains(expected, name), "unexpected namespace %s", name)
		}
		// A readiness update can deliver the same list before the Kubernetes watch arrives.
		if len(actual) == len(expected) {
			require.ElementsMatch(t, expected, actual)
			return msg
		}
	}
}

func scenarioNames(snap *refresh.Snapshot, id string) []string {
	var names []string
	for _, ns := range snap.Payload.(snapshot.NamespaceSnapshot).Namespaces {
		if ref := ns.Ref; ref.ClusterID != id || ref.Group != "" || ref.Version != "v1" || ref.Kind != "Namespace" {
			return nil
		}
		names = append(names, ns.Ref.Name)
	}
	return names
}
