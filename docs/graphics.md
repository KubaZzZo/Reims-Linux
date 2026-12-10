# 阶段 2 图形集成

Reims-Linux 的外部 L3 驱动支持 VirtIO 2D、OpenGL/VirGL 和实验性 Vulkan/Venus。运行时仍由 `runtime.json` 固定路径、QEMU/qemu-img 版本、EXE 和固件 SHA-256；不修改 Reims-Go、GPU 注册表偏好或宿主驱动，不增加第三方依赖。SDK 保持 `f080c634b995` 的公开接口。

## 三类证据与自动选择

`driver/show` 和 `driver/list` 的 `driver_data.graphics` 将三类证据分开：

| 字段 | 含义与边界 |
| --- | --- |
| `host` | Windows 当前 present、started 的物理显示类设备，包含 render-only 混合显卡的 PCI ID、设备实例、型号和已安装驱动版本。它不证明 QEMU 实际选择了该显卡。 |
| `runtime_declared` | 本次固定运行时的版本和 help 声明。它不证明 GPU 初始化成功，也不证明客体 API 或硬件渲染可用。 |
| `profile_evidence` | [PoC 实测记录](poc-results.md)中的历史配置证据。它不验证当前安装的驱动版本、当前 VM 或本次启动。 |
| `guest_validation` | 当前为 `not_checked_in_this_guest`。驱动没有 Guest Tools，也不把窗口、QMP 状态或截图提升为渲染验证。真实客体结果由[图形验收](graphics-acceptance.md)另行记录。 |
| `requested` / `selected` / `reason` | 用户请求、最近一次准备/启动选择和原因。停机修改设置后，`selected` 在下次启动前仍可能是上次尝试的模式。 |
| `health` / `failure_class` / `failure_reason` / `recovery` | 生命周期观察、具体故障或未知原因，以及下一步恢复方式。成功启动仍为 `qmp-running-rendering-unverified`；保留上次故障原因便于追查。 |

Windows 使用 SetupAPI `DIGCF_PRESENT`、ConfigManager `DN_STARTED`/problem 状态和只读设备软件注册表。它不依赖显示器附着：混合笔记本中未连接显示器的 NVIDIA 独显仍参与检测。断开、禁用、失败、非 PCI、软件/远程显示和不支持的虚拟显卡不作为自动加速候选。枚举最多 64 项，字符串和注册表读取使用固定上限，检查调用方取消；单个 Windows 原生系统调用本身不可被 Go 上下文中断。未知或不完整结果保守选择 2D。非 Windows 测试可注入同一检测接口。

L3 新 VM 默认 `gpu=auto`。只有以下条件同时满足才选择 VirGL：

- WINQ-EMU Alpha10，实际 QEMU `11.0.0`，`cpu=host`、`irqchip=on`、split OVMF、SDL。
- present/started 的物理适配器中有 PoC 已记录硬件 GLX 结果的 `NVIDIA GeForce RTX 4050 Laptop GPU`，且可读到已安装驱动版本。
- 固定运行时实际声明 VirGL。

其余自动选择 2D。GPU 型号匹配只允许复用历史 profile 策略，不保证当前驱动与 PoC 相同，也不宣称 QEMU 一定选中了该 GPU。其他型号可显式选择 `virgl` 后独立验收。`display=none` 的自动模式选择 2D，不要求 SDL 声明；显式 headless 加速模式仍保留请求并检查其设备声明，但不承诺无窗口 GL 上下文可用。

`gpu=2d|virgl|venus` 始终保留用户显式选择。缺少设备声明或参数初始化失败会报错，不静默改成另一个显式模式。Venus 仅对 WINQ profile 提供 `virtio-vga-gl,blob=on,hostmem=4G,venus=on`，永不被自动选择。历史 PoC 已验证 RTX 4050 上特定 Wayland Vulkan 应用，但这不构成通用 Vulkan、各桌面环境或浏览器兼容性保证。

