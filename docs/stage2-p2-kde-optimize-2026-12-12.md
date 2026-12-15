# Stage 2 P2 KDE Optimize 因果采集与阻塞记录

P2 根因尚未闭合，源码优化尚未实施，Stage 2 保持未通过。Optimize 补齐了前序 Profile 漏掉的长帧客体调度窗口，取得六次超过 100 ms 的浏览器间隔及同时段命令往返证据。宿主管理员 WPR 两次启动均被 Windows 返回“操作已被用户取消”，没有生成 ETL。当前证据支持继续定位跨层排队，尚不能选择资源生命周期、VirtIO 通知、Fence 退休或 WHPX 中的具体修复位置。

## 来源和隔离

工作流分支为 `kettu/reimslinux-stage-2-p2-kde-100157-ms`，本轮起点为 `47830f5b75e5f6512bb98cc0b864ba05594c2659`。测量脚本继续读取 `.debug/baseline-source`，固定在 `842b99ff85e7efe69faa2972197db7f893565516`。当前分支有前序基线交付历史，基线源码副本与该分支分别核对。适用祖先及目标路径未发现额外 AGENTS.md。启动前检查 Kettu 会话，Profile 会话空闲，其余相关会话关闭。

宿主仍为 Windows 11、i5-13500H、RTX 4050 Laptop 和 Iris Xe。沿用前序 QEMU 11.0.0、WHPX kernel irqchip、4 vCPU、8 GiB、VirtIO GPU blob/venus、hostmem 4 GiB、SDL OpenGL。客体 KDE/X11，1920×1080、60 Hz、DPR 1，六页可见性及 WebGL 像素校验通过，首张 mixed 截图经人工确认画面完整。about:support 确认 WebRender 和 Intel Iris Xe VirGL，页面显示的 Generic Renderer 保留在原始记录中。负载、动画和分辨率沿用固定基线，三对 mixed/WebGL 交错运行，每页预热 2 秒、有效采样约 20 秒。

独立目录复制前序 bin、firmware 和 VARS 副本，原系统盘使用只读 backing 和新可写 overlay。静态启动参数及启动后 QMP 块节点均核对隔离。VM 正常 poweroff，QEMU exit 0，覆盖层 `qemu-img check` 返回 `check-errors=0`。原系统盘、原 VARS 和 driver.json 前后 SHA-256 一致。用户原工作树的 `internal/driver/host_integration_test.go` 修改保留。

| 产物 | SHA-256 |
| --- | --- |
| QEMU | `a1509091be11d40f4cf0fb83aa2b6fe64c859e60ab5bf42e94b8cc9483bb7d9b` |
| VirGLRenderer DLL | `4e6a97d98ebdf3809d204dfd58ed92f982141adaf942e168559e1dc6e2fa4d59` |
| OVMF CODE | `520b0d6bbdd2d238954ca73aa720edc3878311a88d7ebd8a27f468954d2c3ba9` |
| 原系统盘 | `5e205ac35320783b795eaaed3f6c3de13be4a517ed48e416563468a2247b811c` |
| 原 VARS | `ce050f683297180cf6ce9f84df7bf6075193149d92ab157a97eed29de584a93a` |
| driver.json | `3e9227939b0eb3edd8bf9b5a26c68858473fbac0ae18eaeef88aaed4525f4476` |

运行时沿用前序实测产物。QEMU、SDL 精确源码到二进制映射和匹配 PDB 仍待建立。干净重建的联合运行时实机验收仍待完成。

## 全程采集和逐帧结果

原始目录为 `D:/unbuntu/evidence/reims-optimize-20261212-122015`。`capture.py` 保留本轮完整宿主执行逻辑和命令，客体包装器为 `profile-guest.py`。复用已有 stage2-repeat、浏览器采集、时钟、线程和 Fence 解析实现。客体 sudo 使用隔离测试客体现有权限。

```bash
sudo -n perf record -a \
  -e sched:sched_switch -e sched:sched_wakeup \
  -e drm:drm_vblank_event -e drm:drm_vblank_event_delivered \
  -e drm:drm_vblank_event_queued \
  -e virtio_gpu:virtio_gpu_cmd_queue -e virtio_gpu:virtio_gpu_cmd_response \
  -o /home/stage2/reims-optimize-20261212-122015/events.data -- sleep 260
```

录制从第一页之前启动，覆盖六页全部负载。客体事件窗口为单调时间 17.231730～277.240499 秒。perf record 报告 2,891,857 samples，最终文本解析目标事件 2,891,857 条，与 perf record 核销一致，未解析行数为零。文本未见 LOST 标记，该检查不能证明全部采集链路无损。没有并发 CPU 栈 profiler，本轮采集开销与此前 CPU profile 有差异。

