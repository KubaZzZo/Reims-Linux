# 阶段 0 验收工具

本页描述可复用工具和判定方法，**不代表真机验收已经通过**。真实结果、操作者观察和原始证据应在独立验收后记录。本次工具不启动、停止或重启 VM，不读取或修改 VM 磁盘文件，不注入任何键盘、鼠标或控制台输入。

## 客体桌面与挂载证据

将 [stage0-guest.sh](../scripts/stage0-guest.sh) 放进已经安装的 Linux 客体，以桌面普通用户在该桌面的终端中执行，无须 sudo：

```bash
bash stage0-guest.sh inspect | tee stage0-inspect.jsonl
```

依赖为 Bash、Python 3 标准库、`findmnt`（通常来自 util-linux）、`glxinfo`（Ubuntu 通常来自 mesa-utils）和 `vulkaninfo`（通常来自 vulkan-tools）。脚本不安装软件。缺少 Python 时在任何写入前报 `UNAVAILABLE` 并退出 2；其他工具缺失输出 JSONL `state=unavailable`，运行失败、超时或未找到 renderer 字符串也明确标记，不以“缺少工具”推断“没有驱动”。单个探针最多等待 30 秒。`inspect` 的退出 0 仅表示三个探针完整返回了可识别证据，不表示 GPU 加速通过。

脚本保留 `glxinfo -B`、`vulkaninfo --summary` 原始 stdout/stderr、退出码、会话显示变量、影响 renderer 的环境覆盖项，以及根目录的 `findmnt --json` 输出。根挂载应与已安装系统盘对应；Live ISO 的 overlay/squashfs、tmpfs 或意外挂载点不能当作已安装系统根目录通过。

| 输出 | 含义与判定 |
| --- | --- |
| `glxinfo` 的 `OpenGL renderer string` | 当前桌面用户所运行 GLX 客户端的实际路径；在 Wayland 桌面通常是 Xwayland，不能据此声称已证明原生 Wayland 合成器的 renderer。 |
| renderer 中明确含 `virgl` | 标记 `virgl`，是客体实际 VirGL 路径的证据；仍需结合原始字符串和会话检查。 |
| renderer 中含 llvmpipe/lavapipe/softpipe/swrast/SwiftShader 等 | 标记 `software`，属于软件渲染回退，不计为 VirGL/Venus GPU 验收通过。 |
| `vulkaninfo` 的各个 `deviceName` | 逐设备分类，保留 CPU 回退和虚拟 GPU 并存的情况；枚举出设备不证明桌面或指定应用已经使用它。明确含 `venus` 的名称标记 `venus`。 |
| `other_or_unknown` 或没有 renderer | 保留原始证据，人工结合 vendor、driver 和应用选择继续核查；不得自动判为已加速。 |

Windows 上加载了 OpenGL/Vulkan DLL、宿主 GPU 引擎出现过活动或 QMP 报 `running`，都不能替代客体 renderer 证据。该工具没有运行性能负载，不能由 renderer 名称推断实际帧率、延迟或硬件吞吐。

## 持久化：独立期望值与同一路径

在客体中选择已安装系统可写、持久挂载内的**新**文件绝对路径。路径须规范化，父目录不能含符号链接，文件不能已存在。不要使用 `/tmp`、运行时目录或 Live 会话的临时 overlay。`create` 和 `verify` 都会解析根目录和目标父目录的原始 `findmnt --json`：任一挂载为 **overlay、squashfs、tmpfs、ramfs 或 devtmpfs** 时拒绝继续，退出 2，不打印成功的 `created`/`verified` 记录；正常 ext4、xfs、btrfs 等可继续验证。JSON 损坏、未唯一识别挂载或缺少关键字段同样拒绝，不会仅因 findmnt 退出 0 就认可挂载；原始 stdout/stderr 和退出码仍保留在 `probe` 记录中。`inspect` 保留临时挂载的原始诊断信息，持久化检查的拒绝规则适用于 `create`/`verify`。此步骤不依赖 OpenGL/Vulkan 工具，但必须有 `findmnt` 和 Python 3：

```bash
bash stage0-guest.sh create /home/USER/stage0-persist-20261207.bin | tee stage0-create.jsonl
```

`create` 独占创建 0600 普通文件，写入 **1 MiB（1,048,576 字节）系统随机数据**，flush 后 `fsync` 文件，并 `fsync` 父目录，再输出 `created` 记录的绝对 `path`、字节数、SHA-256 和当前 Linux `boot_id`。已有文件拒绝覆盖；任何同步失败都报错，不输出成功记录。失败后可能留下未完成文件，脚本不自动删改，应保留证据并另选新文件。

