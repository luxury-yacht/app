package kindtest

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

type scriptFixture struct {
	test  *testing.T
	root  string
	bin   string
	shell string
}

type cliCall struct {
	Command string
	Args    []string
	Input   string
}

func newScriptFixture(test *testing.T) *scriptFixture {
	test.Helper()
	if runtime.GOOS == "windows" {
		test.Skip("Kind development scripts require a Unix shell")
	}
	fixture := &scriptFixture{test: test, root: test.TempDir(), shell: "bash"}
	fixture.bin = filepath.Join(fixture.root, "bin")
	require.NoError(test, os.MkdirAll(fixture.bin, 0o700))
	require.NoError(test, os.MkdirAll(filepath.Join(fixture.root, ".kube"), 0o700))
	executable, err := os.Executable()
	require.NoError(test, err)
	for _, command := range []string{"kind", "kubectl", "helm"} {
		wrapper := fmt.Sprintf("#!/bin/sh\nexec '%s' -test.run=^TestKindCLIHelper$ -- %s \"$@\"\n", strings.ReplaceAll(executable, "'", "'\\''"), command)
		require.NoError(test, os.WriteFile(filepath.Join(fixture.bin, command), []byte(wrapper), 0o700))
	}
	for _, script := range []string{"clusters.sh", "restricted.sh", "workloads.sh", "common.sh"} {
		content, err := os.ReadFile(script)
		require.NoError(test, err)
		content = []byte(strings.ReplaceAll(string(content), "${HOME}", fixture.root))
		require.NoError(test, os.WriteFile(filepath.Join(fixture.root, script), content, 0o600))
	}
	require.NoError(test, os.CopyFS(filepath.Join(fixture.root, "clusters"), os.DirFS("clusters")))
	return fixture
}

func (fixture *scriptFixture) run(script string, args ...string) error {
	fixture.test.Helper()
	command := exec.Command(fixture.shell, append([]string{filepath.Join(fixture.root, script)}, args...)...)
	command.Env = append(os.Environ(), "PATH="+fixture.bin+string(os.PathListSeparator)+os.Getenv("PATH"), "LY_KIND_TEST_ROOT="+fixture.root, "GORACE=atexit_sleep_ms=0")
	output, err := command.CombinedOutput()
	fixture.test.Logf("%s %s: %s", script, strings.Join(args, " "), output)
	return err
}

func (fixture *scriptFixture) write(path, content string) {
	fixture.test.Helper()
	fullPath := filepath.Join(fixture.root, path)
	require.NoError(fixture.test, os.MkdirAll(filepath.Dir(fullPath), 0o700))
	require.NoError(fixture.test, os.WriteFile(fullPath, []byte(content), 0o600))
}

func (fixture *scriptFixture) calls() []cliCall {
	fixture.test.Helper()
	content, err := os.ReadFile(filepath.Join(fixture.root, "calls"))
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(fixture.test, err)
	var calls []cliCall
	for _, line := range strings.Split(strings.TrimSpace(string(content)), "\n") {
		var call cliCall
		require.NoError(fixture.test, json.Unmarshal([]byte(line), &call))
		calls = append(calls, call)
	}
	return calls
}

func TestClustersPreserveCredentialsThroughRepeatedLifecycle(test *testing.T) {
	fixture := newScriptFixture(test)
	fixture.write(".kube/config", "personal credentials")
	fixture.write(".kube/restricted-cluster", "restricted credentials")
	fixture.write(".kube.luxury-yacht-test/config", "older backup")
	for _, action := range []string{"stop", "start", "start", "stop", "stop"} {
		require.NoError(test, fixture.run("clusters.sh", action))
		for path, expected := range map[string]string{
			".kube/config":                   "personal credentials",
			".kube/restricted-cluster":       "restricted credentials",
			".kube.luxury-yacht-test/config": "older backup",
		} {
			content, err := os.ReadFile(filepath.Join(fixture.root, path))
			require.NoError(test, err)
			require.Equal(test, expected, string(content))
		}
	}
	for _, filename := range []string{"dev-stg-clusters", "prod-clusters"} {
		require.NoFileExists(test, filepath.Join(fixture.root, ".kube", filename))
	}
	for _, call := range fixture.calls() {
		if call.Command == "kind" && slices.Contains(call.Args, "delete") {
			require.Contains(test, call.Args, "--kubeconfig")
		}
	}
}

func TestClusterStartupReconcilesExistingKubeconfigs(test *testing.T) {
	for _, existingConfig := range []bool{false, true} {
		test.Run(strconv.FormatBool(existingConfig), func(test *testing.T) {
			fixture := newScriptFixture(test)
			for _, cluster := range []string{"dev-cluster", "stg-cluster", "prod-cluster"} {
				fixture.write("cluster-"+cluster, "")
			}
			if existingConfig {
				fixture.write(".kube/dev-stg-clusters", "dev-cluster\nstg-cluster\n")
				fixture.write(".kube/prod-clusters", "prod-cluster\n")
			}
			require.NoError(test, fixture.run("clusters.sh", "start"))
			for filename, expected := range map[string][]string{
				"dev-stg-clusters": {"dev-cluster", "stg-cluster"},
				"prod-clusters":    {"prod-cluster"},
			} {
				content, err := os.ReadFile(filepath.Join(fixture.root, ".kube", filename))
				require.NoError(test, err)
				require.ElementsMatch(test, expected, strings.Fields(string(content)))
			}
		})
	}
}

