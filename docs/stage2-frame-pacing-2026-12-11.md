# Stage 2 长帧分段诊断与受控运行时集成

Stage 2 **未通过桌面流畅度验收**，Stage 3 不启动。本轮补齐客体调度、DRM vblank、
VirtIO-GPU 命令与宿主 Fence 的原始关联证据，发现长帧同时存在宿主 Fence 段内和段外延迟；
尚未完成 Windows ETW / SDL Present 分段，不能宣称找到全部根因或修复 P2。

OVMF 共享 BAR 补丁已接入显式受控配置；启用 Venus 的 H.264 修正 DLL 构建成功并在同一
运行时验证 NVIDIA Vulkan 可见呈现、Intel VirGL 浏览器与 Intel VA-API 像素正确性。
稳定安装未替换。机器可读结果、摘要和原始文件定位见[证据索引](evidence/stage2-frame-pacing-20261211.json)。

## 环境与复现

Windows 11、i5-13500H、RTX 4050 Laptop 与 Iris Xe，WINQ Alpha10/QEMU 11.0.0、WHPX
kernel irqchip、4 vCPU、8 GiB、同一原 80 GiB QCOW2 和存量 UEFI VARS；KDE Plasma 5.27.11/X11，
1920×1080、DPR 1、Mesa 25.2.8。NVIDIA 当前驱动 `32.0.16.2147`，Intel `31.0.101.3959`。
本轮不降低分辨率、关闭动画、减少页面负载或修改宿主全局 GPU 首选项。

沿用交错六页 mixed/WebGL 负载。Firefox `about:support` 确认 WebRender、实际 WebGL 为
`virgl (Intel(R) Iris(R) Xe Graphics)`；Venus 启动模式不代表浏览器使用 Vulkan。
六页均通过可见性及像素校验，首张 mixed 的实际 1080p 截图已人工确认正确、无遮挡。

| 页面 | 平均 rAF 频率 Hz | P95 ms | P99 ms | 最大间隔 ms |
| --- | ---: | ---: | ---: | ---: |
| 01 mixed | 33.90 | 66.66 | 87.80 | 150.50 |
| 02 WebGL | 39.52 | 50.52 | 83.06 | 100.20 |
| 03 WebGL | 39.22 | 50.40 | 72.76 | 107.48 |
| 04 mixed | 38.13 | 66.66 | 84.08 | 119.24 |
| 05 mixed | 49.53 | 33.94 | 66.96 | 144.86 |
| 06 WebGL | 46.82 | 50.00 | 67.22 | 100.38 |

平均频率为样本数/原始间隔总时长，不是物理扫描 FPS。六页保留每帧、输入事件、长任务、
截图、分辨率和渲染器。软件 XTEST 输入到下一次 rAF 回调的样本为 3–61 ms，不能解释成
物理输入到光子延迟。239.83 秒宿主采样中 QEMU 消耗 301.69 CPU 秒，等于单逻辑核心
125.79% 的平均占用；这段包含页面切换、空闲及诊断采集，不是纯负载或整机 CPU 指标。
客体 `/proc/stat`、meminfo、宿主各线程 CPU/亲和性/拓扑原始记录均保留，未完成完整宿客 GPU
利用率和三桌面统一资源矩阵。

## 长帧定位结果

第一轮 CPU perf 为 170 秒、62,784 样本、丢样本 0。第二轮另采 85 秒的 sched_switch/wakeup、
DRM vblank 和 virtio_gpu queue/response，共 635,016 事件；解析未见丢失记录。
两轮采集开销不同，分别保留。原 perf.data 与 perf script 均保存。

宿主启用 `-msg timestamp=on -D <trace>`，经本地 QMP 开关 `virtio_gpu_fence*`。
没有时间戳的首轮 trace 保留但不用于精确对齐。新 `stage2-fences.py` 按设备/virtqueue/seqno
配对 19,951 个客体命令，再关联 10,899 个带 Fence 请求。命令往返 P50/P95/P99/最大为
5.68/26.89/42.001/290.664 ms。宿主文件覆盖更长窗口，含 47,423 个完整 Fence，不能将其
总体分布直接与客体窗口当作同一分布比较；报告保留未配对和所有连接状态。

相同 fence ID 的实例说明存在两种延迟：

| 关联场景 | 客体命令往返 | 宿主 ctrl→resp | 已支持的判断 |
| --- | ---: | ---: | --- |
| 131.88 ms 页面长帧，Renderer，Fence 41671 | 64.207 ms | 3.971 ms | 约 60 ms 位于宿主 Fence 记录段外 |
| 同一长帧，CanvasRenderer，Fence 41672 | 64.162 ms | 3.000 ms | 约 61 ms 位于段外 |
| 同一长帧，Fence 41661 | 56.132 ms | 49.961 ms | 本次主要延迟包含在宿主 Fence 段内 |
| 117.04 ms 页面长帧，KWin，Fence 39895 | 65.682 ms | 1.849 ms | compositor 同样有大段段外等待 |

