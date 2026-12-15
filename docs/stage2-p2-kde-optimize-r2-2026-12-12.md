# Stage 2 P2 KDE Optimize 第二轮实验记录

Stage 2 保持未通过。本轮将 Profile 指向的同步 blit 路径拆分计时，确认本次运行中主要 CPU 长尾落在 `glDeleteSync`。六种机制实验及补充计时均未建立稳定、可归因、可复现的性能收益，源码修复交付条件尚未满足，正式五轮同配置 A/B 尚未执行。所有实验源码、差异、独立 DLL、启动参数、逐帧结果、日志和失败记录保存在独立证据目录。

## 起点与范围

工作分支为 `kettu/reimslinux-stage-2-p2-kde-100157-ms`，本轮起点为 `0f270880813323a55ef3edd0967346bc8b5bb520`。基线采集和负载脚本继续读取固定提交 `842b99ff85e7efe69faa2972197db7f893565516` 的 detached 副本。目标工作树及祖先路径检查未发现额外 AGENTS.md，采用用户提供的协作约定。相关 Profile 和 Measure again 会话已结束，实测开始前检查进程和端口占用。

前序 Profile 第二轮报告为 Kettu 文档 `art_01M9MNSJN8HZWYACHSS4DYQDPM` 第 2 版。其六个长帧估计窗口中，QEMU 主线程过滤链等待约 628.39 ms，恢复上下文涉及 VirGL blit、Intel OpenGL、线程创建和 Kaspersky 过滤驱动。该证据给出本轮调查方向，具体 GL 指令与过滤等待对象的事件身份仍需继续关联。

本轮原始根目录为 `D:/unbuntu/evidence/reims-optimize-r2-20261212-163514`。九次隔离 VM 运行、22 页负载，共保留 24,155 个有效浏览器帧间隔。诊断运行有三对 mixed/WebGL，其余运行各一对。每页沿用约 2 秒预热、20 秒采样、1080p60、DPR 1 和既有动画及负载。全部页面通过可见性和 WebGL 像素校验。

## 运行时、源码与隔离

沿用 Windows 11、i5-13500H、Intel Iris Xe/RTX 4050 Laptop，QEMU 11.0.0、WHPX、4 vCPU、8 GiB、SDL OpenGL、VirtIO GPU blob/Venus，客体 KDE/X11。逐轮 `launch.json`、`block-nodes.json`、`guest-results/context.json` 和 `browser.json` 保存实际参数和检查结果。

每次运行复制前序运行时，只在独立目录替换实验 VirGL DLL。原 QCOW2 作为只读 backing，新建可写 overlay，复制 VARS。启动参数静态断言和 QMP 块节点均确认隔离。九次均正常 poweroff，QEMU exit 0，覆盖层 `qemu-img check` 全部返回 0。原盘、原 VARS 和 driver.json 的前后摘要逐轮一致，用户主工作区原有修改继续保留。

| 原件 | SHA-256 |
| --- | --- |
| QEMU | `a1509091be11d40f4cf0fb83aa2b6fe64c859e60ab5bf42e94b8cc9483bb7d9b` |
| 原 VirGL DLL | `4e6a97d98ebdf3809d204dfd58ed92f982141adaf942e168559e1dc6e2fa4d59` |
| OVMF CODE | `520b0d6bbdd2d238954ca73aa720edc3878311a88d7ebd8a27f468954d2c3ba9` |
| 系统盘 | `5e205ac35320783b795eaaed3f6c3de13be4a517ed48e416563468a2247b811c` |
| VARS | `ce050f683297180cf6ce9f84df7bf6075193149d92ab157a97eed29de584a93a` |
| driver.json | `3e9227939b0eb3edd8bf9b5a26c68858473fbac0ae18eaeef88aaed4525f4476` |

实验源码从现有 `sandperch/.debug/worktrees/virgl-combined/src` 复制，依赖和构建工具继续复用已有 H.264/Venus 联合环境。已有 manifest 标注的 VirGL 源码基点为 `e80354b8f5a0dedc62374b905a181874682659cc`。该目录缺独立 Git 元数据，`git rev-parse` 解析到外层项目提交，因此本轮以实际复制源码摘要、逐实验源码快照和差异标识构建输入。完整源树到原 DLL 的可重现映射仍待建立。

WSL Ubuntu 使用既有 LLVM/MinGW、Meson、Ninja、epoxy 和 Vulkan headers。配置继续启用 `venus=true`、`vulkan-dload=true`、`video=true`、`platforms=egl`，沿用 `tests=false`。完整命令见 `build-diagnostic.sh`、`rebuild-diagnostic.sh`、构建配置及各日志。每次构建后复制独立 DLL，后续增量构建不会改变已采集运行时的 DLL。

## 调用分段定位

在 `vrend_sync_make_current` 四个原有调用之间读取 Windows QPC，保持 Fence、make_current、WaitSync、DeleteSync 顺序。日志同时记录线程 ID、起始 QPC、频率、目标 context 和 sync。该诊断构建有 32,228 次完整调用。

