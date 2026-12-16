# Stage 2 图形验收

验收以同一台已安装 Ubuntu 的系统盘、UEFI 变量盘和驱动身份为对象。QMP 的 `running`、SDL 窗口可见、运行时声明支持某 API，都不能单独证明客体或浏览器使用硬件渲染。

2026-12-11 当前验收：**Stage 2 未通过**。共享 BAR 固件修复已在前轮验证并新增受控启动配置，本轮完成合并 Venus/H.264 DLL 的 NVIDIA 可见输出、Intel VirGL 浏览器、Intel VA-API 300 帧逐像素对照与第二次受控冷启动持久化。KDE 仍有 100–157 ms 长帧，尚无根因级修复的前后多轮对照。ETW 权限、SDL Present、三桌面新运行时完整矩阵、物理输入、高 DPI、真实 GPU 故障恢复及长时测试均未完成。详细数据与原始日志索引见[本轮报告](stage2-frame-pacing-2026-12-11.md)。下方历史原固件 NVIDIA 超时结论保留其测试时点，不能套用于已启用补丁的受控配置。

2026-12-16 更新见[长帧隔离实测](stage2-p2-isolation.md)、[采集与复算命令](stage2-p2-diagnostics.md)和[缩放与设备丢失测试准备](stage2-device-loss.md)。阶段 2 仍未通过。

## 前置条件与数据纪律

从 Ubuntu 官方获取桌面 ISO，独立获取同目录的 `SHA256SUMS`，对照计算整张 ISO 的 SHA-256。运行时安装包须与官方发布资产摘要一致；解包运行，再固定 QEMU、qemu-img、CODE 和 VARS 摘要。不要发布二进制，也不要修改全局显卡偏好。

VM 介质、系统盘、变量盘和宿主数据根放在操作者指定的 VM 目录。日志、截图、辅助脚本和编译缓存放在本仓库 `.debug/` 下。测试账号与 SSH 私钥只保存在本机任务私有目录，不写入提交文件。首次 SSH 主机密钥由控制台核对；后续采集使用严格主机密钥检查。

使用真实宿主创建一台 80 GiB VM，4 vCPU、8 GiB RAM、WHPX `kernel-irqchip=on`、split OVMF、SDL、USB keyboard/tablet。安装 GNOME、KDE Plasma 与 XFCE 到同一张盘。不要为每种模式创建副本；每次更换 GPU 模式前正常关机并确认原 QEMU 退出。直接 QEMU 可以用于安装和运行时对照，最终还须通过真实 Reims-Go 的长期管理会话启动同盘，验证驱动配置、租约和诊断命令。

## 可复用采集入口

宿主清点：

```powershell
./scripts/stage2.ps1 inventory -Label host
```

在活动桌面终端运行客体探针：

```bash
bash stage2-guest.sh "$HOME/stage2-gnome-virgl" gnome-virgl
```

探针有界运行 `glxinfo -B`、`eglinfo -B`、`vulkaninfo`、`xrandr`、会话、组件版本与 KWin supportInformation，保留每个命令的退出码与原始输出。缺失工具或失败命令会单独记录，不以成功启动脚本代替全部通过。GLX 可能经过 Xwayland，不能当作 GNOME 合成器内部渲染器证据；KWin 的 supportInformation 可以提供 Plasma 合成器路径。XFCE 还须结合 xfwm4 的实际 compositor 配置判断。

通过 SSH 采集时，先在桌面会话保存正确的 `DISPLAY`、`XAUTHORITY`、`XDG_RUNTIME_DIR`、`DBUS_SESSION_BUS_ADDRESS` 和会话类型到客体 `~/.stage2-desktop-env`（仅本机 shell 文件）。不要凭 SSH 环境猜测桌面类型。

```powershell
./scripts/stage2.ps1 collect -Label gnome-virgl -SSHPort 2226 `
  -SSHKey 'D:/VMData/install-private/id_ed25519' `
  -KnownHosts 'D:/VMData/install-private/known_hosts'
```

浏览器负载三个文件放在同一客体目录，在活动桌面启动服务和已有浏览器：

```bash
python3 stage2-browser-server.py --output "$HOME/browser-gnome-virgl.json" --seconds 180 &
firefox --kiosk 'http://127.0.0.1:8765/?mode=gnome-virgl'
```

页面使用 1920×1080 backing canvas、WebGL 三角形与 Canvas2D 动画，先预热两秒，再采集约二十秒的 requestAnimationFrame 间隔。记录 p50、p95、p99、最大值、超过 33.333 ms 的样本数、可见性、viewport、DPR、WebGL renderer、着色器状态及像素回读。必须同时截取桌面与页面，核对真实客体显示为 1920×1080、浏览器 viewport 和缩放。1080p backing canvas 不能代替 1080p 桌面证据。浏览器 GPU 状态还须记录 Firefox `about:support` 或浏览器相应 GPU 诊断页，识别软件回退和特性屏蔽。

此负载的间隔是浏览器调度观测，包含 CPU、JS、浏览器和呈现调度的影响，不是 GPU 时间戳、合成器帧时间或显示器扫描输出。键盘事件到下一次 rAF 的样本只描述软件事件路径，不能宣称物理输入延迟。没有独立测量设备时应直接写明物理输入到光子延迟未测。

