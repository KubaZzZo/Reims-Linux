# 可行性与路线调整

## Windows 运行时

QEMU 与 WHPX 可以作为 Windows 11 上的 CPU 虚拟化路线。本机 Windows 11 企业版 Build 26300 已启用 Windows Hypervisor Platform，并检测到运行中的 Hypervisor。固件虚拟化 WMI 字段同时返回 `false`，因此以 QEMU 成功创建并运行 WHPX 客体作为验收依据。GPU 为 RTX 4050 Laptop 和 Intel Iris Xe，OpenGL、Vulkan 和视频解码均需分别实测。

首轮选用 WINQ-EMU Alpha 10，发布仓库提供带 SHA-256 的 NSIS 安装包，可直接解包获取 QEMU、配套 virglrenderer、SDL 与固件。自行构建需要匹配的 virglrenderer 与 MSYS2 UCRT64。qemu-virgl-whpx v0.0.5 可作为 VirGL 备选，该发布资产未提供独立摘要。两套构建的 CPU、WHPX 中断控制器和固件参数分别记录。运行时发布前核对实际构建提交、补丁、二进制摘要与许可。 [Alpha 10 发布资产](https://github.com/cmspam/winq-emu/releases/tag/alpha10) · [WINQ-EMU QEMU 源码](https://github.com/awemorris/qemu-win32-vulkan/blob/4dd4da5f15e6c105156c10fa1990c06191b2d324/README.md) · [WINQ-EMU virglrenderer 源码](https://github.com/cmspam/winq-emu-virglrenderer/tree/e80354b8f5a0dedc62374b905a181874682659cc) · [VirGL v0.0.5 资产](https://github.com/droidbakers/qemu-virgl-whpx/releases/tag/v0.0.5)

## Reims-Go 接入

先按主线提交 `f080c634b9955b1e8d4426a92589067f21643f86` 核对。插件契约为 `pluginApi 1.3.0`，界面契约为 `uiApi 2.2.0`，包清单为 `plugin.json`。宿主支持 `runtimeKind: external` 和 `host/vm.spawn`，可通过公开 SDK 接入进程托管与状态上报。阶段 1 开始后还需用 `pkg/drivertest` 和实际 GUI 校验创建、停止、重启及进程归属。 [插件契约](https://github.com/Nwflower/Reims-Go/blob/f080c634b9955b1e8d4426a92589067f21643f86/docs/plugin-architecture.md) · [进程托管类型](https://github.com/Nwflower/Reims-Go/blob/f080c634b9955b1e8d4426a92589067f21643f86/pkg/pluginproto/types.go) · [契约套件](https://github.com/Nwflower/Reims-Go/blob/f080c634b9955b1e8d4426a92589067f21643f86/pkg/drivertest/sidecar_runner.go)

## 验收顺序

1. 固定 QEMU 资产、固件及 Ubuntu 24.04 LTS ISO 的来源和校验值，先验证 WHPX 启动和 2D 画面。按构建记录 CPU 型号和中断控制器选项。
2. 使用同一 ISO 和宿主测试 VirGL，再单独测试 Venus。记录客体渲染器、宿主 GPU 引擎负载和软件回退。将视频解码放在独立的验证项。
3. 已完成 Ubuntu 安装和 2D／VirGL 冷启动。按操作者决定，L3 基本生命周期开发与尚未完成的桌面性能、正常关机和持久化验收并行推进。正式发布需满足实际硬件渲染及桌面可用性门槛。
4. 依次扩展图形模式、宿客交互、快照和网络。VMware 对比采用同机、同配置并记录 Hyper-V/VBS 状态，待功能可用后再形成性能数据。
