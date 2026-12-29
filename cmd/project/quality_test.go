package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// macOS and Windows ignore case, so each of these pairs is one name there and
// two on Linux. The first pair stopped the v2.11.0 release after its tag was
// pushed: an import of "./ExplainDescription" loaded the other file.
func TestFileNameClashesFindsNamesOnlyLinuxKeepsApart(t *testing.T) {
	for _, tt := range []struct {
		name  string
		files []string
		want  []string
	}{
		{
			"modules imported without their extension",
			[]string{"src/Explain/ExplainDescription.tsx", "src/Explain/explainDescription.ts"},
			[]string{"src/Explain/ExplainDescription.tsx and src/Explain/explainDescription.ts"},
		},
		{
			"a module and a folder imported through its index",
			[]string{"src/Explain/index.ts", "src/explain.ts"},
			[]string{"src/Explain/index.ts and src/explain.ts"},
		},
		{
			"files that differ only by case",
			[]string{"docs/README.md", "docs/readme.md"},
			[]string{"docs/README.md and docs/readme.md"},
		},
		{
			"folders that differ only by case, reported once",
			[]string{"src/Logs/a.ts", "src/Logs/same.ts", "src/logs/b.ts", "src/logs/same.ts"},
			[]string{"src/Logs and src/logs"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, fileNameClashes(tt.files))
		})
	}
}

func TestFileNameClashesAllowsNamesEveryPlatformKeepsApart(t *testing.T) {
	require.Empty(t, fileNameClashes([]string{
		"src/Panel.tsx",
		"src/Panel.ts",       // an import of "./Panel" picks the same file everywhere
		"src/panel.css",      // imported with its extension
		"src/other/panel.ts", // another folder
		"src/tabs/panel.go",
		"src/tabs/Panel_test.go",
	}))
}

func TestFileNamesCommandChecksTheFilesOnDisk(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, runCommand("git", "init", "--quiet"))
	for _, name := range []string{"ExplainDescription.tsx", "explainDescription.ts"} {
		require.NoError(t, os.WriteFile(name, nil, 0o600))
	}

	err := run([]string{"file-names"})
	require.ErrorContains(t, err, "ExplainDescription.tsx and explainDescription.ts")

	// A rename that is not staged yet leaves the old name in Git's index.
	require.NoError(t, runCommand("git", "add", "."))
	require.NoError(t, os.Rename("explainDescription.ts", filepath.Join(".", "explainDescriptionParser.ts")))
	require.NoError(t, run([]string{"file-names"}))
}
