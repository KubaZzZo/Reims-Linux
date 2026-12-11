# Stage 2 完整检查与 NVIDIA 冷启动复验（2026-12-11）

全仓库检查通过。原系统盘冷启动后，NVIDIA X11 超时再次复现；临时拆分客体覆盖 GPU
共享内存 BAR 的 UC MTRR 后，三轮 180 帧完成且画面正确，恢复原布局后超时再次出现。
这是对[前一轮缓存诊断](stage2-diagnostic-2026-12-11.md)的独立冷启动及可逆对照验证，
不是永久修复、Wayland 验收或稳定 60 FPS 的结论。

## 完整检查

在 `0ca6e54` 源码上先执行 `scripts/stage1.ps1 check`，普通 `go test ./...` 连续数分钟
未推进且没有测试子进程，因此保存日志后中止该次检查。随后保留所有包和断言，显式执行：

```powershell
go test -count=1 -timeout=5m -v ./...
go vet ./...
go build ./...
git diff --check
```

以上全部通过，宿主集成通过 `REIMS_LINUX_HOST_EXE` 指向隔离补丁宿主，真实宿主的
合成运行时集成测试耗时 79.80 秒。昨晚 soak 的 healthy 采样失败本轮没有复现，未修改测试
或放宽采样阈值；不据单次通过宣称此前抖动已修复。额外执行缓存、浏览器重复采样、浏览器
服务端和摘要四套 Python 测试，共 12 项通过。

原始日志分别为 `.debug/runs/stage2-resume-full-check-20261211.log`（中止）及
`.debug/runs/stage2-resume-full-check-uncached-20261211.log`（完整通过）。
Go 1.26 工具链、GOROOT、临时目录和缓存沿用续接记录，不使用旧 Go 1.23 配置。

## 冷启动方法与实际设备

启动前确认无 QEMU/Reims 进程、无租约及准备锁，校验 QEMU、qemu-img、只读 CODE 固件
与固定 runtime.json 的 SHA256，离线读取现有 QCOW2 信息。仍使用原来的 80 GiB 系统盘、
UEFI VARS、4 vCPU、8 GiB RAM、Alpha10/QEMU 11.0.0 及 4 GiB GPU hostmem；未复制系统盘。

在 `.debug/worktrees/reims-go/cmd/reims-coldprobe` 构建仅用于本轮的隔离工具，直接调用
已打补丁的 `Broker.SpawnManagedVMProcessWithRef`。工具只启动并等待真实 QEMU 退出，
没有停止、重启或修改租约接口；日志写入本工作区独立目录。它验证了真实 Broker 的完整
启动/退出输出保留，不等同于生产 L3 插件启动路径的再次验收。生产安装未替换。

新客体 boot ID 为 `fdac84a5-4ebb-41fa-afeb-02f22bdc6d95`，与前次
`ea10ca3c-16d9-43b8-b141-76af0b2e4eb9` 不同。桌面为 KDE X11。
NVIDIA 驱动仍为 `32.0.16.2147`，Intel 为 `31.0.101.3959`；没有修改驱动或全局 GPU 偏好。
每轮 vkcube 原始输出确认实际选中的厂商/型号，未用 Intel 结果替代 NVIDIA。

探针源文件及执行脚本复制到客体新目录 `/home/stage2/reims-cold2/`。
依次执行 baseline、缓存修复包裹的 fixed、恢复后的 restored；各阶段使用新进程和新证据目录，
同一 boot ID 不变。屏幕防锁仅通过进程生命周期内的 D-Bus inhibitor，结束后释放。
首个采集脚本以普通用户读取 `/proc/mtrr` 失败，尚未运行负载或改动布局；保留其目录，
改为 `sudo -n cat` 只读采集后继续。

## 180 帧实际渲染对照

命令为 `vkcube --gpu_number <0或1> --c 180 --width 960 --height 540`。
以下时间是包裹脚本记录的墙钟耗时，包含窗口/截图采集，不转换成显示 FPS。

