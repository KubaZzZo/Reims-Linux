# 阶段 0 CLI 使用说明

本工具使用 Go 标准库，面向 Windows 11 x86-64 的 QEMU/WHPX 手工 PoC。它提供固定运行时探测、参数预览和前台 Ubuntu ISO/系统盘启动，不安装 Windows 功能、不下载运行时、不自动操作安装向导、不接入 L3。主会话维护的[实机记录](poc-results.md)是验收结果的来源；本页的参数依据、单元测试和 `probe` 输出不代表真机兼容结论。

## 编译和本地验证

在仓库根目录使用 PowerShell 7，并确认 Go 已加入 PATH：

```powershell
$env:GOTOOLCHAIN = 'local'
New-Item -ItemType Directory -Force .debug/tmp, .debug/runs | Out-Null
$env:TEMP = (Resolve-Path .debug/tmp).Path
$env:TMP = $env:TEMP
go test ./...
go vet ./...
go build ./...
go build -o .debug/runs/reims-poc.exe ./cmd/reims-poc
& ./.debug/runs/reims-poc.exe help
git diff --check
```

阶段 1 为复用固定上游公开 SDK，将仓库最低 Go 升至 1.26.0；显式使用 `GOTOOLCHAIN=local` 不会自动获取工具链。建议用 `scripts/stage1.ps1 check -Go <go.exe>` 设置匹配的 GOROOT、缓存与临时目录。PoC 单元测试通过假运行器模拟 QEMU 输出；参数传递测试只运行本项目生成的 Go 测试程序。PoC 测试不会执行第三方二进制、创建真实 VM 或启动安装向导；阶段 1 的单独宿主隔离测试范围见[阶段 1 文档](stage1-driver.md)。

## 固定运行时

先由操作者准备并核验完整候选运行时目录（包括 DLL、ROM、固件），保存资产来源、发布者校验值及本地 SHA-256。复制以下模板到 `.debug/runs/runtime.json`，将 `C:/path/to/...` 替换为自己的运行时绝对路径并填入哈希：

- [qemu-virgl-whpx v0.0.5 模板](../configs/qemu-virgl-whpx.example.json)：固定 `irqchip=off`，CPU 使用上游列出的模型/特性；不接受 `host`。其中 CPU 特性须按宿主核对，模板不是已通过本机验收的默认值。
- [WINQ-EMU Alpha 10 模板](../configs/winq-emu-alpha10.example.json)：显式使用 QEMU `11.0.0`、CPU `host` 和 `irqchip=on`，split 固件、`dataDir` 映射 `-L`，与本机用户已确认交互流畅的运行时组合一致。仍需填写可信的绝对路径与固定文件身份，不从模板占位值推断运行时可用。

`version` 是 `qemu-system-x86_64.exe --version` 和 `qemu-img.exe --version` 共同报告的数字版本，例如 `11.0.0`，不是 `v0.0.5` 或 Alpha 发布标签。v0.0.5 源码构建脚本跟踪 QEMU master，不能从发布标签推导其数字版本。配置不会搜索 PATH，也不接受任意追加参数。

确认运行时来源可信后，可由获准进行真机验收的操作者检查版本、填入本地文件哈希。例如选好模板后：

```powershell
Copy-Item configs/winq-emu-alpha10.example.json .debug/runs/runtime.json
# 先编辑此文件，把示例路径替换为自己的运行时路径。
$pocConfig = Get-Content -Raw .debug/runs/runtime.json | ConvertFrom-Json
& $pocConfig.qemu --version
& $pocConfig.qemuImg --version
# 将 version 设为以上两项共同的实际版本，然后固定文件身份。
$pocConfig.qemuSHA256 = (Get-FileHash -Algorithm SHA256 -LiteralPath $pocConfig.qemu).Hash.ToLowerInvariant()
$pocConfig.qemuImgSHA256 = (Get-FileHash -Algorithm SHA256 -LiteralPath $pocConfig.qemuImg).Hash.ToLowerInvariant()
$pocConfig.firmware.codeSHA256 = (Get-FileHash -Algorithm SHA256 -LiteralPath $pocConfig.firmware.code).Hash.ToLowerInvariant()
if ($pocConfig.firmware.layout -eq 'split') {
  $pocConfig.firmware.varsSHA256 = (Get-FileHash -Algorithm SHA256 -LiteralPath $pocConfig.firmware.vars).Hash.ToLowerInvariant()
}
$pocConfig | ConvertTo-Json -Depth 6 | Set-Content -Encoding utf8NoBOM .debug/runs/runtime.json
```

