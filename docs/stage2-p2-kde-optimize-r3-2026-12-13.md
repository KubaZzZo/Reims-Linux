# Stage 2 P2 KDE Optimize 第三轮实验记录

Stage 2 保持未通过。独立 blit sync 回收线程候选已完成源码实现、构建、局部生命周期检查和同配置五轮对照。候选在本次对照中增加了超过 100 ms 的浏览器间隔和宿主 Fence 长尾，当前性能修复仍缺交付依据。本轮提交失败实验的可读差异、输入摘要、报告和原始证据索引。

## 来源与实验依据

当前分支为 `kettu/reimslinux-stage-2-p2-kde-100157-ms`，本轮起点为 `3fa06bb9c35f54a3b2cf06c87d7c85fce95b2d81`。测量负载继续读取固定来源 `842b99ff85e7efe69faa2972197db7f893565516` 的 `.debug/baseline-source` 副本。目标工作树及祖先路径检查未发现额外 AGENTS.md。用户主工作区已有修改和嵌套工作树继续保留。

前序 Profile 第三轮文档为 `art_01M9N93X185QH25VNCBT54X9TR`。其同运行 QPC/ETW 关联到 16,300 个 blit `glDeleteSync` 区间，每个区间均有一次主线程发起的 Intel 入口线程创建。35 次超过 20 ms 的删除累计 1161.6362 ms，严格 Waiting 为 1140.4463 ms，约 98.18%。三个窗口中 14 次长调用有 klif/klflt 恢复栈和 avp.exe ReadyThread 记录。九个超过 100 ms 的 QEMU Present 间隔中，删除重叠约 68.3%。这些结果支持试验把删除移出主线程，候选的整体收益仍须实测。

原始证据目录为 `D:/unbuntu/evidence/reims-optimize-r3-20261212-221443`。前序 ETW 保存在 `D:/unbuntu/evidence/reims-profile-r3-20261212-181529`。本轮的正式五轮候选运行尚缺同运行 ETW，因此新增长帧的宿主等待原因仍未闭合。

## 候选实现与构建

Windows 独立 `vrend-blit-gc` worker 使用共享 GL context 和固定 64 项队列，复用现有 C11 线程和 context callback。producer 创建 Fence 后 flush，consumer WaitSync 后移交删除所有权。worker 启动时验证共享 sync，队列满或 worker 不可用时同步回退。第三版在删除成功后出队，并保留失败后的对象所有权供 stop 重试。reset/cleanup 准备阶段尝试先 stop/join worker，再销毁共享组。驱动内部正在执行的删除缺少安全取消机制，stop/join 仍可能长等。

源码复制自现有 `sandperch/.debug/worktrees/virgl-combined/src`，在证据目录独立构建。已有 manifest 标注 VirGL 基点 `e80354b8f5a0dedc62374b905a181874682659cc`，combined 目录缺独立 Git 元数据，完整原始源树到原 DLL 的可重现映射仍待补齐。第三版正式源码快照与补充计时快照分别保存，补充计时版本未混入正式五轮 DLL。

沿用 WSL Ubuntu 的 Meson 1.10.1、LLVM/MinGW clang 23.1.7、lld 23.1.7、epoxy 1.5.10 和既有 Vulkan headers。构建启用 Venus、video、vulkan-dload 和 EGL platform，沿用 `tests=false`，另外执行抽取 worker 的针对性测试。构建脚本、cross file 引用、编译参数、build.ninja、生成配置、依赖及运行时逐文件摘要纳入证据清单。工具与依赖复用既有安装，其完整上游获取来源仍有缺口。

| 运行 | DLL SHA-256 |
| --- | --- |
| baseline-five 原 DLL | `4e6a97d98ebdf3809d204dfd58ed92f982141adaf942e168559e1dc6e2fa4d59` |
| worker-v1-run 诊断 DLL | `3958f345980790bb349fa7f44d85565baf1384919531e7f414b9cb09da0a2201` |
| candidate-five 第三版正式 DLL | `950e2489fc71e26bf5e7d00c24fbc29a5e11fa2e5f8f3a6abf505c43e8aab0c0` |
| worker-v3-timing-run 计时 DLL | `1e62f4816b45e29d9f632a5a44c38b52ee4736c079811ba92bf9069575a8a5a4` |

