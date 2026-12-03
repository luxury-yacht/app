package filetransfer

import (
	"os"

	"golang.org/x/sys/windows"
)

func destinationIdentity(root *os.Root, name string, file *os.File) (destinationID, error) {
	if file != nil {
		return openedDestinationID(windows.Handle(file.Fd()))
	}
	entry, err := root.Open(name)
	if err != nil {
		return destinationID{}, err
	}
	defer entry.Close()
	return openedDestinationID(windows.Handle(entry.Fd()))
}

func openedDestinationID(handle windows.Handle) (destinationID, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return destinationID{}, err
	}
	return destinationID{device: uint64(info.VolumeSerialNumber), node: uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)}, nil
}
