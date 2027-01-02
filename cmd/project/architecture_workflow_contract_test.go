package main

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const independentCheck = "go test ./cmd/project -run '^Test(Architecture|DarwinGoChecks)' -count=1"

func TestArchitectureGuardsRejectDryRuns(t *testing.T) {
	require.True(t, executesShell([]string{"errexit", "pipefail"}))
	for _, option := range []string{"n", "noexec"} {
		require.False(t, executesShell([]string{"errexit", option}))
	}
	require.Equal(t, "go vet ./...", normalizeCheckCommand(map[string]any{"cmd": "go vet ./...", "silent": true}))
	require.NotEqual(t, "go vet ./...", normalizeCheckCommand(map[string]any{"cmd": "go vet ./...", "ignore_error": true}))
	require.NotEqual(t, map[string]any{"task": "qc:lint"}, normalizeCheckCommand(map[string]any{"cmd": "echo", "task": "qc:lint"}))
}

// An optional job is harmless unless a mandatory check waits for that job.
func TestArchitectureGuardsRequireExecutedChecks(t *testing.T) {
	const command = "wails3 task qc:architecture"
	workflow := readWorkflow(t, "checks.yml")
	check := workflow.Jobs["frontend"]
	check.ContinueOnError = "false"
	check.If = "success()"
	workflow.Jobs["frontend"] = check
	require.Contains(t, requiredCheckCommands(t, workflow), command)
	workflow.Jobs["preview"] = releaseWorkflowJob{If: "github.event_name == 'push'"}
	require.Contains(t, requiredCheckCommands(t, workflow), command)
	check.Needs = []string{"preview"}
	workflow.Jobs["frontend"] = check
	require.NotContains(t, requiredCheckCommands(t, workflow), command)
}

func TestArchitectureGuardsCheckWailsIndependently(t *testing.T) {
	workflow := readWorkflow(t, "checks.yml")
	backend := workflow.Jobs["backend"]
	require.Contains(t, backend.checkedCommands("backend"), independentCheck)
	for _, step := range backend.Steps {
		if strings.TrimSpace(step.Run) == independentCheck {
			delete(step.Env, "GOFLAGS")
		}
	}
	require.NotContains(t, backend.checkedCommands("backend"), independentCheck, "the independent check must clear inherited Go test filters")
}

func TestArchitectureGuardsCoverDefaultPREvents(t *testing.T) {
	workflow := readWorkflow(t, "checks.yml")
	events := workflow.On.Events
	events["pull_request"] = map[string]any{"types": []any{"opened", "synchronize", "reopened"}}
	require.True(t, checksAllChanges(events))
	events["pull_request"] = map[string]any{"types": []any{"opened", "reopened"}}
	require.False(t, checksAllChanges(events), "new commits must be checked")
}

func TestExplicitFullGoFlagsStillExerciseEveryCase(t *testing.T) {
	for _, flag := range []string{"-short=false", "-n=false", "-c=false", "-tags=", "-run=.", "-skip=^$"} {
		require.False(t, narrowsGoTests(flag), flag)
	}
	for _, flag := range []string{"-short", "-c=true", "-run=TestOnly", "-skip=.", "-tags=headless"} {
		require.True(t, narrowsGoTests(flag), flag)
	}
}

// Wails merges global env and vars even from namespaced platform taskfiles.
// The same file is often included by more than one platform.
func readCheckTasks(t *testing.T, file string, seen map[string]bool) map[string]yaml.Node {
	t.Helper()
	if seen[file] {
		return nil
	}
	seen[file] = true
	require.True(t, filepath.IsLocal(file), "check taskfiles must be part of the repository")
	var taskfile struct {
		Set      []string
		Env      map[string]string
		Dotenv   []string
		Vars     map[string]any
		Includes map[string]string
		Tasks    map[string]yaml.Node
	}
	require.NoError(t, yaml.Unmarshal(readTestFileBytes(t, repositoryPath(file)), &taskfile))
	require.True(t, checksWorkingTree("", taskfile.Env), "%s environment changes the required checks", file)
	require.Empty(t, taskfile.Dotenv, "%s can override the required checks through local dotenv files", file)
	if file == "Taskfile.yml" {
		require.True(t, executesShell(taskfile.Set), "the task runner must execute commands")
	} else {
		require.NotContains(t, taskfile.Vars, "DARWIN_CGO_ENV", "%s overrides the project Go command prefix", file)
	}
	for _, include := range taskfile.Includes {
		readCheckTasks(t, filepath.Join(filepath.Dir(file), include), seen)
	}
	return taskfile.Tasks
}

