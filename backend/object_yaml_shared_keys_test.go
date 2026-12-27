package backend

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/mergepatch"
	"k8s.io/client-go/applyconfigurations"
	kubescheme "k8s.io/client-go/kubernetes/scheme"
)

// Kubernetes keeps two entries with the same number or name in these lists, but
// a strategic merge patch finds an entry by that alone. Each case is a list as
// the edit began, as the user left it, and as it is live, then what must be
// stored. "same" in place of the live list means nobody else changed it.
var sharedKeyEdits = []struct {
	name, list               string
	began, mine, live, saved string
	clash                    bool
}{
	{
		name: "edit of one Service port", list: "service ports",
		began: `[{name: udp, port: 53, protocol: UDP, targetPort: 5353}, {name: tcp, port: 53, protocol: TCP, targetPort: 5354}]`,
		mine:  `[{name: udp, port: 53, protocol: UDP, targetPort: 5353}, {name: tcp, port: 53, protocol: TCP, targetPort: 6000}]`,
		live:  "same",
		saved: `[{name: udp, port: 53, protocol: UDP, targetPort: 5353}, {name: tcp, port: 53, protocol: TCP, targetPort: 6000}]`,
	},
	{
		name: "their change to the other port", list: "service ports",
		began: `[{name: udp, port: 53, protocol: UDP, targetPort: 5353}, {name: tcp, port: 53, protocol: TCP, targetPort: 5354}]`,
		mine:  `[{name: udp, port: 53, protocol: UDP, targetPort: 5353}, {name: tcp, port: 53, protocol: TCP, targetPort: 6000}]`,
		live:  `[{name: udp, port: 53, protocol: UDP, targetPort: 7000}, {name: tcp, port: 53, protocol: TCP, targetPort: 5354}]`,
		saved: `[{name: udp, port: 53, protocol: UDP, targetPort: 7000}, {name: tcp, port: 53, protocol: TCP, targetPort: 6000}]`,
	},
	{
		name: "their change to another field of the same port", list: "service ports",
		began: `[{name: udp, port: 53, protocol: UDP}, {name: tcp, port: 53, protocol: TCP, targetPort: 5354}]`,
		mine:  `[{name: udp, port: 53, protocol: UDP}, {name: tcp, port: 53, protocol: TCP, targetPort: 6000}]`,
		live:  `[{name: udp, port: 53, protocol: UDP}, {name: tcp, port: 53, protocol: TCP, targetPort: 5354, nodePort: 30053}]`,
		saved: `[{name: udp, port: 53, protocol: UDP}, {name: tcp, port: 53, protocol: TCP, targetPort: 6000, nodePort: 30053}]`,
	},
	{
		name: "both changed the same field", list: "service ports", clash: true,
		began: `[{name: udp, port: 53, protocol: UDP}, {name: tcp, port: 53, protocol: TCP, targetPort: 5354}]`,
		mine:  `[{name: udp, port: 53, protocol: UDP}, {name: tcp, port: 53, protocol: TCP, targetPort: 6000}]`,
		live:  `[{name: udp, port: 53, protocol: UDP}, {name: tcp, port: 53, protocol: TCP, targetPort: 7000}]`,
		saved: `[{name: udp, port: 53, protocol: UDP}, {name: tcp, port: 53, protocol: TCP, targetPort: 6000}]`,
	},
	{
		name: "they added the port that shares the number", list: "service ports",
		began: `[{name: tcp, port: 53, protocol: TCP, targetPort: 5354}]`,
		mine:  `[{name: tcp, port: 53, protocol: TCP, targetPort: 6000}]`,
		live:  `[{name: udp, port: 53, protocol: UDP}, {name: tcp, port: 53, protocol: TCP, targetPort: 5354}]`,
		saved: `[{name: udp, port: 53, protocol: UDP}, {name: tcp, port: 53, protocol: TCP, targetPort: 6000}]`,
	},
	{
		name: "each added a port with the same number", list: "service ports",
		began: `[{name: web, port: 80, protocol: TCP}]`,
		mine:  `[{name: web, port: 80, protocol: TCP}, {name: udp, port: 53, protocol: UDP}]`,
		live:  `[{name: web, port: 80, protocol: TCP}, {name: tcp, port: 53, protocol: TCP, targetPort: 5353}]`,
		saved: `[{name: web, port: 80, protocol: TCP}, {name: tcp, port: 53, protocol: TCP, targetPort: 5353}, {name: udp, port: 53, protocol: UDP}]`,
	},
	{
		name: "protocol of a single port changed beside their change to it", list: "service ports",
		began: `[{name: web, port: 80, protocol: TCP}, {name: udp, port: 53, protocol: UDP}, {name: tcp, port: 53, protocol: TCP}]`,
		mine:  `[{name: web, port: 80, protocol: SCTP}, {name: udp, port: 53, protocol: UDP}, {name: tcp, port: 53, protocol: TCP}]`,
		live:  `[{name: web, port: 80, protocol: TCP, nodePort: 30080}, {name: udp, port: 53, protocol: UDP}, {name: tcp, port: 53, protocol: TCP}]`,
		saved: `[{name: web, port: 80, protocol: SCTP, nodePort: 30080}, {name: udp, port: 53, protocol: UDP}, {name: tcp, port: 53, protocol: TCP}]`,
	},
	{
		name: "container port added", list: "container ports",
		began: `[{containerPort: 53, protocol: TCP}]`,
		mine:  `[{containerPort: 53, protocol: TCP}, {containerPort: 53, protocol: UDP}]`,
		live:  "same",
		saved: `[{containerPort: 53, protocol: TCP}, {containerPort: 53, protocol: UDP}]`,
	},
	{
		name: "protocol left out means TCP", list: "container ports",
		began: `[{containerPort: 53, protocol: TCP, name: tcp}]`,
		mine:  `[{containerPort: 53, protocol: UDP}, {containerPort: 53, name: dns}]`,
		live:  `[{containerPort: 53, protocol: TCP, name: tcp, hostPort: 53}]`,
		saved: `[{containerPort: 53, protocol: UDP}, {containerPort: 53, name: dns, hostPort: 53}]`,
	},
	{
		name: "container port deleted, one they added kept", list: "container ports",
		began: `[{containerPort: 53, protocol: UDP}, {containerPort: 53, protocol: TCP}]`,
		mine:  `[{containerPort: 53, protocol: UDP}]`,
		live:  `[{containerPort: 53, protocol: UDP}, {containerPort: 53, protocol: TCP}, {containerPort: 80, protocol: TCP}]`,
		saved: `[{containerPort: 53, protocol: UDP}, {containerPort: 80, protocol: TCP}]`,
	},
	{
		name: "the port they deleted stays deleted", list: "container ports",
		began: `[{containerPort: 53, protocol: UDP}, {containerPort: 53, protocol: TCP}, {containerPort: 80, protocol: TCP}]`,
		mine:  `[{containerPort: 53, protocol: UDP}, {containerPort: 53, protocol: TCP, name: dns}, {containerPort: 80, protocol: TCP}]`,
		live:  `[{containerPort: 53, protocol: UDP}, {containerPort: 53, protocol: TCP}]`,
		saved: `[{containerPort: 53, protocol: UDP}, {containerPort: 53, protocol: TCP, name: dns}]`,
	},
	{
		name: "spread constraint edited", list: "spread constraints",
		began: `[{topologyKey: zone, whenUnsatisfiable: DoNotSchedule, maxSkew: 1}, {topologyKey: zone, whenUnsatisfiable: ScheduleAnyway, maxSkew: 1}]`,
		mine:  `[{topologyKey: zone, whenUnsatisfiable: DoNotSchedule, maxSkew: 1}, {topologyKey: zone, whenUnsatisfiable: ScheduleAnyway, maxSkew: 5}]`,
		live:  "same",
		saved: `[{topologyKey: zone, whenUnsatisfiable: DoNotSchedule, maxSkew: 1}, {topologyKey: zone, whenUnsatisfiable: ScheduleAnyway, maxSkew: 5}]`,
	},
	{
		name: "repeated environment variable edited", list: "environment",
		began: `[{name: MODE, value: a}, {name: MODE, value: b}]`,
		mine:  `[{name: MODE, value: a}, {name: MODE, value: c}]`,
		live:  "same",
		saved: `[{name: MODE, value: a}, {name: MODE, value: c}]`,
	},
	{
		// Kubernetes expands $(BASE) only when BASE comes earlier in the list. It
		// stores entries that share a key next to each other.
		name: "a variable they added before the one that uses it", list: "environment",
		began: `[{name: MODE, value: a}, {name: URL, value: "$(BASE)/x"}, {name: MODE, value: b}]`,
		mine:  `[{name: MODE, value: a}, {name: URL, value: "$(BASE)/x"}, {name: MODE, value: c}]`,
		live:  `[{name: MODE, value: a}, {name: BASE, value: http}, {name: URL, value: "$(BASE)/x"}, {name: MODE, value: b}]`,
		saved: `[{name: MODE, value: a}, {name: MODE, value: c}, {name: BASE, value: http}, {name: URL, value: "$(BASE)/x"}]`,
	},
	{
		name: "variables they added first, where the edit deleted one", list: "environment",
		began: `[{name: OLD, value: o}, {name: URL, value: "$(BASE)/x"}, {name: MODE, value: a}, {name: MODE, value: b}]`,
		mine:  `[{name: URL, value: "$(BASE)/x"}, {name: MODE, value: a}, {name: MODE, value: b}]`,
		live:  `[{name: HOST, value: h}, {name: OLD, value: o}, {name: BASE, value: "$(HOST)"}, {name: URL, value: "$(BASE)/x"}, {name: MODE, value: a}, {name: MODE, value: b}]`,
		saved: `[{name: HOST, value: h}, {name: BASE, value: "$(HOST)"}, {name: URL, value: "$(BASE)/x"}, {name: MODE, value: a}, {name: MODE, value: b}]`,
	},
	{
		// The last of several entries with one name is the one that counts.
		name: "a repeat they added first, beside an edit of another variable", list: "environment",
		began: `[{name: URL, value: u}, {name: MODE, value: a}, {name: MODE, value: b}]`,
		mine:  `[{name: URL, value: edited}, {name: MODE, value: a}, {name: MODE, value: b}]`,
		live:  `[{name: MODE, value: first}, {name: URL, value: u}, {name: MODE, value: a}, {name: MODE, value: b}]`,
		saved: `[{name: MODE, value: first}, {name: MODE, value: a}, {name: MODE, value: b}, {name: URL, value: edited}]`,
	},
	{
		name: "a repeat they added before the only one, beside an edit of another variable", list: "environment",
		began: `[{name: URL, value: u}, {name: MODE, value: a}]`,
		mine:  `[{name: URL, value: edited}, {name: MODE, value: a}]`,
		live:  `[{name: MODE, value: added}, {name: URL, value: u}, {name: MODE, value: a}]`,
		saved: `[{name: MODE, value: added}, {name: MODE, value: a}, {name: URL, value: edited}]`,
	},
	{
		name: "a variable they added after the repeat it uses, where the edit deleted the other", list: "environment",
		began: `[{name: MODE, value: a}, {name: URL, value: u}, {name: MODE, value: b}]`,
		mine:  `[{name: URL, value: u}, {name: MODE, value: b}]`,
		live:  `[{name: MODE, value: a}, {name: URL, value: u}, {name: MODE, value: b}, {name: COPY, value: "$(MODE)/x"}]`,
		saved: `[{name: URL, value: u}, {name: MODE, value: b}, {name: COPY, value: "$(MODE)/x"}]`,
	},
	{
		name: "the edit deleted one repeat and changed the other", list: "environment",
		began: `[{name: MODE, value: a}, {name: URL, value: u}, {name: MODE, valueFrom: {configMapKeyRef: {name: m, key: k}}}]`,
		mine:  `[{name: URL, value: edited}, {name: MODE, valueFrom: {configMapKeyRef: {name: mine, key: k}}}]`,
		live:  `[{name: MODE, value: a}, {name: URL, value: u}, {name: MODE, valueFrom: {configMapKeyRef: {name: m, key: theirs}}}]`,
		saved: `[{name: URL, value: edited}, {name: MODE, valueFrom: {configMapKeyRef: {name: mine, key: theirs}}}]`,
	},
	{
		name: "a repeat they added last, where the edit moved another variable up", list: "environment",
		began: `[{name: MODE, value: a}, {name: MODE, value: b}, {name: URL, value: u}]`,
		mine:  `[{name: MODE, value: a}, {name: URL, value: u}, {name: MODE, value: b}]`,
		live:  `[{name: MODE, value: a}, {name: MODE, value: b}, {name: URL, value: u}, {name: MODE, value: last}]`,
		saved: `[{name: MODE, value: a}, {name: MODE, value: b}, {name: MODE, value: last}, {name: URL, value: u}]`,
	},
	{
		name: "each deleted another repeat", list: "environment",
		began: `[{name: MODE, value: a}, {name: URL, value: u}, {name: MODE, value: b}]`,
		mine:  `[{name: URL, value: u}, {name: MODE, value: b}]`,
		live:  `[{name: MODE, value: a}, {name: URL, value: u}]`,
		saved: `[{name: URL, value: u}]`,
	},
	{
		name: "each added a different repeat", list: "environment",
		began: `[{name: MODE, value: a}]`,
		mine:  `[{name: MODE, value: a}, {name: MODE, value: mine}]`,
		live:  `[{name: MODE, value: a}, {name: MODE, valueFrom: {secretKeyRef: {name: s, key: k}}}]`,
		saved: `[{name: MODE, value: a}, {name: MODE, valueFrom: {secretKeyRef: {name: s, key: k}}}, {name: MODE, value: mine}]`,
	},
	{
		name: "both removed one of two equal variables and they added another", list: "environment",
		began: `[{name: A, value: "1"}, {name: A, value: "1"}]`,
		mine:  `[{name: A, value: "1"}]`,
		live:  `[{name: B, value: "1"}, {name: A, value: "1"}]`,
		saved: `[{name: B, value: "1"}, {name: A, value: "1"}]`,
	},
	{
		name: "each removed the other of two equal variables", list: "environment",
		began: `[{name: A, value: "1"}, {name: C, value: c}, {name: A, value: "1"}]`,
		mine:  `[{name: C, value: c}, {name: A, value: "1"}]`,
		live:  `[{name: A, value: "1"}, {name: C, value: c}]`,
		saved: `[{name: C, value: c}, {name: A, value: "1"}]`,
	},
	{
		name: "removal of one of two equal variables while they changed one", list: "environment", clash: true,
		began: `[{name: A, value: "3"}, {name: A, value: "3"}]`,
		mine:  `[{name: A, value: "3"}]`,
		live:  `[{name: A, value: "1"}, {name: A, value: "3"}]`,
		saved: `[{name: A, value: "3"}]`,
	},
	{
		name: "change of one of two equal variables while they removed one", list: "environment", clash: true,
		began: `[{name: A, value: "3"}, {name: A, value: "3"}]`,
		mine:  `[{name: A, value: "1"}, {name: A, value: "3"}]`,
		live:  `[{name: A, value: "3"}]`,
		saved: `[{name: A, value: "1"}, {name: A, value: "3"}]`,
	},
	{
		name: "each removed another of two equal variables around a different value", list: "environment",
		began: `[{name: A, value: "1"}, {name: A, value: "2"}, {name: A, value: "1"}]`,
		mine:  `[{name: A, value: "2"}, {name: A, value: "1"}]`,
		live:  `[{name: A, value: "1"}, {name: A, value: "2"}]`,
		saved: `[{name: A, value: "2"}]`,
	},
}

