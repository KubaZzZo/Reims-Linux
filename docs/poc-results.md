# 实机验证记录

## 2026-12-07 · Windows 11

| 项目 | 结果 |
| --- | --- |
| 宿主 | Windows 11 企业版 Build 26300，Intel i5-13500H，约 24 GiB 内存 |
| 虚拟化 | Windows Hypervisor Platform 已启用，HypervisorPresent 为 true |
| GPU | NVIDIA RTX 4050 Laptop 驱动 31.0.15.3210，Intel Iris Xe 驱动 31.0.101.3959 |
| WINQ-EMU Alpha 10 | QEMU 11.0.0，解包运行，`whpx` 和 `-cpu host`，QMP 确认两颗 vCPU 及 `running=true` |
| Q35、UEFI 与 2D | `virtio-vga` 和 `sdl,gl=off` 成功显示 Ubuntu 24.04.5.1 的 Live ISO 启动画面 |
| VirGL 与 Venus 前置验证 | 两种配置均能启动 WHPX 实例并通过 QMP 获取固件阶段截图。Live ISO 下，复测分别在 VirGL 150 秒及 Venus 60 秒查询到 `running=true`，此时 QMP `screendump` 返回 `no surface`。Ubuntu 图形会话、客体渲染器与宿主 GPU 负载待验证 |
| CLI 新建盘与重开 | Alpha 10 用 split OVMF 启动，创建 16 GiB QCOW2。关闭 SDL 窗口后退出码为 0。移除 ISO 后再次启动复用同一空盘，`--disk 25` 未更改磁盘容量，退出后实例锁释放。返修版在带空格和逗号的根目录通过实际启动和退出 |
| 客体安装与持久化 | 待验证。空盘重开已验证，Ubuntu 落盘后的冷启动、客体正常关机及数据持久化需完成安装后验证 |
| qemu-virgl-whpx v0.0.5 | QEMU 10.0.50 声明 WHPX 和 SDL。使用单镜像 OVMF、`kernel-irqchip=off` 和示例 CPU 启动 2D 时，WHPX 初始化后报 `Failed to emulate MMIO access with EmulatorReturnStatus: 2`，进程退出码为 3 |
| 视频硬件解码 | 待验证 |
| VMware 同机基线 | 待验证 |

## 运行时与介质

| 资产 | SHA-256 | 校验来源 |
| --- | --- | --- |
| WINQ-EMU-Alpha10-Setup.exe | `7a50aa4fac7a53ef911de2c9db756fbc0b2685dd5522f2a4591910c520f15fbe` | GitHub Release digest 匹配 |
| Ubuntu 24.04.5.1 Desktop amd64 ISO | `4da4a0c9035da8e68a59a838674f403f0a54472c78a83b4fb7f78d03588f85a7` | Ubuntu SHA256SUMS 匹配 |
| qemu-virgl-whpx v0.0.5 ZIP | `90b4db77173a1cf18d5494b1a8a9d31bd6dda58f32d781e11e6357d52e3e609e` | 本地实测，发布资产无独立摘要 |

Alpha 10 使用 `edk2-x86_64-code.fd` 与 `edk2-i386-vars.fd`。QMP `screendump` 使用 PPM 格式，该构建没有启用 PNG 截图。 [Alpha 10 资产](https://github.com/cmspam/winq-emu/releases/tag/alpha10) · [Ubuntu 校验清单](https://releases.ubuntu.com/24.04/SHA256SUMS) · [VirGL 备选资产](https://github.com/droidbakers/qemu-virgl-whpx/releases/tag/v0.0.5)
