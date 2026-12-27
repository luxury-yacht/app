package backend

import (
	"github.com/luxury-yacht/app/backend/internal/errorstatus"
	"github.com/luxury-yacht/app/backend/internal/filetransfer"
	"github.com/luxury-yacht/app/backend/resources/types"
)

const fileTransferProgressEventName = "file-transfer:progress"

// FileTransferDirection says which way a copy goes.
type FileTransferDirection string

const (
	// FileTransferDownload copies from the container to this computer.
	FileTransferDownload FileTransferDirection = "download"
	// FileTransferUpload copies from this computer to the container.
	FileTransferUpload FileTransferDirection = "upload"
)

// FileTransferStatus is the lifecycle status of a copy. Every status but
// running is final.
type FileTransferStatus string

const (
	FileTransferStatusRunning   FileTransferStatus = "running"
	FileTransferStatusCompleted FileTransferStatus = "completed"
	FileTransferStatusFailed    FileTransferStatus = "failed"
	FileTransferStatusCanceled  FileTransferStatus = "canceled"
)

// ContainerDirectoryRequest names one directory in one container of a Pod.
type ContainerDirectoryRequest struct {
	// Target is the complete identity of the Pod, including its cluster.
	Target    types.ObjectRef `json:"target"`
	Container string          `json:"container"`
	// Path is absolute. Empty means the container's working directory, or the
	// filesystem root when the container cannot report one.
	Path string `json:"path"`
}

// ContainerDirectoryListing is the contents of a container directory.
type ContainerDirectoryListing struct {
	// Path is the normalized directory that was listed.
	Path string `json:"path"`
	// Parent is the directory above Path, empty at the root.
	Parent  string               `json:"parent"`
	Entries []filetransfer.Entry `json:"entries"`
	// Truncated is set when Entries may not be all of them: the directory holds
	// more than a listing returns, or the container could not report every name.
	Truncated bool `json:"truncated"`
	// DetailsAvailable is false when the container could only report names,
	// because it has no usable `stat`.
	DetailsAvailable bool `json:"detailsAvailable"`
	// MissingTool names the program the container lacks ("ls") when it cannot
	// be browsed at all. That is a normal property of minimal images, not an error.
	MissingTool string `json:"missingTool,omitempty"`
}

// LocalDirectoryListing is the contents of a directory on this computer.
type LocalDirectoryListing struct {
	// Path is the absolute directory that was listed, cleaned: it starts with
	// a slash where a slash separates the parts of a path, and with a drive
	// or share (`C:\`, `\\server`) where a backslash does. A browser tells
	// the two apart by that, never by a backslash inside the path, which is
	// an ordinary character of a name wherever a slash separates.
	Path string `json:"path"`
	// Parent is the directory above Path, empty at a filesystem root.
	Parent string `json:"parent"`
	// Home is the user's home directory, for showing paths relative to it.
	Home    string               `json:"home"`
	Entries []filetransfer.Entry `json:"entries"`
}

// FileTransferRequest describes one copy between this computer and a
// container: entries of one folder, copied into the folder on the other side.
type FileTransferRequest struct {
	// ID names the copy and is chosen by whoever asks for it, a new UUID each
	// time, so that the copy can be cancelled before this request is answered.
	// Progress events and CancelFileTransfer carry it.
	ID string `json:"id"`
	// Target is the complete identity of the Pod, including its cluster.
	Target    types.ObjectRef       `json:"target"`
	Container string                `json:"container"`
	Direction FileTransferDirection `json:"direction"`
	// RemotePath is the container folder: the one a download copies from, or
	// the one an upload lands in.
	RemotePath string `json:"remotePath"`
	// LocalPath is the folder on this computer: the one a download lands in,
	// or the one an upload copies from.
	LocalPath string `json:"localPath"`
	// Names are the entries of the source folder to copy, files or folders.
	// Each is a single entry name, never a path.
	Names []string `json:"names"`
	// Replace are the names, among Names, that the user agreed may take the
	// place of an entry already at the destination. The destination is checked
	// before the copy starts: if it has a name that is not listed, the copy
	// does not start.
	Replace []string `json:"replace"`
}

// FileTransferStart answers a request to copy: the copy that started, the
// names that have to be agreed before it can, or that it was cancelled first.
type FileTransferStart struct {
	// Transfer is the copy that started; nil when nothing did.
	Transfer *FileTransfer `json:"transfer"`
	// Canceled is set when the copy was cancelled before it started. Nothing
	// was copied and no event follows.
	Canceled bool `json:"canceled"`
	// Existing are the requested names the destination already has and the
	// request did not list in Replace. Nothing was copied. Asking the user and
	// sending the request again with these names in Replace starts the copy.
	Existing []string `json:"existing"`
	// Unverified lists names the container cannot write with verified overwrite
	// protection. Nothing was copied. Proceeding requires explicit approval.
	Unverified []string `json:"unverified,omitempty"`
}

// FileTransfer is a copy that has started.
type FileTransfer struct {
	ID        string                `json:"id"`
	ClusterID string                `json:"clusterId"`
	Direction FileTransferDirection `json:"direction"`
	// TotalBytes is the file content to copy, or 0 when it is not known ahead
	// of time, as for a download.
	TotalBytes int64 `json:"totalBytes"`
}

// FileTransferProgressEvent reports a copy's progress and, once, its end.
type FileTransferProgressEvent struct {
	ID        string             `json:"id"`
	ClusterID string             `json:"clusterId"`
	Status    FileTransferStatus `json:"status"`
	// BytesCopied counts file content, not archive framing, so it compares
	// directly with file sizes.
	BytesCopied int64 `json:"bytesCopied"`
	TotalBytes  int64 `json:"totalBytes"`
	// Skipped counts the symbolic links and special files a download left out.
	Skipped int `json:"skipped,omitempty"`
	// MissingTool names the program the container lacks ("tar") when that is
	// why the copy failed.
	MissingTool string `json:"missingTool,omitempty"`
	// ErrorDetails is the failure's status, set only with the failed status.
	ErrorDetails *errorstatus.Status `json:"errorDetails,omitempty"`
}
