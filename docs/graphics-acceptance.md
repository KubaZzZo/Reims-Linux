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

正常关机入口只发起客体 `systemctl poweroff` 并有界等待精确 QEMU PID 退出，不会强停：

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

## 本轮实机状态

2026-12-10 已独立核验 Ubuntu 24.04.5.1 ISO：`4da4a0c9035da8e68a59a838674f403f0a54472c78a83b4fb7f78d03588f85a7`。官方 WINQ-EMU Alpha10 Setup 摘要：`7a50aa4fac7a53ef911de2c9db756fbc0b2685dd5522f2a4591910c520f15fbe`。仅解包，QEMU 11.0.0 与四个固定文件摘要均符合配置。

真实 Reims-Go v0.2.16 EXE 摘要已对照官方资产：`81d85c4fe9f7a0c325622fd127cdcde86b9b6354779f5be2204da70a8ae03e58`。由真实宿主创建唯一 80 GiB VM。当前新版宿主显卡探针已实测同时识别 RTX 4050 Laptop GPU `31.0.15.3210` 和 Iris Xe `31.0.101.3959`；旧的仅显示器枚举漏掉无连接显示器的 NVIDIA，这一差异促成了修复。

安装过程中原始 NoCloud YAML 的 `NOPASSWD: ALL` 被 YAML 解析为映射，安装器在写盘前拒绝；修正后通过配置与分区、文件复制。随后 166 MB 内核模块包经 HTTP 地域镜像下载超时，apt 返回 100。已在同一 VM 内把配置固定为官方 HTTPS 源并重新执行安装，系统盘和变量盘身份保留。此阶段仍属于安装恢复，不能宣称已完成安装后桌面、浏览器或 Venus 验收。真实结果随后追加，以原始日志和截图为准。