func sharedKeyObject(t *testing.T, list, items string) (schema.GroupVersionKind, string, []string) {
	t.Helper()
	switch list {
	case "service ports":
		return schema.GroupVersionKind{Version: "v1", Kind: "Service"},
			"apiVersion: v1\nkind: Service\nmetadata: {name: demo, namespace: default}\nspec:\n  ports: " + items + "\n",
			[]string{"spec", "ports"}
	case "spread constraints":
		return schema.GroupVersionKind{Version: "v1", Kind: "Pod"},
			"apiVersion: v1\nkind: Pod\nmetadata: {name: demo, namespace: default}\nspec:\n  topologySpreadConstraints: " + items + "\n",
			[]string{"spec", "topologySpreadConstraints"}
	}
	field := map[string]string{"container ports": "ports", "environment": "env"}[list]
	require.NotEmpty(t, field)
	return schema.GroupVersionKind{Version: "v1", Kind: "Pod"},
		"apiVersion: v1\nkind: Pod\nmetadata: {name: demo, namespace: default}\nspec:\n  containers:\n" +
			"    - {name: other, image: other:v1}\n    - {name: app, image: app:v1, " + field + ": " + items + "}\n",
		[]string{"spec", "containers", "app", field}
}

// listAt reads the list at path as JSON; a step into containers picks one by name.
func listAt(t *testing.T, obj *unstructured.Unstructured, path []string) string {
	t.Helper()
	var node interface{} = obj.Object
	for _, step := range path {
		if items, ok := node.([]interface{}); ok {
			node = nil
			for _, item := range items {
				if fields, ok := item.(map[string]interface{}); ok && fields["name"] == step {
					node = item
				}
			}
			continue
		}
		fields, ok := node.(map[string]interface{})
		require.True(t, ok, "nothing at %v", path)
		node = fields[step]
	}
	encoded, err := json.Marshal(node)
	require.NoError(t, err)
	return string(encoded)
}