func TestClusterStartupResumesAfterMetricsFailure(test *testing.T) {
	fixture := newScriptFixture(test)
	fixture.write(".kube/config", "personal credentials")
	fixture.write("fail-metrics", "")
	require.Error(test, fixture.run("clusters.sh", "start"))
	require.NoError(test, os.Remove(filepath.Join(fixture.root, "fail-metrics")))
	require.NoError(test, fixture.run("clusters.sh", "start"))
	var patched []string
	for _, call := range fixture.calls() {
		if call.Command == "kubectl" && slices.Contains(call.Args, "patch") {
			patched = append(patched, option(call.Args, "--context"))
		}
	}
	require.ElementsMatch(test, []string{"dev-cluster", "stg-cluster", "prod-cluster"}, patched)
}

func TestClusterDiscoveryFailurePreservesKubeconfigs(test *testing.T) {
	for _, script := range []string{"clusters.sh", "restricted.sh"} {
		test.Run(script, func(test *testing.T) {
			fixture := newScriptFixture(test)
			fixture.write("fail-clusters", "")
			fixture.write(".kube/dev-stg-clusters", "test credentials")
			fixture.write(".kube/restricted-cluster", "restricted credentials")
			for _, action := range []string{"start", "stop"} {
				require.Error(test, fixture.run(script, action))
				require.FileExists(test, filepath.Join(fixture.root, ".kube/dev-stg-clusters"))
				require.FileExists(test, filepath.Join(fixture.root, ".kube/restricted-cluster"))
			}
			for _, call := range fixture.calls() {
				require.Equal(test, "kind", call.Command)
				require.Equal(test, []string{"get", "clusters"}, call.Args)
			}
		})
	}
}

func TestClusterDeletionFailurePreservesCredentials(test *testing.T) {
	for _, scenario := range []struct {
		script     string
		cluster    string
		kubeconfig string
	}{
		{"clusters.sh", "dev-cluster", "dev-stg-clusters"},
		{"restricted.sh", "restricted-cluster", "restricted-cluster-admin"},
	} {
		test.Run(scenario.script, func(test *testing.T) {
			fixture := newScriptFixture(test)
			fixture.write("cluster-"+scenario.cluster, "")
			fixture.write(".kube/"+scenario.kubeconfig, "cluster credentials")
			fixture.write("fail-delete", "")
			require.Error(test, fixture.run(scenario.script, "stop"))
			content, err := os.ReadFile(filepath.Join(fixture.root, ".kube", scenario.kubeconfig))
			require.NoError(test, err)
			require.Equal(test, "cluster credentials", string(content))
			require.FileExists(test, filepath.Join(fixture.root, "cluster-"+scenario.cluster))
		})
	}
}

func TestNamespaceManifestsStayOnTheirSourceCluster(test *testing.T) {
	for _, scenario := range []struct {
		script   string
		args     []string
		contexts []string
	}{
		{"workloads.sh", []string{"install", "all", "--stress-ng"}, []string{"dev-cluster", "stg-cluster", "prod-cluster"}},
		{"restricted.sh", []string{"start"}, []string{"restricted-cluster-admin"}},
	} {
		test.Run(scenario.script, func(test *testing.T) {
			fixture := newScriptFixture(test)
			require.NoError(test, fixture.run(scenario.script, scenario.args...))
			generated := map[string]string{}
			applied := map[string]string{}
			contexts := map[string]bool{}
			for _, call := range fixture.calls() {
				context := option(call.Args, "--context")
				kubeconfig := option(call.Args, "--kubeconfig")
				if call.Command == "kubectl" && slices.Contains(call.Args, "create") && slices.Contains(call.Args, "namespace") {
					require.Contains(test, call.Args, "--dry-run=client")
					require.Contains(test, scenario.contexts, context)
					generated[context+"/"+option(call.Args, "namespace")] = kubeconfig
					contexts[context] = true
				}
				if !strings.Contains(call.Input, "kind: Namespace\n") {
					continue
				}
				var namespace struct{ Metadata struct{ Name string } }
				require.NoError(test, yaml.Unmarshal([]byte(call.Input), &namespace))
				applied[context+"/"+namespace.Metadata.Name] = kubeconfig
			}
			require.Len(test, contexts, len(scenario.contexts))
			require.Equal(test, generated, applied)
		})
	}
}

func TestNamespaceGenerationFailureAbortsSetup(test *testing.T) {
	for _, scenario := range []struct {
		script string
		args   []string
	}{
		{"workloads.sh", []string{"install", "dev"}},
		{"restricted.sh", []string{"start"}},
	} {
		test.Run(scenario.script, func(test *testing.T) {
			fixture := newScriptFixture(test)
			fixture.write("fail-namespace-create", "")
			require.Error(test, fixture.run(scenario.script, scenario.args...))
			for _, call := range fixture.calls() {
				require.NotContains(test, call.Args, "upgrade")
				require.NotContains(test, call.Args, "serviceaccount")
			}
		})
	}
}

func TestWorkloadsStressIsOptInAndScoped(test *testing.T) {
	for _, enabled := range []bool{false, true} {
		test.Run(strconv.FormatBool(enabled), func(test *testing.T) {
			fixture := newScriptFixture(test)
			args := []string{"install", "all"}
			if enabled {
				args = append(args, "--stress-ng")
			}
			require.NoError(test, fixture.run("workloads.sh", args...))
			var stressContexts []string
			for _, call := range fixture.calls() {
				if !strings.Contains(call.Input, "name: stress-ng") {
					continue
				}
				var deployment struct {
					Spec struct {
						Template struct {
							Spec struct {
								Containers []struct{ Args []string }
							}
						}
					}
				}
				require.NoError(test, yaml.Unmarshal([]byte(call.Input), &deployment))
				require.Len(test, deployment.Spec.Template.Spec.Containers, 1)
				workers, err := strconv.Atoi(option(deployment.Spec.Template.Spec.Containers[0].Args, "--cpu"))
				require.NoError(test, err)
				require.Positive(test, workers)
				context := option(call.Args, "--context")
				stressContexts = append(stressContexts, context)
				kubeconfig := "dev-stg-clusters"
				if context == "prod-cluster" {
					kubeconfig = "prod-clusters"
				}
				require.Equal(test, filepath.Join(fixture.root, ".kube", kubeconfig), option(call.Args, "--kubeconfig"))
			}
			if enabled {
				require.ElementsMatch(test, []string{"dev-cluster", "stg-cluster", "prod-cluster"}, stressContexts)
			} else {
				require.Empty(test, stressContexts)
				for _, call := range fixture.calls() {
					require.NotContains(test, call.Args, "stress-test")
				}
			}
		})
	}
}