| 页 | 样本数 | 平均 rAF Hz | P95 ms | P99 ms | 最大 ms | >100 ms |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 01 mixed | 1163 | 58.096 | 17.28 | 33.62 | 165.92 | 1 |
| 02 WebGL | 1165 | 58.175 | 17.32 | 33.38 | 166.82 | 2 |
| 03 WebGL | 1141 | 56.795 | 17.28 | 17.54 | 934.88 | 1 |
| 04 mixed | 1176 | 58.715 | 17.30 | 33.26 | 125.74 | 1 |
| 05 mixed | 1169 | 58.418 | 17.28 | 33.08 | 271.02 | 1 |
| 06 WebGL | 1175 | 58.674 | 17.32 | 33.34 | 83.28 | 0 |

共 6,989 个间隔，百分位沿用最近秩，平均频率为样本数除以间隔总时长。统计观测浏览器 rAF 调度，实际 KWin 合成、SDL Present、扫描输出和物理输入尚缺完整数据。934.88 ms 异常窗口保留，宿主活动、采集开销和暂停因素尚待区分。

下表在浏览器 timeOrigin/rAF 与相邻 guest-load 墙钟/单调时间对插值的估计窗口内，列出部分同 ID 命令。其对应关系是时间重叠及身份关联，具体页面依赖链仍待建立。

| 长帧 ms | 估计 guest monotonic s | 请求线程 / Fence | 客体往返 ms | 宿主 ctrl→resp ms | 差值 ms |
| --- | --- | --- | ---: | ---: | ---: |
| 165.92 | 41.429～41.595 | KWin / 8942 | 154.710 | 80.588 | 74.122 |
| 100.08 | 64.821～64.921 | Xorg / 17279 | 99.660 | 97.000 | 2.660 |
| 166.82 | 70.172～70.338 | KWin / 19428 | 175.535 | 171.094 | 4.441 |
| 934.88 | 78.166～79.101 | CanvasRenderer / 21386 | 948.185 | 944.235 | 3.950 |
| 125.74 | 119.248～119.374 | KWin / 36551 | 124.671 | 121.862 | 2.809 |
| 同一窗口 | 同上 | KWin / 36553 | 124.270 | 1.007 | 123.263 |
| 271.02 | 138.364～138.635 | Xorg / 43102 | 269.863 | 8.000 | 261.863 |
| 同一窗口 | 同上 | KWin / 43103 | 269.283 | 263.095 | 6.188 |

共配对 110,639 个客体命令，58,451 个带 Fence 请求均唯一关联宿主 ID。客体命令往返 P50/P95/P99/最大为 2.961/9.745/20.550/948.185 ms。宿主 Fence 段包含渲染器、驱动及轮询排队。差值包含提交前与返回后处理及调度。重叠请求的累计时间不能当作桌面关键路径比例。

## 调度、时钟与分析修正

客体 sched_switch 表示客体内的调度状态。其区间可能包含宿主暂停或 vCPU 未获运行的时间，不能直接解释为物理 CPU 执行时间。934.88 ms 窗口内约 78.510151～79.101217 秒没有目标事件，持续 591.066 ms。该空白的宿主成因尚待 ETW 确认。

六个窗口中关键图形线程的客体 Ready 等待大多较短。166.82 ms 窗口附近有一条 Renderer Ready 等待总长 16.513 ms，其中 9.291 ms 重叠窗口。当前调度统计只约束已观测的客体状态，宿主 WHPX 唤醒与运行等待仍待测量。

采集前后和每约 5 秒复用 stage2-clock 交换，51 组中途锚点均在同一 boot ID `9a7423f4-03b7-4d38-8746-da92129d6f11`。以 host perf counter 与 guest monotonic 的交换区间计算，锚点半宽最大 0.559 ms。offset 对 guest monotonic 的全局线性斜率为 34.218 ppm，最大锚点残差 6.860 ms。残差及交换区间约束实际锚点，中间非线性漂移、浏览器 timeOrigin 映射和 host UTC 日志到 QPC 的完整误差上界仍未知。

临时 `analyze-windows.py` 首版按冒号拆分整行，线程名包含冒号导致事件漏计，产出的 v1 分析保留用于失败记录。后续 v2/v3 按 CPU 分隔符解析，又发现线程名 `[pango] fontcon` 含方括号以及未知 PID 为 `-1` 的格式。最终 `analyze-windows-v5.py` 使用完整字段正则并接受有符号 PID，完成全部事件核销。报告采用 v5，旧版本全部保留。

原始 perf script 含 2,448 条与同 CPU 上一条事件完全相同的记录，CPU0/CPU3/CPU2 分别为 117/2328/3 条，来源尚未解释。原始 Fence 解析报告三条 guest 配对异常，均在约 37.164 秒的重复记录附近，另有一个采集边界宿主 response 缺 ctrl。所有异常原样保留。v5 敏感性分析只排除每 CPU 连续完全相同的事件，六个窗口统计与 v3 完全一致，完整命令与唯一 Fence 数量一致，guest 配对异常归零。去重后的 DRM delivered 计数由 21,605 降为 19,171，因此该事件计数的解释仍需保守。

