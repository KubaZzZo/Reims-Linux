// Command reims-share pairs a Windows folder server with a Linux guest.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"reims-linux/internal/share"
)

const help = `reims-share  目录共享（双向 TLS）
  pair  --keys 新建绝对目录 --ip 客体访问宿主的IP
  serve --keys 宿主目录 [--listen IP:端口] --ro 名称=路径 [--rw 名称=路径] ...  (Windows)
  list  --keys 客体目录 --host IP:端口 [共享名/子目录]
  get   --keys 客体目录 --host IP:端口 共享名/文件 新建本地文件
  put   --keys 客体目录 --host IP:端口 [--replace] 本地文件 共享名/文件
  mount --keys 客体目录 --host IP:端口 共享名 空挂载点绝对路径  (Linux, rclone + FUSE)
  auto-add --keys 客体目录 --host IP:端口 共享名 空挂载点绝对路径 (Linux, 仅生成登录单元)
  auto-remove reims-share-*.service  (仅撤销配置)

凭据目录必须为私有绝对路径。仅将其中的 guest 子目录安全交付给客体。
宿主默认监听 127.0.0.1:9443。可重复指定 --ro 或 --rw，路径必须为不重叠的本地绝对目录。
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		_, err := fmt.Fprint(out, help)
		return err
	}
	op := args[0]
	fs := flag.NewFlagSet(op, flag.ContinueOnError)
	fs.SetOutput(errOut)
	keys := fs.String("keys", "", "私有凭据目录（绝对路径）")
	if op == "serve" {
		return serve(ctx, fs, keys, args[1:])
	}
	if op == "pair" {
		ip := fs.String("ip", "127.0.0.1", "客体访问宿主的 IP")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return errors.New("pair 不接受位置参数")
		}
		return share.Pair(*keys, *ip)
	}
	host := fs.String("host", "127.0.0.1:9443", "宿主 IP:端口")
	var replace bool
	if op == "put" {
		fs.BoolVar(&replace, "replace", false, "允许替换远程文件")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if (op == "auto-add" || op == "auto-remove") && runtime.GOOS != "linux" {
		return errors.New("登录挂载配置仅支持 Linux 客体")
	}
	if op == "auto-remove" {
		if fs.NArg() != 1 || fs.NFlag() != 0 {
			return errors.New("auto-remove 只接受单元文件名")
		}
		dir, err := userUnits()
		if err != nil {
			return err
		}
		return removeUnit(dir, fs.Arg(0))
	}
	switch op {
	case "list":
		if fs.NArg() > 1 {
			return errors.New("list 最多接受一个路径")
		}
	case "get", "put", "mount", "auto-add":
		if fs.NArg() != 2 {
			return errors.New("需要两个位置参数，请查看 help")
		}
	default:
		return errors.New("未知命令，请查看 help")
	}
	c, err := share.NewClient(*host, *keys)
	if err != nil {
		return err
	}
	defer c.Close()
	if op == "auto-add" {
		if err := share.CheckMountPoint(fs.Arg(1)); err != nil {
			return err
		}
		return addUnit(out, *keys, *host, fs.Arg(0), fs.Arg(1))
	}
	switch op {
	case "list":
		entries, err := c.List(ctx, fs.Arg(0))
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(entries)
	case "get":
		return download(ctx, c, fs.Arg(0), fs.Arg(1))
	case "put":
		f, err := os.Open(fs.Arg(0))
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return errors.New("只能上传普通文件")
		}
		return c.Put(ctx, fs.Arg(1), f, st.Size(), replace)
	default:
		return mount(ctx, c, fs.Arg(0), fs.Arg(1))
	}
}

// Publish only a completed download. A hard link is atomic and never
// replaces a file another process created while we were receiving data.
func download(ctx context.Context, c *share.Client, remote, path string) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".reims-download-*")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(f.Name())) }()
	if err = errors.Join(c.Get(ctx, remote, f), f.Close()); err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}