func TestWorkloadUninstallAlwaysRemovesStress(test *testing.T) {
	fixture := newScriptFixture(test)
	require.NoError(test, fixture.run("workloads.sh", "uninstall", "all"))
	var contexts []string
	for _, call := range fixture.calls() {
		if slices.Contains(call.Args, "stress-ng") && slices.Contains(call.Args, "delete") {
			contexts = append(contexts, option(call.Args, "--context"))
		}
	}
	require.ElementsMatch(test, []string{"dev-cluster", "stg-cluster", "prod-cluster"}, contexts)
}

// bestPracticeSample is the part of an applied manifest the Best Practices
// samples are judged by.
type bestPracticeSample struct {
	Kind     string
	Metadata struct {
		Name      string
		Namespace string
		Labels    map[string]string
	}
	Spec struct {
		Replicas   int
		Selector   map[string]any
		Containers []bestPracticeSampleContainer
		Template   struct {
			Metadata struct{ Labels map[string]string }
			Spec     struct {
				Containers []bestPracticeSampleContainer
			}
		}
	}
}

type bestPracticeSampleContainer struct {
	Image           string
	Resources       map[string]any
	SecurityContext struct{ Privileged bool } `yaml:"securityContext"`
	ReadinessProbe  map[string]any            `yaml:"readinessProbe"`
}

func (sample bestPracticeSample) containers() []bestPracticeSampleContainer {
	return append(sample.Spec.Containers, sample.Spec.Template.Spec.Containers...)
}

func appliedBestPracticeSamples(test *testing.T, calls []cliCall) map[string][]bestPracticeSample {
	test.Helper()
	samples := map[string][]bestPracticeSample{}
	for _, call := range calls {
		if !strings.Contains(call.Input, "best-practices") {
			continue
		}
		decoder := yaml.NewDecoder(strings.NewReader(call.Input))
		for {
			var sample bestPracticeSample
			if err := decoder.Decode(&sample); err == io.EOF {
				break
			} else {
				require.NoError(test, err)
			}
			context := option(call.Args, "--context")
			samples[context] = append(samples[context], sample)
		}
	}
	return samples
}

// The Best Practices samples are opt-in and give each selected cluster one
// object per finding the view must show, plus a namespace labelled privileged
// whose privileged workload must show no Security finding.
func TestWorkloadsBestPracticesSamplesAreOptIn(test *testing.T) {
	for _, enabled := range []bool{false, true} {
		test.Run(strconv.FormatBool(enabled), func(test *testing.T) {
			fixture := newScriptFixture(test)
			args := []string{"install", "all"}
			if enabled {
				args = append(args, "--best-practices")
			}
			require.NoError(test, fixture.run("workloads.sh", args...))
			samples := appliedBestPracticeSamples(test, fixture.calls())
			if !enabled {
				require.Empty(test, samples)
				return
			}
			require.ElementsMatch(test, []string{"dev-cluster", "stg-cluster", "prod-cluster"}, slices.Collect(maps.Keys(samples)))
			for context, applied := range samples {
				found := map[string]bool{}
				selected := serviceSelectedApps(applied)
				for _, sample := range applied {
					if sample.Kind == "Namespace" {
						require.Equal(test, "best-practices", sample.Metadata.Labels["luxury-yacht.io/fixture"], sample.Metadata.Name)
					}
					containers := sample.containers()
					switch {
					case sample.Kind == "Namespace" && sample.Metadata.Labels["pod-security.kubernetes.io/enforce"] == "privileged":
						found["privileged namespace"] = true
					case sample.Kind == "DaemonSet" && len(containers) > 0 && containers[0].SecurityContext.Privileged:
						found["privileged DaemonSet"] = true
					case sample.Kind == "Pod" && len(containers) > 0 && len(containers[0].Resources) == 0:
						found["pod with no requests"] = true
					case sample.Kind == "Deployment" && sample.Spec.Replicas > 1 && len(containers) > 0 && containers[0].ReadinessProbe == nil &&
						selected[sample.Spec.Template.Metadata.Labels["app"]]:
						found["replicas behind a Service, no probe or budget"] = true
					case len(containers) > 0 && strings.HasSuffix(containers[0].Image, ":latest"):
						found["latest image"] = true
					}
				}
				require.Equal(test, map[string]bool{
					"privileged namespace": true, "privileged DaemonSet": true, "pod with no requests": true, "latest image": true,
					"replicas behind a Service, no probe or budget": true,
				}, found, context)
				for _, sample := range applied {
					require.NotEqual(test, "PodDisruptionBudget", sample.Kind, context)
				}
			}
		})
	}
}

// serviceSelectedApps are the app labels the samples' Services select.
func serviceSelectedApps(samples []bestPracticeSample) map[string]bool {
	selected := map[string]bool{}
	for _, sample := range samples {
		if app, ok := sample.Spec.Selector["app"].(string); ok && sample.Kind == "Service" {
			selected[app] = true
		}
	}
	return selected
}

