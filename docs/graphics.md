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

2026-12-10 原固件下 NVIDIA Venus 的默认与 immediate present 超时已有后续根因：共享 GPU BAR 被 UC MTRR 覆盖。2026-12-11 固件补丁已在两卡 X11/Wayland 隔离验证，本轮受控合并运行时也完成 NVIDIA X11 可见画面和冷启动复验；稳定安装未替换。当前实际 OpenGL/浏览器渲染器仍为 Intel Iris Xe。特定应用与正确画面不等于通用 Vulkan 或流畅度保证，P2 长帧尚未修复，详见[最新诊断](stage2-frame-pacing-2026-12-11.md)。

阶段 0 `reims-poc` 的 `auto` 仍为配置级预览策略，不执行 L3 的宿主设备检测；不要用它的预览结果推断 L3 最终模式。

## 受控图形 DLL 摘要

WINQ Alpha10/QEMU `11.0.0` 配置可显式增加可选 `graphicsDLLs` 对象，绑定经过路径解析的 QEMU EXE 同目录中已存在的三个图形 DLL。对象必须同时包含以下三个大小写精确匹配的文件名，每个值均为该文件的 64 位十六进制 SHA-256 摘要，摘要允许大写或小写。

```json
{
  "graphicsDLLs": {
    "libvirglrenderer-1.dll": "填写该 DLL 的完整 64 位 SHA-256 摘要",
    "libepoxy-0.dll": "填写该 DLL 的完整 64 位 SHA-256 摘要",
    "SDL2.dll": "填写该 DLL 的完整 64 位 SHA-256 摘要"
  }
}
```

示例中的摘要说明文字必须替换为真实摘要。该字段只接收固定文件名和摘要，不提供路径覆盖。空对象、`null`、缺项、额外项、非摘要值、错误摘要、缺失或空文件、目录以及 DLL 符号链接或路径重定向均会被拒绝。配置属于其他 profile 或 QEMU 版本时也拒绝此字段。校验覆盖所有图形模式，包括 2D，避免切换模式时绕过显式绑定。

正常 `reims-poc boot` 预览和 `probe` 会在调用运行时前校验摘要。实际启动通过 VM 锁内的 `Config.Validate` 重新读取三个 DLL 并校验，L3 driver 的 Create/ValidateCreate、Set/ValidateSet 和 Start 复用同一校验逻辑。未添加字段的存量配置保持原有行为，因此仍不提供 DLL 摘要保护。显式摘要验证仅覆盖这三个 DLL 在校验时的内容，不保证 Windows 加载器的全部传递依赖，也不提供校验后到加载前的文件锁定。

该机制不安装或替换 DLL，不更改既有配置，也不继承其他构建的实机验收结果。准备交付的每组 DLL 仍须按最终摘要独立完成实机验收。

## 受控共享 BAR 固件

可在固定 WINQ Alpha10/QEMU 11.0.0 的 split `firmware` 中显式增加 `gpuSharedBAR: {code, codeSHA256}`，参考[完整配置](../configs/winq-emu-cache.example.json)。`code`/`codeSHA256` 仍保存原固件 CODE，`vars` 仍是原模板身份。补丁 CODE 必须为另一个经过 SHA-256 校验、大小与原 CODE 相同的普通文件；不能放进 VM 数据目录。

只有最终模式为 `venus` 时，计划才使用补丁 CODE 并发送 `opt/reims/virtio-gpu-shmem-cache=1`。VirGL、2D 和默认自动模式保留原 CODE；最终宿主策略由 Venus 切走时也撤销该开关。新字段不改变 `vm.json` 的原固件身份，不重建 VARS。停机后移除 `gpuSharedBAR` 即回到原 CODE；不覆盖 VM 的 `vars.fd`。配置缺字段时原行为保持，显式配置产物损坏会在启动前报错。

补丁及边界见[EDK2 说明](../patches/edk2/README.md)。本轮用独立运行时和正常 PoC 预览生成计划，再由隔离补丁 Broker 启动同盘；生产常驻 L3 安装路径尚未部署验收。H.264 补丁、启用 Venus 的构建要求和当前 Intel VA-API 范围见[视频补丁说明](../patches/virglrenderer/README.md)。

## 时间线与设备身份

`stage2-clock.py` 在已认证 SSH 连接上采样宿客偏移区间，Windows 使用精确系统时间，保留原始交换、误差和总超时失败；采集前后都要校准并核对同一 boot ID。`stage2-fences.py` 按 vdev/vq/seqno 配对 guest 命令，再按 fence ID 关联带时间戳的 QEMU trace，保留未配对项、重复和丢失记录。宿主段包含渲染器、轮询及调度，不能解释成纯 GPU 时间。

`vulkan-devices.py` 枚举 vendor/device/UUID、有效 LUID 和当前临时索引。选择时要求身份唯一，不按固定索引，也不合并相同 UUID 的条目。Mesa 25.2.8 Venus 用 vendor/device 合成 UUID 并清空 LUID，本机四个 Intel 条目因此无法在来宾中唯一选择，工具会拒绝并保存证据；NVIDIA 唯一身份可使用。`stage2-vulkan-visible.py` 仍核对 vkcube 自身的实际选卡输出，并要求人工核对截图。复制探针时须同时复制 `vulkan-devices.py`、`vulkan-probe.py` 和 `stage2-repeat.py`。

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
