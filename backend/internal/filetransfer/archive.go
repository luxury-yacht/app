package filetransfer

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

var (
	// ErrUnsafeArchive rejects an archive entry that would be written outside
	// the destination. The archive comes from the container, which is not trusted.
	ErrUnsafeArchive = errors.New("archive entry escapes the destination")
	// ErrDestinationExists reports a name already present where a download
	// would land, when overwriting was not asked for.
	ErrDestinationExists = errors.New("destination already exists")
)

// countingReader reports every chunk of file content it passes on.
type countingReader struct {
	reader  io.Reader
	onBytes func(int64)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.reader.Read(p)
	if n > 0 && c.onBytes != nil {
		c.onBytes(int64(n))
	}
	return n, err
}

// WriteTar archives the named entries of a local directory into one stream,
// each file or directory under its own name. A named entry that is a link is
// archived as what it points to; links below a named folder stay links.
// onBytes receives file-content byte counts as they are written.
func WriteTar(w io.Writer, dir string, names []string, onBytes func(int64)) error {
	writer := tar.NewWriter(w)
	for _, name := range names {
		if err := writeTarTree(writer, filepath.Join(dir, name), onBytes); err != nil {
			return err
		}
	}
	return writer.Close()
}

// writeTarTree archives one file or directory tree under its base name.
func writeTarTree(writer *tar.Writer, source string, onBytes func(int64)) error {
	base := filepath.Base(filepath.Clean(source))
	root, err := resolveNamed(source)
	if err != nil {
		return err
	}
	return filepath.WalkDir(root, func(current string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, current)
		if err != nil {
			return err
		}
		name := base
		if relative != "." {
			name = path.Join(base, filepath.ToSlash(relative))
		}
		return writeTarEntry(writer, current, name, entry, onBytes)
	})
}

func writeTarEntry(writer *tar.Writer, current, name string, entry fs.DirEntry, onBytes func(int64)) error {
	info, err := entry.Info()
	if err != nil {
		return err
	}
	link := ""
	switch kind := localKind(info.Mode()); kind {
	case KindSymlink:
		if link, err = os.Readlink(current); err != nil {
			return err
		}
	case KindOther:
		// Sockets, devices and pipes have no content to copy.
		return nil
	}
	header, err := tar.FileInfoHeader(info, link)
	if err != nil {
		return err
	}
	header.Name = name
	if info.IsDir() {
		header.Name += "/"
	}
	// A root process in the container would chown to these; drop them. Whole
	// seconds and no access/change times keep the plain ustar format, which
	// every tar reads.
	header.Uid, header.Gid, header.Uname, header.Gname = 0, 0, "", ""
	header.ModTime = header.ModTime.Truncate(time.Second)
	header.AccessTime, header.ChangeTime = time.Time{}, time.Time{}
	if err := writer.WriteHeader(header); err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	return copyFileIntoTar(writer, current, info.Size(), onBytes)
}

func copyFileIntoTar(writer *tar.Writer, current string, size int64, onBytes func(int64)) error {
	file, err := os.Open(current)
	if err != nil {
		return err
	}
	defer file.Close()
	// The header already promised size bytes; a file that changed length while
	// being read cannot be archived consistently.
	if _, err := io.CopyN(writer, &countingReader{reader: file, onBytes: onBytes}, size); err != nil {
		return fmt.Errorf("%s changed while it was being read: %w", filepath.Base(current), err)
	}
	return nil
}

// ExtractResult describes what an extraction wrote.
type ExtractResult struct {
	// Bytes is the file content written.
	Bytes int64
	// Skipped counts links and special files, which are never created.
	Skipped int
	// TopLevel lists the first path segment of everything written, in order.
	TopLevel []string
	// Links lists the skipped symbolic links that are entries of the archive's
	// own root: the ones a caller named, which it may fetch again as what
	// they point to.
	Links []string
}

// Merge adds what a later extraction into the same directory wrote.
func (r ExtractResult) Merge(later ExtractResult) ExtractResult {
	merged := ExtractResult{
		Bytes: r.Bytes + later.Bytes, Skipped: r.Skipped + later.Skipped,
		TopLevel: slices.Clone(r.TopLevel), Links: append(slices.Clone(r.Links), later.Links...),
	}
	for _, top := range later.TopLevel {
		if !slices.Contains(merged.TopLevel, top) {
			merged.TopLevel = append(merged.TopLevel, top)
		}
	}
	return merged
}

// safeEntryPath returns the cleaned relative path of an archive entry, or ""
// for the archive root itself.
func safeEntryPath(name string) (string, error) {
	if strings.HasPrefix(name, "/") {
		return "", fmt.Errorf("%w: %q", ErrUnsafeArchive, name)
	}
	cleaned := path.Clean(name)
	if cleaned == "." {
		return "", nil
	}
	if !filepath.IsLocal(filepath.FromSlash(cleaned)) {
		return "", fmt.Errorf("%w: %q", ErrUnsafeArchive, name)
	}
	return cleaned, nil
}

