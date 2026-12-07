//go:build !windows && !unix

package poc

import (
	"fmt"
	"os"
)

func requireSingleLink(*os.File) error {
	return fmt.Errorf("此平台不支持可写文件硬链接校验")
}
