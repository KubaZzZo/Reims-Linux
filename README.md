# Reims-Linux

面向 Windows 11 x86-64 的独立社区项目，通过 QEMU 和 WHPX 管理完整 Linux 桌面虚拟机，并探索 VirGL 或 Venus 宿主 GPU 路径。现已提供阶段 0 PoC CLI 和阶段 1 Reims-Go 外部 L3 客体驱动源码；真实图形与 GPU 验收仍在继续。

阶段 1 使用固定 Reims-Go 公开 SDK，提供独立 VM 注册表、宿主 VMRef 进程托管、创建/配置/启停/删除、受限本地 QMP、UEFI/QCOW2、用户态 NAT 与可选回环 SSH 转发。安装和开发入口、能力限制与验证证据见[阶段 1 驱动说明](docs/stage1-driver.md)。

已提供使用 Go 标准库的阶段 0 CLI：固定文件和 SHA-256 的静态能力探测、QEMU 参数预览，以及显式 WHPX 的 Ubuntu ISO/已有系统盘启动。默认 2D，VirGL 和 Venus 需要明确选择；错误不会自动降级。单元测试验证参数传递与数据保护，不代表客体或 GPU 已通过真机验收。

```powershell
# 需 Go 1.26.0+，-Go 可指定精确工具链的 go.exe。
./scripts/stage1.ps1 check -Go 'C:/path/to/go/bin/go.exe'
go build -o .debug/runs/reims-poc.exe ./cmd/reims-poc
```

首次使用请先创建 `.debug` 目录，按[阶段 0 CLI 使用说明](docs/poc-cli.md)固定候选配置、校验介质并审阅 JSON 预览，再进行授权范围内的真机启动。

- [可行性与路线调整](docs/feasibility.md)
- [开发进度](docs/progress.md)
- [实机验证记录](docs/poc-results.md)
- [阶段 0 CLI 使用说明](docs/poc-cli.md)
- [阶段 1 外部 Linux 客体驱动](docs/stage1-driver.md)