正常关机入口在发送 SSH 前建立总期限，执行客体 `sync` 和 `systemctl poweroff`，再用剩余预算等待精确 QEMU PID/创建时间对应的进程退出。SSH 认证后停滞也受该期限约束；超时或输出过量时只结束本次本地客户端，保留 QEMU 并报告结果未确认。采集与 SCP 分别设置操作期限，输出各流最多保留 2 MiB。

```powershell
./scripts/stage2.ps1 shutdown -Label virgl-stop -SSHPort 2226 `
  -SSHKey 'D:/VMData/install-private/id_ed25519' `
  -KnownHosts 'D:/VMData/install-private/known_hosts' -QemuPID 12345
```

## 验收矩阵与判定

依次在同盘验证 2D、显式 VirGL、实验性 Venus；每种模式记录 GNOME、KDE 与 XFCE 的活动会话、显示、桌面截图和浏览器结果。2D 的 llvmpipe 是预期软件路径；VirGL 须看到实际 GPU 名称，不能仅凭字符串 `direct rendering: Yes` 判定。Vulkan 枚举须区分 Venus 硬件与 llvmpipe CPU；显式选择硬件 GPU 运行 `vkcube` 或 `vkcube-wayland`，记录所选设备、帧数、退出码与画面。枚举成功不等于渲染成功。

通过真实宿主公开命令执行停机诊断与降级：

```powershell
& $hostExe --data-root $isolatedRoot plugin run community.reims-linux graphics-diagnose name=ubuntu-stage2
& $hostExe --data-root $isolatedRoot plugin run community.reims-linux graphics-downgrade name=ubuntu-stage2
```

`graphics-downgrade` 应在运行中拒绝，停机后保存 2D 并保留系统盘/变量盘；随后正常启动验证实际设备参数和桌面。未实际注入设备移除或 GPU 丢失时，不声称完成硬件故障恢复验收。合成回归与真实故障注入分别报告。发布版宿主有全局单实例约束，若生产管理器仍运行，使用已核对的隔离构建；不得把 `--data-root` 当作桌面进程隔离保证。

## 2026-12-10 实机结果

2026-12-10 已独立核验 Ubuntu 24.04.5.1 ISO：`4da4a0c9035da8e68a59a838674f403f0a54472c78a83b4fb7f78d03588f85a7`。官方 WINQ-EMU Alpha10 Setup 摘要：`7a50aa4fac7a53ef911de2c9db756fbc0b2685dd5522f2a4591910c520f15fbe`。仅解包，QEMU 11.0.0 与四个固定文件摘要均符合配置。

真实 Reims-Go v0.2.16 EXE 摘要已对照官方资产：`81d85c4fe9f7a0c325622fd127cdcde86b9b6354779f5be2204da70a8ae03e58`。由真实宿主创建唯一 80 GiB VM。当前新版宿主显卡探针已实测同时识别 RTX 4050 Laptop GPU `31.0.15.3210` 和 Iris Xe `31.0.101.3959`；旧的仅显示器枚举漏掉无连接显示器的 NVIDIA，这一差异促成了修复。

### 系统与安装

宿主为 Windows 11，Intel i5-13500H、约 24 GiB RAM，WHPX 已开启。客体使用 4 vCPU、8 GiB RAM、同一张独立 80 GiB QCOW2 和同一份 UEFI 变量盘；所有模式均依次运行，没有为桌面或模式创建磁盘副本。Ubuntu 24.04.5.1 安装后移除 ISO 冷启动，根文件系统为 `/dev/vda2` 上的 ext4，内核 `7.0.0-44-generic`。安装关机后的离线 `qemu-img info` 报告 `dirty-flag=false`、`corrupt=false`。

安装期间的 YAML 命令格式错误在首次写盘前被安装器拒绝，修正后继续；内核下载先后遇到地域 HTTP 和官方 HTTPS 连接失败。使用保留 Ubuntu 密钥签名验证的 HTTPS 镜像，在原系统盘内完成软件包、initramfs 和 EFI 引导配置后冷启动成功。后续采集均来自已安装系统，Live 桌面截图不计入结果。

三个桌面安装在同一客体中：GNOME Shell `46.0`、KWin `5.27.11`、xfwm4 `4.18.0`。Mesa 为 `25.2.8-0ubuntu0.24.04.2`，Firefox 为 `155.0.1`。本轮桌面矩阵全部使用 X11，不覆盖这三种桌面的 Wayland 会话。

### 桌面、浏览器与帧间隔

以下九组均确认活动桌面会话、1920×1080 客体桌面和浏览器 viewport、DPR=1、采样期间页面可见。WebGL 2 着色器编译/链接成功，已知颜色三角形中心像素均通过校验，未报告上下文丢失。每组预热约两秒，随后采集约二十秒的混合 Canvas2D/WebGL 动画。

