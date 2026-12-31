//go:build !headless

package backend

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/internal/filetransfer"
)

// defaultLocalDirectory is where the file-copy browser opens: the user's
// Downloads folder, or their home directory when there is none.
func defaultLocalDirectory(home string) string {
	downloads := filepath.Join(home, "Downloads")
	if info, err := os.Stat(downloads); err == nil && info.IsDir() {
		return downloads
	}
	return home
}

// resolveLocalDirectory turns what the path bar holds into an absolute
// directory. The text is typed by the user, so one that cannot name a
// directory is a routine outcome, not a rejected request. Nothing is trimmed:
// a space is part of a name, so "logs " and "logs" are two folders.
func resolveLocalDirectory(requested, home string) (string, error) {
	dir := requested
	switch {
	case dir == "":
		dir = defaultLocalDirectory(home)
	case dir == "~":
		dir = home
	case strings.HasPrefix(dir, "~/"), strings.HasPrefix(dir, `~\`):
		dir = filepath.Join(home, dir[2:])
	}
	if !filepath.IsAbs(dir) {
		return "", errorstatus.NotFound(fmt.Errorf("%q is not an absolute path", requested))
	}
	return filepath.Clean(dir), nil
}

// ListLocalDirectory lists a directory on this computer for the file-copy
// browser. An empty path opens the default directory, and a leading "~" is
// the user's home directory.
func (s *DesktopShell) ListLocalDirectory(requested string) (LocalDirectoryListing, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	dir, err := resolveLocalDirectory(requested, home)
	if err != nil {
		return LocalDirectoryListing{}, err
	}
	entries, err := filetransfer.ListLocal(dir)
	if err != nil {
		return LocalDirectoryListing{}, localFileError(err)
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		parent = ""
	}
	return LocalDirectoryListing{Path: dir, Parent: parent, Home: home, Entries: entries}, nil
}
