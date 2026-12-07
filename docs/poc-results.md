# 实机验证记录

## 2026-12-07 · Windows 11

| 项目 | 结果 |
| --- | --- |
| 宿主 | Windows 11 企业版 Build 26300，Intel i5-13500H，约 24 GiB 内存 |
| 虚拟化 | Windows Hypervisor Platform 已启用，HypervisorPresent 为 true |
| GPU | NVIDIA RTX 4050 Laptop 驱动 31.0.15.3210，Intel Iris Xe 驱动 31.0.101.3959 |
| WINQ-EMU Alpha 10 | QEMU 11.0.0，解包运行，`whpx` 和 `-cpu host`，QMP 确认两颗 vCPU 及 `running=true` |
| Q35、UEFI 与 2D | `virtio-vga` 和 `sdl,gl=off` 成功显示 Ubuntu 24.04.5.1 的 Live ISO 启动画面 |
| VirGL 与 Venus 前置验证 | 两种配置均能启动 WHPX 实例并通过 QMP 获取固件阶段截图。Live ISO 下，复测分别在 VirGL 150 秒及 Venus 60 秒查询到 `running=true`，此时 QMP `screendump` 返回 `no surface`。Ubuntu 图形会话、客体渲染器与宿主 GPU 负载待验证 |
| CLI 新建盘与重开 | Alpha 10 用 split OVMF 启动，创建 16 GiB QCOW2。关闭 SDL 窗口后退出码为 0。移除 ISO 后再次启动复用同一空盘，`--disk 25` 未更改磁盘容量，退出后实例锁释放。返修版在带空格和逗号的根目录通过实际启动和退出 |
| 客体安装与冷启动 | Ubuntu 24.04.5.1 已安装到独立 64 GiB QCOW2。移除 ISO，使用 Alpha 10、`kernel-irqchip=off`、4 vCPU、8 GiB 内存和 2D 显示冷启动，确认进入 Ubuntu 桌面。离线 `qemu-img info` 报告磁盘未标记为 dirty |
| 2D 桌面交互 | 操作者报告点击和终端响应明显迟缓，日常交互不可用。短时宿主 CPU 采样约 17%，QEMU 进程仍响应。瓶颈待定位 |
| VirGL 已安装系统冷启动 | 同一系统盘、4 vCPU、8 GiB、`kernel-irqchip=off`、`virtio-vga-gl` 和 SDL OpenGL。启动初期显示 `Display output is not active`，随后进入 Ubuntu 桌面。Windows 进程加载 virglrenderer、OpenGL、EGL 和 Intel 图形驱动模块，GPU 引擎计数器映射到 Intel Iris Xe，空闲采样 3D 利用率 0%。客体实际渲染器和有负载时的交互体验待验证 |
| 客体正常关机与数据持久化 | 按操作者要求暂缓文件校验，优先解决桌面交互性能 |
| 安装器键盘 | Alpha 10 确认同时枚举 QEMU USB Keyboard 和 USB Tablet。加挂 USB 键盘后，操作者仍报告实体键盘无法输入。前台 Windows 键盘消息成功填入安装器表单，实体键盘输入待验证 |
| qemu-virgl-whpx v0.0.5 | QEMU 10.0.50 声明 WHPX 和 SDL。使用单镜像 OVMF、`kernel-irqchip=off` 和示例 CPU 启动 2D 时，WHPX 初始化后报 `Failed to emulate MMIO access with EmulatorReturnStatus: 2`，进程退出码为 3 |
| 视频硬件解码 | 待验证 |
| VMware 同机基线 | 待验证 |

## 2026-12-07 · 独显优先复测

| 项目 | 结果 |
| --- | --- |
| 显卡直通候选 | 当前 WINQ-EMU Alpha 10 的设备列表未提供 VFIO 直通设备，暂采用 VirGL 3D。 |
| Windows 显卡偏好 | 将 QEMU EXE 的当前用户图形偏好设置为高性能 GPU（`GpuPreference=2`）。 |
| VirGL 冷启动 | 离线复制已有 Ubuntu 系统盘和独立 UEFI 变量盘至新验收机，保留原系统盘。4 vCPU、8 GiB、WHPX `kernel-irqchip=off`、`virtio-vga-gl`、SDL OpenGL 已启动并显示 Ubuntu 桌面。 |
| GPU 证据 | QEMU 加载 `nvoglv64.dll` 和 Intel 图形驱动模块。两轮共 22 次采样均出现 RTX 4050 与 Iris Xe 的 3D 引擎计数器，3D 利用率均为 0%。实际客体渲染器和有负载时的性能待验证。 |
| 阶段 1 桌面 | Reims-Go v0.2.15 已在独立数据根启用 L3 驱动，但新建向导提示导入运行时。此轮 VirGL 已安装客体使用阶段 0 CLI 启动，不能计为阶段 1 界面验收通过。 |
| 用户操作 | 操作者确认改用独显优先的 VirGL 后，点击仍严重迟缓。随后手测点击延迟约 1–3 秒，无法正常使用。交互性能验收未通过。 |
| QMP 输入对照 | 独立 VirGL 副本中，QMP 查询确认客体 running，当前指针设备为 USB HID Tablet。直接注入键盘事件后可观察到 GNOME 总览和 Linux tty3 登录提示，证明部分客体输入及画面更新可达，但响应延迟仍存在。 |
| Venus 冷启动 | 另一独立副本使用 `virtio-vga-gl,blob=on,hostmem=4G,venus=on`、SDL OpenGL、4 vCPU、4 GiB 内存，进入 Ubuntu 桌面并显示文件管理器、GNOME 总览和终端。QMP 接收输入成功，但画面响应有延迟，终端中的渲染器查询未获得结果。实际 Vulkan 渲染和桌面可用性仍待验证。 |