// Comparing the two lists alone would miss a guard removed from both at once.
func TestArchitectureChecksCannotDisappearFromBothGates(t *testing.T) {
	tasks := readCheckTasks(t, "Taskfile.yml", make(map[string]bool))
	commands := func(name string) []any {
		t.Helper()
		// Keep YAML task references distinct from shell strings. Wails runs cmd
		// in preference to task when a mapping accidentally contains both.
		var task struct {
			Set         []string
			Dir         string
			Env         map[string]string
			Dotenv      []string
			Vars        map[string]any
			Cmds        []any
			IgnoreError bool `yaml:"ignore_error"`
			Platforms   []string
			Status      []string
			Sources     []any
		}
		node := tasks[name]
		require.NoError(t, node.Decode(&task), name)
		expectedDir := "."
		if name == "qc:knip" {
			expectedDir = "frontend"
		}
		require.Equal(t, expectedDir, filepath.Clean(task.Dir), name)
		require.True(t, executesShell(task.Set), "%s must execute commands", name)
		require.True(t, checksWorkingTree("", task.Env), "%s must run the full checks in the current checkout", name)
		require.Empty(t, task.Dotenv, "%s must not inherit local configuration", name)
		require.NotContains(t, task.Vars, "DARWIN_CGO_ENV", "%s overrides the project Go command prefix", name)
		require.False(t, task.IgnoreError, "%s must propagate failures", name)
		require.Empty(t, task.Platforms, "%s must run on every platform", name)
		require.Empty(t, task.Status, "%s must run unconditionally", name)
		require.Empty(t, task.Sources, "%s must run on the current checkout", name)
		for n, cmd := range task.Cmds {
			task.Cmds[n] = normalizeCheckCommand(cmd)
		}
		return task.Cmds
	}
	release := commands("qc:prerelease")
	workflow := readWorkflow(t, "checks.yml")
	ci := requiredCheckCommands(t, workflow)

	// A task name alone tells us nothing about what it still runs.
	for name, expected := range releaseCommands() {
		require.Contains(t, release, map[string]any{"task": name}, "keep %s in the prerelease gate", name)
		require.Contains(t, ci, "wails3 task "+name)
		if name == "qc:architecture" {
			require.Equal(t, expected, commands(name), "lint and type checks must precede the runner")
		} else {
			require.Subset(t, commands(name), expected, name)
		}
	}
	require.Subset(t, commands("test:windows"), []any{
		"go test ./backend/internal/filetransfer ./backend/internal/systemmemory -count=1",
		"go test ./internal/updatetemp ./internal/updateidentity ./internal/windowsinstall ./backend -run Windows -count=1",
	})
	requireCISetup(t, workflow)

	// Fixture tests alone cannot detect a nested command that stops checking
	// the actual tree, such as running tsc with --noCheck.
	var pkg struct{ Scripts map[string]string }
	require.NoError(t, json.Unmarshal(readTestFileBytes(t, repositoryPath("frontend", "package.json")), &pkg))
	require.NotRegexp(t, `(?im)^\s*["']?script-shell["']?\s*=`, readTestFile(t, repositoryPath("frontend", ".npmrc")),
		"npm must execute the check scripts using the standard shell")
	for task, script := range map[string]string{"qc:lint": "check", "qc:typecheck": "typecheck"} {
		require.Contains(t, commands(task), "npm --prefix frontend run "+script, task)
	}
	for script, command := range map[string]string{
		"check":                            "biome check . && npm run check:error-reporting-boundaries && npm run check:biome-suppressions",
		"check:error-reporting-boundaries": "node scripts/check-error-reporting-boundaries.mjs",
		"check:biome-suppressions":         "node scripts/check-biome-suppressions.mjs",
		"typecheck":                        "tsc --noEmit",
		"test":                             "vitest run",
	} {
		require.Equal(t, command, pkg.Scripts[script], "npm run %s", script)
	}
}

