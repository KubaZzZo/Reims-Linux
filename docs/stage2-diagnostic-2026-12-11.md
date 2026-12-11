# Stage 2 底层诊断与暂停记录（2026-12-11）

本轮已为 P0 提供隔离宿主补丁，并定位、实机验证了本次 NVIDIA X11 Venus 超时的
共享内存缓存属性原因。P1 仅完成受控临时修复；尚未形成正常启动即生效的稳定方案。
P2 长帧仍存在，未达到稳定 60 FPS。因宿主低电量按用户要求暂停。

## 环境与证据边界

Windows 11、i5-13500H、RTX 4050 Laptop + Iris Xe，WHPX、WINQ-EMU Alpha10 /
QEMU 11.0.0、Ubuntu 24.04、Mesa 25.2.8，使用现有同一张 80 GiB 系统盘。
本轮读取到的 NVIDIA 驱动已为 `32.0.16.2147`（Vulkan 报告 621.47），
与历史报告中的 532.10 不同；本轮未更新驱动。Intel 为 `31.0.101.3959`。
因此不能把本轮结果等同于旧驱动的兼容性验证。

原始资料保留在本工作区 `.debug/runs/diagnostic/`，客体采集副本位于其
`reims-diagnostic/` 子目录，原生宿主探针数据另存于 `.debug/runs/`。
`.debug` 不提交 Git，继续工作必须保留此工作区。QMP running、设备枚举、
API 完成率及浏览器 rAF 均未单独作为桌面图形验收依据。

## P0：保留 QEMU 原始输出

固定 Reims-Go 的 `SpawnManagedVMProcessWithRef` 未连接 `exec.Cmd.Stdout/Stderr`，
也未保留 `Wait` 错误。这是已查明的诊断缺口。

实际修改分为宿主补丁和插件接入：

- [宿主补丁](../patches/reims-go/README.md)覆盖 Broker、sidecar、协议和针对性测试，
  保存轮转输出及启动/退出元数据，返回可选 `log_dir`。补丁固定到当前依赖版本并附文件摘要。
- `internal/driver/process_logs.go` 的 `loggingHost.SpawnVMProcessWithRef` 接入可选字段；
  `processLogEvidence` 检查目录范围、路径类型、插件/驱动/VM/PID 归属，并有界读取日志。
- `internal/driver/lifecycle.go` 在新启动时清除旧引用、保存本次目录；
  `graphics.go` 的 `GraphicsDiagnose` 返回进程证据；旧宿主继续明确报告输出不可用。
- 文本分类区分 GPU 初始化/设备丢失、WHPX、Vulkan 超时、呈现超时、渲染进程及客体启动信号；
  裸 futex 等待仍为 unknown。分类与自动恢复权限分离，不触发停止、降级或重生。

隔离宿主 `internal/plugin`、`pkg/pluginsdk`、`pkg/pluginproto` 测试通过，
包含真实子进程二进制输出、退出码、轮转、容量和写盘失败后的排空。
真实 QEMU 无磁盘错误参数 `-display sdl,gl=invalid-reims-probe` 的 stderr/exit1 已捕获。
宿主/插件集成测试通过（约 69 秒），该测试使用合成运行时，未完成此宿主的真实客体验收。
生产宿主、安装插件和固定运行时未替换。

保留的失败包括 SDL dummy 初始化触发 Windows 异常退出 `3221225477`，
以及一次 Windows TempDir 清理失败；后续完整包测试通过，不将前者宣称为 SDL 分类验证。
主要测试证据：`.debug/runs/broker-full-tests.log`、`host-plugin-integration.log`。

## P1：NVIDIA X11 超时的因果证据及临时修复

复现入口为 KDE X11 下的 `vkcube --gpu_number 0 --c 180 --width 960 --height 540`。
修复前 22 秒有界测试超时，58 秒复测也超时；截图可见无遮挡且正确的立方体，
说明并非完全没有渲染进展。Intel 同项完成。

