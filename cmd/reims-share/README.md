# reims-share

用 Go 1.26 在目标平台执行 `go build ./cmd/reims-share`。宿主服务和 `list`、`get`、`put` 仅用 Go 标准库。Linux 的 `mount` 另需可信的 rclone 和可供当前用户使用的 FUSE。工具在前台运行，不配置网络、防火墙或自动挂载。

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

## Linux 客体

将 `guest` 目录放在受保护的位置。路径用 `/` 分隔，直接输入文件名，无需 URL 编码。示例中的挂载点须事先创建并保持为空。

```bash
keys="$HOME/.local/share/reims/guest"
host=192.168.56.1:9443
./reims-share list --keys "$keys" --host "$host"
./reims-share list --keys "$keys" --host "$host" docs
./reims-share get --keys "$keys" --host "$host" docs/说明.txt ./说明.txt
./reims-share put --keys "$keys" --host "$host" ./说明.txt work/副本.txt
./reims-share mount --keys "$keys" --host "$host" work "$HOME/mnt/work"
```

`get` 只创建新文件，目标文件系统须支持硬链接。`put` 在显式指定 `--replace` 时允许覆盖。单次传输超时一小时。

每个挂载进程对应一个共享。在另一个终端可将 `docs` 挂到另一个空目录。只读共享同时启用 rclone 的 `--read-only`。读写挂载在客体凭据目录下使用独立的 `vfs-*` 写缓存。请勿同时运行使用同一写缓存的挂载。关闭文件后确认写回完成，再按 Ctrl+C 退出。服务只提供 rclone 所需的 WebDAV 子集，支持同一共享内移动以及删除文件和空目录，不提供跨共享移动、分布式锁或 POSIX 权限同步。

## 临时目录验证

Windows 运行 `go test -count=1 ./internal/share ./cmd/reims-share`。可将当前进程的 `REIMS_TEST_RCLONE` 设为可信 rclone 可执行文件的绝对路径，启用回环 WebDAV 兼容性测试。测试使用临时目录和临时证书，不执行实际 FUSE 挂载。
