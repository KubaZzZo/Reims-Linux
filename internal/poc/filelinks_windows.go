package poc

import (
	"fmt"
	"os"
	"syscall"
)

// Query the opened handle: FileInfo.Sys on Windows does not expose link count.
func requireSingleLink(f *os.File) error {
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &info); err != nil {
		return err
	}
	if info.NumberOfLinks != 1 {
		return fmt.Errorf("硬链接数为 %d，必须恰为 1", info.NumberOfLinks)
	}
	return nil
}
