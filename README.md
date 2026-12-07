# Reims-Linux

面向 Windows 11 x86-64 的独立社区项目，探索通过 QEMU 和 WHPX 运行完整 Linux 桌面虚拟机，以及通过 VirGL 或 Venus 使用宿主 GPU。当前处于运行时可行性验证阶段。

已提供使用 Go 标准库的阶段 0 CLI：固定文件和 SHA-256 的静态能力探测、QEMU 参数预览，以及显式 WHPX 的 Ubuntu ISO/已有系统盘启动。默认 2D，VirGL 和 Venus 需要明确选择；错误不会自动降级。单元测试验证参数传递与数据保护，不代表客体或 GPU 已通过真机验收。

```powershell
$env:GOTOOLCHAIN = 'local'
New-Item -ItemType Directory -Force .debug/tmp, .debug/runs | Out-Null
$env:TEMP = (Resolve-Path .debug/tmp).Path
$env:TMP = $env:TEMP
go test ./...
go build -o .debug/runs/reims-poc.exe ./cmd/reims-poc
& ./.debug/runs/reims-poc.exe help
```

首次使用请先创建 `.debug` 目录，按[阶段 0 CLI 使用说明](docs/poc-cli.md)固定候选配置、校验介质并审阅 JSON 预览，再进行授权范围内的真机启动。

- [可行性与路线调整](docs/feasibility.md)
- [开发进度](docs/progress.md)
- [实机验证记录](docs/poc-results.md)
- [阶段 0 CLI 使用说明](docs/poc-cli.md)
