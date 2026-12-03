package filetransfer

import (
	"os"

	"golang.org/x/sys/windows"
)

func destinationIdentity(name string, file *os.File) (destinationID, error) {
	if file != nil {
		return openedDestinationID(windows.Handle(file.Fd()))
	}
	nameUTF16, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return destinationID{}, err
	}
	handle, err := windows.CreateFile(nameUTF16, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return destinationID{}, err
	}
	defer windows.CloseHandle(handle)
	return openedDestinationID(handle)
}

func openedDestinationID(handle windows.Handle) (destinationID, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return destinationID{}, err
	}
	return destinationID{device: uint64(info.VolumeSerialNumber), node: uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)}, nil
}