| 阶段 | P50 µs | P95 µs | P99 µs | 最大 µs | 超过 20 ms |
| --- | ---: | ---: | ---: | ---: | ---: |
| glFenceSync | 9.9 | 19.6 | 34.4 | 315.3 | 0 |
| make_current | 94.3 | 213.8 | 329.0 | 1373.4 | 0 |
| glWaitSync | 2.6 | 5.2 | 16.0 | 221.3 | 0 |
| glDeleteSync | 917.4 | 1835.3 | 4534.3 | 3992089.1 | 29 |

删除累计约 39.65 秒，其中包括启动阶段约 3.99 秒的异常。此全程统计包含预热、页面间隔和启动活动，不能把全部删除成本归到有效测量帧中。`complete-call-analysis.json` 为最近秩统计，早期 `sync-analysis.json` 的中位数使用方式略有差异，两个版本均保留。

诊断运行最后一页有 119.84 ms 间隔。使用相邻 guest-load 墙钟/单调时钟和交换锚点估算，host QPC 窗口为 94412.883884～94413.003731 秒。窗口内删除重叠约 103.75 ms，其中连续调用分别约 17.81、23.53、19.28、17.79 和 29.38 ms，第一项仅部分重叠。逐调用数据见 `diagnostic-window-estimates.json`。该窗口关联说明两者在估计时序上一致。浏览器映射误差和中间漂移仍没有严格连续界，单帧依赖链尚待闭合，当前仍缺严格的逐帧因果证明。

## 候选实验与交付判断

各行仅约束本次实际配置和样本。候选间的测量轮数、计时日志和部分采集开销有差异，前段实验曾伴随宿主构建活动。以下结果用于否定已尝试的简单改法，稳定收益仍需独立的同配置五轮 A/B。

| 运行目录 | 源码策略 | 调用观察 | 页面最大间隔 ms |
| --- | --- | --- | --- |
| diagnostic-run | 原四调用加 QPC | 删除 P99 4.53 ms，最大 3.99 s | 六页最大 119.84 |
| flush-run | producer Fence 后显式 glFlush | flush 最大 0.60 ms，删除 P99 4.13 ms、最大 2.48 s，28 次超过 20 ms | 150.48 / 166.34 |
| deferred-run | Windows 有界 64 项回收队列，完成查询后删除，满时原路径回收 | 正常退出，无创建/回收计数不匹配日志 | 121.54 / 127.38 |
| deferred-timing-run | 上述队列补回收计时 | 查询最大 41.3 µs，删除 P99 5.54 ms、最大 1.55 s，9 次超过 20 ms | 66.86 / 75.82 |
| finish-run | Windows 用 producer glFinish 后切换 | Finish P99 2.91 ms、最大 25.07 ms，2 次超过 20 ms | 149.72 / 162.60 |
| finish-all-run | Finish 方案补 VirtIO Fence 删除计时 | 16,818 次 Fence 删除 P99 59.7 µs、最大 2.44 ms，Finish 最大 16.16 ms | 67.26 / 83.30 |
| owner-run | consumer Wait 后切回 producer 删除，再恢复 consumer | 删除 P99 10.27 ms、最大 48.88 ms，8 次超过 20 ms | 132.16 / 90.24 |
| lifetime-run | 保留一个已 flush 的共享 sync 到 reset/fini | 删除 P99 5.24 ms、最大 53.62 ms，3 次超过 20 ms | 86.20 / 66.44 |
| consumer-flush-run | consumer Wait 后显式 flush 再删除 | 删除 P99 9.23 ms、最大 43.52 ms，11 次超过 20 ms | 100.00 / 126.02 |

flush、producer/consumer 删除位置、保留共享对象均未消除删除成本。生产者 Fence 已完成后删除仍有长尾，单纯延后回收缺少收益。Finish 将执行顺序加强，但部分页面仍出现超过 100 ms 间隔，且部分短实验平均 rAF 降至约 48～52 Hz。按本次观测，VirtIO Fence 回收删除远低于 blit 删除成本。两者属于不同调用类别，finish-all 的局部低成本结果仍缺 blit 路径收益验证。

上述实验在证据目录保留源码和补丁，当前分支提交实验记录与索引。现有同步依赖继续作为正确性约束，后续源码候选需要单独核对资源共享、GL 错误、context 切换失败、队列边界、退出和设备重置。

lifetime 实验改变了对象长期存活时间。reset/fini 删除时需验证当前 context 与创建 context 的共享关系、sync worker 已停止、blitter 和 renderer 均已停止使用对象，以及清理线程的 GL 调用归属。该实验尚缺这些生命周期前置条件的独立验证，生产清理策略仍待设计和测试。

完整逐页统计见 `experiment-summary.json` 和每轮 `page-summary.json`，包含样本数、频率、最近秩百分位、超过 100 ms 数量、可见性、像素和视口结果。所有较慢轮次和启动异常均保留。

## 时钟、跟踪与观测边界

