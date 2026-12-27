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

// ErrUnsafeArchive rejects an archive entry that would be written outside the
// destination or under a name that was not asked for. The archive comes from
// the container, which is not trusted.
var ErrUnsafeArchive = errors.New("archive entry is not one the copy may write")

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

// ErrEndMarkerUnwritten is returned by WriteTar when every entry went out in
// full and only the marker that closes the archive did not. A reader has all
// the entries by then.
var ErrEndMarkerUnwritten = errors.New("the archive's end marker was not written")

// TarSource is what WriteTar archives: the named entries of a local directory.
type TarSource struct {
	Dir   string
	Names []string
	// RootKind optionally requires the selected names to keep the kind their
	// destination was prepared for. Named links count as what they point to.
	RootKind EntryKind
	// OnBytes receives file-content byte counts as they are written.
	OnBytes func(int64)
}

// WriteTar archives the named entries into one stream, each file or directory
// under its own name. A named entry that is a link is archived as what it
// points to; links below a named folder stay links.
func WriteTar(w io.Writer, source TarSource) error {
	writer := tar.NewWriter(w)
	for _, name := range source.Names {
		if err := writeTarTree(writer, source, name); err != nil {
			return err
		}
	}
	// The last entry is out in full once it is flushed.
	if err := writer.Flush(); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("%w: %w", ErrEndMarkerUnwritten, err)
	}
	return nil
}

// writeTarTree archives one named file or directory tree under its name.
func writeTarTree(writer *tar.Writer, source TarSource, base string) error {
	root, err := resolveNamed(filepath.Join(source.Dir, base))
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
		if relative == "." && source.RootKind != "" && localKind(entry.Type()) != source.RootKind {
			return fmt.Errorf("%q changed kind before it could be copied", base)
		}
		name := base
		if relative != "." {
			name = path.Join(base, filepath.ToSlash(relative))
		}
		return writeTarEntry(writer, current, name, entry, source.OnBytes)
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
	// SkippedTop lists every skipped entry of the archive's own root, links
	// included: the names a caller asked for that arrived and hold nothing
	// that is copied.
	SkippedTop []string
}

// Merge adds what a later extraction into the same directory wrote.
func (r ExtractResult) Merge(later ExtractResult) ExtractResult {
	merged := ExtractResult{
		Bytes: r.Bytes + later.Bytes, Skipped: r.Skipped + later.Skipped,
		TopLevel: slices.Clone(r.TopLevel), Links: append(slices.Clone(r.Links), later.Links...),
		SkippedTop: append(slices.Clone(r.SkippedTop), later.SkippedTop...),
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
	// Refuses a path that leaves the folder and, on Windows, one holding a
	// backslash or a colon: that system reads those as a separator, a drive or
	// a stream, so the entry would land under another name than the one checked.
	if _, err := filepath.Localize(cleaned); err != nil {
		return "", fmt.Errorf("%w: %q", ErrUnsafeArchive, name)
	}
	return cleaned, nil
}

// Extract writes the regular files and directories of a tar stream directly
// to the destination. Approved files are overwritten and approved folders
// are merged. If it fails, whatever was written stays. names are the entries
// the archive may write. The archive comes from the container, so a file or
// folder under any other name is refused before it is written (ErrUnsafeArchive).
// Links and special files are never created, so no later entry can be redirected through
// one the archive brought: symbolic links and special files are skipped, and a
// hard link lands as a copy of the file it names. onBytes receives
// file-content byte counts as they are written.
func (d *Destination) Extract(r io.Reader, names []string, onBytes func(int64)) (ExtractResult, error) {
	extraction := extraction{Destination: d, names: names, onBytes: onBytes, written: map[string]struct{}{}}
	reader := tar.NewReader(r)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return extraction.result, nil
		}
		if err != nil {
			return extraction.result, err
		}
		if err := extraction.header(reader, header); err != nil {
			return extraction.result, err
		}
	}
}

// extraction is one tar stream being written under dir.
type extraction struct {
	*Destination
	names   []string
	onBytes func(int64)
	// written are the files written so far, by the path the archive has for
	// them: the only files a hard-link entry may be copied from.
	written map[string]struct{}
	result  ExtractResult
}

// header writes one archive entry and records it in the result.
func (e *extraction) header(reader io.Reader, header *tar.Header) error {
	relative, err := safeEntryPath(header.Name)
	if err != nil || relative == "" {
		return err
	}
	top, _, nested := strings.Cut(relative, "/")
	written, err := e.entry(reader, header, relative, top)
	if err != nil {
		return err
	}
	if written < 0 {
		e.result.Skipped++
		if !nested {
			e.result.SkippedTop = append(e.result.SkippedTop, top)
		}
		if header.Typeflag == tar.TypeSymlink && !nested {
			e.result.Links = append(e.result.Links, top)
		}
		return nil
	}
	e.result.Bytes += written
	if !slices.Contains(e.result.TopLevel, top) {
		e.result.TopLevel = append(e.result.TopLevel, top)
	}
	return nil
}

