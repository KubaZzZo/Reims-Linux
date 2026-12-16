# P2 长帧隔离与证据判读

阶段 2 仍未验收。这里记录如何区分多个可能同时出现的等待区段。工具回归、历史数据回放和新一轮实机验收分别报告。

## 比较设计

1. 固定隔离 QEMU、固件、驱动、DLL 的摘要、实际加载模块、GPU、交流供电、窗口可见性、vCPU 数和亲和性。使用只读底盘、独立 overlay 与 VARS 副本，记录 QMP 块设备身份。实验开关默认关闭。不要在同一宿主并发运行对照 VM。
2. 先测 KDE/X11、KWin 合成开启、1080p60、DPR 1。保留 Firefox WebRender 和实际 GL renderer 证据。同一设备参数下浏览器可能走 VirGL，即使配置启用了 Venus。按 mixed / WebGL 分开，每页预热 2 秒，采集约 20 秒。检查画面、像素、可见性、实际桌面与 viewport。
3. 另起同配置的诊断轮，增加 ETW、SDL、宿主计时器或客体 trace。诊断轮记录开销和丢失计数。KWin 开关试验仅改变合成状态，核对开关前后和恢复后的状态。XFCE、独立 GL 应用、原生 Weston 和显式 Vulkan 作为分别报告的交叉实验。更换显示协议或 API 后不能单独归因 KWin。
4. 修复候选单独做至少五对同负载、相同冷暖启动规则的无探针对照，交替 AB 和 BA 顺序。保留失败启动、顺序和重试原因。不要用独立的首批 A 和末批 B 代替配对，也不要用插桩数据填补无探针失败轮。

## 如何阅读结果

