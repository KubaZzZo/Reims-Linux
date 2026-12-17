# 阶段 1 外部 Linux 客体驱动

源码提供 Windows x64 L3 Sidecar、清单与基础 VM 管理，采用 `community.reims-linux` 插件和 `community.driver.reims-linux` 驱动标识，运行时为 `external`。当前已通过 Ubuntu ISO 启动和已安装客体冷启动的[桌面真机验证](#桌面真机验证)。

## 固定来源与构建

`go.mod` 固定 [Reims-Go v0.3.1-alpha.3](https://github.com/Nwflower/reims-go/tree/cf3566f153053d51eb10554256d77a413bd2ead2)（`cf3566f15305`）。`go.sum` 记录模块校验值。驱动通过公开的 `pkg/pluginsdk` 接入宿主，测试使用 `pkg/drivertest`。SDK 和协议包只依赖标准库，宿主 GUI 依赖不进入插件二进制。

2026-12-17 同步时，上游 `main` 与该预发布标签一致，比原固定提交 `f080c634b995` 新 50 个提交。两版的插件 API 均为 `1.3.0`，保留现有清单兼容范围。[宿主输出补丁](../patches/reims-go/README.md)和 [Ubuntu 开发驱动补丁](../patches/reims-go/ubuntu-fixture/README.md)继续按各自的原始基线复现。下文历史验收记录对应当时测试的宿主版本。

最低 Go 为宿主要求的 **1.26.0**。本机缓存 1.25.13 和旧 GOROOT 1.23.6 不能混用。构建脚本显式设置所选 Go 的 GOROOT，并把临时目录和编译缓存放入本项目 `.debug`。

```powershell
# 使用已经安装的 Go 1.26.0 或更高版本：
./scripts/stage1.ps1 check -Go 'C:/path/to/go/bin/go.exe'

# 本次任务下载的官方 Go 1.26.0：
./scripts/stage1.ps1 check -Go './.debug/cache/go1.26.0/go/bin/go.exe'

# 生成只有清单和 Sidecar 的开发目录；提供宿主时还运行真正的 pack。
./scripts/stage1.ps1 package -Go './.debug/cache/go1.26.0/go/bin/go.exe' `
  -HostExe './.debug/runs/stage1-host/reims-go-v0.2.15-windows-amd64.exe'
```

本次工具链来自 `https://go.dev/dl/go1.26.0.windows-amd64.zip`，SHA-256 为 `9bbe0fc64236b2b51f6255c05c4232532b8ecc0e6d2e00950bd3021d8a4d07d4`，已与 `https://go.dev/dl/?mode=json&include=all` 中对应文件的官方值核对一致。此机器系统代理与 Go 环境代理不同，直接访问模块代理曾超时；使用本机既有 HTTP 代理后成功拉取精确模块，未绕过 Go 校验。

## 安装与开发入口

宿主支持根目录含 `plugin.json`、`SHA256SUMS` 的 ZIP，安装位置为 `plugins/pkgs/<id>/<version>/`。`plugin pack` 负责生成校验清单；开发链接需要清单、`bin/reims-linux-driver.exe` 与 `ui/tools.html`。脚本每次创建新的打包目录，避免把 `.debug`、运行时、介质或测试夹具收入归档。当前未提供签名密钥、未发布市场、未替项目选定许可证。

```powershell
$hostExe = 'C:/path/to/reims-go.exe'
$hostRoot = 'C:/ReimsLab'  # 单独的宿主数据目录，建议使用短路径。
$pluginFolder = 'C:/path/to/stage1-package-...'

# 以下由操作者选择目标数据目录后执行，启用会批准原生执行及清单权限。
& $hostExe --data-root $hostRoot plugin link $pluginFolder | Out-Host
& $hostExe --data-root $hostRoot plugin enable --approve-high-risk community.reims-linux | Out-Host
& $hostExe --data-root $hostRoot plugin list | Out-Host
```

清单按宿主实际字段使用 `schema: 1`、SemVer `0.2.0`、`engines.pluginApi: >=1.3.0 <2.0.0`、`platforms: [windows-x64]`、`entry.sidecar` 与 `contributes.guestDrivers`。通过 `vm.toolbar` 菜单打开[配套管理窗口](../cmd/reims-tools/README.md)，使用 `ui:slot`。其余权限为 `driver:vm`、`process:spawn`、`vm:control`、`fs:plugin_data`、`fs:vm_dir` 和 `vm:read`。`vm:control` 是 Broker 强制停止 VMRef 的实际授权要求。

### 主页工具入口

启用插件后，在主页侧栏「资源 → Linux 工具」中点击「打开管理窗口」。即使没有选中虚拟机也可打开。侧栏视图和原有虚拟机菜单共用 `linux-manager` 命令及 `ui:slot` 权限。打开视图不会自动启动程序。请按[配套管理窗口说明](../cmd/reims-tools/README.md)另外安装同批的五个文件。

上游 `cf3566f15305` 的 `registry_reconcile.go` 从 `contributes.views` 注册视图，`GetPluginUIContributions` 返回当前列表。`usePluginViews.ts` 将 `location=sidebar` 的视图交给 `Sidebar.tsx`，选中后由 `PluginViewHost` 和 `PluginPanelFrame` 加载沙箱页面。清单使用包内完整路径 `ui/tools.html`，兼容直接透传路径的 `f080c634b995` 和会补齐 `panelDir` 的新版宿主。按钮通过 `PanelBridgeCall` 发送 `command.invoke`，宿主检查权限并转发为 Sidecar 的 `command/invoke`。主页传空参数，虚拟机菜单传 `vm`。

使用 Node.js 22 运行 `node --test scripts/test-linux-tools.mjs`，检查清单、重复加载、命令参数、响应匹配和超时重试。实际宿主复测时可禁用并重新启用插件，确认侧栏入口消失后只恢复一个，打开页面和切换语言均不启动程序，按一次按钮只启动一个管理进程。

## 运行时与数据目录

握手 `dataDir` 是唯一可写数据根。标准宿主布局为 `<hostRoot>/plugins/data/community.reims-linux/`，每台 VM 位于其 `vms/<name>/`。清单 `vmRoots` 按宿主 DataRoot 相对路径声明相同位置。禁止任意 `dir`、导入已有磁盘或 PoC VM；显式 `dir` 只能恰好等于该 VM 的私有目录。名称限制为 1–48 位小写 ASCII 字母、数字、下划线或连字符，拒绝 Windows 设备名。

在插件私有数据根准备 `runtime.json`，结构沿用[阶段 0 文档](poc-cli.md)和已有两个 profile 模板。所有 EXE、固件、可选 ROM 目录都是经过校验的绝对路径；两个 EXE 与固件模板固定 SHA-256 和实际 QEMU 数字版本。该 JSON 不含密钥。也可通过创建 schema 的 `runtime_config` 指定外部绝对 JSON 路径；空值选择私有数据根内的默认文件。运行时和 ISO 输入必须在 VM 目录之外。

启动前复用 PoC `PreparePlan`：先解析运行时配置与设置，再在 VM `.lock` 内验证运行时哈希、ISO 期望摘要与 ISO9660 标识、版本、WHPX/SDL/GPU 静态声明、固件身份、独立 QCOW2 头和 `qemu-img info`。启动参数直接使用本次锁内准备返回的计划；一次停止状态的 Start 只计算一次 ISO 摘要，不复用其他请求的校验结果。combined 固件使用每台 VM 的可写副本，split 使用固定只读 CODE 和独立 VARS。保留 USB xHCI、`usb-tablet` 与 `usb-kbd`。新 VM 可以先创建未安装空盘；手动安装建议在桌面创建时就填好 ISO，因为固定宿主尚无通用的 Linux 后续介质附加界面。已经完成准备的 VM 若磁盘丢失会拒绝重建，防止把丢盘错误伪装成新空盘；该要求在锁内验证和实际创建分支都生效，包括磁盘在运行时探测期间消失的情况。

注册表为 `driver.json`、独立所有权令牌 `.reims-linux-owner` 以及宿主 `.reims-go-driver` 标记；每次写注册表先同步临时文件，再原子替换。PoC `vm.json` 保留固件身份。已有注册表损坏、外来标记、链接、重定向目录、多硬链接可写文件均拒绝。插件实例持有操作系统文件锁，崩溃自动释放；磁盘准备另外沿用 PoC `.lock`，中断遗留锁要求人工核查。

插件仅对自己的握手私有数据根设置当前账户与 SYSTEM 的可继承 DACL，VM 及 QMP 套接字继承该权限。L3 本身仍以当前账户运行；目录 ACL 不隔离同账户恶意程序，也不改变宿主对 L3 的完整权限提示。

## 命令与设置

**日常运行使用同一个常驻桌面进程。** 开发链接并准备 `runtime.json` 后，用单参数形式 `--data-root=<path>` 启动同一数据根的桌面。CLI 使用空格分隔的 `--data-root <path>`。

```powershell
& $hostExe "--data-root=$hostRoot"
```

在桌面新建 VM，选择 **Linux (QEMU/WHPX)**，填写小写实例名、运行时 JSON 路径（留空使用默认值）、CPU、MiB 内存、GiB 磁盘、ISO 和可信期望 SHA-256；保留新的默认 `gpu=auto`、`display=sdl`、4 vCPU、4096 MiB，按需指定回环 SSH 端口。点击创建后从 VM 页启动，手工完成安装，随后在同一桌面正常关闭客体。以后从该桌面启动、正常关机、显式强停或重启，不把相互独立的短命 CLI 当成同一个 VM 管理会话。

以上入口已按固定源码核对：`frontend/src/lib/guestDrivers.ts` 的 `eligibleGuestDrivers` 允许 `runtime_kind=external`，不要求激活 macOS runtime；`App.tsx` 的 `loadWizardDrivers` 使用该过滤结果。`CreateWizard.tsx` 为非 macOS 驱动渲染 `create_schema`，`SchemaForm.tsx` 只把用户编辑的键放入 `driverOpts`，显示的默认值不会自动全部写入请求。默认设置因此也在驱动中实现。ISO 和哈希都是普通文本框，第三方驱动没有这里的原生文件选择器；未填写时可能省略键，手动清空则传空字符串，两种空值均支持。运行时路径空字符串同样回落到默认配置文件。

**固定前端尚未渲染外部驱动的 `settings_schema`。** 它虽然出现在 ListDrivers 的数据模型里，但 `SettingsModal.tsx` 编辑 macOS 专用 detail，`App.tsx` 的侧栏设置入口直接拒绝非 macOS 驱动，`VMPage.tsx` 的设置按钮也仅面向 macOS。清单 settingsSchema 是已有后端/RPC 契约描述，不能声称用户已经能在桌面调整 Linux 全部设置。现有 CLI 支持停止后的 CPU/内存和 gpu 设置，不支持通用 ISO 附加、SSH 或 display 标志。后端 `driver/set` 能处理这些字段，但本插件未另附交互设置界面。

**安装后移除 ISO 有实际可用的宿主入口：`vm eject`。** 本插件实现通用 `driver/invokeAction` 的 `action=eject`，仅允许停机，同时清空 ISO 与哈希。宿主 `App.EjectInstaller` 与 CLI 都路由到该动作；固定前端未给 Linux VM 暴露可靠的介质按钮，因此使用以下明确的离线步骤：

1. 在桌面中正常关闭该 VM，确认停止；完全退出同一数据根的桌面（包括托盘）。不要在 VM 仍运行时退出宿主。
2. 运行以下 CLI 命令，再查看列表中该 VM 的 `phase` 为 `normal`。
3. 重新用 `--data-root=<path>` 打开同一桌面数据根，从 VM 页启动；驱动不再附加 ISO，使用系统盘启动。`normal` 表示配置已卸载介质，不证明安装成功。

```powershell
& $hostExe --data-root $hostRoot vm eject --driver community.driver.reims-linux ubuntu | Out-Host
& $hostExe --data-root $hostRoot vm list | Out-Host
& $hostExe "--data-root=$hostRoot"
```

若桌面仍在托盘，CLI 可能竞争宿主/插件实例锁；应先按上面的停机退出顺序处理。`eject` 不会热拔盘，也不会先强停 VM。安装后介质移除测试已通过真正宿主 CLI；后续重新附加其他 ISO 仍需宿主调用 `driver/set` 的集成入口，当前普通桌面和 CLI 没有完整配置 UI。

下列 CLI 仅用于桌面完全退出后的停机配置或创建空 VM，不用于日常启停。宿主 CLI 创建支持 `cpus`、`memory`、`disk_size`，没有通用 ISO 标志。插件将 `memory=4G/4096M` 映射为 MiB，将 `disk_size=64G` 映射为 GiB；桌面或 RPC schema 使用显式整数 `memory_mib`、`disk_gib`。先准备默认 `runtime.json` 后可运行：

```powershell
& $hostExe --data-root $hostRoot vm create --driver community.driver.reims-linux `
  --cpus 4 --memory 4G --disk-size 64G ubuntu | Out-Host
& $hostExe --data-root $hostRoot vm list | Out-Host
& $hostExe --data-root $hostRoot vm set --driver community.driver.reims-linux `
  --cpus 6 --memory 8G ubuntu | Out-Host
```

创建 schema 定义运行时、CPU、内存、磁盘、ISO、图形、显示、SSH 和开发端口。后端允许停机后修改 CPU、内存、ISO、GPU、显示和端口。磁盘大小与运行时配置路径在创建时固定。`driver/show` 在 `driver_data.settings` 返回持久化设置，固定前端尚未提供完整 Linux 设置界面。

## 阶段 3 开发端口

新建虚拟机的 `port_forwards` 字段接受逗号分隔的 TCP 映射，顺序为 Windows 端口、冒号、Linux 端口。默认留空。示例 `18080:8080,15173:5173` 可从 Windows 访问 `http://127.0.0.1:18080` 和 `http://127.0.0.1:15173`。来宾服务须监听虚拟网卡地址，单独监听来宾 127.0.0.1 的服务无法接收此类流量。

仅监听宿主 IPv4 回环地址。同一台 Windows 上的其他本地程序也能连接，服务仍需自行鉴权。最多 32 条、共 1024 字节，宿主端口 1024–65535，来宾端口 1–65535。宿主端口不能与本驱动其他虚拟机或 SSH 端口重复。启动前检查占用，端点列表不保证服务已就绪。

已有虚拟机在停机状态下可通过 driver/set 修改。使用独立宿主 CLI 前先正常停止虚拟机并退出桌面宿主，以免争用实例锁。以下两条命令分别替换全部开发端口和关闭开发端口，SSH 设置保持不变。下一次启动生效。旧版驱动严格解析记录，回退前请用新版清空映射。

~~~powershell
& $hostExe --data-root $hostRoot plugin run community.reims-linux dev-ports name=ubuntu 'ports=18080:8080,15173:5173'
& $hostExe --data-root $hostRoot plugin run community.reims-linux dev-ports name=ubuntu ports=off
~~~

~~~json
{"method":"driver/set","params":{"name":"ubuntu","changes":{"port_forwards":"18080:8080,15173:5173"}}}
~~~

## ISO 附加和卸载

ISO 附加要求绝对路径、官方期望 SHA-256、非空普通文件、`.iso` 后缀和 ISO9660 标识；卸载须同时设置 `iso` 与 `iso_sha256` 为空。示例为宿主传入的 JSON-RPC 方法参数，不是新增宿主 CLI 标志：

```json
{"method":"driver/set","params":{"name":"ubuntu","changes":{"iso":"C:/ISO/ubuntu.iso","iso_sha256":"<publisher-sha256>","ssh_port":2223,"display":"sdl"}}}
```

```json
{"method":"driver/set","params":{"name":"ubuntu","changes":{"iso":"","iso_sha256":""}}}
```

`phase` 由当前介质配置推导为 `installer` 或 `normal`，不猜测安装是否完成。新 VM 的 `gpu` 默认 `auto`。阶段 2 在原 WINQ Alpha10/QEMU `11.0.0`、CPU 恰为 `host`、`irqchip=on`、split OVMF、SDL 条件上，增加 present/started 物理 GPU、已安装驱动和实际运行时声明检查；只有匹配历史 PoC RTX 4050 型号与 VirGL 声明才选 VirGL，其他或未知结果选择 2D。`display=none` 的 auto 必选 2D。`driver_data.graphics` 和日志记录选择及原因，`driver_data.settings.gpu` 保留用户偏好。显式模式不静默改变，自动模式永不选实验 Venus。完整证据边界、1080p 设置与恢复策略见[阶段 2 图形说明](graphics.md)。

本机历史确认流畅的组合为 4 vCPU/4096 MiB、host CPU、WHPX irqchip on、VirGL SDL OpenGL、split OVMF 与 USB HID；人工响应改善不等于完整 GPU 性能验收。Windows 针对 QEMU EXE 的高性能 GPU 首选项曾由操作者配置；插件只读设备驱动身份，不修改 GPU 注册表策略，不做 GPU 直通，也不迁移已有 VM。

已有 VM 保存的显式 `gpu=2d/virgl/venus` 不因升级自动改变。若要改为 auto，先从常驻桌面正常关机并完全退出（包括托盘），再运行固定宿主已经支持的停止后设置命令，然后重开同一桌面数据根：

若该 VM 的 `driver_data.settings.runtime_config` 实际引用的 **WINQ Alpha10** JSON 仍为 `irqchip=off`，先在上述停机退出后，于**原配置路径**仅将 `irqchip` 字段改为 `on`；其他版本、CPU、split 固件等仍须符合上面的测试组合，才会选择 VirGL。否则单独 `vm set --gpu auto` 仍会选 2D，因为 CLI set 只改 GPU 偏好，不改运行时 JSON。旧 `qemu-virgl-whpx-v0.0.5` profile 则继续保留 `irqchip=off`，不要套用 WINQ 的切换步骤。本项目不会自动编辑或迁移任何已有运行时配置。

```powershell
& $hostExe --data-root $hostRoot vm set --driver community.driver.reims-linux --gpu auto ubuntu | Out-Host
& $hostExe "--data-root=$hostRoot"
```

`--gpu 2d` 或 `--gpu virgl` 可明确覆盖；CLI 命令只更改 GPU 偏好，不改 VM 固件身份、运行时配置路径、irqchip 或 Windows 首选项。创建 schema 和后端 settingsSchema 都提供 auto，固定前端后续设置仍受上述未渲染 Linux settingsSchema 的限制。

显示可选 `sdl` 或 `none`。网络固定用户态 NAT；SSH 转发默认禁用，显式端口范围 1024–65535，并固定为 `127.0.0.1:<port>-:22`。插件注册表中端口唯一，启动前检查外部占用；检查与 QEMU 绑定间仍有 OS 竞争窗口，实际绑定失败会在 QMP 就绪检查中显式报错。不会安装 SSH 服务，也不会探测凭证或把端口存在当作客体就绪。

固定宿主 `f080c63` 的 Windows VM spawn 使用 `HideWindow=true`；协调会话在真实 WINQ Alpha10 进程上观察到首个 SDL 窗口也被隐藏，宿主只枚举可见窗口的聚焦逻辑因而找不到客体窗口。插件为新启动的 `display=sdl` 进程传入 `-name reims-linux-<VM名>`，安全 ASCII 名称不含 QEMU 选项分隔符，并将此名称记录在本次宿主管理租约的可选 `display_name` 字段。QMP `query-status=running` 后再次按 VMRef 确认宿主管理状态，再最多等待三秒恢复首个显示；失败返回诊断与 `run-*.log` 路径，进程与租约保留，下一次 Start 重试同一进程。

窗口标题依据 [WINQ QEMU 固定源码 `2ce303cf` 的 `ui/sdl2.c`](https://github.com/cmspam/winq-emu-qemu/blob/2ce303cfbbc8b0e4a7a3c66e27a094a980426d73/ui/sdl2.c)：`sdl_update_caption` 使用 `QEMU (%s-%d)%s`，显示编号来自 `scon->idx`。该提交为 Alpha10 发布时已存在的 QEMU 源码，发布说明固定 QEMU 11.0.0；标题规则另与协调会话命名 PoC 的 `QEMU (Ubuntu input test virgl-0)` / `-1` 观察相符。源码没有用于绕过宿主 Win32 startup 隐藏状态的 SDL 显示选项，本次保留固定 EXE 与 Broker 入口。

恢复使用 Win32 `EnumWindows`，只读取租约 PID 的窗口；要求持续持有的查询进程句柄仍存活、创建时间与租约完全一致、类名为 `SDL_app`、标题恰好为 `QEMU (reims-linux-<VM名>-0)`。仅对该隐藏首窗调用一次 `ShowWindowAsync(SW_SHOWNOACTIVATE)`，然后确认可见；不抢焦点、不恢复已最小化窗口、不揭露 `-1` 辅助控制台、不遍历其他进程或子进程树。已可见首窗保持原状，允许固定 SDL 的三种精确键盘捕获提示后缀；同一 PID 出现多个精确候选、进程退出或身份变化都拒绝恢复。`display=none` 不命名、不操作窗口；旧租约缺少 `display_name` 时保守跳过，须正常停止后再从新进程获得命名窗口。非 Windows 实现保持无窗口操作；这些保护不构成对同账户恶意进程的安全隔离。

协议实现 `driver/list`、`show`、`validateCreate`、`create`、`validateSet`、`set`、`start`、`stop`（`force`）、`delete`（`keep_files`）、`phase`、`logs`。`logs.serial` 分别读取有界串口日志或准备/QEMU 日志。`driver/invokeAction` 支持 `restart`、停止后的 `eject`，以及阶段 2 的 `graphics-diagnose` 和停止后的 `graphics-downgrade`；后两项也通过清单命令与 `command/invoke` 供 `plugin run` 调用。宿主 GUI 的通用重启本来就执行正常 Stop 后 Start，无需发明 `driver/restart`。对非空启动 intents、未知设置和动作均明确报错，未声明快照、克隆、扩容、挂起、Guest Tools、cloud-init、hosted、宿主 QMP 控制台或控制台输入能力。

`host/vm.finishInstall` 自动移除运行中介质的路径尚未实现；请使用上面的正常关机、离线 `vm eject` 与重新打开桌面流程。不能把本插件的 `driver/invokeAction: restart` 描述为已经新增了宿主 CLI `vm restart` 子命令。

## 进程、QMP 和异常恢复

QEMU 只经 `SpawnVMProcessWithRef` 启动，查询和强停分别使用 `IsVMProcessRunningByRef` 与 `StopVMProcessByRef`，从不按裸 PID 杀进程。进程属于宿主 per-VM job，Sidecar 退出不会杀 VM。启动前先持久化未完成租约，收到宿主响应后记录 PID；RPC 断开导致 spawn 结果不明时保留租约和数据，防止重复启动或删除。

固定 SDK 将真正收到的 RPC 错误解码成 `*pluginsdk.Error`，与超时、流写入或结果解码错误有区别。仅 `-32601`（方法未分派）和 `-32602`（参数解码拒绝）能证明未执行 spawn；插件还要求宿主按 VMRef 确认无进程且本地无 socket，才清除这次 pending 租约，允许重试。通用 `-32000` 即使文本写着“拒绝”也不解析或猜测其副作用，继续保留 pending 租约。已有 Broker 进程的 Start 重试也必须重新通过 QMP greeting/协商和 `query-status=running`，不会仅因进程存在而返回成功，也不会再创建进程。

固定宿主授权 `host/vm.spawn` 或 `host/vm.stop` 时，会经 `Broker.Authorize → Registry.Info → PluginInUseChecker` 同步重入 `driver/list`。空闲清单保留宿主进程查询、QMP 状态和已退出租约的协调清理；外国宿主租约、结果未知的 pending spawn 与宿主遗失仍存活原进程的租约保留既有 broken 诊断，不因记录中有 PID 就改为 running。宿主确认仍拥有 VM job 时，即使父进程已退出或 PID 被复用，仍报告 running，但未核对原进程创建身份时省略 PID 和 QMP。生命周期操作或另一轮查询持锁时，重入与并发清单改为读取独立保护的本地注册记录，不等待操作锁，不反向调用宿主、进程身份探测或 QMP，始终省略 PID。过渡状态只覆盖真实操作目标，普通详情或验证调用不添加操作状态或占位实例。实际 Create 在昂贵的首次验证前保留合法目标的 starting 占位；创建发布、回滚、删除收尾和 keep_files 脱离均保护目标直到解锁，Stop/Restart 全程保持 stopping；解锁后重新读取真实注册记录。其他实例仍逐一核对所有权与注册表，损坏继续报错。固定宿主卸载检查被任意 VM 记录阻止，停用检查把 broken 视为空闲，未另设 Broker job 兜底；因此仅在活动操作与本地未协调租约的回退视图中保守维持 busy，不全局改写空闲诊断。测试使用真实宿主和合成运行时覆盖授权重入，未启动真实客体。

QMP 为 VM 私有目录的 `qmp.sock`，采用本地 AF_UNIX，不开放 TCP，也不暴露任意 QMP 执行接口。客户端验证 greeting、协商 `qmp_capabilities`、过滤异步事件、按请求 ID 核对回应，通过 `query-status` 检查 QEMU 运行状态。新启动成功后在租约持久化 `launched_at`；正常停止先等待距该时间满 90 秒，期间轮询宿主进程权威并响应取消，成熟 VM 不额外等待。这是缓解客体启动早期电源键处理尚未就绪的固定宽限，**不代表客体就绪**：隔离 Ubuntu/WHPX 测量在启动 49.9 秒仍为 OVMF、59.6 秒显示 Ubuntu 启动画面、74.6 秒进入桌面，原 35 秒宽限不足；成熟状态下正常关机约 6.3 秒退出。这些测量不保证所有客体均在 90 秒内准备好。旧租约缺少时间时启动年龄未知，保留立即发送单次请求的兼容行为。宽限后只发送一次 `system_powerdown`，不重按；QEMU 的 `POWERDOWN` 在 ACPI 通知之前发出，`query-status=running` 也不能证明客体已确认或忽略关机。实际关机独立使用默认 45 秒预算，包含最多 5 秒的 QMP 连接、协商及请求，以及等待宿主确认退出；每次宿主查询最多 5 秒。正常 Stop 总预算默认最多 140 秒，且服从调用方更短的期限；适配器仅对 `stop` 和 `invokeAction` 的 `restart` 使用 3 分钟上限，给直接 Restart 后续启动保留约 40 秒，其余方法仍为 2 分钟。桌面普通重启分别调用 Stop 和 Start，上游调用链未额外施加更短的固定时限。超时、取消或 QMP 错误保留进程与租约，**不自动强停**；仅显式 force 才绕过启动宽限并调用宿主强停。

AF_UNIX 地址限制为 100 UTF-8 字节；优先绝对路径，超长时相对于固定的运行时工作目录或 Sidecar 工作目录连接，不修改进程级 cwd。两种形式仍超长会明确要求缩短数据/运行时路径。QEMU Windows pipe 后端仅建立一次连接，不适合作为 Sidecar 恢复通道，故未采用。QMP 日志使用 QEMU `-D`，串口使用文件 chardev；启动准备日志在读取运行时及 ISO 前记录校验阶段，并保留计划、探测证据与错误。Create/Start 的准备、宿主 spawn 和首次 QMP 就绪错误会给出相应 `run-*.log` 路径；读取日志和诊断不会自动强停或清除不确定租约。

**固定宿主存在 QEMU 早退诊断缺口。** 只读核对固定源码 `internal/plugin/broker.go` 的 `SpawnManagedVMProcessWithRef`：`exec.Cmd` 未设置 `Stdout`/`Stderr`，Go 会把这两个流接到空设备；退出协程也丢弃 `cmd.Wait()` 的错误，仅审计 EXIT 事件。因此 SDL、WHPX 或参数错误的 stderr 可能完全丢失，不能承诺可从宿主诊断找回，QEMU `-D` 也不保证包含启动错误。插件仍保留准确启动参数、spawn 结果和 QMP 失败信息；真实宿主与 WINQ 的早退表现由操作者另外对照验收。本次未修改宿主、未添加任意命令包装器，也未改变 VMRef 进程权威。

**宿主整进程重启是当前契约限制。** 固定版本 Broker 的进程表只在内存中；Windows VM job 未设置 KILL_ON_JOB_CLOSE，VM 可能在宿主退出后继续运行。插件租约保存宿主父 PID 加进程创建时间，以及所启动 VM 进程的 PID/创建时间。Sidecar 同宿主重启可恢复；不同宿主实例遇到残留租约则报 `broken`，拒绝启动、删除、强停和配置修改。同一宿主若遗失 broker 表，插件仍核对原进程创建身份，原进程仍活着时拒绝清理；PID 被其他进程复用则不会误杀或接管。短命、相互独立的 CLI 进程不能组成可靠 VM 管理会话，操作员须使用常驻桌面宿主。真实宿主测试覆盖此保守拒绝，未假装宿主具有持久进程权威。

同一宿主确认已记录的整个 VM job 退出时，可清除旧租约及该租约指向的遗留 socket；磁盘、固件和日志保留，因此显式强停后可再启动。现存未知 QMP 套接字、PID 未确认的 pending spawn、遗留 `.lock` 均阻止启动。离线恢复前停止所有相关管理器，人工核对记录的进程创建身份与真实 VM 已退出，备份整个 VM 目录，再由操作者按核查结果清理对应租约/套接字/锁。插件不提供自动猜测、偷锁或孤儿 PID 清理。让宿主持久记录并恢复 VM job 身份是可行的上游后续改进，本次未改上游。

删除先核对 VMRef 已停、所有权令牌和全部目录项。只逐个移除明确归属的盘、固件、标记、日志和 socket；遇到外来文件、子目录、链接、未知 pending 数据即拒绝，绝不递归删除。`keep_files=true` 把注册表标记为 detached，保留包括所有权标记在内的全部文件，并从列表隐藏；以后同名创建仍拒绝接管。故意不提供无审查的保留文件重新导入。

创建返回的所有权文件写入或首次注册表发布错误会尝试移除本次匹配的 owner token 和空目录；未知文件或回滚本身失败仍保留目录并报告错误。注册表已发布后发生的磁盘准备错误保留可加载记录和所有数据，允许检查日志、明确重试启动或删除。删除在移除 `driver.json` 后若 owner 文件或最终目录删除返回错误，会恢复匹配的 owner 与原注册表，让下次 Delete 可重试；磁盘不会被重建，目录中新出现的外来内容仍保留并阻止删除。

这些回滚处理**返回错误**，不承诺跨任意掉电指令点的事务。若进程在首次 owner/注册表之间、最终注册表/owner/目录删除之间或回滚期间崩溃，仍可能留下不完整目录；临时注册表 `.pending` 若无法清理也会安全阻止接管。此时先确认相关 VM 与管理器均已退出，备份、人工核对标记与磁盘，再处理残留；没有仅按目录名自动接管/递归删除的恢复命令。为这些极窄崩溃窗口引入全局事务日志和自动数据恢复不在当前阶段范围内。

## 测试证据与限制

标准入口为 `go test ./...`、`go vet ./...`、`go build ./...` 和 `git diff --check`，由 `scripts/stage1.ps1 check` 顺序运行。公开 `drivertest.Run` 检查实际驱动逻辑；公开 `RunSidecar` 检查 Content-Length JSON-RPC、SDK 握手、生命周期、能力、日志、phase 和 VMRef Host API 形状。两者运行合成依赖，**不是运行 Reims-Go 的真实客体验收**。测试 helper 只存在 Go 测试二进制，发行 Sidecar 无环境变量模拟后门。

`TestRealLocalSocketReconnect` 使用真正 Windows AF_UNIX 与 QMP greeting/回应验证重复连接。其他针对性测试覆盖关机超时无强停、端口冲突、保留文件、外国标记与路径、实例锁、注册表损坏、Sidecar 恢复、宿主身份改变、spawn 不确定结果和磁盘数据保护。

图形策略回归使用隔离合成运行时，覆盖 CLI 省略/显式 auto 的预览命令、WINQ 版本/CPU/irqchip/固件/display 条件、L3 默认创建与停机改模式后真正经过 Host 接口的 spawn 参数、已有显式模式保留和日志实际 mode。阶段 2 增加混合显卡/断开/虚拟适配器、保守声明选择、1080p/缩放实际参数与环境、未知 spawn 不重复、具体失败及退出权威约束、持久恢复、数据保持和快照隔离回归；真实宿主隔离测试还调用清单注册的 `plugin run graphics-diagnose/graphics-downgrade`。以上自动测试不启动真实 QEMU，客体图形与性能仍以独立实机验收为准。

审查回归新增首次 QMP dial/status/paused 失败、同租约失败重试和稍后成功重试、确定 RPC 拒绝与未知 delivery、创建首次发布失败回滚、删除 owner/目录收尾失败后可重试，以及仅停机 eject 同时清空两个字段。ISO 内容仍在每次独立 ValidateCreate、ValidateSet、Create、Set 和实际准备阶段校验，避免跨请求缓存掩盖文件变化。Create 保留首次注册前的完整检查与注册后的锁内准备，删除两者之间冗余的一轮内容校验；ValidateCreate/ValidateSet 的验证强度保持不变。Start 则去掉 PreparePlan 前重复的完整检查，所有介质和运行时内容验证集中在锁内；不引入跨请求缓存，也不持久化“已验证”摘要。

生命周期回归另外覆盖：已有 `.lock` 时先拒绝加锁，再在解锁后的新请求中拒绝变更的 ISO/运行时并保留错误日志；ISO、QEMU、qemu-img、固件在验证与启动之间变更时，独立请求反复重新验摘要；匹配摘要但缺少 ISO9660 标识、缺少期望摘要、带 backing 的磁盘、硬链接磁盘、外来所有权、固件身份不符和 VM 目录内运行时都阻止 spawn；运行时探测期间丢失已准备磁盘时不创建替代盘；新建磁盘失败后保留未完成记录，Start 可恢复，随后 Restart、正常 Stop、Eject、系统盘 Start 和显式强停均保留同一磁盘。锁顺序和探测期间丢盘两项已在 `e8658c0` 原实现上运行并确认失败，再用修复验证通过。以上使用隔离合成文件与 Host/Runner，不构成真实 Ubuntu 安装或 WHPX 性能验收。

SDL 窗口回归覆盖精确首窗、`-1`、其他 VM/PID/类、通用标题、已停止标题、可见捕获提示、歧义候选、异步显示失败与超时；Start 用例核对 QMP 成功后才恢复、headless/旧租约跳过、创建身份缺失和宿主变化时拒绝、失败保留租约、重复启动不 respawn。Windows 原生测试在本测试进程内创建三个测试窗口，实际调用枚举和异步恢复 API，确认仅 `SDL_app` 精确 `-0` 首窗可见、`-1` 与其他类窗口保持隐藏、创建身份不符时不显示、重复恢复不激活已可见窗口。这些测试不操作现有 QEMU 或用户窗口；固定宿主桌面与真实 WINQ/Ubuntu 验收仍由协调会话完成。

Windows 清理失败已用原测试重复复现：80 次执行中 3 次 `ERROR_DIR_NOT_EMPTY`；独立标准库诊断在 250 次文件写入/读取/关闭/删除中出现 10 次，失败瞬间可见本程序未创建的 `OVMF.FD.tmp`、`QEMU-IMG.EXE.tmp` 等，10ms 后重试均成功。这定位到 Windows 环境的短暂外部占用/目录项变化，未证明具体占用进程。Go 1.26 的 testing 清理仅重试访问拒绝和共享冲突，未包含该错误。`internal/testutil.TempDir` 在原 testing 清理前，仅对测试私有目录有界重试 Windows 5/32/145 错误，最多约两秒；持久错误仍令测试失败，框架清理和全部原断言保留。单元测试验证永久错误不被吞掉、重试有界，修复后原两项用例重复 100 次各自通过。

`TestHostRegistrationAndCreate` 另外启动**真实 Reims-Go CLI**，使用独立临时 DataRoot、真正发行 Sidecar 和本项目合成 runtime EXE；验证宿主 pack、link、enable、握手、创建、列表、配置、删除与 `keep_files`。审查测试通过生产 Set 路径给停机的合成 VM 附加测试 ISO，再调用真正宿主 `vm eject`，核对 ISO/哈希为空与 phase normal；附加步骤是合成夹具设置，不宣称存在 CLI attach 标志。测试还让真实 Broker 启动只说 QMP 的合成子进程，检查后续新宿主拒绝接管/删除遗留租约，最后只清理该测试拥有的进程。既不启动现有 QEMU，也不操作 PoC 数据或安装器。

测试默认检测 `.debug/runs/stage1-host/` 中的 `reims-go-v0.2.15-windows-amd64.exe`，也可通过 `REIMS_LINUX_HOST_EXE` 指向核验过的宿主。缺失时明确跳过。本轮全量检查使用 `v0.2.16-dev-f080c63` 执行了真实宿主集成测试。

### 桌面真机验证

在 Windows 11 x64 上使用 Reims-Go `v0.2.16-dev-f080c63`、WINQ-EMU Alpha 10（QEMU 11.0.0）、WHPX 内核中断开启、4 vCPU、4 GiB、VirGL SDL 和 split OVMF。首轮在独立数据根验证 ISO 启动和已有系统盘副本。随后在同一个 Reims-Go 数据根中完成新盘安装和与既有 macOS VM 的共存验证。

- 桌面新建向导接受 Ubuntu 24.04.5.1 ISO 与发布方 SHA-256。插件启动后显示安装器语言选择页。主 SDL 窗口 `-0` 自动可见，辅助窗口 `-1` 保持隐藏，宿主的「显示窗口」可以使用。
- 桌面关机使 Ubuntu Live 进入卸载介质提示，确认 QEMU 退出后通过 `vm eject` 清空 ISO 和摘要，宿主列表显示 `phase=normal`。客体还在等待移除介质时，正常关机可能超过驱动的 45 秒等待时间。
- 将既有 Ubuntu 系统盘与 UEFI 变量盘的离线副本用于隔离测试实例，从桌面完成两次无 ISO 冷启动。两次均显示已安装的 Ubuntu 桌面，中间通过 Reims-Go 正常关机，宿主记录原进程退出及第二次启动的新 PID。

- 在 Reims-Go 向导新建的 64 GiB QCOW2 上完成 Ubuntu 24.04.5 LTS 图形安装。安装会话退出后，从托盘正常退出管理器以释放插件实例锁，使用 `vm eject` 卸载 ISO，再打开管理器。两次无 ISO 启动均进入桌面，根分区均为 `/dev/vda2`（ext4）。
- 使用详情页「更多 → 重启」验证 Ubuntu 原 QEMU 进程退出并由新进程启动。同盘测试文件的 SHA-256 在重启前后相同，与宿主独立计算一致，Linux `boot_id` 已变化。
- 现有 macOS VM 使用 `3731afd-p3` 运行时进入桌面。两台 VM 同时在 Reims-Go 显示运行中，QMP 均确认 `running`。Ubuntu 两次无 ISO 启动、重启和最终正常关机期间，macOS 始终使用同一个 QEMU 进程。macOS 启动时写入了自身的 VM 配置。共存验收结束后，操作者主动关闭该 VM 以释放内存。

列表与冷启动重启修复使用隔离数据根中的既有 Ubuntu 副本复测。界面显示运行中后分别立即点击重启和等待约 14 秒再重启，两次均正常退出旧 QEMU 并启动新进程，耗时约 94 秒和 83 秒。两轮共 81 次列表查询均成功。随后从界面正常关机，确认 QEMU 已退出、租约和 QMP 套接字已清理且系统盘保留。复测期间既有 macOS VM 未被操作，配置和固件变量文件摘要、系统盘大小和修改时间与基线一致。

在同一张已安装的系统盘上复测客体渲染器。诊断工具从 Ubuntu 软件源下载，在普通桌面用户目录解包运行。会话类型为 Wayland。

| 探针 | 实测结果 |
| --- | --- |
| `glxinfo -B` | `direct rendering: Yes`，渲染器为 `virgl (NVIDIA GeForce RTX 4050 Laptop GPU/PCIe/SSE2)`。 |
| `eglinfo -B` 的 Wayland 平台 | OpenGL 核心、兼容及 OpenGL ES 配置均报告同一 VirGL 渲染器。结果覆盖测试客户端的 EGL 路径，GNOME 合成器内部渲染器未单独测量。 |
| `vulkaninfo --summary` | 只枚举到 `llvmpipe (LLVM 20.1.2, 256 bits)`，设备类型为 CPU。此结果适用于默认 VirGL 配置，Venus 配置未在本轮复测。 |

操作者在 L3 驱动启动的 Ubuntu 桌面终端用实体键盘输入 `echo PHYSICAL-B` 并按 Enter。截图显示完整命令和输出 `PHYSICAL-B`，覆盖大小写字母、空格、连字符和回车。此次记录的输入范围为已安装系统的桌面终端。

源码依据：固定提交的 `docs/plugin-architecture.md`、`docs/architecture.md`、`docs/testing.md`；`internal/driver/driver.go`、`sidecar_driver.go` 与 `endpoints.go`；`internal/plugin/types.go`、`package.go`、`broker.go`、`sidecar.go`、`sidecarproc/vmjob_windows.go`；`internal/app/lifecycle_flow.go`；`internal/cli/cli.go`、`plugin.go`；公开 `pkg/pluginproto`、`pkg/pluginsdk`、`pkg/drivertest`，以及实际宿主测试夹具 `internal/testutil/fakedriver`。QEMU pipe 行为依据 [v10.0.0 char-pipe.c](https://github.com/qemu/qemu/blob/v10.0.0/chardev/char-pipe.c)，运行时 profile 的原始依据继续见阶段 0 文档。