func TestWorkloadUninstallOnlyRemovesOwnedBestPracticesNamespaces(test *testing.T) {
	fixture := newScriptFixture(test)
	require.NoError(test, fixture.run("workloads.sh", "uninstall", "all"))
	removed := map[string][]string{}
	for _, call := range fixture.calls() {
		if !slices.Contains(call.Args, "delete") || !slices.Contains(call.Args, "namespace") {
			continue
		}
		require.NotContains(test, call.Args, "best-practices")
		require.NotContains(test, call.Args, "best-practices-privileged")
		if option(call.Args, "--selector") == "luxury-yacht.io/fixture=best-practices" {
			context := option(call.Args, "--context")
			removed[context] = append(removed[context], option(call.Args, "--field-selector"))
		}
	}
	for _, context := range []string{"dev-cluster", "stg-cluster", "prod-cluster"} {
		require.ElementsMatch(test, []string{"metadata.name=best-practices", "metadata.name=best-practices-privileged"}, removed[context], context)
	}
}

func TestWorkloadInstallDoesNotAdoptExistingBestPracticesNamespaces(test *testing.T) {
	for _, owner := range []string{"", "another-fixture", "best-practices"} {
		test.Run("owner="+owner, func(test *testing.T) {
			fixture := newScriptFixture(test)
			fixture.write("best-practices", owner)
			fixture.write("best-practices-privileged", owner)
			err := fixture.run("workloads.sh", "install", "dev", "--best-practices")
			samples := appliedBestPracticeSamples(test, fixture.calls())
			if owner != "best-practices" {
				require.Error(test, err)
				require.Empty(test, samples)
				return
			}
			require.NoError(test, err)
			require.NotEmpty(test, samples["dev-cluster"])
			for _, sample := range samples["dev-cluster"] {
				require.NotEqual(test, "Namespace", sample.Kind, "an existing namespace must not be relabelled")
			}
		})
	}
}

type rbacSample struct {
	Kind     string
	Metadata struct {
		Name      string
		Namespace string
		Labels    map[string]string
	}
	Subjects []struct{ Kind, Name, Namespace string }
	RoleRef  struct{ Kind, Name string } `yaml:"roleRef"`
}

func appliedServiceAccountPermissionSamples(test *testing.T, calls []cliCall) map[string][]rbacSample {
	test.Helper()
	samples := map[string][]rbacSample{}
	for _, call := range calls {
		if !strings.Contains(call.Input, "sa-permissions") {
			continue
		}
		decoder := yaml.NewDecoder(strings.NewReader(call.Input))
		for {
			var sample rbacSample
			if err := decoder.Decode(&sample); err == io.EOF {
				break
			} else {
				require.NoError(test, err)
			}
			context := option(call.Args, "--context")
			samples[context] = append(samples[context], sample)
		}
	}
	return samples
}

// The service account Permissions sample is opt-in and gives each selected
// cluster one account bound from another namespace, through a group, and to a
// role that does not exist. Cluster-scoped objects and namespaces carry the
// fixture label so uninstall removes only what the sample created.
func TestWorkloadsServiceAccountPermissionSampleIsOptIn(test *testing.T) {
	for _, enabled := range []bool{false, true} {
		test.Run(strconv.FormatBool(enabled), func(test *testing.T) {
			fixture := newScriptFixture(test)
			args := []string{"install", "all"}
			if enabled {
				args = append(args, "--service-account-permissions")
			}
			require.NoError(test, fixture.run("workloads.sh", args...))
			samples := appliedServiceAccountPermissionSamples(test, fixture.calls())
			if !enabled {
				require.Empty(test, samples)
				return
			}
			require.ElementsMatch(test, []string{"dev-cluster", "stg-cluster", "prod-cluster"}, slices.Collect(maps.Keys(samples)))
			for context, applied := range samples {
				require.Equal(test, map[string]bool{
					"bound from another namespace": true, "bound through a group": true, "bound to a missing role": true,
				}, serviceAccountBindingCases(test, applied), context)
			}
		})
	}
}

// serviceAccountBindingCases names how the sample binds its one account.
func serviceAccountBindingCases(test *testing.T, applied []rbacSample) map[string]bool {
	test.Helper()
	var account rbacSample
	roles := map[string]bool{}
	for _, sample := range applied {
		switch sample.Kind {
		case "ServiceAccount":
			account = sample
		case "Role":
			roles[sample.Metadata.Namespace+"/"+sample.Metadata.Name] = true
		case "Namespace", "ClusterRole", "ClusterRoleBinding":
			require.Equal(test, "sa-permissions", sample.Metadata.Labels["luxury-yacht.io/fixture"], sample.Metadata.Name)
		}
	}
	require.NotEmpty(test, account.Metadata.Name)
	found := map[string]bool{}
	for _, sample := range applied {
		for _, subject := range sample.Subjects {
			switch {
			case subject.Kind == "ServiceAccount" && subject.Name == account.Metadata.Name &&
				subject.Namespace == account.Metadata.Namespace && sample.Metadata.Namespace != account.Metadata.Namespace &&
				sample.Kind == "RoleBinding":
				found["bound from another namespace"] = true
			case subject.Kind == "Group" && subject.Name == "system:serviceaccounts:"+account.Metadata.Namespace:
				found["bound through a group"] = true
			}
		}
		if sample.Kind == "RoleBinding" && sample.RoleRef.Kind == "Role" && !roles[sample.Metadata.Namespace+"/"+sample.RoleRef.Name] &&
			slices.ContainsFunc(sample.Subjects, func(subject struct{ Kind, Name, Namespace string }) bool {
				return subject.Kind == "ServiceAccount" && subject.Name == account.Metadata.Name
			}) {
			found["bound to a missing role"] = true
		}
	}
	return found
}

