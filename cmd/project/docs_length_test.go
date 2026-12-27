package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

// docLineLimit is the most lines a durable doc may have. Without a limit the
// docs grow with every feature.
const docLineLimit = 150

// longDocLines are the docs that may stay over the limit, with the most lines
// each may have. Lower a number when its doc gets shorter and drop the entry at
// the limit. Do not raise one or add one to fit new detail: put the detail in a
// code comment or a test.
var longDocLines = map[string]int{
	"docs/architecture/app-preferences.md":       225,
	"docs/architecture/application-lifecycle.md": 521,
	"docs/architecture/best-practices.md":        246,
	"docs/architecture/catalog.md":               416,
	"docs/architecture/data-freshness.md":        303,
	"docs/architecture/data-layer.md":            401,
	"docs/architecture/error-reporting.md":       412,
	"docs/architecture/large-data-query.md":      177,
	"docs/architecture/multi-cluster.md":         443,
	"docs/architecture/namespace-scope.md":       154,
	"docs/architecture/permissions.md":           275,
	"docs/architecture/refresh-system.md":        392,
	"docs/architecture/shared-resource-model.md": 209,
	"docs/architecture/yaml-editing.md":          236,
	"docs/frontend/biome.md":                     187,
	"docs/frontend/custom-resource-views.md":     350,
	"docs/frontend/dockable-panels.md":           331,
	"docs/frontend/gridtable-columns.md":         163,
	"docs/frontend/gridtable-filtering.md":       156,
	"docs/frontend/gridtable-interaction.md":     225,
	"docs/frontend/keyboard.md":                  202,
	"docs/frontend/navigation.md":                255,
	"docs/workflows/application-updates.md":      253,
	"docs/workflows/logs/container-logs.md":      203,
	"docs/workflows/logs/overview.md":            159,
	"docs/workflows/object-map.md":               196,
	"docs/workflows/testing.md":                  211,
}

func TestRepositoryDocLength(t *testing.T) {
	t.Chdir(repositoryPath())
	output, err := commandOutput("git", "ls-files", "--cached", "--others", "--exclude-standard", "--deduplicate", "-z", "--", "docs/*.md")
	require.NoError(t, err)
	docs := slices.DeleteFunc(strings.Split(strings.TrimSuffix(output, "\x00"), "\x00"), func(name string) bool {
		return strings.HasPrefix(name, "docs/plans/") || strings.HasPrefix(name, "docs/release/")
	})
	require.NotEmpty(t, docs)
	for _, problem := range docLengthProblems(os.DirFS("."), docs, longDocLines) {
		t.Error(problem)
	}
}

// docLengthProblems reports the docs that are longer than they may be, and the
// allowances that no doc needs any more.
func docLengthProblems(files fs.FS, docs []string, allowances map[string]int) []string {
	var problems []string
	needed := make(map[string]bool)
	for _, name := range docs {
		data, err := fs.ReadFile(files, name)
		if os.IsNotExist(err) {
			// Git still lists a tracked doc deleted in the worktree.
			continue
		}
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		lines := bytes.Count(data, []byte("\n"))
		needed[name] = lines > docLineLimit
		if limit := max(docLineLimit, allowances[name]); lines > limit {
			problems = append(problems, fmt.Sprintf("%s has %d lines and may have %d: keep rules, owners and decisions, and move detail to code comments or tests", name, lines, limit))
		}
	}
	for name := range allowances {
		if !needed[name] {
			problems = append(problems, fmt.Sprintf("%s no longer needs its entry in longDocLines: remove it", name))
		}
	}
	return problems
}

func TestDocLengthAcceptsShortDocsAndLongOnesWithinTheirAllowance(t *testing.T) {
	files := fstest.MapFS{
		"docs/short.md": {Data: docOfLines(docLineLimit)},
		"docs/long.md":  {Data: docOfLines(180)},
	}
	require.Empty(t, docLengthProblems(files, []string{"docs/short.md", "docs/long.md", "docs/deleted.md"}, map[string]int{"docs/long.md": 200}))
}

func TestDocLengthRejectsGrowthAndAllowancesNoLongerNeeded(t *testing.T) {
	for _, tt := range []struct {
		name       string
		lines      int
		allowances map[string]int
	}{
		{"new doc over the limit", docLineLimit + 1, nil},
		{"long doc that grew", 201, map[string]int{"docs/guide.md": 200}},
		{"allowance for a doc that is short now", docLineLimit, map[string]int{"docs/guide.md": 200}},
		{"allowance for a doc that is gone", 10, map[string]int{"docs/removed.md": 200}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			files := fstest.MapFS{"docs/guide.md": {Data: docOfLines(tt.lines)}}
			require.Len(t, docLengthProblems(files, []string{"docs/guide.md"}, tt.allowances), 1)
		})
	}
}

func docOfLines(count int) []byte {
	doc := make([]byte, 0, 2*count)
	for range count {
		doc = append(doc, 'x', '\n')
	}
	return doc
}