最差页面帧对应 JS drawMs 约 1 ms，不能用 JS 绘制过慢单独解释。段外时间包含提交排队、
QEMU 主循环/锁、vCPU 调度、通知返回和 guest handler；宿主 Fence 段也包含渲染器及轮询
调度，不能叫纯 GPU 执行时间。已核对源码已有 WHPX 5 ms exit-loop 截止和 1 ms Fence
poll，未重复提交这些机制作为新修复，也未将先前亲和性调优当作根因修复。

WPR GPU 再次失败 `0xc5585011`；logman DxgKrnl 失败 `Access is denied`，当前 token 没有
系统性能采集权限。未修改系统策略或提权，WPR 无遗留 recording。因此 WHPX Ready/Running、
QEMU 主线程锁等待和 SDL Present 的完整宿主时间线仍缺失。

新增 `stage2-clock.py` 用 SSH 交换产生宿客偏移区间，Windows 使用精确 FILETIME，保留网络/
调度边界、单调时间、boot ID、失败及总超时。本机 Python 普通 time 墙钟报告 15.625 ms
分辨率，早期无误差样本无法形成共同区间，失败记录保留。精确采集前后不确定度约
±1.09/±0.36 ms，偏移中心变化约 5.8 ms；guest wall 比 host 快约 3.06 秒。
逐帧→guest perf 先用 guest-load 的单调/墙钟对校准，宿客关联保留漂移误差，不宣称亚毫秒因果。

## 固件、日志和视频的受控集成

`firmware.gpuSharedBAR` 显式固定补丁 CODE 的路径和摘要；原 CODE 仍作为已有 VM 身份和
回退来源，存量 VARS 不重建。仅最终 Venus 模式选择新 CODE 并发送 opt-in，切换其它模式
撤销。代码拒绝错误摘要、大小、同一文件、错误 profile/layout 和 VM 目录内产物。
最终宿主策略更新同时处理 GPU/CODE/fw_cfg，不重复哈希大 ISO。

本机单独建立受控 runtime，保留原 DLL fallback。合并 DLL 保持 Venus/video 同时启用，
修正 NVIDIA H.264 short-format 配置选择，补齐严格 C 原型、QEMU 导出和官方 Windows Vulkan
头。QEMU 的 31 个导入符号均存在，无磁盘加载通过。正常 PoC CLI 读取新配置，对原 VM
生成计划，再由前轮补丁 Broker 启动，保存 stdout/stderr、启动和退出元数据。它验证受控
Broker 路径，**不是生产常驻 L3 插件的部署验收**。

同次启动中，NVIDIA Venus 持续立方体两张截图已保存，首张人工确认正确且无遮挡；
Intel VirGL 两页浏览器可见性/像素通过，但最大间隔仍为 157.12/142.82 ms。
这不是 P2 修复的前后对照，不能把其变化归因于 DLL 或固件。Intel VA-API 在仅测试进程
加载的 Mesa 26.0.3/FFmpeg 8.0.1 下：

| 解码样本 | 硬解/软解帧数 | 完全一致帧数 |
| --- | ---: | ---: |
| H.264 Main 640×368，P/B 帧 | 60/60 | 60 |
| H.264 High 1920×1080，四切片，P/B 帧 | 180/180 | 180 |
| HEVC Main 640×368 | 60/60 | 60 |

1080p 硬解导出图已人工确认正确。日志明确 VA 驱动为 Intel VirGL，**尚未复验组合运行时的
NVIDIA D3D11 硬解**；历史关闭 Venus 的 NVIDIA DLL 测试不能替代此项。没有测试浏览器零拷贝、
NV12 回读或物理视频播放 FPS。完整补丁、选择函数回归与构建说明见[视频补丁](../patches/virglrenderer/README.md)。

## 重复枚举与身份

Windows 原生 Vulkan 与 DXGI 都有四个 Intel 条目，LUID 一一对应且不同；Loader 调试只
加载一份 Intel ICD 和一份 NVIDIA ICD。guest 仅 Venus ICD、禁用 Mesa device-select 后仍
重复四次，因此不是 guest 多个 ICD 或 device-select 重复。单独强制 Intel ICD 的额外探针
在 vkCreateInstance 返回错误，保留失败，不当作成功枚举。

