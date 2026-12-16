# 采集 KDE 长帧

本工具链用于隔离实验。阶段 2 的性能判定与样本解释见[隔离实验](stage2-p2-isolation.md)。新工具不会替换稳定运行时。诊断补丁只应用到独立的上游源树。

## 准备一次测试

- Windows x64 使用 PowerShell、Python 3.12 和 Windows OpenSSH。仅采集已经启动的本机隔离 QEMU。检查 PID、创建时间、回环 SSH 监听者、只读 backing 节点、独立 overlay 和 VARS，保留实际加载 DLL 的 SHA-256。应在受控实验会话中关闭其他 VM，避免端口和硬件资源争用。
- SSH 私钥和已核对的 known_hosts 留在宿主机。禁止关闭主机密钥检查。用专用客体测试账号登录可见的 X11 桌面，保持前台、无遮挡和不锁屏。Firefox 测试沿用 xrandr、xdotool、glxinfo、gnome-screenshot、Python GI 与独立 Firefox profile。测试会在客体注入软件按键，复制 about:support 到该客体剪贴板。避免在日常会话或启用宿客剪贴板同步时运行。
- 各轮单独保存到 `.debug/runs`。ETL、perf、浏览器诊断页、截图、故障日志和命令行可能含私密信息，留在隔离环境。仅将复算所需的最小脱敏摘要纳入版本控制。不要重复使用输出文件。
- 首轮使用稳定版，不开实验性 XRGB 或 compute 开关。锁定硬件、系统版本、供电、固件和运行时，保留启动失败与部分结果。诊断轮结束后通过已核实的正常关机路径退出，离线检查 overlay 和原始文件摘要。

## 诊断构建

