# Reims-Linux Stage 3 开发预览 0.3.1

Windows x64 宿主和 Linux amd64 来宾。开发包未签名，仅在可信隔离实例上试用。

## 详情页的连接工具

1. 在 Windows 上使用 Go 1.26 和系统 .NET Framework 4.x 编译器运行 [stage1.ps1 package](../../docs/stage1-driver.md)。脚本输出插件目录和同批的 `-desktop` 目录。指定 `-HostExe` 会额外生成插件 ZIP。
2. 按驱动说明链接或安装插件。把同批 `-desktop` 目录内的五个文件放入 Reims-Go 数据根目录下的 `plugins/data/community.reims-linux/desktop/`，勿放入插件 ZIP 或共享目录。驱动在运行配套工具前核对五个文件的 SHA-256。升级时关闭旧窗口并一起更新。
3. 运行支持 `vm.card` 的配套 Reims-Go，选中 Linux 虚拟机。工具位于详情页「连接」。点击「端口映射」行的「编辑…」展开插件配置。部分宿主的上方「设置」只打开 CPU 和内存对话框。
4. 停机后编辑处理器、内存、图形、SSH 和开发端口。启动后在 Guest Tools 的「配置」里填写账号、身份文件和已核对的 known_hosts 路径。先检测，再选择首次安装或更新。切换虚拟机后需重新填写这些输入，页面不保存密钥内容。
5. 在「连接」中选择剪贴板方向、启停同步和窗口跟随、发送文件。来宾需分别授权。切换详情页不会关闭已启动的任务。停止虚拟机后，驱动在回收进程记录时停止来宾工具。
6. 「共享目录」默认只读。新配对需输入尚不存在的私有目录，已有配对可浏览选择。按[共享说明](../reims-share/README.md)交付 guest 凭据并在 Linux 挂载 work。持有配对凭据的来宾均能访问对应服务。共享保持到手动停止或驱动退出，停止前先完成写回并卸载。

## Windows 向 Linux 发送文件

在未锁定的来宾桌面以普通用户运行 `(umask 077 && touch ~/.local/lib/reims-guest/allow-drop)`。在「文件与共享」中点击「发送文件」选择一个普通文件。CLI 可使用下文的连接参数运行 `.\reims-tools.exe @vm -file 'D:\Work\示例.txt' send`。单文件上限 1 GiB，不接受目录、隐藏点文件或符号链接。接收时先写临时文件，校验长度、SHA-256 和会话授权后才在 `~/Reims-Inbox` 发布，重名拒绝覆盖。连接中断时先核对来宾目录。移走 allow-drop 即撤销授权，卸载不删除已接收文件。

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

需要已命名的 SDL 窗口和未锁定的活动登录会话。来宾只支持单个显示输出。X11 使用 xrandr。KDE Wayland 实验支持使用 kscreen-doctor，仅处理未旋转的单屏，保留缩放和布局。其他 Wayland 桌面暂不支持。

KDE Wayland 用户请将来宾程序显式更新到 0.3.1。此版本为 kscreen-doctor 的查询和切换命令设置 `KSCREEN_BACKEND_INPROCESS=0`，在 Plasma 5 上通过用户会话的独立 KScreen 后端操作，避免进程退出时崩溃。无需修改全局环境变量。

在来宾中显式开启，已有文件请先核对所有者和权限。

~~~bash
umask 077
touch "$HOME/.local/lib/reims-guest/allow-resize"
~~~

在 Windows 使用上面的目录参数执行 `.\reims-tools.exe @vm follow`。程序每 400 ms 采样一次。连续两次采到同一窗口、同一宿主显示器、相同窗口 DPI 和相同客户区物理像素尺寸后，才请求来宾选择 640×480 至 3840×2160 内最接近的已有模式。跨屏移动或最小化后会重新等待尺寸稳定。目标尺寸与上次成功请求相同时不会重复发送。

精确模式尚未出现时会等待并重新探测，切换后回读当前模式。输出包含客户区尺寸、窗口 DPI、来宾模式和精确或近似匹配结果。窗口可能随来宾模式调整。连接或切换失败时退出。Ctrl+C 结束跟随后保留最后的分辨率。撤销时移走自己创建的 allow-resize 文件，需要时在来宾显示设置中恢复原分辨率。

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
