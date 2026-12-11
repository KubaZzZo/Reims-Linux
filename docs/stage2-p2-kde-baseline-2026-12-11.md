# Stage 2 P2 KDE 长帧基线（2026-12-11）

## 目标与指标

操作是在 KDE Plasma/X11 中以 1920×1080、60 Hz 运行一个可见的浏览器 Canvas2D/WebGL 交互负载。负载每帧更新 WebGL 三角形，mixed 模式额外绘制 250 个动画圆点。Firefox 的 `requestAnimationFrame`（rAF）回调间隔作为可重复的代理指标，逐帧记录并计算 P50/P95/P99、最大间隔和超过 100 ms 的次数。

Stage 2 目标为 1080p 60 Hz，轻量交互平均 FPS 接近 60，P95 ≤20 ms、P99 ≤33.33 ms，持续交互不频繁出现超过 100 ms 的间隔。本次 rAF 数据只测浏览器帧调度，不能单独证明 KWin 合成、SDL Present、物理刷新或输入到光子的延迟达到这些目标。

## 本轮结果

在同一 guest session 中交错运行五次 mixed 和五次 WebGL。每页预热 2 秒后采样约 20 秒。页面均处于可见状态，分辨率为 1920×1080、DPR 1，WebGL 像素校验全部通过。

| 轮次 | mixed rAF Hz | mixed P95 / P99 / 最大间隔（ms） | mixed >100 ms | WebGL rAF Hz | WebGL P95 / P99 / 最大间隔（ms） | WebGL >100 ms |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 59.24 | 17.26 / 17.52 / 87.52 | 0 | 58.49 | 17.28 / 32.82 / 133.28 | 2 |
| 2 | 58.20 | 17.34 / 33.44 / 116.20 | 1 | 59.06 | 17.28 / 17.52 / 116.90 | 1 |
| 3 | 59.65 | 17.26 / 17.50 / 34.20 | 0 | 58.65 | 17.30 / 33.32 / 87.62 | 0 |
| 4 | 59.60 | 17.28 / 17.48 / 50.22 | 0 | 58.80 | 17.30 / 17.50 / 250.72 | 1 |
| 5 | 59.49 | 17.26 / 17.44 / 49.84 | 0 | 59.53 | 17.28 / 17.44 / 63.82 | 0 |
| 轮次中位数 | 59.49 | 17.26 / 17.50 / 50.22 | 0 | 58.80 | 17.28 / 17.52 / 116.90 | 1 |
| 轮次最小–最大 | 58.20–59.65 | 17.26–17.34 / 17.44–33.44 / 34.20–116.20 | 0–1 | 58.49–59.53 | 17.28–17.30 / 17.44–33.32 / 63.82–250.72 | 0–2 |

执行顺序为 mixed/WebGL、WebGL/mixed、mixed/WebGL、WebGL/mixed、mixed/WebGL。表中轮次按每种负载各自出现的先后序号排列。

mixed 共 5,928 个帧间隔，出现 1 次超过 100 ms；WebGL 共 5,896 个间隔，出现 4 次。中位数附近的 P95 约为 17.3 ms，最大间隔在两类负载中都跨过 100 ms，WebGL 峰值为 250.72 ms。样本说明长帧尾部仍存在，尚不能据此判断其宿主或客体成因。

## 测量环境与复现