| 布局 | NVIDIA | Intel |
| --- | --- | --- |
| 冷启动原始 UC 布局 | 25.138 秒截止，未完成 | 2.461 秒完成 |
| 临时拆分，交错第 1 轮 | 2.410 秒完成 | 2.231 秒完成 |
| 临时拆分，交错第 2 轮 | 2.651 秒完成 | 2.116 秒完成 |
| 临时拆分，交错第 3 轮 | 2.386 秒完成 | 2.247 秒完成 |
| 恢复原始 UC 布局 | 25.013 秒截止，未完成 | 2.099 秒完成 |

仅到期的 vkcube 测试进程收到 SIGTERM，未强制终止虚拟机或桌面。
六张修复阶段截图均人工核对，显示无遮挡且正确的立方体；NVIDIA 三张截图姿态不同。
首张 NVIDIA 的窗口搜索早于窗口出现而返回空，但随后的截图明确捕获了正确画面，
保留全部动作结果，不把窗口搜索成功作为通过依据。

## 回读与 API 证据

960×540、HOST_VISIBLE|HOST_COHERENT|HOST_CACHED（flags 14）全图像逐像素验证：

| NVIDIA 回读阶段 | 样本数 | 最小 | 中位 | 最大 |
| --- | --- | --- | --- | --- |
| 原始 UC 布局 | 10 | 389.323 ms | 429.121 ms | 608.892 ms |
| 临时拆分 | 180 | 0.235 ms | 0.441 ms | 13.703 ms |
| 恢复原始布局 | 10 | 453.190 ms | 478.919 ms | 517.044 ms |

Intel 修复阶段 180 次全图回读也全部正确，中位 0.412 ms、最大 17.537 ms。
回读探针验证 Vulkan transfer/image 执行和内存读取，不替代图形管线或 WSI 验收。

两卡 X11 呈现探针均完成 180 帧，逐 API 日志保留返回值和耗时。NVIDIA 的
`vkAcquireNextImageKHR` 中位 0.0128 ms、最大 26.248 ms；`vkQueuePresentKHR`
中位 0.919 ms、最大 36.430 ms。仍存在单次 API 长尾，不能据此宣称桌面帧时间达标。
本轮没有建立新的宿主/客体时钟校准，不推导跨系统延迟；上述耗时均取同一客体单调时钟。

原始布局重新出现相同 UC 覆盖，临时排除 GPU BAR 后问题消失，恢复布局后问题回来，
进一步支持缓存属性冲突是本次 NVIDIA X11 超时的因果因素。尚未定位应在固件、QEMU
还是客体映射层进行持久修复，不把临时 MTRR 工具作为普通启动已修复的保证。

## 日志保留与收尾安全

隔离 Broker 为本轮 PID 27108 保存 stdout、stderr、launch.json、exit.json，退出码为 0。
stderr 包含实际图形初始化信息和一条 `Ignoring request for interrupt vector 0` 警告；
本次未出现 `WHPX Unexpected VP exit code 4`，单次不复现不能视为 P6 已解决。

缓存工具的 before.txt 和 restored.txt 字节完全一致，所有条目原始 count=1。
取回证据后，客体执行 sync 和正常 systemctl poweroff。最终没有 QEMU/Reims 进程，
原 driver.json SHA256 与启动前相同，lease=null、gpu=auto、SSH 2226。
离线 `qemu-img check --output=json` 返回 0、check-errors=0，info 中 dirty-flag=false、corrupt=false。

机器可读摘要和主要原始文件摘要见[本轮证据索引](evidence/stage2-cold2-20261211.json)。
完整数据保留在 `.debug/runs/diagnostic-cold2/`，包括 `reims-cold2/{baseline,fixed,restored}`、
`cache-fixed`、隔离 `host/plugins/logs/`、`cold2-summary.json` 和 `final-safe-state.json`。
本地 `.debug` 不入 Git，继续研究需要保留此工作区。

后续优先做持久修复位置定位和 Wayland 对照，再继续 P2 的宿主调度与呈现证据；
普通启动仍会遇到原缓存布局，P2 桌面长帧、P3–P6 的既有未完成项不因此轮测试改变。
