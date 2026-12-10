# Stage 2 图形验收

验收以同一台已安装 Ubuntu 的系统盘、UEFI 变量盘和驱动身份为对象。QMP 的 `running`、SDL 窗口可见、运行时声明支持某 API，都不能单独证明客体或浏览器使用硬件渲染。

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

最终有界正常关机确认原 QEMU 进程退出、租约清除，隔离宿主也正常关闭。离线 `qemu-img check` 为 `check-errors=0`，`info` 为 `dirty-flag=false`、`corrupt=false`。期望配置恢复为 `gpu=auto`、回环 SSH 端口 2226；最近一次实现的 2D 图形记录仍保留为历史证据。原有生产管理器一直保持运行。

### 本机交付与覆盖限制

ISO 位于 `D:/unbuntu/iso`，唯一 VM 的系统盘与变量盘位于 `D:/unbuntu/data/plugins/data/community.reims-linux/vms/ubuntu-stage2`，解包运行时位于 `D:/unbuntu/runtime/alpha10/bin`。已通过受支持的宿主 CLI 链接并启用 `D:/unbuntu/plugin`，无需从工作区临时目录启动。入口如下：

```powershell
powershell -NoProfile -File D:/unbuntu/Start-Reims-Linux.ps1
# 同时启动已安装的唯一 VM：
powershell -NoProfile -File D:/unbuntu/Start-Reims-Linux.ps1 -StartVM
```

隔离宿主为本地测试构建，摘要 `8ee66827d557b13e9cad545912f191dea1e33047eeffb2c0de165dcf4a29362e`；插件驱动摘要 `54fc2ee516a5230c59939ecb2f34500eedf7c16e8fd0f680c094a5d3754ebe38`。启动脚本会核对宿主摘要。不要对该宿主使用内置自更新，官方替换文件会失去测试实例隔离。账号与本地操作说明见 `D:/unbuntu/README-stage2.txt`，私钥不随插件分发。

实际 1080p 桌面、浏览器尺寸和 DPR=1 已验证；受控 1280×720 到 1920×1080 切换、SDL 窗口缩放和 DPI 切换仍未验收。线性缩放环境变量的启动验证不能代替缩放画面验证。

真实硬件设备移除、自动运行中 GPU 丢失监控、黑屏导致的故障注入仍未验收。固定宿主丢弃 QEMU stderr 的限制保留，不能把诊断分类或 QMP running 当作实时渲染健康保证。