func TestWorkloadUninstallRemovesOnlyLabelledServiceAccountPermissionSample(test *testing.T) {
	fixture := newScriptFixture(test)
	require.NoError(test, fixture.run("workloads.sh", "uninstall", "all"))
	namespaces := map[string][]string{}
	clusterScoped := map[string][]string{}
	for _, call := range fixture.calls() {
		if !slices.Contains(call.Args, "delete") || option(call.Args, "--selector") != "luxury-yacht.io/fixture=sa-permissions" {
			continue
		}
		context := option(call.Args, "--context")
		if slices.Contains(call.Args, "namespace") {
			namespaces[context] = append(namespaces[context], option(call.Args, "--field-selector"))
		} else {
			clusterScoped[context] = append(clusterScoped[context], option(call.Args, "delete")+"/"+option(call.Args, "--field-selector"))
		}
	}
	for _, context := range []string{"dev-cluster", "stg-cluster", "prod-cluster"} {
		require.ElementsMatch(test, []string{"metadata.name=sa-permissions", "metadata.name=sa-permissions-other"}, namespaces[context], context)
		require.ElementsMatch(test, []string{"clusterrolebinding/metadata.name=ly-sa-permissions-node-readers", "clusterrole/metadata.name=ly-sa-permissions-node-reader"}, clusterScoped[context], context)
	}
}

func TestWorkloadInstallDoesNotAdoptAnUnownedServiceAccountPermissionNamespace(test *testing.T) {
	fixture := newScriptFixture(test)
	fixture.write("sa-permissions-other", "another-fixture")
	require.Error(test, fixture.run("workloads.sh", "install", "dev", "--service-account-permissions"))
	for _, sample := range appliedServiceAccountPermissionSamples(test, fixture.calls())["dev-cluster"] {
		require.NotContains(test, []string{"RoleBinding", "ClusterRoleBinding"}, sample.Kind, "no binding may be applied")
		require.NotEqual(test, "sa-permissions-other", sample.Metadata.Name, "an existing namespace must not be relabelled")
	}
}

func TestServiceAccountSampleRejectsUnownedClusterRBAC(test *testing.T) {
	for _, name := range []string{"ly-sa-permissions-node-reader", "ly-sa-permissions-node-readers"} {
		test.Run(name, func(test *testing.T) {
			fixture := newScriptFixture(test)
			fixture.write(name, "someone-else")
			require.Error(test, fixture.run("workloads.sh", "install", "dev", "--service-account-permissions"))
			for _, applied := range appliedServiceAccountPermissionSamples(test, fixture.calls())["dev-cluster"] {
				require.NotEqual(test, name, applied.Metadata.Name)
			}
		})
	}
}

func TestServiceAccountSampleDoesNotAdoptConcurrentRBACCreate(test *testing.T) {
	fixture := newScriptFixture(test)
	fixture.write("concurrent-create", "ly-sa-permissions-node-reader")
	require.Error(test, fixture.run("workloads.sh", "install", "dev", "--service-account-permissions"))
	for _, call := range fixture.calls() {
		if strings.Contains(call.Input, "ly-sa-permissions-node-reader") {
			require.NotContains(test, call.Args, "apply")
		}
	}
}

func TestServiceAccountSampleCanReuseOwnedClusterRBAC(test *testing.T) {
	fixture := newScriptFixture(test)
	for _, name := range []string{"ly-sa-permissions-node-reader", "ly-sa-permissions-node-readers"} {
		fixture.write(name, "sa-permissions")
	}
	require.NoError(test, fixture.run("workloads.sh", "install", "dev", "--service-account-permissions"))
	for _, call := range fixture.calls() {
		require.NotContains(test, call.Input, "ly-sa-permissions-node-reader")
	}
}

func TestWorkloadAddonsAreOptInAndScoped(test *testing.T) {
	for _, scenario := range []struct {
		name     string
		flags    []string
		releases []string
	}{
		{name: "defaults"},
		{name: "argocd", flags: []string{"--argocd"}, releases: []string{"argocd"}},
		{name: "external-secrets", flags: []string{"--external-secrets-operator"}, releases: []string{"external-secrets"}},
		{name: "cert-manager", flags: []string{"--cert-manager"}, releases: []string{"cert-manager"}},
		{
			name:     "combined-with-stress",
			flags:    []string{"--cert-manager", "--stress-ng", "--argocd", "--external-secrets-operator", "--argocd"},
			releases: []string{"argocd", "external-secrets", "cert-manager"},
		},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			fixture := newScriptFixture(test)
			fixture.shell = "/bin/bash"
			require.NoError(test, fixture.run("workloads.sh", append([]string{"install", "all"}, scenario.flags...)...))
			for release, chart := range map[string]string{
				"argocd":           "argo/argo-cd",
				"external-secrets": "external-secrets/external-secrets",
				"cert-manager":     "jetstack/cert-manager",
			} {
				var contexts []string
				for _, call := range fixture.calls() {
					if call.Command != "helm" || option(call.Args, "--install") != release {
						continue
					}
					require.Contains(test, call.Args, chart)
					require.Contains(test, call.Args, "upgrade")
					require.Contains(test, call.Args, "--create-namespace")
					require.Equal(test, release, option(call.Args, "--namespace"))
					if release == "cert-manager" {
						require.Equal(test, "crds.enabled=true", option(call.Args, "--set"))
					} else {
						require.NotContains(test, call.Args, "--set")
					}
					context := option(call.Args, "--kube-context")
					contexts = append(contexts, context)
					kubeconfig := "dev-stg-clusters"
					if context == "prod-cluster" {
						kubeconfig = "prod-clusters"
					}
					require.Equal(test, filepath.Join(fixture.root, ".kube", kubeconfig), option(call.Args, "--kubeconfig"))
				}
				if slices.Contains(scenario.releases, release) {
					require.ElementsMatch(test, []string{"dev-cluster", "stg-cluster", "prod-cluster"}, contexts)
				} else {
					require.Empty(test, contexts)
				}
			}
			var repositories []string
			for _, call := range fixture.calls() {
				if call.Command == "helm" && slices.Contains(call.Args, "repo") {
					repositories = append(repositories, option(call.Args, "add"))
				}
			}
			for release, repository := range map[string]string{"argocd": "argo", "external-secrets": "external-secrets", "cert-manager": "jetstack"} {
				require.Equal(test, slices.Contains(scenario.releases, release), slices.Contains(repositories, repository))
			}
			if slices.Contains(scenario.flags, "--stress-ng") {
				var stressCount int
				for _, call := range fixture.calls() {
					if strings.Contains(call.Input, "name: stress-ng") {
						stressCount++
					}
				}
				require.Equal(test, 3, stressCount)
			}
		})
	}
}