func TestEditsToEntriesThatShareAKey(t *testing.T) {
	for _, tc := range sharedKeyEdits {
		if tc.live == "same" {
			tc.live = tc.began
		}
		gvk, began, path := sharedKeyObject(t, tc.list, tc.began)
		_, mine, _ := sharedKeyObject(t, tc.list, tc.mine)
		_, live, _ := sharedKeyObject(t, tc.list, tc.live)
		_, saved, _ := sharedKeyObject(t, tc.list, tc.saved)
		want := listAt(t, mustParseYAML(t, saved), path)

		t.Run("save: "+tc.name, func(t *testing.T) {
			patch, _, err := buildKubectlEditPatch(gvk, mustParseYAML(t, began), mustParseYAML(t, mine), mustParseYAML(t, live))
			require.NoError(t, err)
			patchMeta, err := strategicPatchMeta(gvk)
			require.NoError(t, err)
			stored, err := applyReloadMergePatch(mustParseYAML(t, live), patch, patchMeta)
			require.NoError(t, err)
			require.JSONEq(t, want, listAt(t, stored, path))
		})
		t.Run("merge: "+tc.name, func(t *testing.T) {
			merged, err := mergeReloadDraft(t, gvk, began, mine, live)
			if tc.clash {
				require.True(t, mergepatch.IsConflict(err), "expected a merge conflict, got %v", err)
				return
			}
			require.NoError(t, err)
			require.JSONEq(t, want, listAt(t, merged, path))
		})
	}
}