调用栈将等待定位到 WSI 线程的 `xcb_put_image → xcb_send_request → writev`，
主线程等待同一 XCB 互斥锁。Xorg 仍接收数据、响应客户端。
Mesa 25.2.8 `src/virtio/vulkan/vn_wsi.c:vn_wsi_init` 对
`VK_DRIVER_ID_NVIDIA_PROPRIETARY` 强制 `.sw_device`，使呈现走 CPU 回读/X11 路径。
此处的 CPU 呈现路径不表示 Vulkan 渲染使用软件设备；本轮未移除此上游保护。

客体 VirtIO-GPU 为 `0000:00:02.0`、`1af4:1050`，共享 blob BAR4 范围为
`0x800000000–0x8ffffffff`（4 GiB）。`/proc/mtrr` 中起点 `0x800000000`、
大小 32 GiB 的 UC 条目覆盖了此 BAR，与 Vulkan cached 内存映射冲突。
在约 2 MiB 的 960×540 回读中：

| 路径 | 实测 CPU 读取耗时 | 像素 |
| --- | --- | --- |
| Windows 原生 NVIDIA cached | 0.556–0.831 ms | 正确 |
| 原始客体 NVIDIA cached | 288–309 ms | 正确 |
| 客体 coherent uncached 对照 | 约 5–21 ms | 正确 |
| 客体移除覆盖 UC 的受控实验 | 0.16–5.9 ms | 正确 |

`scripts/guest-gpu-cache.py` 提供 `inspect` 和临时 `run`，检查 QEMU DMI、
PCI 身份、实际共享内存 capability、BAR 范围、UC 覆盖/引用次数和保守 MTRR 槽位预算。
`run` 将覆盖 UC 条目拆成三段，仅排除 GPU 共享 BAR，其他范围保留 UC；
命令结束后在 `finally` 恢复原布局，保存 before/plan/applied/restored/command/exit。
该工具只用于已验证的隔离测试客体，未作为启动服务安装；无法在断电或 SIGKILL 后执行 finally。

首次拆分实验暴露 Linux 同类型包含范围会合并并增加父条目引用次数，导致事务验证及初次回滚失败。
当时已明确恢复额外三次引用并确认原 UC count=1。最终实现先移除父条目再添加子条目，
回滚先移除子条目再恢复父条目；回归测试模拟此合并行为和负载异常恢复。
失败事务的日志保留在 `cache-fixed-validation/`，成功记录在 `cache-fixed-validation2/`。

最终受控拆分修复的交错测试：

| GPU | 第 1 轮 180 帧 | 第 2 轮 | 第 3 轮 |
| --- | --- | --- | --- |
| NVIDIA | 1.818 s | 1.696 s | 1.929 s |
| Intel | 1.945 s | 1.548 s | 1.677 s |

六轮均正常退出，保留无遮挡正确立方体截图。NVIDIA X11 最小呈现探针 180 帧约 0.663 秒，
`vkAcquireNextImageKHR` 中位 0.0072 ms、最大 5.966 ms；修复前 10 帧对照 Acquire
平均约 178 ms、最大约 326 ms，而 Fence 平均约 0.6 ms。API 完成率不等于物理显示帧率。

新增 `vulkan-probe.py` 逐 API 输出进入/返回、VkResult、线程和时间戳，覆盖初始化、设备、
内存、命令提交、Fence 和完整像素回读；原生 Windows 与客体两 GPU 均完成 180 次离屏清除。
该探针验证 transfer/image 执行，不代表图形管线或 WSI。`vulkan-present-probe.py` 增加
X11 surface/swapchain/acquire/present 分段证据。探针需要外层截止时间约束。

证据：`window-results.json`、`fixed-window-results.json`、`nv-fixed-present.jsonl`、
`nvidia-cached-readback.jsonl`、`nvidia-coherent-readback.jsonl`、
`nvidia-cached-mtrr-experiment.jsonl`，以及 `cube-full-stack.json`、`xorg-full-stack.json`。
以上位于 `.debug/runs/diagnostic/reims-diagnostic/`。