| 桌面 | 启动图形模式 | 浏览器 rAF p50 / p95 / p99（ms） | 客体 OpenGL 路径 |
| --- | --- | --- | --- |
| GNOME | 2D | 49.28 / 67.34 / 100.00 | llvmpipe，软件渲染 |
| GNOME | VirGL | 16.66 / 33.32 / 50.38 | virgl / Intel Iris Xe |
| GNOME | Venus | 16.68 / 33.96 / 50.58 | virgl / Intel Iris Xe |
| KDE | 2D | 33.32 / 50.46 / 66.66 | llvmpipe，软件渲染 |
| KDE | VirGL，冷启动 | 17.44 / 67.04 / 99.22 | virgl / Intel Iris Xe |
| KDE | Venus | 33.34 / 104.38 / 171.68 | virgl / Intel Iris Xe |
| XFCE | 2D，冷启动 | 50.00 / 99.52 / 117.26 | llvmpipe，软件渲染 |
| XFCE | VirGL，冷启动 | 16.68 / 49.68 / 66.68 | virgl / Intel Iris Xe |
| XFCE | Venus | 16.68 / 50.00 / 78.20 | virgl / Intel Iris Xe |

VirGL 的 GLX/EGL 探针报告 Intel Iris Xe、`Accelerated: yes`、OpenGL 4.2。Firefox `about:support` 报告 WebRender 以及 VirGL/Intel 的 WebGL 1/2 renderer；测试页面自身的 renderer 被浏览器清理为 `Generic Renderer`，不能只凭页面字符串识别硬件。KDE 的 KWin supportInformation 另确认启用 OpenGL 合成、1920×1080、缩放 1，并使用同一 VirGL/Intel 路径。GNOME 和 XFCE 的进程、会话与应用探针可证明桌面/应用可运行，不能代替其合成器内部 GPU 时间戳。Venus 启动配置中的这些 OpenGL/浏览器结果走 VirGL，不是浏览器 Vulkan 测试。

首轮标为 `kde-virgl` 的采集实际仍在 GNOME，已作废。之后确认 Plasma/KWin 的会话切换轮得到 39.10 / 118.80 / 172.80 ms；在正常关机后冷启动 KDE，得到表中的 17.44 / 67.04 / 99.22 ms。两轮原始结果均保留，没有把较差一轮计作不存在。测试标签必须与当轮活动会话及合成器进程一致。

本机短样本中 GNOME、XFCE 的 VirGL 浏览器调度中位数优于 2D。KDE 的中位数改善，但 p95 仍高于其 2D 对照；Venus/KDE 同样有明显长帧。GNOME/VirGL 的最大间隔约 1515 ms，p99 也不能代替最差样本。各轮并非控制全部宿主负载的统计实验，没有建立稳定 60 fps 或所有桌面性能达标的结论。没有给出改善前后合成器帧时间、GPU 完成时间或物理输入延迟的结论。

XFCE/Venus 中五次注入的软件键盘事件从页面事件时间到下一次 rAF 分别为 32.3、20.3、20.3、15.3、0.3 ms。它们不包含实体键盘到客体事件的传输、合成器提交和扫描输出；矩阵中其余八组常规采样未注入输入。物理输入到光子延迟未测。

### 实验性 Vulkan

Venus 的 `vulkaninfo` 枚举 RTX 4050 和 Iris Xe 的硬件设备及软件设备。KDE 与 XFCE 分别显式选择硬件 GPU，在 X11 下执行 `vkcube --gpu_number N --c 180 --width 1920 --height 1080`：

| 选中的设备 | KDE | XFCE | 判定 |
| --- | --- | --- | --- |
| Intel Iris Xe，Venus | 180 帧，退出 0，约 4.94 s | 180 帧，退出 0，约 5.48 s | 本次应用执行完成，可见画面未确认 |
| RTX 4050，Venus | 45 s 预算未完成，结束该测试进程 | 45 s 预算未完成，结束该测试进程 | 渲染样本失败，不能以设备枚举计为通过 |

Intel 的退出码和帧数证明该有界工作负载执行完成；当轮 cube 截图被 Firefox 遮挡，不能证明 cube 的可见输出。NVIDIA 失败日志只有所选设备，没有足够证据定性为初始化错误或设备丢失。测试超时只结束该测试应用，客体随后正常关闭。额外一次 Venus 冷启动在客体 SSH 就绪前因 WHPX `Unexpected VP exit code 4` 退出；该次归为虚拟化启动失败。它与 GPU 丢失不同，也没有触发自动强停、复位或换模式重试。当前证据支持保留 Venus 的实验性定位，不支持通用 Vulkan 或 NVIDIA 稳定性保证。

### 插件与恢复

官方 v0.2.16 通过真实宿主测试了清单打包、链接、启用、创建/配置、命令注册、诊断/降级及数据摘要保留，运行时是合成夹具。独立 Windows 测试覆盖未知 spawn 结果、旧宿主权威、活的孤立进程和重入清单，不能替代实机故障注入。

实际常驻桌面测试从干净的 Reims-Go 源码提交 `c9776a366aa9d47b2858302742579e461df55e72` 构建。仅修改测试实例标识并在链接时标明测试版本，使用正式 `desktop,production` 构建和嵌入的生产前端，以便和已有宿主并存。它是本地测试构建，不冒充官方发布版。官方 CLI 的合成测试与该构建的真实 VM 测试分别记录。