## 2026-12-07 · WHPX 中断与交互延迟

用同一离线系统盘的独立副本，对比 QMP 注入控制台切换按键到 QEMU 画面出现变化的时间。两组均使用 WINQ-EMU Alpha 10、4 vCPU、4 GiB、VirtIO 2D 和 `-display none`，通过 QMP 定期取帧。该时间包含注入、切换及取帧开销。

| `kernel-irqchip` | 四轮结果 |
| --- | --- |
| `off` | 一次在 359 ms 捕获画面变化，三次在 8 秒内未捕获变化。 |
| `on` | 四次均捕获画面变化，耗时 236、542、359、529 ms。 |

以 `kernel-irqchip=on`、4 vCPU、4 GiB 和 VirGL SDL 启动可见桌面。QMP 点击文件管理器后，约 1.37 秒内的首次窗口截图已显示文件管理器，该时间含注入和截图开销。宿主 12 次采样观察到该 QEMU 进程在 RTX 4050 的 3D 引擎峰值为 2%。操作者在该桌面亲测并确认交互恢复流畅。结论适用于本机和该配置，后续结果见下节。

## 阶段 0 收尾复测

在 Windows 11 x64 上使用 WINQ-EMU Alpha 10（QEMU 11.0.0）、WHPX `kernel-irqchip=on`、4 vCPU、4 GiB、VirGL SDL 和 Ubuntu 24.04.5.1 的离线 QCOW2 副本。长测和持久化使用两个独立副本。诊断工具通过 Ubuntu 软件源下载到渲染验收副本，并以普通桌面用户解包运行。

| 项目 | 实测结果 |
| --- | --- |
| OpenGL | `glxinfo -B` 报告 `virgl (NVIDIA GeForce RTX 4050 Laptop GPU/PCIe/SSE2)`，证据覆盖本次桌面会话的 GLX 路径。 |
| Vulkan | 同一 VirGL 配置下，`vulkaninfo --summary` 枚举到 `llvmpipe (LLVM 20.1.2, 256 bits)`，属于软件渲染。Venus 专用配置的实际 Vulkan 渲染器仍待验证。 |
| 文件持久化 | 客体在 `/dev/vda2` 的 ext4 上生成并同步 1,048,576 字节文件。正常关机后，原 QEMU 进程退出，离线 `qemu-img info` 显示盘未标记为 dirty 且无 backing 文件。使用同一张盘无 ISO 冷启动，Linux `boot_id` 已改变，文件路径、大小和 SHA-256 与关机前保存于宿主的记录完全一致。 |
| 长时间运行 | 首轮在 15 分 58 秒观察到 QEMU 进程退出，采样中止，退出原因未能确认。第二轮连续采样 3,600.48 秒，共 118 个样本，最大样本间隔 38.20 秒，零异常，`completed=true`、`clean=true`。周期观察包含空闲时段，不能证明连续图形负载下的稳定性。 |
| 实体键盘 | 操作者在已安装的 Ubuntu 桌面终端用实体键盘输入 `echo PHYSICAL-7a9x` 并按 Enter，提交的截图显示输出 `PHYSICAL-7a9x`。已验证大小写、数字、连字符与回车。安装器输入框和其他键盘布局仍待验证。 |

## 运行时与介质

| 资产 | SHA-256 | 校验来源 |
| --- | --- | --- |
| WINQ-EMU-Alpha10-Setup.exe | `7a50aa4fac7a53ef911de2c9db756fbc0b2685dd5522f2a4591910c520f15fbe` | GitHub Release digest 匹配 |
| Ubuntu 24.04.5.1 Desktop amd64 ISO | `4da4a0c9035da8e68a59a838674f403f0a54472c78a83b4fb7f78d03588f85a7` | Ubuntu SHA256SUMS 匹配 |
| qemu-virgl-whpx v0.0.5 ZIP | `90b4db77173a1cf18d5494b1a8a9d31bd6dda58f32d781e11e6357d52e3e609e` | 本地实测，发布资产无独立摘要 |

Alpha 10 使用 `edk2-x86_64-code.fd` 与 `edk2-i386-vars.fd`。QMP `screendump` 使用 PPM 格式，该构建没有启用 PNG 截图。 [Alpha 10 资产](https://github.com/cmspam/winq-emu/releases/tag/alpha10) · [Ubuntu 校验清单](https://releases.ubuntu.com/24.04/SHA256SUMS) · [VirGL 备选资产](https://github.com/droidbakers/qemu-virgl-whpx/releases/tag/v0.0.5)