四轮运行各有 123 个运行时文件，实验差异集中于 VirGL DLL，其余 122 个文件一致。QEMU 摘要为 `a1509091be11d40f4cf0fb83aa2b6fe64c859e60ab5bf42e94b8cc9483bb7d9b`。

## 五轮对照

baseline-five 和 candidate-five 使用同一 capture-five.py，各执行 mixed/WebGL 五轮。沿用同来源系统盘、4 vCPU、8 GiB、WHPX、SDL OpenGL、VirtIO GPU、KDE/X11、1920×1080、60 Hz、DPR 1 和既有动画与负载。每页预热约 2 秒，有效采样约 20 秒，采样期间无编译。参数经递归归一化运行目录后相同。执行顺序为先 baseline 后 candidate，未随机化，宿主随时间变化仍是解释边界。

表中 Hz、P95、P99 为各页统计的五轮中位数，样本数和长帧数为各轮合计，最大值取全部页面最大。rAF Hz 观察浏览器调度，实际扫描输出尚待测量。

| 指标 | baseline | candidate |
| --- | ---: | ---: |
| mixed 样本数 | 5932 | 5881 |
| mixed 中位 rAF Hz | 59.302 | 59.202 |
| mixed 中位 P95 / P99 ms | 17.26 / 17.50 | 17.32 / 17.52 |
| mixed 超过 100 ms 数量 | 1 | 5 |
| mixed 最大 ms | 128.86 | 317.38 |
| WebGL 样本数 | 5952 | 5829 |
| WebGL 中位 rAF Hz | 59.678 | 58.467 |
| WebGL 中位 P95 / P99 ms | 17.26 / 17.50 | 17.30 / 32.80 |
| WebGL 超过 100 ms 数量 | 1 | 3 |
| WebGL 最大 ms | 116.88 | 657.66 |

宿主 Fence 段同样退化。baseline 的 99,479 个样本 P50/P95/P99/最大为 2.020/7.654/13.126/129.780 ms，6 个超过 100 ms。candidate 的 97,961 个样本对应 5.000/10.899/16.000/655.072 ms，24 个超过 100 ms。该段包含命令处理、renderer 和轮询等待，纯 GPU 执行时间尚未分离。

逐页结果和统计见 `five-round-comparison-v1.json`，宿主数据见 `host-fence-clock-comparison.json`，运行参数核对见 `normalized-launch-comparison-v2.json`。初版参数归一化未递归处理嵌套 JSON 的失败结果继续保留。四次运行页面均通过可见性和像素检查。

## 局部计时与时钟限制

第三版补充计时记录 10,888 次主线程调用，全部成功 enqueue，GL 错误为 0，fallback 为 0。Fence、flush、make_current、WaitSync、glGetError 和 queue 各段最大值分别为 740.7、975.4、1470.2、71.5、49.3 和 1316.3 µs。worker Delete P50/P95/P99/最大为 642.5/994.5/2248.8/1331890.5 µs，5 次超过 20 ms，GL 错误为 0。

此结果支持删除成本发生线程迁移。该两页最大间隔为 66.78/56.42 ms，样本没有复现正式候选五轮的 657.66 ms 停顿，完整端到端解释仍缺证据。零 fallback 仅适用于该诊断样本。真实 GL 压力测试每代约 92～96 次 fallback，队列满时仍会走同步删除。

baseline 和 candidate 各保留 54 组时钟交换。最短交换锚点最大半宽分别为 1.5147 和 1.02205 ms，host−guest monotonic 偏移范围分别为 120.048 和 65.660 ms，guest wall−monotonic 范围分别为 631.098 和 1127.640 ms。固定 offset 无法支撑本轮关联，连续浏览器时钟映射误差仍无严格界。客体 Mesa、KWin、VirtIO Fence、宿主 SDL Present 与扫描输出的同帧关系仍待补齐。