func TestWorkloadUninstallRemovesAddonReleasesBeforeNamespaces(test *testing.T) {
	fixture := newScriptFixture(test)
	require.NoError(test, fixture.run("workloads.sh", "uninstall", "all"))
	for _, release := range []string{"argocd", "external-secrets", "cert-manager"} {
		var removedContexts []string
		var deletedNamespaces []string
		for _, call := range fixture.calls() {
			if call.Command == "helm" && option(call.Args, "uninstall") == release {
				require.Equal(test, release, option(call.Args, "--namespace"))
				require.Contains(test, call.Args, "--ignore-not-found")
				removedContexts = append(removedContexts, option(call.Args, "--kube-context"))
			}
			if call.Command == "kubectl" && slices.Contains(call.Args, "delete") && option(call.Args, "namespace") == release {
				require.Contains(test, removedContexts, option(call.Args, "--context"))
				deletedNamespaces = append(deletedNamespaces, option(call.Args, "--context"))
			}
		}
		require.ElementsMatch(test, []string{"dev-cluster", "stg-cluster", "prod-cluster"}, removedContexts)
		require.ElementsMatch(test, removedContexts, deletedNamespaces)
	}
}

func TestWorkloadAddonHelmFailuresAbort(test *testing.T) {
	for _, action := range []string{"install", "uninstall"} {
		test.Run(action, func(test *testing.T) {
			fixture := newScriptFixture(test)
			fixture.write("fail-helm-argocd", "")
			args := []string{action, "dev"}
			if action == "install" {
				args = append(args, "--argocd", "--external-secrets-operator")
			}
			require.Error(test, fixture.run("workloads.sh", args...))
			var attemptedArgocd bool
			for _, call := range fixture.calls() {
				if call.Command == "helm" && slices.Contains(call.Args, "argocd") {
					attemptedArgocd = true
				}
				require.NotContains(test, call.Args, "external-secrets/external-secrets")
				if call.Command == "kubectl" && slices.Contains(call.Args, "delete") {
					require.NotContains(test, call.Args, "argocd")
				}
			}
			require.True(test, attemptedArgocd)
		})
	}
}

func TestWorkloadsRejectInvalidArgumentsBeforeChanges(test *testing.T) {
	for _, args := range [][]string{
		{"install", "dev", "--unknown"},
		{"install", "dev", "unexpected"},
		{"uninstall", "dev", "--stress-ng"},
		{"uninstall", "dev", "--argocd"},
		{"install", "dev", "--cert-manager", "--unknown"},
		{"uninstall", "dev", "--flux"},
	} {
		test.Run(strings.Join(args, " "), func(test *testing.T) {
			fixture := newScriptFixture(test)
			require.Error(test, fixture.run("workloads.sh", args...))
			require.Empty(test, fixture.calls())
		})
	}
}

const fluxInstallURL = "https://github.com/fluxcd/flux2/releases/latest/download/install.yaml"

type fluxSample struct {
	Kind     string
	Metadata struct{ Name, Namespace string }
	Spec     struct {
		Suspend         bool
		Path            string
		TargetNamespace string `yaml:"targetNamespace"`
	}
}

func fluxSamples(test *testing.T, input string) []fluxSample {
	test.Helper()
	var samples []fluxSample
	decoder := yaml.NewDecoder(strings.NewReader(input))
	for {
		var sample fluxSample
		err := decoder.Decode(&sample)
		if err == io.EOF {
			return samples
		}
		require.NoError(test, err)
		samples = append(samples, sample)
	}
}

func TestWorkloadFluxIsOptInScopedAndAppliedAfterItsAPIs(test *testing.T) {
	for _, enabled := range []bool{false, true} {
		test.Run(strconv.FormatBool(enabled), func(test *testing.T) {
			fixture := newScriptFixture(test)
			args := []string{"install", "all"}
			if enabled {
				args = append(args, "--flux")
			}
			require.NoError(test, fixture.run("workloads.sh", args...))
			installedAt := map[string]int{}
			waitedAt := map[string][]int{}
			var sampleContexts []string
			for index, call := range fixture.calls() {
				if call.Command != "kubectl" {
					continue
				}
				context := option(call.Args, "--context")
				if slices.Contains(call.Args, "apply") && option(call.Args, "-f") == fluxInstallURL {
					installedAt[context] = index
				}
				if slices.Contains(call.Args, "wait") {
					waitedAt[context] = append(waitedAt[context], index)
				}
				if !strings.Contains(call.Input, "toolkit.fluxcd.io") {
					continue
				}
				// Flux's kinds exist only once its CRDs are established and its controllers run.
				installed, ok := installedAt[context]
				require.True(test, ok, "Flux samples applied before Flux on %s", context)
				require.GreaterOrEqual(test, len(waitedAt[context]), 2, "Flux samples applied before Flux was ready on %s", context)
				require.Greater(test, waitedAt[context][0], installed)
				kubeconfig := "dev-stg-clusters"
				if context == "prod-cluster" {
					kubeconfig = "prod-clusters"
				}
				require.Equal(test, filepath.Join(fixture.root, ".kube", kubeconfig), option(call.Args, "--kubeconfig"))
				samples := fluxSamples(test, call.Input)
				kinds := map[string]bool{}
				var suspended, missingPath int
				for _, sample := range samples {
					kinds[sample.Kind] = true
					require.Equal(test, "flux-system", sample.Metadata.Namespace)
					if sample.Kind == "Kustomization" || sample.Kind == "HelmRelease" {
						require.Equal(test, "flux-demo", sample.Spec.TargetNamespace)
					}
					if sample.Spec.Suspend {
						suspended++
					}
					if sample.Kind == "Kustomization" && strings.Contains(sample.Spec.Path, "does-not-exist") {
						missingPath++
					}
				}
				for _, kind := range []string{"GitRepository", "OCIRepository", "HelmRepository", "Kustomization", "HelmRelease"} {
					require.True(test, kinds[kind], "Flux samples lack a %s on %s", kind, context)
				}
				require.Equal(test, 1, suspended, "one suspended sample")
				require.Equal(test, 1, missingPath, "one sample that cannot become ready")
				sampleContexts = append(sampleContexts, context)
			}
			if enabled {
				require.ElementsMatch(test, []string{"dev-cluster", "stg-cluster", "prod-cluster"}, sampleContexts)
				for _, call := range fixture.calls() {
					if slices.Contains(call.Args, "create") && option(call.Args, "namespace") == "flux-demo" {
						delete(installedAt, option(call.Args, "--context"))
					}
				}
				require.Empty(test, installedAt, "flux-demo is created on every Flux cluster")
			} else {
				require.Empty(test, installedAt)
				require.Empty(test, sampleContexts)
			}
		})
	}
}