**重启前，由宿主独立保存完整 `created` 记录、文件路径、SHA-256、旧 boot_id 和对应 VM 身份**，例如经明确授权的拷贝/传输后在 Windows 的新证据文件中保存。仅把 `.sha256` 文件放在客体、重启后重新计算“期望摘要”，或只截图重启后的摘要，都不构成独立期望值。可在宿主先记录如下内容，替换为本次真实值，不能使用示例占位符：

```powershell
@{
    vm = '<本次明确核对的VM身份>'
    path = '/home/USER/stage0-persist-20261207.bin'
    sha256 = '<create输出的64位摘要>'
    before_boot_id = '<create输出的boot_id>'
    recorded_utc = [DateTime]::UtcNow.ToString('o')
} | ConvertTo-Json | Set-Content -LiteralPath './.debug/runs/stage0-host-expectation.json' -NoClobber
```

由操作者使用正常桌面/系统菜单重启同一客体，或正常关机后冷启动同一系统盘。不要为了验收强制断电。重启后，将**宿主先前记录的**同一路径、摘要、旧 boot_id 作为参数传入，期间不要重新运行 `create`：

```bash
bash stage0-guest.sh verify /home/USER/stage0-persist-20261207.bin HOST_RECORDED_SHA256 HOST_RECORDED_BOOT_ID
```

验证要求 boot_id 已改变、同一路径为普通文件、大小仍为 1 MiB、实测 SHA-256 与传入的独立期望完全相同。脚本以只读且不跟随最终符号链接的方式打开文件；同次启动、缺文件、错大小或错摘要均退出 2。成功退出 0 且 `verified.matched=true` 才支持这次正常重启后的文件持久化结论；结合两次 root/file 挂载输出和宿主 VM 身份确认没有换盘。它不验证宿主断电后的数据安全、磁盘固件兑现 flush 的能力或恶意篡改，亦不代表 VM 生命周期全项通过。

## 实体键盘专项

必须由操作者**亲自使用物理键盘**，在客体 GUI 窗口和目标输入框有焦点时输入一段现场选取的普通文字，确认字母、数字、大小写、退格、Enter 等按键，记录宿主布局/输入法、客体布局、窗口捕获状态及实际看到的文本。账号和密码由操作者自行输入，不写入验收日志。

脚本运行、粘贴、GUI 自动化、Windows 消息、QMP `sendkey`/输入事件以及远程终端，最多证明各自的自动输入通路，**不能替代实体键盘通过**。本工具不包含这些输入动作。若需比较自动输入与物理键盘，分别记录操作来源和观察，不把自动输入成功归入人工结果。

## Windows 长时间只读采样

入口为 [stage0-soak.ps1](../scripts/stage0-soak.ps1)，同目录须保留 [stage0-soak.psm1](../scripts/stage0-soak.psm1)。需 Windows 与 PowerShell **7.2+**、既有 `qemu-system-x86_64` 进程，以及该实例已经开放的本地 QMP AF_UNIX 套接字。无需 Go、管理员权限或额外 PowerShell 模块。先由操作者根据启动日志/运行租约核对 PID、创建时间和 socket 同属目标 VM；不要根据进程名自动选择第一台 VM。可以先只读列出并核对：

```powershell
Get-Process -Name qemu-system-x86_64 |
    Select-Object Id, Path, @{n='CreationTimeUtc';e={$_.StartTime.ToUniversalTime().ToString('o')}}
```

明确填入完整 ISO 时间（保留原始小数精度）和 socket 绝对本地驱动器路径。工具核对 PID、进程名和创建时间；**不声称通过 OS 查明 socket 所属进程**，该映射需独立核对。QMP 在一连接上通常只容纳一个客户端，若宿主正在占用端点，本工具可能超时；不要结束宿主或改动 VM 来抢占连接，应按现有管理方式选择允许独立只读查询的实例/时段。

```powershell
pwsh -NoProfile -File ./scripts/stage0-soak.ps1 `
    -QemuPid 12345 `
    -ExpectedStartTimeUtc '2026-12-07T13:00:00.1234567Z' `
    -QmpSocket 'C:/ReimsLab/vms/ubuntu/qmp.sock'