// entry writes one entry at its relative path and returns its content size,
// or -1 when the entry is a kind that is skipped. top is the entry of dir it
// would be written under, which must be one that was asked for.
func (e *extraction) entry(reader io.Reader, header *tar.Header, relative, top string) (int64, error) {
	switch header.Typeflag {
	case tar.TypeDir, tar.TypeReg, tar.TypeLink:
		if !slices.Contains(e.names, top) {
			return 0, fmt.Errorf("%w: the archive holds %s, which was not asked for", ErrUnsafeArchive, top)
		}
	default:
		return -1, nil
	}
	switch header.Typeflag {
	case tar.TypeDir:
		return 0, e.mkdir(relative)
	case tar.TypeReg:
		return e.write(reader, relative, header.FileInfo().Mode().Perm(), header.ModTime)
	default:
		return e.copyEarlierEntry(header, relative)
	}
}

// copyEarlierEntry writes a hard-link entry as a copy of the file it refers
// to. tar archives a second name for a file it already archived this way, so
// the name is a file that was asked for. No link is created, so editing one
// downloaded file never changes another. The reference comes from the
// container: it must stay inside dir like any entry name, and
// only a file this extraction wrote is copied, never one that was in the
// folder already.
func (e *extraction) copyEarlierEntry(header *tar.Header, relative string) (int64, error) {
	linked, err := safeEntryPath(header.Linkname)
	if err != nil {
		return 0, err
	}
	if _, ours := e.written[linked]; !ours {
		return -1, nil
	}
	info, err := e.root.Lstat(linked)
	if err != nil || !info.Mode().IsRegular() {
		return -1, nil
	}
	// A repeated archive entry can be a reference to itself.
	if relative == linked {
		return 0, nil
	}
	file, err := e.root.Open(linked)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	return e.write(file, relative, info.Mode().Perm(), info.ModTime())
}

// errNotAFile is why a name that is taken by something other than a file is
// not written.
var errNotAFile = errors.New("is there already and is not a file")

// write writes one file's content at its relative path and returns its size.
// A file that is already there is written over only when its name was agreed.
func (e *extraction) write(reader io.Reader, relative string, perm fs.FileMode, modified time.Time) (int64, error) {
	if err := e.mkdir(path.Dir(relative)); err != nil {
		return 0, err
	}
	// Only a file is opened for writing. Opening a named pipe waits for a
	// reader, where a cancel cannot reach the copy.
	if err := e.checkFileDestination(relative); err != nil {
		return 0, err
	}
	// Keep the permission bits but always let the owner read and replace it.
	flags := os.O_CREATE | os.O_WRONLY | os.O_EXCL
	if e.canReplace(relative) {
		flags = os.O_CREATE | os.O_WRONLY
	}
	file, err := e.root.OpenFile(relative, flags, perm|0o600)
	if err != nil {
		return 0, e.writeError(relative, err)
	}
	if err := e.claim(relative, file); err != nil {
		_ = file.Close()
		return 0, err
	}
	if e.canReplace(relative) {
		if err := file.Truncate(0); err != nil {
			_ = file.Close()
			return 0, err
		}
	}
	e.written[relative] = struct{}{}
	written, copyErr := io.Copy(file, &countingReader{reader: reader, onBytes: e.onBytes})
	closeErr := file.Close()
	if copyErr != nil {
		return written, copyErr
	}
	if closeErr != nil {
		return written, closeErr
	}
	if !modified.IsZero() {
		_ = e.root.Chtimes(relative, modified, modified)
	}
	return written, nil
}

func (e *extraction) checkFileDestination(relative string) error {
	info, err := e.root.Stat(relative)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return &fs.PathError{Op: "write", Path: e.displayPath(relative), Err: errNotAFile}
	}
	return nil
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

// ExistingDestinations returns the names destinationDir already has an entry
// for, in the order given. The disk decides what "already has" means: where it
// ignores case, a name is taken by an entry spelled in another case.
func ExistingDestinations(destinationDir string, names []string) ([]string, error) {
	var existing []string
	for _, name := range names {
		exists, err := DestinationExists(destinationDir, name)
		if err != nil {
			return nil, err
		}
		if exists {
			existing = append(existing, name)
		}
	}
	return existing, nil
}

// Unagreed returns the names that are not among those the user agreed to
// replace: the ones a copy must leave alone if they already exist.
func Unagreed(names, replace []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		return slices.Contains(replace, name)
	})
}
