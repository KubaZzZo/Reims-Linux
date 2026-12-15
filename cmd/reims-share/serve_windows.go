package main

import (
	"context"
	"errors"
	"flag"
	"strings"

	"reims-linux/internal/share"
)

func serve(ctx context.Context, fs *flag.FlagSet, keys *string, args []string) error {
	addr := fs.String("listen", "127.0.0.1:9443", "监听 IP:端口")
	var folders []share.Folder
	for _, mode := range []string{"ro", "rw"} {
		fs.Func(mode, "共享名=本地绝对路径（可重复）", func(s string) error {
			name, path, ok := strings.Cut(s, "=")
			if !ok || name == "" || path == "" {
				return errors.New("需要 名称=路径")
			}
			folders = append(folders, share.Folder{Name: name, Path: path, Writable: mode == "rw"})
			return nil
		})
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || len(folders) == 0 {
		return errors.New("请显式指定 --ro 或 --rw，不接受位置参数")
	}
	return share.Serve(ctx, *addr, *keys, folders)
}