固定上游为 [WINQ-EMU QEMU 596dd7dd](https://github.com/cmspam/winq-emu-qemu/tree/596dd7dd79870ff9eedc260cc7c800243da0ee16)。使用干净 LF 检出的上游副本，先确认 commit 与工作树。以下命令从 Reims-Linux 根目录执行。将 `$src` 设为该副本的绝对路径。每种实验只选择相应补丁，现有 `virgl-fence.patch` 无需应用。

```powershell
$patch = (Resolve-Path patches/qemu/sdl-present-diagnostics.patch).Path
if ((git -C $src rev-parse HEAD) -ne '596dd7dd79870ff9eedc260cc7c800243da0ee16') { throw 'Wrong QEMU revision' }
if (git -C $src status --porcelain) { throw 'Use a clean upstream worktree' }
git -C $src -c core.autocrlf=false apply --check $patch
if ($LASTEXITCODE) { throw 'Patch check failed' }
git -C $src -c core.autocrlf=false apply $patch
if ($LASTEXITCODE) { throw 'Patch application failed' }
# 完成独立构建并记录构建命令和哈希后，核对并撤销本次补丁
git -C $src -c core.autocrlf=false apply --reverse --check $patch
if ($LASTEXITCODE) { throw 'Reverse check failed' }
git -C $src -c core.autocrlf=false apply --reverse $patch
if ($LASTEXITCODE) { throw 'Reverse application failed' }
```

第二份补丁为 `patches/qemu/whpx-interrupt-diagnostics.patch`。仅在独立 QEMU 的启动环境中指定以下绝对路径，每个文件使用全新文件名。不要写入系统环境变量。

| 补丁开关 | 采集内容 |
|---|---|
| `REIMS_SDL_TRACE` | SDL OpenGL swap、2D renderer present 与消息泵间隙 |
| `REIMS_WHPX_TRACE` | x86 WHPX 的 MSI 请求，包含 vector、destination 和 HRESULT |

CSV 的 `qpc_begin,qpc_end,qpc_hz,pid,tid,kind` 使用原始宿主计数和线程身份。WHPX 路径附加 `vector,destination,hresult`。记录动作可能延迟下一次调用，须和无探针轮分开。MSI 请求没有客体可核对的唯一请求 ID，单凭这份 CSV 不能测得交付延迟。退出后确认文件可读、完整性与采样覆盖范围。未写出、写入失败和缺事件均须保留为未验证。

## A0 同轮采集

在测试机上设置环境变量 `REIMS_TEST_KEY` 和 `REIMS_TEST_KNOWN_HOSTS` 指向本地测试文件。若有多个进程，按启动记录手动指定唯一 PID。以下示例要求只有一个 QEMU。一次只执行一条采集命令。换轮时重新核对进程与运行时身份。

```powershell
$vm = @(Get-Process -Name qemu-system-x86_64 -ErrorAction Stop)
if ($vm.Count -ne 1) { throw 'Select one isolated QEMU' }
$test = @{
    QemuPID = $vm[0].Id
    SSHKey = $env:REIMS_TEST_KEY
    KnownHosts = $env:REIMS_TEST_KNOWN_HOSTS
    SSHPort = 2226
    GuestUser = 'stage2'
    Session = 'kde-x11'
    Repeats = 1
    DurationSeconds = 180
}
./scripts/stage2-p2-capture.ps1 @test -Scenario Baseline -Label kde-on -Compositor enabled
./scripts/stage2-p2-capture.ps1 @test -Scenario Whpx -Label kde-timer -Compositor enabled
./scripts/stage2-p2-capture.ps1 @test -Scenario Present -Label kde-etw -Compositor enabled
```

从终端的 Evidence 行取得根目录 `$root`。单次采集的启动目录记为 `$run`。每个目录包含 `context.json`、`clocks/`、`host/` 与 `guest-results/`。离线重建索引时只对没有 profile.json 的新目录运行 `python -B scripts/stage2-p2-profile.py $root`。失败轮保留原目录，不复用同名文件。检查远端残留的测试目录并按本地证据保留策略管理。

- 在浏览器页显式启用 `--anchors` 后，结果包含 `browserGuestAnchors`。核对每页唯一 pageId、guestBootId、sequence、phase、browserBeforeMs 和 browserAfterMs。预热前与结束后各三次，中间周期采集。页面和回调时间使用毫秒，客体 monotonic 使用纳秒。
- `profile.json` 中 pages 按完整相对路径识别。同一负载可重复，不根据目录顺序补造 A/B 关系。对照组缺失、锚点缺失、漂移冲突和不完整采集分别保留。浏览器锚点本身会干扰调度，应另做关闭锚点的对照。

## A1 ETW 与 SDL

Present 轮需要管理员权限、Windows Performance Recorder 的 GeneralProfile、GPU 和 DesktopComposition 配置、ETW 管理命令及 PATH 上的 x64 MinGW GCC。先核对 `wpr -status` 与磁盘余量。历史 368 秒 ETL 约 17.6 GB，另需临时导出空间。录制中断时只对照本轮 wpr-request.json、wpr-start.json 和实例名检查，不能取消其他录制。单独采集时使用全新目录。

```powershell
$h = (New-Item -ItemType Directory -Path (Join-Path '.debug/runs' ('present-' + [guid]::NewGuid()))).FullName
./scripts/stage2-etw.ps1 -OutputDirectory $h -QemuPID $test.QemuPID -DurationSeconds 180
```

核对 `etw-capture.json`、`etw-evidence.json` 和 `present.jsonl`。保留原始 ETL。DxgKrnl 184 v1 相邻同流 Present 的间隔为 present_gap。CSwitch 与 ReadyThread 切分 running、waiting、ready。DWM 事件是桌面级时间点，不能按 QEMU PID 过滤或当作该窗口的完整合成耗时。用 WPA 复查长窗口中的线程、抢占、等待栈及队列。检查 SDL 同线程的 sdl_swap、sdl_present、pump_gap，分别代表 GL 交换调用、2D Present 调用、两次消息泵观察之间的间隔。消息泵间隙还包括正常工作。未知事件版本、丢事件、缺线程身份或缺启动标识的历史数据均不能补成完整关联。

## A2 时钟和中断

Whpx 轮默认只读采集 timer.jsonl。也可单独执行以下命令。第二条需要诊断构建的同轮 CSV，由调用者核对日志和启动记录。将 `$run` 指向本轮目录，`$irq` 指向采集完毕的 CSV。

```powershell
python -B scripts/stage2-timer.py --pid $test.QemuPID --seconds 30 --output .debug/timer-single.jsonl
$c = Get-ChildItem "$run/clocks/*.json" | Select-Object -First 1
$clock = Get-Content -Raw -LiteralPath $c.FullName | ConvertFrom-Json
if (!$clock.valid -or $clock.schema -ne 2) { throw 'Invalid clock sample' }
python -B scripts/stage2-whpx.py --irq $irq --pid $test.QemuPID --host-boot-id $clock.host_counter.boot_id --output "$run/host/whpx.jsonl"
```

- `timer_resolution.current_100ns` 和 `current_ns` 为系统读数。保留 system_time_adjustment、windows、periodic_wake.error_summary_ns 和每次唤醒的 QPC。tid 属于 sampler_pid。单独比较可见、遮挡条件下的数据，避免用采集进程代替目标线程。
- 可加 `--qmp cpus.json --ready ready.jsonl`。前者为同进程 query-cpus-fast 返回值，后者仅含同轮 ready 行。cpu-index 对应 thread-id，不能把中断发起线程视为目的 vCPU。九列 CSV 仅生成 irq_request。若另有带唯一 request_id 和 guest_boot_id 的宿主 JSONL 与客体入口记录，可再传 `--guest-irq guest-irq.jsonl --clock "$run/clocks/*.json" --drift-ppm 1000`。入口字段包括 cpu 和 monotonic_ns。交付上下界要求同启动、同目标、时钟可行且顺序明确。普通 perf IRQ 记录没有该 ID。


## 关闭 QEMU 后关联 SDL

独立诊断进程从启动起独占 CSV。对于已核实由同一进程写出的完整文件，在独立复算目录复制该次采集的 clocks、context 和 guest-results，保留原始 ETL 路径和原始记录。把 `$srcHost` 指向原始 host 目录，`$dstHost` 指向复算目录下新建的 host，`$sdl` 指向已关闭的 CSV。先核对启动环境、进程创建时间、stderr、关闭记录和 CSV 来源。绑定文件是操作者对这些记录的声明，哈希只能校验内容，不能独立证明来源。

```powershell
$cap = Get-Content "$srcHost/etw-capture.json" -Raw | ConvertFrom-Json
$binding = $cap | Select-Object pid,created_filetime,host_boot_id,qpc_hz,@{n='sha256';e={(Get-FileHash -LiteralPath $sdl).Hash}}
$binding | ConvertTo-Json | Out-File "$dstHost/sdl-binding.json" -Encoding utf8 -NoClobber
python -B scripts/stage2-present.py --etl "$srcHost/host.etl" --capture "$srcHost/etw-capture.json" --pid $cap.pid --sdl-csv $sdl --sdl-binding "$dstHost/sdl-binding.json" --output "$dstHost/present.jsonl"
```

无绑定的 CSV 保留未知身份。检查 ETL 窗口外与跨边界事件计数。不能由记录缺失推导 SDL 未阻塞。

## A3 客体隔离

同一会话依次改变 KWin 状态。记录每轮设置前、采集中、结束后的实际状态与恢复结果。切换到独立 XFCE 登录会话后才可设置 `$test.Session = 'xfce-x11'`。不要在测试时更换会话。异常退出后先人工核实恢复情况。

```powershell
./scripts/stage2-p2-capture.ps1 @test -Scenario Whpx -Label kde-off -Compositor disabled
```

以下命令在客体的 scripts 副本内用桌面用户执行，使用新输出目录。每轮保持同样的桌面模式。需要 X11、xprop、gdbus、libGL、glxinfo，XFCE 还需要 xfconf-query。Weston、vkcube、perf 依赖独立安装和已有权限。跟踪时在单独终端启动 perf 并检查时间覆盖。

```bash
python3 -B stage2-compositor.py --session kde-x11 --compositor enabled --workload pure-gl --gl-seconds 10 --label gl-enabled --output gl-enabled
python3 -B stage2-compositor.py --session kde-x11 --compositor disabled --workload pure-gl --gl-seconds 10 --label gl-disabled --output gl-disabled
python3 -B stage2-compositor.py --session weston --label weston --output weston-sample
python3 -B stage2-compositor.py --session venus --label venus --output venus-sample
bash stage2-guest-trace.sh --output trace-sample --seconds 120 --label guest
```

读取 `compositor-context.json` 的 initial、before、renderer、restoration、errors 及 `probes/gl-frames.json`。GLX 客户端使用 960×540 窗口，记录 start_ns、swap_start_ns、swap_done_ns。比较相邻交换返回时间和 glFinish 在内的提交阶段。Weston 和 Venus 辅助探针只按各自记录描述，不能代替原生桌面帧分布。perf 按可用 sched、DRM、VirtIO、IRQ 事件采集，检查丢失和权限错误。没有跨层唯一标识时保持分层分析。

## A4 离线复算

```powershell
python -B scripts/stage2-gap-correlate.py $root
python -B scripts/stage2-timeline.py $root --drift-ppm 1000 --output "$root/timeline.json"
```

`present.jsonl` 和 `whpx.jsonl` 统一使用 kind、qpc_begin、qpc_end、qpc_hz、pid、tid、host_boot_id。仅使用同轮启动上下文。检查 runs 中的 clocks、sources 和 errors，再读 pages 的 stats 与 events。每一行事件分别给出 raf_window 与 callback_window。在浏览器线性插值和显式漂移假设下，inner 和 outer 分别表示保守内窗与可能外窗。coverage 中的 covered_ms 是所列事件相交的并集，包含正常运行和 Present 间隔，不能用它估计阻塞占比。unexplained_ms 只度量未被事件覆盖的时段。缺宿主区间时覆盖为空，timer.jsonl 不能充当调度事件。返回 0 表示离线证据检查完整，1 表示保留了缺项报告，2 表示输入或输出失败。性能、故障恢复和物理呈现需独立验收。

显示和设备丢失的准备步骤见[阶段 2 底线测试](stage2-device-loss.md)。
