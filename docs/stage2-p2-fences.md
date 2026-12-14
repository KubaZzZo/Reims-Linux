# P2 宿主 Fence 与长帧复核

## 第三轮 ReadyAB 的队列与提交边界

**保持 XRGB 默认关闭。** 五轮交错插桩对照中，A 有 9/10,624 个 ≥100 ms rAF 间隔，B 有 10/11,669 个，全部集中在 B2。B 的 GL 回退和跨上下文同步删除均为零。两臂的长帧均出自未通过 1,000 ppm 校时的启动，不能据此调整轮询、同步对象回收或唤醒策略。

### 两组同启动对照

选取 `ReadyAB-03-round2-B` 的两处慢提交记录，各取其后第一条上下文和字节数均相同的提交作对照。两组各自左右紧邻的 ctrl 类型也相同。提交内容没有留存，相同字节数不能证明指令相同。日志行号从 1 开始。

按左右 ctrl 的实测 Fence ID 查找探针事件 20，取左侧创建返回至右侧创建开始的半开区间。四段均为 PID 40424、TID 5804、10 MHz QPC。区间内所有探针调用取并集，避免重复计算嵌套调用。`ctx_submit` 只在 QEMU 日志中出现一次时点，表内另列它到下条 ctrl 的 UTC 差。两种区间的端点不同。

| 提交行 | ctx / 字节 | 左右 Fence ID（十进制） | 提交记录至 ctrl ms | 创建之间 QPC ms | 探针未覆盖 ms |
| ---: | --- | --- | ---: | ---: | ---: |
| 23694 | 0xa / 8916 | 8031 → 8032 | 120.507 | 121.4873 | 121.2674 |
| 23722 | 0xa / 8916 | 8040 → 8041 | 2.114 | 3.1184 | 2.5082 |
| 44806 | 0x7 / 4104 | 15083 → 15084 | 87.441 | 88.0920 | 87.9461 |
| 44829 | 0x7 / 4104 | 15091 → 15092 | 0.000 | 0.4851 | 0.4851 |

第一组慢段中，探针序号 112912 的轮询结束到 112914 的首个 blit 开始相隔 120.2485 ms。两次 blit 总计 0.2178 ms，对照为 0.6033 ms。第二组慢段只记录到 0.1459 ms 轮询，其中 `glClientWaitSync` 为 0.0019 ms。对照的两行 UTC 同值，仍可在 QPC 中看到间隔。现有数据没有 `virgl_renderer_submit_cmd` 返回时间、逐条 `decode_table[cmd]` 计时或区间内线程 CPU 时间。未覆盖时间不能直接计为提交执行、驱动等待或调度延迟。

### 隔离复测的事件清单

[`configs/stage2-p2-queue.events`](../configs/stage2-p2-queue.events) 供短时诊断手动启用，保留原有七个 GPU 事件，增加 `virtio_queue_notify`、`virtqueue_pop`、`virtio_gpu_cmd_suspended`、`virtqueue_fill`、`virtqueue_flush` 和 `virtio_notify`。独立 QEMU 可用 `-trace events=configs/stage2-p2-queue.events`，另用 `-D` 指向该次启动的全新日志。原采集器审核了启动参数，未自动加载这份清单。沿用 QMP 时可在原采集点逐个核对清单中的事件名及启用状态，保留实际启用时间。禁止把加开全设备追踪的结果混入无探针验收。

队列事件覆盖网卡、块设备等所有 virtio 设备。先独立确认本次启动的 GPU 控制队列，再按 `vq` 区分队列，按同队列 `elem` 的单次 pop 到 fill 匹配描述符，保留批量 flush 与地址重复使用情况。没有唯一关联时将设备、命令或 Fence 归属留空。宿主通知不能代替客体入队，资源刷新与 GL `glFlush` 分开记录。仅凭相邻日志不能将通知、描述符、提交和 Fence 绑定为一条命令。

用同 SHA 的独立 QEMU 副本执行 `-machine none -nodefaults -no-user-config -S -display none -nic none -monitor none -serial none -qmp stdio` 预检。`query-block` 为空，`trace-event-get-state` 查询 `virt*` 时，未加载清单启用 0 项，LF 和 CRLF 清单均启用指定的 13 项。首轮连续输入发生 QMP JSON 解析错误，保留原输出，分开发送带 ID 的请求后正常退出。仅验证开关，未启动客体，未测事件开销或性能收益。

### 复算与限制