const dnsPorts = "[{containerPort: 53, protocol: UDP}, {containerPort: 53, protocol: TCP}]"

func podWithContainers(t *testing.T, containers string) *unstructured.Unstructured {
	t.Helper()
	return mustParseYAML(t, "apiVersion: v1\nkind: Pod\nmetadata: {name: demo, namespace: default}\nspec:\n  containers:\n"+containers)
}

// The server refuses a patch whose containers are out of order.
func TestEditsToAPortThatSharesItsNumberAndALaterContainer(t *testing.T) {
	gvk := schema.GroupVersionKind{Version: "v1", Kind: "Pod"}
	began := podWithContainers(t, "    - {name: dns, image: dns:v1, ports: "+dnsPorts+"}\n    - {name: app, image: app:v1}\n")
	mine := podWithContainers(t, "    - {name: dns, image: dns:v1, ports: [{containerPort: 53, protocol: UDP}, {containerPort: 53, protocol: TCP, name: tcp}]}\n    - {name: app, image: app:v2}\n")
	patchMeta, err := strategicPatchMeta(gvk)
	require.NoError(t, err)

	patch, _, err := buildKubectlEditPatch(gvk, began, mine, began)
	require.NoError(t, err)
	stored, err := applyReloadMergePatch(began, patch, patchMeta)
	require.NoError(t, err)
	require.Equal(t, mine.Object["spec"], stored.Object["spec"])

	patch, _, err = buildReloadMergePatch(gvk, began, mine, began)
	require.NoError(t, err)
	merged, err := applyReloadMergePatch(began, patch, patchMeta)
	require.NoError(t, err)
	require.Equal(t, mine.Object["spec"], merged.Object["spec"])
}

