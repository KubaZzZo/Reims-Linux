# 阶段 2 窗口与设备丢失测试准备

2026-12-16 仅有离线测试。未实施跨屏操作、故障注入或真实恢复。真实 TDR 需要单独授权。以下脚本不触发 TDR，不负责停机、修改驱动设置或重启。

## A5 动态窗口与 DPI

准备不同缩放的两台显示器、独立测试桌面和可见且无遮挡的 SDL 窗口。沿用[同轮采集](stage2-p2-diagnostics.md)中的 `$test`。窗口脚本会移动窗口、改变大小并采集画面。仅在专用测试环境运行。在独立终端中与启用锚点的单页测量同步，预热结束后运行，整个操作必须落在同一有效页内。

```powershell
$p = Get-Process -Id $test.QemuPID
$created = $p.StartTime.ToUniversalTime().ToString('o')
$dir = (New-Item -ItemType Directory -Path (Join-Path '.debug/runs' ('display-' + [guid]::NewGuid()))).FullName
./scripts/stage2-display.ps1 -QemuPid $p.Id -ProcessCreationTimeUtc $created -WindowTitle $p.MainWindowTitle -Output "$dir/display.json"
# $run 为本轮启动目录。若操作在 WebGL 页进行，改用 02-webgl。
python -B scripts/stage2-display-summary.py --display "$dir/display.json" --browser "$run/guest-results/01-mixed/browser.json" --clock "$run/clocks/periodic.json" --drift-ppm 1000 --output "$dir/summary.json"
```

依次核对 960×540、1440×810、最大化、恢复、跨 DPI、返回原屏和最终恢复。检查同一窗口、PID 和创建时间，实际客户区、显示器、DPI、QPC、连续截图差异和对齐的可见绘制。核对客体仍为受控画面、整页末尾截图和 WebGL 像素。屏幕遮挡、无不同 DPI 的显示器、时间无法对齐或恢复失败均须保留缺口。当前探针只能观察窗口缩放，未验证客体动态改变分辨率、逐阶段独立像素读回、输入坐标或持续前台状态。

## A6 设备丢失证据

在另行批准的隔离试验中，事先备份盘、VARS 和客体持久标志。观察器按 PID 与 UTC 创建时间持有进程身份，只读系统日志。如下使用独立新目录，`$p` 与 `$created` 取自本次受测进程。

```powershell
$loss = (New-Item -ItemType Directory -Path (Join-Path '.debug/runs' ('loss-' + [guid]::NewGuid()))).FullName
./scripts/stage2-device-loss.ps1 -Mode observe -QemuPid $p.Id -ProcessCreationTimeUtc $created -Seconds 60 -Output "$loss/tdr-observation.json"
# 仅在以下原始材料和清单都存在后离线执行
./scripts/stage2-device-loss.ps1 -Mode analyze -EvidenceDirectory $loss -Output "$loss/analysis.json"
```

| 文件 | 核对内容 |
|---|---|
| tdr-observation.json | 唯一 System Display/4101 的原始 XML、时间及当时进程身份，排除模拟与观察错误 |
| qemu-affected.json | 同一进程、同一启动、相关 QPC 区间内特定设备丢失签名，关联日志原行和 SHA-256 |
| stop.json | 已停机的驱动证据与原进程退出时序 |
| downgrade.json | 既有 graphics-downgrade 命令在停机后执行，前后系统盘和 VARS 路径、摘要一致，配置转为 2D |
| restart-2d.json | 新进程身份、2D 参数、实际块设备、客体新 boot 和持久标志回读 |

后三项各自用 evidence.file、kind、sha256 指向原始结构化记录。共同字段包括 schema、simulation、target、vmIdentity、hostBootId、qpcFrequencyHz。确切格式见 `scripts/stage2-device-loss-test.ps1` 的离线夹具。现有命令需要额外记录身份与时间，不可用模拟数据补齐。观察到 4101 不能独立证明特定 VM 受影响。分析成功只表示材料符合规则，还要人工核对实际运行日志、桌面绘制及可操作性。

## 不操作测机的回归

```powershell
pwsh -NoProfile -File scripts/stage2-display-test.ps1
pwsh -NoProfile -File scripts/stage2-device-loss-test.ps1
```