## 源码候选和阻塞

已复核前序 QEMU、VirGLRenderer 快照及调用路径。现有实现包含 WHPX 5 ms exit-loop 截止、1 ms 虚拟时钟 Fence poll、异步 Fence BH 回调和同步非阻塞 Fence 检查。资源释放路径的 VirtIO 通知为前序 CPU 热点，仍缺该热点触发本轮长帧的直接证据。当前长帧同时出现显著段内及段外延迟，资源复用、kick 合并、Fence 回调和 SDL/驱动等待均有待进一步定位。

用户在本步骤明确授权管理员 WPR 录制和停止，首次 UAC 返回取消后又授权一次重试。两次 `Start-Process powershell.exe -Verb RunAs -WindowStyle Hidden` 均返回 Windows“操作已被用户取消”。WPR 启动脚本没有运行，未生成 ETL。失败目录为 `D:/unbuntu/evidence/reims-etw-20261212-130052`，保存授权范围对应的脚本和两次失败记录。

已只读核对 GeneralProfile 含 CSwitch、ReadyThread、DPC、Interrupt 和采样栈，GPU 含 DxgKrnl、DXGI、Direct3D11。Hyper-V-Hypervisor provider 可枚举，其对 WHPX exit/wake 的覆盖仍待确认。WPA、xperf、wpaexporter 未在 PATH 或已查常见安装位置找到。WPT 安装仍需覆盖具体目标的授权。

后续采集可使用已保留的 `capture-etw.ps1`，其中录制有 12 分钟上限及 stop.request 正常停止机制。需用户成功完成 UAC，在新证据目录执行 WPR start、完整负载和 WPR stop。接着核对宿主 Ready/Running/Waiting、DPC/ISR、QEMU 主线程锁等待、SDL Present/GPU 队列，并建立与同 ID Fence 及客体时钟的关联。精确源码和符号来源核对完成后，再选择有证据支持的最小源码修复并进行相同负载多轮 A/B。

## 验证和交接边界

现有 stage2-fences 六项、stage2-clock 五项、stage2-summary 两项、stage2-repeat 两项，共 15 项通过，日志为 `parser-checks.json`。覆盖层及原件摘要核对通过。

当前长路径工作树执行 stage1 check 时，scripts 的 AF_UNIX 测试夹具超出 107 字节上限。导出本轮起点 HEAD 的源码到 `D:/reims-opt-check-20261212` 后，首次仍继承原长 TEMP，两个 driver 测试因 QMP 100 字节上限失败。将该检查进程的 TEMP/TMP 指向短路径后，原有完整 `go test -count=1 -timeout=5m ./...`、`go vet ./...`、`go build ./...` 通过，使用已有 Go 1.26.0。三份检查日志均保留。真实宿主 CLI 集成因未提供对应宿主可执行文件仍有跳过边界，不能据此宣称该项通过。

独立 Codex 会话 `554bae6e-dea6-45c7-84b8-ac9dfdadd17e` 复核最终 v5，确认全部事件核销、去重敏感性和六个长帧记录。审查结论为当前证据不足以支持资源生命周期、kick 合并、Fence 或 WHPX 的具体源码修复，Stage 2 继续未通过。唯一 Fence 配对只证明身份关联，长帧与命令活动的时间相关性仍需依赖链证据。审查保留中间时钟漂移、浏览器映射误差、重复事件来源、宿主 ETW 缺失和源码/二进制/PDB 映射未完成等限制。首次 Claude Code 审查因服务端 403 拒绝 `/v1/messages` 调度失败，已改用独立 Codex 会话完成审查。

结束检查未发现 QEMU、WPR、WPA 或 UAC 进程，WPR 未录制。固定基线源码副本存在本轮导入生成的 `scripts/__pycache__/`，已保留。主采集目录最终 `evidence-sha256-v2.json` 清单覆盖 325 文件、1,880,979,153 字节，SHA-256 为 `e6e15d0232893fd280793fa3f116e4ce3e576bc982c9e6ec2bbb0f9d183ab0f8`，首版清单同时保留，十份关键原件摘要再次核验一致。UAC 失败目录清单覆盖三文件，SHA-256 为 `9811b0d6aa6b73523f74fe4555dcabe5e30916e1b6e75a8eae04577e5b7e3d2f`。

本次源码修复、修复前后 A/B、干净联合运行时实机、NVIDIA H.264/HEVC、Venus/VirGL、GNOME/KDE/XFCE 全矩阵、动态分辨率、高 DPI、物理输入、GPU 故障恢复和长时稳定性仍待完成。Stage 2 验收继续未通过，Stage 3 尚未启动。