归档根目录为 `D:/P2ProfileR3-1214`。`measure/.debug/ReadyAB` 十次启动按 `scripts/stage2-p2-gaps.py` 默认口径复算，共 187,682 对 ctrl/resp，452 段 ≥50 ms，其中 249 段 ≥100 ms（224 段零在途、25 段有在途）。这些计数含页面外时段。48 段需要宿主时间外推，剔除后剩 404 段 ≥50 ms。仅 06、07、08、09 通过客体单调时钟与 QPC 校验。

同一归档下的 `join/tracejoin.py` 可用 `--launch` 指向 `ReadyAB-03-round2-B` 目录，以 `--windows` 读取[四段 QPC 窗口](stage2-p2-ready03-windows.json)，`--schema` 选 `probe/locked4086/schema.txt`。为保护归档，在新目录复制 `join` 的四个模块（tracejoin、clockmap、fenceaudit、probe），将 `--out` 设为副本下的新目录。`--evidence` 使用 `stage2-p2-gaps.py --threshold-ms 33.333` 对该次启动单独产生的 JSON，以匹配关联工具固定阈值。86 段的行号、时长和在途 ID 均一致。取 `windows.jsonl` 中 `source=specified_qpc` 的四条，避免混入工具自动列出的空档。

| 输入 | SHA-256 |
| --- | --- |
| QEMU | `a1509091be11d40f4cf0fb83aa2b6fe64c859e60ab5bf42e94b8cc9483bb7d9b` |
| locked4086 / probe.patch | `ee476848e84af11366f8a316d8437a939c60abedd31307b0b4655deda043f902` |
| vrend_renderer.c | `436e61ccb624371b06b9a78afa473ff409b3e685a21bb82a43a0b757d06b42ea` |
| reims_p2_trace.h | `2ffd40258a3b2ebd17c5709b23cec9c3f03e0684d21c358d4ac09fa71c972c72` |
| libvirglrenderer-1.dll | `4086ac508317918171f3f63ed32e50662615f65e02ebc713cc64c15afe335d34` |
| ReadyAB-03 / qemu-trace.log | `36767090e4cef87ca4becfc931dac415bb9b7272440e2993d6653825b79a6bc7` |
| ReadyAB-03 / virgl.bin | `77295c31f2a95b348903695fb54a15dcda90d56d52f8ec977d034ea40834865b` |

保留 TimingAB 构建不符、FrozenAB 与 TraceAB 的 WHPX 异常、LateAB 超时与缺输入、ReadyAB 七次启动期模块枚举不全及 v2 审计失败。v3 事后核对未补齐启动瞬间证据。KWin 仅有测量前后状态，普通权限 ETW 预检返回 `0x80070005`，缺同轮 Present、合成完成帧和实物指标。当前未生成无探针修复构建，仍需在定位可复现的阻塞后单独完成至少五轮同负载交错 A/B。

## 第二轮 RefAB 的相邻事件空档

Profile 第二轮重新采集了五轮完整的 AB、BA、AB、BA、AB。以下是对这批数据的离线复算。早批失败与补跑单列在后文。两批共用下表中的修订 DLL，XRGB 继续默认关闭。

只统计同一 Fence 的 ctrl 到 resp 会遗漏上一条响应与下一条请求之间的停顿。`scripts/stage2-p2-gaps.py` 按日志顺序扫描每次启动，处理完左端事件后记录尚未收到响应的 ID，用相邻两条事件的宿主 UTC 微秒差计时。默认列出 ≥50 ms 的空档，以便检查低于长帧阈值的局部停顿。独立汇总始终使用 ≥100 ms。以下结果包含启动、页面切换及关机期间的记录，不能当作丢帧或线程等待时间。

| 组别 | 已观察到的在途 ID | ≥100 ms 空档数 | 空档合计 ms |
| --- | --- | ---: | ---: |
| A | 无 | 103 | 50,668.005 |
| B | 无 | 112 | 52,785.218 |
| A | 至少一个 | 10 | 2,300.526 |
| B | 至少一个 | 14 | 3,925.761 |

10 份日志共 338,470 条事件。B3 第 24514–24515 行、35738–35739 行分别相隔 76.953 和 157.745 ms，两段开始时均无已知在途 ID。B4 第 13392–13393 行相隔 491.810 ms，仍有 0x1a2e 与 0x1a2f 在途。前者需查命令进入前的活动，后者需区分提交、刷新和轮询。A4 和 B4 校时不满足 1,000 ppm 假设，不将 B4 空档配给具体浏览器帧。

