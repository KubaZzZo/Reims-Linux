# 开发进度

| 阶段 | 状态 | 当前证据 |
| --- | --- | --- |
| 可行性分析 | 完成 | 已核对本机 WHPX、候选源码和宿主插件契约 |
| 阶段 0 可重复 PoC | 完成 | 已实现静态探测、参数预览和 ISO／系统盘启动入口。代码审查返修后，Windows 上 Go 测试、`vet`、构建及实际启动冒烟均通过 |
| 阶段 0 桌面交互 | 本机通过 | 操作者确认 WINQ-EMU Alpha 10、WHPX 内核中断开启、4 vCPU、4 GiB 和 VirGL SDL 下 Ubuntu 桌面可流畅使用。见[实机记录](poc-results.md) |
| 阶段 0 客体渲染与持久化 | 本机通过 | Ubuntu 通过 VirGL 使用 RTX 4050 运行 OpenGL。Vulkan 在此配置下枚举到软件设备。正常关机后从同一 QCOW2 冷启动，1 MiB 文件摘要与宿主记录一致。见[实机记录](poc-results.md#阶段-0-收尾复测) |
| 阶段 0 长时间运行 | 60 分钟复测通过 | 操作者确认首轮在 15 分 58 秒时因误关虚拟机而中止。第二轮连续采样 3,600.48 秒，共 118 个样本，零异常。 |
| 阶段 0 实体键盘 | 本机通过 | 操作者在已安装的 Ubuntu 桌面终端用实体键盘输入测试命令并回车，截图显示完整命令和预期输出。见[实机记录](poc-results.md#阶段-0-收尾复测) |
| Venus 硬件 Vulkan | 本机通过 | WINQ-EMU Alpha 10 的独立 Venus 实例枚举 RTX 4050 与 Iris Xe。`vkcube-wayland` 选择 RTX 4050 并完成 300 帧。见[补充实测](poc-results.md#2026-12-08--venus-与视频解码复测)。 |
| 视频硬件解码 | H.264 与 HEVC 样本通过 | Mesa 26.0.3 和 `yuv420p` 回读下，原版 Alpha 10 在 Intel Iris Xe 通过 H.264 四组共 300 帧。RTX 4050 使用修正 D3D11 解码配置选择的本地构建后，H.264 五组共 480 帧与软解逐帧一致，HEVC Main 回归通过。NV12 回读和浏览器零拷贝尚未验收。见 [H.264 首帧诊断](poc-results.md#h264-首帧诊断与复测)。 |
| VMware 同机对照 | 跳过 | 操作者确认跳过同机性能对照。 |
| 阶段 1 基础 L3 管理 | 代码与集成验证完成 | Windows x64 L3 驱动支持创建、查看、配置、启停、重启、删除及停机卸载 ISO。公开驱动契约、真实 Reims-Go 宿主的合成运行时集成、Go 全量检查和宿主打包均通过。见[驱动说明](stage1-driver.md) |
| 阶段 1 桌面真机验收 | 本机通过 | 从 Reims-Go 向导创建 Linux VM，在同一张新建 QCOW2 上完成 Ubuntu 24.04.5 LTS 安装。卸载 ISO 后两次冷启动进入桌面。宿主重启菜单可用，测试文件摘要在重启前后相同。见[桌面真机验证](stage1-driver.md#桌面真机验证)。 |
| 阶段 1 双机共存 | 本机通过 | Ubuntu 与已有 macOS VM 在同一个 Reims-Go 中同时运行。在 Ubuntu 启动、重启和正常关机前后的采样中，macOS QMP 均报告运行中，进程身份保持一致。共存验收后，操作者主动关闭 macOS VM 以释放内存。 |
| 阶段 1 客体渲染器 | 本机复测完成 | 已安装的 Ubuntu Wayland 会话中，GLX 与 Wayland EGL 的 OpenGL 路径使用 VirGL 和 RTX 4050。Vulkan 仅枚举到 `llvmpipe` CPU 设备。见[桌面真机验证](stage1-driver.md#桌面真机验证)。 |
| 阶段 1 实体键盘 | 本机通过 | 操作者在 L3 驱动启动的 Ubuntu 桌面终端用实体键盘输入 `echo PHYSICAL-B` 并按 Enter，截图显示命令和预期输出 `PHYSICAL-B`。 |
| 阶段 2 至 4 | 待开始 | GPU 加速与桌面性能、宿客交互和发布验证 |

阶段 0 的本机 PoC 和阶段 1 的基础虚拟机管理均已通过验收。PoC CLI 和新建 L3 VM 采用自动图形选择。匹配本机验证的 WINQ-EMU 配置时使用 VirGL，其余配置使用 2D。阶段 1 实测环境和覆盖范围见[驱动说明](stage1-driver.md#桌面真机验证)。