## 检查与独立审查

现有 stage2-fences、clock、summary、repeat 共 15 项测试通过。Go 1.26.0 对本轮起点源码快照执行完整 test、vet、build 均返回 0。使用独立短路径 `D:/reims-opt-r3-check-20261212` 和短 TEMP 避开 AF_UNIX 路径长度限制。真实宿主 `TestHostRegistrationAndCreate` 因缺 host executable 跳过，检查日志保留该边界。

抽取实际 worker 代码的队列测试覆盖 0/1/64/65 项、四类启动失败、worker 删除失败、20 代 worker 重建，以及 cleanup 绑定或删除失败后保留所有权并重试。真实 Intel OpenGL 4.6 WGL 共享 context 测试通过 20 代 worker start/stop，每代 256 个 sync，并检查非共享 context 拒绝。这些测试未调用完整 `virgl_renderer_reset/cleanup` 或 QEMU reset，完整设备生命周期仍待验证。

独立审查会话 `60d67e44-d828-4651-b604-cda4f70dd7fa` 核对源码和证据，确认当前五轮数据不支持交付候选。审查还指出启动验证失败后忽略 stop 失败、reset 准备忽略 context 切换失败、fini 部分关闭状态、ready 握手缺超时、blit 错误分支临时 texture view 回收遗漏、callback assert 对错误传播的限制，以及失败清理尚缺删除结果验证。这些限制随失败候选归档，后续若继续使用该候选，须逐项修复并验证。

## 隔离、原件与失败记录

四次运行均使用独立运行时、新 qcow2 overlay 和 VARS 副本。原系统盘作为只读 backing，启动参数及 QMP block nodes 双重核对隔离。四次正常关机，exit 0，overlay check 均为 0，原件前后摘要一致。

| 原件 | SHA-256 |
| --- | --- |
| 系统盘 | `5e205ac35320783b795eaaed3f6c3de13be4a517ed48e416563468a2247b811c` |
| VARS | `ce050f683297180cf6ce9f84df7bf6075193149d92ab157a97eed29de584a93a` |
| driver.json | `3e9227939b0eb3edd8bf9b5a26c68858473fbac0ae18eaeef88aaed4525f4476` |

失败记录保留 GBK 解码错误、timespec_get 配置宏冲突、非共享 mock 同时影响创建者导致的假失败，以及补丁首次校验继承 autocrlf 导致的字节摘要差异。显式禁用 autocrlf 后，可读补丁 check/apply 成功，五文件归一化摘要一致。原始字节补丁及源码快照继续保存在证据目录。

## 剩余瓶颈与后续步骤

已实证否定当前独立 worker 方案能在此配置改善长帧的假设。原实现主线程删除的过滤等待已有同运行证据，候选新增长帧是否转移到驱动共享锁、GPU 排队、worker/主线程竞争或同步回退仍是待检验假设。

下一次采集应将候选 worker QPC、线程 ID、删除时长、队列深度及 fallback 原因与 QEMU 主线程 Ready/Running/Waiting、Intel 驱动线程、GPU queue 和 SDL Present 同运行记录，逐帧核对超过 100 ms 的窗口。管理员 ETW 采集需复核前序授权目标和实际提升动作。改变 GPU 驱动、安全软件或新增宿主配置需覆盖具体目标的授权。物理输入和故障注入的实际操作仍待用户参与。

性能源码修复、干净重建的联合运行时、NVIDIA H.264/HEVC、Venus Vulkan/VirGL OpenGL、GNOME/KDE/XFCE 1080p 性能、动态分辨率、高 DPI、物理输入、GPU 故障恢复和长时间稳定性验收仍待完成。Stage 2 保持未通过，Stage 3 尚未启动。
