# Reims-Linux Stage 3 开发预览 0.2.1

本地 CLI 工具集，Windows x64 宿主和 Linux amd64 来宾。未签名，未接入桌面设置，首次安装需主动运行 ensure。只在隔离实例上试用。先按 SHA256SUMS 校验文件。共享与离线磁盘用法分别见 SHARE.md 和 DISK.md。

## Guest Tools

先用同样的连接参数执行 `detect`。返回 absent、ready 或 version-mismatch。连接、权限、安装残缺或协议错误以非零退出码报告。使用 `-guest .\reims-guest ensure` 可在目录缺失时首次安装并探活。重复执行不会改写已安装版本或回退副本。版本不匹配须显式 install。锁屏或桌面会话失效时重新连接并重建基线。Windows 在同一次打开剪贴板期间核对原文本并写入。如果系统清空成功后写入失败，原内容可能丢失，程序报告错误并重建基线。

使用已有 `ssh_port` 转发到来宾 SSH。仅允许宿主回环、非 root 账号、显式身份文件和已通过可信渠道核对的 known_hosts，端口要与 `[127.0.0.1]:端口` 记录一致。需 Windows OpenSSH 和支持非交互公钥认证的 Linux SSH 服务。只提供路径，切勿发送私钥。账号本身有普通 SSH 权限，功能开关仅约束本程序。无需改动 Reims-Go SDK。替换下面的测试参数后在解压目录执行。

```powershell
$vm = @('-port','2226','-user','demo','-identity','C:\Private\guest_key','-known-hosts','C:\Private\known_hosts')
.\reims-tools.exe @vm -guest .\reims-guest ensure
.\reims-tools.exe @vm status
.\reims-tools.exe @vm info
.\reims-tools.exe @vm watch
```

`install` 通过 SSH 上传并比对 SHA-256 和版本，成功后替换当前账号 `~/.local/lib/reims-guest/agent`。再次安装保留前一版。`rollback` 恢复一次，`uninstall` 只清理本工具管理的文件，遇到额外文件会拒绝卸载。先退出同步或心跳进程再操作。`watch` 每 3 秒探活，断开后重连。`status` 返回版本和协议，失败时还需核对主机密钥、端口和安装状态。

## 通过 Windows 虚拟机目录连接

可用运行中的 L3 虚拟机目录替换手填端口。工具只读核对虚拟机记录、所属标记和进程创建时间，使用其中的 SSH 端口。仍须指定账号、身份文件和已核对的 known_hosts。首次使用时先运行 detect，旧版本需手动 install。仅在可信的隔离虚拟机上试用。

~~~powershell
$vm = @('-vm-dir','D:\ReimsData\plugins\data\community.reims-linux\vms\ubuntu','-user','demo','-identity','C:\Private\guest_key','-known-hosts','C:\Private\known_hosts')
.\reims-tools.exe @vm detect
.\reims-tools.exe @vm -guest .\reims-guest install
.\reims-tools.exe @vm status
~~~

## 窗口跟随（实验性）

需要已命名的 SDL 窗口、0.2.1 来宾程序、单屏 X11、xrandr 和未锁定的活动登录会话。Wayland 和多屏暂不支持。在来宾中显式开启，已有文件请先核对所有者和权限。

~~~bash
umask 077
touch "$HOME/.local/lib/reims-guest/allow-resize"
~~~

在 Windows 使用上面的目录参数执行 `.\reims-tools.exe @vm follow`。程序每 400 ms 采样一次，连续两次尺寸相同时请求来宾选择 640×480 至 3840×2160 内最接近的已有模式。窗口可能随来宾模式调整，实际尺寸请看输出。最小化时暂停，连接或切换失败时退出。Ctrl+C 结束跟随后保留最后的分辨率。撤销时移走自己创建的 allow-resize 文件，需要时在来宾显示设置中恢复原分辨率。

## 文本同步

本分支的宿主工具支持选择文本同步方向，兼容协议 1 的来宾。旧版 0.2.0 预览包没有此选项。以下命令任选一条，切换前先用 Ctrl+C 停止原进程。

| 用途 | Windows 命令 |
|---|---|
| 双向复制（默认） | `.\reims-tools.exe @vm clipboard` |
| 只向 Linux 发送新复制的代码 | `.\reims-tools.exe @vm -direction host-to-guest clipboard` |
| 只从 Linux 取回新复制的日志 | `.\reims-tools.exe @vm -direction guest-to-host clipboard` |

单向模式仍会在两端读取文本以检测冲突，来宾会返回内容摘要。仅发送时宿主不请求来宾正文，仅接收时宿主不向来宾发送本地正文或摘要。重连后沿用所选方向。该选项只约束当前同步进程。

仅在可信的专用测试桌面启用。会发送复制的新文本，可能包括敏感信息。先在来宾运行以下命令，再在 Windows 运行上表中选定的命令。撤销时移走自己创建的 `allow-clipboard` 文件。每次连接重建基线，不补发离线期间的内容。双方同时变化时保留各自内容。每 400 ms 轮询，最多 256 KiB UTF-8，统一 LF，Windows 写入 CRLF。快速连续复制可能只传最后一条。

```bash
umask 077
touch "$HOME/.local/lib/reims-guest/allow-clipboard"
```

需要 systemd 用户管理器提供当前桌面的环境，loginctl 报告同一用户、活动、未锁屏的 X11 或 Wayland 会话。X11 需 xclip，Wayland 需 wl-clipboard 及合成器允许的接口。不可用时停止同步或重试，不自动解锁。仅在有意授权时以相同方法单独创建 `allow-poweroff` 或 `allow-time`，对应 `poweroff`、`time` 命令。仍须满足客体原有权限和时间策略，不会自动授权、关闭 NTP 或执行 sudo。

## 共享和回退

本轮 QEMU 用户网络实测，Windows 只监听 `127.0.0.1:55813`，配对证书 `--ip 10.0.2.2`，来宾 `--host 10.0.2.2:55813`。仅使用新建私有目录和未占用端口。挂载需 rclone、FUSE，退出前确认写回，再执行 `fusermount3 -u 挂载点`，最后停宿主共享进程。Linux 端工具如未保留执行位，执行 `chmod u+x ./reims-share`。离线磁盘工具需要另备可信的 qemu-img 及其 SHA-256，仅接受脱离 VM 的单层磁盘和 VARS 副本。回退时继续使用未被修改的原始副本。此包没有替换任何默认运行时。
