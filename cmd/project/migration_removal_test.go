package main

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
	"golang.org/x/mod/semver"
)

// migrationRemovalVersion is the release that drops the code reading what older
// versions saved. Someone who updates from before v2.16.0 straight to it sets up
// again what that code would have converted. Raise it to keep the code longer.
const migrationRemovalVersion = "v2.30.0"

// Each piece of that code starts with this comment, which says what goes with it.
const migrationMarker = "// MIGRATION:"

// Fails once build/config.yml reaches the removal version, so the code cannot
// outlive its use unnoticed. Delete every listed piece, then this file.
func TestMigrationCodeIsRemovedOnTime(t *testing.T) {
	t.Chdir(repositoryPath())
	metadata, err := readProjectMetadata(projectConfigPath)
	require.NoError(t, err)
	output, err := commandOutput("git", "ls-files", "--cached", "--others", "--exclude-standard", "--deduplicate", "-z", "--", "*.go", "*.ts", "*.tsx")
	require.NoError(t, err)
	files := strings.Split(strings.TrimSuffix(output, "\x00"), "\x00")

	overdue, err := overdueMigrations(os.DirFS("."), files, metadata.Info.Version)

	require.NoError(t, err)
	for _, piece := range overdue {
		t.Errorf("%s should no longer convert what older versions saved: %s", migrationRemovalVersion, piece)
	}
}

func TestMigrationCodeIsOverdueFromTheRemovalVersion(t *testing.T) {
	files := fstest.MapFS{
		"backend/old.go":      {Data: []byte("package backend\n\n\t// MIGRATION: delete with the caller.\n")},
		"frontend/old.ts":     {Data: []byte("// MIGRATION: old key.\nconst a = 1;\n// MIGRATION: old value.\n")},
		"backend/current.go":  {Data: []byte("package backend\n\n// Migration of nodes.\n")},
		"backend/deleted.txt": {Data: []byte("// MIGRATION: not source.\n")},
	}
	// Git still lists a deleted file until the deletion is staged.
	listed := []string{"backend/old.go", "frontend/old.ts", "backend/current.go", "backend/deleted.go"}
	for version, want := range map[string][]string{
		"v2.15.0":        nil,
		"v2.29.9":        nil,
		"v2.30.0-beta.1": {"backend/old.go:3: delete with the caller.", "frontend/old.ts:1: old key.", "frontend/old.ts:3: old value."},
		"v2.30.0":        {"backend/old.go:3: delete with the caller.", "frontend/old.ts:1: old key.", "frontend/old.ts:3: old value."},
		"v3.0.0":         {"backend/old.go:3: delete with the caller.", "frontend/old.ts:1: old key.", "frontend/old.ts:3: old value."},
	} {
		overdue, err := overdueMigrations(files, listed, version)
		require.NoError(t, err)
		require.Equal(t, want, overdue, version)
	}
	_, err := overdueMigrations(files, listed, "next")
	require.Error(t, err, "a version that cannot be compared must not pass")
}

// overdueMigrations lists the marked code that version should no longer hold.
func overdueMigrations(root fs.FS, files []string, version string) ([]string, error) {
	if !semver.IsValid(version) {
		return nil, fmt.Errorf("version %q is not a semantic version", version)
	}
	// The removal release's own betas already come without the code.
	release, _, _ := strings.Cut(version, "-")
	if semver.Compare(release, migrationRemovalVersion) < 0 {
		return nil, nil
	}
	var overdue []string
	for _, file := range files {
		if path.Base(file) == "migration_removal_test.go" {
			continue
		}
		source, err := fs.ReadFile(root, file)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		overdue = append(overdue, markedMigrations(file, string(source))...)
	}
	slices.Sort(overdue)
	return overdue, nil
}

func markedMigrations(file, source string) []string {
	var marked []string
	for index, line := range strings.Split(source, "\n") {
		if _, what, found := strings.Cut(line, migrationMarker); found {
			marked = append(marked, fmt.Sprintf("%s:%d: %s", file, index+1, strings.TrimSpace(what)))
		}
	}
	return marked
}