func checksWorkingTree(dir string, env map[string]string) bool {
	for key, value := range env {
		switch strings.ToUpper(strings.ReplaceAll(key, "-", "_")) {
		case "BIOME_CONFIG_PATH", "BIOME_BINARY", "NPM_CONFIG_SCRIPT_SHELL":
			return false
		case "GOFLAGS":
			if narrowsGoTests(value) {
				return false
			}
		}
	}
	return filepath.Clean(dir) == "."
}

func TestArchitectureCIRequiresTheProposedChangesForEveryPR(t *testing.T) {
	workflow := readWorkflow(t, "checks.yml")
	frontend := workflow.Jobs["frontend"]
	checkout := slices.IndexFunc(frontend.Steps, func(step releaseWorkflowStep) bool {
		return strings.HasPrefix(step.Uses, "actions/checkout@")
	})
	require.GreaterOrEqual(t, checkout, 0)
	options := frontend.Steps[checkout].With
	require.NotNil(t, options)
	const gate = "wails3 task qc:architecture"
	options["fetch-depth"] = "0"
	require.Contains(t, requiredCheckCommands(t, workflow), gate, "a full checkout also has the base")
	options["ref"] = "main"
	require.NotContains(t, requiredCheckCommands(t, workflow), gate, "checking main ignores the proposed changes")
	delete(options, "ref")
	workflow.On.Events["pull_request"] = map[string]any{"paths": []any{"frontend/**"}}
	require.NotContains(t, requiredCheckCommands(t, workflow), gate, "a backend-only PR must run the gate")
}

func TestArchitectureChecksRejectReducedExecutionScope(t *testing.T) {
	workflow := readWorkflow(t, "checks.yml")
	frontend := workflow.Jobs["frontend"]
	const gate = "wails3 task qc:architecture"
	index := slices.IndexFunc(frontend.Steps, func(step releaseWorkflowStep) bool { return strings.TrimSpace(step.Run) == gate })
	require.GreaterOrEqual(t, index, 0)
	env := frontend.Steps[index].Env
	require.NotNil(t, env)
	env["GOFLAGS"] = "-mod=readonly -count=1"
	require.Contains(t, requiredCheckCommands(t, workflow), gate)
	for _, flags := range []string{"-mod=readonly -skip=Deployment", "-tags=headless", "-n", "-c", "-count=0"} {
		env["GOFLAGS"] = flags
		require.NotContains(t, requiredCheckCommands(t, workflow), gate, "%s can omit required Go cases", flags)
	}
	delete(env, "GOFLAGS")
	env["npm_config_script_shell"] = "/usr/bin/true"
	require.NotContains(t, requiredCheckCommands(t, workflow), gate, "npm must execute the selected scripts")
	delete(env, "npm_config_script_shell")
	env["BIOME_CONFIG_PATH"] = "./minimal"
	require.NotContains(t, requiredCheckCommands(t, workflow), gate, "lint must load the checked-in rules")
	delete(env, "BIOME_CONFIG_PATH")
	frontend.Defaults = map[string]map[string]string{"run": {"working-directory": "baseline"}}
	workflow.Jobs["frontend"] = frontend
	require.NotContains(t, requiredCheckCommands(t, workflow), gate, "a second checkout cannot stand in for the PR")
}

// A check that runs only locally or on a tag push lets a broken change merge and
// stop the release after its tag exists.
func TestPullRequestsRunEveryPrereleaseCheck(t *testing.T) {
	workflow := readWorkflow(t, "checks.yml")
	runs := requiredCheckCommands(t, workflow)
	for _, command := range taskCommands(t, repositoryPath("Taskfile.yml"), "qc:prerelease") {
		check := strings.TrimPrefix(command, "task: ")
		if check == "qc:lint-fix" {
			continue // It rewrites files before qc:lint, which reports what it would change.
		}
		require.Contains(t, runs, "wails3 task "+check)
	}
}

// set: [noexec] and its short form parse every shell command successfully
// without executing it. This affects Wails tasks even when cmds is unchanged.
func executesShell(options []string) bool {
	return !slices.Contains(options, "n") && !slices.Contains(options, "noexec")
}