func TestWorkloadUninstallRemovesFluxObjectsBeforeFlux(test *testing.T) {
	for _, installed := range []bool{true, false} {
		test.Run(strconv.FormatBool(installed), func(test *testing.T) {
			fixture := newScriptFixture(test)
			if !installed {
				fixture.write("no-flux", "")
			}
			require.NoError(test, fixture.run("workloads.sh", "uninstall", "all"))
			deployersAt, sourcesAt, controllersAt, demoAt := map[string]int{}, map[string]int{}, map[string]int{}, map[string]int{}
			for index, call := range fixture.calls() {
				if call.Command != "kubectl" || !slices.Contains(call.Args, "delete") {
					continue
				}
				context := option(call.Args, "--context")
				switch {
				case option(call.Args, "-f") == fluxInstallURL:
					require.Contains(test, call.Args, "--ignore-not-found")
					controllersAt[context] = index
				case option(call.Args, "namespace") == "flux-demo":
					demoAt[context] = index
				case slices.ContainsFunc(call.Args, func(arg string) bool { return strings.Contains(arg, "kustomize.toolkit.fluxcd.io") }):
					require.Contains(test, call.Args, "--all-namespaces")
					deployersAt[context] = index
				case slices.ContainsFunc(call.Args, func(arg string) bool { return strings.Contains(arg, "source.toolkit.fluxcd.io") }):
					require.Contains(test, call.Args, "--all-namespaces")
					sourcesAt[context] = index
				}
			}
			contexts := []string{"dev-cluster", "stg-cluster", "prod-cluster"}
			require.ElementsMatch(test, contexts, slices.Collect(maps.Keys(demoAt)))
			if !installed {
				require.Empty(test, deployersAt)
				require.Empty(test, sourcesAt)
				require.Empty(test, controllersAt)
				return
			}
			for _, context := range contexts {
				// Flux's finalizers clear only while its controllers run, so its objects go first.
				require.Less(test, deployersAt[context], sourcesAt[context], context)
				require.Less(test, sourcesAt[context], controllersAt[context], context)
				require.Less(test, controllersAt[context], demoAt[context], context)
			}
		})
	}
}

func TestWorkloadFluxInstallFailureAborts(test *testing.T) {
	fixture := newScriptFixture(test)
	fixture.write("fail-flux", "")
	require.Error(test, fixture.run("workloads.sh", "install", "dev", "--flux"))
	for _, call := range fixture.calls() {
		require.NotContains(test, call.Input, "toolkit.fluxcd.io")
	}
}

func TestRestrictedNamespaceDiscoveryFailureAbortsSetup(test *testing.T) {
	fixture := newScriptFixture(test)
	fixture.write("fail-namespaces", "")
	require.Error(test, fixture.run("restricted.sh", "start"))
	for _, call := range fixture.calls() {
		if slices.Contains(call.Args, "create") {
			require.NotContains(test, call.Args, "rolebinding")
		}
		require.NotContains(test, call.Args, "token")
	}
}

func TestScriptsSupportSystemBash(test *testing.T) {
	for _, script := range []string{"clusters.sh", "workloads.sh"} {
		test.Run(script, func(test *testing.T) {
			fixture := newScriptFixture(test)
			fixture.shell = "/bin/bash"
			args := []string{"start"}
			if script == "workloads.sh" {
				args = []string{"install", "dev"}
			}
			require.NoError(test, fixture.run(script, args...))
		})
	}
}

func TestRestrictedSetupBindsOnlyManagedNamespaces(test *testing.T) {
	fixture := newScriptFixture(test)
	require.NoError(test, fixture.run("restricted.sh", "start"))
	var namespaces []string
	for _, call := range fixture.calls() {
		if slices.Contains(call.Args, "create") && slices.Contains(call.Args, "rolebinding") {
			namespaces = append(namespaces, option(call.Args, "-n"))
			require.Equal(test, "restricted-cluster-admin", option(call.Args, "--context"))
		}
	}
	require.ElementsMatch(test, []string{"kube-system", "test-managed", "test-team"}, namespaces)
}

