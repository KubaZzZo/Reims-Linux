# reims-share

用 Go 1.26 在目标平台执行 `go build ./cmd/reims-share`。宿主服务和 `list`、`get`、`put` 仅用 Go 标准库。Linux 的 `mount` 另需可信的 rclone 和可供当前用户使用的 FUSE。默认在前台运行，不配置网络或防火墙。登录挂载需用户逐项启用。

## Windows 宿主

示例假设客体可访问宿主私网地址 `192.168.56.1`。`--ip` 是客体连接时验证的地址，`--listen` 是宿主本地绑定地址。默认值仅适合回环测试。将示例路径换成专门授权的目录。

```powershell
.\reims-share.exe pair --keys 'D:\Private\pair1' --ip 192.168.56.1
.\reims-share.exe serve --keys 'D:\Private\pair1' --listen 192.168.56.1:9443 --ro 'docs=D:\Exports\参考' --rw 'work=D:\Exports\交换'
```

- `pair` 在已受保护的父目录下新建目录。Windows 文件继承父目录 ACL，先确认仅可信账户有权访问。只通过可信加密渠道交付 `pair1\guest`，不要交付 `host.key`。Linux 客体凭据目录和私钥分别使用 `0700` 和 `0600` 权限。
- 一个服务对应一套配对凭据。持有客体凭据者可访问全部授权目录。证书有效期三个月。更换客体、地址或密钥时停止服务，使用新目录重新配对并更新客体凭据。
- 可重复传入 `--ro` 和 `--rw`。宿主使用本地固定盘上的现有目录，拒绝盘根、重叠目录、凭据目录、重解析点和多硬链接文件。共享名区分大小写，文件名遵循 Windows 限制。服务占用授权目录及其祖先的句柄，退出后释放。
- `--rw` 包含替换、移动和删除权限。只共享允许这些操作的目录。上传先写同目录临时文件，成功后重命名。替换会创建新文件，原文件的自定义 ACL、备用流等元数据不会保留。请为可信客体预留空间，服务未设置磁盘配额。
- 读写共享中的 GET 对不超过 1 MiB 的文件先读取完整快照，再关闭文件并发送。慢速下载可继续接收旧内容，同时上传可替换同名文件。每个并发快照最多占用 1 MiB 的数据缓冲区。较大的文件仍按流传输，下载期间同名替换可能失败。

## Linux 客体

挂载显式指定文件权限 0600 和目录权限 0700，同时请求 noexec。Ubuntu 24.04 的 rclone 1.60.1 实测忽略了 noexec，文件权限不能替代内核挂载限制。不要运行共享内的不可信程序。必须使用 noexec 的场景请先核对实际挂载选项，缺失时请卸载并改用 get 和 put。

将 `guest` 目录放在受保护的位置。路径用 `/` 分隔，直接输入文件名，无需 URL 编码。示例中的挂载点须事先创建并保持为空。

```bash
keys="$HOME/.local/share/reims/guest"
host=192.168.56.1:9443
./reims-share list --keys "$keys" --host "$host"
./reims-share list --keys "$keys" --host "$host" docs
./reims-share get --keys "$keys" --host "$host" docs/说明.txt ./说明.txt
./reims-share put --keys "$keys" --host "$host" ./说明.txt work/副本.txt
./reims-share verify --keys "$keys" --host "$host" ./说明.txt work/副本.txt
./reims-share mount --keys "$keys" --host "$host" work "$HOME/mnt/work"
```

`get` 只创建新文件，目标文件系统须支持硬链接。`put` 在显式指定 `--replace` 时允许覆盖。单次传输超时一小时。

关闭写入程序后，可用 `verify` 核对一个文件。第一个路径可以是挂载点中的文件或独立保留的源文件。第二个路径从共享服务直接读取，绕开本地挂载缓存。命令完整读取两份内容并比较 SHA-256，匹配时输出摘要与字节数。它不会上传、覆盖或触发强制写回，也无法保证并发修改时的一致性或其他文件已写回。

正常停止共享前，先关闭写入程序，确认写回完成并卸载。Windows 服务收到停止请求后会停止接受新连接，给现有传输 15 秒收尾。超时会断开连接并报告失败，随后等待文件操作清理完毕。15 秒仅限制网络等待，磁盘同步和清理仍可能需要时间。未传完的上传不会替换目标。若服务已经收齐文件但客户端没有收到确认，文件可能已经更新。

服务断开或刚恢复时，保留挂载与写缓存。在另一个终端用新版客户端的 `verify --wait` 等待写回。优先用挂载点外独立保存的源文件比对，离线期间读取挂载点可能阻塞。

```bash
./reims-share verify --keys "$keys" --host "$host" --wait 2m ./说明.txt work/副本.txt
```

