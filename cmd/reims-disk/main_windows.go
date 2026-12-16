// Command reims-disk manages offline QCOW2 and UEFI VARS pairs on Windows.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"

	"reims-linux/internal/disk"
)

const help = `reims-disk 管理 Windows 本地离线副本

  reims-disk init --store 空目录
  reims-disk snapshot create --store 目录 --source 离线目录 --name 快照名 [--parent 父快照名] [--description 描述] 工具参数
  reims-disk snapshot verify --store 目录
  reims-disk snapshot list --store 目录
  reims-disk snapshot tree --store 目录
  reims-disk snapshot restore --store 目录 --name 快照名 --to 新副本名 工具参数
  reims-disk snapshot recover --store 目录 --job 残留目录名 --name 快照名 --to 新副本名 工具参数
  reims-disk snapshot delete --store 目录 --name 叶快照名 --confirm 同一快照名
  reims-disk clone --store 目录 --source 离线目录 --to 新副本名 工具参数
  reims-disk expand --store 目录 --source 离线目录 --to 新副本名 --size-gib 目标容量 工具参数

工具参数为 --qemu-img 绝对路径 --sha256 可信摘要。所有目录使用本地绝对路径。
输入限同一次关机后取得的独立副本，目录内仅含 disk.qcow2 和 vars.fd。
恢复、克隆和扩容写入 copies 下的新目录。扩容只增加虚拟容量，不改变客体分区。
名称限 1 到 64 位小写英文、数字、下划线或短横线，首位用字母或数字。
描述限单行 512 个 Unicode 码点。verify 只读核对全部已发布快照的磁盘和 VARS 摘要。
`

func run(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, err := fmt.Fprint(out, help)
		return err
	}
	cmd, args := args[0], args[1:]
	if cmd == "snapshot" {
		if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
			_, err := fmt.Fprint(out, help)
			return err
		}
		cmd, args = "snapshot "+args[0], args[1:]
	}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(errOut)
	var s disk.Store
	var source, name, to, parent, description, confirm, size, job string
	fs.StringVar(&s.Root, "store", "", "本地离线仓库绝对路径")
	switch cmd {
	case "init", "snapshot list", "snapshot tree", "snapshot verify":
	case "snapshot delete":
		fs.StringVar(&name, "name", "", "要删除的叶快照名")
		fs.StringVar(&confirm, "confirm", "", "再次输入同一快照名以确认删除")
	case "snapshot create", "snapshot restore", "snapshot recover", "clone", "expand":
		fs.StringVar(&s.Tool.Path, "qemu-img", "", "可信 qemu-img.exe 绝对路径")
		fs.StringVar(&s.Tool.SHA256, "sha256", "", "qemu-img.exe 的 SHA-256")
		if cmd == "snapshot recover" {
			fs.StringVar(&job, "job", "", "work 下的 delete-数字 或 pending-数字 目录名")
		} else if cmd != "snapshot restore" {
			fs.StringVar(&source, "source", "", "仅含 disk.qcow2 和 vars.fd 的离线副本绝对路径")
		}
		if cmd != "snapshot create" {
			fs.StringVar(&to, "to", "", "新副本名")
		}
		if cmd == "snapshot create" || cmd == "snapshot restore" || cmd == "snapshot recover" {
			fs.StringVar(&name, "name", "", "快照名")
		}
		if cmd == "snapshot create" {
			fs.StringVar(&parent, "parent", "", "可选父快照名")
			fs.StringVar(&description, "description", "", "可选单行描述，最多 512 个 Unicode 码点")
		}
		if cmd == "expand" {
			fs.StringVar(&size, "size-gib", "", "扩容后的总容量，单位为 GiB，十进制整数")
		}
	default:
		return fmt.Errorf("未知命令 %q，请使用 --help", cmd)
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("不接受位置参数")
	}
	if s.Root == "" {
		return fmt.Errorf("缺少 --store")
	}
	var missing string
	fs.VisitAll(func(f *flag.Flag) {
		if f.Name != "parent" && f.Name != "description" && f.Value.String() == "" && missing == "" {
			missing = f.Name
		}
	})
	if missing != "" {
		return fmt.Errorf("缺少 --%s", missing)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var result any
	var err error
	switch cmd {
	case "init":
		err = s.Init()
		result = map[string]string{"store": s.Root}
	case "snapshot list", "snapshot tree":
		var list []disk.Snapshot
		list, err = s.List()
		result = list
		if err == nil && cmd == "snapshot tree" {
			result, err = disk.Tree(list)
		}
	case "snapshot verify":
		result, err = s.Verify(ctx)
	case "snapshot create":
		result, err = s.CreateWithDescription(ctx, source, name, parent, description)
	case "snapshot restore":
		result, err = s.Restore(ctx, name, to)
	case "snapshot recover":
		result, err = s.Recover(ctx, job, name, to)
	case "snapshot delete":
		if confirm != name {
			return fmt.Errorf("--confirm 必须与 --name 一致")
		}
		err = s.Delete(ctx, name)
		result = map[string]string{"deleted": name}
	case "clone":
		result, err = s.Clone(ctx, source, to)
	case "expand":
		gib, e := strconv.ParseUint(size, 10, 32)
		if e != nil || gib == 0 {
			return fmt.Errorf("--size-gib 需要十进制正整数")
		}
		result, err = s.Expand(ctx, source, to, int64(gib)<<30)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
