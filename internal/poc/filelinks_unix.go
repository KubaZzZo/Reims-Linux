//go:build unix

package poc

import (
	"fmt"
	"os"
	"syscall"
)

func requireSingleLink(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("无法读取文件硬链接数")
	}
	if stat.Nlink != 1 {
		return fmt.Errorf("硬链接数为 %d，必须恰为 1", stat.Nlink)
	}
	return nil
}