// Extract writes the regular files and directories of a tar stream under dir,
// which the caller created empty. Links and special files are never created,
// so no later entry can be redirected through one: symbolic links and special
// files are skipped, and a hard link lands as a copy of the file it names. onBytes receives file-content
// byte counts as they are written.
func Extract(r io.Reader, dir string, onBytes func(int64)) (ExtractResult, error) {
	var result ExtractResult
	reader := tar.NewReader(r)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return result, nil
		}
		if err != nil {
			return result, err
		}
		if err := extractHeader(reader, header, dir, onBytes, &result); err != nil {
			return result, err
		}
	}
}

// extractHeader writes one archive entry under dir and records it in result.
func extractHeader(reader io.Reader, header *tar.Header, dir string, onBytes func(int64), result *ExtractResult) error {
	relative, err := safeEntryPath(header.Name)
	if err != nil || relative == "" {
		return err
	}
	written, err := extractEntry(reader, header, dir, relative, onBytes)
	if err != nil {
		return err
	}
	top, _, nested := strings.Cut(relative, "/")
	if written < 0 {
		result.Skipped++
		if header.Typeflag == tar.TypeSymlink && !nested {
			result.Links = append(result.Links, top)
		}
		return nil
	}
	result.Bytes += written
	if !slices.Contains(result.TopLevel, top) {
		result.TopLevel = append(result.TopLevel, top)
	}
	return nil
}

// extractEntry writes one entry at its relative path under dir and returns
// its content size, or -1 when the entry is a kind that is skipped.
func extractEntry(reader io.Reader, header *tar.Header, dir, relative string, onBytes func(int64)) (int64, error) {
	target := filepath.Join(dir, filepath.FromSlash(relative))
	switch header.Typeflag {
	case tar.TypeDir:
		return 0, os.MkdirAll(target, 0o755)
	case tar.TypeReg:
		return writeExtracted(reader, target, header.FileInfo().Mode().Perm(), header.ModTime, onBytes)
	case tar.TypeLink:
		return copyEarlierEntry(header, dir, target, onBytes)
	default:
		return -1, nil
	}
}

// copyEarlierEntry writes a hard-link entry as a copy of the file it refers
// to. tar archives a second name for a file it already archived this way, so
// the name is a file that was asked for; no link is created. The reference
// comes from the container: it must stay inside dir like any entry name, and
// only a regular file this extraction wrote is copied.
func copyEarlierEntry(header *tar.Header, dir, target string, onBytes func(int64)) (int64, error) {
	linked, err := safeEntryPath(header.Linkname)
	if err != nil {
		return 0, err
	}
	source := filepath.Join(dir, filepath.FromSlash(linked))
	info, err := os.Lstat(source)
	if err != nil || !info.Mode().IsRegular() {
		return -1, nil
	}
	// The second name can be the file itself: the same path, or on a disk that
	// ignores case one that differs only by case. Writing it would empty it.
	if existing, err := os.Lstat(target); err == nil && os.SameFile(info, existing) {
		return -1, nil
	}
	file, err := os.Open(source)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	return writeExtracted(file, target, info.Mode().Perm(), info.ModTime(), onBytes)
}

// writeExtracted writes one file's content at target and returns its size.
func writeExtracted(reader io.Reader, target string, perm fs.FileMode, modified time.Time, onBytes func(int64)) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return 0, err
	}
	// Keep the permission bits but always let the owner read and replace it.
	file, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm|0o600)
	if err != nil {
		return 0, err
	}
	written, copyErr := io.Copy(file, &countingReader{reader: reader, onBytes: onBytes})
	closeErr := file.Close()
	if copyErr != nil {
		return written, copyErr
	}
	if closeErr != nil {
		return written, closeErr
	}
	if !modified.IsZero() {
		_ = os.Chtimes(target, modified, modified)
	}
	return written, nil
}

// NewStaging creates a hidden directory inside destinationDir for a download
// to extract into, so a rename into place stays on one filesystem.
func NewStaging(destinationDir string) (string, error) {
	return os.MkdirTemp(destinationDir, ".luxury-yacht-copy-*")
}

// DestinationExists reports whether destinationDir already has an entry called name.
func DestinationExists(destinationDir, name string) (bool, error) {
	_, err := os.Lstat(filepath.Join(destinationDir, name))
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

// RequireFreeDestinations fails with ErrDestinationExists, naming the entry,
// when destinationDir already has one of names.
func RequireFreeDestinations(destinationDir string, names []string) error {
	for _, name := range names {
		exists, err := DestinationExists(destinationDir, name)
		if err != nil {
			return err
		}
		if exists {
			return fmt.Errorf("%w: %s", ErrDestinationExists, name)
		}
	}
	return nil
}

// Commit moves the named staged entries into destinationDir and removes the
// staging directory. Without overwrite it changes nothing if any name exists.
// On an error the staging directory is left for the caller to remove.
func Commit(stagingDir, destinationDir string, names []string, overwrite bool) error {
	if !overwrite {
		if err := RequireFreeDestinations(destinationDir, names); err != nil {
			return err
		}
	}
	for _, name := range names {
		target := filepath.Join(destinationDir, name)
		if overwrite {
			if err := os.RemoveAll(target); err != nil {
				return err
			}
		}
		if err := os.Rename(filepath.Join(stagingDir, name), target); err != nil {
			return err
		}
	}
	return os.RemoveAll(stagingDir)
}