- 固定源码基线为 `842b99ff85e7efe69faa2972197db7f893565516`。当前工作流分支起点为旧提交 `9cca25c`，因此另建 `.debug/baseline-source` detached 工作树固定到指定基线。测量调用该提交已有的 `scripts/stage2-repeat.py`、`scripts/stage2-browser-server.py`、`scripts/stage2-browser.html`、`scripts/stage2-clock.py` 和 `scripts/stage2-host-threads.py`。主工作区的未提交修改和其他嵌套工作树原有文件保留。
- 宿主为 Windows 11 Enterprise build 26300、Intel Core i5-13500H（12 核/16 逻辑处理器）、NVIDIA RTX 4050 Laptop、Intel Iris Xe。NVIDIA 驱动为 `32.0.16.2147`，Intel 驱动为 `31.0.101.3959`。电源方案为平衡，接入交流电，电量显示 100%。
- QEMU 11.0.0 / WHPX kernel irqchip，4 vCPU、8 GiB、VirtIO GPU（blob/venus 开启，hostmem=4G）、SDL OpenGL、1920×1080。guest 为 Ubuntu 24.04.5、Linux `7.0.0-44-generic`、KDE/X11、Mesa `25.2.8-0ubuntu0.24.04.2`、Firefox 155.0.1。历史 KDE 版本为 5.27.11，本轮版本命令在缺少 DISPLAY 的 SSH 环境中失败，未重新核实该版本号。`about:support` 报告 WebRender，WebGL 驱动为 Mesa VirGL/Intel Iris Xe。
- 本轮将既有 `D:/unbuntu/runtime/stage2-controlled-20261211` 的 bin 和 firmware 复制到独立证据目录，沿用已实测的联合 DLL。最初准备的摘要位于首次尝试目录 `preflight.json`、`runtime-manifest.json`，最终运行时所有文件摘要见成功目录 `evidence-sha256.json`。VirGLRenderer 实测 DLL 摘要为 `4e6a97d98ebdf3809d204dfd58ed92f982141adaf942e168559e1dc6e2fa4d59`，QEMU 为 `a1509091be11d40f4cf0fb83aa2b6fe64c859e60ab5bf42e94b8cc9483bb7d9b`，补丁 OVMF CODE 为 `520b0d6bbdd2d238954ca73aa720edc3878311a88d7ebd8a27f468954d2c3ba9`。重建 DLL 的实机复验属于后续再测量阶段。
- 源系统盘通过 qcow2 覆盖层连接，并在 QMP 中确认为只读 backing 节点。VARS 使用单独副本。源盘 SHA-256 前后均为 `5e205ac35320783b795eaaed3f6c3de13be4a517ed48e416563468a2247b811c`，原始 VARS 前后均为 `ce050f683297180cf6ce9f84df7bf6075193149d92ab157a97eed29de584a93a`，driver.json 摘要也一致。覆盖层 `qemu-img check` 返回 `check-errors=0`，客体正常关机后 QEMU exit0，端口 2226/2236 已释放。
- 客体复现入口为 `python3 /home/stage2/p2-five-20261211/baseline-guest.py p2-five-20261211`。包装脚本在 Plasma 会话内暂时抑制屏幕保护，再调用已有测量脚本，交错运行五轮 mixed 和 WebGL。每页约 22 秒，前两秒不进入统计。实际 QEMU 参数、环境变量及 QMP 块设备状态保存在原始 `launch.json` 和 `block-nodes.json`。
- summary 使用已存在的 `scripts/stage2-summary.py` 逐页统计。每轮百分位采用升序最近秩 `ceil(n × p)`，平均 rAF 频率为样本数乘 1000 除以间隔总和。先对每页指标计算，再对每类负载的五轮分别取中位数及最小—最大范围。

### 重复测量命令

在指定提交的干净源码副本中取出上述三个浏览器采集文件，与本次新增的 `scripts/stage2-kde-baseline.py` 一起复制到隔离客体中一个新目录。先按保存的 `launch.json` 准备同来源系统盘的只读 backing/可写 overlay、独立 VARS 和相同运行时。QMP `query-named-block-nodes` 必须核对 base.ro=true、osdisk.ro=false、fw1 指向副本。本次该状态已保存在 `block-nodes.json`。启动环境仅对测试进程设置 `WINQ_VAAPI=1`、`VIRGL_LOG_LEVEL=debug`、`WINQ_DIAG=0`。

```bash
# 在已运行的隔离客体中执行，每次使用新目录和唯一 label
cd /home/stage2/<new-run-directory>
python3 stage2-kde-baseline.py <unique-profile-label>
# 等价核心采集参数，须由包装脚本提供 Plasma 环境及进程生命周期 inhibitor
python3 stage2-repeat.py --desktop plasmashell --label <unique-profile-label> \
  --output <new-results-directory> --repeats 5 --port 8960
```

```powershell
# 拉回结果后，在宿主运行基线已有摘要工具
python .debug/baseline-source/scripts/stage2-summary.py <results-directory> --output <new-summary.json>
```

实际执行的包装脚本名为 `baseline-guest.py`，其原始字节保存在本轮运行源文件副本中。提交版 `stage2-kde-baseline.py` 保留相同调用流程，另将诊断错误文件改为独占创建并整理导入和换行。运行前须确认 guest 已具备本轮沿用的 Python gi、Firefox、xdotool、xrandr、glxinfo、gnome-screenshot 及现有 SSH 认证。每页生成逐帧 JSON、截图、输入和可见性记录，最终 `results` 已存在时会拒绝覆盖。

## 证据和噪声边界

