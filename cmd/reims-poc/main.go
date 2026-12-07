package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"

	"reims-linux/internal/poc"
)

const help = `Reims-Linux 阶段 0 PoC

用法：
  reims-poc help
  reims-poc probe --config runtime.json
  reims-poc boot --config runtime.json --data-root 绝对目录 --name ubuntu [选项]

probe 只调用固定运行时的版本和 help，输出静态能力声明，不证明 WHPX/GPU 可运行。
boot 默认输出 JSON 参数预览，不写入磁盘也不执行 QEMU；加 --run 才真实启动。
安装时须指定 --iso 绝对路径和 --iso-sha256；安装后去掉两项，从已有盘冷启动。
所有运行时文件和固件必须在配置中固定绝对路径及 SHA-256。
--gpu 默认 auto：仅匹配已验证 WINQ Alpha10 11.0.0/host/irqchip=on/split OVMF 时选 VirGL，其余选 2D。
显式 --gpu 2d|virgl|venus 保持用户选择，运行失败不自动切换模式。
`

func run(ctx context.Context, args []string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(out, help)
		return nil
	}
	if args[0] != "probe" && args[0] != "boot" {
		return fmt.Errorf("未知命令 %q；使用 help 查看用法", args[0])
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(errOut)
	configPath := fs.String("config", "", "固定运行时 JSON 配置路径（必填）")
	var o poc.Options
	var execute bool
	if args[0] == "boot" {
		fs.StringVar(&o.Root, "data-root", "", "已存在的隔离 VM 根目录绝对路径")
		fs.StringVar(&o.Name, "name", "ubuntu", "VM 名称")
		fs.StringVar(&o.ISO, "iso", "", "可选安装 ISO 绝对路径；省略时仅使用已有磁盘")
		fs.StringVar(&o.ISOSHA256, "iso-sha256", "", "ISO 官方 SHA-256（使用 ISO 时必填）")
		fs.StringVar(&o.Mode, "gpu", "auto", "auto、2d、virgl 或 venus；失败不自动降级")
		fs.IntVar(&o.MemoryMiB, "memory", 4096, "客体内存 MiB")
		fs.IntVar(&o.CPUs, "cpus", 4, "客体 CPU 数量")
		fs.IntVar(&o.DiskGiB, "disk", 64, "仅新建盘时使用的容量 GiB；不调整已有盘")
		fs.BoolVar(&execute, "run", false, "真实启动；默认仅预览")
	}
	if err := fs.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("不接受位置参数: %v", fs.Args())
	}
	if *configPath == "" {
		return fmt.Errorf("缺少 --config")
	}
	c, err := poc.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	if args[0] == "probe" {
		if err := c.Validate(); err != nil {
			return err
		}
		if runtime.GOOS != "windows" {
			return fmt.Errorf("真实运行时探测仅面向 Windows")
		}
		report, err := poc.Probe(ctx, c, poc.ExecRunner{})
		if e := encoder.Encode(report); e != nil {
			return e
		}
		return err
	}
	if !execute {
		if err := c.Validate(); err != nil {
			return err
		}
		p, err := poc.BuildPlan(c, o)
		if err != nil {
			return err
		}
		return encoder.Encode(p)
	}
	if runtime.GOOS != "windows" {
		return fmt.Errorf("WHPX 启动仅面向 Windows")
	}
	logPath, err := poc.Launch(ctx, c, o, poc.ExecRunner{}, out)
	if logPath != "" {
		fmt.Fprintln(errOut, "本次运行日志:", logPath)
	}
	return err
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		os.Exit(1)
	}
}