该常驻宿主已从插件 GUI 启动同盘，`gpu=auto` 根据本轮 NVIDIA/Intel 清点及运行时声明选择 VirGL，创建真实 Broker 租约；随后 GUI 正常关机，QEMU 退出、清单恢复停止状态。宿主运行时另起 CLI 会遇到插件 `instance.lock`，因此不能把这项拒绝当作驱动在运行中拒绝降级的实机测试；运行中降级保护由回归测试覆盖。

确认 VM 与隔离宿主正常退出后，通过真实宿主 CLI 执行 `graphics-diagnose symptom=black-screen` 和 `graphics-downgrade`，均退出 0。这里的黑屏是主动提供的操作员诊断示例，并非实际观察到的图形故障。两条命令前后，整张系统盘、UEFI 变量盘、`vm.json` 和所有权标记的 SHA-256 均相同，降级仅更新设置和图形诊断记录。

随后使用持久安装的插件与常驻宿主，从同盘冷启动 2D。SSH 确认已安装系统的 `/dev/vda2` ext4 和新的 boot ID；GLX 为非加速 llvmpipe。补充的 GNOME/2D 托管样本中，Firefox 页面可见、桌面与 viewport 为 1920×1080、DPR=1，像素校验通过；439 个 rAF 间隔的 p50 / p95 / p99 为 49.70 / 83.32 / 100.00 ms，五次软件键盘事件到下一次 rAF 为 13.28–53.28 ms。这是恢复后应用可运行的证据，不是物理输入延迟或性能达标证明。

首轮验收收尾时，有界正常关机确认原 QEMU 进程退出、租约清除，隔离宿主也正常关闭。离线 `qemu-img check` 为 `check-errors=0`，`info` 为 `dirty-flag=false`、`corrupt=false`。期望配置恢复为 `gpu=auto`、回环 SSH 端口 2226；最近一次实现的 2D 图形记录仍保留为历史证据。原有生产管理器一直保持运行。

### 本机交付与覆盖限制

ISO 位于 `D:/unbuntu/iso`，唯一 VM 的系统盘与变量盘位于 `D:/unbuntu/data/plugins/data/community.reims-linux/vms/ubuntu-stage2`，解包运行时位于 `D:/unbuntu/runtime/alpha10/bin`。已通过受支持的宿主 CLI 链接并启用 `D:/unbuntu/plugin`，无需从工作区临时目录启动。入口如下：

```powershell
powershell -NoProfile -File D:/unbuntu/Start-Reims-Linux.ps1
# 同时启动已安装的唯一 VM：
powershell -NoProfile -File D:/unbuntu/Start-Reims-Linux.ps1 -StartVM
```

隔离宿主为本地测试构建，摘要 `8ee66827d557b13e9cad545912f191dea1e33047eeffb2c0de165dcf4a29362e`；插件驱动摘要 `54fc2ee516a5230c59939ecb2f34500eedf7c16e8fd0f680c094a5d3754ebe38`。启动脚本会核对宿主摘要。不要对该宿主使用内置自更新，官方替换文件会失去测试实例隔离。账号与本地操作说明见 `D:/unbuntu/README-stage2.txt`，私钥不随插件分发。

首轮实际 1080p 桌面、浏览器尺寸和 DPR=1 已验证；分辨率与缩放补测见下节，DPI 切换仍未测。线性缩放环境变量的启动验证不能代替缩放画面验证。

真实硬件设备移除、自动运行中 GPU 丢失监控、黑屏导致的故障注入仍未验收。固定宿主丢弃 QEMU stderr 的限制保留，不能把诊断分类或 QMP running 当作实时渲染健康保证。


## 补充复测与重复性能对照

本节是同日独立新采样，不与上面的九组或探索轮合并统计。固定 Alpha10/QEMU 11.0.0、4 vCPU、8 GiB、WHPX irqchip=on、同一 80 GiB 系统盘和 UEFI；Windows NVIDIA 驱动 31.0.15.3210、Intel 31.0.101.3959。全部活动桌面为 X11，Firefox 155.0.1、Mesa 25.2.8，实际桌面/viewport 1920×1080、DPR1、xrandr 60Hz，全部有效页可见且 WebGL 已知颜色像素通过。2D 为 llvmpipe；其余页的 GLX 与 Firefox about:support 为 VirGL/Intel Iris Xe、WebRender。Venus 启动模式的浏览器仍走 OpenGL，不能当作 Vulkan 浏览器测试。

客体将 stage2-browser.html、stage2-browser-server.py、stage2-repeat.py 放在同目录，确认活动会话后执行（每个 output/label 必须唯一）：

```bash
python3 stage2-repeat.py --desktop plasmashell --label kde-virgl-final --output "$HOME/followup-kde-virgl-final" --repeats 3
```

宿主同时记录精确 QEMU 创建身份及负载，再离线汇总每页，不池化：

```powershell
./scripts/stage2-host-load.ps1 -QemuPID 12345 -Output .debug/runs/host-load.jsonl -Seconds 300
python scripts/stage2-summary.py .debug/runs/session --output .debug/runs/session-summary.json
python scripts/stage2-browser-server-test.py
python scripts/stage2-summary-test.py
node scripts/stage2-browser-test.cjs
```