原始逐帧 JSON、截图、页面信息、客体负载采样、宿主 QEMU 线程采样、时钟校准、启动参数、原件摘要和失败记录保存在 `C:\Users\liukun\orca\workspaces\Reims-Linux\sandperch\.debug\runs\p2-baseline-repeat-retry2-20261211`。摘要文件为 `summary.json`，全文件 SHA-256 清单为 `evidence-sha256-v2.json`，包含 265 个文件、约 736 MB。完整数据留在本地调试区，不纳入 Git。前一次 Plasma 尚未启动的尝试和一次遗漏隔离运行时副本的启动失败各留在相邻的 `p2-baseline-repeat-20261211` 与 `p2-baseline-repeat-retry1-20261211` 目录，均不计入统计。

客体 1920×1080 输出模式确认为 60 Hz，DPR 为 1。采样由同一个 Firefox 进程依次导航不同页面，因此第一个页面为冷启动，其余为同进程热页面。负载在页面启动后预热两秒，每页启动约九秒后注入一组五个 guest XTEST 键盘事件。KWin 进程存在，合成活动状态、全屏重定向策略和动画配置尚未独立核实。七到九页附近另经 SSH 运行只读版本探测，Plasma 版本命令因无 DISPLAY 报错，原始结果保留。首张截图已人工核对，其余有完整截图及像素/可见性记录。

当前 Windows 令牌未提升。`wpr.exe` 可用且状态为未录制，列出 GeneralProfile、CPU、GPU 和 DesktopComposition 等配置。Windows Performance Toolkit 的 WPA 未在 PATH 或常见 Windows Kits 安装目录找到。没有启动 WPR、logman 或更改宿主配置。基线只附加了每 0.5 秒一次的 QEMU 线程/CPU 计时采样，没有 ETW 的线程 Ready/Running/Waiting、DPC/ISR、DxgKrnl、WHPX 或 SDL Present 时间线。原始 perf 采集的历史试验和本轮无 guest perf 采集的结果采集开销不同，因此不直接合并比较。

本轮前后宿客时钟交换各 20 次，guest boot ID 均为 `e0f54534-1e0f-4f26-95b9-6ccc287729ad`。host−guest UTC 偏移中心由 +528.654 ms 变到 −3114.508 ms，guest monotonic 到 host UTC 的偏移中心移动 26.681 ms，端点交换不确定度分别约 ±0.279 / ±0.311 ms。中途所有时钟变化尚待测定，完整区间的关联误差上界仍未知。后续因果采集应增加中途同步点并优先关联 host QPC 与 guest monotonic，校验漂移模型。rAF 仍缺 GPU Fence 完成、KWin/SDL 实际呈现、扫描输出和实体输入时间。

## 验证与提交范围

十页原始 JSON 已经由基线 `stage2-summary.py` 校验逐帧数组一致性，并逐页复核像素校验、可见性、viewport、DPR 及样本量，总计 11,824 个有效间隔。仓库中保存机器可读摘要和关键原始证据 SHA-256 索引 `docs/evidence/stage2-p2-kde-baseline-20261211.json`。该索引记录全文件清单的摘要、每轮指标及明确限制，选定原始文件摘要已再次核验。

测量相关既有测试 `stage2-repeat-test.py` 两项、`stage2-summary-test.py` 两项、`stage2-clock-test.py` 五项全部通过。新增包装器完成 Python 编译语法检查。提交版与实际运行包装器在导入整理、格式和失败诊断文件的独占创建上有差异，提交版尚未再次启动客体实测。修改范围仅为基线报告、证据索引和复用五轮测量的客体包装器，当前工作流分支保留原有起点。基线源码 detached 工作树内有一次导入生成的 Python 缓存，清理命令被自动批准检查拒绝后已保留。

本次每类负载运行五轮完成浏览器代理基线，>100 ms 长帧共五次，部分页面 P99 接近或超出目标。完整桌面基线仍需补齐实际刷新/呈现时间线，Profile 应先核对全屏 KWin 合成状态，再在相同负载下采集 Present、线程调度及 Fence。建议在取得覆盖本机提权采集的明确授权后，使用 `wpr -start GeneralProfile -start GPU -start DesktopComposition -filemode` 并在负载结束后 `wpr -stop <new-etl-path>`，具体启用事件需先核对配置是否含 CSwitch/ReadyThread、DPC/ISR 和 WHPX provider。当前只读 provider 枚举可见 DxgKrnl、Dwm-Core、Win32k、Kernel-Process、Hyper-V-Hypervisor/VID。符号/PDB 与二进制匹配仍待核实。Stage 2 保持未通过，Stage 3 未启动。