独立复算 20 页 rAF，A 有 7/9,997 个 ≥100 ms 间隔，共 907.06 ms，B 有 12/11,328 个，共 2,406.02 ms。全部页面 P99 均超过 33.33 ms。该批仍缺同轮 ETW Present、KWin 完成帧及实物指标，不能确认修改轮询或同步的收益。

### 离线复算

在项目根目录运行以下命令。输出路径须为新文件。

```powershell
$boots = (Get-ChildItem 'D:/P2ProfileR2-1214/reference/.debug/RefAB' -Directory | Sort-Object Name).FullName
python -B scripts/stage2-p2-gaps.py @boots --output .debug/refab-gaps.json
python -B scripts/stage2-p2-gaps-test.py
```

退出码 1 表示存在无效记录，JSON 仍保留这些启动。先检查每个启动的 `classificationReliable` 和 `issues`。有孤立响应的早批 B2 不能可靠分类。早批 B5 即使进程退出码为零也会因 `failure.txt` 标为失败。退出码 2 表示参数或输出错误。工具不对齐浏览器帧，缺少退出记录时启动状态为 `unknown`。

## 早批 xrgbAB 与独立补跑

2026-12-14，KDE X11 1920×1080 @ 60 Hz。保持 XRGB 默认关闭。当前分支没有引入候选 DLL 或改变 VirGL 同步顺序。这里记录隔离实验归档的离线复算，新增实机轮次为零。

## 复核对象

在 `D:/reims-p2-1214/.debug/runs` 下分别保留 `xrgbAB` 的 10 次计划启动和 `xrgbRetry` 的第 10 次补跑。原计划第 5 轮 B 在 SSH 就绪前发生 WHPX Unexpected VP exit code 4，跟踪文件为空。补跑没有使原计划完整。

| 核对对象 | SHA-256 |
| --- | --- |
| 上游 e80354b8 的 vrend_renderer.c | `a2840a1c6140eb77fd81c3a1ba53f12daba1edb2877175d2ff952437c472a3e6` |
| xrgb-blit.patch | `82e8e4cc4f36a99000ecabd431406c2b9c73bdb3ad7a7e4103f9569e0424d549` |
| gl-fixed/source 中的修订 renderer | `dd8b8968170d12efbc7e27c137302e72b9f61bdf97247a8144a928e8f30995b8` |
| A、B 共用的修订 DLL | `1afb386f4a287128899e32f14c3f36da449d9abf285707ed1c0ad887bf33fde3` |

11 份隔离 DLL 与 arm 记录均匹配。10 次有页面的启动另核对了加载路径。两组 arm.json 的 xrgb_switch 均为 true，表示按开关比较。实际 launch.json 仅 B 设 REIMS_XRGB_BLIT。每次成功的 B 只记录首次命中，无法得出命中次数或覆盖率。

## 快慢启动对比

每份非空跟踪按日志顺序分别取连续两次 ctrl、连续两次 resp 的时间差，包含同时刻的零间隔。表中为每次启动各自排序后第 ceil(0.99 × n) 项，单位 ms。最后一列按同一 ID 从 ctrl 到 resp 计时。全程统计含启动和页面切换，不能当作稳态帧时间。

| 运行 | ctrl 间隔 P99 | resp 间隔 P99 | ctrl 到 resp P99 |
| --- | ---: | ---: | ---: |
| A 五次的范围 | 12.001–15.001 | 13.113–16.001 | 11.017–15.968 |
| B1 | 14.783 | 14.012 | 7.028 |
| B2 | 65.996 | 62.176 | 74.976 |
| B3 | 37.867 | 38.898 | 46.840 |
| B4 | 15.004 | 14.998 | 9.015 |
| B5 原次 | 无数据 | 无数据 | 无数据 |
| B5 补跑 | 14.006 | 14.005 | 8.936 |

B2、B3 两侧的事件间隔都变长。下一次需同时测量命令进入、提交和轮询，单独量响应会漏掉 ctrl 本身的空档。

## 两处最长的宿主 Fence 区间

按同一次启动的 ID 配对 ctrl 和 resp。第 2 轮 B 的 11 条 ≥100 ms 记录逐条相加为 3,934.233 ms，合并重叠后只覆盖 6 段、1,893.505 ms。重复计时达 2,040.728 ms。第 1、4 轮 B 同口径分别为 0 和 2 条。第 3 轮 B 仅有 1 条，无法据此解释该轮全部浏览器退化。