每组使用一个新 Firefox 专用 profile/进程，页序 mixed、webgl、webgl、mixed、mixed、webgl，各负载三次；首页面是新浏览器，其余是同进程热页，每页预热2秒、测量约20秒。mixed 绘制250个 Canvas2D 圆和 WebGL 三角形；名为 webgl 的对照只去掉这些圆，仍含 clearRect、状态文本及浏览器/页面调度，不能称纯 GPU 隔离。GNOME 与 KDE/VirGL 在同次冷启动会话中先跑过探索轮，再跑完整六页；KDE/2D 与 KDE/Venus 为各自冷启动会话。模式顺序 VirGL→2D→Venus，未做三次交错模式冷启动，跨模式差异不能归因于单个设置。GNOME 历史1515ms尖峰在本次完整六页中未复现，历史失败仍有效，不能声称修复。

| 会话/启动模式 | 页/负载 | n | p50 / p95 / p99 / max ms | >33.333 / >100 / >1000 ms | 软件事件→rAF callback范围 ms |
| --- | --- | ---: | --- | --- | --- |
| GNOME VirGL | 01-mixed | 1069 | 16.66 / 33.40 / 50.14 / 66.84 | 70 / 0 / 0 | 8.00–19.00 |
| GNOME VirGL | 02-webgl | 1118 | 16.66 / 32.98 / 49.24 / 63.06 | 38 / 0 / 0 | 3.00–15.00 |
| GNOME VirGL | 03-webgl | 1129 | 16.66 / 32.90 / 34.14 / 50.30 | 31 / 0 / 0 | 5.00–17.00 |
| GNOME VirGL | 04-mixed | 1083 | 16.66 / 33.34 / 49.88 / 83.76 | 58 / 0 / 0 | 10.00–30.00 |
| GNOME VirGL | 05-mixed | 1147 | 16.66 / 17.42 / 33.86 / 83.02 | 29 / 0 / 0 | 5.00–18.00 |
| GNOME VirGL | 06-webgl | 1135 | 16.66 / 32.54 / 34.14 / 50.36 | 34 / 0 / 0 | 13.00–32.00 |
| KDE VirGL | 01-mixed | 889 | 16.70 / 50.20 / 69.86 / 199.94 | 137 / 2 / 0 | 13.00–33.00 |
| KDE VirGL | 02-webgl | 896 | 16.70 / 50.00 / 74.22 / 128.14 | 146 / 2 / 0 | 4.00–36.00 |
| KDE VirGL | 03-webgl | 905 | 16.68 / 50.00 / 70.28 / 90.58 | 138 / 0 / 0 | 8.00–15.00 |
| KDE VirGL | 04-mixed | 779 | 17.06 / 59.82 / 83.52 / 135.34 | 185 / 3 / 0 | 18.00–64.00 |
| KDE VirGL | 05-mixed | 1046 | 16.66 / 33.56 / 66.12 / 114.88 | 71 / 2 / 0 | 3.00–20.00 |
| KDE VirGL | 06-webgl | 1081 | 16.66 / 33.34 / 50.36 / 86.94 | 58 / 0 / 0 | 2.00–18.00 |
| KDE 2D | 01-mixed | 435 | 49.74 / 83.32 / 84.04 / 152.22 | 321 / 3 / 0 | 47.00–97.00 |
| KDE 2D | 02-webgl | 495 | 33.76 / 66.66 / 83.10 / 100.20 | 349 / 1 / 0 | 7.00–45.00 |
| KDE 2D | 03-webgl | 449 | 49.46 / 67.14 / 84.06 / 100.58 | 335 / 1 / 0 | 23.00–67.00 |
| KDE 2D | 04-mixed | 465 | 49.30 / 67.26 / 83.96 / 100.62 | 333 / 1 / 0 | 13.00–49.00 |
| KDE 2D | 05-mixed | 505 | 33.68 / 66.76 / 82.82 / 100.54 | 333 / 1 / 0 | 11.00–53.00 |
| KDE 2D | 06-webgl | 484 | 33.82 / 66.94 / 83.82 / 115.86 | 339 / 2 / 0 | 11.00–46.00 |
| KDE Venus | 01-mixed | 695 | 17.16 / 66.86 / 100.38 / 166.80 | 210 / 8 / 0 | 26.00–40.00 |
| KDE Venus | 02-webgl | 775 | 16.94 / 66.58 / 100.00 / 128.62 | 174 / 7 / 0 | 2.00–35.00 |
| KDE Venus | 03-webgl | 660 | 17.16 / 72.78 / 117.40 / 136.46 | 214 / 11 / 0 | 11.00–70.00 |
| KDE Venus | 04-mixed | 575 | 32.98 / 80.28 / 116.68 / 141.36 | 252 / 9 / 0 | 30.00–90.00 |
| KDE Venus | 05-mixed | 843 | 17.04 / 51.96 / 85.74 / 139.32 | 149 / 6 / 0 | 5.00–62.00 |
| KDE Venus | 06-webgl | 1170 | 16.66 / 17.34 / 33.38 / 50.46 | 15 / 0 / 0 | 1.00–19.00 |