当 `--wait` 为正时，每次 TCP 建连最多等待 3 秒。读写挂载向 rclone 传入 `--contimeout 3s`，以便在宿主服务恢复后尽快重新连接。已经建立的连接仍沿用原来的传输时限。单次校验和只读挂载保留原有的连接策略。网络持续拥塞时，建连可能需要多次重试。实测数据见[阶段四日常机验收](../../docs/stage4-ubuntu-s1.md)。

默认或 `--wait 0` 只检查一次。指定正时长后，从读取本地文件并计算摘要完成时开始计时，覆盖宿主读取和重试等待。连接中断、远端文件尚未出现或内容不同会重试，间隔从 0.5 秒逐步增至 5 秒。读取失败后首次完整读到的宿主文件仍与本地不一致、两份文件均不超过 1 MiB 且距原定检查超过 1.5 秒，则在 1.5 秒后追加一次检查。追加请求最迟在原定检查时取消，保留原定检查和总期限。每次都重新读取宿主文件，大文件会增加网络流量。检测到本地文件变化、权限错误、超时或取消时返回失败。只有摘要一致才输出成功结果。超时后保留源文件和缓存，检查服务与挂载日志，再决定是否重试。命令不会解决并发写入冲突。

每个挂载进程对应一个共享。在另一个终端可将 `docs` 挂到另一个空目录。只读共享同时启用 rclone 的 `--read-only`。读写挂载在客体凭据目录下使用独立的 `vfs-*` 写缓存。请勿同时运行使用同一写缓存的挂载。关闭文件后确认写回完成，再按 Ctrl+C 退出。服务只提供 rclone 所需的 WebDAV 子集，支持同一共享内移动以及删除文件和空目录，不提供跨共享移动、分布式锁或 POSIX 权限同步。

## Linux 登录挂载与恢复（可选）

适用于使用 systemd 用户管理器的客体。把程序放在固定、可信的路径，确保用户管理器能在 PATH 中找到 rclone。沿用上文的 `keys` 和 `host`，先结束对应的手动挂载。每个共享使用独立的空挂载点。

```bash
# 仅生成配置，保存输出的单元名。不会联系宿主、启用或启动服务。
unit=$(./reims-share auto-add --keys "$keys" --host "$host" -- work "$HOME/mnt/work")
echo "$unit"
systemctl --user daemon-reload
systemctl --user cat "$unit"
# 核对后由用户显式启用，下次用户管理器启动时挂载。需要立即挂载可另行 start。
systemctl --user enable "$unit"
```

单元位于用户配置目录下的 `systemd/user`，按内容命名，重复生成会报已存在。它记录程序和凭据目录的路径，不复制私钥。当 PATH 找不到 rclone 时，普通用户还会检查 ~/.local/bin/rclone，请确保此位置可信。每次启动复用 `mount`，重新验证宿主和共享权限。获取授权列表限时 30 秒，启动失败或进程异常退出后由 systemd 等待 15 秒再试。读写挂载在同一缓存目录上互斥，锁随前台进程退出释放。旧版本或直接调用 rclone 不参与互斥。

用 `systemctl --user status "$unit"` 检查状态。正常卸载后可用 `systemctl --user start "$unit"` 恢复。进程仍存活时的网络重连由 rclone 处理。残留 FUSE 挂载需先人工检查，工具不会强制卸载。确认数据写回后，逐项撤销，保留凭据、缓存和挂载点。

```bash
systemctl --user disable --now "$unit" &&
  ./reims-share auto-remove "$unit" &&
  systemctl --user daemon-reload
```

`auto-remove` 只删除内容与文件名匹配的原始单元，遇到默认启用链接、符号链接或手动编辑会拒绝删除。它不会停止进程。

## 临时目录验证

在支持镜像网络和 FUSE 的 WSL2 中，可按阶段四提交 [97dc3d4 的说明](https://github.com/KubaZzZo/Reims-Linux/blob/97dc3d4eba1ed820bf7edbce04186685b8cc12c9/docs/stage4-release.md#linux-挂载缓存恢复)使用[同版本回归脚本](https://github.com/KubaZzZo/Reims-Linux/blob/97dc3d4eba1ed820bf7edbce04186685b8cc12c9/scripts/stage4-share-wsl.py)验证断线重连和离线卸载后的缓存写回。恢复时沿用同一配对目录、服务地址和共享名，保留原缓存。若地址、证书或共享名改变，挂载将使用其他缓存目录。

Linux 隔离回归执行 `go test -count=1 ./cmd/reims-share ./internal/share`，使用临时目录和测试进程，不调用 systemctl、rclone 或 FUSE。

Windows 运行 `go test -count=1 ./internal/share ./cmd/reims-share`。可将当前进程的 `REIMS_TEST_RCLONE` 设为可信 rclone 可执行文件的绝对路径，启用回环 WebDAV 兼容性测试。测试使用临时目录和临时证书，不执行实际 FUSE 挂载。