func TestKindCLIHelper(test *testing.T) {
	root := os.Getenv("LY_KIND_TEST_ROOT")
	if root == "" {
		return
	}
	separator := slices.Index(os.Args, "--")
	call := cliCall{Command: os.Args[separator+1], Args: os.Args[separator+2:]}
	if (slices.Contains(call.Args, "apply") || slices.Contains(call.Args, "create")) && option(call.Args, "-f") == "-" {
		input, err := io.ReadAll(os.Stdin)
		require.NoError(test, err)
		call.Input = string(input)
	}
	log, err := os.OpenFile(filepath.Join(root, "calls"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	require.NoError(test, err)
	require.NoError(test, json.NewEncoder(log).Encode(call))
	require.NoError(test, log.Close())
	if err := handleCLI(root, call); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func option(args []string, name string) string {
	index := slices.Index(args, name)
	if index >= 0 && index+1 < len(args) {
		return args[index+1]
	}
	return ""
}

func handleCLI(root string, call cliCall) error {
	if call.Command == "kind" {
		return handleKind(root, call.Args)
	}
	if call.Command == "helm" && slices.Contains(call.Args, "argocd") {
		if _, err := os.Stat(filepath.Join(root, "fail-helm-argocd")); err == nil {
			return fmt.Errorf("injected Argo CD Helm failure")
		}
	}
	if call.Command != "kubectl" {
		return nil
	}
	args := call.Args
	if slices.Contains(args, "config") {
		return handleKubeconfig(args)
	}
	if slices.Contains(args, "create") && strings.Contains(call.Input, "ly-sa-permissions-node-reader") {
		if _, err := os.Stat(filepath.Join(root, "concurrent-create")); err == nil {
			return fmt.Errorf("AlreadyExists")
		}
	}
	kind := option(args, "get")
	if name := option(args, kind); kind != "" && (strings.HasPrefix(name, "best-practices") ||
		strings.HasPrefix(name, "sa-permissions") || strings.HasPrefix(name, "ly-sa-permissions-")) {
		if owner, err := os.ReadFile(filepath.Join(root, name)); err == nil {
			fmt.Printf("%s:%s", name, owner)
		}
		return nil
	}
	if slices.Contains(args, "create") && slices.Contains(args, "namespace") {
		if _, err := os.Stat(filepath.Join(root, "fail-namespace-create")); err == nil {
			return fmt.Errorf("injected namespace generation failure")
		}
		fmt.Printf("apiVersion: v1\nkind: Namespace\nmetadata:\n  name: %s\n", option(args, "namespace"))
	}
	if slices.Contains(args, "apply") && option(args, "-f") == fluxInstallURL {
		if _, err := os.Stat(filepath.Join(root, "fail-flux")); err == nil {
			return fmt.Errorf("injected Flux install failure")
		}
		return nil
	}
	if slices.Contains(args, "get") && slices.Contains(args, "crd") {
		if _, err := os.Stat(filepath.Join(root, "no-flux")); err == nil {
			return nil
		}
		fmt.Println("customresourcedefinition.apiextensions.k8s.io/kustomizations.kustomize.toolkit.fluxcd.io")
	}
	if slices.Contains(args, "apply") && strings.HasPrefix(option(args, "-f"), "https://") {
		if _, err := os.Stat(filepath.Join(root, "fail-metrics")); err == nil {
			return fmt.Errorf("injected metrics failure")
		}
	}
	if slices.Contains(args, "get") && slices.Contains(args, "namespaces") {
		if _, err := os.Stat(filepath.Join(root, "fail-namespaces")); err == nil {
			return fmt.Errorf("injected namespace listing failure")
		}
		fmt.Print("default\nkube-system\ntest-managed\ntest-team\n")
	}
	if slices.Contains(args, "can-i") && (slices.Contains(args, "namespaces") || option(args, "-n") == "default") {
		return fmt.Errorf("permission denied")
	}
	return nil
}

func handleKind(root string, args []string) error {
	if args[0] == "get" {
		if _, err := os.Stat(filepath.Join(root, "fail-clusters")); err == nil {
			return fmt.Errorf("injected cluster discovery failure")
		}
		clusters, err := filepath.Glob(filepath.Join(root, "cluster-*"))
		if err != nil {
			return err
		}
		for _, cluster := range clusters {
			fmt.Println(strings.TrimPrefix(filepath.Base(cluster), "cluster-"))
		}
		return nil
	}
	name := option(args, "--name")
	marker := filepath.Join(root, "cluster-"+name)
	if args[0] == "delete" {
		if _, err := os.Stat(filepath.Join(root, "fail-delete")); err == nil {
			return fmt.Errorf("injected cluster deletion failure")
		}
		return os.Remove(marker)
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		return err
	}
	config := option(args, "--kubeconfig")
	contexts, _ := os.ReadFile(config)
	context := "kind-" + name
	if !slices.Contains(strings.Fields(string(contexts)), context) {
		contexts = append(contexts, []byte(context+"\n")...)
	}
	return os.WriteFile(config, contexts, 0o600)
}

func handleKubeconfig(args []string) error {
	path := option(args, "--kubeconfig")
	content, _ := os.ReadFile(path)
	contexts := strings.Fields(string(content))
	if slices.Contains(args, "get-contexts") {
		fmt.Print(string(content))
		return nil
	}
	if slices.Contains(args, "delete-context") {
		name := option(args, "delete-context")
		contexts = slices.DeleteFunc(contexts, func(context string) bool { return context == name })
	}
	if slices.Contains(args, "rename-context") {
		previous, next := args[len(args)-2], args[len(args)-1]
		if slices.Contains(contexts, next) {
			return fmt.Errorf("context already exists: %s", next)
		}
		index := slices.Index(contexts, previous)
		if index < 0 {
			return fmt.Errorf("context not found: %s", previous)
		}
		contexts[index] = next
	}
	if slices.Contains(args, "set-context") {
		contexts = append(contexts, option(args, "set-context"))
	}
	return os.WriteFile(path, []byte(strings.Join(contexts, "\n")+"\n"), 0o600)
}
