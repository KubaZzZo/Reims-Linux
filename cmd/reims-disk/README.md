# reims-disk  离线磁盘和 UEFI VARS

Windows 上的独立命令行工具。只处理已脱离 VM 的副本，不启动、注册或修改 VM。每份快照和克隆都完整复制 `disk.qcow2` 和 `vars.fd`。恢复和扩容也创建新目录，遇到重名直接失败。

## 输入要求

- `--source` 指向仅有这两个文件的私有目录。两者必须来自同一次正常关机后的静止状态。请保留原 VM 目录和元数据，不要为满足输入要求而移除其中的文件。工具持有两个文件的 Windows 独占句柄，不能由此判断最初导出的时间是否一致，也不解析 VARS 内容。
- 使用本地固定磁盘的绝对路径。仓库、输入和工具目录需由可信用户独占管理，操作期间不要用其他工具改动这些目录。拒绝重解析点、硬链接文件和正在被读写的输入。清单校验用于发现意外改动，不能替代目录权限控制。
- 支持独立、干净的 QCOW2 v2/v3 和单独的非空 VARS。拒绝 backing 文件、外部数据、镜像内快照、加密和未支持的扩展。每份副本都需要足够空间写入完整文件，稀疏区域可能实际占用空间。
- `--qemu-img` 指向可信发行包的 `qemu-img.exe`。从独立可信来源取得 `--sha256`，校验范围仅为该程序。请同时保护它加载的 DLL。仓库用文件身份识别快照，跨卷复制仓库后身份会变化。

## PowerShell 示例

在仓库根目录使用 Go 1.26 构建。替换示例路径和摘要，提前准备一个空的私有仓库目录。`init` 只需执行一次。

```powershell
go build -o .debug/reims-disk.exe ./cmd/reims-disk
$cli = '.\.debug\reims-disk.exe'
$store = 'D:\offline\store'
$source = 'D:\offline\detached'
$tool = @('--qemu-img', 'D:\tools\qemu-img.exe', '--sha256', '<可信的 64 位十六进制摘要>')
& $cli --help
& $cli init --store $store
& $cli snapshot create --store $store --source $source --name base --description '升级内核前，中文输入正常' @tool
& $cli clone --store $store --source $source --to copy @tool
& $cli expand --store $store --source "$store\copies\copy" --to larger --size-gib 128 @tool
& $cli snapshot create --store $store --source "$store\copies\larger" --name grown --parent base @tool
& $cli snapshot list --store $store
& $cli snapshot tree --store $store
& $cli snapshot verify --store $store
& $cli snapshot restore --store $store --name base --to restored @tool
```

`--size-gib` 是扩容后的总容量，须大于原容量且不超过 1 PiB。扩容只增加 QCOW2 虚拟容量。分区和文件系统保持原样。克隆保留客体身份和固件变量，VM 配置、CODE 固件和内存状态不在复制范围内。

`--parent` 记录手工指定的快照关系，每份快照都可独立恢复。名称使用 1 到 64 位小写英文字母、数字、短横线或下划线，以字母或数字开头，排除 Windows 保留名。删除只允许叶节点。确认不再需要示例中的 `grown` 快照后，单独执行下列命令。它会永久删除该快照，保留 `copies` 下的副本。

```powershell
& $cli snapshot delete --store $store --name grown --confirm grown
```

可选的 `--description` 接受单行 UTF-8 文本，最多 512 个 Unicode 码点。无效编码、换行和控制字符会导致创建失败。列表和树在有描述时输出 `description`。省略或留空时保持原清单格式。新版可直接读取旧快照，旧版会拒绝含非空描述的清单。

`snapshot verify` 只读检查仓库中所有已发布快照的清单、依赖关系、文件身份和磁盘头，并完整读取每份 `disk.qcow2` 和 `vars.fd` 核对 SHA-256。成功时返回与列表相同的 JSON 数组，空仓库返回 `[]`。遇到首个错误即停止并以非零状态退出，不输出部分列表。检查期间独占仓库，可用 Ctrl+C 取消。命令不检查 `work` 和 `copies` 的内容，不执行 `qemu-img check`，也不修复文件。

## 结果与中断处理

成功时标准输出为 JSON。创建、恢复、克隆和扩容返回 `directory`、`virtualBytes`、`diskSHA256`、`varsSHA256`。列表返回按名称排序的数组，树在各节点下增加 `children`。失败时查看标准错误和非零退出码。脚本逐条检查 `$LASTEXITCODE` 后再使用结果。

仓库同一时间只允许一次操作。工具在 `work` 内检查副本，通过后将完整目录移到 `snapshots` 或 `copies`。列表检查清单、文件身份和磁盘头，恢复和删除还会核对两个文件的完整摘要。删除在移出列表后再次核验并回收文件。

进程中断或磁盘故障后，先查看列表和目标目录，避免重复操作。`work` 中的 `pending-*` 和 `delete-*` 可能包含未完成的副本或已移出列表的快照。保留现场并核查文件及摘要，不要把残留目录直接当作有效快照。该工具不提供断电恢复或自动清理旧残留的功能。

如果快照创建或删除在完整清单写入后中断，使用 `snapshot recover` 将残留快照导出为新的离线副本。将示例中的目录名替换为 `work` 下实际的 `pending-数字` 或 `delete-数字`，`--name` 填原快照名。命令会核对仓库和文件身份、清单、双文件摘要及 QCOW2 完整性，保留现场和现有快照列表。清单缺失、文件已部分删除或摘要不符时无法恢复。普通克隆和扩容没有快照清单，中断后请从原件重新生成。

```powershell
& $cli snapshot recover --store $store --job delete-123456 --name grown --to rescued @tool
```

## 测试

`go test -count=1 ./internal/disk ./cmd/reims-disk` 默认运行本地测试。将当前进程的 `REIMS_DISK_TEST_IMG` 和 `REIMS_DISK_TEST_SHA256` 分别设为可信工具绝对路径和对应摘要，可启用 `TestQEMUImgOffline`。该测试只使用自己生成的临时合成镜像。