// Wails gives cmd precedence over task. Only normalize the unambiguous
// unconditional forms, allowing display metadata and explicit fail-closed flags.
func normalizeCheckCommand(value any) any {
	fields, ok := value.(map[string]any)
	if !ok {
		if text, ok := value.(string); ok {
			return strings.TrimSpace(text)
		}
		return value
	}
	for key, option := range fields {
		switch key {
		case "silent", "task", "cmd":
		case "ignore_error":
			if option != false {
				return value
			}
		default:
			return value
		}
	}
	if cmd, ok := fields["cmd"].(string); ok && cmd != "" {
		return strings.TrimSpace(cmd)
	}
	if task, ok := fields["task"].(string); ok {
		return map[string]any{"task": task}
	}
	return value
}

func releaseCommands() map[string][]any {
	return map[string][]any{
		"qc:architecture": {
			map[string]any{"task": "qc:lint"},
			map[string]any{"task": "qc:typecheck"},
			"{{.DARWIN_CGO_ENV}}node frontend/scripts/check-architecture.mjs go test -json -count=1",
		},
		"test:race": {
			"{{.DARWIN_CGO_ENV}}go test ./... -race",
			"go test -race -tags=headless ./backend ./cmd/engine-check -run 'Headless|EngineDiscovery'",
		},
		"test:frontend": {"npm --prefix frontend run test"},
		"qc:docs":       {"go test ./cmd/project -run '^(TestRepositoryMarkdownLinks|TestMarkdownLinks.*)$' -count=1"},
		"qc:file-names": {"go run ./cmd/project file-names"},
		"qc:fmt":        {"go run ./cmd/project fmt"},
		"qc:bindings":   {"go run ./cmd/project bindings"},
		"qc:vet":        {"go vet ./...", "staticcheck ./..."},
		"qc:knip":       {"npx knip"},
		"qc:trivy":      {"trivy fs --exit-code 1 --severity CRITICAL,HIGH ."},
	}
}

// GOFLAGS also applies to go test. Check the effective value, since an
// explicit false for a boolean flag leaves the full suite enabled.
func narrowsGoTests(flags string) bool {
	for _, flag := range strings.Fields(flags) {
		name, value, _ := strings.Cut(strings.Trim(flag, `"'`), "=")
		if reducesSuite(strings.TrimPrefix(strings.TrimLeft(name, "-"), "test."), value) {
			return true
		}
	}
	return strings.Contains(flags, "{{")
}

func reducesSuite(name, value string) bool {
	switch name {
	case "n", "c", "short":
		enabled, err := strconv.ParseBool(value)
		return err != nil || enabled
	case "run":
		return value != "" && value != "." && value != ".*"
	case "skip":
		return value != "" && value != "^$"
	case "list", "exec", "overlay", "tags":
		return value != ""
	case "count":
		count, err := strconv.ParseUint(value, 0, 64)
		return err != nil || count == 0
	}
	return false
}

func checkShell(shell string) bool {
	return shell == "" || shell == "bash" || shell == "sh"
}

func mandatoryCheck(condition, optional string) bool {
	condition = strings.TrimSpace(condition)
	switch optional {
	case "", "false", "${{ false }}":
		return condition == "" || condition == "success()" || condition == "${{ success() }}" || condition == "true"
	}
	return false
}

func (step releaseWorkflowStep) mandatory() bool {
	return mandatoryCheck(step.If, step.ContinueOnError) && checkShell(step.Shell) &&
		checksWorkingTree(step.WorkingDirectory, step.Env)
}

func (step releaseWorkflowStep) checksOutProposal() bool {
	options := step.With
	return step.Uses != "" && step.mandatory() &&
		(options["ref"] == "" || options["ref"] == "${{ github.sha }}") &&
		(options["repository"] == "" || options["repository"] == "${{ github.repository }}") &&
		filepath.Clean(options["path"]) == "." && options["sparse-checkout"] == ""
}

func comparesPRBase(job string, checkout, step releaseWorkflowStep) bool {
	depth, err := strconv.Atoi(checkout.With["fetch-depth"])
	return job == "frontend" && step.Env["ARCHITECTURE_BASE"] == "${{ github.event.pull_request.base.sha }}" &&
		err == nil && (depth == 0 || depth >= 2)
}