// Merging must not bring back a container someone else removed as only its ports.
func TestReloadMergeOfAPortInARemovedContainerConflicts(t *testing.T) {
	gvk := schema.GroupVersionKind{Version: "v1", Kind: "Pod"}
	app := "    - {name: app, image: app:v1}\n"
	began := podWithContainers(t, app+"    - {name: dns, image: dns:v1, ports: "+dnsPorts+"}\n")
	for name, ports := range map[string]string{
		"port added":   "[{containerPort: 53, protocol: UDP}, {containerPort: 53, protocol: TCP}, {containerPort: 53, protocol: SCTP}]",
		"port deleted": "[{containerPort: 53, protocol: UDP}]",
	} {
		t.Run(name, func(t *testing.T) {
			mine := podWithContainers(t, app+"    - {name: dns, image: dns:v1, ports: "+ports+"}\n")
			_, _, err := buildReloadMergePatch(gvk, began, mine, podWithContainers(t, app))
			require.True(t, mergepatch.IsConflict(err), "expected a merge conflict, got %v", err)
		})
	}
}

// containerWithVariables is a Pod whose container has the variables NAME=value.
func containerWithVariables(variables [][2]string) *unstructured.Unstructured {
	env := make([]interface{}, len(variables))
	for index, variable := range variables {
		env[index] = map[string]interface{}{"name": variable[0], "value": variable[1]}
	}
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]interface{}{"name": "demo", "namespace": "default"},
		"spec": map[string]interface{}{"containers": []interface{}{
			map[string]interface{}{"name": "app", "image": "app:v1", "env": env},
		}},
	}}
}

