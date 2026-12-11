# OVMF VirtIO-GPU 共享 BAR 缓存补丁

此补丁在冷启动的固件阶段修正共享 BAR 的缓存属性，不依赖客体常驻服务或手动写 MTRR。
它已在隔离固件、原系统盘、Windows WHPX 宿主上完成 NVIDIA/Intel 的 X11 和原生 Wayland
渲染验证，仍是待集成的实验补丁。稳定安装、生产宿主和插件默认启动路径尚未替换。

2026-12-11 后续：源码已加入显式 `firmware.gpuSharedBAR` 受控配置，保留原 CODE 身份和存量 VARS，只有最终 Venus 模式选择补丁 CODE。本机独立合并运行时已完成两次受控冷启动及原盘持久化复验；仍未部署稳定安装，P2 桌面长帧未修复。当前范围见[集成报告](../../docs/stage2-frame-pacing-2026-12-11.md)。

适用版本固定为 WINQ-EMU QEMU `596dd7dd79870ff9eedc260cc7c800243da0ee16` 引用的
EDK2 `4dfdca63a93497203f197ec98ba20e2327e4afe4`。
`manifest.json` 记录补丁与五个目标文件应用前后的 SHA256。

## 原因与修改范围

`MdeModulePkg/Bus/Pci/PciHostBridgeDxe/PciHostBridge.c` 把整个 PCI MMIO 窗口设置为 UC。
本机 32 GiB 起的 32 GiB UC MTRR 覆盖 4 GiB VirtIO-GPU 共享 BAR，压制了客体映射请求的缓存。
Mesa 25.2.8 的 NVIDIA WSI 路径需要 CPU 回读，因而出现很慢的内存读取和 180 帧超时。
之前的客体可逆 ABA 实验及本轮固件开关对照支持这一因果链。

当前 virtio-vga 使用 `QemuVideoDxe`。补丁在它的 DriverBinding Start 成功末尾：

1. 仅接受 `opt/reims/virtio-gpu-shmem-cache` fw_cfg 文件的单字节值 `1`。
2. 验证 PCI vendor/device、VGA class、capability 链和 VirtIO shared-memory capability type 8 / id 1。
3. 验证整个共享 BAR 为对齐的 64 位 prefetchable 内存，且不是前一个 BAR 的高半部分。
4. 按基址、长度、prefetchable 类型和零地址转换精确匹配 PCI 资源描述符。
   固定 EDK2 的 `PciParseBar` 压缩 64 位 BAR 内部表，实际 BAR4 对应资源索引 3；不硬编码此索引。
5. 验证 GCD MMIO 描述符完整覆盖此 BAR，仅对此范围增加 WB 能力并设置 WB 属性。
   其余属性位保持原值，BAR 外的寄存器与 MMIO 仍由原 UC 策略覆盖。
6. 若设置属性失败，先尝试恢复 CPU/GCD 属性，再恢复能力；恢复失败单独记录。

未通过校验时记录阶段和 EFI_STATUS 后退出，不对其它 BAR 或内存区域做猜测修改。
fw_cfg 缺失、值为 `0` 或长度不符时完全不执行缓存操作。

## 回归测试

在 Linux/WSL 的 GCC 或 Clang 环境，依赖 Python 3、Git、C 编译器和 ASan/UBSan：

```bash
python3 patches/edk2/tests/run.py --mutation-check
```

脚本在独立临时 Git 目录从补丁提取真实 C 源码并核对摘要，测试 16 个 PCI 解析场景和
23 个缓存策略场景。故意注入错误资源索引及遗漏 CPU 回滚两种缺陷，二者必须被测试拦截。
协议替身测试只验证代码分支；真实冷启动与实际画面见下方报告。

## 隔离构建

使用 Linux 文件系统上的独立 EDK2 checkout，避免 Windows 不支持的上游链接和路径：

```bash
git clone --no-checkout https://github.com/tianocore/edk2.git /path/to/isolated-edk2
git -C /path/to/isolated-edk2 checkout 4dfdca63a93497203f197ec98ba20e2327e4afe4
git -C /path/to/isolated-edk2 submodule update --init --recursive
bash patches/edk2/build-isolated.sh /path/to/isolated-edk2 /path/to/new-firmware-output
```

脚本核对 HEAD、源文件和补丁摘要，拒绝不相关改动或已存在的输出目录。
构建使用 `X64 GCC5 DEBUG FD_SIZE_4MB`，只生成独立产物，不启动虚拟机或安装固件。
本机已实测的构建环境使用 GCC 15 的隔离 `-std=gnu17` wrapper、Python 3 的 `python` alias、
NASM 2.16.01、ACPICA、UUID 开发头；均在 WSL 用户目录提取，不更改全局工具链。
旧 EDK2 BaseTools 不兼容 GCC 15 默认的 C23，NASM 3 也不能直接替代本轮使用的 NASM 2。

可直接在上述 checkout 应用补丁并构建：

```bash
git -C /path/to/isolated-edk2 -c core.autocrlf=false apply --check /path/to/virtio-gpu-shmem-cache.patch
git -C /path/to/isolated-edk2 -c core.autocrlf=false apply /path/to/virtio-gpu-shmem-cache.patch
```

本轮已验证五个应用后文件的 SHA256 均匹配；实际构建日志、固定子模块 archive 摘要和
最终固件摘要保存在证据索引中。构建命令并不保证跨工具链产物逐字节相同。

## 运行与限制

隔离测试启动仅替换 pflash unit 0 的只读 CODE 路径，并加入：

```text
-fw_cfg name=opt/reims/virtio-gpu-shmem-cache,string=1
-debugcon file:<new-log-path> -global isa-debugcon.iobase=0x402
```

unit 1 必须继续使用当前虚拟机原有的可写 VARS，不能用新生成的 OVMF_VARS.fd 覆盖存量状态。
最终 CODE 大小 3,653,632 字节，VARS 模板大小 540,672 字节，与本机 Alpha10 的 4 MiB 布局一致。
`ReimsGpuCache` 日志只说明固件操作状态，必须另核对客体 MTRR、API 完成及无遮挡实际画面。

仅覆盖当前 whole-BAR、现代 virtio-vga、单个 shared-memory capability、零地址转换场景；
尚未验收多 GPU 虚拟设备、热插拔、迁移、其它 OVMF/架构、长时间负载和休眠恢复。
WB 策略适用于本轮确认的宿主共享 RAM，不能泛用于任意 PCI prefetchable BAR。
不修改 Mesa 的 NVIDIA `sw_device` 保护，不以软件回退替代 NVIDIA 渲染。

详细结果及失败记录见[固件修复验证](../../docs/stage2-firmware-cache-2026-12-11.md)。
