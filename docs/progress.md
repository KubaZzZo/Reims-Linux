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
| 阶段 2 图形集成 | 集成与本机矩阵完成，部分性能及故障场景未验收 | 同一已安装 Ubuntu 系统盘完成 GNOME/KDE/XFCE × 2D/VirGL/Venus 的九组 1080p 浏览器像素验证；常驻宿主自动 VirGL、停机诊断/降级、同盘 2D 冷启动与正常关机通过。Venus/Intel 有界负载完成，NVIDIA 超时，KDE 长帧仍明显；物理输入延迟、动态缩放和实际 GPU 丢失注入未验收。见[实测与限制](graphics-acceptance.md#2026-12-10-实机结果) |
| 阶段 3 至 4 | 待开始 | 宿客交互和发布验证 |

阶段 0 的本机 PoC 和阶段 1 的基础虚拟机管理均已通过验收。阶段 2 L3 图形策略增加物理显卡/驱动检测和运行时声明检查，匹配历史 PoC 的 WINQ-EMU 配置及 RTX 4050 型号时才自动选择 VirGL，未知结果选择 2D，永不自动选择 Venus；提供持久诊断和停止后的降级操作。实现见[图形说明](graphics.md)，本轮实测全部使用同一张 80 GiB 系统盘，最终停止、无租约且磁盘检查零错误。该轮 OpenGL 实际使用 Intel Iris Xe，不能根据 NVIDIA 枚举或历史 PoC 推断本轮 NVIDIA 负载成功；也没有建立所有桌面稳定 60 fps 的结论。PoC CLI 保留原配置级自动策略。阶段 1 实测环境和覆盖范围见[驱动说明](stage1-driver.md#桌面真机验证)。