Mesa 25.2.8 `vn_physical_device_init_uuids` 按 vendorID/deviceID SHA1 合成 deviceUUID，
并清空 LUID，解释了 guest 相同 UUID 和丢失宿主区分信息。宿主原生顺序 Intel 在前，而
guest 枚举中 NVIDIA 在前；顺序改变的具体排序规则尚未验证，不能持久化 GPU0/GPU1。Windows 为什么
产生多个 Intel 适配器尚未定位，不能声称已修复枚举源头。

新增身份枚举/选择工具和测试，按 vendor/device、UUID、名称及有效 LUID 过滤，必须唯一；
重复 UUID 不去重，来宾 Intel 歧义会明确失败，唯一 NVIDIA 可选择。可见性工具还核对
vkcube 实际选卡文本，避免把枚举列表当作实际使用设备。

## 冷启动、安全状态与剩余验收

本轮四次真实启动均经 guest sync/poweroff，Broker 均保存 exit0。两次使用合并受控运行时，
第二次 boot ID 改变，旧持久文件和本轮新写 1 MiB 文件摘要均保持。NVIDIA 第二次冷启动三轮
180 帧为 1.346/1.160/1.040 秒完成；不是 FPS 测量。第一次合并运行时关机等待较长，已保留
观察记录，没有强杀或清除租约。未执行新的长时间 soak。

最后无 QEMU、lease=null、prepare lock 缺失；driver.json 摘要不变，仍 gpu=auto/SSH 2226。
稳定 QEMU/qemu-img、原 CODE、VARS 模板、原 VirGL DLL 摘要保持。原盘只经历正常客体写入，
没有复制、重建或离线修复；`qemu-img check` 为 check-errors=0，dirty=false、corrupt=false。
VARS 按正常启动更新，未被模板覆盖。不对不存在的 macOS 运行实例宣称重新验收共存。

| 项目 | 本轮状态 |
| --- | --- |
| P2 根因修复与多轮 A/B | 未完成；已有跨层 Fence 分段证据，缺 ETW/SDL/WHPX 调度证据 |
| 固件受控接入与回退 | 代码/针对性回归/正常计划生成及受控实机通过；稳定 L3 部署未做 |
| 原始输出与组合视频运行时 | Broker 原始输出和组合 DLL 实机通过；NVIDIA 视频仍待复验 |
| Intel 重复枚举 | 定位到 host DXGI/Vulkan 与 guest UUID 生成规则；Windows 适配器源头未查明 |
| 动态分辨率/VirGL 缩放/高 DPI | 本轮未推进，沿用历史有限结论 |
| 实体输入与真实 GPU 丢失恢复 | 未测；软件 XTEST 不计实体延迟，初始化失败不计真实 device loss |
| GNOME/KDE/XFCE 完整新矩阵 | 仅 KDE 新采集；滚动、窗口动画、视频播放逐帧完整矩阵未完成 |
| 多轮启停与持久化 | 本轮四次 exit0、组合两次冷启动和摘要通过；新长时 soak 未做 |
| Stage 3 | 未开始 |

## 回归与失败纪律

最终 `stage1.ps1 check` 的 Go test/vet/build 和完整宿主合成集成通过。固件针对性测试覆盖
最终图形策略双向切换、回退、存量 VARS/磁盘/身份字节保留和无效产物拒绝。新增时钟、Fence、
设备身份测试覆盖漂移、超时、未配对/重复 ID、丢失标记和歧义拒绝。H.264 实际 C 函数十项
测试及 ASan/UBSan 通过，恢复“固定配置0”缺陷会被测试拒绝。

第一次全仓检查误传诊断专用 Broker 作为完整 CLI，集成失败；更正后宿主集成通过。
一次既有 stage0-soak synthetic healthy 出现异常，临时证据被框架清理，原因未确定；
单独重跑四场景及最终全仓通过，没有放宽断言。构建中的 Windows/WSL Git 路径、旧 C 原型、
Vulkan Windows/video 头、ABI 校验解析和 UTF-8 预览读取失败都保留原日志。交付构建脚本已在
新的固定版本 Linux checkout 完整执行成功，生成 3,381,248 字节 DLL 及 build-manifest。
干净重建摘要 `fb5744648df072238a0ebd6480e96ceb1329bdec2867a3d195e0626fb1d235e0` 与实测
产物 `4e6a97d98ebdf3809d204dfd58ed92f982141adaf942e168559e1dc6e2fa4d59` 不同；新产物尚未
再次实机验收，不宣称跨构建上下文字节可重现。

Python 浏览器服务整组回归中，停滞 body 用例两次超时；单独运行、保留 stderr 的完整组及
最终原测试完整组随后通过，未捕获明确根因，不能宣称已修复。没有修改服务超时或断言。交付补丁另发现历史
CRLF 和新增 `.def` 的 Git 元数据缺失，已修正并更新摘要；这些包装错误不影响已实机验证的 DLL，
修正后的交付入口已通过上述干净应用和完整构建校验。