百分位使用 nearest rank；>100ms 和 >1000ms 严格大于阈值。每页原始 interval、逐帧 callback/绘制时长/几何/可见性及长帧前后两帧都保存在 browser.json。KDE/VirGL 最大199.94ms，对应当前/前帧 drawMs 为3/3ms；去圆对照仍有128.14ms长帧，其当前/前帧 drawMs 为0/0ms。这不能把全部延迟解释成圆的绘制时间，也不能据此定位合成器、GPU或主线程根因。绘制计时不含状态文本和全部浏览器工作。Firefox 不支持 Long Tasks；采样版曾把成功 observe 误记为支持，空 longTasks 不能排除主线程阻塞。最终工具改查 supportedEntryTypes，历史原始标记保留并在此更正。无合成器/GPU完成或扫描输出时间戳，未证明稳定60fps。

host/guest 每约0.5秒累计CPU与内存/负载原始值都保留。以下按每页开始到结束（包含2秒预热）计算 CPU 增量；host busy 包含其他后台进程，QEMU 占比按16个宿主逻辑CPU归一化，guest busy 按 /proc/stat 排除 idle+iowait。host/guest时钟可能偏移，未控制后台宿主负载，也不据此定性单个长帧。

| 会话/模式 | 页 | host busy p50/p95/max % | QEMU/host CPUs p50/p95/max % | guest busy p50/p95/max % | guest load1 范围 |
| --- | --- | --- | --- | --- | --- |
| GNOME VirGL | 01-mixed | 34.4 / 60.4 / 64.1 | 10.9 / 15.7 / 17.1 | 41.9 / 70.8 / 78.0 | [0.59, 1.54] |
| GNOME VirGL | 02-webgl | 38.9 / 59.0 / 70.9 | 9.7 / 13.0 / 16.2 | 31.1 / 55.7 / 66.9 | [1.57, 2.51] |
| GNOME VirGL | 03-webgl | 32.5 / 57.0 / 63.0 | 9.4 / 11.3 / 11.4 | 30.4 / 38.2 / 44.6 | [2.2, 3.34] |
| GNOME VirGL | 04-mixed | 34.9 / 56.4 / 59.5 | 9.4 / 11.9 / 13.4 | 31.9 / 40.8 / 59.6 | [3.4, 4.4] |
| GNOME VirGL | 05-mixed | 31.8 / 51.1 / 56.4 | 8.3 / 12.2 / 13.5 | 25.0 / 47.3 / 52.3 | [3.98, 4.34] |
| GNOME VirGL | 06-webgl | 35.4 / 55.2 / 57.4 | 7.9 / 9.3 / 12.8 | 24.1 / 31.9 / 39.6 | [3.67, 4.14] |
| KDE VirGL | 01-mixed | 50.6 / 60.2 / 62.7 | 11.2 / 16.1 / 17.8 | 42.0 / 68.8 / 71.0 | [1.32, 2.83] |
| KDE VirGL | 02-webgl | 51.1 / 68.6 / 69.2 | 9.6 / 12.7 / 15.7 | 30.4 / 48.9 / 53.7 | [2.39, 3.26] |
| KDE VirGL | 03-webgl | 51.8 / 65.7 / 69.8 | 9.5 / 12.3 / 12.9 | 30.1 / 36.9 / 39.9 | [2.83, 3.7] |
| KDE VirGL | 04-mixed | 54.4 / 66.7 / 68.7 | 10.7 / 13.6 / 14.4 | 35.1 / 52.2 / 69.7 | [3.49, 4.66] |
| KDE VirGL | 05-mixed | 43.7 / 67.5 / 68.6 | 12.4 / 18.4 / 19.2 | 42.2 / 71.5 / 74.3 | [4.88, 5.41] |
| KDE VirGL | 06-webgl | 40.0 / 61.9 / 66.3 | 12.3 / 15.1 / 16.7 | 46.6 / 56.0 / 59.7 | [4.07, 5.06] |
| KDE 2D | 01-mixed | 54.7 / 75.7 / 85.3 | 19.8 / 22.3 / 22.4 | 78.3 / 88.5 / 89.0 | [2.54, 4.17] |
| KDE 2D | 02-webgl | 49.4 / 75.2 / 77.0 | 19.9 / 22.7 / 23.7 | 78.4 / 88.8 / 92.2 | [3.89, 4.51] |
| KDE 2D | 03-webgl | 52.8 / 74.6 / 78.9 | 19.6 / 21.9 / 22.6 | 77.9 / 81.9 / 83.7 | [4.11, 5.26] |
| KDE 2D | 04-mixed | 48.5 / 65.7 / 70.2 | 19.9 / 22.3 / 23.5 | 77.4 / 82.2 / 87.2 | [4.81, 5.24] |
| KDE 2D | 05-mixed | 45.7 / 58.8 / 61.5 | 20.1 / 22.5 / 23.5 | 77.3 / 82.5 / 82.6 | [4.42, 4.77] |
| KDE 2D | 06-webgl | 51.6 / 77.5 / 86.8 | 19.3 / 21.6 / 22.0 | 77.8 / 81.5 / 83.1 | [4.22, 4.47] |
| KDE Venus | 01-mixed | 48.7 / 69.1 / 77.7 | 11.4 / 15.4 / 17.8 | 47.4 / 70.9 / 73.9 | [2.07, 3.06] |
| KDE Venus | 02-webgl | 49.7 / 63.6 / 64.1 | 10.3 / 12.8 / 15.0 | 35.4 / 56.0 / 62.4 | [2.66, 4.63] |
| KDE Venus | 03-webgl | 51.4 / 63.7 / 66.8 | 9.7 / 12.0 / 12.8 | 29.4 / 44.9 / 48.4 | [4.37, 4.63] |
| KDE Venus | 04-mixed | 54.3 / 65.6 / 76.6 | 9.6 / 11.3 / 12.1 | 28.6 / 37.2 / 44.4 | [4.54, 4.76] |
| KDE Venus | 05-mixed | 42.2 / 62.4 / 66.2 | 9.1 / 11.2 / 11.5 | 27.5 / 42.1 / 43.3 | [4.76, 5.31] |
| KDE Venus | 06-webgl | 18.7 / 25.1 / 39.6 | 7.8 / 10.1 / 10.9 | 18.1 / 21.8 / 25.9 | [4.09, 4.5] |