- rAF 时间戳与 JS 实际回调入口各自形成窗口。两者相交时仍各报一行，不将时长相加。客体资源采样空档只能说明采样没有按期完成。
- 使用同一页、同一 guest boot 的浏览器锚点，再用同一次 host boot 的原始 QPC 和频率关联。记录漂移约束、半往返时间和有效区间。浏览器插值误差仍受浏览器时钟漂移、量化和调度影响。缺锚点、外推、时钟矛盾、不同 boot 或证据丢失时保留失败。
- 先查提交前空档、同一队列通知与取出，再查 GL 同步等待和归还路径。仅唯一命中的带 Fence 命令可计算段外差值。宿主 ctrl→resp 包括驱动、轮询与调度，日志相邻行还可能包含写盘和取锁。不可据此推算纯 GPU 时间。
- 线程 Ready 表示等待调度。Waiting 还需要栈和等待对象才能进一步分类。SDL 交换调用、相邻 Present 间隔、DWM 合成及最终扫描输出是不同事件。重叠覆盖按并集计，覆盖率不是因果贡献率。未覆盖部分仍待定位。
- 计时器系统读数、采集进程唤醒误差与 QEMU 线程状态分别保留。Windows 11 对窗口遮挡可能采取不同计时策略，见 [Microsoft 计时器说明](https://learn.microsoft.com/en-us/windows/win32/api/timeapi/nf-timeapi-timebeginperiod)。不主动变更计时器分辨率。
- WHPX 的请求返回仅界定调用耗时。缺跨层唯一身份时，不按向量、目标 CPU、时间接近或先后顺序猜测 IRQ 配对。即便匹配，客体 IRQ 入口延迟也包含调度和客体屏蔽中断等时间。

## 验收边界

沿用[历史基线](stage2-p2-kde-baseline-2026-12-11.md)的 1080p60 目标。分别报告每页平均 rAF Hz、P50/P95/P99、最大值、≥100 ms 与 >100 ms 次数、≥100 ms 累计时间和 ≥1 s 停顿。P95 目标 ≤20 ms，P99 目标 ≤33.33 ms。候选同时检查发生率与累计时长，任何长帧都需列明。样本中零次长帧也仅描述该批次。不能从 QMP、截图、输入注入或浏览器指标推导实际显示、物理输入延迟或恢复成功。

## 2026-12-16 历史回放样本

从本地归档 `D:/P2Measure6cf-R5-1216` 选取四次启动的两个负载，用于检查历史兼容性、时钟拒绝和配对缺项。选择时已知部分结果，不能作为候选收益估计。本次选样没有同启动的 ETW 记录。以下统计来自原始 `frameIntervals.samples`，按启动合计，两类负载的百分位仍分开计算。

| 归档启动 | rAF 间隔数 | ≥100 ms 次数 | 长间隔累计 ms | 最大 ms | 校时所需最小漂移 ppm |
|---|---:|---:|---:|---:|---:|
| Plain-01-round1-A | 1576 | 14 | 1905.02 | 267.12 | 399.31 |
| Plain-07-round4-B | 2392 | 1 | 109.50 | 109.50 | 110.55 |
| Plain-08-round4-A | 2332 | 3 | 408.98 | 170.62 | 800.36 |
| Plain-15-round8-B | 2359 | 3 | 484.36 | 182.90 | 2090.69 |

最后一次的 mixed 页 P99 为 17.50 ms，但有三次长间隔。该启动的 13 份校时文件共 95 次交换，给定 1000 ppm 时约束不成立。保留浏览器侧统计，拒绝向宿主时间投影。最小所需漂移只提供下界，不据此增大假设值。

复算时将各启动的 `guest-results` 原样复制到新 ROOT 下的同名目录。将该启动的 `clock-before.json`、`clock-periodic-*.json`、`clock-after.json` 放入各自的 `clocks/`。在每个启动目录的 `context.json` 中以 `qemu_pid` 保存本次 `process.json` 的 pid。不要跨启动复制任何宿主事件。以下为仓库根目录下的 PowerShell 复算入口，输出路径须未占用。

```powershell
$root = '.debug/replay'
python -B scripts/stage2-p2-profile.py $root
python -B scripts/stage2-gap-correlate.py $root
python -B scripts/stage2-clock-correlate.py "$root/Plain-15-round8-B/clocks/*.json" --drift-ppm 1000
python -B scripts/stage2-timeline.py $root --drift-ppm 1000 --output .debug/replay-timeline.json
```

预期看到 8 页、8659 个 rAF 间隔、21 个 ≥100 ms 事件。离线缺项及漂移矛盾应保留在报告中。完整采集还应保留二进制摘要、实际启动参数和该次启动的上下文。

## 2026-12-16 隔离 VM 采样

本轮只验证诊断入口并观察长帧。以[采集步骤](stage2-p2-diagnostics.md)为准。稳定运行时副本，4 vCPU、8 GiB、WHPX kernel-irqchip、virtio-vga-gl、blob、4G hostmem、Venus 设备开关开启，未设置 REIMS_XRGB_COMPUTE。KDE/X11 1080p60，KWin 与浏览器证据指向 VirGL Intel Iris Xe，不能视作 RTX 4050 或 Vulkan 结果。QEMU、实际加载的 virglrenderer DLL 和 CODE 的 SHA-256 前缀分别为 `a1509091be11d40f`、`4e6a97d98ebdf380`、`520b0d6bbdd2d238`。stderr 保留 vector 0 和 warn 日志级别警告。

同一启动，先开后关，均为 Whpx、120 秒、Repeats 1。每轮 Firefox 使用独立 profile，mixed 冷页在前，WebGL 暖页在后。数据来自 `timeline.json` 的 pages.stats。单位为毫秒。

| 轮次 / 页 | 间隔数 | Hz | P50 | P95 | P99 | 最大 | ≥100 / >100 | ≥100 累计 |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| review02 开 mixed | 1028 | 51.36 | 16.66 | 32.76 | 102.38 | 213.72 | 13 / 12 | 1815.66 |
| review02 开 WebGL | 1175 | 58.70 | 16.60 | 17.28 | 33.32 | 82.80 | 0 / 0 | 0 |
| review03 关 mixed | 1133 | 56.60 | 16.66 | 32.80 | 33.74 | 50.00 | 0 / 0 | 0 |
| review03 关 WebGL | 1124 | 56.13 | 16.66 | 32.88 | 34.14 | 90.58 | 0 / 0 | 0 |

四页可见与终点像素检查通过，未出现 ≥1 s rAF。review02 按 rAF 或 callback ≥100 ms 合计得到 17 个事件。两个启动内采集段的最小漂移分别是 80.64 和 23.21 ppm。两段各 114 个 timer_sample，系统 current_100ns 均为 10000。没有同轮 ETW 与中断记录，两次 timeline 均返回 1，原因是 no_host_events。无法从稳定的 1 ms 读数排除调度或交付抖动。

随后单独运行 10 秒 pure-gl，交换返回间隔 P50 / P95 / P99 / 最大分别为开启时 16.77 / 23.79 / 30.23 / 43.49（589 帧），关闭时 33.38 / 38.58 / 50.49 / 61.83（296 帧）。两次恢复回读均成功。关闭合成时 mixed 峰值较低，同时 GLX 中位间隔接近翻倍，WebGL 的 P95 也变高。一次固定顺序的对照无法区分缓存、启动顺序、合成节拍和底层路径。没有依据改变默认合成策略。

本地原始记录在 `.debug/runs/stage2-p2-review02-20261216-143729-85f40175`、`stage2-p2-review03-20261216-144012-6338e6c5`与 `.debug/smoke/run-0nuq5ke7/gl-{enabled,disabled}`。首轮 review01 因选择窗口缺 _NET_WM_PID 被拒绝。后续通过 D-Bus 校验同一 KWin PID，保留首轮失败记录。正常 ACPI 关机退出 0，qemu-img check 报告无错误，originals-before.json 与 originals-after.json 的摘要一致。原始证据仅本机保留，脚本经历过后续离线校验修订。

```powershell
$test.DurationSeconds = 120
./scripts/stage2-p2-capture.ps1 @test -Scenario Whpx -Label review02 -Compositor enabled
./scripts/stage2-p2-capture.ps1 @test -Scenario Whpx -Label review03 -Compositor disabled
# 对各自的 Evidence 根目录分别运行
python -B scripts/stage2-timeline.py $root --drift-ppm 1000 --output "$root/recheck.json"
```

## 历史 ETL 独立对照

另用 `python -B scripts/stage2-present-test.py --r3 D:/unbuntu/evidence/reims-profile-r3-20261212-181529` 复核历史 PID 34260、TID 35428 的 63 秒范围。2490 次 Present、2489 个间隔，指定的 9 个长间隔起止与历史值相差不超过 0.5 μs，逐窗调度合计误差小于一个 QPC tick。未发现 ETL 事件、缓冲区或消费丢失。历史文件没有宿主 boot UUID，不能拼入本次 VM。两份 QEMU 诊断补丁已在固定源码副本验证正反应用与还原，尚未完成完整构建和真实插桩运行。