func (step releaseWorkflowStep) clearsGoFlags() bool {
	value, present := step.Env["GOFLAGS"]
	return present && value == ""
}

func (job releaseWorkflowJob) checkedCommands(name string) []string {
	var runs []string
	var checkout releaseWorkflowStep
	for _, step := range job.Steps {
		if strings.HasPrefix(step.Uses, "actions/checkout@") {
			checkout = step
		}
		if !checkout.checksOutProposal() || step.Run == "" || !step.mandatory() {
			continue
		}
		command := strings.TrimPrefix(strings.TrimSpace(step.Run), "dbus-run-session -- ")
		if command == independentCheck && !step.clearsGoFlags() {
			continue
		}
		if command == "wails3 task qc:architecture" && !comparesPRBase(name, checkout, step) {
			continue
		}
		runs = append(runs, command)
	}
	return runs
}

// If any dependency is skipped, GitHub skips its dependents too. An
// unrelated conditional job does not weaken required checks.
func (workflow releaseWorkflowDefinition) mandatoryJob(name string, path []string) bool {
	job, ok := workflow.Jobs[name]
	if !ok || slices.Contains(path, name) || !mandatoryCheck(job.If, job.ContinueOnError) {
		return false
	}
	for _, dep := range job.Needs {
		if !workflow.mandatoryJob(dep, append(path, name)) {
			return false
		}
	}
	defaults := job.Defaults["run"]
	return checkShell(defaults["shell"]) && checksWorkingTree(defaults["working-directory"], job.Env)
}

func checksAllChanges(events map[string]any) bool {
	// An omitted types list on pull_request means these three events.
	for event, key := range map[string]string{"pull_request": "types", "push": "branches"} {
		spec, ok := events[event]
		if !ok {
			return false
		}
		if spec == nil {
			continue
		}
		filters, ok := spec.(map[string]any)
		if !ok || !unfilteredTrigger(filters, key) {
			return false
		}
	}
	return true
}

func unfilteredTrigger(filters map[string]any, key string) bool {
	if len(filters) == 0 {
		return true
	}
	list, ok := filters[key].([]any)
	if !ok || len(filters) != 1 {
		return false
	}
	if key == "types" {
		return slices.Contains(list, "opened") && slices.Contains(list, "synchronize") && slices.Contains(list, "reopened")
	}
	return slices.Contains(list, "main") && !slices.ContainsFunc(list, func(entry any) bool {
		name, ok := entry.(string)
		return !ok || strings.HasPrefix(name, "!")
	})
}

func requiredCheckCommands(t *testing.T, workflow releaseWorkflowDefinition) []string {
	t.Helper()
	defaults := workflow.Defaults["run"]
	if !checksAllChanges(workflow.On.Events) || !checkShell(defaults["shell"]) || !checksWorkingTree(defaults["working-directory"], workflow.Env) {
		return nil
	}
	var runs []string
	for name, job := range workflow.Jobs {
		if workflow.mandatoryJob(name, nil) {
			runs = append(runs, job.checkedCommands(name)...)
		}
	}
	return runs
}

func requireCISetup(t *testing.T, workflow releaseWorkflowDefinition) {
	t.Helper()
	commands := func(name string) []string {
		require.True(t, workflow.mandatoryJob(name, nil), "%s must run for every change", name)
		return workflow.Jobs[name].checkedCommands(name)
	}
	backend := commands("backend")
	// A global noexec in the Taskfile would also skip the tests that detect it.
	require.Contains(t, backend, independentCheck)
	// A build regenerates the bindings. Checking them after it always passes.
	bindings := slices.Index(backend, "wails3 task qc:bindings")
	require.GreaterOrEqual(t, bindings, 0)
	require.Less(t, bindings, slices.Index(backend, "wails3 build"))
	frontend := commands("frontend")
	install := slices.Index(frontend, "npm --prefix frontend ci --ignore-scripts")
	require.GreaterOrEqual(t, install, 0)
	require.Less(t, install, slices.Index(frontend, "wails3 task qc:architecture"))
	// Windows code compiles elsewhere but only runs on Windows.
	require.Contains(t, workflow.Jobs["windows"].RunsOn, "windows")
	require.Contains(t, commands("windows"), "wails3 task test:windows")
}