当前 2026-12-10 Alpha10/QEMU 11.0.0、NVIDIA `31.0.15.3210`、Intel `31.0.101.3959` 的 X11 复测中，NVIDIA Venus 默认与 immediate present 对照均超时，未证实修复，明确排除在本轮支持保证之外。Intel Venus 的同一 180 帧应用在 NVIDIA 测试前后均完成，补有可见输出；这是特定设备/应用证据，不扩大为通用 Vulkan 保证。OpenGL/VirGL 的本轮渲染器为 Intel Iris Xe；NVIDIA 枚举和历史成功不能替代当前渲染通过。完整边界见[补充复测](graphics-acceptance.md#补充复测与重复性能对照)。

阶段 0 `reims-poc` 的 `auto` 仍为配置级预览策略，不执行 L3 的宿主设备检测；不要用它的预览结果推断 L3 最终模式。

## 1080p、缩放与兼容

新建 Alpha10/QEMU 11.0.0 VM 默认 4 vCPU、4096 MiB、`xres=1920,yres=1080` 和 `SDL_RENDER_SCALE_QUALITY=linear`。分辨率是 VirtIO 设备的初始模式提示，客体显示设置仍可更改；不是强制桌面布局或宿主窗口大小。保留 xHCI USB 键盘和绝对指针，不改变输入所有权，不注入常驻输入。`irqchip=on` 来自固定运行时配置，启动时不会私自迁移 `off`。

新增设置在停止后通过 `driver/set` 生效，清单的 create/settings schema 描述同样约束：

| 设置 | 值 |
| --- | --- |
| `display_width` / `display_height` | 同时为 0 保留运行时默认；否则宽 640–3840、高 480–2160。只对 Alpha10/QEMU 11.0.0 提供。 |
| `sdl_scaling` | `linear`、`nearest` 或空字符串。映射到 SDL2 的有效 `SDL_RENDER_SCALE_QUALITY` hint；主要作用于 SDL_Renderer 的 2D 缩放，不承诺改变 VirGL/OpenGL 的采样、DPI、帧节奏或响应时间。headless 不传该环境设置。 |
| `graphics_recovery` | `manual`（默认）或 `auto_2d`，含义见恢复部分。旧记录缺失此字段等价于人工恢复。 |

旧 VM 缺失新增字段时保持 0/空值，不增加分辨率参数或 SDL 环境覆盖，不迁移已有显式 GPU 模式、CPU、内存、固件或磁盘。首次创建时若显式设置任一分辨率字段，则必须提供完整有效尺寸对；不会自动补齐用户的一半设置。固定前端的 Linux settings UI 限制仍见[阶段 1 说明](stage1-driver.md)，新增 schema 不是新增完整桌面设置界面。

`irqchip=on` 的改善来自[已有实机测量和操作者反馈](poc-results.md)。1080p 初始提示和缩放设置是本阶段的配置实现；实际帧时间、输入延迟、GNOME/KDE/XFCE 和浏览器验收必须看独立记录，不能由这些默认值推算通过。

## 诊断与恢复

固定 Reims-Go broker 的 `SpawnManagedVMProcessWithRef` 未连接 QEMU stdout/stderr，且没有向插件返回进程退出错误。SDL、GPU、WHPX 或参数初始化错误可能完全丢失；`-D qemu.log` 不保证捕获这些错误。因此插件**不能保证自动识别 GPU 初始化失败或运行中 device loss**，也没有后台渲染健康监控。没有证据时记为 `unknown`/`startup-unconfirmed`，不猜测原因。

`graphics-diagnose` 是现有 SDK 的 `driver/invokeAction` 和 `command/invoke` 契约；可选 `symptom=black-screen|device-loss` 记录为 **operator-reported**。返回内容包括持久图形状态、现有安全检查允许的 QMP 执行状态、诊断说明和最多 64 KiB 的 `qemu.log` 尾部。日志信号可能属于旧启动或客体输入，分类只用于排障，绝不授权自动停机、重新 spawn 或降级。正常 `driver/logs` 继续保留准确启动参数、环境、探测、选择和故障日志。

缺失截图、全黑截图、`Display output is not active`、SDL 窗口或 `query-status=running` 都不足以判断客体挂死或 GPU 正常。诊断不发关机、输入、重置或强停命令。黑屏可能发生在固件、安装器、客体显示服务或尚未启用输出阶段，需结合客体日志、SSH 和实际应用观察。

安全恢复按以下顺序进行：

1. 保存 `driver/show`、`driver/logs` 和客体渲染器/应用错误。可以通过同一宿主会话调用 `graphics-diagnose` 记录用户观察。
2. 正常关闭客体并等宿主确认整个 VM job 与记录的进程都已退出。未知 spawn 结果、旧宿主权威、活的孤立进程或未确认身份都会阻止降级操作。
3. 调用停止后的 `graphics-downgrade`，或将 `gpu` 显式设置为 `2d`。动作只保存模式、恢复原因和日志，不创建新进程，不改系统盘、UEFI VARS、介质或所有权标记。
4. 单独启动，并通过客体实际行为复验。若仍失败，保留原始日志，检查非图形原因。

`graphics_recovery=auto_2d` 只授权 **gpu=auto 的后续显式 Start** 锁定使用 2D：必须先收到具体 GPU 初始化/device-loss 错误，且当前宿主确认 job 退出、记录的进程身份也已退出。锁定会跨越成功的 2D 启动和正常启停保持，因为 2D 成功不能证明加速路径已恢复；启动显式 GPU 模式会清除锁定，`graphics_recovery=manual` 则忽略锁定。单次启动不重试、不强停。通用 QMP 超时、WHPX/MMIO、介质、网络、黑屏报告和历史日志不能触发它。固定宿主通常不提供这些具体 GPU 错误，所以应预期使用人工恢复，不能把该策略宣传为已经具备自动运行中 device-loss 检测。显式模式永不因该策略改变；选择显式模式后重新启动会解除待处理的自动恢复。

SDK 动作示例（仅目标插件拥有的 VM）：

```json
{"vm_name":"ubuntu","action":"graphics-diagnose","params":{"symptom":"black-screen"}}
```

```json
{"vm_name":"ubuntu","action":"graphics-downgrade"}
```

清单同时贡献固定宿主支持的 `plugin run` 命令。CLI 是独立宿主进程，**先正常停止 VM 并退出桌面**，避免与桌面争用插件实例锁；不能通过另起 CLI 认领常驻桌面的运行租约：

```powershell
& $hostExe --data-root $hostRoot plugin run community.reims-linux graphics-diagnose name=ubuntu
& $hostExe --data-root $hostRoot plugin run community.reims-linux graphics-downgrade name=ubuntu
# 返回常驻桌面后再启动。
```

若旧宿主退出时仍留下租约，诊断仍可返回 broken/authority 信息和已有日志，但降级会拒绝。应人工核实旧进程退出后按既有离线恢复约定处理，不能删除租约来绕过未知进程结果。

## 构建与验收

所有临时、缓存和二进制输出保持在 `.debug/{tmp,cache,runs}`，不提交 VM 数据。源码检查：

```powershell
./scripts/stage1.ps1 check -Go 'D:/CodeTools/Go/go/bin/go.exe'
```

若该路径实际为旧 Go 启动器、通过 `GOTOOLCHAIN=auto` 选择 Go 1.26，`stage1.ps1` 的 `local` 设置会揭示旧版本；向 `-Go` 传入 `go env GOROOT` 所示的实际 1.26 工具链 `bin/go.exe`，运行相同检查。

独立只读检测无需打开 Reims-Go 或启动 VM：

```powershell
# 用上述实际 Go 1.26 工具链构建，并按 stage1.ps1 设置 TEMP/TMP/GOCACHE。
& $goExe build -o .debug/runs/reims-linux-driver.exe ./cmd/driver
& .debug/runs/reims-linux-driver.exe --graphics-host
```

真实图形、输入、缩放、帧时间和客体渲染器命令以[图形验收方法](graphics-acceptance.md)为准。记录 API 枚举、实际渲染、显示/输入和测量限制，分别标注每个桌面与浏览器。未取得客体实测的项目保持待验证；不自动开启实验 VA-API、修改 DLL、GPU 注册表偏好或声明通用视频硬解支持。
