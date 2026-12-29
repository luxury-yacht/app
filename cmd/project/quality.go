package main

import (
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// checkGoFormatting fails with the paths that gofmt would change.
func checkGoFormatting() error {
	output, err := commandOutput("gofmt", "-l", ".")
	if err != nil {
		return err
	}
	if output != "" {
		return fmt.Errorf("these Go files are not gofmt-formatted (run `gofmt -w .`):\n%s", output)
	}
	return nil
}

// runBackendCoverage creates the report directory before invoking go test.
func runBackendCoverage() error {
	report := filepath.Join("build", "coverage", "backend.coverage.out")
	if err := os.MkdirAll(filepath.Dir(report), 0o755); err != nil {
		return fmt.Errorf("create backend coverage directory: %w", err)
	}
	return runCommand("go", "test", "./...", "-coverprofile="+report)
}

// checkFileNames fails with the names that macOS and Windows cannot tell apart.
// A case-sensitive disk and Linux both keep them apart, so no build there fails.
func checkFileNames() error {
	output, err := commandOutput("git", "ls-files", "--cached", "--others", "--exclude-standard", "--deduplicate", "-z")
	if err != nil {
		return err
	}
	files := strings.Split(strings.TrimSuffix(output, "\x00"), "\x00")
	// Git still lists the old name of a file whose rename is not staged.
	files = slices.DeleteFunc(files, func(file string) bool {
		_, err := os.Lstat(file)
		return err != nil
	})
	if clashes := fileNameClashes(files); len(clashes) > 0 {
		return fmt.Errorf("macOS and Windows ignore case, so these names clash there; rename one of each:\n%s", strings.Join(clashes, "\n"))
	}
	return nil
}

// importExtensions are the endings Vite tries for an import that names none.
var importExtensions = []string{".mjs", ".js", ".mts", ".ts", ".jsx", ".tsx", ".json"}

// fileNameClashes describes each group of names in one folder that differ only
// by case: files, folders, and modules imported without their extension.
func fileNameClashes(files []string) []string {
	paths, imports := nameSpellings{}, nameSpellings{}
	for _, file := range files {
		for name := file; name != "."; name = path.Dir(name) {
			paths.add(name, name)
		}
		if name, ok := importName(file); ok {
			imports.add(name, file)
		}
	}
	clashes := append(paths.clashes(), imports.clashes()...)
	slices.Sort(clashes)
	return slices.Compact(clashes)
}

// importName returns the name an import can use for a module: its path without
// the extension, or its folder for an index module.
func importName(file string) (string, bool) {
	extension := path.Ext(file)
	if !slices.Contains(importExtensions, extension) {
		return "", false
	}
	name := strings.TrimSuffix(file, extension)
	if path.Base(name) == "index" {
		name = path.Dir(name)
	}
	return name, true
}

// nameSpellings groups the names that are equal when case is ignored. Each group
// maps the files behind those names to the spelling each one gives.
type nameSpellings map[string]map[string]string

// add keeps the folder's own case in the key, so a clash between two folders is
// reported once and not again for everything inside them.
func (s nameSpellings) add(name, file string) {
	key := path.Join(path.Dir(name), strings.ToLower(path.Base(name)))
	if s[key] == nil {
		s[key] = map[string]string{}
	}
	s[key][file] = name
}

func (s nameSpellings) clashes() []string {
	var clashes []string
	for _, group := range s {
		spellings := slices.Sorted(maps.Values(group))
		if len(slices.Compact(spellings)) > 1 {
			clashes = append(clashes, strings.Join(slices.Sorted(maps.Keys(group)), " and "))
		}
	}
	return clashes
}