采样时早期脚本执行了 xset s off 与 xset -dpms，没有保存和恢复原值，可能影响同一桌面会话；冷启动后会话重建，不能当作已验证原配置恢复。最终脚本移除了这两项持久会话修改，显示模式仍显式设1080p/60并记录。探索轮默认165Hz、关闭浏览器超时、KDE中途读取未完整JSON等均单独保留，未纳入上述统计。服务端发现并修正发布结果文件时读者可读到半份JSON的竞态：完整写入/fsync后独占发布，新增并发读取回归；这不被解释成图形卡顿根因。

### 当前 Venus 判定

在 KDE X11 同一会话按 Intel→NVIDIA default→NVIDIA immediate→Intel 顺序运行：

```bash
vkcube --gpu_number 1 --c 180 --width 960 --height 540
vkcube --gpu_number 0 --c 180 --width 960 --height 540
vkcube --gpu_number 0 --c 180 --width 960 --height 540 --present_mode 0
vkcube --gpu_number 1 --c 180 --width 960 --height 540
```

Intel 两轮退出0，分别3.694/4.863秒，第一轮有已核对的无遮挡可见cube截图。NVIDIA 两轮分别25.332/25.411秒未完成，只记录选择设备，超时只向自己启动的准确vkcube发SIGTERM（退出-15）；线程futex等待与运行时仅GL/proxy初始化日志不足以确认根因。改变present mode未解决，同一失败已有两次，不继续无依据重试。没有替换运行时、驱动或修改全局GPU偏好。**当前NVIDIA Venus明确排除在本轮支持保证之外**；保留2026-12-08特定Wayland应用的历史成功，但不以该记录或枚举成功覆盖本次失败。Intel结果只证明该特定应用/会话可完成并输出。旧WHPX VP exit4为另一启动失败，不能归因为NVIDIA设备丢失；本次对照无该退出。

### 分辨率、SDL与软件输入

默认 xrandr 模式表没有1280×720，直接请求两次失败，保留为未通过样本。补入标准本地X11 modeline `1280x720_followup` 后，两次1920×1080→1280×720→1920×1080往返成功，xrandr、页面screen/viewport resize事件和逐步截图一致，DPR1、最终像素通过；随后删除临时mode并恢复1080p/60。这是显式添加模式后的受控切换，不能声称默认模式表支持720p。

SDL VirGL和2D的实际客户区可改至960×540和1440×810；请求1920×1080受宿主工作区限制，实际1539×940，最终恢复原窗口矩形。已核对截图有桌面图像，客体保持1920×1080。前一轮 browser.json 结束时间早于窗口缩放，不能据此证明缩放中浏览器viewport/画面通过；DPI切换未测。线性缩放环境变量不是画面验收。

后续在恢复的KDE/2D会话补了同步轮：浏览器采样窗口为UTC 12:04:20.313–12:04:42.317，三次实际客户区960×540、1440×810、1539×940均在该窗口内（12:04:23.732、31.205、34.279）；对应宿主截图已目视核对有活动浏览器三角形/圆与状态文本。整轮客体xrandr与逐帧screen/viewport均1920×1080、DPR1，resizeEvents为空、页面可见、最终像素通过。这说明2D SDL缩放了图像而未改变客体模式/浏览器viewport；未测插值像素质量、VirGL同步缩放与DPI切换。脚本finally恢复原窗口矩形，但该轮未另存恢复后矩形回读，恢复后的尺寸验证仍有限。新证据为followup-scaling-sync、sdl-synchronized-events.json/三张PNG及sdl-synchronized-verified.json，旧未同步证据不替换。

每个完整性能页均记录5次客体 xdotool/XTEST 软件按键来源、isTrusted、事件时间、handler时间、下一rAF的frame时间与真实callback入口时间。表中用callback入口减事件时间，不能用可能早于事件的rAF frame时间计算。isTrusted不表示实体输入，未测实体键盘到光子延迟。