仍需第二次冷启动、Wayland、长时间和更多轮次验证，并定位应在固件、QEMU 或客体映射层
持久修复的位置。普通启动尚未应用此临时修复，不宣称 NVIDIA 支持已全面恢复。

## P2：长帧未解决

新增 `scripts/stage2-host-threads.py`，只读采样确切 QEMU 进程身份、线程 CPU 时间、
优先级、亲和性、CPU 拓扑及墙钟/性能计数器。未修改宿主全局调度策略。

WINQ QEMU `accel/whpx/whpx-accel-ops.c` 将四个 vCPU 固定到 LP0/1/2/3，
本机拓扑对应两个 P 核的 SMT 线程。临时对照改为 LP0/2/4/6 后恢复原四个 mask，
长帧仍在，因此未提交亲和性调优作为修复。

| 有效页面样本 | P50 | P95 | P99 | 最大帧间隔 |
| --- | --- | --- | --- | --- |
| 原始 mixed | 16.68 ms | 50 ms | 150 ms | 262.70 ms |
| 原始 webgl | 16.68 ms | 33.60 ms | 100.16 ms | 250.56 ms |
| 四物理核 mixed | — | — | — | 245.10 ms |
| 四物理核 webgl | — | — | — | 181.32 ms |
| 最后 perf mixed / webgl | — | — | — | 293.74 / 270.22 ms |

这些页面可见且像素验证通过。缓存修复 trial 的 mixed 仍有 232.74 ms 长帧，
第二页像素验证失败且 Firefox 清理超时，保留失败证据，不计为有效性能验收。
最早一轮第二页因锁屏失效，后续使用进程生命周期内的 D-Bus inhibit，无持久桌面设置变更。
Venus 启动模式中的 Firefox 实际仍为 Intel VirGL/OpenGL，不是 Vulkan 浏览器结果。

WPR CPU/GPU 采集报 `0xc5585011`（无法启用性能采样策略），未更改系统策略，
没有遗留 recording。客体 perf cpu-clock 采集 80 秒、30,164 样本、零丢失；
硬件 cycles/instructions 不可用。约 67% 样本为空闲，KWin/Renderer/CanvasRenderer 中
`iowrite16 → virtqueue_notify` 占总样本约 2.58% / 1.94% / 1.96%，提示需继续研究
VirtIO 通知与 WHPX exit 开销，但尚未建立其与长帧的完整因果关系。
同期 QEMU 主线程约占 26.6 CPU 秒/100 秒，各 vCPU 约 14–16 CPU 秒。

原始 perf、页面报告及主机采样见 `perf-original/`、`perf-physical-cores/`、
`perf-cache-only/`、`perf-stacks/`、`kde-browser-perf.data` 和
`.debug/runs/diagnostic/kde-perf-host-threads.jsonl`。
尚无独立桌面呈现指标或新的 VMware 同机对照，GNOME 历史长停顿也未证明修复。

## 安全状态及续接顺序

客体先 sync，再正常 poweroff；进程已退出，现有记录 lease=null、gpu=auto、SSH 2226。
客体 MTRR 和宿主进程亲和性已恢复。未创建新系统盘，未重置 GPU、替换驱动/稳定运行时，
未部署隔离宿主补丁。P3–P6 未因此轮诊断完成；WHPX exit4 仍作为独立问题保留。
状态证据为 `.debug/runs/diagnostic/paused-safe-state.json`。

收尾验证：四项缓存规划/回滚测试、五个新增 Python 文件语法检查及干净副本补丁应用/摘要检查通过。
全仓库 `stage1.ps1 check` 在低电量收尾时尚未完成，已中止，不报告完整 test/vet/build 通过；
原始输出保留在 `.debug/runs/stage2-wrapup-check.log`，需明日续跑。

续接时先读 `.debug/runs/stage2-resume.md`，重新检查没有遗留 QEMU/租约；
随后完成隔离宿主真实启动及冷启动对照，再测 Wayland。P2 先补齐宿主调度/呈现证据，
对齐 guest perf 与 host 时间线，再决定底层修改。不要复用旧 PID/线程 ID 的亲和性脚本。