// The memory for pairing the entries of a long list must not grow with its square:
// one repeated name in 10,000 variables took 1.6 GB, and the app can run out.
func TestMergingALongListWithARepeatedEntryNeedsLittleMemory(t *testing.T) {
	const count = 10_000
	variables := make([][2]string, count)
	for index := range variables {
		variables[index] = [2]string{fmt.Sprintf("V%d", index), "began"}
	}
	variables[1][0] = "V0"
	mine, live := slices.Clone(variables), slices.Clone(variables)
	mine[0][1], live[count-1][1] = "mine", "live"
	base, edited, stored := containerWithVariables(variables), containerWithVariables(mine), containerWithVariables(live)
	schema, err := strategicPatchMeta(schema.GroupVersionKind{Version: "v1", Kind: "Pod"})
	require.NoError(t, err)

	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	require.NoError(t, mergeSharedKeyLists(base.Object, edited.Object, stored.Object, schema))
	runtime.ReadMemStats(&after)

	require.Less(t, (after.TotalAlloc-before.TotalAlloc)>>20, uint64(100), "MiB allocated")
	variables[0][1], variables[count-1][1] = "mine", "live"
	want := asFields(asItems(asFields(containerWithVariables(variables).Object["spec"])["containers"])[0])["env"]
	merged := asItems(asFields(asItems(asFields(edited.Object["spec"])["containers"])[0])["env"])
	require.Equal(t, want, merged[:count])
}

