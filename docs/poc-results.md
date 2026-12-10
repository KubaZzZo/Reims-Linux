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
| 视频硬件解码 | 见[后续复测](#2026-12-08--venus-与视频解码复测)。 |
| VMware 同机基线 | 操作者确认跳过。 |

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
| Vulkan | 同一 VirGL 配置下，`vulkaninfo --summary` 枚举到 `llvmpipe (LLVM 20.1.2, 256 bits)`，属于软件渲染。独立 Venus 配置的实测见下节。 |
| 文件持久化 | 客体在 `/dev/vda2` 的 ext4 上生成并同步 1,048,576 字节文件。正常关机后，原 QEMU 进程退出，离线 `qemu-img info` 显示盘未标记为 dirty 且无 backing 文件。使用同一张盘无 ISO 冷启动，Linux `boot_id` 已改变，文件路径、大小和 SHA-256 与关机前保存于宿主的记录完全一致。 |
| 长时间运行 | 操作者确认首轮在 15 分 58 秒时因误关虚拟机而中止。第二轮连续采样 3,600.48 秒，共 118 个样本，最大样本间隔 38.20 秒，零异常，`completed=true`、`clean=true`。采样包含空闲时段。 |
| 实体键盘 | 操作者在已安装的 Ubuntu 桌面终端用实体键盘输入 `echo PHYSICAL-7a9x` 并按 Enter，截图显示预期输出。阶段 1 的桌面终端已另行复测通过。现有截图覆盖桌面终端输入，早期安装器输入框的观察保留在上文。 |

## 2026-12-08 · Venus 与视频解码复测

在同一台 Windows 11 x64 宿主上，以 WINQ-EMU Alpha 10、WHPX `kernel-irqchip=on`、4 vCPU、4 GiB、SDL OpenGL 启动已安装 Ubuntu 的独立 QCOW2 副本。Venus 使用 `virtio-vga-gl,blob=on,hostmem=4G,venus=on`。另从该副本正常关机后的磁盘复制出默认 VirGL 对照，两个探针实例依次运行。

| 项目 | 实测结果 |
| --- | --- |
| Venus 设备枚举 | `vulkaninfo --summary` 枚举到 RTX 4050 Laptop GPU、Intel Iris Xe 的 Virtio-GPU Venus 设备，以及 `llvmpipe` CPU 软件设备。 |
| Venus 硬件 Vulkan 渲染 | `vkcube-wayland --gpu_number 0 --c 300 --width 480 --height 360` 选择 RTX 4050 的 Venus 设备，完成 300 帧并以 `0` 退出。结果覆盖该应用的 Wayland Vulkan 渲染。 |
| VA-API 视频解码 | 在客体普通用户目录解包 `vainfo`、libva 和 Ubuntu 的 Mesa VA 驱动及匹配的 Gallium 25.2.8。VirGL 和 Venus 启动配置下，`vainfo --display drm --device /dev/dri/renderD128` 都成功初始化 RTX 4050 对应的 VirtIO Gallium 驱动，仅报告 `VAProfileNone : VAEntrypointVideoProc`。没有任何编解码 profile 的 `VAEntrypointVLD`，因此未进入实际硬解阶段。 |
| Vulkan Video | Venus 实例的完整 `vulkaninfo` 以 `0` 退出，结果中没有 `VK_KHR_video_queue` 或 `VK_KHR_video_decode*`。当前配置未暴露客体 Vulkan 视频解码接口。 |

视频硬件解码在这一组运行时和客体配置上未通过。两台探针实例均正常关机并以 `0` 退出。

### VirGL VA-API 硬解诊断

WINQ-EMU Alpha 10 在 D3D11 视频后端初始化时检查 `WINQ_VAAPI`。该变量默认未设置，客体因此只看到 `VAProfileNone : VAEntrypointVideoProc`。在独立 Ubuntu 副本的 QEMU 启动环境中设置 `WINQ_VAAPI=1` 后，宿主成功初始化 D3D11 并公布视频能力，客体 `vainfo` 报告 H.264 Main、HEVC Main 等 `VAEntrypointVLD`。Venus 单独按扩展表向客体公布 Vulkan 扩展，其中没有启用 Vulkan Video。 [Alpha 10 视频初始化](https://github.com/cmspam/winq-emu-virglrenderer/blob/e80354b8f5a0dedc62374b905a181874682659cc/src/vrend/virgl_video_win32.c#L546-L562) · [Venus 扩展表](https://github.com/cmspam/winq-emu-virglrenderer/blob/e80354b8f5a0dedc62374b905a181874682659cc/src/venus/vkr_common.c#L17)

FFmpeg 6.1.1 使用 `/dev/dri/renderD128` 和 `-hwaccel_output_format vaapi`，通过 `hwdownload` 回读像素。用同一输入的软解输出作对照。两套客体 VA 驱动分别在普通用户目录解包，桌面继续使用系统 Mesa。

| 客体 VA 驱动与样本 | 实测结果 |
| --- | --- |
| Mesa 25.2.8，H.264 Main 与 Constrained Baseline | 四组样本各输出 120 帧。宿主反复报告 `vrend_clear_surface` 的 `Illegal surface 0`。回读帧与软解明显不同，平均 PSNR 约 5.1 dB。 |
| Mesa 24.0.5，H.264 Main 与全帧内 Baseline | 宿主到达 D3D11 解码器创建和逐帧处理。两组各输出 120 帧，但像素与软解不同，平均 PSNR 约 7.3 dB。 |
| Mesa 24.0.5，HEVC Main 640×368、30 fps、全 IDR | 首轮输出 120 帧。按实时速率重放三遍输出 360 帧，零解码错误。两轮各自的 NV12 硬解与软解输出 SHA-256 完全一致。重放期间 Windows 的 QEMU 进程 Video Decode 引擎利用率峰值为 8.88%。 |
| Mesa 24.0.5，普通 HEVC Main 与无 B 帧 HEVC Main | 两组各输出 120 帧。部分帧与软解一致，整段平均 PSNR 分别为 17.70 dB 和 16.71 dB。全 IDR 样本通过，帧间预测路径仍待定位。 |
| Mesa 24.0.5，VP9 Profile 2 与 AV1 Main | VP9 输出 120 帧，但平均 PSNR 为 5.13 dB。AV1 在回读时报 I/O 错误。宿主记录了 `SubmitDecoderBuffers` 返回 `0x80070057`。 |

通过的 HEVC 样本由 FFmpeg 的 `testsrc2` 和 `libx265` 生成，编码参数为 `-profile:v main -x265-params pools=2:open-gop=0 -force_key_frames 'expr:1' -bf 0 -pix_fmt yuv420p`。通用视频硬解验收仍未通过。浏览器零拷贝待验证。探针实例正常关机，QEMU 以 `0` 退出，离线 QCOW2 的 `dirty-flag` 为 `false`。

### Mesa 26.0 复测

使用同一独立 Ubuntu 24.04.5 副本和 WINQ-EMU Alpha 10，设置 `WINQ_VAAPI=1`。从 Ubuntu 26.04 官方快照提取 Mesa `26.0.3-1ubuntu1`、配套库和 FFmpeg `8.0.1-3ubuntu2`，仅在测试进程中装载。`vainfo` 确认 `/dev/dri/renderD128` 使用 Mesa 26.0.3 的 VirGL VA 驱动，公布 H.264 Main、High、HEVC Main 和 Main10 的解码入口。宿主没有再报告 `Illegal surface 0`。 [Ubuntu 软件源快照](https://snapshot.ubuntu.com/ubuntu/20260424T000000Z/)

| 输入 | `yuv420p` VA-API 回读与软解的逐帧比较 |
| --- | --- |
| H.264 Main，640×360，含 P/B 帧 | 360 帧均输出，从首帧起不匹配，0 帧与软解一致。 |
| HEVC Main，640×368，含 P/B 帧 | 以实时速率重放三遍，360 帧均与软解一致，零解码错误。 |
| HEVC Main，640×368，全 IDR | 以实时速率重放三遍，360 帧均与软解一致，零解码错误。 |

同一轮测试中，`hwdownload,format=nv12` 对三个样本均回读出全零像素。改用 `hwdownload,format=yuv420p` 后，HEVC 的帧内容通过校验。Windows 的 RTX 4050 Video Decode 引擎在两段 HEVC 的实时重放期间记录到该 QEMU 进程的活动，整轮采样峰值为 7.87%。当前结果覆盖 FFmpeg 的复制回读路径，H.264 输出和浏览器零拷贝仍待验证。

### H.264 首帧诊断与复测

沿用 Ubuntu 副本、Mesa 26.0.3 和 FFmpeg 8.0.1，通过 VA-API 下载 `yuv420p` 并逐帧比较像素摘要。Alpha 10 固定选择第 0 个 D3D11 decoder config。RTX 4050 在第 0 项返回 `ConfigBitstreamRaw=1`，即 H.264 long 格式，宿主仍提交 `DXVA_Slice_H264_Short`。首个 IDR 在宿主回读时已经是黑色。Intel Iris Xe 的第 0 项是 `Raw=2`，原版通过同一批样本。单独给位流增加 128 字节对齐后，RTX 4050 的四组样本仍有 0/300 帧与软解一致。 [Alpha 10 配置选择](https://github.com/cmspam/winq-emu-virglrenderer/blob/e80354b8f5a0dedc62374b905a181874682659cc/src/vrend/virgl_video_win32.c#L1102-L1131) · [FFmpeg 对 H.264 short 格式的判断](https://github.com/FFmpeg/FFmpeg/blob/n8.0.1/libavcodec/dxva2_h264.c#L195-L200)

以 Alpha 10 对应提交 `e80354b8f5a0dedc62374b905a181874682659cc` 构建独立测试 DLL。H.264 枚举 D3D11 配置并要求 `ConfigBitstreamRaw=2` 与 `DXVA_NoEncrypt`。RTX 4050 选中第 1 项。测试 DLL 使用 LLVM MinGW，启用 VirGL、EGL 和视频，构建时关闭 Venus，并补齐 QEMU 使用的 DXGI 导出。

| 运行时和样本 | 与软件解码逐帧一致 |
| --- | --- |
| 原版 Alpha 10，Intel Iris Xe，四组 H.264 | 300/300 |
| 修正配置选择，RTX 4050，H.264 Main 640×360，含 P/B 帧 | 120/120 |
| 修正配置选择，RTX 4050，H.264 Main、High、Constrained Baseline 640×368 | 各 60/60 |
| 修正配置选择，RTX 4050，H.264 High 1920×1080，30 fps，四切片，含 P/B 帧 | 180/180 |
| 修正配置选择，RTX 4050，HEVC Main 640×368，含 P/B 帧 | 120/120 |

Windows 在修复版测试期间记录到 RTX 4050 为该 QEMU 进程执行 Video Decode，峰值 14.33%。本轮覆盖 `yuv420p` 复制回读，NV12 和浏览器零拷贝未重测。修复在本机实验运行时中验证，尚未进入 Reims-Go 发布运行时。

## 运行时与介质

| 资产 | SHA-256 | 校验来源 |
| --- | --- | --- |
| WINQ-EMU-Alpha10-Setup.exe | `7a50aa4fac7a53ef911de2c9db756fbc0b2685dd5522f2a4591910c520f15fbe` | GitHub Release digest 匹配 |
| Ubuntu 24.04.5.1 Desktop amd64 ISO | `4da4a0c9035da8e68a59a838674f403f0a54472c78a83b4fb7f78d03588f85a7` | Ubuntu SHA256SUMS 匹配 |
| qemu-virgl-whpx v0.0.5 ZIP | `90b4db77173a1cf18d5494b1a8a9d31bd6dda58f32d781e11e6357d52e3e609e` | 本地实测，发布资产无独立摘要 |

Alpha 10 使用 `edk2-x86_64-code.fd` 与 `edk2-i386-vars.fd`。QMP `screendump` 使用 PPM 格式，该构建没有启用 PNG 截图。 [Alpha 10 资产](https://github.com/cmspam/winq-emu/releases/tag/alpha10) · [Ubuntu 校验清单](https://releases.ubuntu.com/24.04/SHA256SUMS) · [VirGL 备选资产](https://github.com/droidbakers/qemu-virgl-whpx/releases/tag/v0.0.5)


## 2026-12-10 补充复测边界

当前 Alpha10/QEMU 11.0.0 的 NVIDIA Venus 默认和 immediate present 两轮有界样本均超时，明确排除在本轮支持保证之外；Intel 180 帧应用前后均完成，补有无遮挡画面。四套各六页重复性能对照保留逐帧和负载，KDE 仍有长帧，GNOME 旧 1515 ms 未复现不等于修复，未证明稳定 60 fps。显式添加 720p 模式后的两次分辨率往返，以及 2D 活动浏览器期间的 SDL 缩放通过；VirGL 同步缩放、DPI、实体输入到光子及真实 GPU 丢失未测。固定宿主局部 SDL 初始化失败后停机降级、同盘 2D 恢复及持久文件验证完成；额外 harness 的遗留租约经精确授权清理，修正后的真实 API 补测确认运行中拒绝降级、正常退出后清除租约。最终恢复 gpu=auto 与 SSH 2226，无租约或套接字，离线磁盘检查零错误且 dirty/corrupt=false。详见[重复采样及证据](graphics-acceptance.md#补充复测与重复性能对照)。