```

默认要求 60 分钟、每 30 秒采样，可显式改 `-DurationMinutes`、`-IntervalSeconds`、`-QueryTimeoutSeconds`，例如用 `-DurationMinutes 0.1 -IntervalSeconds 1` 先做短时连接核查。短时结果不能称为完成 60 分钟验收。`-OutputRoot` 默认本工作区 `.debug/runs`，每次创建唯一 JSONL 文件；可指定独立证据目录，但不要指定 VM 私有目录。工具只写该目录的证据，不打开 VM 磁盘文件。

每条 JSONL 使用 UTF-8，包含起始记录、逐次样本和最终 summary，逐行 flush，便于长测中读取：

- 身份：PID、完整 UTC 创建时间、进程名、EXE 路径和 QMP socket，采样前后重复核对。进程退出、PID 复用或身份不可读时立即停止并保留证据，不接管或终止任何进程。
- QMP：仅协商 `qmp_capabilities`，固定执行 `query-status`、`query-blockstats`、`query-block`，不开放任意命令参数。保存返回数据和连接期间收到的异步事件；每次快照有总读取超时，校验 greeting、回复 ID、QMP error、EOF 和事件洪泛。
- 磁盘：按块设备保存累计 failed/invalid read/write/flush 操作计数及原始 blockstats，计数缺失标记 unavailable/incomplete，绝不按零处理；非零计数、计数回退及非 `ok` 的 `io-status` 记异常。累计数可能在采样前已发生，不能都归因于本次时段。
- 资源：QEMU 累计 CPU 秒、按宿主逻辑处理器数归一化的区间 CPU 百分比、Working Set/Private Bytes；第一条 CPU 百分比为 null。宿主总 CPU 百分比来自 CIM 的 `_Total`，宿主总量/可用物理内存以字节记录，取数失败记异常。
- 时长：UTC 起止时间、单调时钟实测 elapsed、请求秒数、样本数、异常总数和最大样本间隔。正常且达到请求时长才 `completed=true`；达到时长且无异常才 `clean=true`。异常运行退出 2，干净完成退出 0。

采样是周期观察，**没有持续监听两次连接之间的事件**，不能证明整个时段没有瞬时错误。查询/取数成本包含在实测时长内，样本间距会有偏差，超过两倍配置间隔会记采样间隙异常。QMP/宿主取数失败继续记录至请求时长，不能算干净通过；人为中断、系统休眠、关机或进程崩溃可能只留下部分 JSONL，**缺少最终 summary 一律视为未完成**。`clean=true` 只表明本次配置时间内取得的周期样本满足条件，不代表 renderer、交互、物理键盘或持久化通过。工具不自动强停、不发送关机/重置、也不生成任意客体输入。

## 合成验证

[scripts/acceptance_test.go](../scripts/acceptance_test.go) 在本工作区 `.debug/tmp` 的短名临时目录启动假 AF_UNIX QMP 服务，创建端点前检查 UTF-8 路径不超过 107 字节（Win32 `sun_path` 108 字节中保留末尾 NUL），测试结束核对目录归属后有界重试清理。验证固定只读命令顺序、异步事件、错误 ID、QMP 拒绝、超时、断连和 greeting 失败时，同时核对具体诊断原因或超时异常类型，避免把无关的非零退出误认为通过；另运行 PowerShell 采样时长/异常收尾/磁盘缺失计数测试，以及 Python 客体探针夹具。Python 测试覆盖根/目标挂载的五种临时文件系统拒绝、损坏或缺字段的 findmnt JSON，以及 ext4/xfs/btrfs 的创建和重启后摘要验证。夹具不打开任何真实 VM、其 socket 或磁盘。Python 测试在 Windows 上仅模拟目录 fsync 系统调用，其余文件写入与摘要对比使用 `.debug/tmp` 内的临时文件；它不替代 Linux 上目录 fsync 的实测。

```powershell
# 指向本机已缓存的 Go 1.26，临时文件仍放当前工作区 .debug。
$goRoot = 'C:/path/to/original-workspace/.debug/cache/go1.26.0/go'
$env:GOROOT = $goRoot
$env:GOTOOLCHAIN = 'local'
$env:GOCACHE = 'C:/path/to/original-workspace/.debug/cache/go-build'
New-Item -ItemType Directory -Force .debug/tmp | Out-Null
$env:TEMP = (Resolve-Path .debug/tmp).Path
$env:TMP = $env:TEMP
& "$goRoot/bin/go.exe" test ./scripts -v
& "$goRoot/bin/go.exe" test ./...
```

PowerShell 或 Python 缺失时相关 Go 测试会明确 skip，不能把 skip 当作该平台工具通过；也可独立运行 `pwsh -NoProfile -File scripts/tests/stage0-soak.tests.ps1` 与 `python scripts/tests/stage0_guest_test.py`。Bash 外层在 Linux 桌面实测前还应执行 `bash -n scripts/stage0-guest.sh`。