本地计算哈希只能固定本次输入，不能替代发布者身份验证。CLI 校验两个 EXE 和固件模板的哈希，不覆盖所有 DLL/ROM 的供应链；使用完整、固定的运行时目录并保存原资产校验记录。模板占位值会直接报错，不会被跳过。

## 探测声明能力

```powershell
& ./.debug/runs/reims-poc.exe probe --config .debug/runs/runtime.json > .debug/runs/probe.json
```

`probe` 会执行配置固定的 EXE，每条查询有 15 秒超时，实际命令与原始输出写入 JSON：

| 命令 | 检查内容 |
| --- | --- |
| 两个 EXE 各自 `--version` | QEMU 与 qemu-img 是否匹配固定数字版本 |
| `-accel help` | 是否声明 WHPX |
| `-display help` | 是否声明 SDL |
| `-device help` | 是否声明 `virtio-vga` 和 `virtio-vga-gl` |
| `-device virtio-vga-gl,help` | 是否声明 `blob`、`hostmem`、`venus` 属性 |

输出的 `kind=static-help` 和 `runtime=未验证…` 明确表示静态探测；运行时仅声明 Venus 属性也不能证明构建实际启用了可用的 Venus 后端。缺少可选 GL 设备可以继续查看 2D 的声明结果。真实启动会重新探测并要求所选模式、WHPX 和 SDL 均有声明，失败就报错，绝不自动切换 GPU 或 TCG。

## 预览和安装 ISO 启动

为本项目创建独立、由当前用户控制且支持硬链接的本地 NTFS 数据根目录。不同 VM 使用不同名称。数据目录与运行时、固件源及安装 ISO 分开保存，根目录必须事先存在。

```powershell
New-Item -ItemType Directory -Force '.debug/runs/VM data,local' | Out-Null
$pocDataRoot = (Resolve-Path '.debug/runs/VM data,local').Path
# 由操作者事先准备官方 ubuntu-24.04.3-desktop-amd64.iso；可以重命名，内容必须相同。
$pocISO = (Resolve-Path '.debug/tmp/Ubuntu 24.04.3, LTS.iso').Path
# 固定期望值来自 Ubuntu 官方 SHA256SUMS，不从待验证文件自行生成。
$pocISOHash = 'faabcf33ae53976d2b8207a001ff32f4e5daae013505ac7188c9ea63988f8328'
$pocArgs = @(
  'boot', '--config', '.debug/runs/runtime.json',
  '--data-root', $pocDataRoot, '--name', 'ubuntu',
  '--iso', $pocISO, '--iso-sha256', $pocISOHash,
  '--gpu', 'auto', '--memory', '4096', '--cpus', '4', '--disk', '64'
)
& ./.debug/runs/reims-poc.exe @pocArgs > .debug/runs/ubuntu-plan.json
# 完成预览与外部程序执行授权核对后，由操作者运行：
& ./.debug/runs/reims-poc.exe @pocArgs --run
```