### 受控初始化失败与恢复边界

固定隔离宿主仅在该进程环境注入 SDL_VIDEODRIVER=dummy，auto/VirGL真实QEMU初始化失败，随后确认QEMU退出、租约清除、GUI停止；无自动强停/重生。固定broker丢弃stderr，驱动记startup-unconfirmed/unknown与连接关闭，不虚构SDL诊断分类。故障前后整张系统盘及UEFI SHA相同；停机CLI降级2D、清除故障环境后从同盘冷启动成功，GLX llvmpipe、Accelerated:no。1MiB持久文件SHA保持 `cc3d3fc90e574a2f456c1d8b8533b27f23b5a98f6b69b8e68690242ad4e8fa42`，boot ID变化，正常SSH关机后租约清除。该实验是受控图形初始化失败，**不等同真实GPU设备丢失**。固定GUI没有graphics动作，另起CLI的instance.lock拒绝不能作为运行中降级保护证据。

额外本地API硬件harness首次在失败Start后未等exec.Cmd.Wait即要求降级，触发停机保护，随后panic退出并留下已退出进程的租约；这是采集harness错误，未修改生产驱动。后续harness必须等待准确创建身份退出，在同一仍活authority内用Show协调清租约后才继续或退出；不明状态保留authority，不强停。精确离线清理另获用户授权，仅限原authority/PID/identity与该socket，不能泛化为绕过未知租约。

获授权后重新核对旧authority 15968和QEMU32808均退出、路径与lease精确匹配；仅移除该lease/socket，核对其他JSON语义、token、ACL、系统盘/UEFI/标记文件摘要不变（authorized-cleanup-*.json）。修正后的harness通过实际driver API重新注入相同局部SDL失败，等待进程25520准确退出，在同一authority32560内Show协调清租约；停机GraphicsDowngrade后同盘2D启动进程16184成功，运行中GraphicsDowngrade和Set均返回settings require a stopped VM。持久文件SHA保持、新boot ID为b616c8bd-a38f-4df2-9ad1-fb9226d74593，执行同步缩放后SSH正常关机，准确进程退出并协调清租约，再经API恢复gpu=auto与2226；未使用StopVMProcessByRef强停。此harness使用真实QEMU与生产driver包，但本地Host适配器不等于固定Reims-Go broker；固定宿主受控失败恢复证据仍独立保留。

最终UTC12:07:12脱敏registry确认gpu=auto、ssh_port=2226、无lease/socket，QEMU和本轮harness均不存在；生产管理器18704及其driver18592创建身份未变。final-disk-check.json为check-errors=0，final-disk-info.json为80GiB、dirty-flag=false、corrupt=false。最近实际图形记录仍是2D，停机恢复auto不伪造下次启动的渲染结论，原失败原因保留。完整API证据在api-hardware-complete（fault/start/exit、运行中拒绝、shutdown-settled-state、final-state、cleanup-state），最终脱敏状态为final-registry-sanitized.json和final-processes.json。

本轮回归发现两项测试夹具时间问题，原失败日志不删除。timing-diagnosis-repeat.log确认120ms宽限在Stop前已被夹具/文件准备消耗至120–141ms，合法的一次查询被固定两次断言误报；重入清单回调超过30ms测试预算。宽限测试改用Go testing/synctest虚拟时间并重设夹具启动时刻，保留恰好两次查询、单次ACPI及无强停/重生断言；仅重入清单测试设2秒预算，取消/超时专测保留，生产逻辑未改。两项最终版本连续10次通过（timing-fixed.log），图形/恢复/租约定向保护通过（targeted-guards-final.log）。

### 本机新证据索引

根目录为 `C:/Users/liukun/orca/workspaces/Reims-Linux/queenfish/.debug/runs/stage2-followup`；原始证据不入git。四套完整目录：`followup-gnome-final`、`followup-kde-virgl-final`、`followup-kde-2d`、`followup-kde-venus`，各含context.json、逐页browser.json/guest-load.jsonl/browser.png/firefox-support.txt与注入命令。对应汇总为gnome-summary.json、kde-virgl-summary.json、kde-2d-summary.json、kde-venus-summary.json，宿主原始为virgl-first-host-load.jsonl及kde-{virgl,2d,venus}-host-load.jsonl；load-summary.json保留页窗口与计算分布。

Venus为followup-vulkan/results.json、日志、截图与venus-virglrenderer.log；分辨率为followup-resolution（失败）及followup-resolution-added2/events.json/browser.json/逐步PNG；SDL为sdl-resize-events.json、sdl-2d-resize-events.json与截图，未同步页为followup-scaling和followup-scaling-2d。真实固定宿主恢复为fault-*.json、pre/post-fault-media-hashes.json、stopped-downgrade.json、recovery-guest.txt及相邻stage2-followup-managed-recovery-stop-*目录。首次harness失败为api-hardware、api-hardware-run.log与stale-harness-process-audit.json，保留故障记录。最终运行状态与测试结论以本轮收尾记录为准，首轮“无租约/auto”不代表后续任意时刻状态。