每轮保存前后和约每 5 秒的时钟交换。同一轮 boot ID 一致。九轮交换单次最大半宽为 3.83～32.17 ms，各轮最短交换锚点的 host QPC−guest monotonic 偏移范围约 1.90～177.62 ms。具体数值见 `experiment-summary.json`。全程固定 offset 无法支持准确关联，局部插值仍存在未约束的中间漂移。

仅 diagnostic-run 采集了约 245 秒客体 sched、DRM 和 VirtIO GPU perf，原始数据、日志及 perf script 均保留。本轮没有新增 ETW，前序 Profile 的原始 ETL 和 CSwitch/ReadyThread/GPU/DPC/ISR 分析继续作为宿主等待定位来源。QPC 计时约束对应 API 调用的 CPU 墙钟耗时，新的驱动线程/过滤等待事件身份尚未串联。

复用既有 Fence 解析和关联逻辑，共配对 113,925 个客体命令、59,262 个宿主 Fence，59,249 个带 Fence 客体请求全部唯一关联。两端解析异常和未配对项均为 0。客体往返 P50/P95/P99/最大为 2.899/10.904/20.971/171.028 ms，宿主 Fence 段为 2.998/9.413/15.392/94.495 ms。宿主段包含主循环和渲染器排队，命令身份关联仍需与单帧依赖分别核对。

当前 rAF 数据观察浏览器调度。客体 KWin、Mesa、SDL Present、GPU Fence 到实际扫描输出仍缺同帧依赖，物理输入尚未测量。日志打印和周期采集会改变测量开销，不能把短实验中偶然没有超过 100 ms 的间隔当作正式验收。

## 验证、审查和剩余工作

现有 stage2-fences 6 项、stage2-clock 5 项、stage2-summary 2 项和 stage2-repeat 2 项，共 15 项测试通过。九个 overlay 完整性检查通过，逐轮原件摘要一致。Go 1.26.0 对本轮起点源码快照执行完整 `go test -v -count=1 -timeout=5m ./...`、`go vet ./...`、`go build ./...` 均返回 0。使用独立短路径和短 TEMP 避开既知 AF_UNIX 长度限制。真实宿主 `TestHostRegistrationAndCreate` 因缺少宿主 executable 跳过，日志明确保留这一边界。

独立 Codex 会话 `60d67e44-d828-4651-b604-cda4f70dd7fa` 复核实验及源码，确认当前没有足以交付的修复。它要求保留 context 共享组、make_current 返回值、清理 context 和对象长期存活策略等限制。最终复核记录保存在证据目录。

最终复核还要求明确估计窗口的因果限制、VirtIO Fence 与 blit 删除调用类别差异、正式五轮 A/B 未执行和 lifetime 清理前置条件。本报告已补充这些事项。独立审查认为当前记录支持继续调查 glDeleteSync，生产源码修改仍缺交付依据。

最终 `evidence-sha256-v2.json` 覆盖 2,385 个可读文件、7,527,253,946 字节，SHA-256 为 `76fd0511405de46202ced59209a6a531faf405ef8abf9d8b838cfab9be691873`。两处不可读的 `.clang-format` 符号链接单独列出。运行时各 123 文件逐项比较，跨轮差异集中在实验 VirGL DLL，其余 122 文件一致。计时日志的所有前缀记录字段完整。结束检查未发现 QEMU、WPR、WPA、consent 进程，2226/2236 无监听。仓库索引保存关键文件摘要、逐页结果、检查及未完成项。

构建和分析失败原样保存，包括 UTF-8 被默认 GBK 解码、路径替换影响 PKG_CONFIG_SYSROOT_DIR、GLsync 的 printf 类型警告、owner 返回类型变更遗漏早退分支、源码目录少一层 src、Windows 符号链接读取失败及初次空摘要文件。已恢复的步骤各有后续成功日志。

既有 Fence 解析器直接扫描全部调度行时耗时过长，停止该分析子进程后，先筛选 VirtIO 事件，再调用同一解析及关联函数，成功生成 `diagnostic-fences-filtered.json`。原始 perf script 保留，筛选后的异常行号是筛选输入序号。失败退出和恢复脚本均保存。

下一可执行方向是给原四调用及驱动线程创建建立同 QPC 的 ETW 事件身份，检查删除前后的驱动锁与线程生命周期，再评估现有同步线程承接回收。QEMU 源码当前仅在 EGL 条件下启用相关线程，SDL 原生路径需要先验证 context 线程归属、共享和退出顺序。该方向仍是候选。改变 GPU 驱动、安全软件策略或新增宿主配置需要覆盖具体目标的授权。

源码修复、统一开销的同配置五轮 A/B、干净联合运行时、NVIDIA H.264/HEVC、Venus Vulkan/VirGL OpenGL、GNOME/KDE/XFCE 1080p 性能、动态分辨率、高 DPI、物理输入、GPU 故障恢复和长时间稳定性验收均待完成。Stage 2 保持未通过，Stage 3 尚未启动。