该期望值对应[Ubuntu 官方 SHA256SUMS](https://releases.ubuntu.com/24.04/SHA256SUMS)中的 `ubuntu-24.04.3-desktop-amd64.iso`。换用其他点版本时，须从官方签名校验清单获取对应文件的期望值；不要把 `Get-FileHash` 的结果直接当成介质自身的可信期望值。示例运行数据放 `.debug/runs`，准备的 ISO 放 `.debug/tmp`，均被 Git 忽略。

不加 `--run` 时只读取并校验文件，输出 JSON 的 `executable` 与逐项 `args`，不创建 VM 目录、不运行 QEMU。真实启动先获取 VM 锁，再对运行时、固件和 ISO 内容各校验一次；锁被占用时不读取大 ISO。单独执行预览和真实启动是两次独立调用，各自校验其输入。预览中的 `createDiskIfAbsent` 是仅在缺盘时执行的命令，不会对已有盘扩容。新盘必须带 ISO；ISO 必须为非空普通文件、`.iso` 扩展名、SHA-256 匹配且有 ISO9660 `CD001` 标识。该检查不证明介质是 Ubuntu、可启动或支持当前架构，还需核对官方来源并真机测试。

`--gpu` 默认是 `auto`，省略参数与显式 `--gpu auto` 相同。程序在生成命令和检查模式能力之前解析选择：只有 `profile=winq-emu-alpha10`、`version=11.0.0`、`cpu=host`（不带追加特性）、`irqchip=on`、`firmware.layout=split` 与 SDL 全部匹配时才选 VirGL。旧 qemu-virgl profile、irqchip off、其他版本/CPU/固件布局均选 2D；L3 的 `display=none` 也选 2D。预览 JSON 的 `mode`、设备和 display 参数，以及真实准备日志，均写出实际选择的 `virgl` 或 `2d`，不会把 `auto` 原样传给 QEMU。

本机用户曾报告 irqchip off 时约 1–3 秒输入延迟，确认 WINQ Alpha10/QEMU 11.0.0、CPU host、irqchip on、VirGL SDL OpenGL、4 vCPU、4096 MiB、split OVMF 和 USB HID 的人工交互流畅。这一窄配置是 `auto` 选择依据，不代表其他机器也有同样性能，不把平滑交互直接等同于已完成 GPU 硬件渲染验收。默认 CPU 数和内存仍为 4 和 4096，无额外资源调优或迁移。

启动时明确传入 `-accel whpx,kernel-irqchip=…`、Q35、CPU 型号、VirtIO 磁盘和用户态 NAT 网络。2D 为 `virtio-vga` 与 `sdl,gl=off`；VirGL 为 `virtio-vga-gl` 与 `sdl,gl=on`。`--gpu 2d` 可明确选择 2D，`--gpu virgl` 会保留显式选择，哪怕不匹配 auto 条件（但仍须通过对应静态探测）。WINQ 的 `--gpu venus` 显式使用 `virtio-vga-gl,blob=on,hostmem=4G,venus=on` 和 `sdl,gl=on`，属于实验选择，需要另行评估宿主内存占用。`auto` 不是错误恢复：若所选 VirGL 缺少声明、参数解析或运行失败，会明确报错，绝不重试 2D/TCG。

运行时 JSON 的 `irqchip=on/off` 始终按用户保存的值传入，不因 auto 而修改。PoC 不持久化 GPU 偏好；已有 PoC 实例在下一次启动可改用 `--gpu auto`，或保留原命令中的显式模式。先正常关机再更换启动参数，不对正在运行的 VM 生效。

Windows 的“设置 → 系统 → 显示 → 图形”里针对**实际 QEMU EXE 路径**的高性能 GPU 首选项是本机外部配置，已由协调会话在本轮验收环境中配置。启动程序不写注册表、不自动调整该首选项，也不把它当作 GPU 直通；换运行时路径或机器时由操作者自行核对，auto 不检测或保证该系统设置。

输入设备明确使用 `qemu-xhci,id=xhci`，在 `xhci.0` 总线上同时附加 `usb-tablet` 和 `usb-kbd`，让客体具备 USB 绝对指针与 USB HID 键盘。保留 Q35 默认的 PS/2 控制器供固件兼容使用；源码中 USB 键盘注册后会优先接收键盘事件，保留 PS/2 不代表输入故障时会自动回退。此变更需要下一次由操作者正常关机、重新启动后才会生效，不会改变已经运行的安装器。

若 SDL 窗口中的安装器无法输入，由操作者先点击窗口及目标输入框确认焦点，使用宿主英文输入模式直接敲击普通字母验证；需要切换输入捕获时，默认快捷键为左 Ctrl + 左 Alt + G。固定源码将 SDL 按键扫描码转换为客体键盘事件，`SDL_TEXTINPUT` 的文本只写入 QEMU 文本控制台，因此不能假定宿主中文输入法的上屏文本会传入图形安装器。增加 USB 键盘只提供另一条客体设备路径，不证明本机账户页面键盘输入故障已经解决；真实键盘输入、固件输入和安装完成仍待操作者手工验收，账户与密码由操作者自行输入。

所有外部调用使用 `os/exec` 参数向量，不经过 shell。QEMU 的盘/固件/ISO 使用 JSON `-blockdev` 和明确的 `file` driver；盘符、反斜杠、中文、空格、逗号不会进入 QEMU 逗号分隔的 `file=…` 语法。JSON 预览是审阅材料，请用 CLI 运行，不要拼接成一条 shell 命令。QEMU 的工作目录固定为其 EXE 所在目录，`dataDir` 非空时额外使用 `-L` 查找配套 ROM。

## 安装后的系统盘冷启动

在客体中手工完成安装并正常关机。随后去掉 `--iso` 和 `--iso-sha256`，保持同一数据根目录和名称：

```powershell
$pocDataRoot = (Resolve-Path '.debug/runs/VM data,local').Path
& ./.debug/runs/reims-poc.exe boot --config .debug/runs/runtime.json --data-root $pocDataRoot --name ubuntu --gpu auto
& ./.debug/runs/reims-poc.exe boot --config .debug/runs/runtime.json --data-root $pocDataRoot --name ubuntu --gpu auto --run
```

安装方式为只读 ISO、`order=d`；冷启动不附加光盘，使用 `order=c`。CLI 不检查客体安装进度，已有空盘仍可能进入固件界面。安装完成、关机和磁盘持久化均属于真机验收。

## 数据保护和故障恢复

每台 VM 的目录内容如下：

| 文件 | 用途 |
| --- | --- |
| `vm.json` | 固件布局和模板 SHA-256 身份；拒绝已有身份漂移 |
| `disk.qcow2` | 系统盘；存在则复用，`--disk` 不改已有容量 |
| `firmware.fd` | combined 单镜像固件的独立可写副本，包含变量区 |
| `vars.fd` | split 固件的独立可写变量副本；代码模板只读使用 |
| `run-*.log` | 每次启动独立的参数、探测输出、镜像信息及 QEMU 标准输出/错误 |
| `.lock/` | 本 CLI 的 VM 互斥锁，持续持有到 QEMU 进程退出 |

combined 将 `OVMF.4m.fd` 复制为本 VM 的 `firmware.fd`，以可写 pflash0 接入，绝不只用 `-bios` 丢失变量持久化，也不把完整单镜像错误当成独立 VARS。split 使用只读 pflash0 CODE 和可写 pflash1 VARS。Alpha 10 配套示例为 `edk2-x86_64-code.fd` 加 `edk2-i386-vars.fd`；文件名不能代替固件匹配验证。

新建镜像和固件先在 VM 内独占创建 `.pending` 文件，再通过硬链接原子发布，目标已存在时不覆盖。发布后先删除 `.pending` 链接，再检查最终文件链接数，确认只剩一个名称才使用。Windows 使用标准库 `GetFileInformationByHandle` 查询已打开文件的 NTFS 硬链接数，拒绝多链接的可写系统盘及固件变量文件；复制 `vm.json` 也不能将另一 VM 的硬链接文件变成独立可写副本。Unix 通过标准库文件信息中的链接数作同样检查。文件系统不支持硬链接就安全失败。

运行失败后的重试保留已经发布的磁盘和可写固件，日志不覆盖。缺少 `vm.json` 的已有磁盘/固件会被拒绝接管；存在系统盘而可写固件丢失时也会拒绝重新初始化。带 backing file、加密、外部数据文件、损坏标志或非 QCOW2 头的磁盘不接管；QCOW2 v3 仅接受本工具创建的基础特性和异常关机可能留下的 dirty 位。随后由 `qemu-img info --output=json` 再次确认独立 QCOW2 格式，启动 QEMU 前再次检查可写文件的链接数。

正常错误会清理本次持有的锁和临时文件，保留完整数据。断电或强制终止可能留下 `.lock` 或 `.pending`，工具不会自动删除、偷锁或覆盖。恢复前人工确认对应 QEMU/qemu-img 已退出，备份并检查原文件，再决定如何处理残留。不要让其他启动器并发操作同一 VM，也不要在运行期间手工编辑其目录。工具的目录锁不负责仲裁绕过 CLI 的外部 QEMU 进程，也不是针对恶意本地用户的隔离边界。

QEMU 以前台方式运行。正常关机应在客体里操作；Ctrl+C 会取消并终止直接启动的 QEMU，等同异常断电，不能用于验证持久化。非零退出会保留错误和日志路径；退出码为 0 只表示进程正常退出，不证明客体成功进入桌面。

## 参数依据与待验收项

实现前阅读并核对以下固定源码，不从候选 README 的宣传描述推断兼容结果：

- [qemu-virgl-whpx README，89ff44b](https://github.com/droidbakers/qemu-virgl-whpx/blob/89ff44be20e7afc51c636ca427988e827c30bfcb/README.md)：`whpx,kernel-irqchip=off`、Q35、命名 CPU、VirGL/SDL 和单镜像 OVMF。
- [同提交 Dockerfile](https://github.com/droidbakers/qemu-virgl-whpx/blob/89ff44be20e7afc51c636ca427988e827c30bfcb/Dockerfile)：QEMU master 构建方式，说明为何必须固定实际文件与数字版本。
- [WINQ-EMU README，4dd4da5](https://github.com/awemorris/qemu-win32-vulkan/blob/4dd4da5f15e6c105156c10fa1990c06191b2d324/README.md)：WHPX host CPU 与 Venus 的 blob/hostmem 参数。
- [同提交 SDL 按键转换](https://github.com/awemorris/qemu-win32-vulkan/blob/4dd4da5f15e6c105156c10fa1990c06191b2d324/ui/sdl2-input.c#L32)与 [SDL 事件处理](https://github.com/awemorris/qemu-win32-vulkan/blob/4dd4da5f15e6c105156c10fa1990c06191b2d324/ui/sdl2.c#L400)：图形控制台使用扫描码事件，文本输入事件仅写入文本控制台；默认左 Ctrl + 左 Alt + G 切换捕获。
- [同提交 USB HID 设备](https://github.com/awemorris/qemu-win32-vulkan/blob/4dd4da5f15e6c105156c10fa1990c06191b2d324/hw/usb/dev-hid.c#L698)与 [HID 输入处理器](https://github.com/awemorris/qemu-win32-vulkan/blob/4dd4da5f15e6c105156c10fa1990c06191b2d324/hw/input/hid.c#L514)：`usb-kbd` 注册并激活键盘事件处理器，`usb-tablet` 处理按钮和绝对坐标；[输入分发](https://github.com/awemorris/qemu-win32-vulkan/blob/4dd4da5f15e6c105156c10fa1990c06191b2d324/ui/input.c#L48)按事件种类选择优先处理器。
- [同提交 xHCI 端口](https://github.com/awemorris/qemu-win32-vulkan/blob/4dd4da5f15e6c105156c10fa1990c06191b2d324/hw/usb/hcd-xhci.c#L3341)与 [USB 端口分配](https://github.com/awemorris/qemu-win32-vulkan/blob/4dd4da5f15e6c105156c10fa1990c06191b2d324/hw/usb/bus.c#L391)：默认四组 USB 2/3 端口，未指定 `port` 时各自占用空闲端口，可在同一总线上附加平板和键盘。以上是固定源码依据，不代替发布二进制与客体的实测。
- [QEMU v10.0.0 pc_sysfw.c](https://github.com/qemu/qemu/blob/v10.0.0/hw/i386/pc_sysfw.c)：`pflash0/pflash1` 属性和连续闪存映射，为单镜像及 split 映射的代码依据。

主会话需要使用经核验的真实二进制另行验收：两个 profile 的实际参数解析及 ROM 查找、WHPX 客体执行、2D 桌面、完整安装和 ISO 拔除冷启动、磁盘与 UEFI 变量持久化、重启关机；分别检查 VirGL/Venus 的客体渲染器及宿主 GPU 负载，识别 llvmpipe/lavapipe 等软件渲染。视频硬解和 VMware 基线仍需独立验收。测试通过只证明本工具的编排和防覆盖行为。