// Pairing repeats by their content takes too long when there are very many. Such a
// list still has to be saved, without dropping what someone else changed unnoticed.
func TestAListOfVeryManyRepeatsIsMergedAsOneValue(t *testing.T) {
	gvk := schema.GroupVersionKind{Version: "v1", Kind: "Pod"}
	variables := make([][2]string, 3_000)
	for index := range variables {
		variables[index] = [2]string{"SAME", fmt.Sprint(index)}
	}
	mine, live := slices.Clone(variables), slices.Clone(variables)
	mine[7][1], live[2_000][1] = "mine", "live"

	patch, patchMeta, err := buildReloadMergePatch(gvk, containerWithVariables(variables), containerWithVariables(mine), containerWithVariables(variables))
	require.NoError(t, err)
	merged, err := applyReloadMergePatch(containerWithVariables(variables), patch, patchMeta)
	require.NoError(t, err)
	require.Equal(t, containerWithVariables(mine).Object["spec"], merged.Object["spec"])

	_, _, err = buildReloadMergePatch(gvk, containerWithVariables(variables), containerWithVariables(mine), containerWithVariables(live))
	require.True(t, mergepatch.IsConflict(err), "expected a merge conflict, got %v", err)
}

// An unfinished entry is the user's to correct: the error must say which one it
// is, and must count as a mistake in the YAML, not as a failure of the app.
func TestAnUnfinishedListEntryIsRefusedByName(t *testing.T) {
	const onePort, twoPorts = "{containerPort: 80}", "{containerPort: 53, protocol: UDP}, {containerPort: 53, protocol: TCP}"
	for _, tc := range []struct{ name, began, added, entry string }{
		{"empty", onePort, "null", "Entry 2 of"},
		{"a word without its value", onePort, "containerPort", "Entry 2 of"},
		{"no port number", onePort, "{name: dns}", "Entry 2 of"},
		{"empty beside ports that share a number", twoPorts, "null", "Entry 3 of"},
		{"a word beside ports that share a number", twoPorts, "containerPort", "Entry 3 of"},
		{"no port number beside ports that share one", twoPorts, "{name: dns}", "Entry 3 of"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gvk, began, _ := sharedKeyObject(t, "container ports", "["+tc.began+"]")
			_, mine, _ := sharedKeyObject(t, "container ports", "["+tc.began+", "+tc.added+"]")

			_, _, saveErr := buildKubectlEditPatch(gvk, mustParseYAML(t, began), mustParseYAML(t, mine), mustParseYAML(t, began))
			_, mergeErr := mergeReloadDraft(t, gvk, began, mine, began)
			for _, err := range []error{saveErr, mergeErr} {
				require.ErrorContains(t, err, tc.entry+" spec.containers[app].ports")
				require.ErrorContains(t, err, "containerPort")
				status := errorstatus.Classify(err)
				require.Equal(t, errorstatus.CategoryValidation, status.Category)
				require.True(t, status.Expected, "must not be reported as an app failure")
			}
		})
	}
}

// Status is the server's; a merge leaves out what the draft says about it.
func TestReloadMergeLeavesOutStatusEntriesThatShareAKey(t *testing.T) {
	node := func(second string) string {
		return "apiVersion: v1\nkind: Node\nmetadata: {name: demo}\nstatus:\n" +
			"  addresses: [{type: InternalIP, address: 10.0.0.1}, {type: InternalIP, address: \"" + second + "\"}]\n"
	}
	merged, err := mergeReloadDraft(t, schema.GroupVersionKind{Version: "v1", Kind: "Node"}, node("fd00::1"), node("fd00::2"), node("fd00::1"))
	require.NoError(t, err)
	require.JSONEq(t, `[{"type":"InternalIP","address":"10.0.0.1"},{"type":"InternalIP","address":"fd00::1"}]`,
		listAt(t, merged, []string{"status", "addresses"}))
}

