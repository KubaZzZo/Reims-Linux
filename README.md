# Reims-Linux

面向 Windows 11 x86-64 的独立社区项目，通过 QEMU 和 WHPX 管理完整 Linux 桌面虚拟机，支持 VirtIO 2D、OpenGL/VirGL 和实验性 Vulkan/Venus。现已提供阶段 0 PoC CLI、阶段 1 Reims-Go 外部 L3 客体驱动，以及阶段 2 的保守图形检测、选择、诊断和停机恢复；真实桌面和性能覆盖范围由验收记录单独说明。

阶段 1 使用固定 Reims-Go 公开 SDK，提供独立 VM 注册表、宿主 VMRef 进程托管、创建/配置/启停/删除、受限本地 QMP、UEFI/QCOW2、用户态 NAT 与可选回环 SSH 转发。安装和开发入口、能力限制与验证证据见[阶段 1 驱动说明](docs/stage1-driver.md)。

阶段 2 L3 VM 默认 `gpu=auto`：将 Windows present/started 物理显卡及驱动、固定运行时声明和历史客体实测分开记录；仅已验证的 WINQ-EMU Alpha10/QEMU 11.0.0、CPU `host`、`irqchip=on`、split OVMF、SDL 与检测到的 PoC RTX 4050 型号、VirGL 声明同时匹配时选择 VirGL，其余选 2D。混合显卡的 render-only NVIDIA 设备也参与检测。自动模式永不选择 Venus，显式模式和已有 VM 设置保持原义；不自动强停或重复 spawn。模式、原因、健康记录与恢复命令见[阶段 2 图形说明](docs/graphics.md)。

新建 Alpha10 VM 提供 1080p 初始显示提示与 SDL 2D 缩放设置，旧 VM 不迁移。黑屏或 device-loss 报告可以持久记录并在确认停机后降级到 2D；固定宿主丢弃 QEMU stderr，不能保证自动检测运行中图形故障。QMP running、窗口或截图均不等于客体渲染验证。

2026-12-17 阶段 3 在本机完成[日常开发功能验收](docs/progress.md#2026-12-17-阶段-3-日常开发验收)，覆盖 Windows 与 KDE Wayland 文本同步、共享目录编译和写回校验。阶段 2 暂停深入调优，保留图形诊断和当前运行时，桌面流畅度仍未通过验收。阶段 3 可从 Reims-Go 主页侧栏「资源 → Linux 工具」或虚拟机的「更多」菜单打开 [Linux 宿客管理](cmd/reims-tools/README.md)，管理 Guest Tools、端口、剪贴板、窗口跟随、Windows 文件拖放和[共享目录](cmd/reims-share/README.md)。[离线磁盘工具](cmd/reims-disk/README.md)仍使用命令行。各项独立验收，详见[开发进度](docs/progress.md)。

2026-12-11 图形诊断记录。OVMF 共享 BAR 缓存修复已完成前轮 X11/Wayland 隔离验证，并新增显式 `firmware.gpuSharedBAR` 配置接入，保留原 CODE 和存量 VARS。独立受控运行时已合并启用 Venus 的 H.264 修正 DLL，完成 NVIDIA Vulkan 可见画面、Intel VirGL 浏览器、Intel VA-API 300 帧软硬解逐帧一致及第二次冷启动持久化验证；稳定安装未替换。KDE 长帧仍在：本轮六页 1080p 的最大 rAF 间隔为 100.2–150.5 ms，合并运行时补测仍达 157.1 ms。已关联 guest 调度/VirtIO-GPU 和宿主 Fence，部分 64 ms 命令往返仅含 3–4 ms 宿主 Fence 段；根因与修复尚待宿主 ETW、SDL Present 证据。详见[本轮诊断与受控集成](docs/stage2-frame-pacing-2026-12-11.md)。

2026-12-10 历史测试已在同一张已安装 Ubuntu 的 80 GiB 系统盘完成 GNOME、KDE、XFCE 与三种模式的九组 1080p Firefox 像素验证，以及真实常驻宿主的自动 VirGL 启动、停机降级和同盘 2D 冷启动。后续四组、每组交错六页的重复采样仍出现 KDE 长帧。该时点原固件的 NVIDIA Venus 超时结论仅适用于当时配置；修复后的受控配置以上方最新记录为准。受控分辨率往返及 2D 活动浏览器期间的 SDL 缩放通过；VirGL 同步缩放、DPI 切换、物理输入延迟及真实 GPU 丢失仍未验收，详见[历史补充复测](docs/graphics-acceptance.md#补充复测与重复性能对照)。

阶段 0 CLI 继续提供固定文件和 SHA-256 的静态能力探测、QEMU 参数预览，以及显式 WHPX 的 Ubuntu ISO/已有系统盘启动。其 `auto` 为配置级策略，不执行 L3 宿主 GPU 检测。

历史 PoC 中，本机用户确认上述 WINQ 组合在 4 vCPU、4096 MiB、USB HID 和 Windows 高性能 GPU 首选项下交互流畅，相比 `irqchip=off` 的 1–3 秒延迟明显改善。GPU API 和持久化的实测边界见[实机记录](docs/poc-results.md)，该历史反馈不代替阶段 2 的 1080p 帧时间、桌面环境和浏览器验收。启动程序不会修改 Windows GPU 首选项。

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
- [阶段 2 图形模式、诊断与恢复](docs/graphics.md)
- [阶段 2 图形验收与实测结果](docs/graphics-acceptance.md)