| B 轮次 | qemu-trace.log 行号 | Fence | 经过时间 | 中间没有 ctrl 或 resp 的最长空档 |
| --- | --- | --- | ---: | ---: |
| 2 | 1562–1569 | 0x8ea 与 0x8eb 同时响应 | 941.298 和 936.652 ms | 931.633 ms |
| 3 | 12062–12065 | 0x1799 | 526.292 ms | 524.782 ms |

只做粗粒度定位。假设相邻交换之间宿主 UTC 没有未观测的跳变，检查日志区间是否完全落在前次交换结束和后次交换开始之间。以同一 boot ID 的前次 host_counter_after_tick、后次 host_counter_before_tick 及两次客体 monotonic_ns 给出范围，不插值到单帧。以下均采用 clock-periodic 文件的第一个样本，宿主 QPC 为 10 MHz。两组校时均只报告客体墙钟跳变。

| B 轮次 | 交换编号 | QPC 范围（ticks） | 客体单调时钟范围（秒） | guest-load.jsonl 观测范围（秒） |
| --- | --- | --- | --- | --- |
| 2 | 001、002 | 2413170644117–2413230315416 | 43.072234–49.043064 | mixed 34.324–77.527 |
| 3 | 005、006 | 2418839846358–2418904325571 | 53.439501–59.889888 | WebGL 50.873–81.027 |

guest-load 采样早于浏览器导航，持续至截图和支持信息采集结束，包含首个页面的冷启动。第 3 轮 B 的 16 个 ≥100 ms rAF 间隔全部在 mixed，该页的采样在客体 50.479 秒前已结束。唯一的长 Fence 位于后续 WebGL 观测范围，该页 rAF 最长 99.86 ms。两者不在同一页。无事件空档只表示这两类日志缺少记录，无法区分未提交、线程阻塞、驱动等待或轮询不及时。

### 第 2 轮 B 的复算明细

下表按开始时间合并重叠区间。时间来自 xrgbAB-03-round2-B/qemu-trace.log，日期均为 2026-12-14 UTC。另有 3 条找不到 ctrl 的响应，未给它们推算耗时。

| Fence ID（十六进制） | 首次 ctrl | 最后 resp | 合并后 ms |
| --- | --- | --- | ---: |
| 6cc | 01:36:31.724528 | 01:36:31.908318 | 183.790 |
| 6d5、6d6、6d7 | 01:36:32.003069 | 01:36:32.159290 | 156.221 |
| 8ea、8eb | 01:36:44.024960 | 01:36:44.966258 | 941.298 |
| 150f | 01:37:18.572946 | 01:37:18.678031 | 105.085 |
| 1533、1534、1535 | 01:37:18.878827 | 01:37:19.283562 | 404.735 |
| 19c5 | 01:37:28.028983 | 01:37:28.131359 | 102.376 |

## 复测限制

20 页逐帧 rAF 含补跑，A 为 6/11,656，B 为 70/9,219 个 ≥100 ms 间隔。B 有 14 个恰好 100 ms，其中第 2 轮 mixed、WebGL 分别为 11 和 2 个，第 3 轮 mixed 为 1 个。按原始间隔计数，沿用旧摘要的严格大于会漏算。第 2 轮 B mixed 缺页面输入，第 3 轮 B mixed 缺浏览器支持信息。其余 19 份支持信息均记录 WebRender 与 VirGL。第 4 轮 A 和补跑 B 不满足 1,000 ppm 漂移假设。

历史 R3 的三个 ETW 窗口内，九个长 Present 间隔共 1,158.103 ms，其中 glDeleteSync 重叠 791.022 ms。该次启动的 QPC 频率为 10 MHz，ETW 原点为 1105181744937 ticks。该映射仅适用于 R3。候选缺同轮 ETW、KWin 完成帧和实物测量，禁止将历史等待时长、Fence 条数或 XTEST 事件换算成候选显示帧。

下一次由独占采集方在隔离副本上分开记录每次 blit 命中及回退、上下文切换的四段同步、创建 Fence 时的 glFlush、轮询时的 force_ctx_0 与 do_wait。用同启动的 QPC、线程、上下文及 Fence ID 核对等待是否转移。保留原失败，重新取得至少五轮完整等负载交错 A/B 并独立报告 rAF、KWin、Present 和实物结果。
