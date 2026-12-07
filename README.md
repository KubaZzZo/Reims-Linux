# Reims-Linux

面向 Windows 11 x86-64 的独立社区项目，通过 QEMU 和 WHPX 管理完整 Linux 桌面虚拟机，并探索 VirGL 或 Venus 宿主 GPU 路径。现已提供阶段 0 PoC CLI 和阶段 1 Reims-Go 外部 L3 客体驱动源码；真实图形与 GPU 验收仍在继续。

阶段 1 使用固定 Reims-Go 公开 SDK，提供独立 VM 注册表、宿主 VMRef 进程托管、创建/配置/启停/删除、受限本地 QMP、UEFI/QCOW2、用户态 NAT 与可选回环 SSH 转发。安装和开发入口、能力限制与验证证据见[阶段 1 驱动说明](docs/stage1-driver.md)。

已提供使用 Go 标准库的阶段 0 CLI：固定文件和 SHA-256 的静态能力探测、QEMU 参数预览，以及显式 WHPX 的 Ubuntu ISO/已有系统盘启动。CLI 和新建 L3 VM 默认 `gpu=auto`：仅已验证的 WINQ-EMU Alpha10/QEMU 11.0.0、CPU `host`、`irqchip=on`、split OVMF 与 SDL 组合选择 VirGL，其余选择 2D；运行失败不会换模式重试。显式 `2d`、`virgl`、`venus` 和已有 VM 设置均保留原义。

本机用户已确认上述 WINQ 组合在 4 vCPU、4096 MiB、USB HID 和 Windows 高性能 GPU 首选项下交互流畅，相比 `irqchip=off` 的 1–3 秒延迟明显改善。这是特定配置的人工使用反馈，不代替独立 GPU 渲染器/性能验收；Windows 首选项已由协调会话在本轮验收环境中配置，启动程序不会自动修改它。可按[PoC 启动说明](docs/poc-cli.md)预览同一组合，或在[新建 Linux VM](docs/stage1-driver.md)时保留 `auto`。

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
- [阶段 0 验收工具与判定方法](docs/stage0-acceptance.md)
- [阶段 1 外部 Linux 客体驱动](docs/stage1-driver.md)