// The table of second keys must match what Kubernetes itself uses, so a new
// release that lets more lists share a key fails here.
func TestSecondItemKeysMatchKubernetes(t *testing.T) {
	typed, err := applyconfigurations.NewTypeConverter(kubescheme.Scheme).ObjectToTyped(&corev1.Pod{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
	})
	require.NoError(t, err)
	// The API server's field schema, by type and field: the keys of each keyed list.
	listKeys := map[string][]string{}
	for _, definition := range typed.Schema().Types {
		if definition.Map == nil {
			continue
		}
		for _, field := range definition.Map.Fields {
			if list := field.Type.Inlined.List; list != nil {
				listKeys[definition.Name+"."+field.Name] = list.Keys
			}
		}
	}

	found := map[string]string{}
	seen := map[reflect.Type]bool{}
	var visit func(kind reflect.Type)
	visit = func(kind reflect.Type) {
		for kind.Kind() == reflect.Pointer || kind.Kind() == reflect.Slice || kind.Kind() == reflect.Map {
			kind = kind.Elem()
		}
		if kind.Kind() != reflect.Struct || seen[kind] {
			return
		}
		seen[kind] = true
		for i := range kind.NumField() {
			field := kind.Field(i)
			if field.Name == "Status" {
				continue // Not editable.
			}
			visit(field.Type)
			mergeKey := field.Tag.Get("patchMergeKey")
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			owner := strings.ReplaceAll(strings.Replace(kind.PkgPath(), "k8s.io/", "io.k8s.", 1), "/", ".") + "." + kind.Name()
			for _, key := range listKeys[owner+"."+name] {
				if mergeKey != "" && key != mergeKey {
					found[mergeKey] = key
				}
			}
		}
	}
	for _, kind := range kubescheme.Scheme.AllKnownTypes() {
		visit(kind)
	}

	want := map[string]string{}
	for mergeKey, second := range secondItemKeys {
		want[mergeKey] = second.field
	}
	require.Equal(t, want, found)
}

func mustParseYAML(t *testing.T, content string) *unstructured.Unstructured {
	t.Helper()
	obj, err := parseYAMLToUnstructured(content)
	require.NoError(t, err)
	return obj
}

// The save itself: a second port with the same number, and another edit beside it.
func TestApplyObjectYamlAddsAPortThatSharesItsNumber(t *testing.T) {
	app, dynamicClient, clusterID := setupYAMLTestApp(t)
	gvr := appsv1.SchemeGroupVersion.WithResource("deployments")
	withPorts := func(yaml, ports string) string {
		return strings.Replace(yaml, "        - name: app\n", fmt.Sprintf("        - name: app\n          ports: %s\n", ports), 1)
	}
	resource := dynamicClient.Resource(gvr).Namespace("default")
	live, err := resource.Get(context.Background(), "demo", metav1.GetOptions{})
	require.NoError(t, err)
	containers, _, err := unstructured.NestedSlice(live.Object, "spec", "template", "spec", "containers")
	require.NoError(t, err)
	containers[0].(map[string]interface{})["ports"] = []interface{}{
		map[string]interface{}{"containerPort": int64(53), "protocol": "TCP"},
	}
	require.NoError(t, unstructured.SetNestedSlice(live.Object, containers, "spec", "template", "spec", "containers"))
	require.NoError(t, dynamicClient.Tracker().Update(gvr, live, "default"))

	req := ownershipRequest(withPorts(ownershipEditedYAML(), "[{containerPort: 53, protocol: TCP}, {containerPort: 53, protocol: UDP}]"))
	req.BaseYAML = withPorts(baseYAML(), "[{containerPort: 53, protocol: TCP}]")
	_, err = app.ApplyObjectYaml(clusterID, req)
	require.NoError(t, err)

	stored, err := resource.Get(context.Background(), "demo", metav1.GetOptions{})
	require.NoError(t, err)
	require.JSONEq(t, `[{"containerPort":53,"protocol":"TCP"},{"containerPort":53,"protocol":"UDP"}]`,
		listAt(t, stored, []string{"spec", "template", "spec", "containers", "app", "ports"}))
	replicas, _, _ := unstructured.NestedInt64(stored.Object, "spec", "replicas")
	require.Equal(t, int64(5), replicas)
}
